package launcher

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launchhandoff"
	holderwire "ataniq/internal/leadholder/wire"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// holderBound bounds what a fake holder waits for: the end of file of its end,
// once the launcher closed its own. It is a bound on something that must
// happen, never a proof that something did not.
const holderBound = 30 * time.Second

// holderPlay is what the rig's fake holder does once its unit was started.
type holderPlay struct {
	// send is the message it sends first; nil sends none.
	send []byte
	// right adds a descriptor (a pipe's read end) to that message.
	right bool
	// hangUp shuts its end down for writing then: the launcher reads end of
	// file, as it would of a holder that died.
	hangUp bool
}

// playReady is the default: the two bytes of the ready message.
var playReady = holderPlay{send: []byte{launchhandoff.Version, launchhandoff.CodeReady}}

// playSilent sends nothing and keeps its end.
var playSilent = holderPlay{}

// fakeMsg is one message the fake holder received.
type fakeMsg struct {
	data     []byte
	fds      int
	nonblock bool   // the first descriptor's mode, after Fd
	dev, ino uint64 // the first descriptor's file
}

// fakeHolder stands for the holder process of one start: it holds a duplicate
// of the unit's standard input, made before the fake manager's start returned,
// plays its part, then reads every message until end of file, recording each
// and closing every descriptor it received.
type fakeHolder struct {
	unit string
	fd   int
	done chan struct{}
	mu   sync.Mutex
	msgs []fakeMsg
	err  error
}

// fakeHolderStart is the rig's hook on every start: for a holder's spec it
// starts a fake holder with the rig's play.
func (rg *rig) fakeHolderStart(spec leadunit.Spec) {
	if spec.Bound == nil || spec.Bound.Purpose != unitid.Holder || spec.Stdio == nil || spec.Stdio.Input == nil {
		return
	}
	rc, err := spec.Stdio.Input.SyscallConn()
	if err != nil {
		rg.t.Errorf("the holder's standard input: %v", err)
		return
	}
	fd := -1
	var derr error
	rc.Control(func(u uintptr) { fd, derr = unix.FcntlInt(u, unix.F_DUPFD_CLOEXEC, 0) })
	if derr != nil {
		rg.t.Errorf("a duplicate of the holder's standard input: %v", derr)
		return
	}
	fh := &fakeHolder{unit: spec.Unit, fd: fd, done: make(chan struct{})}
	rg.mu.Lock()
	play := playReady
	if rg.play != nil {
		play = *rg.play
	}
	rg.holders = append(rg.holders, fh)
	rg.mu.Unlock()
	go fh.run(play)
}

func (fh *fakeHolder) fail(err error) {
	fh.mu.Lock()
	fh.err = err
	fh.mu.Unlock()
}

// hangUp shuts the holder's end down for writing.
func (fh *fakeHolder) hangUp() { unix.Shutdown(fh.fd, unix.SHUT_WR) }

func (fh *fakeHolder) run(p holderPlay) {
	defer close(fh.done)
	defer unix.Close(fh.fd)
	if p.send != nil {
		var oob []byte
		if p.right {
			var pp [2]int
			if err := unix.Pipe2(pp[:], unix.O_CLOEXEC); err != nil {
				fh.fail(err)
				return
			}
			defer unix.Close(pp[0])
			defer unix.Close(pp[1])
			oob = unix.UnixRights(pp[0])
		}
		// The launcher may have closed its end already: no error counts.
		unix.Sendmsg(fh.fd, p.send, oob, nil, unix.MSG_NOSIGNAL)
	}
	if p.hangUp {
		fh.hangUp()
	}
	deadline := time.Now().Add(holderBound)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			fh.fail(errors.New("no end of file within the bound"))
			return
		}
		pfd := []unix.PollFd{{Fd: int32(fh.fd), Events: unix.POLLIN}}
		if _, err := unix.Poll(pfd, int(left/time.Millisecond)+1); err != nil {
			if err == unix.EINTR {
				continue
			}
			fh.fail(err)
			return
		}
		if pfd[0].Revents == 0 {
			continue
		}
		buf, oob := make([]byte, 256), make([]byte, unix.CmsgSpace(4*4))
		n, oobn, _, _, err := unix.Recvmsg(fh.fd, buf, oob, unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
		if err == unix.EAGAIN || err == unix.EINTR {
			continue
		}
		if err == unix.ECONNRESET {
			return // the launcher closed its end with the ready unread
		}
		if err != nil {
			fh.fail(err)
			return
		}
		var fds []int
		if msgs, err := unix.ParseSocketControlMessage(oob[:oobn]); err == nil {
			for i := range msgs {
				if got, err := unix.ParseUnixRights(&msgs[i]); err == nil {
					fds = append(fds, got...)
				}
			}
		}
		if n == 0 && len(fds) == 0 {
			return // end of file
		}
		m := fakeMsg{data: append([]byte(nil), buf[:n]...), fds: len(fds)}
		if len(fds) > 0 {
			f := os.NewFile(uintptr(fds[0]), "received")
			if fl, err := unix.FcntlInt(f.Fd(), unix.F_GETFL, 0); err == nil {
				m.nonblock = fl&unix.O_NONBLOCK != 0
			}
			var st unix.Stat_t
			if unix.Fstat(int(f.Fd()), &st) == nil {
				m.dev, m.ino = st.Dev, st.Ino
			}
			f.Close()
			for _, fd := range fds[1:] {
				unix.Close(fd)
			}
		}
		fh.mu.Lock()
		fh.msgs = append(fh.msgs, m)
		fh.mu.Unlock()
	}
}

