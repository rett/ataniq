package phoneapp

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"ataniq/internal/localask"
	"ataniq/internal/webpush"
)

const (
	maxPhones   = 10
	maxPushFile = 64 << 10
	maxEndpoint = 2048
	noticeGap   = 30 * time.Second // so that an agent cannot ring without end
)

// pushHosts are the push services of the browsers on phones, by their whole
// names: Safari, Chrome and those made from it, Firefox. A subscription is an
// address that the page chose, and the app sends to no other.
var pushHosts = []string{"web.push.apple.com", "fcm.googleapis.com", "updates.push.services.mozilla.com"}

// Notices is what the notices need.
type Notices struct {
	// File keeps the subscriptions. Its folder is there and is the user's alone.
	File string
	// Key and Subject name the sender to the push service. Subject is a
	// mailto: or https: address, and the push service sees it.
	Key     *webpush.VAPIDKey
	Subject string
	Client  *http.Client
}

// phone is one subscription. Key is the display id of the passkey whose session
// made it.
type phone struct {
	Endpoint string `json:"endpoint"`
	P256dh   []byte `json:"p256dh"`
	Auth     []byte `json:"auth"`
	Key      string `json:"key"`
}

// push holds the subscriptions.
type push struct {
	key    string // as a browser takes it
	file   string
	sender *webpush.Sender

	mu     sync.Mutex
	phones []phone // oldest first
}

func newPush(n Notices, now func() time.Time) (*push, error) {
	sender, err := webpush.NewSender(webpush.Config{
		Key: n.Key, Subject: n.Subject, Client: n.Client, Hosts: webpush.AllowHosts(pushHosts...), Now: now,
	})
	if err != nil {
		return nil, err
	}
	p := &push{key: n.Key.PublicKeyString(), file: n.File, sender: sender}
	data, err := readPrivate(n.File)
	if errors.Is(err, fs.ErrNotExist) {
		return p, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &p.phones)
	}
	if err == nil && slices.ContainsFunc(p.phones, func(t phone) bool { return !t.good() }) {
		err = errors.New("it holds something that is not a phone")
	}
	if err != nil {
		return nil, fmt.Errorf("phoneapp: the file of the notices %s cannot be used: %w", n.File, err)
	}
	return p, nil
}

// good checks the form of a subscription and that it goes to a push service.
func (t phone) good() bool {
	u, err := url.Parse(t.Endpoint)
	if err != nil || len(t.Endpoint) > maxEndpoint || u.Scheme != "https" || u.User != nil ||
		strings.Contains(t.Endpoint, "#") || !slices.Contains(pushHosts, u.Host) {
		return false
	}
	_, err = ecdh.P256().NewPublicKey(t.P256dh)
	return err == nil && len(t.Auth) == 16
}

func (t phone) same(o phone) bool {
	return t.Endpoint == o.Endpoint && t.Key == o.Key && bytes.Equal(t.P256dh, o.P256dh) && bytes.Equal(t.Auth, o.Auth)
}

// readPrivate reads a file that is only this user's.
func readPrivate(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || info.Mode() != 0o600 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 {
		return nil, errors.New("it is not a file of this user alone with the mode 0600")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPushFile+1))
	if err == nil && len(data) > maxPushFile {
		err = errors.New("it is too large")
	}
	return data, err
}

// change edits the subscriptions. The new file takes the old one's place in one
// step, and if that fails nothing changes.
func (p *push) change(edit func([]phone) []phone) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	phones := edit(slices.Clone(p.phones))
	if slices.EqualFunc(phones, p.phones, phone.same) {
		return nil
	}
	data, err := json.MarshalIndent(phones, "", "  ")
	if err != nil {
		return err
	}
	// CreateTemp makes a new file with the mode 0600.
	f, err := os.CreateTemp(filepath.Dir(p.file), filepath.Base(p.file)+".new-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), p.file)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	p.phones = phones
	return nil
}

func without(phones []phone, endpoint string) []phone {
	return slices.DeleteFunc(phones, func(t phone) bool { return t.Endpoint == endpoint })
}

