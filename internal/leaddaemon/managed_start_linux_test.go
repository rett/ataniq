package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/controljournal"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/wire"
)

// The drive's pieces: its codes and words, the deadline, the request ID,
// the binding, the holder's codes, the lost steps and the secret's draw.

const dvProject = "project" // the PK-4 rig's trial is for project/lead

// dvSecrets is the real table, counted.
type dvSecrets struct {
	t                     *launchSecrets
	mu                    sync.Mutex
	draws, reads, forgets int
}

func (s *dvSecrets) draw(h string) ([]byte, error) {
	s.mu.Lock()
	s.draws++
	s.mu.Unlock()
	return s.t.draw(h)
}

func (s *dvSecrets) secret(h string) ([]byte, bool) {
	s.mu.Lock()
	s.reads++
	s.mu.Unlock()
	return s.t.secret(h)
}

func (s *dvSecrets) forget(h string) {
	s.mu.Lock()
	s.forgets++
	s.mu.Unlock()
	s.t.forget(h)
}

func (s *dvSecrets) counts() (int, int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.draws, s.reads, s.forgets
}

func TestManagedStartDrive(t *testing.T) {
	t.Run("SecretDrawnOnlyForTheDrivensStart", func(t *testing.T) {
		r := newMRRig(t)
		role := r.define(dvProject)
		s := &dvSecrets{t: newLaunchSecrets(nil)}
		d := newManagedDrive(&managedDrive{secrets: s, reg: r.reg})
		funcs := d.launcherFuncs(newMRBroker().client(t))
		line := r.record(dvProject)
		for i := 0; i < 3; i++ {
			if _, err := funcs.Launch(line); err != nil {
				t.Fatal(err)
			}
		}
		if n, _, _ := s.counts(); n != 0 {
			t.Fatalf("%d draws for handles of no armed start", n)
		}
		d.arm(role.String())
		for i := 0; i < 3; i++ {
			if _, err := funcs.Launch(line); err != nil {
				t.Fatal(err)
			}
		}
		if n, _, _ := s.counts(); n != 1 {
			t.Fatalf("%d draws, want one for the armed start", n)
		}
		d.arm("other/lead")
		d.disarm("other/lead")
		funcs.Launch(line)
		if n, _, _ := s.counts(); n != 1 {
			t.Fatal("a disarmed role drew")
		}
	})

	t.Run("PtraceFloorRead", func(t *testing.T) {
		for _, bad := range []string{"1\n", "0", "", "2x", "-3", "1000"} {
			if ptraceFloorOK([]byte(bad)) {
				t.Fatalf("%q passes", bad)
			}
		}
		for _, ok := range []string{"2", "2\n", "3\n", "10"} {
			if !ptraceFloorOK([]byte(ok)) {
				t.Fatalf("%q is refused", ok)
			}
		}
		d := newManagedDrive(&managedDrive{ptrace: func() ([]byte, error) { return []byte("1\n"), nil }})
		if err := d.Preflight(mrRole(t, "alpha")); err == nil || err.(*DriveRefusal).Code != codePtraceScope {
			t.Fatalf("Preflight: %v", err)
		}
	})

	t.Run("DeadlineCoversTheLongestLimit", func(t *testing.T) {
		want := (60 + 120 + 30 + sandboxstart.MaxTimeLimitSeconds + 10 + 30) * time.Second
		if startDeadline != want {
			t.Fatalf("startDeadline %s, want %s", startDeadline, want)
		}
	})

	t.Run("LostStepsAreTheSentOnes", func(t *testing.T) {
		for _, c := range []struct {
			err    error
			writes int64
			lost   bool
		}{
			{&pk4ProtocolError{Step: "dial", Err: errors.New("x")}, 0, false},
			{&pk4ProtocolError{Step: "offer", Err: errors.New("x")}, 1, false},
			{&pk4ProtocolError{Step: "hello", Err: errors.New("x")}, 1, false},
			{&pk4HelloError{Err: wire.RefuseAuthFailed}, 1, false},
			{&pk4ProtocolError{Step: "proof", Err: errors.New("x")}, 2, false},
			{pk4ErrNonce, 0, false},
			{&pk4RefusalError{Code: wire.CodeBusy}, 1, false},
			{wire.RefuseBindingMismatch, 1, false},
			{&pk4ProtocolError{Step: "request", Err: errors.New("x")}, 2, true},
			{&pk4ProtocolError{Step: "request", Err: errors.New("x")}, 3, true},
			{&pk4ProtocolError{Step: "response", Err: errors.New("x")}, 3, true},
			{&pk4ProtocolError{Step: "response", Err: context.DeadlineExceeded}, 3, true},
			{&pk4RefusalError{Code: wire.CodeBusy}, 3, true},
			{wire.RefuseAuthFailed, 3, true},
		} {
			if got := statusLost(c.err, c.writes); got != c.lost {
				t.Errorf("%v after %d writes: lost %t, want %t", c.err, c.writes, got, c.lost)
			}
		}
	})

	t.Run("ResultWordsAreTheJournals", func(t *testing.T) {
		for got, want := range map[string]string{
			resultDone: string(controljournal.ResultDone), resultNotDone: string(controljournal.ResultNotDone), resultUncertain: string(controljournal.ResultUncertain),
			codePtraceScope: brokerwire.CodePtraceScope, codePtyLost: brokerwire.CodePtyLost, codeHolderNotLive: brokerwire.CodeHolderNotLive,
			codeNotNewest: brokerwire.CodeNotNewest, codeWorkloadSent: brokerwire.CodeWorkloadSent,
		} {
			if got != want {
				t.Errorf("%q is not %q", got, want)
			}
		}
		for _, code := range []string{codePtraceScope, codePtyLost, codeHolderNotLive, codeNotNewest, codeWorkloadSent} {
			if c, ok := launchCodeOf(fmt.Errorf("x: %w", &client.Refusal{Code: code})); !ok || c != code {
				t.Errorf("%s is not passed on", code)
			}
		}
		if _, ok := launchCodeOf(&client.Refusal{Code: brokerwire.CodeUnavailable}); ok {
			t.Error("another launcher code is passed on")
		}
	})

	t.Run("RequestIDFromTheCard", func(t *testing.T) {
		if got := requestIDOf(strings.Repeat("d5", 32)); got != "6409b5f15be9dda3817d37ae4040a1b1" {
			t.Fatalf("request ID %s", got)
		}
		if requestIDOf(strings.Repeat("d5", 32)) == requestIDOf(strings.Repeat("d6", 32)) {
			t.Fatal("two cards give one request ID")
		}
	})

	t.Run("BindingFromTheRecord", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		line := r.record("alpha")
		rec, err := launchrec.Decode(line)
		if err != nil {
			t.Fatal(err)
		}
		b, err := bindingOf(line)
		if err != nil {
			t.Fatal(err)
		}
		want := wire.LaunchBinding{Role: "alpha/lead", Home: r.id.Authority, BindingID: "bind-alpha",
			Holder: wire.LaunchHolder{Authority: r.id.Authority, Store: launchrec.DaemonStore, Incarnation: r.id.Incarnation},
			Epoch:  1, Intent: rec.LaunchIntent}
		if b != want {
			t.Fatalf("binding %+v, want %+v", b, want)
		}
		if err := b.Validate(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("HolderCodeMapping", func(t *testing.T) {
		for _, c := range []struct{ in, want string }{
			{"gate-silent", "holder-gate-silent"}, {"workload-silent", "workload-silent"},
		} {
			st := wire.StartStatus{Phase: wire.StartRefused, Reason: wire.StartReason(c.in)}
			if got := holderCode(&st, nil); got != c.want {
				t.Errorf("%s: %s, want %s", c.in, got, c.want)
			}
		}
		if got := holderCode(nil, wire.RefuseBuild); got != "holder-build-mismatch" {
			t.Errorf("holder-build-mismatch: %s", got)
		}
		for _, r := range wire.StartReasons() {
			st := wire.StartStatus{Phase: wire.StartRefused, Reason: r}
			want := "holder-" + string(r)
			if r == wire.StartWorkloadSilent {
				want = codeWorkloadSilent
			}
			if got := holderCode(&st, nil); got != want {
				t.Errorf("%s: %s", r, got)
			}
		}
		for r := range pk4KnownRefusals {
			want := "holder-" + string(r)
			if strings.HasPrefix(string(r), "holder-") {
				want = string(r)
			}
			if got := holderCode(nil, r); got != want {
				t.Errorf("%s: %s", r, got)
			}
		}
		for _, code := range []string{wire.CodeDisabled, wire.CodeWrongEpoch, wire.CodeBusy, wire.CodeBadRequest, wire.CodeWriterRefused, wire.CodeWrongLaunch, wire.CodeFenced} {
			if got := holderCode(nil, pk4Refusal(code, false)); got != "holder-"+code {
				t.Errorf("%s: %s", code, got)
			}
		}
		for _, c := range []struct {
			err  error
			want string
		}{
			{pk4Refusal("whatever", false), codeHolderRefused},
			{&pk4RefusalError{Code: pk4UnknownRefusal}, codeHolderRefused},
			{&pk4UnauthenticatedError{Code: wire.CodeBadRequest}, codeHolderRefused},
			{&pk4HelloError{Err: wire.RefuseAuthFailed}, codeHolderPeer},
			{&pk4ProtocolError{Step: "dial", Err: peerRefused("x")}, codeHolderPeer},
			{&pk4ProtocolError{Step: "dial", Err: errors.New("x")}, codeDriveHolderUnreachable},
		} {
			if got := holderCode(nil, c.err); got != c.want {
				t.Errorf("%v: %s, want %s", c.err, got, c.want)
			}
		}
		if got := holderCode(&wire.StartStatus{Phase: wire.StartRefused, Reason: "not-a-reason"}, nil); got != codeHolderRefused {
			t.Errorf("an unknown reason: %s", got)
		}
	})
}
