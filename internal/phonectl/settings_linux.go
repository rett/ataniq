package phonectl

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"ataniq/internal/webpush"
)

const (
	settingsName    = "settings.json"
	settingsVersion = 1
	maxSettings     = 4 << 10

	noticeKeyName = "notice.key"
	maxNoticeKey  = 4 << 10
)

// ErrNotSetUp means that there are no settings yet.
var ErrNotSetUp = errors.New("the phone is not set up")

// Settings are what the user chose for the phone service, which reads them when
// it starts.
type Settings struct {
	// Origin is the address of the app, as CheckOrigin returns it.
	Origin string
	// Port is where the service listens on 127.0.0.1, for the proxy.
	Port int
	// Notices says that the service may send notices over the push services of
	// the phones' browsers.
	Notices bool
}

// Host is the name in the origin.
func (s Settings) Host() string { return strings.TrimPrefix(s.Origin, scheme) }

type settingsFile struct {
	Version int    `json:"version"`
	Origin  string `json:"origin"`
	Port    int    `json:"port"`
	Notices bool   `json:"notices"`
}

func (f settingsFile) bytes() []byte {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		panic(err) // text, numbers and a bool
	}
	return append(b, '\n')
}

// Check refuses settings that the service could not use.
func (s Settings) Check() error {
	origin, err := CheckOrigin(s.Origin)
	if err != nil {
		return err
	}
	if origin != s.Origin {
		return fmt.Errorf("the address %q is written %q", s.Origin, origin)
	}
	if s.Port < 1024 || s.Port > 65535 {
		return fmt.Errorf("the port %d cannot be used: choose one from 1024 to 65535", s.Port)
	}
	return nil
}

// ReadSettings reads the settings in [Places.State]. Without any the error is
// [ErrNotSetUp].
func ReadSettings(folder string) (Settings, error) {
	data, err := readFile(folder, settingsName, maxSettings)
	if errors.Is(err, fs.ErrNotExist) {
		return Settings{}, ErrNotSetUp
	}
	if err != nil {
		return Settings{}, fmt.Errorf("the settings of the phone cannot be read: %w", err)
	}
	p := path.Join(folder, settingsName)
	// The version first and alone, because another one can have another form.
	var by struct{ Version int }
	if json.Unmarshal(data, &by) == nil && by.Version != settingsVersion {
		return Settings{}, fmt.Errorf("%s has version %d, and this Ataniq reads version %d", p, by.Version, settingsVersion)
	}
	var f settingsFile
	err = json.Unmarshal(data, &f)
	// Written again it must give the same bytes. That refuses an unknown, a
	// missing and a double key.
	if err == nil && !bytes.Equal(f.bytes(), data) {
		err = errors.New("it is not what Ataniq wrote")
	}
	s := Settings{Origin: f.Origin, Port: f.Port, Notices: f.Notices}
	if err == nil {
		err = s.Check()
	}
	if err != nil {
		return Settings{}, fmt.Errorf("%s cannot be used: %w", p, err)
	}
	return s, nil
}

// WriteSettings checks the settings and puts them in the place of the old ones.
// The folder is [Places.State], which [Places.Make] made.
func WriteSettings(folder string, s Settings) error {
	if err := s.Check(); err != nil {
		return err
	}
	return writeFile(folder, settingsName, settingsFile{settingsVersion, s.Origin, s.Port, s.Notices}.bytes(), true)
}

const scheme = "https://"

// CheckOrigin checks the address that a user typed for the app, https://NAME,
// and returns it as a browser writes it: in small letters and without :443. The
// error is for the user.
func CheckOrigin(typed string) (string, error) {
	origin := strings.ToLower(typed)
	rest, ok := strings.CutPrefix(origin, scheme)
	if !ok {
		return "", fmt.Errorf("the address must begin with %s, because a phone makes a passkey for no other", scheme)
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		return "", fmt.Errorf("the address must end after the name: leave out %q", rest[i:])
	}
	if strings.Contains(rest, "@") {
		return "", errors.New("the address must not have a user's name in it")
	}
	if strings.HasPrefix(rest, "[") {
		return "", errNumber
	}
	name, port, has := strings.Cut(rest, ":")
	if has && port != "443" {
		return "", errors.New("the address must not have a port: the phone comes to the usual one, 443, and your proxy passes it on to the port of the service")
	}
	if err := checkHost(name); err != nil {
		return "", err
	}
	return scheme + name, nil
}

var errNumber = errors.New("the address has a number in the place of a name, and a phone makes a passkey only for a name")

func checkHost(name string) error {
	if name == "" {
		return errors.New("the address has no name: it looks like https://box.example.net")
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '.':
		case r > 0x7f:
			return errors.New("the name in the address has a letter that is not a to z: write the name in the form that begins with xn--")
		default:
			return fmt.Errorf("the name in the address has the character %q: only a-z, 0-9, - and . can be there", r)
		}
	}
	labels := strings.Split(name, ".")
	for _, l := range labels {
		if l == "" || len(l) > 63 || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
			return fmt.Errorf("%q is not a name that a computer can have", name)
		}
	}
	// A browser takes a name whose last part is a number for an address.
	if last := labels[len(labels)-1]; last[0] >= '0' && last[0] <= '9' {
		return errNumber
	}
	if len(labels) < 2 {
		return fmt.Errorf("%q is only the first part of a name: use the whole one, like box.example.net", name)
	}
	if len(name) > 253 {
		return errors.New("the name in the address is too long")
	}
	return nil
}

// NoticeKey returns the key that names this computer to the push services. The
// first call makes it. Phones that have notices on know it, so a new one would
// end their notices.
func NoticeKey(folder string) (*webpush.VAPIDKey, error) {
	key, err := readNoticeKey(folder)
	if !errors.Is(err, fs.ErrNotExist) {
		return key, err
	}
	key, err = webpush.GenerateVAPIDKey()
	if err != nil {
		return nil, err
	}
	data, err := key.MarshalPEM()
	if err != nil {
		return nil, err
	}
	err = writeFile(folder, noticeKeyName, data, false)
	if errors.Is(err, fs.ErrExist) {
		return readNoticeKey(folder) // another process was first
	}
	if err != nil {
		return nil, err
	}
	return key, nil
}

func readNoticeKey(folder string) (*webpush.VAPIDKey, error) {
	data, err := readFile(folder, noticeKeyName, maxNoticeKey)
	if err != nil {
		return nil, fmt.Errorf("the notice key cannot be read: %w", err)
	}
	key, err := webpush.ParseVAPIDKey(data)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be used: %w", path.Join(folder, noticeKeyName), err)
	}
	return key, nil
}
