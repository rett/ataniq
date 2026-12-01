package leaddaemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/clientapi"
	"ataniq/internal/instanceid"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

// directoryFixture is the registry and the home's snapshot of a directory
// test. Its entries are those of a managed registry (version 3): each lead has
// its define's assignment and its launch-begin's intent; its snapshot holds
// the ledger row of each, held by this daemon.
type directoryFixture struct {
	entries []leadregistry.Entry
	snap    DirectorySnapshot
	scope   DirectoryScope
	onList  func()
	// revision stands for the journal sequence; a test that changes the
	// fixture between two reads also moves it, as a real change does.
	revision uint64
	// afterList runs once List has copied its entries, where a registry
	// change could fall between List and the second Revision.
	afterList func()
	// snapCalls counts the reads of the snapshot port.
	snapCalls int
}

func (f *directoryFixture) Revision() (uint64, error) { return f.revision, nil }

func (f *directoryFixture) List() ([]leadregistry.Entry, error) {
	if f.onList != nil {
		f.onList()
	}
	out := slices.Clone(f.entries)
	if f.afterList != nil {
		f.afterList()
	}
	return out, nil
}

func (f *directoryFixture) DirectorySnapshot() DirectorySnapshot {
	f.snapCalls++
	s := f.snap
	s.Rows = slices.Clone(s.Rows)
	return s
}

// entry is the registry entry of project's lead.
func (f *directoryFixture) entry(t *testing.T, project string) *leadregistry.Entry {
	t.Helper()
	for i := range f.entries {
		if f.entries[i].Role.Kind() == leadrole.KindLead && f.entries[i].Role.Project() == project {
			return &f.entries[i]
		}
	}
	t.Fatalf("no entry for %s", project)
	return nil
}

// row is the snapshot row of project's lead.
func (f *directoryFixture) row(t *testing.T, project string) *DirectoryLedgerRow {
	t.Helper()
	for i := range f.snap.Rows {
		if f.snap.Rows[i].Head.Key.Project == project {
			return &f.snap.Rows[i]
		}
	}
	t.Fatalf("no snapshot row for %s", project)
	return nil
}

// dropRow removes project's row from the snapshot.
func (f *directoryFixture) dropRow(project string) {
	f.snap.Rows = slices.DeleteFunc(f.snap.Rows, func(r DirectoryLedgerRow) bool { return r.Head.Key.Project == project })
}

// The made-up store incarnation of the fixture's daemon.
const dv2Incarnation = "1c0ffee51c0ffee51c0ffee51c0ffee5"

// dv2Intent is a made-up launch intent of 32 lower-case hex digits.
func dv2Intent(project string, epoch uint64) string {
	sum := sha256.Sum256([]byte("directory fixture intent " + project + " " + strconv.FormatUint(epoch, 10)))
	return hex.EncodeToString(sum[:16])
}

// dv2Head is the ledger head of project's lead row at authority.
func dv2Head(authority, project string, generation uint64, binding string) assignment.Head {
	return assignment.Head{
		BindingID: binding, Generation: generation, Phase: assignment.PhaseConfirmed, Revision: 3,
		Key: assignment.Key{Home: authority, Project: project, Role: "lead"},
	}
}

// dv2Holder is this daemon holding head.
func dv2Holder(authority string, head assignment.Head) launchrec.Holder {
	return launchrec.Holder{Authority: authority, BindingID: head.BindingID, Incarnation: dv2Incarnation, Store: launchrec.DaemonStore}
}

// dv2Launch is the registry's intent of a launch-begin at epoch.
func dv2Launch(project string, epoch uint64) *leadregistry.Intent {
	return &leadregistry.Intent{ID: dv2Intent(project, epoch), Epoch: epoch, Binding: []byte("launch record of the fixture\n")}
}

var directoryReader = clientapi.Principal{Issuer: "fixture", ClientID: "reader"}

func newDirectoryFixture(t *testing.T) (*DirectoryHandler, *directoryFixture) {
	t.Helper()
	return newDirectoryFixtureAt(t, strings.Repeat("a", 64))
}

func newDirectoryFixtureAt(t *testing.T, authority string) (*DirectoryHandler, *directoryFixture) {
	t.Helper()
	id := instanceid.Identity{Binding: instanceid.Binding{Authority: authority, Incarnation: dv2Incarnation}}
	f := &directoryFixture{snap: DirectorySnapshot{Present: true}, scope: DirectoryScope{
		"alpha": "Lead", "beta": "Lead",
	}}
	for _, project := range []string{"alpha", "beta", "private"} {
		role, err := leadrole.Lead(project)
		if err != nil {
			t.Fatal(err)
		}
		head := dv2Head(id.Authority, project, 2, "bind-"+project)
		f.entries = append(f.entries, leadregistry.Entry{
			Role: role, Epoch: 7, Intent: dv2Launch(project, 7),
			Assignment: &leadregistry.Assignment{Head: head},
		})
		f.snap.Rows = append(f.snap.Rows, DirectoryLedgerRow{Head: head, Holder: dv2Holder(id.Authority, head)})
	}
	return NewDirectoryHandler(f, f, id, func(p clientapi.Principal) DirectoryScope {
		if p == directoryReader {
			return f.scope
		}
		return nil
	}), f
}