func (a *App) noticesOn(w http.ResponseWriter, r *http.Request, s session) {
	in, ok := sent(r, "p256dh", "auth")
	if a.push == nil || !ok {
		http.Error(w, "Notices cannot be turned on here.", http.StatusBadRequest)
		return
	}
	t := phone{Endpoint: r.PostForm.Get("endpoint"), P256dh: in[0], Auth: in[1], Key: s.key}
	if !t.good() {
		a.log(r, "a subscription for notices was refused")
		http.Error(w, "Notices do not work with this browser.", http.StatusBadRequest)
		return
	}
	a.changePhones(w, func(phones []phone) []phone {
		if slices.ContainsFunc(phones, t.same) {
			return phones
		}
		phones = append(without(phones, t.Endpoint), t)
		return phones[max(0, len(phones)-maxPhones):]
	})
}

func (a *App) noticesOff(w http.ResponseWriter, r *http.Request, _ session) {
	if a.push == nil {
		http.Error(w, "There are no notices here.", http.StatusBadRequest)
		return
	}
	endpoint := r.PostForm.Get("endpoint")
	a.changePhones(w, func(phones []phone) []phone { return without(phones, endpoint) })
}

func (a *App) changePhones(w http.ResponseWriter, edit func([]phone) []phone) {
	if err := a.push.change(edit); err != nil {
		a.cfg.Log("the file of the notices cannot be written: " + err.Error())
		http.Error(w, "This could not be saved. Try again later.", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Run sends a notice when a new question waits, until ctx ends. Without notices
// it only waits.
func (a *App) Run(ctx context.Context) {
	known := map[string]bool{}
	for {
		changed := a.cfg.Questions.Changed()
		open := a.cfg.Questions.List()
		now, news := map[string]bool{}, false
		for _, p := range open {
			now[p.ID] = true
			news = news || !known[p.ID]
		}
		known = now
		var gap <-chan time.Time
		if news && a.push != nil {
			a.notify(ctx, len(open))
			gap, changed = a.cfg.Clock.After(noticeGap), nil
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-gap:
		}
	}
}

// notify tells every phone how many questions wait, and nothing else.
func (a *App) notify(ctx context.Context, count int) {
	a.send(ctx, count, webpush.Options{TTL: localask.Wait, Urgency: webpush.UrgencyHigh, Topic: "questions"})
}

// send sends a number to every phone. It returns how many phones have notices
// and for how many of them the push service took this one.
func (a *App) send(ctx context.Context, count int, o webpush.Options) (phones, taken int) {
	a.push.mu.Lock()
	list := slices.Clone(a.push.phones)
	a.push.mu.Unlock()
	if len(list) == 0 {
		return 0, 0
	}
	payload := fmt.Appendf(nil, `{"n":%d}`, count)
	good := a.goodKeys()
	for _, t := range list {
		if _, ok := good[t.Key]; !ok {
			continue // its passkey is revoked
		}
		phones++
		err := a.push.sender.Send(ctx, webpush.Subscription{Endpoint: t.Endpoint, P256dh: t.P256dh, Auth: t.Auth}, payload, o)
		if err == nil {
			taken++
		}
		if errors.Is(err, webpush.ErrGone) {
			err = a.push.change(func(phones []phone) []phone { return without(phones, t.Endpoint) })
		}
		if err != nil {
			a.cfg.Log("a notice could not be sent: " + err.Error())
		}
	}
	return phones, taken
}

// ErrNoNotices is the error for an App without [Config.Notices].
var ErrNoNotices = errors.New("phoneapp: notices are off")

// testLife is short, because a test that comes late only confuses.
const testLife = 5 * time.Minute

// TestNotice sends every phone a notice that says it is a test. It returns how
// many phones have notices and for how many of them the push service took it,
// which does not say that the phone has shown it.
func (a *App) TestNotice(ctx context.Context) (phones, taken int, err error) {
	if a.push == nil {
		return 0, 0, ErrNoNotices
	}
	phones, taken = a.send(ctx, 0, webpush.Options{TTL: testLife, Urgency: webpush.UrgencyHigh, Topic: "test"})
	return phones, taken, ctx.Err()
}

// ForgetNotices deletes the addresses for notices that the passkey with this id
// left. Revoke the passkey first: a live session could bring them back.
func (a *App) ForgetNotices(key string) error {
	if a.push == nil {
		return nil
	}
	return a.push.change(func(phones []phone) []phone {
		return slices.DeleteFunc(phones, func(t phone) bool { return t.Key == key })
	})
}
