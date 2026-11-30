package homegate

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/peercred"
)

func TestGate(t *testing.T) {
	// C20: wrong peer UID, cgroup, key or signature. The home closes before it
	// reads a request, and nothing reaches the backend.
	t.Run("WrongUID", func(t *testing.T) {
		r := newRig(t, nil)
		r.peers.Cred.UID = testUID + 1
		cs, done := r.serve()
		// net.Pipe delivers a write only to a reader: the write fails because
		// the home never read it.
		err := raw{t, cs}.sendBytes(KindHello, []byte(`{}`))
		if !errors.Is(err, net.ErrClosed) && !closedLike(err) {
			t.Fatalf("the home read from a peer of the wrong user: %v", err)
		}
		wantErr(t, done, ErrUnauthenticated)
		if ready, other := r.backend.count(); ready+other != 0 {
			t.Fatal("the backend was called")
		}
		// The client sees the same refusal as an unauthenticated close.
		cs, _ = r.serve()
		if _, err := r.client(nil).Handshake(r.ctx, cs); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("client: %v", err)
		}
		// A peer reader that fails refuses the peer too.
		r.peers.Err = peercred.ErrNotUnix
		cs, done = r.serve()
		raw{t, cs}.expectClosed()
		wantErr(t, done, ErrUnauthenticated)
	})

	t.Run("WrongCgroup", func(t *testing.T) {
		for name, mutate := range map[string]func(*peercred.Fake){
			"another unit":        func(p *peercred.Fake) { p.Cred.Cgroup = "/user.slice/user-1001.slice/session-3.scope" },
			"prefix of the unit":  func(p *peercred.Fake) { p.Cred.Cgroup = testCgroup + "/child" },
			"peer gone":           func(p *peercred.Fake) { p.Cred.CgroupErr = peercred.ErrGone },
			"other pid namespace": func(p *peercred.Fake) { p.Cred.CgroupErr = peercred.ErrOtherNamespace },
			"empty group":         func(p *peercred.Fake) { p.Cred.Cgroup = "" },
		} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t, nil)
				mutate(r.peers)
				cs, done := r.serve()
				err := raw{t, cs}.sendBytes(KindHello, []byte(`{}`))
				if !closedLike(err) {
					t.Fatalf("the home read from a peer in the wrong group: %v", err)
				}
				wantErr(t, done, ErrUnauthenticated)
				if ready, other := r.backend.count(); ready+other != 0 {
					t.Fatal("the backend was called")
				}
			})
		}
	})

	t.Run("WrongKey", func(t *testing.T) {
		r := newRig(t, nil)
		// A hello that names another key than the pinned one.
		h := r.hello()
		h.KeyID = KeyID(pubOf(r.otherKey))
		cs, done := r.serve()
		x := raw{t, cs}
		hb, _ := frame.Marshal(h, frame.MaxFrame)
		if err := x.sendBytes(KindHello, hb); err != nil {
			t.Fatal(err)
		}
		x.expectClosed()
		wantErr(t, done, ErrUnauthenticated)
		// The home presents a key other than the pinned one: the client stops
		// before it sends a proof.
		bad := newRig(t, nil)
		bad.home.PublicKey = pubOf(bad.otherKey)
		cs, done = r.serve()
		if _, err := bad.client(nil).Handshake(r.ctx, cs); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("client pinned to another home key: %v", err)
		}
		wantErr(t, done, ErrUnauthenticated)
		if ready, _ := r.backend.count(); ready != 0 {
			t.Fatal("ready was read for a failed handshake")
		}
		// A home signing hello-home with another key than the one it names.
		fake := newRig(t, func(c *ServerConfig) {
			c.HomeKey = pubOf(seedKey(100))
			c.HomeSigner = KeySigner(seedKey(100))
		})
		fake.home.PublicKey = pubOf(fake.homeKey) // the client still pins the real one
		cs, _ = fake.serve()
		if _, err := fake.client(nil).Handshake(fake.ctx, cs); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("client against a home with another key: %v", err)
		}
	})

	t.Run("WrongAuthority", func(t *testing.T) {
		r := newRig(t, nil)
		for name, mutate := range map[string]func(*Hello){
			"authority":   func(h *Hello) { h.Authority = strings.Repeat("c", 64) },
			"store":       func(h *Hello) { h.Store = "other" },
			"empty store": func(h *Hello) { h.Store = "" },
		} {
			h := r.hello()
			mutate(&h)
			cs, done := r.serve()
			x := raw{t, cs}
			hb, _ := frame.Marshal(h, frame.MaxFrame)
			if err := x.sendBytes(KindHello, hb); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			x.expectClosed()
			wantErr(t, done, ErrUnauthenticated)
		}
		// The client refuses a home whose ledger is not the pinned one.
		for name, mutate := range map[string]func(*HomePin){
			"ledger authority": func(p *HomePin) { p.Ledger.Authority = strings.Repeat("e", 64) },
			"ledger id":        func(p *HomePin) { p.Ledger.LedgerID = strings.Repeat("f", 64) },
			"log id":           func(p *HomePin) { p.LogID = strings.Repeat("9", 64) },
		} {
			cs, done := r.serve()
			cl := r.client(func(c *ClientConfig) { mutate(&c.Home) })
			if _, err := cl.Handshake(r.ctx, cs); !errors.Is(err, ErrUnauthenticated) {
				t.Fatalf("%s: client: %v", name, err)
			}
			wantErr(t, done, ErrUnauthenticated)
		}
		if ready, other := r.backend.count(); ready+other != 0 {
			t.Fatal("the backend was called")
		}
	})

	t.Run("BadProof", func(t *testing.T) {
		r := newRig(t, nil)
		for name, proof := range map[string]func(t Transcript) any{
			"another key": func(tr Transcript) any { return proofFor(r.otherKey, tr) },
			"empty":       func(Transcript) any { return HelloProof{} },
			"garbage": func(Transcript) any {
				return HelloProof{ClientSig: "-----BEGIN SSH SIGNATURE-----\nAAAA\n-----END SSH SIGNATURE-----\n"}
			},
			"wrong namespace": func(tr Transcript) any {
				sig, _ := wire.SignNamespace(r.daemonKey, NamespaceHome, tr[:])
				return HelloProof{ClientSig: sig}
			},
			"another message": func(tr Transcript) any {
				sig, _ := wire.SignNamespace(r.daemonKey, NamespaceClient, append(tr[:], 0))
				return HelloProof{ClientSig: sig}
			},
		} {
			cs, done := r.serve()
			x := raw{t, cs}
			o := r.open(x, r.hello())
			if err := x.send(KindHelloProof, proof(o.t)); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			x.expectClosed()
			wantErr(t, done, ErrUnauthenticated)
		}
		if ready, other := r.backend.count(); ready+other != 0 {
			t.Fatal("the backend was called for a bad proof")
		}
	})

	t.Run("TranscriptSwap", func(t *testing.T) {
		r := newRig(t, nil)
		// Connection 1 completes honestly; its proof is a valid signature of
		// the daemon's key, but over connection 1's transcript.
		cs1, _ := r.serve()
		x1 := raw{t, cs1}
		o1 := r.open(x1, r.hello())
		old := proofFor(r.daemonKey, o1.t)
		r.finish(x1, o1)
		// Connection 2 has the same hello, so only the server nonce differs.
		cs2, done := r.serve()
		x2 := raw{t, cs2}
		o2 := r.open(x2, r.hello())
		if o2.t == o1.t || o2.hh.ServerNonce == o1.hh.ServerNonce {
			t.Fatal("two connections share a transcript")
		}
		if err := x2.send(KindHelloProof, old); err != nil {
			t.Fatal(err)
		}
		x2.expectClosed()
		wantErr(t, done, ErrUnauthenticated)

		// The same swap against the client: a home that replays the signed
		// hello-home of an earlier connection to a client with a new nonce.
		first := r.dial()
		_ = first
		cs, hs := net.Pipe()
		go func() {
			defer hs.Close()
			fh := raw{t, hs}
			f, err := fh.recv()
			if err != nil || f.Kind != KindHello {
				return
			}
			// o1's hello-home, verbatim, with its signature over o1's T.
			fh.send(KindHelloHome, o1.hh)
			fh.recv()
		}()
		if _, err := r.client(nil).Handshake(r.ctx, cs); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("a replayed hello-home was accepted: %v", err)
		}
	})

	// C19: two gate connections from one instance.
	t.Run("SupersededRetry", func(t *testing.T) {
		r := newRig(t, nil)
		r.backend.gate = make(chan struct{})
		old := r.dial()
		type outcome struct {
			rec Raw
			err error
		}
		first := make(chan outcome, 1)
		body := BindLaunchBody{RequestID: "req-1", Key: Raw(`{"home":"h"}`), Head: Raw(`{}`), PublicDigest: strings.Repeat("a", 64),
			Role: "lead", Decision: Raw(`null`), Unit: Raw(`{}`), ProfileDigest: strings.Repeat("b", 64), BootID: "boot-1", Supersedes: Raw(`null`)}
		go func() {
			rec, err := old.BindLaunch(context.Background(), body)
			first <- outcome{rec, err}
		}()
		select {
		case id := <-r.backend.started:
			if id != "req-1" {
				t.Fatal(id)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the bind did not start")
		}
		// A newer connection from the same instance: the older is superseded.
		newer := r.dial()
		select {
		case o := <-first:
			if o.rec != nil || !errors.Is(o.err, ErrSuperseded) {
				t.Fatalf("in-flight request on the superseded connection: %s, %v", o.rec, o.err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the superseded connection did not end")
		}
		<-old.Done()
		if !errors.Is(old.Err(), ErrSuperseded) {
			t.Fatalf("old connection ended with %v", old.Err())
		}
		// The retry of the same request id on the new connection gets the
		// stored record, once; nothing was written twice.
		close(r.backend.gate)
		rec, err := newer.BindLaunch(context.Background(), body)
		if err != nil || !bytes.Contains(rec, []byte(`"request_id":"req-1"`)) {
			t.Fatalf("retry: %s, %v", rec, err)
		}
		again, err := newer.BindLaunch(context.Background(), body)
		if err != nil || !bytes.Equal(rec, again) {
			t.Fatalf("second retry: %s, %v", again, err)
		}
		if len(r.backend.bound) != 1 {
			t.Fatalf("%d records stored", len(r.backend.bound))
		}
		// The newer connection was not harmed.
		if err := newer.Ping(context.Background()); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("MaxTwoConnections", func(t *testing.T) {
		r := newRig(t, nil)
		a, _ := r.serve()
		b, _ := r.serve()
		registered := func() int { r.srv.mu.Lock(); defer r.srv.mu.Unlock(); return len(r.srv.conns) }
		waitFor(t, "two registered connections", func() bool { return registered() == 2 })
		// Two connections (even unfinished ones) use the allowance; a third
		// is closed before anything is read.
		third, done := r.serve()
		raw{t, third}.expectClosed()
		wantErr(t, done, ErrUnauthenticated)
		// Room is made when one goes.
		a.Close()
		waitFor(t, "one registered connection", func() bool { return registered() == 1 })
		cs, _ := r.serve()
		conn, err := r.client(nil).Handshake(r.ctx, cs)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		_ = b
	})

	t.Run("StrictDecoders", func(t *testing.T) {
		r := newRig(t, nil)
		good := r.hello()
		gb, _ := frame.Marshal(good, frame.MaxFrame)
		variants := map[string][]byte{
			"unknown member": bytes.Replace(gb, []byte(`{`), []byte(`{"extra":"1",`), 1),
			"missing member": bytes.Replace(gb, []byte(`,"store":"`+testStore+`"`), nil, 1),
			"duplicate member": bytes.Replace(gb, []byte(`"store":"`+testStore+`"`),
				[]byte(`"store":"`+testStore+`","store":"`+testStore+`"`), 1),
			"trailing bytes":      append(append([]byte(nil), gb...), ' '),
			"two documents":       append(append([]byte(nil), gb...), []byte(`{}`)...),
			"counter as number":   bytes.Replace(gb, []byte(`"proto_min":"1"`), []byte(`"proto_min":1`), 1),
			"counter zero padded": bytes.Replace(gb, []byte(`"proto_min":"1"`), []byte(`"proto_min":"01"`), 1),
			"upper-case member":   bytes.Replace(gb, []byte(`"store"`), []byte(`"Store"`), 1),
			"spaces":              bytes.Replace(gb, []byte(`,"`), []byte(`, "`), 1),
			"bad nonce":           bytes.Replace(gb, []byte(good.ClientNonce), []byte(strings.ToUpper(good.ClientNonce)), 1),
			"not json":            []byte(`hello`),
			"empty":               nil,
		}
		for name, body := range variants {
			if bytes.Equal(body, gb) {
				t.Fatalf("%s: the variant did not change the body", name)
			}
			cs, done := r.serve()
			x := raw{t, cs}
			if err := x.sendBytes(KindHello, body); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			x.expectClosed()
			wantErr(t, done, ErrUnauthenticated)
		}
		// A proof frame in place of the hello, and a hello with another
		// version byte, are refused the same way.
		cs, done := r.serve()
		x := raw{t, cs}
		x.send(KindHelloProof, HelloProof{ClientSig: "x"})
		x.expectClosed()
		wantErr(t, done, ErrUnauthenticated)
		cs, done = r.serve()
		cs.SetWriteDeadline(time.Now().Add(time.Second))
		cs.Write(append(binary.BigEndian.AppendUint32(nil, uint32(2+len(gb))), append([]byte{2, KindHello}, gb...)...))
		raw{t, cs}.expectClosed()
		wantErr(t, done, ErrUnauthenticated)
		if ready, other := r.backend.count(); ready+other != 0 {
			t.Fatal("the backend was called")
		}

		// After the handshake, a request with an extra or a missing member is
		// a signed malformed refusal and the connection closes.
		for name, body := range map[string]string{
			"unknown member": `{"extra":"1","seq":"1"}`,
			"missing member": `{}`,
			"counter number": `{"seq":1}`,
		} {
			x, tr, done := r.rawReady()
			if err := x.sendBytes(KindPing, []byte(body)); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			ref := r.recvRefused(x, tr)
			if ref.Code != CodeMalformed || ref.Retry {
				t.Fatalf("%s: %+v", name, ref)
			}
			x.expectClosed()
			<-done
		}
		x2, tr2, done2 := r.rawReady()
		x2.sendBytes(99, []byte(`{"seq":"1"}`))
		if ref := r.recvRefused(x2, tr2); ref.Code != CodeMalformed {
			t.Fatalf("unknown kind: %+v", ref)
		}
		x2.expectClosed()
		<-done2
	})

	t.Run("Oversize", func(t *testing.T) {
		r := newRig(t, nil)
		// Before the handshake the home closes without a reply, having read
		// only the four length bytes (the pipe write of a body would block).
		cs, done := r.serve()
		cs.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if _, err := cs.Write(binary.BigEndian.AppendUint32(nil, 1<<30)); err != nil {
			t.Fatal(err)
		}
		raw{t, cs}.expectClosed()
		wantErr(t, done, ErrUnauthenticated)
		// After it: a signed too-large refusal, then the close. The request
		// limit is 64 KiB even though a snapshot reply may use 256 KiB.
		for _, n := range []uint32{frame.MaxFrame + 1, 1 << 30} {
			x, tr, done := r.rawReady()
			x.nc.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if _, err := x.nc.Write(binary.BigEndian.AppendUint32(nil, n)); err != nil {
				t.Fatal(err)
			}
			ref := r.recvRefused(x, tr)
			if ref.Code != CodeTooLarge || ref.Retry {
				t.Fatalf("%d: %+v", n, ref)
			}
			x.expectClosed()
			<-done
		}
		// A request exactly at the limit is read (and refused as an unknown
		// kind, not as too large).
		x, tr, done := r.rawReady()
		x.sendBytes(99, bytes.Repeat([]byte{' '}, frame.MaxFrame-2))
		if ref := r.recvRefused(x, tr); ref.Code != CodeMalformed {
			t.Fatalf("at the limit: %+v", ref)
		}
		<-done
		// The home builds a reply over its limit: it refuses that request and
		// keeps the connection.
		big := newRig(t, nil)
		big.backend.err = nil
		conn := big.dial()
		huge := Raw(`"` + strings.Repeat("x", frame.MaxFrame) + `"`)
		big.backend.mu.Lock()
		big.backend.bound["huge"] = huge
		big.backend.mu.Unlock()
		_, err := conn.LookupLaunch(context.Background(), LookupLaunchRequest{RequestID: "huge"})
		var ref *Refusal
		if !errors.As(err, &ref) || ref.Code != CodeTooLarge {
			t.Fatalf("oversize reply: %v", err)
		}
		if err := conn.Ping(context.Background()); err != nil {
			t.Fatalf("the connection after an oversize reply: %v", err)
		}
	})

	t.Run("SeqReplay", func(t *testing.T) {
		r := newRig(t, nil)
		ping := func(x raw, seq Counter) {
			t.Helper()
			if err := x.send(KindPing, Ping{seq}); err != nil {
				t.Fatal(err)
			}
		}
		pong := func(x raw, seq Counter) {
			t.Helper()
			f, err := x.recv()
			var p Pong
			if err != nil || f.Kind != KindPong || frame.Unmarshal(f.Body, &p, frame.MaxFrame) != nil || p.Seq != seq {
				t.Fatalf("pong %d: %+v, %v", seq, f, err)
			}
		}
		for name, seqs := range map[string][]Counter{
			"repeat":    {1, 1},
			"lower":     {5, 3},
			"zero":      {0},
			"after gap": {2, 9, 9},
		} {
			x, tr, done := r.rawReady()
			for i, seq := range seqs {
				ping(x, seq)
				if i < len(seqs)-1 {
					pong(x, seq)
					continue
				}
				ref := r.recvRefused(x, tr)
				if ref.Code != CodeMalformed || ref.Seq != seq || ref.Retry {
					t.Fatalf("%s: %+v", name, ref)
				}
			}
			x.expectClosed()
			<-done
		}
		// Rising numbers with gaps are fine.
		x, _, _ := r.rawReady()
		for _, seq := range []Counter{1, 2, 10, 1 << 40} {
			ping(x, seq)
			pong(x, seq)
		}
	})

	t.Run("Keepalive", func(t *testing.T) {
		r := newRig(t, func(c *ServerConfig) { c.KeepaliveEvery = 20 * time.Millisecond })
		cs, _ := r.serve()
		conn, err := r.client(func(c *ClientConfig) { c.KeepaliveTimeout = 250 * time.Millisecond }).Handshake(r.ctx, cs)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		w, err := conn.Watch(context.Background(), 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		// Three times the timeout, kept alive by signed keepalives alone.
		select {
		case <-conn.Done():
			t.Fatalf("a connection with keepalives ended: %v", conn.Err())
		case <-time.After(800 * time.Millisecond):
		}
		// A change is pushed, signed and delivered.
		r.backend.changes <- Change{Ledger: 4, Launch: 9}
		select {
		case ch := <-w.C():
			if ch.Ledger != 4 || ch.Launch != 9 {
				t.Fatalf("change %+v", ch)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no change")
		}

		// A home that falls silent: the client drops the connection once the
		// timeout passes without a frame.
		quiet := newRig(t, func(c *ServerConfig) { c.KeepaliveEvery = time.Hour })
		cs, _ = quiet.serve()
		qc, err := quiet.client(func(c *ClientConfig) { c.KeepaliveTimeout = 120 * time.Millisecond }).Handshake(quiet.ctx, cs)
		if err != nil {
			t.Fatal(err)
		}
		// With no watch open, silence is allowed.
		select {
		case <-qc.Done():
			t.Fatalf("an idle connection without a watch ended: %v", qc.Err())
		case <-time.After(300 * time.Millisecond):
		}
		qw, err := qc.Watch(context.Background(), 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-qc.Done():
			if !errors.Is(qc.Err(), ErrKeepalive) {
				t.Fatalf("ended with %v", qc.Err())
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the silent home was not dropped")
		}
		if _, open := <-qw.C(); open || !errors.Is(qw.Err(), ErrKeepalive) {
			t.Fatalf("watch after the drop: %v", qw.Err())
		}
		// An unsigned or badly signed keepalive is a protocol violation.
		forge := newRig(t, nil)
		fs, ss := net.Pipe()
		go func() {
			defer ss.Close()
			h := raw{t, ss}
			f, _ := h.recv() // hello
			var hello Hello
			frame.Unmarshal(f.Body, &hello, frame.MaxFrame)
			hh := HelloHomeBody{Proto: 1, Ledger: forge.home.Ledger, LogID: forge.home.LogID, HomeKeyID: KeyID(pubOf(forge.homeKey)),
				ServerNonce: strings.Repeat("ab", 32)}
			tr, _ := transcriptOf(f.Body, hh)
			sig, _ := wire.SignNamespace(forge.homeKey, NamespaceHome, tr[:])
			h.send(KindHelloHome, HelloHome{hh, sig})
			h.recv() // proof
			rb := ReadyBody{SessionKeyID: "s", Fence: 1, Witness: WitnessView{State: "active"}}
			msg, _ := readyMessage(tr, rb)
			rsig, _ := wire.SignNamespace(forge.homeKey, NamespaceHome, msg)
			h.send(KindReady, Ready{rb, rsig})
			f, _ = h.recv() // the watch
			var wr WatchRequest
			frame.Unmarshal(f.Body, &wr, frame.MaxFrame)
			kb := KeepaliveBody{Seq: wr.Seq}
			other, _ := replyMessage(tr, wr.Seq+1, kb, frame.MaxFrame) // signed for another seq
			osig, _ := wire.SignNamespace(forge.homeKey, NamespaceReply, other)
			h.send(KindKeepalive, Keepalive{kb, osig})
			h.recv()
		}()
		fc, err := forge.client(nil).Handshake(forge.ctx, fs)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fc.Watch(context.Background(), 0, 0); err != nil {
			t.Fatal(err)
		}
		select {
		case <-fc.Done():
			if !errors.Is(fc.Err(), ErrProtocol) {
				t.Fatalf("forged keepalive: %v", fc.Err())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("a forged keepalive was accepted")
		}
	})

	t.Run("ReadyIsSigned", func(t *testing.T) {
		r := newRig(t, nil)
		// The server's ready verifies under the home key over T ‖ body, and
		// changes to either part break it.
		cs, _ := r.serve()
		x := raw{t, cs}
		o := r.open(x, r.hello())
		rd, tr := r.finish(x, o)
		if rd.SessionKeyID != "session-1" || rd.Fence != 7 || rd.Witness.State != "active" {
			t.Fatalf("ready %+v", rd)
		}
		msg, _ := readyMessage(tr, rd.ReadyBody)
		home := pubOf(r.homeKey)
		if wire.VerifyNamespace(home, NamespaceReply, msg, rd.HomeSig) == nil {
			t.Fatal("ready verified in the reply namespace")
		}
		tampered := rd.ReadyBody
		tampered.Fence++
		tmsg, _ := readyMessage(tr, tampered)
		if wire.VerifyNamespace(home, NamespaceHome, tmsg, rd.HomeSig) == nil {
			t.Fatal("ready verified with another fence")
		}
		other := tr
		other[0] ^= 1
		omsg, _ := readyMessage(other, rd.ReadyBody)
		if wire.VerifyNamespace(home, NamespaceHome, omsg, rd.HomeSig) == nil {
			t.Fatal("ready verified under another transcript")
		}
		// The client records what ready says.
		conn := r.dial()
		if got := conn.Ready(); got.SessionKeyID != "session-1" || got.Fence != 7 {
			t.Fatalf("client ready %+v", got)
		}

		// A home whose ready is unsigned, signed over another transcript or
		// has a changed body is refused by the client.
		for name, forge := range map[string]func(tr Transcript, rb ReadyBody) Ready{
			"unsigned": func(tr Transcript, rb ReadyBody) Ready { return Ready{rb, ""} },
			"other transcript": func(tr Transcript, rb ReadyBody) Ready {
				tr[5] ^= 1
				m, _ := readyMessage(tr, rb)
				s, _ := wire.SignNamespace(r.homeKey, NamespaceHome, m)
				return Ready{rb, s}
			},
			"changed body": func(tr Transcript, rb ReadyBody) Ready {
				m, _ := readyMessage(tr, rb)
				s, _ := wire.SignNamespace(r.homeKey, NamespaceHome, m)
				rb.Fence = 99
				return Ready{rb, s}
			},
			"another key": func(tr Transcript, rb ReadyBody) Ready {
				m, _ := readyMessage(tr, rb)
				s, _ := wire.SignNamespace(r.otherKey, NamespaceHome, m)
				return Ready{rb, s}
			},
			"hello-home signature reused": func(tr Transcript, rb ReadyBody) Ready {
				s, _ := wire.SignNamespace(r.homeKey, NamespaceHome, tr[:])
				return Ready{rb, s}
			},
		} {
			fs, ss := net.Pipe()
			go func() {
				defer ss.Close()
				h := raw{t, ss}
				f, err := h.recv()
				if err != nil {
					return
				}
				hh := HelloHomeBody{Proto: 1, Ledger: r.home.Ledger, LogID: r.home.LogID, HomeKeyID: KeyID(home), ServerNonce: strings.Repeat("cd", 32)}
				tr, _ := transcriptOf(f.Body, hh)
				sig, _ := wire.SignNamespace(r.homeKey, NamespaceHome, tr[:])
				h.send(KindHelloHome, HelloHome{hh, sig})
				if _, err := h.recv(); err != nil {
					return
				}
				h.send(KindReady, forge(tr, ReadyBody{SessionKeyID: "s", Fence: 1, Witness: WitnessView{State: "active"}}))
				h.recv()
			}()
			if _, err := r.client(nil).Handshake(r.ctx, fs); !errors.Is(err, ErrUnauthenticated) {
				t.Fatalf("%s: %v", name, err)
			}
		}
	})

	t.Run("NoReadBeforeProof", func(t *testing.T) {
		r := newRig(t, nil)
		cs, done := r.serve()
		x := raw{t, cs}
		o := r.open(x, r.hello())
		time.Sleep(100 * time.Millisecond)
		if ready, other := r.backend.count(); ready+other != 0 {
			t.Fatal("the backend was called before the proof")
		}
		// A bad proof: still nothing.
		x.send(KindHelloProof, proofFor(r.otherKey, o.t))
		x.expectClosed()
		wantErr(t, done, ErrUnauthenticated)
		if ready, other := r.backend.count(); ready+other != 0 {
			t.Fatal("the backend was called for a bad proof")
		}
		// A client that never sends a proof is dropped at the handshake
		// deadline without a backend call.
		slow := newRig(t, func(c *ServerConfig) { c.HandshakeTimeout = 150 * time.Millisecond })
		cs, done = slow.serve()
		x = raw{t, cs}
		slow.open(x, slow.hello())
		x.expectClosed()
		wantErr(t, done, ErrUnauthenticated)
		if ready, other := slow.backend.count(); ready+other != 0 {
			t.Fatal("the backend was called for an unfinished handshake")
		}
		// The honest proof reads exactly once, after it is verified.
		cs, _ = r.serve()
		x = raw{t, cs}
		o = r.open(x, r.hello())
		if ready, _ := r.backend.count(); ready != 0 {
			t.Fatal("the witness was read before the proof")
		}
		r.finish(x, o)
		if ready, _ := r.backend.count(); ready != 1 {
			t.Fatalf("%d witness reads for one handshake", ready)
		}
		// A backend that refuses the witness read ends the connection with a
		// signed refusal in place of ready.
		r.backend.mu.Lock()
		r.backend.readyFn = func(ctx context.Context) error { return refuse(CodeWitnessStale, "no fresh view", true, time.Second) }
		r.backend.mu.Unlock()
		cs, done = r.serve()
		x = raw{t, cs}
		o = r.open(x, r.hello())
		x.send(KindHelloProof, proofFor(r.daemonKey, o.t))
		ref := r.recvRefused(x, o.t)
		if ref.Code != CodeWitnessStale || !ref.Retry || ref.RetryAfterMS != 1000 {
			t.Fatalf("%+v", ref)
		}
		<-done
		_, err := r.client(nil).Handshake(r.ctx, func() net.Conn { c, _ := r.serve(); return c }())
		var rf *Refusal
		if !errors.As(err, &rf) || rf.Code != CodeWitnessStale {
			t.Fatalf("client: %v", err)
		}
	})

	// C28: the daemon root was restored, so its incarnation is new.
	t.Run("RestoredIncarnationRefused", func(t *testing.T) {
		r := newRig(t, nil)
		restored := r.identity
		restored.Incarnation = "incarnation-2"
		cl, err := NewClient(ClientConfig{Identity: restored, Signer: KeySigner(r.daemonKey), Home: r.home})
		if err != nil {
			t.Fatal(err)
		}
		cs, done := r.serve()
		if _, err := cl.Handshake(r.ctx, cs); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("restored daemon: %v", err)
		}
		wantErr(t, done, ErrUnauthenticated)
		if ready, other := r.backend.count(); ready+other != 0 {
			t.Fatal("the backend was called for a restored incarnation")
		}
		// The home side of the same event: a client pinned to the old ledger
		// incarnation refuses a home whose ledger has a new one.
		cs, done = r.serve()
		newHome := r.client(func(c *ClientConfig) { c.Home.Ledger.Incarnation = "ledger-incarnation-0" })
		if _, err := newHome.Handshake(r.ctx, cs); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("ledger incarnation: %v", err)
		}
		wantErr(t, done, ErrUnauthenticated)
		// The unchanged identity still connects.
		conn := r.dial()
		if err := conn.Ping(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
}