// Preserve a context supplied by the real server for direct handler tests.
// Only the connection verifier supplies the principal.
type directoryContextProbe struct {
	*DirectoryHandler
	contexts chan context.Context
}

func (p directoryContextProbe) Capabilities(ctx context.Context) (clientapi.TargetCapabilities, error) {
	select {
	case p.contexts <- ctx:
	default:
	}
	return p.DirectoryHandler.Capabilities(ctx)
}

type directoryStream struct {
	ctx    context.Context
	caps   clientapi.TargetCapabilities
	target string
	ask    func(string, string) clientapi.Response
}

func openDirectoryStream(t *testing.T, h *DirectoryHandler) directoryStream {
	t.Helper()
	probe := directoryContextProbe{h, make(chan context.Context, 1)}
	server := clientapi.NewManagedServer(probe, clientapi.ManagedOptions{
		ResolvePrincipal: func(context.Context, net.Conn) (clientapi.Principal, error) { return directoryReader, nil },
	})
	client, peer := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.ServeConn(context.Background(), peer)
	}()
	t.Cleanup(func() {
		client.Close()
		<-done
	})
	encode, decode := json.NewEncoder(client), json.NewDecoder(client)
	ask := func(target, op string) clientapi.Response {
		t.Helper()
		if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		req := clientapi.Request{Protocol: clientapi.ProtocolV2, RequestID: "r", Target: target, Op: op}
		if err := encode.Encode(req); err != nil {
			t.Fatal(err)
		}
		var res clientapi.Response
		if err := decode.Decode(&res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := ask("", clientapi.OpHello)
	var hello clientapi.ManagedHelloResult
	if !res.OK || json.Unmarshal(res.Result, &hello) != nil {
		t.Fatalf("hello = %+v", res)
	}
	for target, ops := range hello.Capabilities {
		if slices.Contains(ops, clientapi.OpDirectoryList) {
			return directoryStream{<-probe.contexts, hello.Capabilities, target, ask}
		}
	}
	t.Fatalf("directory missing from hello: %v", hello.Capabilities)
	return directoryStream{}
}

func (s directoryStream) list(t *testing.T) []clientapi.DirectoryRow {
	t.Helper()
	res := s.ask(s.target, clientapi.OpDirectoryList)
	var result clientapi.DirectoryListResult
	if !res.OK || json.Unmarshal(res.Result, &result) != nil || result.Rows == nil {
		t.Fatalf("directory.list = %+v", res)
	}
	for _, row := range result.Rows {
		if ops, ok := s.caps[row.Target]; !ok || len(ops) != 0 || row.Target != row.DirectoryTarget.ID() {
			t.Fatalf("row target %q, capabilities %v", row.Target, s.caps)
		}
		// No row leaves the handler stale without a reason, or fresh with
		// one.
		if row.Stale == (row.StaleReason == "") || (row.Launch != nil && !row.Launch.Valid()) {
			t.Fatalf("row %+v", row)
		}
	}
	if len(s.caps) != len(result.Rows)+1 {
		t.Fatalf("hello/list disagreement: %v, %+v", s.caps, result)
	}
	return result.Rows
}

func TestCF02(t *testing.T) {
	t.Run("ReadOnlyCapsHaveNoWriterOps", func(t *testing.T) {
		h, _ := newDirectoryFixture(t)
		s := openDirectoryStream(t, h)
		if !slices.Equal(s.caps[s.target], []string{clientapi.OpDirectoryList}) {
			t.Fatalf("directory capabilities = %v", s.caps)
		}
		rows := s.list(t)
		if len(rows) != 2 || rows[0].ProjectID != "alpha" || rows[1].ProjectID != "beta" {
			t.Fatalf("reader sees %+v", rows)
		}
		for _, row := range rows {
			if row.ConversationAvailable || row.ConversationID != "" || row.Launch == nil || row.Launch.Epoch != 7 ||
				row.Launch.Intent != dv2Intent(row.ProjectID, 7) || row.Generation != 2 ||
				row.BindingID != "bind-"+row.ProjectID || row.Authority != h.authority ||
				row.LeadRole != row.ProjectID+"/lead" || row.Stale || row.StaleReason != "" {
				t.Fatalf("directory row = %+v", row)
			}
		}
		res := s.ask(rows[0].Target, "writer.release")
		if res.OK || res.Error == nil || res.Error.Code != clientapi.CodeForbidden {
			t.Fatalf("writer request = %+v", res)
		}
		caps, err := h.Capabilities(context.Background())
		if err != nil || len(caps) != 0 {
			t.Fatalf("capabilities without principal = %v, %v", caps, err)
		}
	})

	t.Run("EqualNamesDistinctTargets", func(t *testing.T) {
		// One project id with one display name at two homes: the names and
		// ids are equal and only the home tells the rows apart.
		var rows []clientapi.DirectoryRow
		for _, authority := range []string{strings.Repeat("a", 64), strings.Repeat("b", 64)} {
			h, _ := newDirectoryFixtureAt(t, authority)
			got := openDirectoryStream(t, h).list(t)
			if len(got) != 2 || got[0].ProjectID != "alpha" {
				t.Fatalf("home %s lists %+v", authority, got)
			}
			rows = append(rows, got[0])
		}
		if rows[0].DisplayName != rows[1].DisplayName || rows[0].ProjectID != rows[1].ProjectID ||
			rows[0].Authority == rows[1].Authority || rows[0].Target == rows[1].Target {
			t.Fatalf("equal names at two homes = %+v", rows)
		}
	})

	t.Run("ReorderStableTargets", func(t *testing.T) {
		h, f := newDirectoryFixture(t)
		s := openDirectoryStream(t, h)
		before := s.list(t)
		slices.Reverse(f.entries)
		slices.Reverse(f.snap.Rows)
		after := s.list(t)
		if len(before) != 2 || !slices.EqualFunc(before, after, dv2SameRow) {
			t.Fatalf("reorder: %+v => %+v", before, after)
		}
	})

	t.Run("MissingProjectDropped", func(t *testing.T) {
		// alpha has no define of a managed registry; beta's ledger row has
		// no holder.
		h, f := newDirectoryFixture(t)
		f.entry(t, "alpha").Assignment = nil
		f.row(t, "beta").Holder = launchrec.Holder{}
		if rows := openDirectoryStream(t, h).list(t); len(rows) != 0 {
			t.Fatalf("missing and vacant assignments = %+v", rows)
		}
	})

	// Each check of a visible row fails alone: the others hold.
	t.Run("ForeignHomeHidden", func(t *testing.T) {
		foreign := strings.Repeat("b", 64)
		for name, change := range map[string]func(*testing.T, *directoryFixture){
			"KeyHome": func(t *testing.T, f *directoryFixture) {
				// The define and the ledger agree on a key of another home.
				f.entry(t, "beta").Assignment.Head.Key.Home = foreign
				f.row(t, "beta").Head.Key.Home = foreign
			},
			"HolderAuthority":   func(t *testing.T, f *directoryFixture) { f.row(t, "beta").Holder.Authority = foreign },
			"HolderIncarnation": func(t *testing.T, f *directoryFixture) { f.row(t, "beta").Holder.Incarnation = strings.Repeat("0", 32) },
			"HolderStore":       func(t *testing.T, f *directoryFixture) { f.row(t, "beta").Holder.Store = "ataniq-home" },
			"HolderBindingID":   func(t *testing.T, f *directoryFixture) { f.row(t, "beta").Holder.BindingID = "bind-other" },
			"NoSnapshotRow":     func(t *testing.T, f *directoryFixture) { f.dropRow("beta") },
		} {
			t.Run(name, func(t *testing.T) {
				h, f := newDirectoryFixture(t)
				a := *f.entry(t, "beta").Assignment
				f.entry(t, "beta").Assignment = &a
				change(t, f)
				if rows := openDirectoryStream(t, h).list(t); len(rows) != 1 || rows[0].ProjectID != "alpha" {
					t.Fatalf("%s: assignment = %+v", name, rows)
				}
			})
		}
	})

	t.Run("HolderRoleMismatchHidden", func(t *testing.T) {
		// beta's define names the key of alpha's row, which this daemon
		// holds: a row held for another role is not beta's.
		h, f := newDirectoryFixture(t)
		a := *f.entry(t, "beta").Assignment
		a.Head = f.row(t, "alpha").Head
		f.entry(t, "beta").Assignment = &a
		if rows := openDirectoryStream(t, h).list(t); len(rows) != 1 || rows[0].ProjectID != "alpha" {
			t.Fatalf("holder of another role = %+v", rows)
		}
	})

	t.Run("OnlyLeadKindListed", func(t *testing.T) {
		h, f := newDirectoryFixture(t)
		coordinator, err := leadrole.Coordinator("alpha", "feature")
		if err != nil {
			t.Fatal(err)
		}
		// The coordinator and the supervisor carry a define and a launch as
		// a lead does; the coordinator shares its project's row, which is
		// visible.
		alpha := f.entry(t, "alpha").Assignment
		f.entries = append(f.entries,
			leadregistry.Entry{Role: coordinator, Epoch: 4, Intent: dv2Launch("alpha-coordinator", 4), Assignment: alpha},
			leadregistry.Entry{Role: leadrole.Supervisor(), Epoch: 1, Intent: dv2Launch("supervisor", 1), Assignment: alpha})
		rows := openDirectoryStream(t, h).list(t)
		if len(rows) != 2 || rows[0].LeadRole != "alpha/lead" || rows[1].LeadRole != "beta/lead" {
			t.Fatalf("kinds listed = %+v", rows)
		}
	})

	t.Run("NeverLaunchedLeadIsNotEpochZero", func(t *testing.T) {
		h, f := newDirectoryFixture(t)
		beta := f.entry(t, "beta")
		beta.Epoch, beta.Intent = 0, nil
		rows := openDirectoryStream(t, h).list(t)
		if len(rows) != 2 || rows[0].Launch == nil || rows[0].Launch.Epoch != 7 || rows[1].Launch != nil {
			t.Fatalf("launched and never launched = %+v", rows)
		}
	})

	t.Run("RowsFromOneRegistryState", func(t *testing.T) {
		h, f := newDirectoryFixture(t)
		// A launch of alpha lands between List and the second Revision,
		// once. The first read has the old launch; the handler must not
		// return it.
		moved := false
		f.afterList = func() {
			if moved {
				return
			}
			moved = true
			f.revision++
			alpha := f.entry(t, "alpha")
			alpha.Epoch, alpha.Intent = 8, dv2Launch("alpha", 8)
		}
		f.snapCalls = 0
		rows, err := h.rows(f.scope)
		if err != nil || !moved || len(rows) != 2 || rows[0].Launch == nil || rows[0].Launch.Epoch != 8 ||
			rows[0].Launch.Intent != dv2Intent("alpha", 8) {
			t.Fatalf("rows after a change between the reads = %+v, %v", rows, err)
		}
		// The snapshot is read once for the whole read, rereads included.
		if f.snapCalls != 1 {
			t.Fatalf("snapshot read %d times", f.snapCalls)
		}
		// A registry that changes during every attempt gives no rows.
		f.afterList = func() { f.revision++ }
		if _, err := h.rows(f.scope); !errors.Is(err, errDirectoryMoving) {
			t.Fatalf("rows of a moving registry: %v", err)
		}
		f.afterList = nil
		s := openDirectoryStream(t, h)
		f.afterList = func() { f.revision++ }
		res := s.ask(s.target, clientapi.OpDirectoryList)
		if res.OK || res.Error == nil || res.Error.Code != clientapi.CodeInternal {
			t.Fatalf("directory.list of a moving registry = %+v", res)
		}
	})

	t.Run("PolicyChangeMidCallForbidden", func(t *testing.T) {
		h, f := newDirectoryFixture(t)
		s := openDirectoryStream(t, h)
		if result, fail := h.HandleManaged(s.ctx, s.target, clientapi.OpDirectoryList, nil); fail != nil || result == nil {
			t.Fatalf("authorized direct read = %+v, %+v", result, fail)
		}
		f.onList = func() { f.scope = DirectoryScope{"alpha": "Lead"} }
		result, fail := h.HandleManaged(s.ctx, s.target, clientapi.OpDirectoryList, nil)
		if result != nil || fail == nil || fail.Code != clientapi.CodeForbidden {
			t.Fatalf("direct read after narrowing = %+v, %+v", result, fail)
		}
	})

	t.Run("StaleListTargetForbidden", func(t *testing.T) {
		h, f := newDirectoryFixture(t)
		s := openDirectoryStream(t, h)
		f.scope = DirectoryScope{"alpha": ""}
		res := s.ask(s.target, clientapi.OpDirectoryList)
		if res.OK || res.Result != nil || res.Error == nil || res.Error.Code != clientapi.CodeForbidden {
			t.Fatalf("stale directory.list = %+v", res)
		}
		rows := openDirectoryStream(t, h).list(t)
		if len(rows) != 1 || rows[0].ProjectID != "alpha" || rows[0].DisplayName != "alpha" {
			t.Fatalf("fresh directory.list = %+v", rows)
		}
	})
}

// dv2SameRow compares two rows, the launch by value.
func dv2SameRow(a, b clientapi.DirectoryRow) bool {
	if (a.Launch == nil) != (b.Launch == nil) || (a.Launch != nil && *a.Launch != *b.Launch) {
		return false
	}
	a.Launch, b.Launch = nil, nil
	return a == b
}
