package gitenv

import (
	"encoding/base64"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
)

// Exercise git-remote-https itself, including the receive-pack POST.
func TestPushHTTPS(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skipf("loopback listening refused: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	g := needGit(t)
	env := fixtureEnv(t)
	far := bare(t, g)
	fixture(t, g, env, far, "config", "http.receivepack", "true")
	src := bare(t, g)
	fixture(t, g, env, source(t, g), "push", src, "HEAD:refs/heads/main")
	id := fixture(t, g, env, src, "rev-parse", "main")
	if err := os.Remove(filepath.Join(src, "config")); err != nil {
		t.Fatal(err)
	}
	backend := &cgi.Handler{Path: g.Path, Args: []string{"http-backend"}, Dir: filepath.Dir(far),
		Env: append(env, "GIT_PROJECT_ROOT="+filepath.Dir(far), "GIT_HTTP_EXPORT_ALL=1")}
	var received atomic.Bool
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+testToken()))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if values := r.Header.Values("Authorization"); len(values) != 1 || values[0] != want {
			t.Error("missing, extra or wrong Authorization header")
			w.WriteHeader(403)
			return
		}
		if r.Method == "POST" && r.URL.Path == "/mirror.git/git-receive-pack" {
			received.Store(true)
		}
		backend.ServeHTTP(w, r)
	})
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: handler}}
	server.StartTLS()
	defer server.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	const host = "https://127.0.0.1"
	cmd, err := g.PushCommit(src, host+"/mirror.git", testToken, "refs/heads/feature/test", "", id)
	if err != nil {
		t.Fatal(err)
	}
	// Only this test needs a port and a private trust root.
	for _, args := range [][]string{cmd.Argv, cmd.Env} {
		for i, s := range args {
			args[i] = strings.ReplaceAll(s, host, server.URL)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_SSL_CAINFO="+ca)
	if _, err := run(cmd.Argv, cmd.Env, "/", ""); err != nil {
		t.Fatal(err)
	}
	if !received.Load() || fixture(t, g, env, far, "rev-parse", "refs/heads/feature/test") != id {
		t.Fatal("no authenticated push")
	}
}

func TestPushHelperEnvironment(t *testing.T) {
	g := needGit(t)
	dir := bare(t, g)
	env := fixtureEnv(t)
	fixture(t, g, env, source(t, g), "push", dir, "HEAD:refs/heads/main")
	id := fixture(t, g, env, dir, "rev-parse", "main")
	if err := os.Remove(filepath.Join(dir, "config")); err != nil {
		t.Fatal(err)
	}
	const url = "https://example.invalid/example/demo.git"
	cmd, err := g.PushCommit(dir, url, testToken, "refs/heads/feature/test", "", id)
	if err != nil {
		t.Fatal(err)
	}
	// Observe git's own helper boundary. The probe never starts a transport
	// and reports only whether the value survived without entering argv.
	probe := `#!/bin/sh
case "$*" in
 *"$GIT_CONFIG_VALUE_0"*|*Authorization*|*"$expectedBasic"*) exit 1 ;;
esac
test "$GIT_CONFIG_COUNT" = 1 &&
test "$GIT_CONFIG_KEY_0" = http.https://example.invalid/example/demo.git.extraHeader &&
test "$GIT_CONFIG_VALUE_0" = "Authorization: Basic $expectedBasic" &&
printf '%s\n' header-received >&2
exit 1
`
	helpers := t.TempDir()
	if err := os.WriteFile(filepath.Join(helpers, "git-remote-https"), []byte(probe), 0700); err != nil {
		t.Fatal(err)
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + testToken()))
	cmd.Env = append(cmd.Env, "GIT_EXEC_PATH="+helpers, "expectedBasic="+basic)
	out, err := run(cmd.Argv, cmd.Env, "/", "")
	if err == nil || !strings.Contains(out, "header-received") || strings.Contains(out, basic) || strings.Contains(out, testToken()) {
		t.Fatal("git did not pass the header privately")
	}
	if _, err := os.Lstat(filepath.Join(dir, "config")); !os.IsNotExist(err) {
		t.Error("git wrote a config file")
	}
}
