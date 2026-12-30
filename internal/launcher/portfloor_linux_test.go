package launcher

import (
	"errors"
	"os"
	"strings"
	"testing"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadsandbox/sandboxnet"
)

const (
	floorUnknown  = "the managed network policy is unknown"
	floorNotReady = "the managed network policy is not ready"
	floorUnread   = "the host's unprivileged port start cannot be read"
	floorLow      = "the host lets an unprivileged account bind the egress port"
)

// fakeFloorPolicy is a policy as portFloor reads it.
type fakeFloorPolicy struct {
	proxy, ready bool
	port         uint16
}

func (p fakeFloorPolicy) HasProxy() bool        { return p.proxy }
func (p fakeFloorPolicy) Ready() bool           { return p.ready }
func (p fakeFloorPolicy) ProxyHostPort() uint16 { return p.port }

// readyProxy is a ready policy with an egress proxy at the host's port 841.
var readyProxy = fakeFloorPolicy{proxy: true, ready: true, port: 841}

// useStartNetwork makes the launcher's starts read the policy f gives until
// the test ends.
func useStartNetwork(t *testing.T, f func() (floorPolicy, error)) {
	t.Helper()
	old := startNetwork
	startNetwork = f
	t.Cleanup(func() { startNetwork = old })
}

// floorCtx is a request context with only what portFloor reads: the reader
// and the journal.
func floorCtx(read func() ([]byte, error)) (*reqCtx, *journalBuffer) {
	j := &journalBuffer{}
	return &reqCtx{s: &Server{journal: j}, cfg: &Config{UnprivPortStart: read}}, j
}

// floorUnit is a unit name without a digit, so that no value read can be a
// part of it.
const floorUnit = "ataniq-sample-lead.service"

// floorRefused checks a refusal of portFloor: the code, the fixed words as the
// detail and as the one journal line, and neither holding the bytes that were
// read or the reader's error.
func floorRefused(t *testing.T, ref *Refusal, j *journalBuffer, why string, read []byte) {
	t.Helper()
	if ref == nil {
		t.Fatalf("not refused, want %q", why)
	}
	if ref.Code != brokerwire.CodeUnavailable || ref.Detail != why {
		t.Errorf("refused %s %q, want %s %q", ref.Code, ref.Detail, brokerwire.CodeUnavailable, why)
	}
	if got, want := j.String(), "ataniq-launcher: start refused: unit "+floorUnit+": "+why+"\n"; got != want {
		t.Errorf("journal %q, want %q", got, want)
	}
	for _, text := range []string{ref.Detail, j.String()} {
		if v := strings.TrimSpace(string(read)); v != "" && strings.Contains(text, v) {
			t.Errorf("%q holds the bytes that were read", text)
		}
		if strings.Contains(text, "planted") {
			t.Errorf("%q holds the reader's error", text)
		}
	}
}

// TestPortFloor shows that under a ready policy with an egress proxy only a
// port start above the proxy's host port lets a start go on, and that every
// other answer of the reader refuses it with one journal line.
func TestPortFloor(t *testing.T) {
	if errPortFloorUnread == nil {
		t.Fatal("CheckPortFloor takes an empty value")
	}
	useStartNetwork(t, func() (floorPolicy, error) { return readyProxy, nil })
	for _, v := range []string{"1024", "1024\n"} {
		r := &floorReader{b: []byte(v)}
		rc, j := floorCtx(r.read)
		if ref := rc.portFloor(floorUnit); ref != nil {
			t.Errorf("%q: refused %s %q", v, ref.Code, ref.Detail)
		}
		if r.count() != 1 || j.String() != "" {
			t.Errorf("%q: %d reads, journal %q", v, r.count(), j.String())
		}
	}
	for _, c := range []struct {
		name string
		r    *floorReader
		why  string
	}{
		{"the proxy's port", &floorReader{b: []byte("841")}, floorLow},
		{"zero", &floorReader{b: []byte("0")}, floorLow},
		{"empty", &floorReader{b: []byte("")}, floorUnread},
		{"not a number", &floorReader{b: []byte("abc")}, floorUnread},
		{"a reader error", &floorReader{b: []byte("1024\n"), err: errors.New("planted reader error")}, floorUnread},
	} {
		t.Run(c.name, func(t *testing.T) {
			rc, j := floorCtx(c.r.read)
			floorRefused(t, rc.portFloor(floorUnit), j, c.why, c.r.b)
			if c.r.count() != 1 {
				t.Errorf("the port start was read %d times", c.r.count())
			}
		})
	}
	t.Run("no reader", func(t *testing.T) {
		rc, j := floorCtx(nil)
		floorRefused(t, rc.portFloor(floorUnit), j, floorUnread, nil)
	})
	t.Run("an unknown policy", func(t *testing.T) {
		useStartNetwork(t, func() (floorPolicy, error) { return nil, sandboxnet.ErrUnknownPolicy })
		r := &floorReader{b: []byte("1024\n")}
		rc, j := floorCtx(r.read)
		floorRefused(t, rc.portFloor(floorUnit), j, floorUnknown, r.b)
		if r.count() != 0 {
			t.Errorf("the port start was read %d times", r.count())
		}
	})
}

