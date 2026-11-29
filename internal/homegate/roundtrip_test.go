package homegate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/homegate/frame"
)

func bindBody(id string) BindLaunchBody {
	return BindLaunchBody{RequestID: id, Key: Raw(`{"home":"h"}`), Head: Raw(`{"generation":"1"}`),
		PublicDigest: strings.Repeat("a", 64), Role: "lead", Decision: Raw(`null`), Unit: Raw(`{"name":"u"}`),
		ProfileDigest: strings.Repeat("b", 64), BootID: "boot-1", Supersedes: Raw(`null`), RegistryLaunchSeq: 4}
}

func TestRoundTrips(t *testing.T) {
	ctx := context.Background()

	t.Run("Requests", func(t *testing.T) {
		r := newRig(t, nil)
		conn := r.dial()
		if err := conn.Ping(ctx); err != nil {
			t.Fatal(err)
		}
		snap, err := conn.Snapshot(ctx, Raw(`"all"`), "")
		if err != nil || snap.Ledger.Sequence != 3 || snap.Witness.NonceBound {
			t.Fatalf("snapshot %+v, %v", snap, err)
		}
		// A nonce-bound read: the backend derives its challenge from the
		// connection's transcript, and the daemon can recompute it.
		nonce := strings.Repeat("0f", 32)
		snap, err = conn.Snapshot(ctx, Raw(`[{"home":"h"}]`), nonce)
		if err != nil || !snap.Witness.NonceBound {
			t.Fatalf("snapshot with a nonce: %+v, %v", snap, err)
		}
		nb, _ := hex.DecodeString(nonce)
		tr := conn.Transcript()
		h := sha256.New()
		h.Write([]byte("ataniq.homegate.challenge.v1\x00"))
		h.Write(nb)
		h.Write(tr[:])
		if snap.Witness.FreshReceipt != hex.EncodeToString(h.Sum(nil)) {
			t.Fatalf("challenge %s", snap.Witness.FreshReceipt)
		}
		rec, err := conn.BindLaunch(ctx, bindBody("r1"))
		if err != nil || !strings.Contains(string(rec), "r1") {
			t.Fatalf("bind %s, %v", rec, err)
		}
		again, err := conn.BindLaunch(ctx, bindBody("r1"))
		if err != nil || string(again) != string(rec) {
			t.Fatalf("idempotent bind %s, %v", again, err)
		}
		one, err := conn.LookupLaunch(ctx, LookupLaunchRequest{RequestID: "r1"})
		if err != nil || len(one.Records) != 1 || one.Head.Sequence != 1 {
			t.Fatalf("lookup by id %+v, %v", one, err)
		}
		since, limit := Counter(0), Counter(64)
		page, err := conn.LookupLaunch(ctx, LookupLaunchRequest{Since: &since, Limit: &limit})
		if err != nil || len(page.Records) != 0 {
			t.Fatalf("lookup by range %+v, %v", page, err)
		}
	})

	t.Run("Refusals", func(t *testing.T) {
		r := newRig(t, nil)
		conn := r.dial()
		r.backend.err = refuse(CodeBusy, "the lock wait ended", true, 250*time.Millisecond)
		_, err := conn.BindLaunch(ctx, bindBody("r1"))
		var ref *Refusal
		if !errors.As(err, &ref) || !errors.Is(err, &Refusal{Code: CodeBusy}) || !ref.Retry || ref.RetryAfter != 250*time.Millisecond ||
			ref.Detail != "the lock wait ended" {
			t.Fatalf("%v", err)
		}
		// Any other backend error is home-closed, and the connection stays.
		r.backend.err = errors.New("disk on fire at /private/path")
		_, err = conn.Snapshot(ctx, Raw(`"all"`), "")
		if !errors.As(err, &ref) || ref.Code != CodeHomeClosed || strings.Contains(ref.Detail, "private") {
			t.Fatalf("%v", err)
		}
		// A long detail is cut to its bound.
		r.backend.err = refuse(CodeNotHolder, strings.Repeat("d", 1000), false, 0)
		_, err = conn.LookupLaunch(ctx, LookupLaunchRequest{RequestID: "x"})
		if !errors.As(err, &ref) || len(ref.Detail) != MaxDetail {
			t.Fatalf("%v", err)
		}
		r.backend.err = nil
		if err := conn.Ping(ctx); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("BindTimeoutIsBusyAndLateReplyIsIgnored", func(t *testing.T) {
		r := newRig(t, func(c *ServerConfig) { c.BindTimeout = 80 * time.Millisecond })
		r.backend.gate = make(chan struct{})
		conn := r.dial()
		_, err := conn.BindLaunch(ctx, bindBody("slow"))
		var ref *Refusal
		if !errors.As(err, &ref) || ref.Code != CodeBusy || !ref.Retry {
			t.Fatalf("server-side bind deadline: %v", err)
		}
		// A client whose own context ends first leaves the connection usable
		// and drops the answer that comes later.
		r2 := newRig(t, nil)
		r2.backend.gate = make(chan struct{})
		c2 := r2.dial()
		short, cancel := context.WithTimeout(ctx, 60*time.Millisecond)
		defer cancel()
		if _, err := c2.BindLaunch(short, bindBody("late")); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("client deadline: %v", err)
		}
		close(r2.backend.gate)
		time.Sleep(50 * time.Millisecond)
		if err := c2.Ping(ctx); err != nil {
			t.Fatalf("after a late reply: %v", err)
		}
		// The retry with the same request id gets the one stored record.
		rec, err := c2.BindLaunch(ctx, bindBody("late"))
		if err != nil || !strings.Contains(string(rec), "late") || len(r2.backend.bound) != 1 {
			t.Fatalf("%s, %v", rec, err)
		}
	})

	t.Run("RequestValidation", func(t *testing.T) {
		r := newRig(t, nil)
		since, limit, over := Counter(1), Counter(1), Counter(65)
		zero := Counter(0)
		for name, req := range map[string]any{
			"snapshot keys not all or array": SnapshotRequest{Seq: 1, Keys: Raw(`"some"`)},
			"snapshot nonce too short":       SnapshotRequest{Seq: 1, Keys: Raw(`"all"`), Nonce: "abcd"},
			"lookup neither form":            LookupLaunchRequest{Seq: 1},
			"lookup both forms":              LookupLaunchRequest{Seq: 1, RequestID: "a", Since: &since, Limit: &limit},
			"lookup since without limit":     LookupLaunchRequest{Seq: 1, Since: &since},
			"lookup limit over 64":           LookupLaunchRequest{Seq: 1, Since: &since, Limit: &over},
			"lookup limit zero":              LookupLaunchRequest{Seq: 1, Since: &since, Limit: &zero},
			"bind without request id":        BindLaunchRequest{Seq: 1, BindLaunchBody: BindLaunchBody{Key: Raw(`{}`), Head: Raw(`{}`), Decision: Raw(`null`), Unit: Raw(`{}`), Supersedes: Raw(`null`)}},
		} {
			x, tr, done := r.rawReady()
			var kind byte
			switch req.(type) {
			case SnapshotRequest:
				kind = KindSnapshot
			case LookupLaunchRequest:
				kind = KindLookupLaunch
			case BindLaunchRequest:
				kind = KindBindLaunch
			}
			if err := x.send(kind, req); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if ref := r.recvRefused(x, tr); ref.Code != CodeMalformed {
				t.Fatalf("%s: %+v", name, ref)
			}
			x.expectClosed()
			<-done
		}
		if _, other := r.backend.count(); other != 0 {
			t.Fatal("the backend served an invalid request")
		}
	})

	t.Run("ProtocolVersion", func(t *testing.T) {
		r := newRig(t, nil)
		h := r.hello()
		h.ProtoMin, h.ProtoMax = 2, 5
		cs, done := r.serve()
		x := raw{t, cs}
		hb, _ := frame.Marshal(h, frame.MaxFrame)
		x.sendBytes(KindHello, hb)
		f, err := x.recv()
		var ref Refused
		if err != nil || f.Kind != KindRefused || frame.Unmarshal(f.Body, &ref, frame.MaxFrame) != nil ||
			ref.Code != CodeProtoVersion || ref.Retry || ref.HomeSig != "" {
			t.Fatalf("%+v, %v", f, err)
		}
		x.expectClosed()
		wantErr(t, done, ErrUnauthenticated)
		// A peer that does not match the pin gets no version answer at all.
		h.Store = "other"
		hb, _ = frame.Marshal(h, frame.MaxFrame)
		cs, done = r.serve()
		raw{t, cs}.sendBytes(KindHello, hb)
		raw{t, cs}.expectClosed()
		wantErr(t, done, ErrUnauthenticated)
	})

	t.Run("WatchEnds", func(t *testing.T) {
		r := newRig(t, nil)
		conn := r.dial()
		w, err := conn.Watch(ctx, 5, 6)
		if err != nil {
			t.Fatal(err)
		}
		// Only the latest of several unread changes matters.
		for i := 1; i <= 5; i++ {
			r.backend.changes <- Change{Ledger: Counter(i), Launch: 1}
		}
		waitFor(t, "changes delivered", func() bool { return len(r.backend.changes) == 0 })
		time.Sleep(50 * time.Millisecond)
		select {
		case ch := <-w.C():
			if ch.Ledger != 5 {
				t.Fatalf("latest change %+v", ch)
			}
		case <-time.After(time.Second):
			t.Fatal("no change")
		}
		// A second watch on one connection is refused locally.
		if _, err := conn.Watch(ctx, 0, 0); err == nil {
			t.Fatal("a second watch opened")
		}
		// The backend ends the watch: the watch ends with a signed refusal,
		// the connection stays.
		close(r.backend.changes)
		select {
		case _, open := <-w.C():
			if open {
				t.Fatal("watch still open")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("watch did not end")
		}
		var ref *Refusal
		if !errors.As(w.Err(), &ref) || ref.Code != CodeHomeClosed || !ref.Retry {
			t.Fatalf("%v", w.Err())
		}
		if err := conn.Ping(ctx); err != nil {
			t.Fatal(err)
		}
		// A watch the backend refuses.
		r2 := newRig(t, nil)
		r2.backend.err = refuse(CodeActivationOff, "no activation record", false, 0)
		c2 := r2.dial()
		w2, err := c2.Watch(ctx, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-w2.C():
		case <-time.After(2 * time.Second):
			t.Fatal("refused watch stayed open")
		}
		if !errors.Is(w2.Err(), &Refusal{Code: CodeActivationOff}) {
			t.Fatalf("%v", w2.Err())
		}
	})

	t.Run("ConcurrentRequests", func(t *testing.T) {
		r := newRig(t, nil)
		conn := r.dial()
		var wg sync.WaitGroup
		errs := make(chan error, 40)
		for i := 0; i < 40; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- conn.Ping(ctx)
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("CloseEndsPendingRequests", func(t *testing.T) {
		r := newRig(t, nil)
		r.backend.gate = make(chan struct{})
		conn := r.dial()
		res := make(chan error, 1)
		go func() { _, err := conn.BindLaunch(ctx, bindBody("held")); res <- err }()
		<-r.backend.started
		conn.Close()
		select {
		case err := <-res:
			if !errors.Is(err, ErrClosed) {
				t.Fatalf("%v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("pending request survived Close")
		}
		if err := conn.Ping(ctx); !errors.Is(err, ErrClosed) {
			t.Fatalf("%v", err)
		}
		close(r.backend.gate)
	})

	t.Run("ServeOnListener", func(t *testing.T) {
		r := newRig(t, nil)
		l, err := net.Listen("unix", filepath.Join(t.TempDir(), "gate.sock"))
		if err != nil {
			t.Fatal(err)
		}
		sctx, cancel := context.WithCancel(r.ctx)
		served := make(chan error, 1)
		go func() { served <- r.srv.Serve(sctx, l) }()
		nc, err := net.Dial("unix", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		conn, err := r.client(nil).Handshake(ctx, nc)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Ping(ctx); err != nil {
			t.Fatal(err)
		}
		cancel()
		select {
		case err := <-served:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Serve returned %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Serve did not return")
		}
		<-conn.Done()
	})

	t.Run("ConfigChecks", func(t *testing.T) {
		r := newRig(t, nil)
		bad := r.cfg
		bad.HomeSigner = KeySigner(r.otherKey)
		if _, err := NewServer(bad); err == nil {
			t.Error("a signer that does not match the home key was accepted")
		}
		bad = r.cfg
		bad.Cgroup = ""
		if _, err := NewServer(bad); err == nil {
			t.Error("an empty cgroup pin was accepted")
		}
		bad = r.cfg
		bad.Daemon.PublicKey = nil
		if _, err := NewServer(bad); err == nil {
			t.Error("a missing daemon key was accepted")
		}
		if _, err := NewClient(ClientConfig{Identity: r.identity, Signer: KeySigner(r.otherKey), Home: r.home}); err == nil {
			t.Error("a client signer that does not match the identity was accepted")
		}
	})
}
