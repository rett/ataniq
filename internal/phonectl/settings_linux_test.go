package phonectl

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// user is the environment of a made-up user.
type user map[string]string

func (u user) getenv(name string) string { return u[name] }

func newUser(t *testing.T) (user, Places) {
	t.Helper()
	// Not t.TempDir: with the test's name in it a socket's path can be too long.
	base, err := os.MkdirTemp("", "p")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	if base, err = filepath.EvalSymlinks(base); err != nil {
		t.Fatal(err)
	}
	u := user{"HOME": base + "/h", "XDG_RUNTIME_DIR": base + "/r"}
	for _, d := range []string{u["HOME"], u["XDG_RUNTIME_DIR"]} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p, err := FindPlaces(u.getenv)
	if err != nil {
		t.Fatal(err)
	}
	return u, p
}

func made(t *testing.T) Places {
	t.Helper()
	_, p := newUser(t)
	if err := p.Make(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPlaces(t *testing.T) {
	u, p := newUser(t)
	want := Places{
		State: u["HOME"] + "/.local/state/ataniq/phone",
		Ask:   u["XDG_RUNTIME_DIR"] + "/ataniq/phone", Control: u["XDG_RUNTIME_DIR"] + "/ataniq/phone-control",
	}
	if p != want {
		t.Errorf("the places are %+v", p)
	}
	for range 2 {
		if err := p.Make(); err != nil {
			t.Fatal(err)
		}
	}
	for _, folder := range []string{p.State, p.Ask, p.Control} {
		if info, err := os.Lstat(folder); err != nil || info.Mode() != os.ModeDir|0o700 {
			t.Errorf("%s: %v, %v", folder, info, err)
		}
	}
	u["XDG_STATE_HOME"] = u["HOME"] + "/state"
	if p, err := FindPlaces(u.getenv); err != nil || p.State != u["HOME"]+"/state/ataniq/phone" {
		t.Errorf("with a state folder: %+v, %v", p, err)
	}
	for name, change := range map[string]user{
		"no runtime folder": {"HOME": u["HOME"]},
		"no home":           {"XDG_RUNTIME_DIR": u["XDG_RUNTIME_DIR"]},
		"a relative one":    {"HOME": u["HOME"], "XDG_RUNTIME_DIR": "r"},
	} {
		if _, err := FindPlaces(change.getenv); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	gone, err := FindPlaces(user{"HOME": u["HOME"], "XDG_RUNTIME_DIR": u["HOME"] + "/gone"}.getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := gone.Make(); err == nil {
		t.Error("a runtime folder was made up")
	}
}

// Places that another user or an agent could have a hand in are refused, by every
// call that reads or writes there.
func TestUnsafePlaces(t *testing.T) {
	elsewhere := t.TempDir()
	for name, spoil := range map[string]func(Places) error{
		"open to others": func(p Places) error { return os.Chmod(p.State, 0o750) },
		"a link":         func(p Places) error { return errors.Join(os.Remove(p.State), os.Symlink(elsewhere, p.State)) },
		"a file":         func(p Places) error { return errors.Join(os.Remove(p.State), os.WriteFile(p.State, nil, 0o600)) },
		"behind a link": func(p Places) error {
			return errors.Join(os.RemoveAll(filepath.Dir(p.State)), os.Symlink(elsewhere, filepath.Dir(p.State)))
		},
	} {
		p := made(t)
		if err := os.Chmod(elsewhere, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := spoil(p); err != nil {
			t.Fatal(err)
		}
		if err := p.Make(); err == nil {
			t.Errorf("%s: Make took it", name)
		}
		if err := WriteSettings(p.State, good); err == nil {
			t.Errorf("%s: the settings were written", name)
		}
		if _, err := NoticeKey(p.State); err == nil {
			t.Errorf("%s: a key was made", name)
		}
		if left, _ := os.ReadDir(elsewhere); len(left) != 0 {
			t.Fatalf("%s: something was written elsewhere: %v", name, left)
		}
	}
}

var good = Settings{Origin: "https://box.example.test", Port: 8450, Notices: true}

func TestSettings(t *testing.T) {
	p := made(t)
	if _, err := ReadSettings(p.State); !errors.Is(err, ErrNotSetUp) {
		t.Errorf("without settings: %v", err)
	}
	if _, err := ReadSettings(p.State + "/none"); !errors.Is(err, ErrNotSetUp) {
		t.Errorf("without a folder: %v", err)
	}
	for _, s := range []Settings{good, {Origin: "https://other.example.test", Port: 65535}} {
		if err := WriteSettings(p.State, s); err != nil {
			t.Fatal(err)
		}
		if got, err := ReadSettings(p.State); err != nil || got != s {
			t.Errorf("read %+v, %v, want %+v", got, err, s)
		}
	}
	if good.Host() != "box.example.test" {
		t.Errorf("the host is %q", good.Host())
	}
	for _, s := range []Settings{
		{}, {Origin: good.Origin}, {Origin: good.Origin, Port: 443}, {Origin: good.Origin, Port: 65536}, {Origin: good.Origin, Port: -1},
		{Origin: "http://box.example.test", Port: 8450}, {Origin: "https://box.example.test:443", Port: 8450}, {Origin: "https://BOX.example.test", Port: 8450},
	} {
		if err := WriteSettings(p.State, s); err == nil {
			t.Errorf("%+v were written", s)
		}
	}
	if got, err := ReadSettings(p.State); err != nil || got.Port != 65535 {
		t.Errorf("a refusal changed the settings: %+v, %v", got, err)
	}
	left, err := os.ReadDir(p.State)
	if err != nil || len(left) != 1 {
		t.Errorf("the folder has %v, %v", left, err)
	}
	if info, err := left[0].Info(); err != nil || info.Mode() != 0o600 {
		t.Errorf("the file: %v, %v", info, err)
	}
	// One that a loss of power left does not stop the next.
	if err := os.WriteFile(p.State+"/"+settingsName+".new", []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteSettings(p.State, good); err != nil {
		t.Error(err)
	}
}

func TestSettingsFileIsReadStrictly(t *testing.T) {
	p := made(t)
	file := filepath.Join(p.State, settingsName)
	if err := WriteSettings(p.State, good); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	write := func(s string) func() error { return func() error { return os.WriteFile(file, []byte(s), 0o600) } }
	for name, spoil := range map[string]func() error{
		"empty":           write(""),
		"no JSON":         write("x"),
		"an unknown key":  write(strings.Replace(text, "{", `{"more":1,`, 1)),
		"a missing key":   write(strings.Replace(text, `"notices": true`, `"x": 1`, 1)),
		"a double key":    write(strings.Replace(text, `"port": 8450`, `"port": 1,"port": 8450`, 1)),
		"something after": write(text + "{}"),
		"another version": write(strings.Replace(text, `"version": 1`, `"version": 2`, 1)),
		"another address": write(strings.Replace(text, "https:", "http:", 1)),
		"a low port":      write(strings.Replace(text, "8450", "80", 1)),
		"too large":       write(text + strings.Repeat(" ", maxSettings)),
		"open to others":  func() error { return os.Chmod(file, 0o640) },
		"a second name":   func() error { return os.Link(file, p.State+"/second") },
		"a link":          func() error { return errors.Join(os.Rename(file, p.State+"/real"), os.Symlink("real", file)) },
		"a folder":        func() error { return errors.Join(os.Remove(file), os.Mkdir(file, 0o700)) },
	} {
		if err := spoil(); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadSettings(p.State); err == nil || errors.Is(err, ErrNotSetUp) {
			t.Errorf("%s: %v", name, err)
		}
		for _, n := range []string{settingsName, "second", "real"} {
			if err := os.RemoveAll(filepath.Join(p.State, n)); err != nil {
				t.Fatal(err)
			}
		}
		if err := WriteSettings(p.State, good); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCheckOrigin(t *testing.T) {
	for typed, want := range map[string]string{
		"https://box.example.test":      "https://box.example.test",
		"https://Box.Tail1234.ts.net":   "https://box.tail1234.ts.net",
		"HTTPS://box.example.test:443":  "https://box.example.test",
		"https://xn--bcher-kva.example": "https://xn--bcher-kva.example",
		"https://1.example.test":        "https://1.example.test",
	} {
		if got, err := CheckOrigin(typed); err != nil || got != want {
			t.Errorf("%q is %q, %v", typed, got, err)
		}
	}
	for typed, word := range map[string]string{
		"":                                              "https://",
		"box.example.test":                              "https://",
		"http://box.example.test":                       "https://",
		" https://box.example.test":                     "https://",
		"https://":                                      "no name",
		"https://:443":                                  "no name",
		"https://box.example.test/":                     `leave out "/"`,
		"https://box.example.test/app":                  `leave out "/app"`,
		"https://box.example.test?a=b":                  "leave out",
		"https://box.example.test#a":                    "leave out",
		"https://me@box.example.test":                   "user's name",
		"https://box.example.test:8443":                 "port",
		"https://box.example.test:":                     "port",
		"https://box.example.test:443:443":              "port",
		"https://127.0.0.1":                             "number",
		"https://[::1]":                                 "number",
		"https://1.2":                                   "number",
		"https://box.0x7f":                              "number",
		"https://box":                                   "first part",
		"https://localhost":                             "first part",
		"https://b\u00fccher.example":                   "xn--",
		"https://box.example.test.":                     "not a name",
		"https://box..test":                             "not a name",
		"https://-box.test":                             "not a name",
		"https://box_1.example.test":                    "character",
		"https://box.example.test\n":                    "character",
		"https://box.example .test":                     "character",
		`https://box.example.test\evil`:                 "character",
		"https://" + strings.Repeat("a", 64) + ".test":  "not a name",
		"https://" + strings.Repeat("a.", 130) + "test": "too long",
	} {
		got, err := CheckOrigin(typed)
		if err == nil || !strings.Contains(err.Error(), word) || got != "" {
			t.Errorf("%q: %q, %v; the error should say %q", typed, got, err, word)
		}
	}
}

func TestNoticeKey(t *testing.T) {
	p := made(t)
	// Two processes that come first at once get one key.
	var wg sync.WaitGroup
	keys := make([]string, 8)
	for i := range keys {
		wg.Go(func() {
			k, err := NoticeKey(p.State)
			if err != nil {
				t.Error(err)
				return
			}
			keys[i] = k.PublicKeyString()
		})
	}
	wg.Wait()
	for _, k := range keys {
		if k == "" || k != keys[0] {
			t.Fatalf("the keys are %q", keys)
		}
	}
	file := filepath.Join(p.State, noticeKeyName)
	if info, err := os.Lstat(file); err != nil || info.Mode() != 0o600 {
		t.Errorf("the file: %v, %v", info, err)
	}
	if left, _ := os.ReadDir(p.State); len(left) != 1 {
		t.Errorf("the folder has %v", left)
	}
	// A key that is damaged or open to others is refused and not made anew.
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NoticeKey(p.State); err == nil {
		t.Error("a key that others can read was taken")
	}
	if err := errors.Join(os.Chmod(file, 0o600), os.WriteFile(file, []byte("secret-half-a-key"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if _, err := NoticeKey(p.State); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("a damaged key: %v", err)
	}
}
