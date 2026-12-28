package pushrequest

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// App names the GitHub App and its installation on the one repository.
type App struct {
	ID           int64  `json:"id"`
	Installation int64  `json:"installation"`
	KeyFile      string `json:"key_file"`
}

const (
	maxKey   = 32 << 10
	maxToken = 4 << 10
)

var (
	errKey    = errors.New("the GitHub App needs a private RSA key of at least 2048 bits in a plain file of mode 0600")
	errSignIn = errors.New("GitHub did not give the App a valid token for this repository and the requested permissions")
)

func loginFailed(err error) bool {
	return errors.Is(err, errSignIn) || errors.Is(err, errKey)
}

func readKey(path string) (*rsa.PrivateKey, error) {
	f, err := openSecret(path)
	if err != nil {
		return nil, errKey
	}
	defer f.Close()
	data, err := readAtMost(f, maxKey)
	if err != nil || !bytes.HasPrefix(data, []byte("-----BEGIN ")) || bytes.Count(data, []byte("-----BEGIN ")) != 1 {
		return nil, errKey
	}
	block, rest := pem.Decode(data)
	if block == nil || len(block.Headers) != 0 || len(bytes.Trim(rest, " \t\r\n")) != 0 {
		return nil, errKey
	}
	var key *rsa.PrivateKey
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		var anyKey any
		anyKey, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		key, _ = anyKey.(*rsa.PrivateKey)
	}
	if err != nil || key == nil || key.N.BitLen() < 2048 || key.Validate() != nil {
		return nil, errKey
	}
	return key, nil
}

func (app App) jwt(now time.Time) (secret, error) {
	key, err := readKey(app.KeyFile)
	if err != nil {
		return nil, err
	}
	encode := base64.RawURLEncoding.EncodeToString
	claims := fmt.Sprintf(`{"iat":%d,"exp":%d,"iss":"%d"}`, now.Unix()-60, now.Unix()+480, app.ID)
	signed := encode([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + encode([]byte(claims))
	digest := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return nil, errKey
	}
	jwt := signed + "." + encode(sig)
	return func() string { return jwt }, nil
}

type permissions map[string]string

var (
	gitAccess = permissions{"contents": "write", "workflows": "write"}
	runAccess = permissions{"actions": "write"}
)

// login lasts one command. Keep even a refused token for revocation.
type login struct {
	app     App
	now     func() time.Time
	made    []secret
	actions secret
	expires time.Time
}

func (a *api) runToken(ctx context.Context) (secret, error) {
	if a.actions != nil && a.expires.Sub(a.now()) >= 5*time.Minute {
		return a.actions, nil
	}
	token, expires, err := a.issue(ctx, runAccess)
	if err != nil {
		return nil, err
	}
	a.actions, a.expires = token, expires
	return token, nil
}

func (a *api) gitToken(ctx context.Context) (secret, error) {
	token, _, err := a.issue(ctx, gitAccess)
	return token, err
}

func (a *api) issue(ctx context.Context, want permissions) (secret, time.Time, error) {
	jwt, err := a.app.jwt(a.now())
	if err != nil {
		return nil, time.Time{}, err
	}
	_, name, _ := strings.Cut(a.repo, "/")
	body := map[string]any{"repositories": []string{name}, "permissions": want}
	path := "/app/installations/" + strconv.FormatInt(a.app.Installation, 10) + "/access_tokens"
	data, err := a.request(ctx, jwt, http.MethodPost, path, body, http.StatusCreated)
	fields, whole := objectFields(data)
	var value string
	_ = json.Unmarshal(fields["token"], &value)
	token := func() string { return value }
	if value != "" {
		a.made = append(a.made, token)
	}
	// An outage says nothing about the App: the same request can be tried again.
	var ae *apiError
	if errors.Is(err, errNoAnswer) || (errors.As(err, &ae) && (ae.status >= 500 || ae.status == http.StatusTooManyRequests)) {
		return nil, time.Time{}, errNoAnswer
	}
	var expires time.Time
	var selection string
	var repos []json.RawMessage
	if err != nil || !utf8.Valid(data) || !whole || !validToken(value) ||
		json.Unmarshal(fields["expires_at"], &expires) != nil || !expires.After(a.now()) ||
		json.Unmarshal(fields["repository_selection"], &selection) != nil || selection != "selected" ||
		json.Unmarshal(fields["repositories"], &repos) != nil || len(repos) != 1 ||
		!want.matches(fields["permissions"]) {
		return nil, time.Time{}, errSignIn
	}
	repo, ok := objectFields(repos[0])
	var full string
	if !ok || json.Unmarshal(repo["full_name"], &full) != nil || !strings.EqualFold(full, a.repo) || len(full) != len(a.repo) {
		return nil, time.Time{}, errSignIn
	}
	return token, expires, nil
}

func validToken(value string) bool {
	if len(value) == 0 || len(value) > maxToken {
		return false
	}
	for i := range len(value) {
		if value[i] < 0x21 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

func (want permissions) matches(raw []byte) bool {
	got, ok := objectFields(raw)
	if !ok {
		return false
	}
	if meta, has := got["metadata"]; has {
		var level string
		if json.Unmarshal(meta, &level) != nil || level != "read" {
			return false
		}
		delete(got, "metadata")
	}
	if len(got) != len(want) {
		return false
	}
	for name, level := range want {
		var actual string
		if json.Unmarshal(got[name], &actual) != nil || actual != level {
			return false
		}
	}
	return true
}

// Keep complete fields even in a cut-off answer so we can revoke a token.
// Decode names exactly and reject duplicates instead of taking the last one.
func objectFields(data []byte) (map[string]json.RawMessage, bool) {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	fields := map[string]json.RawMessage{}
	unique := true
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return fields, false
		}
		name := key.(string)
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return fields, false
		}
		if _, ok := fields[name]; ok {
			unique = false
			continue
		}
		fields[name] = value
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return fields, false
	}
	_, err := d.Token()
	return fields, unique && err == io.EOF
}

func (a *api) revoke() {
	for _, token := range a.made {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, _ = a.request(ctx, token, http.MethodDelete, "/installation/token", nil, http.StatusNoContent)
		cancel()
	}
	a.made, a.actions = nil, nil
}
