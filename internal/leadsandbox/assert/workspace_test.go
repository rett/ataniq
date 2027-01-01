package assert

import (
	"bytes"
	"io/fs"
	"slices"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/leadsandbox/profile"
)

// plainInputs are socketInputs with a folder of the user, with or without a
// .git.
func plainInputs(git bool) profile.Inputs {
	in := socketInputs()
	in.Workspace = profile.WorkspacePlain
	in.Folder = profile.PlainFolder{
		Dir: "/home/owner/notes", Home: "/home/owner",
		RuntimeDir: "/run/user/1000/ataniq", SettingsDir: "/home/owner/.config/ataniq",
	}
	if !git {
		in.GitMeta = ""
	}
	return in
}

// plainSpec is the spec of plainInputs, with the identities that a host gives.
func plainSpec(t *testing.T, git bool) Spec {
	t.Helper()
	in, facts := plainInputs(git), socketFacts(t)
	facts.Identities = []FileIdentity{{Device: 7, Inode: 70}}
	facts.CoordinatorIdentities = []FileIdentity{{Device: 9, Inode: 90}}
	s, err := NewSpec(in, insideEnv(t, in), facts)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNewSpecPlainFolder(t *testing.T) {
	paths := []string{"/work/ataniq/.git/config", "/work/ataniq/.git/hooks", "/work/ataniq/.git/info"}
	for _, tc := range []struct {
		git  bool
		want []string
		text string
	}{
		{true, paths, `"git_read_only": [` + "\n"},
		{false, nil, `"git_read_only": [],`},
	} {
		s := plainSpec(t, tc.git)
		if s.Workspace != profile.WorkspacePlain || s.Tree != "/work/ataniq" || !slices.Equal(s.GitReadOnly, tc.want) {
			t.Errorf("git %v: kind %q, tree %q, paths %q", tc.git, s.Workspace, s.Tree, s.GitReadOnly)
		}
		data, err := EncodeSpec(s)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(data, []byte(`"workspace": "plain-folder"`)) || !bytes.Contains(data, []byte(tc.text)) {
			t.Errorf("git %v: the spec is\n%s", tc.git, data)
		}
		if back, err := DecodeSpecBytes(data); err != nil || back.Workspace != s.Workspace || !slices.Equal(back.GitReadOnly, s.GitReadOnly) {
			t.Errorf("git %v: read back %q %q, %v", tc.git, back.Workspace, back.GitReadOnly, err)
		}
	}
	// A clone's spec does not name its kind, however the inputs do.
	for _, kind := range []profile.WorkspaceKind{"", profile.WorkspaceClone} {
		in := socketInputs()
		in.Workspace = kind
		s, err := NewSpec(in, insideEnv(t, in), socketFacts(t))
		if err != nil {
			t.Fatal(err)
		}
		if data, err := EncodeSpec(s); err != nil || bytes.Contains(data, []byte("workspace")) || !slices.Equal(s.GitReadOnly, paths) {
			t.Errorf("kind %q: paths %q, %v", kind, s.GitReadOnly, err)
		}
	}
}

func TestSpecWorkspaceRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spec  Spec
		edit  func(s *Spec)
		field string
	}{
		{"an unknown kind", socketSpec(t), func(s *Spec) { s.Workspace = "folder" }, "workspace"},
		{"the kind of a clone, which is left out", socketSpec(t), func(s *Spec) { s.Workspace = profile.WorkspaceClone }, "workspace"},
		{"a plain folder under open", testSpec(profile.Runtimes()[0]), func(s *Spec) { s.Workspace = profile.WorkspacePlain }, "workspace"},
		{"a plain folder under provider-only", proxySpec(t), func(s *Spec) { s.Workspace, s.GitReadOnly = profile.WorkspacePlain, nil }, "workspace"},
		{"a clone without its paths", socketSpec(t), func(s *Spec) { s.GitReadOnly = nil }, "git_read_only"},
		{"a plain folder with two of the paths", plainSpec(t, true), func(s *Spec) { s.GitReadOnly = s.GitReadOnly[:2] }, "git_read_only"},
		{"a plain folder with another path", plainSpec(t, true), func(s *Spec) { s.GitReadOnly[0] = s.Tree + "/config" }, "git_read_only[0]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.spec
			tc.edit(&s)
			if r := refusalOf(t, s.Validate()); r.Field != tc.field {
				t.Errorf("refused %s (%s), want %s", r.Field, r.Reason, tc.field)
			}
		})
	}
}

func TestPlainFolderInside(t *testing.T) {
	const git = "/work/ataniq/.git"
	node := func(mode fs.FileMode) func(f *fakeSys) {
		return func(f *fakeSys) { f.nodes[git] = fakeNode{info: FileInfo{Mode: mode}} }
	}
	for _, tc := range []struct {
		name   string
		git    bool
		edit   func(f *fakeSys)
		want   Status
		detail string
	}{
		{"no .git", false, nil, StatusOK, "is a plain folder without a .git, and the start claims no read-only path in it"},
		{"a .git folder at the start", false, node(fs.ModeDir | 0o755), StatusFailed, "is a folder, but the start was made for a folder without one"},
		{"a .git file at the start", false, node(0o644), StatusFailed, "is a regular file, but"},
		{"a .git link at the start", false, node(fs.ModeSymlink | 0o777), StatusFailed, "is a symbolic link, but"},
		{"a .git that cannot be asked about", false, func(f *fakeSys) { f.lstatErr[git] = syscall.EACCES }, StatusNotChecked, "cannot tell whether it exists"},
		{"no tree", false, func(f *fakeSys) { delete(f.nodes, "/work/ataniq") }, StatusFailed, "does not exist"},
		{"a tree that is a file", false, func(f *fakeSys) { f.setFile("/work/ataniq", "") }, StatusFailed, "is a regular file, not a folder"},
		{"a tree that cannot be asked about", false, func(f *fakeSys) { f.lstatErr["/work/ataniq"] = syscall.EACCES }, StatusNotChecked, "permission denied"},

		{"a .git with its covers", true, nil, StatusOK, "is a folder and its config, hooks and info are read-only"},
		{"the .git is gone", true, func(f *fakeSys) { delete(f.nodes, git) }, StatusFailed, "does not exist, though the start covers its config, hooks and info"},
		{"the .git is a file", true, node(0o644), StatusFailed, "is a regular file, not a folder"},
		{"a cover is gone", true, func(f *fakeSys) { delete(f.nodes, git+"/hooks") }, StatusFailed, "so nothing read-only covers it"},
		{"a cover is writable", true, func(f *fakeSys) { f.writable[git+"/config"] = true }, StatusFailed, "is writable by access(W_OK)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := plainSpec(t, tc.git)
			f := goodSystem(s)
			if tc.edit != nil {
				tc.edit(f)
			}
			rep := RunInside(s, f)
			for _, r := range withoutNumber(rep.Results, 7) {
				if r.Status != StatusOK {
					t.Errorf("assertion %d: %s %q", r.Number, r.Status, r.Detail)
				}
			}
			want(t, rep, 7, tc.want, tc.detail)
			if r := find(t, rep, 7); strings.Contains(r.Detail, "clone") {
				t.Errorf("the detail %q calls the folder a clone", r.Detail)
			}
			if Failed(rep, s) != (tc.want != StatusOK) {
				t.Errorf("problems %q", Problems(rep, s, RequireInside))
			}
		})
	}
}
