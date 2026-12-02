package launcher

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"ataniq/internal/launcher/brokerwire"
)

// floorReader returns a Config.PtraceScope reader of the bytes, or of the
// error, that counts its calls.
type floorReader struct {
	mu    sync.Mutex
	b     []byte
	err   error
	calls int
}

func (f *floorReader) read() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return append([]byte(nil), f.b...), f.err
}

func (f *floorReader) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// useFloor makes the rig read the floor from f.
func (rg *rig) useFloor(f *floorReader) {
	rg.mu.Lock()
	rg.ptrace = f.read
	rg.mu.Unlock()
}

func init() {
	addCase("policy", "PtraceScopeBelowTwoConsumesNothing", func(t *testing.T) {
		for _, v := range []string{"0\n", "1\n"} {
			rg := newRig(t)
			f := &floorReader{b: []byte(v)}
			rg.useFloor(f)
			line, rec := testRecord(t, recOpts{})
			before := rg.snap()
			ok, ref := rg.startHolder(line)
			rg.mustRefuse(ok, ref, brokerwire.CodePtraceScope)
			if !strings.Contains(ref.Detail, "below 2") {
				t.Errorf("%q: detail %q", v, ref.Detail)
			}
			rg.nothingHappened(before, rec)
			if f.count() != 1 {
				t.Errorf("%q: the floor was read %d times", v, f.count())
			}
			if len(rg.holders) != 0 {
				t.Errorf("%q: a holder was started", v)
			}
			if n := rg.srv.store.st.names[rec.Unit.Name]; n != nil {
				t.Errorf("%q: the holder's name was consumed", v)
			}
		}
		for i, v := range []string{"2\n", "3\n"} {
			rg := newRig(t)
			f := &floorReader{b: []byte(v)}
			rg.useFloor(f)
			rg.startLead(uint64(i+1), byte('a'+i))
			if f.count() != 1 {
				t.Errorf("%q: the floor was read %d times", v, f.count())
			}
		}
	})

	addCase("policy", "PtraceScopeUnreadableConsumesNothing", func(t *testing.T) {
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{})
		for _, f := range []*floorReader{
			{err: errors.New("test: no Yama")},
			{b: []byte("")}, {b: []byte("\n")}, {b: []byte("x\n")}, {b: []byte("22\n")}, {b: []byte(" 2\n")},
			{b: []byte("2 \n")}, {b: []byte("-1\n")}, {b: []byte("4\n")}, {b: []byte("2\n\n")},
		} {
			rg.useFloor(f)
			before := rg.snap()
			ok, ref := rg.startHolder(line)
			rg.mustRefuse(ok, ref, brokerwire.CodePtraceScope)
			rg.nothingHappened(before, rec)
			if !strings.Contains(ref.Detail, "cannot be read") {
				t.Errorf("%q: detail %q", f.b, ref.Detail)
			}
			if v := strings.TrimSpace(string(f.b)); v != "" && strings.Contains(ref.Detail, v) {
				t.Errorf("%q: the detail %q holds the bytes", f.b, ref.Detail)
			}
			if strings.Contains(ref.Detail, "Yama") {
				t.Errorf("the detail %q holds the reader's error", ref.Detail)
			}
			if f.count() != 1 {
				t.Errorf("%q: the floor was read %d times", f.b, f.count())
			}
		}
		// A stop, a retire and a consumed query never read the floor.
		rg.useFloor(&floorReader{b: []byte("2\n")})
		l := rg.startLead(1, 'a')
		rg.mu.Lock()
		rg.ptrace = func() ([]byte, error) {
			t.Error("an operation that is not a start read the floor")
			return nil, errors.New("test: forbidden")
		}
		rg.mu.Unlock()
		rg.mustOK(rg.signal(l.line, l.holder, brokerwire.SIGTERM, l.state))
		rg.mustOK(rg.consumed(l.holder))
		rg.mustOK(rg.inspect(l.line, l.holder))
		rg.fake.Crash(l.holder)
		for _, n := range []string{l.holder, l.workload} {
			rg.mustOK(rg.fence(l.line, n))
		}
		rg.mustOK(rg.retire(l.line))
	})

	addCase("policy", "PtraceScopeAtWorkloadSendsNoStart", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		f := &floorReader{b: []byte("1\n")}
		rg.useFloor(f)
		slave := rg.srv.slaves[l.holder]
		ok, ref := rg.startWorkload(l.line)
		rg.mustRefuse(ok, ref, brokerwire.CodePtraceScope)
		if f.count() != 1 {
			t.Errorf("the floor was read %d times", f.count())
		}
		if rg.starts() != 1 {
			t.Errorf("%d starts", rg.starts())
		}
		if g := rg.goFiles(); len(g) != 0 {
			t.Errorf("go-files %v", g)
		}
		ok, ref = rg.consumed(l.workload)
		if c := rg.mustOK(ok, ref).Consumed; c == nil || !c.Consumed || c.Sent || c.Closed != "" {
			t.Errorf("the workload's name %+v, want consumed, not sent, open", c)
		}
		if slave == nil || rg.srv.slaves[l.holder] != slave {
			t.Error("the slave is not held")
		}
		// A fence closes the unsent name.
		rg.mustOK(rg.fence(l.line, l.workload))
		ok, ref = rg.consumed(l.workload)
		if c := rg.mustOK(ok, ref).Consumed; c == nil || c.Sent || c.Closed != brokerwire.StageFenced {
			t.Errorf("the workload's name %+v, want fenced", c)
		}
	})
}

func TestReadPtraceScope(t *testing.T) {
	b, err := ReadPtraceScope()
	if _, serr := os.Lstat(ptraceScopePath); serr != nil {
		// No Yama: the reader's error, which refuses every start.
		if err == nil {
			t.Errorf("no %s, and the reader returned %q", ptraceScopePath, b)
		}
		return
	}
	if err != nil {
		t.Fatalf("ReadPtraceScope: %v", err)
	}
	if _, ok := parsePtraceScope(b); !ok || len(b) > maxPtraceScope {
		t.Errorf("the kernel's floor %q does not parse", b)
	}
}
