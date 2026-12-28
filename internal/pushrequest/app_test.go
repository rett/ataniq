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
	"errors"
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
	t.Parallel()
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
	jwt, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	parts := strings.Split(jwt, ".")
	if !ok || len(parts) != 3 {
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
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			g.l.t.Error("missing bearer token on revocation")
		}
		g.revoked = append(g.revoked, token)
		if g.failRevoke {
			w.WriteHeader(500)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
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
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token": token, "expires_at": g.l.clock().Add(time.Hour),
			"repository_selection": "selected", "repositories": []map[string]string{{"full_name": "Example/DEMO"}},
			"permissions": body["permissions"],
		})
	default:
		return false
	}
	return true
}

func TestAppAnswers(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	login := newAPI(&l.s, l.clock)
	login.base, login.client.Transport = testAPI, l.gh.transport
	const good = `{"token":"sample-token","expires_at":"2026-01-02T04:04:05Z","permissions":{"actions":"write","metadata":"read"},"repository_selection":"selected","repositories":[{"full_name":"example/demo","id":4}]}`
	change := func(old, new string) string { return strings.Replace(good, old, new, 1) }
	for name, answer := range map[string]string{
		"valid": good, "wrong repo": change("demo", "other"), "wrong owner": change("example", "other"),
		"two repos": change("}]", `},{"full_name":"example/demo"}]`), "none": change(`[{"full_name":"example/demo","id":4}]`, "[]"),
		"all": change("selected", "all"), "extra": change("metadata", "contents"), "missing": change(`"actions":"write",`, ""),
		"metadata write": change("read", "write"), "wrong level": change("write", "read"), "duplicate": change(`"write"`, `"read","actions":"write"`),
		"expired": change("04:04", "02:04"), "now": change("04:04", "03:04"), "bad time": change("2026", "no"), "blank": change("sample-token", "sample token"),
		"control": change("sample-token", `sample\ntoken`), "unicode": change("sample-token", "é"),
		"long": change("sample-token", strings.Repeat("a", maxToken+1)), "empty": change("sample-token", ""),
		"large": good + strings.Repeat(" ", maxAnswer), "cut": good[:len(good)-1], "trailing": good + "{}",
		"401": good, "404": good, "redirect": good, "200": good, "500": good, "503": good, "429": good,
		"403": good, "403 wait": good, "403 none left": good, "403 some left": good,
	} {
		t.Run(name, func(t *testing.T) {
			status := map[string]int{"401": 401, "404": 404, "redirect": 307, "200": 200, "500": 500, "503": 503, "429": 429, "403": 403, "403 wait": 403, "403 none left": 403, "403 some left": 403}[name]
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
				switch name {
				case "403 wait":
					w.Header().Set("Retry-After", "60")
				case "403 none left":
					w.Header().Set("X-RateLimit-Remaining", "0")
				case "403 some left":
					w.Header().Set("X-RateLimit-Remaining", "12")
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
			} else if want := map[string]error{"large": errNoAnswer, "500": errNoAnswer, "503": errNoAnswer, "429": errNoAnswer, "403 wait": errNoAnswer, "403 none left": errNoAnswer}[name]; want != nil {
				if err != want || token != nil {
					t.Errorf("an outage gives %v", err)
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
	t.Parallel()
	l := newLab(t)
	login := newAPI(&l.s, l.clock)
	login.base, login.client.Transport = testAPI, l.gh.transport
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

func refuseLogin(w http.ResponseWriter, kind string) {
	w.WriteHeader(http.StatusUnauthorized)
	fmt.Fprintf(w, `{"token":%q,"message":"do not show this answer"}`, theToken)
}

func TestAppPushSignIn(t *testing.T) {
	t.Parallel()
	l := withResults(t)
	r := l.feature("one", map[string]string{"one": "one"})
	l.gh.onIssue = refuseLogin
	journal := func() string { return l.read(l.s.Journal + "/" + journalName) }
	before := journal()
	out, err, _ := l.run(func(p *Program) error { return p.Push(context.Background(), "") })
	l.want(out, Stopped)
	if !errors.Is(err, errSignIn) || journal() != before || !slices.Equal(l.gh.revoked, []string{theToken}) || len(l.files()) != 1 {
		t.Fatal("failed sign-in changed state or left a token")
	}
	l.untouched()
	l.gh.onIssue = nil
	l.gh.failRevoke = true
	l.want(l.push(), Pushed, RunStarted)
	if l.farHead(r.Branch) != r.New || !slices.Equal(l.gh.issued, []string{"git", "git", "runs"}) || len(l.gh.revoked) != 3 {
		t.Fatal("failed cleanup changed outcome or stopped revocations")
	}
	before = journal()
	l.gh.onIssue = refuseLogin
	out, err, _ = l.run(func(p *Program) error { return p.Verdict(context.Background(), "") })
	l.want(out, Stopped)
	if !errors.Is(err, errSignIn) || journal() != before || len(l.gh.revoked) != 4 {
		t.Fatal("failed run sign-in was treated as a run verdict")
	}
}

func TestAppDeletionSignIn(t *testing.T) {
	t.Parallel()
	l, r := merged(t)
	var before string
	journal := func() string { return l.read(l.s.Journal + "/" + journalName) }
	out, err, _ := l.run(func(p *Program) error {
		step := p.step
		p.step = func(name string) {
			step(name)
			if name == "pushed-noted" {
				before = journal()
				l.gh.onIssue = refuseLogin
			}
		}
		return p.Push(context.Background(), "")
	})
	l.want(out, Pushed, Stopped)
	if !errors.Is(err, errSignIn) || before == "" || before != journal() || l.farHead(r.Feature) != r.Head ||
		!slices.Equal(l.gh.issued, []string{"git", "runs", "runs", "git", "git"}) || len(l.gh.revoked) != 5 {
		t.Fatal("bad deletion intent or token use")
	}
	l.gh.onIssue = nil
	l.want(l.push(), Pushed, BranchDeleted, RunStarted)
	if l.farHead(r.Feature) != "" || len(l.gh.revoked) != 7 {
		t.Fatal("deletion not recovered")
	}
}

func TestAppWait(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		l := newLab(t)
		l.feature("one", map[string]string{"one": "one"})
		l.gh.hidden = true
		out, err, _ := l.run(func(p *Program) error {
			p.sleep = func(context.Context, time.Duration) error {
				l.later(56 * time.Minute)
				l.gh.hidden = false
				if fail {
					l.gh.onIssue = refuseLogin
				}
				return nil
			}
			return p.Push(context.Background(), "")
		})
		if fail {
			l.want(out, Pushed, Stopped)
			if !errors.Is(err, errSignIn) {
				t.Fatal("renewal failure hidden")
			}
		} else {
			l.must(err)
			l.want(out, Pushed, RunStarted)
		}
		if !slices.Equal(l.gh.issued, []string{"git", "runs", "runs"}) || len(l.gh.revoked) != 3 {
			t.Fatal("wrong renewal or cleanup")
		}
	}
}

func TestAppRefusal(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.tested("one")
	l.gh.end("failure")
	l.refused(l.push(), RunFailed, "test")
	if !slices.Equal(l.gh.issued, []string{"git", "runs", "runs"}) || len(l.gh.revoked) != 3 {
		t.Fatal("wrong grants or revocation on refused merge")
	}
}

// awayLogin answers a token request like a GitHub that has an outage.
func awayLogin(w http.ResponseWriter, kind string) {
	w.WriteHeader(http.StatusServiceUnavailable)
}

// TestAppAway: an outage at a sign-in is not-read, notes nothing and leaves the
// request for the next run.
func TestAppAway(t *testing.T) {
	t.Parallel()
	t.Run("push", func(t *testing.T) {
		t.Parallel()
		l := newLab(t)
		r := l.feature("one", map[string]string{"one": "one"})
		journal := func() string { return l.read(l.s.Journal + "/" + journalName) }
		before := journal()
		l.gh.onIssue = awayLogin
		l.refused(l.push(), NotRead, "sign-in")
		if journal() != before {
			t.Fatal("an outage was noted")
		}
		l.untouched()
		l.gh.onIssue = nil
		l.want(l.push(), Pushed, RunStarted)
		if l.farHead(r.Branch) != r.New {
			t.Fatal("not pushed after the outage")
		}
	})
	t.Run("start", func(t *testing.T) {
		t.Parallel()
		l := newLab(t)
		l.feature("one", map[string]string{"one": "one"})
		out, _, _ := l.run(func(p *Program) error {
			step := p.step
			p.step = func(name string) {
				step(name)
				if name == "pushed-noted" {
					l.gh.onIssue = awayLogin
				}
			}
			return p.Push(context.Background(), "")
		})
		l.want(out, Pushed, NotRead)
		if strings.Contains(l.read(l.s.Journal+"/"+journalName), evStart) {
			t.Fatal("a start was noted")
		}
		l.gh.onIssue = nil
		l.want(l.push(), Pushed, RunStarted)
	})
	t.Run("deletion", func(t *testing.T) {
		t.Parallel()
		l, r := merged(t)
		noted := func() bool { return strings.Contains(l.read(l.s.Journal+"/"+journalName), `"`+evDrop+`"`) }
		out, _, _ := l.run(func(p *Program) error {
			step := p.step
			p.step = func(name string) {
				step(name)
				if name == "pushed-noted" {
					l.gh.onIssue = awayLogin
				}
			}
			return p.Push(context.Background(), "")
		})
		if len(out) < 2 || out[0].Word != Pushed || out[1].Word != BranchKept || out[1].Detail != dropNotRead ||
			noted() || l.farHead(r.Feature) != r.Head {
			t.Fatalf("an outage at the deletion gives %+v", out)
		}
		l.gh.onIssue = nil
		if l.push(); !noted() || l.farHead(r.Feature) != "" {
			t.Fatal("the branch was not deleted after the outage")
		}
	})
}
