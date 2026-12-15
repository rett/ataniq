package leaddaemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	mrand "math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
	"ataniq/internal/peercred"
)

// The tests of the root admin service (admin_linux.go, admin_wire_linux.go
// and admin_pair_linux.go). They open no socket: connections are net.Pipe,
// peers peercred's fake, the hello's credentials a reader the test gives
// AdminCall, the desk the control-card rig's or one built here, the journal a
// recorder or a real controljournal in a temporary folder. Every top-level
// name here starts with ad.

// adDaemonUID is the daemon's UID that the tests' hellos carry.
const adDaemonUID = 4300

// adDesks are the rig's desks.
var adDesks = []ControlDeskName{{Principal: cgOwner, Account: "ataniq-desk-owner"}, {Principal: cgOther, Account: "ataniq_desk_other"}}

// adRec records what the service did besides its replies.
type adRec struct {
	mu         sync.Mutex
	recs       []controljournal.Record
	notices    []Notice
	logs       []string
	greets     int
	journalErr error
	// fwd, when set, also hears every notice.
	fwd func(Notice)
}

func (a *adRec) journal(r controljournal.Record) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.journalErr != nil {
		return a.journalErr
	}
	a.recs = append(a.recs, r)
	return nil
}

func (a *adRec) notice(n Notice) {
	a.mu.Lock()
	a.notices = append(a.notices, n)
	fwd := a.fwd
	a.mu.Unlock()
	if fwd != nil {
		fwd(n)
	}
}

func (a *adRec) log(format string, args ...any) {
	a.mu.Lock()
	a.logs = append(a.logs, fmt.Sprintf(format, args...))
	a.mu.Unlock()
}

// greet writes the hello as the daemon's SendCredentials would, without the
// credentials a pipe cannot carry.
func (a *adRec) greet(c net.Conn, b []byte) error {
	a.mu.Lock()
	a.greets++
	a.mu.Unlock()
	_, err := c.Write(b)
	return err
}

func (a *adRec) records() []controljournal.Record {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.recs)
}

func (a *adRec) noticeList() []Notice {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.notices)
}

func (a *adRec) logText() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return strings.Join(a.logs, "\n")
}

// adTargets is the Targets of the service: the rig's directory rows, in the
// order of their targets.
func adTargets(rows *cgRows) func(deskcontrol.Principal) []deskcontrol.TargetRef {
	return func(deskcontrol.Principal) []deskcontrol.TargetRef {
		rows.mu.Lock()
		defer rows.mu.Unlock()
		var out []deskcontrol.TargetRef
		for t, l := range rows.m {
			out = append(out, deskcontrol.TargetRef{Target: t, Launch: l})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Target < out[j].Target })
		return out
	}
}

// adConfig is the service's configuration over the rig: its desk, keys,
// authentication and control cards, a root peer, and the recorder.
func adConfig(r *cgRig, rec *adRec) AdminConfig {
	rec.fwd = r.svc.QueueNotice
	return AdminConfig{
		authority: &r.svc.authority, pmu: &r.svc.pmu, keyAdds: r.svc,
		Desk: r.desk, Desks: adDesks, Targets: adTargets(r.rows), Pairing: r.auth, Keys: r.keys,
		Journal: rec.journal, SeatUp: r.svc.Reachable, Notice: rec.notice,
		Peer: &peercred.Fake{Cred: peercred.Cred{UID: 0, PID: 1}}, Greet: rec.greet, Now: r.clk.now, Log: rec.log,
	}
}

func adNew(t *testing.T, cfg AdminConfig) *Admin {
	t.Helper()
	s, err := NewAdmin(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// adHelloAs is a hello reader that reads the bytes and says they came from
// uid.
func adHelloAs(uid uint32) AdminHelloReader {
	return func(c net.Conn, n int) ([]byte, peercred.Sender, error) {
		b := make([]byte, n)
		_, err := io.ReadFull(c, b)
		return b, peercred.Sender{PID: 1, UID: uid}, err
	}
}

// adCall makes one call of op on a connection that s serves.
func adCall(t *testing.T, s *Admin, op AdminOp, params, result any) error {
	t.Helper()
	srv, cli := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.ServeConn(context.Background(), srv)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := AdminCall(ctx, cli, op, params, result, adHelloAs(adDaemonUID), adDaemonUID)
	cli.Close()
	<-done
	return err
}

// adWord is the refusal word of err, "" for nil.
func adWord(err error) string {
	var r *AdminRefusedError
	if errors.As(err, &r) {
		return r.Word
	}
	if err == nil {
		return ""
	}
	return "error: " + err.Error()
}

// adRaw sends raw bytes after the hello on a connection that s serves and
// returns the reply's kind and body; ok is false when the connection ended
// without one.
func adRaw(t *testing.T, s *Admin, raw []byte) (kind byte, body []byte, ok bool) {
	t.Helper()
	srv, cli := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.ServeConn(context.Background(), srv)
	}()
	defer func() { cli.Close(); <-done }()
	cli.SetDeadline(time.Now().Add(5 * time.Second))
	hello := make([]byte, len(AdminHello()))
	if _, err := io.ReadFull(cli, hello); err != nil {
		t.Fatalf("no hello: %v", err)
	}
	go cli.Write(raw)
	f, err := frame.Read(cli, frame.MaxLarge)
	if err != nil {
		return 0, nil, false
	}
	return f.Kind, f.Body, true
}

// adFrame is a frame of the kind with the body.
func adFrame(kind byte, body string) []byte {
	var b bytes.Buffer
	if err := frame.Write(&b, kind, []byte(body), frame.MaxLarge); err != nil {
		panic(err)
	}
	return b.Bytes()
}

// adRefusedWord returns a function that decodes a refused reply's word, to
// take adRaw's results.
func adRefusedWord(t *testing.T) func(kind byte, body []byte, ok bool) string {
	return func(kind byte, body []byte, ok bool) string {
		t.Helper()
		if !ok {
			t.Fatal("no reply")
		}
		if kind != AdminKindRefused {
			t.Fatalf("reply kind %#02x, body %s", kind, body)
		}
		var r adminRefusal
		if err := frame.Unmarshal(body, &r, adminBodyMax); err != nil {
			t.Fatal(err)
		}
		return r.Code
	}
}

// adList calls break-glass.list.
func adList(t *testing.T, s *Admin) AdminList {
	t.Helper()
	var l AdminList
	if err := adCall(t, s, AdminBreakGlassList, AdminEmpty{}, &l); err != nil {
		t.Fatalf("list: %v", err)
	}
	return l
}

// adOpen calls break-glass.open of the connection's short form.
func adOpen(t *testing.T, s *Admin, conn deskcontrol.ConnID, ops []string, minutes int, reason string, targets ...string) (AdminOpened, string) {
	t.Helper()
	var out AdminOpened
	err := adCall(t, s, AdminBreakGlassOpen, AdminOpenParams{
		Conn: deskcontrol.HashConn(conn)[:16], Targets: targets, Ops: ops, Minutes: minutes, Reason: reason,
	}, &out)
	return out, adWord(err)
}

// adBreakGlass counts the break-glass records.
func adBreakGlass(recs []controljournal.Record) int {
	n := 0
	for _, r := range recs {
		if r.Kind == controljournal.KindBreakGlass {
			n++
		}
	}
	return n
}

// adPhaseDesk is a desk over the rig's directory and clock whose phase holds
// ops, with a managed server whose control connections it takes; connect
// opens one of p and returns its ID.
func adPhaseDesk(t *testing.T, r *cgRig, ops []deskcontrol.Op) (*deskcontrol.Desk, func(p deskcontrol.Principal) deskcontrol.ConnID) {
	t.Helper()
	desk, err := deskcontrol.New(deskcontrol.Config{
		Now: r.clk.now, Rand: mrand.NewChaCha8([32]byte{3}), Directory: r.rows, Home: cgHomeView{}, Admissions: cgAdmissions{},
		EndConn: func(deskcontrol.Principal, deskcontrol.ConnID) {}, Ops: ops,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := clientapi.NewManagedServer(cgNoOps{}, clientapi.ManagedOptions{
		ResolvePrincipal: func(_ context.Context, c net.Conn) (clientapi.Principal, error) { return c.(cgConn).p, nil },
		Gate:             desk, OnClose: desk.OnClose, LivenessInterval: time.Hour,
		ServeView: func(ctx context.Context, _ *clientapi.ViewStream) { <-ctx.Done() },
	})
	connect := func(p deskcontrol.Principal) deskcontrol.ConnID {
		t.Helper()
		s, c := net.Pipe()
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			srv.ServeConn(context.Background(), cgConn{s, p})
		}()
		t.Cleanup(func() { c.Close(); <-ended })
		c.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := c.Write([]byte(`{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}` + "\n")); err != nil {
			t.Fatal(err)
		}
		if _, err := bufio.NewReader(c).ReadBytes('\n'); err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Time{})
		st := desk.State(p)
		if !st.HasConn {
			t.Fatal("the desk did not take the connection")
		}
		return st.Conn
	}
	return desk, connect
}

// adCountingDesk counts the calls of a desk.
type adCountingDesk struct {
	AdminDesk
	mu sync.Mutex
	n  int
}

func (d *adCountingDesk) count() {
	d.mu.Lock()
	d.n++
	d.mu.Unlock()
}

func (d *adCountingDesk) calls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.n
}

