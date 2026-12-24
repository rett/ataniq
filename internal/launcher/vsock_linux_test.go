package launcher

import (
	"bytes"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/launcher/brokerwire"
)

const (
	vsockUnread   = "the host's vsock namespace mode cannot be read"
	vsockNotLocal = "the host's vsock namespace mode is not local"
)

// useVsock makes the rig read the vsock mode with read.
func (rg *rig) useVsock(read func() ([]byte, error)) {
	rg.mu.Lock()
	rg.vsock = read
	rg.mu.Unlock()
}

// vsockLine is the journal line of a start refused for the vsock mode.
func vsockLine(unit, why string) string {
	return "ataniq-launcher: start refused: unit " + unit + ": " + why + "\n"
}

// vsockRefusals are the readers that refuse a start, with the fixed words. A
// nil reader is the server's member set to nil.
var vsockRefusals = []struct {
	name string
	r    *floorReader
	why  string
}{
	{"global", &floorReader{b: []byte("global\n")}, vsockNotLocal},
	{"empty", &floorReader{b: []byte("")}, vsockNotLocal},
	{"a line feed alone", &floorReader{b: []byte("\n")}, vsockNotLocal},
	{"a blank after", &floorReader{b: []byte("local ")}, vsockNotLocal},
	{"a blank before", &floorReader{b: []byte(" local\n")}, vsockNotLocal},
	{"upper case", &floorReader{b: []byte("LOCAL\n")}, vsockNotLocal},
	{"two line feeds", &floorReader{b: []byte("local\n\n")}, vsockNotLocal},
	{"a longer word", &floorReader{b: []byte("localx")}, vsockNotLocal},
	{"over 16 bytes", &floorReader{b: []byte("local\nplanted-text\n")}, vsockNotLocal},
	{"a reader error", &floorReader{b: []byte("local\n"), err: errors.New("planted reader error")}, vsockUnread},
	{"no reader", nil, vsockUnread},
}

// plantVsock installs the case's reader in the running server.
func (rg *rig) plantVsock(r *floorReader) {
	if r == nil {
		rg.srv.cfg.VsockMode = nil
		return
	}
	r.mu.Lock()
	r.calls = 0
	r.mu.Unlock()
	rg.useVsock(r.read)
}

// vsockRefused checks the refusal, its one journal line and the one read.
func (rg *rig) vsockRefused(ref *brokerwire.Refused, unit string, r *floorReader, why string) {
	rg.t.Helper()
	if ref.Detail != why {
		rg.t.Errorf("detail %q, want %q", ref.Detail, why)
	}
	if got, want := rg.journal.String(), vsockLine(unit, why); got != want {
		rg.t.Errorf("journal %q, want %q", got, want)
	}
	if r == nil {
		return
	}
	if r.count() != 1 {
		rg.t.Errorf("the mode was read %d times", r.count())
	}
	for _, text := range []string{ref.Detail, rg.journal.String()} {
		// The bytes of "local" alone are a word of the fixed text.
		if v := strings.TrimSpace(string(r.b)); v != "" && v != "local" && strings.Contains(text, v) {
			rg.t.Errorf("%q holds the bytes that were read", text)
		}
		if strings.Contains(text, "planted") {
			rg.t.Errorf("%q holds the text or the error of the reader", text)
		}
	}
}

