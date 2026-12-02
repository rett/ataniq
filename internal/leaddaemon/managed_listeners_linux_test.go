package leaddaemon

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"ataniq/internal/approval/gatehost"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/clientapi"
	"ataniq/internal/hostlayout"
	"ataniq/internal/seatgate"
	"ataniq/internal/viewwire"
)

// The operations of every listener the managed composition opens (N6 6.2
// item 3), written out. A list that grows fails the test: an operation added
// to a listener is a reviewed change of this file (managed-control-ops adds
// the desk's control operations here).
var (
	// managedDaemonSocketOps: hello and status, nothing else.
	managedDaemonSocketOps = []string{"hello", "status"}
	// managedDeskOps: the directory and view.open; no control operation.
	managedDeskOps = []string{clientapi.OpDirectoryList, viewwire.OpViewOpen}
	// managedAdminOps: the admin service of the release build.
	managedAdminOps = []string{"break-glass.list", "break-glass.open", "pair.code", "pair.status", "pair.confirm",
		"pair.reject", "desk.unlock", "desk.brake-off"}
	// managedAdminDevOps: what a dev launch build adds to the admin socket.
	managedAdminDevOps = []string{"devlaunch.request-start"}
	// managedGateOps: the gate's pairing and login, and the control cards.
	managedGateOps = []string{ownerwire.OpSeatPair, ownerwire.OpSeatLoginChallenge, ownerwire.OpSeatLogin, ownerwire.OpSeatControl}
)

// managedForbiddenOps are the operations no listener of the composition
// serves: the owner channel's and the Qargi gate's.
var managedForbiddenOps = []string{ownerwire.OpList, ownerwire.OpShow, ownerwire.OpPaths, ownerwire.OpPatch,
	ownerwire.OpDecider, ownerwire.OpDecide, ownerwire.OpBeat, ownerwire.OpLimit, ownerwire.OpLimitSet, ownerwire.OpLooked,
	ownerwire.OpPairStart, ownerwire.OpPairStatus, ownerwire.OpPairConfirm, ownerwire.OpPairReject, ownerwire.OpKeys,
	ownerwire.OpKeyRevoke, ownerwire.OpKeysOff, ownerwire.OpSeatChallenge, ownerwire.OpSeatDecide, ownerwire.OpSeatWait,
	ownerwire.OpSeatGenesis, ownerwire.OpSeatChat}

// adminOpsOfBuild is the written admin list of this build: the release's, and
// the dev request in a dev launch build, as the layout's mode says.
func adminOpsOfBuild() []string {
	ops := slices.Clone(managedAdminOps)
	if hostlayout.Mode == "devlaunch" {
		ops = append(ops, managedAdminDevOps...)
	}
	return ops
}

func sorted(s []string) []string {
	s = slices.Clone(s)
	sort.Strings(s)
	return s
}