func (d *adCountingDesk) Connections() []deskcontrol.ConnInfo {
	d.count()
	return d.AdminDesk.Connections()
}

func (d *adCountingDesk) BreakGlass(req deskcontrol.BreakGlassRequest, log func(deskcontrol.Window) error) (deskcontrol.Window, error) {
	d.count()
	return d.AdminDesk.BreakGlass(req, log)
}

func (d *adCountingDesk) Unlock(p deskcontrol.Principal) error {
	d.count()
	return d.AdminDesk.Unlock(p)
}

func (d *adCountingDesk) BrakeOff(p deskcontrol.Principal) error {
	d.count()
	return d.AdminDesk.BrakeOff(p)
}

// adNonTestFiles returns the non-test Go files of the folder, by name.
func adNonTestFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// adPkgPaths collects the package paths of every named type a type is made
// of: its fields, elements, parameters, results and methods.
func adPkgPaths(t reflect.Type, seen map[reflect.Type]bool, out map[string]bool) {
	if seen[t] {
		return
	}
	seen[t] = true
	if t.PkgPath() != "" {
		out[t.PkgPath()] = true
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Chan:
		adPkgPaths(t.Elem(), seen, out)
	case reflect.Map:
		adPkgPaths(t.Key(), seen, out)
		adPkgPaths(t.Elem(), seen, out)
	case reflect.Func:
		for i := 0; i < t.NumIn(); i++ {
			adPkgPaths(t.In(i), seen, out)
		}
		for i := 0; i < t.NumOut(); i++ {
			adPkgPaths(t.Out(i), seen, out)
		}
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			adPkgPaths(t.Field(i).Type, seen, out)
		}
	case reflect.Interface:
		for i := 0; i < t.NumMethod(); i++ {
			adPkgPaths(t.Method(i).Type, seen, out)
		}
	}
}

func adMethodNames(t reflect.Type) []string {
	var out []string
	for i := 0; i < t.NumMethod(); i++ {
		out = append(out, t.Method(i).Name)
	}
	return out
}

