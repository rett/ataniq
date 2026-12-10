package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/hostlayout"
	"ataniq/internal/renderbroker/ipc"
)

// peersDir is a folder of the test's own user that only it can write, with
// the gate peers file text in it at mode 0644.
func peersDir(t *testing.T, text string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "conf")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir, 0o755)
	path := filepath.Join(dir, "render-gate-peers")
	writePeers(t, path, text)
	return path
}

func self() uint32 { return uint32(os.Geteuid()) }

// A well-formed file reads as its peers, in order; an empty list is no
// peer at all.
func TestGatePeersRead(t *testing.T) {
	text := `{"format":"ataniq-render-gate-peers/1","peers":[` +
		`{"user":"qargi-gate","cgroup":"/qargi.slice/qargi-gate.service","below":false,"project":"alpha","role":"gate"},` +
		`{"role":"build","project":"beta","below":true,"cgroup":"/qargi.slice/qargi-beta.slice","user":"qargi_b-2"}]}`
	got, err := loadGatePeers(peersDir(t, text), self())
	if err != nil {
		t.Fatal(err)
	}
	want := []gatePeer{
		{User: "qargi-gate", Cgroup: "/qargi.slice/qargi-gate.service", Project: "alpha", Role: "gate"},
		{User: "qargi_b-2", Cgroup: "/qargi.slice/qargi-beta.slice", Below: true, Project: "beta", Role: "build"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("peers = %+v, want %+v", got, want)
	}
	got, err = loadGatePeers(peersDir(t, `{"format":"ataniq-render-gate-peers/1","peers":[]}`), self())
	if err != nil || len(got) != 0 {
		t.Fatalf("an empty list = %+v, %v", got, err)
	}
}

// The content is refused unless it is exactly the closed schema.
func TestGatePeersContentRefused(t *testing.T) {
	peer := `{"user":"qargi-gate","cgroup":"/q.slice/g.service","below":false,"project":"alpha","role":"gate"}`
	file := func(peers ...string) string {
		return `{"format":"ataniq-render-gate-peers/1","peers":[` + strings.Join(peers, ",") + `]}`
	}
	with := func(old, new string) string { return file(strings.Replace(peer, old, new, 1)) }
	for name, c := range map[string]struct{ text, want string }{
		"not JSON":            {`format = 1`, "strict form"},
		"a list":              {`[]`, "strict form"},
		"duplicate member":    {`{"format":"ataniq-render-gate-peers/1","format":"x","peers":[]}`, "strict form"},
		"a fraction":          {with(`"below":false`, `"below":false,"n":1.5`), "strict form"},
		"unknown top member":  {`{"format":"ataniq-render-gate-peers/1","peers":[],"x":1}`, `unknown member "x"`},
		"no peers":            {`{"format":"ataniq-render-gate-peers/1"}`, "the member peers is missing"},
		"other format":        {`{"format":"ataniq-render-gate-peers/2","peers":[]}`, "format is not"},
		"peers not a list":    {`{"format":"ataniq-render-gate-peers/1","peers":{}}`, "peers is not a list"},
		"peer not an object":  {file(`"qargi-gate"`), "not an object"},
		"unknown peer member": {with(`"role":"gate"`, `"role":"gate","uid":5`), `unknown member "uid"`},
		"missing below":       {with(`"below":false,`, ``), "the member below is missing"},
		"below a string":      {with(`"below":false`, `"below":"no"`), "below is not true or false"},
		"user a number":       {with(`"user":"qargi-gate"`, `"user":5`), "user is not an account name"},
		"user upper case":     {with(`"user":"qargi-gate"`, `"user":"Qargi"`), "user is not an account name"},
		"user root":           {with(`"user":"qargi-gate"`, `"user":"root"`), "user is root"},
		"cgroup root":         {with(`"cgroup":"/q.slice/g.service"`, `"cgroup":"/"`), "cgroup is not"},
		"cgroup relative":     {with(`"cgroup":"/q.slice/g.service"`, `"cgroup":"q.slice"`), "cgroup is not"},
		"cgroup unclean":      {with(`"cgroup":"/q.slice/g.service"`, `"cgroup":"/q.slice/../g.service"`), "cgroup is not"},
		"cgroup trailing":     {with(`"cgroup":"/q.slice/g.service"`, `"cgroup":"/q.slice/"`), "cgroup is not"},
		"cgroup control":      {with(`"cgroup":"/q.slice/g.service"`, `"cgroup":"/q.slice/\tg"`), "cgroup is not"},
		"project not an id":   {with(`"project":"alpha"`, `"project":"Alpha"`), "project is not an identifier"},
		"role empty":          {with(`"role":"gate"`, `"role":""`), "role is not an identifier"},
		"the same peer twice": {file(peer, peer), "peer 2: the same as an earlier peer"},
		"too many peers":      {file(slices.Repeat([]string{peer}, maxGatePeers+1)...), "more than"},
		"over the size":       {`{"format":"ataniq-render-gate-peers/1","peers":[]}` + strings.Repeat(" ", maxGatePeersBytes), "over"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadGatePeers(peersDir(t, c.text), self())
			if err == nil || !errors.Is(err, errGatePeers) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want one that says %q", err, c.want)
			}
		})
	}
}

