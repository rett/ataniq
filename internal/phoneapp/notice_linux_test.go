package phoneapp

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/webpush"
)

const apple = "https://web.push.apple.com/Qabc"

// service stands for the push services. It answers with the status of the
// path, or 201.
type service struct {
	status map[string]int
	got    chan *http.Request
}

func (s *service) RoundTrip(r *http.Request) (*http.Response, error) {
	code := http.StatusCreated
	if c := s.status[r.URL.String()]; c != 0 {
		code = c
	}
	s.got <- r
	header := http.Header{}
	if code == http.StatusTemporaryRedirect {
		header.Set("Location", "https://evil.test/")
	}
	return &http.Response{StatusCode: code, Header: header, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

func noticeWorld(t *testing.T) (*world, *service) {
	t.Helper()
	key, err := webpush.GenerateVAPIDKey()
	if err != nil {
		t.Fatal(err)
	}
	s := &service{status: map[string]int{}, got: make(chan *http.Request, 20)}
	return newWorld(t, &Notices{
		File: filepath.Join(t.TempDir(), "phones.json"), Key: key, Subject: "mailto:nobody@example.test", Client: &http.Client{Transport: s},
	}), s
}

func phoneKeys(t *testing.T) (p256dh, auth string) {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return b64.EncodeToString(key.PublicKey().Bytes()), b64.EncodeToString(make([]byte, 16))
}

func (b *browser) noticesOn(endpoint string) int {
	p, a := phoneKeys(b.w.t.(*testing.T))
	return b.post("/notices/on", "endpoint", endpoint, "p256dh", p, "auth", a).Code
}

func TestSubscriptions(t *testing.T) {
	w, _ := noticeWorld(t)
	b, _ := w.signedIn()
	file := w.cfg.Notices.File
	has(t, b.get("/").Body.String(), `data-key="`+w.cfg.Notices.Key.PublicKeyString()+`"`)
	for _, endpoint := range []string{
		"", "web.push.apple.com", "http://web.push.apple.com/a", "https://evil.test/a", "https://127.0.0.1/a", "https://localhost/a",
		"https://web.push.apple.com.evil.test/a", "https://evil.test/web.push.apple.com", "https://x.push.apple.com/a",
		"https://web.push.apple.com@evil.test/a", "https://me@web.push.apple.com/a", "https://web.push.apple.com:8443/a",
		"https://web.push.apple.com:443/a", "https://web.push.apple.com./a", `https://web.push.apple.com\@evil.test/a`, "https://WEB.push.apple.com/a",
		"https://web.push.apple.com/a#b", "https://web.push.apple.com/\r\nX: y", "https://web.push.apple.com/" + strings.Repeat("a", maxEndpoint),
	} {
		if code := b.noticesOn(endpoint); code != http.StatusBadRequest {
			t.Errorf("the address %.60q: %d", endpoint, code)
		}
	}
	p, a := phoneKeys(t)
	for _, keys := range [][2]string{{"", a}, {p, ""}, {p[:20], a}, {p, a + "AAAA"}, {"!", a}, {strings.Repeat("B", 87), a}} {
		if rec := b.post("/notices/on", "endpoint", apple, "p256dh", keys[0], "auth", keys[1]); rec.Code != http.StatusBadRequest {
			t.Errorf("the keys %q: %d", keys, rec.Code)
		}
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refusal wrote the file: %v", err)
	}

	if code := b.noticesOn(apple); code != http.StatusNoContent {
		t.Fatalf("on: %d", code)
	}
	if info, err := os.Stat(file); err != nil || info.Mode() != 0o600 {
		t.Errorf("the file: %v %v", info, err)
	}
	b.noticesOn(apple)
	if n := len(w.app.push.phones); n != 1 {
		t.Errorf("one phone is there %d times", n)
	}
	for i := range maxPhones + 2 {
		b.noticesOn("https://fcm.googleapis.com/fcm/send/" + strings.Repeat("x", i+1))
	}
	if n := len(w.app.push.phones); n != maxPhones {
		t.Errorf("there are %d phones", n)
	}
	b.noticesOn(apple)
	old := len(w.app.push.phones)
	if n := len(w.restart().push.phones); n != old {
		t.Errorf("after a restart there are %d phones, want %d", n, old)
	}
	b, _ = w.signedIn()
	if rec := b.post("/notices/off", "endpoint", apple); rec.Code != http.StatusNoContent || len(w.app.push.phones) != old-1 {
		t.Errorf("off: %d, %d phones", rec.Code, len(w.app.push.phones))
	}
	if left, _ := os.ReadDir(filepath.Dir(file)); len(left) != 1 {
		t.Errorf("the folder has %v", left)
	}
	if strings.Contains(w.logText(), "push.apple.com") {
		t.Error("the address of a phone is in the log")
	}
}

func TestSubscriptionFile(t *testing.T) {
	w, _ := noticeWorld(t)
	file := w.cfg.Notices.File
	dir := filepath.Dir(file)
	for name, make := range map[string]func() error{
		"open to others": func() error { return errors.Join(os.WriteFile(file, []byte("[]"), 0o600), os.Chmod(file, 0o640)) },
		"a link": func() error {
			return errors.Join(os.WriteFile(dir+"/real", []byte("[]"), 0o600), os.Symlink(dir+"/real", file))
		},
		"a folder":        func() error { return os.Mkdir(file, 0o700) },
		"not JSON":        func() error { return os.WriteFile(file, []byte("x"), 0o600) },
		"another address": func() error { return os.WriteFile(file, []byte(`[{"endpoint":"https://evil.test/a"}]`), 0o600) },
		"too large":       func() error { return os.WriteFile(file, []byte(strings.Repeat(" ", maxPushFile+1)), 0o600) },
	} {
		if err := make(); err != nil {
			t.Fatal(err)
		}
		if _, err := New(w.cfg); err == nil {
			t.Errorf("a file that is %s was taken", name)
		}
		if err := os.RemoveAll(file); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTestNotice(t *testing.T) {
	w, s := noticeWorld(t)
	if phones, taken, err := w.app.TestNotice(t.Context()); phones != 0 || taken != 0 || err != nil {
		t.Errorf("without a phone: %d, %d, %v", phones, taken, err)
	}
	failing := "https://fcm.googleapis.com/fcm/send/failing"
	s.status[failing] = http.StatusInternalServerError
	b, _ := w.signedIn()
	b.noticesOn(apple)
	b.noticesOn(failing)
	lost, _ := w.signedIn()
	lost.noticesOn("https://web.push.apple.com/lost")
	keys, _ := w.keys.Keys()
	if err := w.keys.RevokeKeys([]string{keys[1].ID}, w.now); err != nil {
		t.Fatal(err)
	}
	if phones, taken, err := w.app.TestNotice(t.Context()); phones != 2 || taken != 1 || err != nil {
		t.Errorf("%d phones, %d taken, %v", phones, taken, err)
	}
	for range 2 {
		// A test must not take the place of a notice about a question.
		if r := <-s.got; r.Header.Get("Topic") != "test" || r.URL.Path == "/lost" {
			t.Errorf("sent to %s with the topic %q", r.URL, r.Header.Get("Topic"))
		}
	}
	if strings.Contains(w.logText(), "https://") {
		t.Errorf("the log has an address: %s", w.logText())
	}

	if err := w.app.ForgetNotices(keys[1].ID); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(w.cfg.Notices.File); err != nil || strings.Contains(string(data), "lost") || !strings.Contains(string(data), apple) {
		t.Errorf("the file after a phone was forgotten: %s %v", data, err)
	}

	w.cfg.Notices = nil
	w.restart()
	if _, _, err := w.app.TestNotice(t.Context()); !errors.Is(err, ErrNoNotices) {
		t.Errorf("without notices: %v", err)
	}
	if err := w.app.ForgetNotices(keys[1].ID); err != nil {
		t.Errorf("forgetting without notices: %v", err)
	}
}

func TestNotices(t *testing.T) {
	w, s := noticeWorld(t)
	b, _ := w.signedIn()
	gone, moved := "https://fcm.googleapis.com/fcm/send/gone", "https://updates.push.services.mozilla.com/wpush/v2/moved"
	s.status[gone], s.status[moved] = http.StatusGone, http.StatusTemporaryRedirect
	for _, endpoint := range []string{gone, moved, apple} {
		if code := b.noticesOn(endpoint); code != http.StatusNoContent {
			t.Fatal(endpoint, code)
		}
	}
	lost, _ := w.signedIn() // another phone
	lost.noticesOn("https://web.push.apple.com/lost")
	keys, _ := w.keys.Keys()
	if err := w.keys.RevokeKeys([]string{keys[1].ID}, w.now); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.app.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	sent := func(want ...string) {
		t.Helper()
		for _, endpoint := range want {
			select {
			case r := <-s.got:
				if r.URL.String() != endpoint || r.Header.Get("Topic") != "questions" || r.Header.Get("Content-Encoding") != "aes128gcm" {
					t.Errorf("sent to %s, want %s", r.URL, endpoint)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("nothing was sent to %s", endpoint)
			}
		}
	}
	// The gap is the last timer that Run took. The others are of the questions.
	gapOver := func(questions int) {
		t.Helper()
		for range 1000 {
			w.mu.Lock()
			if len(w.gaps) > questions {
				c := w.gaps[len(w.gaps)-1]
				w.gaps = w.gaps[:len(w.gaps)-1]
				w.mu.Unlock()
				c <- time.Time{}
				return
			}
			w.mu.Unlock()
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("there was no gap")
	}

	w.ask("notes", "Bash", `{"command":"one"}`)
	sent(gone, moved, apple)
	gapOver(1)
	for range 1000 { // the service said that the first one is gone
		w.app.push.mu.Lock()
		n := len(w.app.push.phones)
		w.app.push.mu.Unlock()
		if n == 3 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	w.ask("notes", "Bash", `{"command":"two"}`)
	sent(moved, apple)
	select {
	case r := <-s.got:
		t.Errorf("sent to %s as well", r.URL)
	case <-time.After(50 * time.Millisecond):
	}
	data, err := os.ReadFile(w.cfg.Notices.File)
	if err != nil || strings.Contains(string(data), "gone") {
		t.Errorf("the phone that is gone is in the file (%v)", err)
	}
	if got := w.logText(); strings.Contains(got, "https://") || !strings.Contains(got, "a notice could not be sent") {
		t.Errorf("the log: %s", got)
	}
}