func init() {
	cgCase("AdminRootOnly", func(t *testing.T) {
		r := newCGRig(t)
		for name, peer := range map[string]*peercred.Fake{
			"uid 1000":          {Cred: peercred.Cred{UID: 1000, PID: 7}},
			"the daemon's uid":  {Cred: peercred.Cred{UID: adDaemonUID, PID: 7}},
			"a peer read error": {Err: peercred.ErrNoPidfd},
		} {
			t.Run(name, func(t *testing.T) {
				rec := &adRec{}
				cfg := adConfig(r, rec)
				desk := &adCountingDesk{AdminDesk: r.desk}
				pairing := &adRecPairing{AdminPairing: r.auth}
				cfg.Desk, cfg.Pairing, cfg.Peer = desk, pairing, peer
				s := adNew(t, cfg)
				srv, cli := net.Pipe()
				done := make(chan struct{})
				go func() { defer close(done); s.ServeConn(context.Background(), srv) }()
				cli.SetDeadline(time.Now().Add(5 * time.Second))
				n, err := io.Copy(io.Discard, cli)
				<-done
				if n != 0 || err != nil {
					t.Fatalf("%d bytes written to a refused peer (%v)", n, err)
				}
				if rec.greets != 0 || desk.calls() != 0 || pairing.calls() != 0 || len(rec.records()) != 0 || len(rec.noticeList()) != 0 {
					t.Fatalf("greets %d desk %d pairing %d", rec.greets, desk.calls(), pairing.calls())
				}
				if peer.Err == nil && !strings.Contains(rec.logText(), "admin: refused peer uid "+strconv.Itoa(int(peer.Cred.UID))) {
					t.Fatalf("log %q", rec.logText())
				}
			})
		}
		t.Run("root", func(t *testing.T) {
			rec := &adRec{}
			s := adNew(t, adConfig(r, rec))
			adList(t, s)
			if rec.greets != 1 {
				t.Fatalf("greets %d", rec.greets)
			}
		})
	})

	cgCase("AdminConfigChecked", func(t *testing.T) {
		r := newCGRig(t)
		good := adConfig(r, &adRec{})
		if _, err := NewAdmin(good); err != nil {
			t.Fatal(err)
		}
		// A client id that reads like another desk's account is no clash.
		odd := good
		odd.Desks = []ControlDeskName{{Principal: deskcontrol.Principal{Issuer: "desk", ClientID: "account:x"}, Account: "x"}}
		if _, err := NewAdmin(odd); err != nil {
			t.Fatalf("distinct principal and account refused: %v", err)
		}
		for name, mut := range map[string]func(*AdminConfig){
			"no desk":           func(c *AdminConfig) { c.Desks = nil },
			"a principal twice": func(c *AdminConfig) { c.Desks = []ControlDeskName{adDesks[0], {Principal: cgOwner, Account: "other"}} },
			"an account twice": func(c *AdminConfig) {
				c.Desks = []ControlDeskName{adDesks[0], {Principal: cgOther, Account: adDesks[0].Account}}
			},
			"a bad account":     func(c *AdminConfig) { c.Desks = []ControlDeskName{{Principal: cgOwner, Account: "a b"}} },
			"no authority lock": func(c *AdminConfig) { c.authority = nil },
			"no pairing lock":   func(c *AdminConfig) { c.pmu = nil },
			"no add cards":      func(c *AdminConfig) { c.keyAdds = nil },
			"no journal":        func(c *AdminConfig) { c.Journal = nil },
			"no desk control":   func(c *AdminConfig) { c.Desk = nil },
		} {
			c := good
			mut(&c)
			if _, err := NewAdmin(c); err == nil {
				t.Errorf("%s: accepted", name)
			}
		}
	})

	cgCase("AdminHasNoStart", func(t *testing.T) {
		ops := AdminOps()
		want := []AdminOp{"break-glass.list", "break-glass.open", "pair.code", "pair.status", "pair.confirm", "pair.reject", "desk.unlock", "desk.brake-off"}
		if hostlayout.Mode == "devlaunch" {
			want = append(want, "devlaunch.define")
		}
		if !slices.Equal(ops, want) {
			t.Fatalf("ops %v", ops)
		}
		for _, op := range ops {
			if strings.Contains(strings.ToLower(string(op)), "start") {
				t.Errorf("the operation %s names start", op)
			}
		}
		forbidden := []string{"leadlifecycle", "launcher", "homeclient", "assignment", "leadunit", "leadregistry"}
		ct := reflect.TypeOf(AdminConfig{})
		for i := 0; i < ct.NumField(); i++ {
			f := ct.Field(i)
			paths := map[string]bool{}
			adPkgPaths(f.Type, map[reflect.Type]bool{}, paths)
			for p := range paths {
				for _, bad := range forbidden {
					if p == "ataniq/internal/"+bad || strings.HasPrefix(p, "ataniq/internal/"+bad+"/") {
						t.Errorf("the field %s reaches %s", f.Name, p)
					}
				}
			}
		}
		if got := adMethodNames(reflect.TypeOf((*AdminDesk)(nil)).Elem()); !slices.Equal(got, []string{"BrakeOff", "BreakGlass", "Connections", "Unlock"}) {
			t.Fatalf("AdminDesk methods %v", got)
		}
		if got := adMethodNames(reflect.TypeOf((*AdminPairing)(nil)).Elem()); !slices.Equal(got, []string{"PairConfirm", "PairReject", "PairStart", "PairStatus"}) {
			t.Fatalf("AdminPairing methods %v", got)
		}

		// Over the wire, start is refused before anything, even by a desk
		// whose phase holds start.
		r := newCGRig(t)
		desk, connect := adPhaseDesk(t, r, []deskcontrol.Op{deskcontrol.OpStop, deskcontrol.OpStart, deskcontrol.OpSend, deskcontrol.OpInterrupt})
		conn := connect(cgOwner)
		rec := &adRec{}
		cfg := adConfig(r, rec)
		cfg.Desk = desk
		s := adNew(t, cfg)
		for _, ops := range [][]string{{"start"}, {"stop", "start"}, {"start", "nonsense"}} {
			if _, word := adOpen(t, s, conn, ops, 5, "", "tools"); word != AdminStartNever {
				t.Fatalf("ops %v: %s", ops, word)
			}
		}
		if len(rec.records()) != 0 || desk.State(cgOwner).Window != nil {
			t.Fatal("a refused start wrote a record or opened a window")
		}
	})

	cgCase("AdminNoCallerOutsideManaged", func(t *testing.T) {
		names := []string{"ListenAdminSocket", "NewAdmin", "AdminCall"}
		scanned := 0
		for _, dir := range []string{".", filepath.Join("..", "..", "cmd", "ataniqd")} {
			for _, path := range adNonTestFiles(t, dir) {
				base := filepath.Base(path)
				if strings.HasPrefix(base, "admin_") || strings.HasPrefix(base, "managed_") {
					continue
				}
				scanned++
				f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
				if err != nil {
					t.Fatal(err)
				}
				ast.Inspect(f, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok && slices.Contains(names, id.Name) {
						t.Errorf("%s names %s", path, id.Name)
					}
					return true
				})
			}
		}
		if scanned < 20 {
			t.Fatalf("only %d files were read", scanned)
		}
	})

	cgCase("AdminNeverListens", func(t *testing.T) {
		banned := map[string][]string{
			"net":  {"Listen", "ListenUnix", "ListenConfig", "ListenPacket", "FileListener"},
			"unix": {"Bind", "Listen", "Unlink", "Unlinkat"},
			"os":   {"Remove", "RemoveAll", "Mkdir", "MkdirAll", "Chmod", "Chown"},
		}
		scanned := 0
		for _, dir := range []string{".", filepath.Join("..", "..", "cmd", "ataniqd")} {
			for _, path := range adNonTestFiles(t, dir) {
				if !strings.HasPrefix(filepath.Base(path), "admin_") {
					continue
				}
				scanned++
				f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
				if err != nil {
					t.Fatal(err)
				}
				ast.Inspect(f, func(n ast.Node) bool {
					sel, ok := n.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					if x, ok := sel.X.(*ast.Ident); ok && slices.Contains(banned[x.Name], sel.Sel.Name) {
						t.Errorf("%s names %s.%s", path, x.Name, sel.Sel.Name)
					}
					return true
				})
			}
		}
		if scanned < 3 {
			t.Fatalf("only %d admin files were read", scanned)
		}
	})

	cgCase("AdminWireStrict", func(t *testing.T) {
		t.Run("goldens", func(t *testing.T) {
			kinds := map[AdminOp]byte{}
			for _, op := range AdminOps() {
				k, ok := AdminOpKind(op)
				if !ok {
					t.Fatalf("%s has no kind", op)
				}
				kinds[op] = k
			}
			want := map[AdminOp]byte{
				"break-glass.list": 0x10, "break-glass.open": 0x11, "pair.code": 0x20, "pair.status": 0x21,
				"pair.confirm": 0x22, "pair.reject": 0x23, "desk.unlock": 0x30, "desk.brake-off": 0x31,
			}
			if hostlayout.Mode == "devlaunch" {
				want["devlaunch.define"] = 0x41
			}
			if !reflect.DeepEqual(kinds, want) || AdminKindHello != 0x01 || AdminKindOK != 0x80 || AdminKindRefused != 0x81 {
				t.Fatalf("kinds %v", kinds)
			}
			words := []string{"unknown-op", "malformed", "conn-unknown", "conn-gone", "locked", "window-open",
				"target-unknown", "start-never", "op-not-built", "minutes", "reason-needed", "reason-invalid",
				"journal", "desk-unknown", "not-locked", "pairing-open", "no-pairing", "pairing-changed",
				"pairing-expired", "credential-invalid", "owner-recovery-needed", "keys-unavailable", "keys-full", "seat-confirm-needed", "not-enrolled", "failed"}
			if hostlayout.Mode == "devlaunch" {
				words = append(words, "define-refused")
			}
			if !slices.Equal(AdminWords(), words) {
				t.Fatalf("words %v", AdminWords())
			}
			for _, w := range words {
				if !ownerwire.ValidControlWord(w, 32, 0) {
					t.Errorf("the word %q is not a word", w)
				}
			}
			if got, want := hex.EncodeToString(AdminHello()), "0000001f0101"+hex.EncodeToString([]byte(`{"protocol":"ataniq.admin/1"}`)); got != want {
				t.Fatalf("hello %s, want %s", got, want)
			}
			// One request's bytes.
			srv, cli := net.Pipe()
			got := make(chan []byte, 1)
			go func() {
				srv.Write(AdminHello())
				f, err := frame.Read(srv, frame.MaxFrame)
				if err != nil {
					got <- nil
					return
				}
				var b bytes.Buffer
				frame.Write(&b, f.Kind, f.Body, frame.MaxFrame)
				got <- b.Bytes()
				frame.WriteValue(srv, AdminKindRefused, adminRefusal{Code: AdminConnUnknown}, frame.MaxFrame)
				srv.Close()
			}()
			err := AdminCall(context.Background(), cli, AdminBreakGlassOpen, AdminOpenParams{
				Conn: "0123456789abcdef", Targets: []string{"tools", "web"}, Ops: []string{"stop"}, Minutes: 5, Reason: "seat away",
			}, &AdminOpened{}, adHelloAs(adDaemonUID), adDaemonUID)
			if adWord(err) != AdminConnUnknown {
				t.Fatalf("call: %v", err)
			}
			body := `{"conn":"0123456789abcdef","minutes":5,"ops":["stop"],"reason":"seat away","targets":["tools","web"]}`
			wantReq := []byte{0, 0, 0, byte(len(body) + 2), 0x01, 0x11}
			wantReq = append(wantReq, body...)
			if req := <-got; !bytes.Equal(req, wantReq) {
				t.Fatalf("request\n got %q\nwant %q", req, wantReq)
			}
		})

		r := newCGRig(t)
		rec := &adRec{}
		cfg := adConfig(r, rec)
		desk := &adCountingDesk{AdminDesk: r.desk}
		cfg.Desk = desk
		s := adNew(t, cfg)
		t.Run("an unknown kind", func(t *testing.T) {
			for _, k := range []byte{0x00, 0x01, 0x12, 0x7f, 0x80, 0x81, 0xff} {
				if w := adRefusedWord(t)(adRaw(t, s, adFrame(k, `{}`))); w != AdminUnknownOp {
					t.Fatalf("kind %#02x: %s", k, w)
				}
			}
		})
		t.Run("bodies that do not decode", func(t *testing.T) {
			open := `{"conn":"0123456789abcdef","minutes":5,"ops":["stop"],"reason":"","targets":["tools"]}`
			for name, raw := range map[string][]byte{
				"non-canonical":     adFrame(0x10, `{ }`),
				"unknown member":    adFrame(0x10, `{"x":1}`),
				"trailing bytes":    adFrame(0x10, `{}{}`),
				"not an object":     adFrame(0x10, `[]`),
				"empty":             adFrame(0x10, ``),
				"missing member":    adFrame(0x11, strings.Replace(open, `,"reason":""`, "", 1)),
				"another order":     adFrame(0x11, `{"minutes":5,"conn":"0123456789abcdef","ops":["stop"],"reason":"","targets":["tools"]}`),
				"duplicate member":  adFrame(0x11, strings.Replace(open, `"minutes":5`, `"minutes":5,"minutes":5`, 1)),
				"a member in case":  adFrame(0x11, strings.Replace(open, `"conn"`, `"Conn"`, 1)),
				"a frame of 1 byte": {0, 0, 0, 1, 1},
				"another version":   {0, 0, 0, 2, 2, 0x10},
				"desk without acct": adFrame(0x30, `{}`),
				"pair.code empty":   adFrame(0x20, `{}`),
			} {
				if w := adRefusedWord(t)(adRaw(t, s, raw)); w != AdminMalformed {
					t.Errorf("%s: %s", name, w)
				}
			}
			if desk.calls() != 0 {
				t.Fatalf("%d desk calls for bodies that do not decode", desk.calls())
			}
		})
		t.Run("an oversized frame gets no call", func(t *testing.T) {
			head := binary.BigEndian.AppendUint32(nil, frame.MaxFrame+1)
			if w := adRefusedWord(t)(adRaw(t, s, head)); w != AdminMalformed {
				t.Fatalf("oversized: %s", w)
			}
			if desk.calls() != 0 {
				t.Fatal("a call for an oversized frame")
			}
		})
		t.Run("a second request is never read", func(t *testing.T) {
			srv, cli := net.Pipe()
			done := make(chan struct{})
			go func() { defer close(done); s.ServeConn(context.Background(), srv) }()
			cli.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.ReadFull(cli, make([]byte, len(AdminHello()))); err != nil {
				t.Fatal(err)
			}
			if _, err := cli.Write(adFrame(0x10, `{}`)); err != nil {
				t.Fatal(err)
			}
			second := make(chan error, 1)
			go func() { _, err := cli.Write(adFrame(0x10, `{}`)); second <- err }()
			f, err := frame.Read(cli, frame.MaxLarge)
			if err != nil || f.Kind != AdminKindOK {
				t.Fatalf("first reply %v %v", f, err)
			}
			<-done
			if err := <-second; err == nil {
				t.Fatal("the second request was read")
			}
			if desk.calls() != 1 {
				t.Fatalf("%d desk calls", desk.calls())
			}
			cli.Close()
		})
		t.Run("a fifth connection is closed", func(t *testing.T) {
			l := &adListener{conns: make(chan net.Conn), closed: make(chan struct{})}
			ctx, cancel := context.WithCancel(context.Background())
			served := make(chan error, 1)
			go func() { served <- s.Serve(ctx, l) }()
			var held []net.Conn
			for i := 0; i < adminMaxConns; i++ {
				srv, cli := net.Pipe()
				l.conns <- srv
				cli.SetDeadline(time.Now().Add(5 * time.Second))
				if _, err := io.ReadFull(cli, make([]byte, len(AdminHello()))); err != nil {
					t.Fatalf("connection %d: no hello: %v", i+1, err)
				}
				held = append(held, cli)
			}
			srv, cli := net.Pipe()
			l.conns <- srv
			cli.SetDeadline(time.Now().Add(5 * time.Second))
			if n, err := io.Copy(io.Discard, cli); n != 0 || err != nil {
				t.Fatalf("the fifth connection got %d bytes (%v)", n, err)
			}
			if !strings.Contains(rec.logText(), "admin: refused a connection: 4 are served") {
				t.Fatalf("log %q", rec.logText())
			}
			// A slot comes back when a connection ends.
			held[0].Close()
			deadline := time.Now().Add(5 * time.Second)
			for {
				srv, cli := net.Pipe()
				l.conns <- srv
				cli.SetDeadline(time.Now().Add(time.Second))
				hello := make([]byte, len(AdminHello()))
				if _, err := io.ReadFull(cli, hello); err == nil {
					held = append(held, cli)
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("no slot came back")
				}
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
			if err := <-served; err != nil {
				t.Fatalf("Serve = %v", err)
			}
			for _, c := range held {
				c.Close()
			}
		})
	})

	cgCase("AdminHelloCredentials", func(t *testing.T) {
		r := newCGRig(t)
		t.Run("the hello goes through Greet before any read", func(t *testing.T) {
			var mu sync.Mutex
			var order []string
			rec := &adRec{}
			cfg := adConfig(r, rec)
			cfg.Greet = func(c net.Conn, b []byte) error {
				mu.Lock()
				order = append(order, "greet")
				mu.Unlock()
				if !bytes.Equal(b, AdminHello()) {
					t.Errorf("greeted with %q", b)
				}
				_, err := c.(*adConn).Conn.Write(b)
				return err
			}
			s := adNew(t, cfg)
			srv, cli := net.Pipe()
			done := make(chan struct{})
			go func() {
				defer close(done)
				s.ServeConn(context.Background(), &adConn{Conn: srv, note: func(what string) {
					mu.Lock()
					order = append(order, what)
					mu.Unlock()
				}})
			}()
			var l AdminList
			if err := AdminCall(context.Background(), cli, AdminBreakGlassList, AdminEmpty{}, &l, adHelloAs(adDaemonUID), adDaemonUID); err != nil {
				t.Fatal(err)
			}
			cli.Close()
			<-done
			mu.Lock()
			defer mu.Unlock()
			if len(order) < 3 || order[0] != "greet" || order[1] != "read" {
				t.Fatalf("order %v", order)
			}
		})
		t.Run("AdminCall checks the hello's sender and bytes", func(t *testing.T) {
			s := adNew(t, adConfig(r, &adRec{}))
			for name, read := range map[string]AdminHelloReader{
				"another uid": adHelloAs(adDaemonUID + 1),
				"root":        adHelloAs(0),
				"no credentials": func(c net.Conn, n int) ([]byte, peercred.Sender, error) {
					io.ReadFull(c, make([]byte, n))
					return nil, peercred.Sender{}, peercred.ErrNoSenderCredentials
				},
				"another body": func(c net.Conn, n int) ([]byte, peercred.Sender, error) {
					b, sender, err := adHelloAs(adDaemonUID)(c, n)
					b[len(b)-2] = '2'
					return b, sender, err
				},
			} {
				srv, cli := net.Pipe()
				done := make(chan struct{})
				go func() { defer close(done); s.ServeConn(context.Background(), srv) }()
				err := AdminCall(context.Background(), cli, AdminBreakGlassList, AdminEmpty{}, &AdminList{}, read, adDaemonUID)
				cli.Close()
				<-done
				if !errors.Is(err, ErrAdminProtocol) {
					t.Errorf("%s: %v", name, err)
				}
			}
			// A daemon whose own UID is root is refused, even when the
			// configuration says so.
			srv, cli := net.Pipe()
			go s.ServeConn(context.Background(), srv)
			if err := AdminCall(context.Background(), cli, AdminBreakGlassList, AdminEmpty{}, &AdminList{}, adHelloAs(0), 0); !errors.Is(err, ErrAdminProtocol) {
				t.Errorf("root daemon: %v", err)
			}
			cli.Close()
			if err := adCall(t, s, AdminBreakGlassList, AdminEmpty{}, &AdminList{}); err != nil {
				t.Fatalf("a good hello: %v", err)
			}
		})
		t.Run("a reply out of the protocol", func(t *testing.T) {
			for name, reply := range map[string][]byte{
				"a word out of the set": adFrame(AdminKindRefused, `{"code":"nope"}`),
				"another kind":          adFrame(0x42, `{}`),
				"a result that is not":  adFrame(AdminKindOK, `{"conns":[],"seat_up":false,"x":1}`),
			} {
				srv, cli := net.Pipe()
				go func() {
					srv.Write(AdminHello())
					frame.Read(srv, frame.MaxFrame)
					srv.Write(reply)
					srv.Close()
				}()
				if err := AdminCall(context.Background(), cli, AdminBreakGlassList, AdminEmpty{}, &AdminList{}, adHelloAs(adDaemonUID), adDaemonUID); !errors.Is(err, ErrAdminProtocol) {
					t.Errorf("%s: %v", name, err)
				}
			}
		})
	})

	cgCase("BreakGlassListFromDaemon", func(t *testing.T) {
		r := newCGRig(t)
		rec := &adRec{}
		s := adNew(t, adConfig(r, rec))
		if l := adList(t, s); len(l.Conns) != 0 || l.SeatUp {
			t.Fatalf("empty list %+v", l)
		}
		owner, _ := r.connect(cgOwner)
		r.clk.advance(time.Minute)
		other, otherPeer := r.connect(cgOther)
		r.seatUp()
		l := adList(t, s)
		if !l.SeatUp || len(l.Conns) != 2 {
			t.Fatalf("list %+v", l)
		}
		targets := []AdminTarget{{"tools", "L1"}, {"web", "L2"}}
		want := []AdminConn{
			{Conn: deskcontrol.HashConn(other)[:16], Principal: "desk:other", Account: "ataniq_desk_other", OpenedAt: "2026-11-28T10:41:00Z", Targets: targets},
			{Conn: deskcontrol.HashConn(owner)[:16], Principal: "desk:owner", Account: "ataniq-desk-owner", OpenedAt: "2026-11-28T10:40:00Z", Targets: targets},
		}
		if !reflect.DeepEqual(l.Conns, want) {
			t.Fatalf("conns\n got %+v\nwant %+v", l.Conns, want)
		}
		// A window, a lock and a target without a launch show.
		r.rows.set("never", "")
		r.raise(cgOwner, owner, "tools")
		l = adList(t, s)
		if !l.Conns[1].Pending || l.Conns[1].Window || len(l.Conns[1].Targets) != 2 {
			t.Fatalf("pending %+v", l.Conns[1])
		}
		// The short form of a connection that closed is no one's.
		otherPeer.c.Close()
		if !otherPeer.waitEnded(5 * time.Second) {
			t.Fatal("the connection did not end")
		}
		for deadline := time.Now().Add(5 * time.Second); r.desk.State(cgOther).HasConn; {
			if time.Now().After(deadline) {
				t.Fatal("the desk kept the connection")
			}
			time.Sleep(5 * time.Millisecond)
		}
		if _, word := adOpen(t, s, other, []string{"stop"}, 5, "seat is busy", "tools"); word != AdminConnUnknown && word != AdminConnGone {
			t.Fatalf("closed connection: %s", word)
		}
		var out AdminOpened
		err := adCall(t, s, AdminBreakGlassOpen, AdminOpenParams{Conn: "0123456789abcdef", Targets: []string{"tools"}, Ops: []string{"stop"}, Minutes: 5, Reason: "x"}, &out)
		if adWord(err) != AdminConnUnknown {
			t.Fatalf("made-up short form: %v", err)
		}
		if len(rec.records()) != 0 {
			t.Fatal("a record for a refusal")
		}
	})

	cgCase("BreakGlassNeverStarts", func(t *testing.T) {
		r := newCGRig(t)
		desk, connect := adPhaseDesk(t, r, []deskcontrol.Op{deskcontrol.OpStop, deskcontrol.OpStart, deskcontrol.OpSend, deskcontrol.OpInterrupt})
		conn := connect(cgOwner)
		rec := &adRec{}
		cfg := adConfig(r, rec)
		cfg.Desk = desk
		s := adNew(t, cfg)
		if _, word := adOpen(t, s, conn, []string{"stop", "start"}, 5, "", "tools"); word != AdminStartNever {
			t.Fatalf("stop,start: %s", word)
		}
		out, word := adOpen(t, s, conn, []string{"interrupt", "stop", "send"}, 5, "", "tools")
		if word != "" {
			t.Fatalf("open: %s", word)
		}
		if !slices.Equal(out.Ops, []string{"stop", "send", "interrupt"}) {
			t.Fatalf("ops %v", out.Ops)
		}
		if _, err := desk.Authorize(cgOwner, conn, deskcontrol.TargetRef{Target: "tools", Launch: "L1"}, deskcontrol.OpStart); !errors.Is(err, deskcontrol.ErrOpNotAllowed) {
			t.Fatalf("Authorize(start): %v", err)
		}
		recs := rec.records()
		if len(recs) != 1 || slices.Contains(recs[0].Ops, controljournal.OpStart) {
			t.Fatalf("records %+v", recs)
		}
	})

	cgCase("BreakGlassOpsByPhase", func(t *testing.T) {
		r := newCGRig(t)
		rec := &adRec{}
		s := adNew(t, adConfig(r, rec))
		conn, _ := r.connect(cgOwner)
		for _, ops := range [][]string{{"send"}, {"interrupt"}, {"stop", "send"}} {
			if _, word := adOpen(t, s, conn, ops, 5, "", "tools"); word != AdminOpNotBuilt {
				t.Fatalf("phase 1 %v: %s", ops, word)
			}
		}
		// A word given twice is malformed, not an operation outside the phase.
		for _, ops := range [][]string{{"stop", "stop"}, {"send", "send"}} {
			if _, word := adOpen(t, s, conn, ops, 5, "", "tools"); word != AdminMalformed {
				t.Fatalf("duplicate %v: %s", ops, word)
			}
		}
		if _, word := adOpen(t, s, conn, []string{"stop"}, 5, "", "tools"); word != "" {
			t.Fatalf("phase 1 stop: %s", word)
		}

		desk, connect := adPhaseDesk(t, r, []deskcontrol.Op{deskcontrol.OpStop, deskcontrol.OpSend, deskcontrol.OpInterrupt})
		cfg := adConfig(r, &adRec{})
		cfg.Desk = desk
		s2 := adNew(t, cfg)
		c := connect(cgOwner)
		for _, ops := range [][]string{{"stop"}, {"send"}, {"interrupt"}, {"stop", "send", "interrupt"}} {
			out, word := adOpen(t, s2, c, ops, 5, "", "web")
			if word != "" {
				t.Fatalf("phase 2 %v: %s", ops, word)
			}
			// The window closes before the next one opens.
			if err := desk.CloseFromSeatAt(cgOwner, uint64(out.WindowEpoch)); err != nil {
				t.Fatal(err)
			}
		}
	})

	cgCase("BreakGlassReasonWhileSeatUp", func(t *testing.T) {
		r := newCGRig(t)
		rec := &adRec{}
		s := adNew(t, adConfig(r, rec))
		conn, _ := r.connect(cgOwner)
		r.seatUp()
		if _, word := adOpen(t, s, conn, []string{"stop"}, 5, "", "tools"); word != AdminReasonNeeded {
			t.Fatalf("seat up, no reason: %s", word)
		}
		if r.desk.State(cgOwner).Window != nil || len(rec.records()) != 0 || len(rec.noticeList()) != 0 {
			t.Fatal("a refusal opened, wrote or queued")
		}
		out, word := adOpen(t, s, conn, []string{"stop"}, 5, "the seat's phone is lost", "tools")
		if word != "" || out.Reason != "the seat's phone is lost" || !out.SeatUp {
			t.Fatalf("seat up with a reason: %s %+v", word, out)
		}
		if recs := rec.records(); len(recs) != 1 || recs[0].RootReason != "the seat's phone is lost" {
			t.Fatalf("records %+v", recs)
		}
		if strings.Contains(rec.logText(), "phone is lost") {
			t.Fatal("the reason is in the log")
		}
		for _, bad := range []string{" x", "a<b", strings.Repeat("r", 257), "a\nb"} {
			if _, word := adOpen(t, s, conn, []string{"stop"}, 5, bad, "tools"); word != AdminReasonInvalid {
				t.Fatalf("reason %q: %s", bad, word)
			}
		}

		r2 := newCGRig(t)
		rec2 := &adRec{}
		s2 := adNew(t, adConfig(r2, rec2))
		conn2, _ := r2.connect(cgOwner)
		out, word = adOpen(t, s2, conn2, []string{"stop"}, 5, "", "tools")
		if word != "" || out.SeatUp || out.Reason != "" {
			t.Fatalf("seat away, no reason: %s %+v", word, out)
		}
		if recs := rec2.records(); len(recs) != 1 || recs[0].RootReason != "" {
			t.Fatalf("records %+v", recs)
		}
	})

	cgCase("BreakGlassMax30Min", func(t *testing.T) {
		r := newCGRig(t)
		rec := &adRec{}
		s := adNew(t, adConfig(r, rec))
		conn, _ := r.connect(cgOwner)
		for _, m := range []int{0, 31, -1, 1000} {
			if _, word := adOpen(t, s, conn, []string{"stop"}, m, "", "tools"); word != AdminMinutes {
				t.Fatalf("minutes %d: %s", m, word)
			}
		}
		short := deskcontrol.HashConn(conn)[:16]
		for _, m := range []string{`"5"`, `1.5`, `5e0`, `null`} {
			body := `{"conn":"` + short + `","minutes":` + m + `,"ops":["stop"],"reason":"","targets":["tools"]}`
			if w := adRefusedWord(t)(adRaw(t, s, adFrame(0x11, body))); w != AdminMalformed && w != AdminMinutes {
				t.Fatalf("minutes %s: %s", m, w)
			}
		}
		out, word := adOpen(t, s, conn, []string{"stop"}, 30, "", "tools")
		if word != "" || out.ClosesAt != "2026-11-28T11:10:00Z" || out.OpenedAt != "2026-11-28T10:40:00Z" {
			t.Fatalf("30 minutes: %s %+v", word, out)
		}
		r.clk.advance(30*time.Minute - time.Second)
		if r.desk.State(cgOwner).Window == nil {
			t.Fatal("closed early")
		}
		r.clk.advance(time.Second)
		if r.desk.State(cgOwner).Window != nil {
			t.Fatal("open after 30 minutes")
		}
	})

	cgCase("BreakGlassRecordQueued", func(t *testing.T) {
		r := newCGRig(t)
		dir := filepath.Join(t.TempDir(), "state")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		j, err := controljournal.Create(dir, controljournal.Options{Now: r.clk.now, Rand: mrand.NewChaCha8([32]byte{5})})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { j.Close() })
		rec := &adRec{}
		cfg := adConfig(r, rec)
		var journaled bool
		cfg.Journal = func(rc controljournal.Record) error {
			journaled = true
			return j.Event(rc)
		}
		s := adNew(t, cfg)
		conn, _ := r.connect(cgOwner)
		out, word := adOpen(t, s, conn, []string{"stop"}, 10, "seat away for repair", "web", "tools")
		if word != "" || !journaled {
			t.Fatalf("open: %s", word)
		}
		data, err := os.ReadFile(filepath.Join(dir, controljournal.FileName))
		if err != nil {
			t.Fatal(err)
		}
		var bg []controljournal.Record
		for _, line := range bytes.SplitAfter(data, []byte("\n")) {
			if len(line) == 0 {
				continue
			}
			rc, err := controljournal.Decode(line)
			if err != nil {
				t.Fatal(err)
			}
			if rc.Kind == controljournal.KindBreakGlass {
				bg = append(bg, rc)
			}
		}
		if len(bg) != 1 {
			t.Fatalf("%d break-glass records", len(bg))
		}
		got := bg[0]
		if got.Issuer != cgOwner.Issuer || got.ClientID != cgOwner.ClientID || got.ConnHash != deskcontrol.HashConn(conn) ||
			got.WindowEpoch != uint64(out.WindowEpoch) || got.RootReason != "seat away for repair" ||
			!reflect.DeepEqual(got.Targets, []controljournal.TargetLaunch{{Target: "web", LaunchID: "L2"}, {Target: "tools", LaunchID: "L1"}}) ||
			!slices.Equal(got.Ops, []controljournal.Op{controljournal.OpStop}) {
			t.Fatalf("record %+v", got)
		}
		if out.Principal != "desk:owner" || out.Account != "ataniq-desk-owner" || out.ConnHash != deskcontrol.HashConn(conn) ||
			out.Conn != out.ConnHash[:16] || !out.NoticeQueued || len(out.Targets) != 2 || out.Targets[0] != (AdminTarget{"web", "L2"}) {
			t.Fatalf("result %+v", out)
		}
		// The notice is queued with the seat away, for the principal.
		ns := r.svc.readNotices(0).Notices
		if len(ns) != 1 || ns[0].Kind != NoticeBreakGlass || ns[0].Principal != "desk:owner" {
			t.Fatalf("notices %+v", ns)
		}
		// And with the seat up.
		r.seatUp()
		other, _ := r.connect(cgOther)
		if _, word := adOpen(t, s, other, []string{"stop"}, 5, "both desks", "tools"); word != "" {
			t.Fatalf("open with the seat up: %s", word)
		}
		ns = r.svc.readNotices(0).Notices
		if len(ns) != 2 || ns[1].Kind != NoticeBreakGlass || ns[1].Principal != "desk:other" {
			t.Fatalf("notices %+v", ns)
		}

		// A journal that fails opens nothing and queues nothing.
		r2 := newCGRig(t)
		rec2 := &adRec{journalErr: errors.New("disk full")}
		s2 := adNew(t, adConfig(r2, rec2))
		conn2, _ := r2.connect(cgOwner)
		if _, word := adOpen(t, s2, conn2, []string{"stop"}, 5, "", "tools"); word != AdminJournal {
			t.Fatalf("failing journal: %s", word)
		}
		if r2.desk.State(cgOwner).Window != nil || len(rec2.noticeList()) != 0 || len(r2.svc.readNotices(0).Notices) != 0 {
			t.Fatal("a failing journal opened or queued")
		}
	})

	cgCase("AdminDeskUnlockBrakeOff", func(t *testing.T) {
		r := newCGRig(t)
		rec := &adRec{}
		s := adNew(t, adConfig(r, rec))
		desk := func(op AdminOp, account string) string {
			return adWord(adCall(t, s, op, AdminDeskParams{Account: account}, &AdminEmpty{}))
		}
		for _, op := range []AdminOp{AdminDeskUnlock, AdminDeskBrakeOff} {
			for _, acct := range []string{"nobody", "", "desk:owner", "ataniq-desk-owner "} {
				if w := desk(op, acct); w != AdminDeskUnknown {
					t.Fatalf("%s %q: %s", op, acct, w)
				}
			}
		}
		if w := desk(AdminDeskBrakeOff, "ataniq-desk-owner"); w != "" || !r.desk.State(cgOwner).BrakeOff {
			t.Fatalf("brake-off: %s", w)
		}
		if len(rec.noticeList()) != 0 {
			t.Fatal("a brake-off queued a notice")
		}
		if err := r.desk.LockFromSeat(cgOther); err != nil {
			t.Fatal(err)
		}
		if w := desk(AdminDeskUnlock, "ataniq_desk_other"); w != "" || r.desk.State(cgOther).Locked {
			t.Fatalf("unlock: %s", w)
		}
		ns := rec.noticeList()
		if len(ns) != 1 || ns[0].Kind != NoticeUnlockedByRoot || ns[0].Principal != cgOther {
			t.Fatalf("notices %+v", ns)
		}
		if q := r.svc.readNotices(0).Notices; len(q) != 1 || q[0].Kind != NoticeUnlockedByRoot {
			t.Fatalf("queued %+v", q)
		}
		if w := desk(AdminDeskUnlock, "ataniq_desk_other"); w != AdminNotLocked {
			t.Fatalf("unlock of an unlocked desk: %s", w)
		}
		// The owner's brake comes back with an unlock.
		if w := desk(AdminDeskUnlock, "ataniq-desk-owner"); w != "" || r.desk.State(cgOwner).BrakeOff {
			t.Fatalf("unlock after brake-off: %s", w)
		}
	})
}

