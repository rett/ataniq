package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/seatnotice"
)

// witnessLine is the fixed line of a notifier that serves the seat alone
// because the host has no witness account.
const witnessLine = "ataniq-seat-notify: witness notices off: the witness user is not a user of this host\n"

// rawCall sends one request payload as a frame and returns the response's
// payload, or nil when the notifier closed the connection with no answer.
func rawCall(t *testing.T, sock, payload string) []byte {
	t.Helper()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	c.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(payload))), payload...))
	b, err := io.ReadAll(c)
	if err != nil && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("the notifier did not close: %v", err)
	}
	if len(b) < 4 {
		return nil
	}
	return b[4:]
}

// cardOpsClosed fails unless each of the seat's operations is closed with no
// answer.
func cardOpsClosed(t *testing.T, r *running, s seatnotice.Subscription) {
	t.Helper()
	for _, req := range []string{
		`{"op":"info"}`, `{"op":"notify","n":1}`,
		`{"op":"subscribe","sub":{"endpoint":"` + s.Endpoint + `","p256dh":"` + s.P256DH + `","auth":"` + s.Auth + `"}}`,
		`{"op":"unsubscribe","endpoint_sha256":"` + seatnotice.EndpointSHA256(s.Endpoint) + `"}`,
	} {
		if b := rawCall(t, r.sock, req); b != nil {
			t.Errorf("%s: answered %q", req, b)
		}
	}
}

// witnessClosed fails unless a witness notice is closed with no answer.
func witnessClosed(t *testing.T, r *running) {
	t.Helper()
	if b := rawCall(t, r.sock, `{"op":"witness","kind":"test"}`); b != nil {
		t.Errorf("a witness notice was answered %q", b)
	}
}