// wait waits, bounded, for the fake holder to read end of file, and returns
// the messages it received.
func (fh *fakeHolder) wait(t testing.TB) []fakeMsg {
	t.Helper()
	select {
	case <-fh.done:
	case <-time.After(holderBound + 5*time.Second):
		t.Fatalf("the fake holder of %s did not end", fh.unit)
	}
	fh.mu.Lock()
	defer fh.mu.Unlock()
	if fh.err != nil {
		t.Errorf("the fake holder of %s: %v", fh.unit, fh.err)
	}
	return append([]fakeMsg(nil), fh.msgs...)
}

// holder returns the fake holder of the i-th holder start.
func (rg *rig) holder(i int) *fakeHolder {
	rg.t.Helper()
	rg.mu.Lock()
	defer rg.mu.Unlock()
	if i >= len(rg.holders) {
		rg.t.Fatalf("%d fake holders, want the %d-th", len(rg.holders), i+1)
	}
	return rg.holders[i]
}

// waitHolders is the rig's cleanup: every fake holder ends.
func (rg *rig) waitHolders() {
	rg.mu.Lock()
	hs := append([]*fakeHolder(nil), rg.holders...)
	rg.mu.Unlock()
	for _, fh := range hs {
		fh.wait(rg.t)
	}
}

// setPlay sets what the next fake holders do.
func (rg *rig) setPlay(p holderPlay) {
	rg.mu.Lock()
	rg.play = &p
	rg.mu.Unlock()
}

// lowerReadyWait sets the launcher's wait for ready for the test.
func lowerReadyWait(t testing.TB, d time.Duration) {
	old := readyWait
	readyWait = d
	t.Cleanup(func() { readyWait = old })
}

// noMaster fails the test unless no copy of the pipe's read end that the rig's
// Config.PTY made is open: a write to its slave end fails with EPIPE.
func noMaster(t testing.TB, slave *os.File) {
	t.Helper()
	if _, err := slave.Write([]byte("x")); !errors.Is(err, syscall.EPIPE) {
		t.Errorf("a write to the slave: %v, want EPIPE: a copy of the master is open", err)
	}
}

// secretForms are the ways the rig's secret could be written: raw, hex in
// both cases, and both base64 alphabets.
func secretForms() [][]byte {
	m := rigSecret[:]
	h := hex.EncodeToString(m)
	var out [][]byte
	for _, s := range []string{string(m), h, strings.ToUpper(h), base64.StdEncoding.EncodeToString(m),
		base64.URLEncoding.EncodeToString(m), base64.RawStdEncoding.EncodeToString(m), base64.RawURLEncoding.EncodeToString(m)} {
		out = append(out, []byte(s))
	}
	return out
}

// noSecret fails the test when b holds a form of the rig's secret.
func noSecret(t testing.TB, what string, b []byte) {
	t.Helper()
	for _, f := range secretForms() {
		if bytes.Contains(b, f) {
			t.Errorf("%s holds the secret", what)
			return
		}
	}
}