func init() {
	addCase("policy", "VsockModeLocalStartsBoth", func(t *testing.T) {
		for _, v := range []string{"local", "local\n"} {
			rg := newRig(t)
			r := &floorReader{b: []byte(v)}
			rg.useVsock(r.read)
			l := rg.startLead(1, 'a')
			if r.count() != 1 {
				t.Errorf("%q: start-holder read the mode %d times", v, r.count())
			}
			if got := rg.journal.String(); got != "" {
				t.Errorf("%q: the journal of an accepted holder: %q", v, got)
			}
			rg.mustOK(rg.startWorkload(l.line))
			if r.count() != 2 {
				t.Errorf("%q: both starts read the mode %d times", v, r.count())
			}
			if got := rg.journal.String(); strings.Contains(got, "vsock") || strings.Contains(got, "start refused") {
				t.Errorf("%q: the journal of accepted starts: %q", v, got)
			}
		}
	})

	addCase("policy", "VsockModeAtHolderConsumesNothing", func(t *testing.T) {
		for _, c := range vsockRefusals {
			t.Run(c.name, func(t *testing.T) {
				rg := newRig(t)
				rg.plantVsock(c.r)
				line, rec := testRecord(t, recOpts{})
				before := rg.snap()
				ok, ref := rg.startHolder(line)
				rg.mustRefuse(ok, ref, brokerwire.CodeUnavailable)
				rg.vsockRefused(ref, rec.Unit.Name, c.r, c.why)
				rg.nothingHappened(before, rec)
				if len(rg.holders) != 0 {
					t.Error("a holder was started")
				}
				workload, err := rec.WorkloadName()
				if err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{rec.Unit.Name, workload} {
					ok, ref := rg.consumed(name)
					if b := rg.mustOK(ok, ref).Consumed; b == nil || b.Consumed {
						t.Errorf("%s: %+v, want not consumed", name, b)
					}
				}
			})
		}
	})

	addCase("policy", "VsockModeAtWorkloadSendsNoStart", func(t *testing.T) {
		for _, c := range vsockRefusals {
			t.Run(c.name, func(t *testing.T) {
				rg := newRig(t)
				l := rg.startLead(1, 'a')
				rg.plantVsock(c.r)
				slave, before := rg.srv.slaves[l.holder], rg.snap()
				ok, ref := rg.startWorkload(l.line)
				rg.mustRefuse(ok, ref, brokerwire.CodeUnavailable)
				rg.vsockRefused(ref, l.workload, c.r, c.why)
				if got := rg.snap(); got != before || rg.starts() != 1 {
					t.Errorf("starts and records %+v, were %+v", got, before)
				}
				if g := rg.goFiles(); len(g) != 0 {
					t.Errorf("go-files %v", g)
				}
				ok, ref = rg.consumed(l.workload)
				if b := rg.mustOK(ok, ref).Consumed; b == nil || !b.Consumed || b.Sent || b.Closed != "" {
					t.Errorf("the workload's name %+v, want consumed, not sent, open", b)
				}
				if slave == nil || rg.srv.slaves[l.holder] != slave {
					t.Error("the slave is not held")
				}
				if got := rg.seams(); got != [2]int{0, 0} {
					t.Errorf("address reads and proofs %v, want none", got)
				}
			})
		}
	})

	addCase("policy", "VsockModeNotReadAfterThePtraceFloor", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		rg.useVsock(func() ([]byte, error) {
			t.Error("a start below the ptrace floor read the vsock mode")
			return nil, errors.New("test: forbidden")
		})
		rg.useFloor(&floorReader{b: []byte("1\n")})
		ok, ref := rg.startWorkload(l.line)
		rg.mustRefuse(ok, ref, brokerwire.CodePtraceScope)
		line, _ := testRecord(t, recOpts{epoch: 2, intent: 'b'})
		ok, ref = rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodePtraceScope)
		if got := rg.journal.String(); got != "" {
			t.Errorf("the journal %q", got)
		}
	})

	addCase("policy", "VsockModeNeverReadByAStop", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		w := *rg.mustOK(rg.startWorkload(l.line)).State
		journal := rg.journal.String()
		rg.useVsock(func() ([]byte, error) {
			t.Error("an operation that is not a start read the vsock mode")
			return nil, errors.New("test: forbidden")
		})
		for _, u := range []struct {
			name  string
			state *brokerwire.StateBody
		}{{l.workload, &w}, {l.holder, l.state}} {
			rg.mustOK(rg.observe(l.line, u.name))
			rg.mustOK(rg.signal(l.line, u.name, brokerwire.SIGTERM, u.state))
			rg.mustOK(rg.inspect(l.line, u.name))
			rg.mustOK(rg.consumed(u.name))
			if a := rg.mustOK(rg.empty(l.line, u.name, u.state)); a.Empty == nil || !*a.Empty {
				t.Errorf("%s: the control group is not empty", u.name)
			}
			rg.mustOK(rg.fence(l.line, u.name))
		}
		rg.mustOK(rg.retire(l.line))
		if got := rg.journal.String(); got != journal {
			t.Errorf("the stops wrote to the journal: %q, was %q", got, journal)
		}
	})

	addCase("policy", "VsockModeNeverReadBySettle", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		rg.tree.writeInstance(rg.tree.instanceWith("incarnation", oldIncarnation))
		rg.fake.Crash(l.holder)
		rg.srv.Close()
		asRoot(t, 0)
		cfg := rg.settleCfg()
		cfg.VsockMode = func() ([]byte, error) {
			t.Error("settle read the vsock mode")
			return nil, errors.New("test: forbidden")
		}
		var out bytes.Buffer
		if err := Settle(cfg, tInst16, &out); err != nil || out.String() != "fenced "+l.holder+"\n" {
			t.Errorf("settle: %v, printed %q", err, out.String())
		}
	})
}

// TestNewFillsTheKernelReaders shows that a Config with no reader of the ptrace
// floor, of the vsock mode or of the unprivileged port start, as the command's
// is, gets the production ones.
func TestNewFillsTheKernelReaders(t *testing.T) {
	rg := newRig(t)
	rg.srv.Close()
	cfg := rg.cfg
	cfg.PtraceScope, cfg.VsockMode, cfg.UnprivPortStart = nil, nil, nil
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	for _, c := range []struct {
		name      string
		got, want func() ([]byte, error)
	}{
		{"PtraceScope", srv.cfg.PtraceScope, ReadPtraceScope},
		{"VsockMode", srv.cfg.VsockMode, ReadVsockMode},
		{"UnprivPortStart", srv.cfg.UnprivPortStart, ReadUnprivPortStart},
	} {
		if reflect.ValueOf(c.got).Pointer() != reflect.ValueOf(c.want).Pointer() {
			t.Errorf("New does not fill a nil %s with Read%s", c.name, c.name)
		}
	}
}

// TestReadVsockMode reads the file of the test's own machine, if it has one.
// The mode there may be any. It makes no socket: that could load a module.
func TestReadVsockMode(t *testing.T) {
	b, err := ReadVsockMode()
	if _, serr := os.Lstat(vsockModePath); serr != nil {
		// The reader's error, which refuses every start.
		if err == nil {
			t.Errorf("no %s, and the reader returned %q", vsockModePath, b)
		}
		return
	}
	if err != nil {
		t.Fatalf("ReadVsockMode: %v", err)
	}
	if len(b) > maxVsockMode {
		t.Errorf("the reader returned %d bytes, %q", len(b), b)
	}
}