// forbiddenRead is a reader that fails the test when it is called.
func forbiddenRead(t *testing.T) func() ([]byte, error) {
	return func() ([]byte, error) {
		t.Error("the port start was read")
		return nil, errors.New("test: forbidden")
	}
}

// TestPortFloorAsksNothingWithoutProxy shows that a policy without an egress
// proxy, a fake one and the real drop-local/1 and open, passes the check
// without reading the port start.
func TestPortFloorAsksNothingWithoutProxy(t *testing.T) {
	policies := map[string]func() (floorPolicy, error){
		"a fake": func() (floorPolicy, error) { return fakeFloorPolicy{ready: true}, nil },
	}
	for _, name := range []sandboxnet.PolicyName{sandboxnet.PolicyDropLocal, sandboxnet.PolicyOpen} {
		policies[string(name)] = func() (floorPolicy, error) { return sandboxnet.LookupPolicy(name) }
	}
	for name, f := range policies {
		t.Run(name, func(t *testing.T) {
			useStartNetwork(t, f)
			rc, j := floorCtx(forbiddenRead(t))
			if ref := rc.portFloor(floorUnit); ref != nil {
				t.Errorf("refused %s %q", ref.Code, ref.Detail)
			}
			if j.String() != "" {
				t.Errorf("journal %q", j.String())
			}
		})
	}
}

// TestPortFloorRefusesAnUnreadyPolicy shows that a policy with an egress
// proxy that is not ready refuses the start before the port start is read.
func TestPortFloorRefusesAnUnreadyPolicy(t *testing.T) {
	useStartNetwork(t, func() (floorPolicy, error) { return fakeFloorPolicy{proxy: true, port: 841}, nil })
	rc, j := floorCtx(forbiddenRead(t))
	floorRefused(t, rc.portFloor(floorUnit), j, floorNotReady, nil)
}

// TestStartRefusesBelowThePortFloor starts a lead through root's policy under
// a ready policy with an egress proxy: a port start at the proxy's port
// refuses the holder's start, which consumes nothing, and the workload's start
// of a lead whose holder started, which sends no start.
func TestStartRefusesBelowThePortFloor(t *testing.T) {
	useStartNetwork(t, func() (floorPolicy, error) { return readyProxy, nil })
	low := func() ([]byte, error) { return []byte("841"), nil }
	t.Run("holder", func(t *testing.T) {
		rg := newRig(t)
		rg.mu.Lock()
		rg.portStart = low
		rg.mu.Unlock()
		line, rec := testRecord(t, recOpts{})
		before := rg.snap()
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeUnavailable)
		if ref.Detail != floorLow {
			t.Errorf("detail %q, want %q", ref.Detail, floorLow)
		}
		if got, want := rg.journal.String(), "ataniq-launcher: start refused: unit "+rec.Unit.Name+": "+floorLow+"\n"; got != want {
			t.Errorf("journal %q, want %q", got, want)
		}
		rg.nothingHappened(before, rec)
	})
	t.Run("workload", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		rg.mu.Lock()
		rg.portStart = low
		rg.mu.Unlock()
		before := rg.snap()
		ok, ref := rg.startWorkload(l.line)
		rg.mustRefuse(ok, ref, brokerwire.CodeUnavailable)
		if got, want := rg.journal.String(), "ataniq-launcher: start refused: unit "+l.workload+": "+floorLow+"\n"; got != want {
			t.Errorf("journal %q, want %q", got, want)
		}
		if got := rg.snap(); got != before || rg.starts() != 1 {
			t.Errorf("starts and records %+v, were %+v", got, before)
		}
		if got := rg.seams(); got != [2]int{0, 0} {
			t.Errorf("address reads and proofs %v, want none", got)
		}
	})
}

// TestReadUnprivPortStart reads the file of the test's own machine, if it has
// one. The value there may be any.
func TestReadUnprivPortStart(t *testing.T) {
	b, err := ReadUnprivPortStart()
	if _, serr := os.Lstat(unprivPortStartPath); serr != nil {
		if err == nil {
			t.Errorf("no %s, and the reader returned %q", unprivPortStartPath, b)
		}
		return
	}
	if err != nil {
		t.Fatalf("ReadUnprivPortStart: %v", err)
	}
	if len(b) > maxUnprivPortStart {
		t.Errorf("the reader returned %d bytes, %q", len(b), b)
	}
}