// The file must be root's (here the owner the test names), a regular file
// with one link that its group and others cannot write and with no special
// bit, never a link, in a real folder of the owner that its group and
// others cannot write.
func TestGatePeersFileRefused(t *testing.T) {
	good := `{"format":"ataniq-render-gate-peers/1","peers":[]}`
	for name, c := range map[string]struct {
		spoil func(t *testing.T, path string) (string, uint32)
		want  string
	}{
		"another owner": {func(t *testing.T, p string) (string, uint32) { return p, self() + 1 }, "owned by user"},
		"group writable": {func(t *testing.T, p string) (string, uint32) {
			os.Chmod(p, 0o664)
			return p, self()
		}, "writable by its group or others"},
		"world writable": {func(t *testing.T, p string) (string, uint32) {
			os.Chmod(p, 0o646)
			return p, self()
		}, "writable by its group or others"},
		"setuid": {func(t *testing.T, p string) (string, uint32) {
			if err := syscall.Chmod(p, 0o4644); err != nil {
				t.Fatal(err)
			}
			return p, self()
		}, "setuid, setgid or sticky"},
		"a symbolic link": {func(t *testing.T, p string) (string, uint32) {
			link := filepath.Join(filepath.Dir(p), "link")
			if err := os.Symlink(p, link); err != nil {
				t.Fatal(err)
			}
			return link, self()
		}, "a symbolic link"},
		"a second link": {func(t *testing.T, p string) (string, uint32) {
			if err := os.Link(p, filepath.Join(filepath.Dir(p), "other")); err != nil {
				t.Fatal(err)
			}
			return p, self()
		}, "2 links"},
		"a folder": {func(t *testing.T, p string) (string, uint32) {
			dir := filepath.Join(filepath.Dir(p), "folder")
			os.Mkdir(dir, 0o755)
			return dir, self()
		}, "not a regular file"},
		"folder writable by others": {func(t *testing.T, p string) (string, uint32) {
			os.Chmod(filepath.Dir(p), 0o757)
			return p, self()
		}, "the folder is writable"},
		"folder is a link": {func(t *testing.T, p string) (string, uint32) {
			link := filepath.Join(filepath.Dir(filepath.Dir(p)), "linked")
			if err := os.Symlink(filepath.Dir(p), link); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(link, filepath.Base(p)), self()
		}, "the folder is not a real folder"},
		"a relative path": {func(t *testing.T, p string) (string, uint32) { return "conf/render-gate-peers", self() }, "not an absolute clean path"},
	} {
		t.Run(name, func(t *testing.T) {
			path, owner := c.spoil(t, peersDir(t, good))
			_, err := loadGatePeers(path, owner)
			if err == nil || !errors.Is(err, errGatePeers) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want one that says %q", err, c.want)
			}
		})
	}
	t.Run("missing", func(t *testing.T) {
		path := filepath.Join(filepath.Dir(peersDir(t, good)), "none")
		if _, err := loadGatePeers(path, self()); !errors.Is(err, fs.ErrNotExist) || !errors.Is(err, errGatePeers) {
			t.Fatalf("err = %v, want one that wraps fs.ErrNotExist", err)
		}
	})
}

// The service's host answers none when no operator socket was passed in,
// and hands one that was to ipc's checks, which refuse an activation that
// is not this process's.
func TestRealHostOperator(t *testing.T) {
	path := hostlayout.Current().RenderOperatorSocketDir + "/" + operatorSocketName
	t.Setenv("LISTEN_FDNAMES", ipc.GateFDName)
	if l, err := (realHost{}).Operator(path); l != nil || err != nil {
		t.Fatalf("Operator() = %v, %v with the gate alone", l, err)
	}
	t.Setenv("LISTEN_FDNAMES", ipc.GateFDName+":"+ipc.OperatorFDName)
	t.Setenv("LISTEN_FDS", "2")
	t.Setenv("LISTEN_PID", "1")
	if l, err := (realHost{}).Operator(path); l != nil || err == nil || !strings.Contains(err.Error(), "LISTEN_PID is not this process") {
		t.Fatalf("Operator() = %v, %v with an operator socket of another process", l, err)
	}
}