// adConn notes each read and write of a connection.
type adConn struct {
	net.Conn
	note func(string)
}

func (c *adConn) Read(b []byte) (int, error) {
	c.note("read")
	return c.Conn.Read(b)
}

func (c *adConn) Write(b []byte) (int, error) {
	c.note("write")
	return c.Conn.Write(b)
}

// adListener is a listener of the connections a test hands it.
type adListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *adListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *adListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *adListener) Addr() net.Addr { return &net.UnixAddr{Name: "admin", Net: "unix"} }

// adBeforeLock lets a signed removal commit just as the admin request reaches
// the shared authority lock, after its arguments and desk have been resolved.
type adBeforeLock struct {
	sync.Locker
	before func()
}

func (l adBeforeLock) Lock() { l.before(); l.Locker.Lock() }

func TestAdminEffectAfterSignedLastKeyRemoval(t *testing.T) {
	for _, op := range []AdminOp{AdminBreakGlassOpen, AdminDeskUnlock} {
		t.Run(string(op), func(t *testing.T) {
			r := newCGRig(t)
			desk, connect := adPhaseDesk(t, r, []deskcontrol.Op{deskcontrol.OpSend, deskcontrol.OpStop})
			conn := connect(cgOwner)
			if err := desk.LockFromSeat(cgOther); err != nil {
				t.Fatal(err)
			}
			rec := &adRec{}
			cfg := adConfig(r, rec)
			cfg.Desk = desk
			card, code := r.call(ownerwire.SeatControlParams{Verb: "act", Act: "key-remove", Credential: r.cred, RemoveKeyID: r.cred})
			if code != "" {
				t.Fatal(code)
			}
			cfg.authority = adBeforeLock{Locker: cfg.authority, before: func() {
				if got, code := r.decideCard(card.Acted.Card, "approve"); code != "" || got.State != cgApproved {
					t.Errorf("removal %+v, %s", got, code)
				}
			}}
			s := adNew(t, cfg)
			var word string
			if op == AdminDeskUnlock {
				word = adWord(adCall(t, s, op, AdminDeskParams{Account: adDesks[1].Account}, &AdminEmpty{}))
			} else {
				_, word = adOpen(t, s, conn, []string{"send"}, 5, "owner request", "tools")
			}
			if word != AdminOwnerRecovery || desk.State(cgOwner).Window != nil || !desk.State(cgOther).Locked || len(rec.records())+len(rec.noticeList()) != 0 {
				t.Fatalf("after removal: reply %q, owner %+v, other %+v, records %v, notices %v", word, desk.State(cgOwner), desk.State(cgOther), rec.records(), rec.noticeList())
			}
			if _, word = adOpen(t, s, conn, []string{"stop"}, 5, "owner recovery", "tools"); word != "" {
				t.Fatalf("stop: %s", word)
			}
		})
	}
}