// exchange serves one request over a pipe and returns the reply's raw body and
// its decoding.
func (rg *rig) exchange(kind byte, body []byte) ([]byte, *brokerwire.OK, *brokerwire.Refused) {
	rg.t.Helper()
	c1, c2 := net.Pipe()
	done := make(chan struct{})
	go func() {
		rg.srv.ServeConn(context.Background(), c2)
		close(done)
	}()
	defer func() {
		c1.Close()
		<-done
	}()
	if err := frame.Write(c1, kind, body, frame.MaxFrame); err != nil {
		rg.t.Fatal(err)
	}
	f, err := brokerwire.ReadFrame(c1, 10*time.Second, 10*time.Second)
	if err != nil {
		rg.t.Fatal(err)
	}
	ok, ref, err := brokerwire.DecodeReply(f)
	if err != nil {
		rg.t.Fatal(err)
	}
	if ref != nil {
		noteCode(ref.Code)
	}
	return f.Body, ok, ref
}

func (rg *rig) exchangeReq(kind byte, req brokerwire.Request) ([]byte, *brokerwire.OK, *brokerwire.Refused) {
	rg.t.Helper()
	body, err := frame.Marshal(req, frame.MaxFrame)
	if err != nil {
		rg.t.Fatal(err)
	}
	return rg.exchange(kind, body)
}

// pendingStart sends a start-holder of line on its own connection and returns
// the channel of its reply.
type startReply struct {
	ok  *brokerwire.OK
	ref *brokerwire.Refused
	err error
}

func (rg *rig) pendingStart(line string) <-chan startReply {
	req := &brokerwire.StartHolderRequest{Seq: rg.next(), Line: line, HolderSecret: rigSecret, Definition: rigDefinition()}
	done := make(chan startReply, 1)
	go func() {
		ok, ref, err := rg.callErr(brokerwire.KindStartHolder, req)
		done <- startReply{ok, ref, err}
	}()
	return done
}

// holderStarted makes onStart signal the holder's start.
func (rg *rig) holderStarted() <-chan struct{} {
	ch := make(chan struct{})
	var once sync.Once
	rg.units.onStart = func(spec leadunit.Spec) {
		if spec.Bound != nil && spec.Bound.Purpose == unitid.Holder {
			once.Do(func() { close(ch) })
		}
	}
	return ch
}

func within(t testing.TB, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not happen", what)
	}
}

