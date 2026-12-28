package pushrequest

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var labKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

func keyPEM(kind string, data []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}))
}

func TestAppKey(t *testing.T) {
	k := labKey()
	small, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8 := func(key any) string {
		b, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return keyPEM("PRIVATE KEY", b)
	}
	plain := keyPEM("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(k))
	path := t.TempDir() + "/key"
	for _, data := range []string{plain, pkcs8(k) + " \t\r\n"} {
		put(t, path, data, 0600)
		key, err := readKey(path)
		if err != nil || !key.Equal(k) {
			t.Fatal("refused a valid key")
		}
	}
	for name, data := range map[string]string{
		"short": pkcs8(small), "wrong kind": pkcs8(other), "wrong label": strings.ReplaceAll(plain, "RSA PRIVATE", "PRIVATE"),
		"bad DER": keyPEM("RSA PRIVATE KEY", []byte("bad")), "two": plain + plain, "after": plain + "x", "before": "x\n" + plain,
		"broken first": "-----BEGIN PRIVATE KEY-----\n" + plain, "large": plain + strings.Repeat(" ", maxKey),
	} {
		put(t, path, data, 0600)
		if _, err := readKey(path); err != errKey {
			t.Errorf("%s: expected key error", name)
		}
	}
}

func (g *fakeGitHub) checkJWT(r *http.Request) {
	t := g.l.t
	parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
	if len(parts) != 3 {
		t.Error("missing App JWT")
		return
	}
	decode := func(s string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Error("bad base64url")
		}
		return b
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(&labKey().PublicKey, crypto.SHA256, sum[:], decode(parts[2])) != nil {
		t.Error("bad JWT signature")
	}
	var header map[string]string
	var claims struct {
		Iat, Exp int64
		Iss      string
	}
	now := g.l.clock().Unix()
	if json.Unmarshal(decode(parts[0]), &header) != nil || header["alg"] != "RS256" ||
		json.Unmarshal(decode(parts[1]), &claims) != nil || claims.Iss != "123" || claims.Iat != now-60 || claims.Exp != now+480 {
		t.Error("bad JWT header or claims")
	}
}

func (l *lab) clock() time.Time { l.mu.Lock(); defer l.mu.Unlock(); return l.now }

func (g *fakeGitHub) installation(w http.ResponseWriter, r *http.Request) bool {
	switch r.Method + " " + r.URL.Path {
	case "DELETE /installation/token":
		g.revoked = append(g.revoked, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		w.WriteHeader(http.StatusNoContent)
	case "POST /app/installations/456/access_tokens":
		g.checkJWT(r)
		var body map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || string(body["repositories"]) != `["demo"]` {
			g.l.t.Error("wrong token request")
		}
		kind := ""
		switch string(body["permissions"]) {
		case `{"actions":"write"}`:
			kind = "runs"
		case `{"contents":"write","workflows":"write"}`:
			kind = "git"
		default:
			g.l.t.Error("wrong token permissions")
		}
		g.issued = append(g.issued, kind)
		if g.onIssue != nil {
			g.onIssue(w, kind)
			return true
		}
		token := fmt.Sprintf("%s-%s-%d", theToken, kind, len(g.issued))
		if kind == "runs" {
			g.runToken = token
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"token": token, "expires_at": g.l.clock().Add(time.Hour), "repository_selection": "selected", "repositories": []map[string]string{{"full_name": "Example/DEMO"}}, "permissions": body["permissions"]})
	default:
		return false
	}
	return true
}

func TestAppAnswers(t *testing.T) {
	l := newLab(t)
	l.write("key", keyPEM("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(labKey())), 0600)
	a := newAPI(&l.s, nil)
	a.base, a.client.Transport = testAPI, l.gh.transport
	login := &login{api: a, app: App{123, 456, l.dir + "/key"}, now: l.clock}
	const good = `{"token":"sample-token","expires_at":"2026-01-02T04:04:05Z","permissions":{"actions":"write","metadata":"read"},"repository_selection":"selected","repositories":[{"full_name":"example/demo","id":4}]}`
	change := func(old, new string) string { return strings.Replace(good, old, new, 1) }
	for name, answer := range map[string]string{
		"valid": good, "wrong repo": change("demo", "other"), "wrong owner": change("example", "other"),
		"two repos": change("}]", `},{"full_name":"example/demo"}]`), "none": change(`[{"full_name":"example/demo","id":4}]`, "[]"),
		"all": change("selected", "all"), "extra": change("metadata", "contents"), "missing": change(`"actions":"write",`, ""),
		"metadata write": change("read", "write"), "wrong level": change("write", "read"), "duplicate": change(`"write"`, `"read","actions":"write"`),
		"expired": change("04:04", "03:04"), "bad time": change("2026", "no"), "blank": change("sample-token", "sample token"),
		"control": change("sample-token", `sample\ntoken`), "unicode": change("sample-token", "é"),
		"long": change("sample-token", strings.Repeat("a", maxToken+1)), "empty": change("sample-token", ""),
		"large": good + strings.Repeat(" ", maxAnswer), "cut": good[:len(good)-1], "trailing": good + "{}",
		"401": good, "404": good, "redirect": good, "200": good,
	} {
		t.Run(name, func(t *testing.T) {
			status := map[string]int{"401": 401, "404": 404, "redirect": 307, "200": 200}[name]
			if status == 0 {
				status = 201
			}
			l.gh.onIssue = func(w http.ResponseWriter, kind string) {
				if kind != "runs" {
					t.Error("wrong token kind")
				}
				if status == 307 {
					w.Header().Set("Location", "/cannot-follow")
				}
				w.WriteHeader(status)
				fmt.Fprint(w, answer)
			}
			n := len(l.gh.revoked)
			token, _, err := login.issue(context.Background(), runAccess)
			if name == "valid" {
				if err != nil || token() != "sample-token" {
					t.Fatal("valid answer refused")
				}
			} else if err != errSignIn || token != nil {
				t.Error("expected a fixed operator error")
			}
			login.revoke()
			if strings.HasPrefix(answer, `{"token":"sample-token"`) && !slices.Equal(l.gh.revoked[n:], []string{"sample-token"}) {
				t.Error("token was not revoked")
			}
		})
	}
}

func TestAppTokenLifetime(t *testing.T) {
	l := newLab(t)
	l.write("key", keyPEM("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(labKey())), 0600)
	a := newAPI(&l.s, nil)
	a.base, a.client.Transport = testAPI, l.gh.transport
	login := &login{api: a, app: App{123, 456, l.dir + "/key"}, now: l.clock}
	ctx := context.Background()
	first, err := login.runToken(ctx)
	l.must(err)
	l.later(55 * time.Minute)
	same, err := login.runToken(ctx)
	l.must(err)
	l.later(time.Second)
	next, err := login.runToken(ctx)
	l.must(err)
	push, err := login.gitToken(ctx)
	l.must(err)
	drop, err := login.gitToken(ctx)
	l.must(err)
	login.revoke()
	if first() != same() || first() == next() || push() == drop() ||
		!slices.Equal(l.gh.issued, []string{"runs", "runs", "git", "git"}) ||
		!slices.Equal(l.gh.revoked, []string{first(), next(), push(), drop()}) {
		t.Fatal("wrong token use or revocation")
	}
}