// Inspect the same mutex signed control cards use at the point the admin
// handler calls each desk effect.
type adInspectEffect struct {
	AdminDesk
	inspect func(AdminOp)
}

func (d adInspectEffect) BreakGlass(req deskcontrol.BreakGlassRequest, log func(deskcontrol.Window) error) (deskcontrol.Window, error) {
	d.inspect(AdminBreakGlassOpen)
	return d.AdminDesk.BreakGlass(req, log)
}

func (d adInspectEffect) Unlock(p deskcontrol.Principal) error {
	d.inspect(AdminDeskUnlock)
	return d.AdminDesk.Unlock(p)
}

func TestAdminDeskEffectsHoldControlAuthority(t *testing.T) {
	r := newCGRig(t)
	desk, connect := adPhaseDesk(t, r, []deskcontrol.Op{deskcontrol.OpSend})
	conn := connect(cgOwner)
	if err := desk.LockFromSeat(cgOther); err != nil {
		t.Fatal(err)
	}
	cfg := adConfig(r, &adRec{})
	var effects []AdminOp
	cfg.Desk = adInspectEffect{desk, func(op AdminOp) {
		effects = append(effects, op)
		if r.svc.authority.TryLock() {
			r.svc.authority.Unlock()
			t.Errorf("%s reached the desk without the control-card authority lock", op)
		}
	}}
	s := adNew(t, cfg)
	if _, word := adOpen(t, s, conn, []string{"send"}, 5, "owner request", "tools"); word != "" {
		t.Fatalf("break-glass: %s", word)
	}
	if err := adCall(t, s, AdminDeskUnlock, AdminDeskParams{Account: adDesks[1].Account}, &AdminEmpty{}); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if !slices.Equal(effects, []AdminOp{AdminBreakGlassOpen, AdminDeskUnlock}) {
		t.Fatalf("desk effects: %v", effects)
	}
}