func init() {
	addCase("wire", "SecretSizesAgree", func(t *testing.T) {
		sizes := map[string]int{
			"launchhandoff.SecretSize":        launchhandoff.SecretSize,
			"brokerwire.HolderSecret":         len(brokerwire.HolderSecret{}),
			"holderwire.LaunchAuthSecretSize": holderwire.LaunchAuthSecretSize,
		}
		for name, n := range sizes {
			if n != 32 {
				t.Errorf("%s is %d, want the 32 bytes of the other two", name, n)
			}
		}
	})

	addCase("policy", "HolderPreflightRefusal", func(t *testing.T) {
		for _, lost := range []bool{false, true} {
			for _, code := range []string{"skills-digest", holderwire.PreflightRefused} {
				rg := newRig(t)
				packet := holderwire.PreflightPacket(code)
				if code == holderwire.PreflightRefused {
					packet[2] = 255 // a newer holder's code
				}
				rg.setPlay(holderPlay{send: packet[:], hangUp: true})
				line, rec := testRecord(t, recOpts{act: rg.actSpec})
				if lost {
					rg.fake.LoseNextStartReply(rec.Unit.Name)
				}
				ok, ref := rg.startHolder(line)
				rg.mustRefuse(ok, ref, brokerwire.CodeHolderRefused)
				if ref.Detail != code || len(rg.holder(0).wait(t)) != 0 {
					t.Fatalf("refusal %+v or an unexpected handoff", ref)
				}
			}
		}
	})

	addCase("policy", "NoReadyNoSecret", func(t *testing.T) {
		lowerReadyWait(t, 100*time.Millisecond)
		for what, p := range map[string]holderPlay{
			"a 1-byte ready":              {send: []byte{launchhandoff.Version}},
			"a 3-byte ready":              {send: []byte{launchhandoff.Version, launchhandoff.CodeReady, 0}},
			"a ready of version 2":        {send: []byte{2, launchhandoff.CodeReady}},
			"a ready of another code":     {send: []byte{launchhandoff.Version, 2}},
			"a refusal with a descriptor": {send: []byte{1, 2, 13}, right: true},
			"a truncated refusal":         {send: []byte{1, 2, 13, 0}},
			"a ready with a descriptor":   {send: []byte{launchhandoff.Version, launchhandoff.CodeReady}, right: true},
			"nothing":                     playSilent,
			"its end closed":              {hangUp: true},
		} {
			rg := newRig(t)
			rg.setPlay(p)
			l := rg.startLead(1, 'a')
			if l.state == nil || l.state.Unit != l.holder || !l.state.Loaded {
				t.Errorf("%s: the answer is not the holder's state: %+v", what, l.state)
			}
			if msgs := rg.holder(0).wait(t); len(msgs) != 0 {
				t.Errorf("%s: the holder received %d messages", what, len(msgs))
			}
			noMaster(t, rg.ptys[0][1])
		}
	})

	addCase("policy", "SilentHolderDelaysNoOtherOp", func(t *testing.T) {
		lowerReadyWait(t, time.Minute)
		rg := newRig(t)
		rg.setPlay(playSilent)
		line, rec := testRecord(t, recOpts{act: rg.actSpec})
		started := rg.holderStarted()
		reply := rg.pendingStart(line)
		within(t, started, "the holder's start")
		fh := rg.holder(0)
		// Other connections are served while the holder is silent.
		ok, ref := rg.consumed(rec.Unit.Name)
		if ok = rg.mustOK(ok, ref); ok.Consumed == nil || !ok.Consumed.Consumed || !ok.Consumed.Sent {
			t.Errorf("consumed %+v", ok.Consumed)
		}
		ok, ref = rg.inspect(line, rec.Unit.Name)
		if ok = rg.mustOK(ok, ref); ok.State == nil || !ok.State.Loaded {
			t.Errorf("inspect %+v", ok.State)
		}
		select {
		case r := <-reply:
			t.Fatalf("the start answered before its holder spoke: %+v %+v %v", r.ok, r.ref, r.err)
		default:
		}
		fh.hangUp()
		select {
		case r := <-reply:
			if r.err != nil || r.ref != nil || r.ok.State == nil || r.ok.State.Unit != rec.Unit.Name {
				t.Errorf("the start: %+v %+v %v", r.ok, r.ref, r.err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the start did not answer once its holder was gone")
		}
		if msgs := fh.wait(t); len(msgs) != 0 {
			t.Errorf("the holder received %d messages", len(msgs))
		}
	})

	addCase("policy", "StopDuringTheWaitSendsNoSecret", func(t *testing.T) {
		lowerReadyWait(t, time.Minute)
		rg := newRig(t)
		rg.setPlay(playSilent)
		line, rec := testRecord(t, recOpts{act: rg.actSpec})
		started := rg.holderStarted()
		reply := rg.pendingStart(line)
		within(t, started, "the holder's start")
		fh := rg.holder(0)
		rg.units.onSignal = func(unit string) {
			if unit == rec.Unit.Name {
				fh.hangUp() // the holder dies of the signal
			}
		}
		ok, ref := rg.inspect(line, rec.Unit.Name)
		st := rg.mustOK(ok, ref).State
		rg.mustOK(rg.fence(line, rec.Unit.Name))
		begun := time.Now()
		rg.mustOK(rg.signal(line, rec.Unit.Name, brokerwire.SIGTERM, st))
		select {
		case r := <-reply:
			if r.err != nil || r.ref != nil || r.ok.State == nil {
				t.Errorf("the start: %+v %+v %v", r.ok, r.ref, r.err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the start did not answer once its holder was gone")
		}
		if d := time.Since(begun); d >= readyWait {
			t.Errorf("the start answered after %v, the whole wait", d)
		}
		if msgs := fh.wait(t); len(msgs) != 0 {
			t.Errorf("the holder received %d messages: a handoff was sent", len(msgs))
		}
	})

	addCase("policy", "NothingQueuedBeforeTheStart", func(t *testing.T) {
		rg := newRig(t)
		var checked bool
		rg.units.onStart = func(spec leadunit.Spec) {
			if spec.Bound == nil || spec.Bound.Purpose != unitid.Holder {
				return
			}
			checked = true
			rc, err := spec.Stdio.Input.SyscallConn()
			if err != nil {
				t.Fatal(err)
			}
			rc.Control(func(u uintptr) {
				fd := int(u)
				if typ, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE); err != nil || typ != unix.SOCK_SEQPACKET {
					t.Errorf("the standard input is not a SOCK_SEQPACKET socket: %d %v", typ, err)
				}
				var in, master unix.Stat_t
				if err := unix.Fstat(fd, &in); err != nil {
					t.Fatal(err)
				}
				if err := unix.Fstat(int(rg.ptys[0][0].Fd()), &master); err != nil {
					t.Fatal(err)
				}
				if in.Dev == master.Dev && in.Ino == master.Ino {
					t.Error("the standard input is the master")
				}
				if _, _, _, _, err := unix.Recvmsg(fd, make([]byte, 64), nil, unix.MSG_PEEK|unix.MSG_DONTWAIT); !errors.Is(err, unix.EAGAIN) {
					t.Errorf("a peek before the start: %v, want EAGAIN", err)
				}
			})
		}
		rg.startLead(1, 'a')
		if !checked {
			t.Fatal("no holder start was seen")
		}
	})

	addCase("policy", "SecretReachesOnlyTheHandoff", func(t *testing.T) {
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{act: rg.actSpec})
		holder, workload := rec.Unit.Name, mustWorkload(t, rec)
		var replies [][]byte
		var details []string
		do := func(kind byte, req brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused) {
			body, ok, ref := rg.exchangeReq(kind, req)
			replies = append(replies, body)
			if ref != nil {
				details = append(details, ref.Detail)
			}
			return ok, ref
		}
		ok, ref := do(brokerwire.KindStartHolder, &brokerwire.StartHolderRequest{Seq: rg.next(), Line: line, HolderSecret: rigSecret, Definition: rigDefinition()})
		hst := rg.mustOK(ok, ref).State
		rg.mustOK(do(brokerwire.KindStartWorkload, &brokerwire.StartRequest{Seq: rg.next(), Line: line}))
		_, ref = do(brokerwire.KindRetire, &brokerwire.StartRequest{Seq: rg.next(), Line: line})
		rg.mustRefuse(nil, ref, brokerwire.CodeStillOpen)
		rg.mustOK(do(brokerwire.KindSignal, &brokerwire.SignalRequest{Seq: rg.next(), Line: line, Name: holder, Signal: brokerwire.SIGTERM,
			InvocationID: hst.InvocationID, ControlGroup: hst.ControlGroup, ControlGroupID: hst.ControlGroupID}))
		rg.fake.Crash(holder)
		rg.fake.Crash(workload)
		for _, n := range []string{holder, workload} {
			rg.mustOK(do(brokerwire.KindFence, &brokerwire.NameRequest{Seq: rg.next(), Line: line, Name: n}))
		}
		rg.mustOK(do(brokerwire.KindConsumed, &brokerwire.ConsumedRequest{Seq: rg.next(), Name: holder}))
		rg.mustOK(do(brokerwire.KindRetire, &brokerwire.StartRequest{Seq: rg.next(), Line: line}))

		msgs := rg.holder(0).wait(t)
		if len(msgs) != 1 {
			t.Fatalf("the holder received %d messages, want the one handoff", len(msgs))
		}
		if want := append([]byte{launchhandoff.Version}, rigSecret[:]...); !bytes.Equal(msgs[0].data, want) || msgs[0].fds != 1 {
			t.Errorf("the handoff is not the version, the secret and one descriptor (%d bytes, %d descriptors)", len(msgs[0].data), msgs[0].fds)
		}
		for i, b := range replies {
			noSecret(t, "reply "+string(rune('0'+i)), b)
		}
		for _, d := range details {
			noSecret(t, "a refusal detail", []byte(d))
		}
		for _, l := range rg.tree.recordLines() {
			noSecret(t, "a line of the consumed record", []byte(l))
		}
		err := filepath.WalkDir(rg.tree.root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			noSecret(t, p+" (its name)", []byte(d.Name()))
			if d.Type().IsRegular() {
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				noSecret(t, p, b)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range rg.fake.StartedSpecs() {
			noSecret(t, "a unit spec", []byte(fmtSpec(spec)))
		}
		for _, c := range rg.chowns {
			noSecret(t, "a chown name", []byte(c.name))
		}
	})

	addCase("policy", "SecretNeverInAnAnswerOrDetail", func(t *testing.T) {
		check := func(t *testing.T, rg *rig, what string, body []byte, code string) {
			t.Helper()
			raw, ok, ref := rg.exchange(brokerwire.KindStartHolder, body)
			rg.mustRefuse(ok, ref, code)
			noSecret(t, what+": the reply", raw)
			noSecret(t, what+": the detail", []byte(ref.Detail))
		}
		good := func(t *testing.T, line string) []byte {
			b, err := frame.Marshal(&brokerwire.StartHolderRequest{Seq: 1, Line: line, HolderSecret: rigSecret, Definition: rigDefinition()}, frame.MaxFrame)
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		t.Run("malformed body", func(t *testing.T) {
			rg := newRig(t)
			line, _ := testRecord(t, recOpts{})
			b, _ := frame.Marshal(map[string]any{"seq": "1", "line": line, "holder_secret": rigSecret, "definition": rigDefinition(), "zzz": "1"}, frame.MaxFrame)
			check(t, rg, "an unknown member", b, brokerwire.CodeMalformed)
			check(t, rg, "trailing bytes", append(good(t, line), ' '), brokerwire.CodeMalformed)
		})
		t.Run("foreign record", func(t *testing.T) {
			rg := newRig(t)
			other := hexOf('c', 32)
			line, _ := testRecord(t, recOpts{incarn: other, act: actFor(1, other)})
			check(t, rg, "a foreign record", good(t, line), brokerwire.CodeForeignInstance)
		})
		t.Run("activation off", func(t *testing.T) {
			rg := newRig(t, noActivation())
			line, _ := testRecord(t, recOpts{})
			check(t, rg, "no activation", good(t, line), brokerwire.CodeActivationOff)
		})
		t.Run("unknown project", func(t *testing.T) {
			rg := newRig(t)
			rg.tree.writeProjects(strings.Replace(rg.tree.projectsText(), "project=p ", "project=q ", 1))
			line, _ := testRecord(t, recOpts{})
			check(t, rg, "an unknown project", good(t, line), brokerwire.CodeUnknownProject)
		})
		t.Run("the floor", func(t *testing.T) {
			rg := newRig(t)
			rg.ptrace = func() ([]byte, error) { return []byte("1\n"), nil }
			line, _ := testRecord(t, recOpts{})
			check(t, rg, "the floor", good(t, line), brokerwire.CodePtraceScope)
		})
		t.Run("folder exists", func(t *testing.T) {
			rg := newRig(t)
			line, rec := testRecord(t, recOpts{})
			launch, _ := rg.folders(rec)
			if err := os.Mkdir(launch, 0o755); err != nil {
				t.Fatal(err)
			}
			check(t, rg, "a folder that exists", good(t, line), brokerwire.CodeFolderExists)
		})
		t.Run("manager refusal", func(t *testing.T) {
			rg := newRig(t)
			line, rec := testRecord(t, recOpts{})
			rg.fake.FailNextStart(rec.Unit.Name, leadunit.ErrUnavailable)
			check(t, rg, "a refused start", good(t, line), brokerwire.CodeUnavailable)
			if msgs := rg.holder(0).wait(t); len(msgs) != 0 {
				t.Errorf("a refused start sent %d messages", len(msgs))
			}
		})
		t.Run("start-lost", func(t *testing.T) {
			rg := newRig(t)
			line, rec := testRecord(t, recOpts{})
			rg.fake.LoseNextStartReply(rec.Unit.Name)
			check(t, rg, "a lost start", good(t, line), brokerwire.CodeStartLost)
			if msgs := rg.holder(0).wait(t); len(msgs) != 0 {
				t.Errorf("a lost start sent %d messages", len(msgs))
			}
		})
	})

	addCase("policy", "StartLostSendsNoSecret", func(t *testing.T) {
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{act: rg.actSpec})
		rg.fake.LoseNextStartReply(rec.Unit.Name)
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
		if msgs := rg.holder(0).wait(t); len(msgs) != 0 {
			t.Errorf("the holder of a lost start received %d messages", len(msgs))
		}
		noMaster(t, rg.ptys[0][1])
		if rg.srv.slaves[rec.Unit.Name] != rg.ptys[0][1] {
			t.Error("the slave of a start that was sent is not held")
		}
	})
}

// fmtSpec writes every member of a spec, its argument vector and its
// environment.
func fmtSpec(spec leadunit.Spec) string {
	return strings.Join(append(append([]string{fmt.Sprintf("%+v", spec)}, spec.Argv...), spec.Env...), "\n")
}