func TestOwnerChannelTagManagedListeners(t *testing.T) {
	bg := context.Background()

	t.Run("DaemonSocket", func(t *testing.T) {
		// The handler's methods are the operations, and the composition adds
		// no extension.
		var methods []string
		ht := reflect.TypeOf(&handler{})
		for i := 0; i < ht.NumMethod(); i++ {
			methods = append(methods, strings.ToLower(ht.Method(i).Name))
		}
		if !slices.Equal(sorted(methods), sorted(managedDaemonSocketOps)) {
			t.Fatalf("the daemon socket's handler has %v", methods)
		}
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		m := x.start()
		if len(m.Server.Extra) != 0 {
			t.Fatalf("%d extensions on the daemon socket", len(m.Server.Extra))
		}
		c, err := clientapi.Dial(bg, filepath.Join(x.cfg.RuntimeDir, clientapi.SocketName))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, err := c.Hello(bg); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Status(bg); err != nil {
			t.Fatal(err)
		}
		for _, op := range append(append(slices.Clone(managedDeskOps), managedGateOps...), "lead.start", "lead.stop", ownerwire.OpList) {
			if err := c.Call(bg, op, struct{}{}, nil); err == nil {
				t.Fatalf("the daemon socket serves %s", op)
			}
		}
	})

	t.Run("Desk", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		r.define("beta")
		x := newMRRun(t, r)
		x.start()
		owner := clientapi.Principal{Issuer: r.id.Authority, ClientID: "desk:owner"}
		caps := x.capabilities(owner)
		seen := map[string]bool{}
		for target, ops := range caps {
			for _, op := range ops {
				seen[op] = true
				if op == viewwire.OpViewOpen && !strings.HasPrefix(target, "lead2/") {
					t.Fatalf("view.open on %s", target)
				}
			}
		}
		var got []string
		for op := range seen {
			got = append(got, op)
		}
		if !slices.Equal(sorted(got), sorted(managedDeskOps)) {
			t.Fatalf("the desk serves %v, want %v", got, managedDeskOps)
		}
		if len(caps) != 3 {
			t.Fatalf("capabilities of %d targets: %v", len(caps), caps)
		}
		// An operation that is not listed is refused on a lead (or ends the
		// stream), each on a stream of its own.
		for _, op := range []string{"lead.start", "lead.stop", "lead.brake", "send"} {
			c, br, _ := x.openStream(owner, `{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`)
			req := `{"protocol":"ataniq.client/2","request_id":"r","target":"` + string(r.target("alpha")) + `","op":"` + op + `"}` + "\n"
			if _, err := c.Write([]byte(req)); err != nil {
				continue
			}
			if line, err := br.ReadString('\n'); err == nil && strings.Contains(line, `"ok":true`) {
				t.Fatalf("the desk served %s: %s", op, line)
			}
		}
	})

	t.Run("Admin", func(t *testing.T) {
		var listed []string
		for _, op := range AdminOps() {
			listed = append(listed, string(op))
		}
		for _, op := range managedAdminDevOps {
			if _, ok := AdminOpKind(AdminOp(op)); ok {
				listed = append(listed, op)
			}
		}
		if want := adminOpsOfBuild(); !slices.Equal(sorted(listed), sorted(want)) {
			t.Fatalf("the admin socket's kinds are %v, want %v (layout %s)", listed, want, hostlayout.Mode)
		}
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		m := x.start()
		if m.admin == nil || m.adminL == nil {
			t.Fatal("the composition serves no admin socket")
		}
		word := adRefusedWord(t)
		for _, op := range managedAdminOps {
			kind, _ := AdminOpKind(AdminOp(op))
			k, body, ok := adRaw(t, m.admin, adFrame(kind, `{"unknown":1}`))
			if !ok || k == AdminKindRefused && word(k, body, ok) == AdminUnknownOp {
				t.Fatalf("%s is not served", op)
			}
		}
		// A kind outside the list is unknown, and so is the dev request's
		// kind while no dev request service is attached.
		if w := word(adRaw(t, m.admin, adFrame(0x7e, `{}`))); w != AdminUnknownOp {
			t.Fatalf("an unlisted kind: %s", w)
		}
		if kind, ok := AdminOpKind("devlaunch.request-start"); ok {
			if w := word(adRaw(t, m.admin, adFrame(kind, `{"project":"alpha","role":"lead"}`))); w != AdminUnknownOp {
				t.Fatalf("the dev request with nothing attached: %s", w)
			}
		}
	})

	t.Run("Gate", func(t *testing.T) {
		if !slices.Equal(sorted(gatehost.ControlCardOperations()), sorted(managedGateOps)) {
			t.Fatalf("the gate's operations are %v", gatehost.ControlCardOperations())
		}
		r := newMRRig(t)
		x := newMRRun(t, r)
		m := x.start()
		if x.gate.h == nil {
			t.Fatal("no gate handler was served")
		}
		peer := seatgate.Peer{Fingerprint: mrSeatPin}
		for _, op := range managedGateOps {
			_, err := x.gate.h.Handle(bg, peer, op, []byte(`{}`))
			var ce seatgate.CodedError
			if errors.As(err, &ce) && ce.Code() == "unknown-op" {
				t.Fatalf("the gate does not serve %s", op)
			}
		}
		cards := m.cards.Load()
		for _, op := range managedForbiddenOps {
			// A handler of its own for each, as the gate's, so that the
			// refusal count of one does not hide the next one's answer.
			h, err := cards.Handler()
			if err != nil {
				t.Fatal(err)
			}
			_, err = h.Handle(bg, peer, op, []byte(`{}`))
			var ce seatgate.CodedError
			if !errors.As(err, &ce) || ce.Code() != "unknown-op" {
				t.Fatalf("the gate serves %s: %v", op, err)
			}
		}
	})

	t.Run("NoOwnerOrQargiOperation", func(t *testing.T) {
		lists := map[string][]string{"daemon socket": managedDaemonSocketOps, "desk": managedDeskOps,
			"admin": append(slices.Clone(managedAdminOps), managedAdminDevOps...), "gate": managedGateOps}
		for name, ops := range lists {
			for _, op := range ops {
				if strings.HasPrefix(op, "owner.") || slices.Contains(managedForbiddenOps, op) {
					t.Fatalf("the %s lists %s", name, op)
				}
			}
		}
	})
}