func TestWitnessNotice(t *testing.T) {
	me := uint32(os.Getuid())
	ctx := context.Background()

	t.Run("PayloadIsTheKindOnly", func(t *testing.T) {
		p := newPush(t)
		subs := []seatnotice.Subscription{p.subscription(t, "/p/one"), p.subscription(t, "/p/two")}
		r := startLookup(t, p, users(map[string]uint32{"seat": me + 1, witnessUser: me}, nil), subs, "--witness-notices", "on")
		c := r.client(t)
		for _, k := range seatnotice.WitnessKinds() {
			if sent, err := c.WitnessNotice(ctx, k); err != nil || sent != 2 {
				t.Fatalf("%s: sent %d: %v", k, sent, err)
			}
		}
		seen := p.requests()
		if len(seen) != 2*len(seatnotice.WitnessKinds()) {
			t.Fatalf("%d pushes", len(seen))
		}
		for i, k := range seatnotice.WitnessKinds() {
			for j, path := range []string{"/p/one", "/p/two"} {
				got := seen[2*i+j]
				if got.err != nil || got.path != path || string(got.payload) != `{"w":"`+k+`"}` {
					t.Errorf("%s to %s: %q to %s: %v", k, path, got.payload, got.path, got.err)
				}
			}
		}
		// The log holds the kind and counts, nothing of an endpoint or a key.
		text := r.errout.text()
		if !strings.Contains(text, "ataniq-seat-notify: witness notice reclaim: 2 of 2 pushes accepted, 0 failed, 0 dropped as gone, 0 held back by the hourly bound\n") {
			t.Errorf("the log:\n%s", text)
		}
		if !strings.Contains(text, "ataniq-seat-notify: serving the witness user on the socket, for witness notices only\n") ||
			!strings.Contains(text, "ataniq-seat-notify: serving the seat user on the socket, 2 subscriptions held\n") {
			t.Errorf("the start lines:\n%s", text)
		}
		for _, bad := range []string{p.srv.URL, "/p/one", subs[0].P256DH, subs[0].Auth} {
			if strings.Contains(text, bad) {
				t.Errorf("the log holds %q", bad)
			}
		}
	})

	t.Run("TopicUrgencyTTL", func(t *testing.T) {
		p := newPush(t)
		r := startLookup(t, p, users(map[string]uint32{"seat": me + 1, witnessUser: me}, nil),
			[]seatnotice.Subscription{p.subscription(t, "/p/one")}, "--witness-notices", "on")
		c := r.client(t)
		for _, k := range seatnotice.WitnessKinds() {
			if _, err := c.WitnessNotice(ctx, k); err != nil {
				t.Fatalf("%s: %v", k, err)
			}
		}
		seen := p.requests()
		if len(seen) != len(seatnotice.WitnessKinds()) {
			t.Fatalf("%d pushes", len(seen))
		}
		for i, k := range seatnotice.WitnessKinds() {
			urgency := "high"
			if k == seatnotice.WitnessTest {
				urgency = "normal"
			}
			topic := "witness-" + k
			if len(topic) > 25 {
				t.Errorf("topic %s is %d bytes", topic, len(topic))
			}
			for h, v := range map[string]string{"Topic": topic, "Urgency": urgency, "Ttl": "86400"} {
				if got := seen[i].header.Get(h); got != v {
					t.Errorf("%s: %s %q, want %q", k, h, got, v)
				}
			}
		}
	})

	t.Run("OwnHourlyBudget", func(t *testing.T) {
		// The seat's 30 spent: a witness notice is still sent.
		p := newPush(t)
		n, _, _, _ := testNotifier(t, p)
		if err := n.Subscribe(ctx, p.subscription(t, "/p/one")); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < maxPushesPerHour; i++ {
			if sent, err := n.Notify(ctx, 1); sent != 1 || err != nil {
				t.Fatalf("notify %d: sent %d: %v", i, sent, err)
			}
		}
		if sent, err := n.Notify(ctx, 1); sent != 0 || code(t, err) != codeRateLimited {
			t.Fatalf("the 31st notify: sent %d: %v", sent, err)
		}
		if sent, err := n.Witness(ctx, seatnotice.WitnessReclaim); sent != 1 || err != nil {
			t.Fatalf("a witness notice after the seat's 30: sent %d: %v", sent, err)
		}

		// The witness's 12 spent: rate_limited, and a seat notify is still
		// sent.
		p2 := newPush(t)
		n2, _, lg, _ := testNotifier(t, p2)
		if err := n2.Subscribe(ctx, p2.subscription(t, "/p/one")); err != nil {
			t.Fatal(err)
		}
		if maxWitnessPushesPerHour != 12 {
			t.Errorf("the witness's bound is %d", maxWitnessPushesPerHour)
		}
		for i := 0; i < maxWitnessPushesPerHour; i++ {
			if sent, err := n2.Witness(ctx, seatnotice.WitnessHold); sent != 1 || err != nil {
				t.Fatalf("witness notice %d: sent %d: %v", i, sent, err)
			}
		}
		if sent, err := n2.Witness(ctx, seatnotice.WitnessHold); sent != 0 || code(t, err) != codeRateLimited {
			t.Fatalf("the 13th witness notice: sent %d: %v", sent, err)
		}
		if got := len(p2.requests()); got != maxWitnessPushesPerHour {
			t.Errorf("%d pushes", got)
		}
		if sent, err := n2.Notify(ctx, 2); sent != 1 || err != nil {
			t.Fatalf("a seat notify after the witness's 12: sent %d: %v", sent, err)
		}
		if !strings.Contains(lg.text(), "witness notice hold: 0 of 1 pushes accepted, 0 failed, 0 dropped as gone, 1 held back by the hourly bound\n") {
			t.Errorf("the log:\n%s", lg.text())
		}
	})

	t.Run("ServedOnlyToTheWitnessUser", func(t *testing.T) {
		p := newPush(t)
		s := p.subscription(t, "/p/one")
		// The witness's account is this test's id: witness notices served,
		// card operations closed.
		asked := &nameLog{}
		r := startLookup(t, p, users(map[string]uint32{"seat": me + 1, witnessUser: me}, asked),
			[]seatnotice.Subscription{s}, "--witness-notices", "on")
		if !asked.asked(witnessUser) {
			t.Error("the witness's account was not looked up")
		}
		cardOpsClosed(t, r, s)
		if sent, err := r.client(t).WitnessNotice(ctx, seatnotice.WitnessTest); err != nil || sent != 1 {
			t.Errorf("the witness's notice: %d, %v", sent, err)
		}
		if info, err := r.client(t).Info(ctx); err == nil {
			t.Errorf("the witness's peer read info: %+v", info)
		}

		// The reverse: the seat is this test's id.
		p2 := newPush(t)
		s2 := p2.subscription(t, "/p/one")
		r2 := startLookup(t, p2, users(map[string]uint32{"seat": me, witnessUser: me + 1}, nil), nil, "--witness-notices", "on")
		witnessClosed(t, r2)
		c2 := r2.client(t)
		if err := c2.Subscribe(ctx, s2); err != nil {
			t.Fatal(err)
		}
		if sent, err := c2.NotifySent(ctx, 2); err != nil || sent != 1 {
			t.Errorf("the seat's notify: %d, %v", sent, err)
		}
		if got := p2.requests(); len(got) != 1 || string(got[0].payload) != `{"n":2}` {
			t.Errorf("the push service saw %+v", got)
		}

		// Off, and the flag absent: a witness request from either id is
		// closed, and the witness's account is never looked up.
		for _, extra := range [][]string{{"--witness-notices", "off"}, nil} {
			for _, ids := range []map[string]uint32{{"seat": me, witnessUser: me + 1}, {"seat": me + 1, witnessUser: me}} {
				p3 := newPush(t)
				asked := &nameLog{}
				r3 := startLookup(t, p3, users(ids, asked), []seatnotice.Subscription{p3.subscription(t, "/p/one")}, extra...)
				witnessClosed(t, r3)
				if asked.asked(witnessUser) {
					t.Errorf("%v: the witness's account was looked up", extra)
				}
				if len(p3.requests()) != 0 {
					t.Errorf("%v: a push was sent", extra)
				}
				if strings.Contains(r3.errout.text(), "witness") {
					t.Errorf("%v: the log names the witness:\n%s", extra, r3.errout.text())
				}
			}
		}
	})

	t.Run("UnknownWitnessUserServesSeat", func(t *testing.T) {
		p := newPush(t)
		r := startLookup(t, p, users(map[string]uint32{"seat": me}, nil), nil, "--witness-notices", "on")
		if text := r.errout.text(); !strings.Contains(text, witnessLine) {
			t.Errorf("the log:\n%s", text)
		}
		witnessClosed(t, r)
		c := r.client(t)
		if err := c.Subscribe(ctx, p.subscription(t, "/p/one")); err != nil {
			t.Fatal(err)
		}
		if sent, err := c.NotifySent(ctx, 1); err != nil || sent != 1 {
			t.Errorf("the seat's notify: %d, %v", sent, err)
		}
		witnessClosed(t, r)
		if code := r.stop(); code != 0 {
			t.Errorf("exit %d", code)
		}
	})

	t.Run("SameUserRefused", func(t *testing.T) {
		p := newPush(t)
		dir := shortDir(t)
		keyPath, _ := newKey(t, dir)
		args := func(extra ...string) []string {
			return append([]string{"--socket", filepath.Join(dir, "n.sock"), "--seat-user", "seat", "--vapid-key", keyPath,
				"--subscriptions", filepath.Join(dir, "subscriptions.json"), "--vapid-subject", testSubject}, extra...)
		}
		p.install(t, users(map[string]uint32{"seat": me, witnessUser: me}, nil))
		var errout syncBuffer
		if code := run(ctx, args("--witness-notices", "on"), &errout, func(net.Addr) { t.Error("it served") }); code != 2 {
			t.Errorf("the same user: exit %d", code)
		}
		if got := errout.text(); got != "ataniq-seat-notify: the witness user is the seat user; the notifier serves two different users\n" {
			t.Errorf("the diagnostic %q", got)
		}
		var errout2 syncBuffer
		if code := run(ctx, args("--witness-notices", "yes"), &errout2, func(net.Addr) { t.Error("it served") }); code != 2 {
			t.Errorf("--witness-notices yes: exit %d", code)
		}
		if got := errout2.text(); !strings.Contains(got, "--witness-notices is on or off") || !strings.Contains(got, usageLine) {
			t.Errorf("the diagnostic %q", got)
		}
		if _, err := os.Lstat(filepath.Join(dir, "n.sock")); !os.IsNotExist(err) {
			t.Error("a refused start made the socket")
		}
	})

	t.Run("WitnessUserIsTheUnits", func(t *testing.T) {
		f, err := os.Open(filepath.Join("..", "..", "deploy", "authority-host", "witness", "etc", "systemd", "system", "ataniq-witness.service"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		var got []string
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "User="); ok {
				got = append(got, v)
			}
		}
		if len(got) != 1 || got[0] != witnessUser {
			t.Errorf("the witness unit's User= %q, the command's witnessUser %q", got, witnessUser)
		}
	})

	t.Run("NoSubscriptionsSentZero", func(t *testing.T) {
		p := newPush(t)
		r := startLookup(t, p, users(map[string]uint32{"seat": me + 1, witnessUser: me}, nil), nil, "--witness-notices", "on")
		for _, k := range seatnotice.WitnessKinds() {
			if got := string(rawCall(t, r.sock, `{"op":"witness","kind":"`+k+`"}`)); got != `{"ok":true,"sent":0}` {
				t.Errorf("%s: answered %q", k, got)
			}
		}
		if len(p.requests()) != 0 {
			t.Errorf("%d pushes with no subscription", len(p.requests()))
		}
	})
}
