package profile

import (
	"slices"
	"strings"
	"testing"
)

const (
	sampleHome   = "/home/owner"
	sampleFolder = sampleHome + "/projects/notes"
)

// The digests of the fixture with a plain folder, without and with a .git.
const (
	goldenPlainNoGit = "6107e67d3ed56a5c46b923f498a056eb218615d643b80574b1f47d5e876e8881"
	goldenPlainGit   = "a6d60e84c656424ee83478294c1ed0a6f9286f366c76cdfe83d7814b73c80cdb"
)

// plainFixture is the fixture with an ordinary folder without a .git.
func plainFixture(rt Runtime) Inputs {
	in := fixture(rt)
	in.Workspace = WorkspacePlain
	in.Folder = PlainFolder{
		Dir:         sampleFolder,
		Home:        sampleHome,
		RuntimeDir:  "/run/user/1000/ataniq",
		SettingsDir: sampleHome + "/.config/ataniq",
	}
	in.GitMeta = ""
	return in
}

// plainGitFixture is plainFixture for a folder that has a .git folder.
func plainGitFixture(rt Runtime) Inputs {
	in := plainFixture(rt)
	in.GitMeta = in.Layout().GitMeta()
	return in
}

func isGitRow(b Bind) bool { return strings.Contains(b.Inside, "/.git/") }

func TestPlainFolderPlaces(t *testing.T) {
	for _, tt := range []struct {
		name, dir string
		// reason is a part of the refusal, empty for a place that is accepted.
		reason string
	}{
		{"a folder in the home", sampleHome + "/notes", ""},
		{"a folder deeper in the home", sampleHome + "/a/b/c", ""},
		{"a dot inside a name", sampleHome + "/notes.old/v1.2", ""},
		{"a folder on another disk", "/mnt/disk/notes", ""},
		{"a name that starts like the home", "/home/owner2/notes", ""},
		{"a name that starts like a system folder", "/variety/notes", ""},
		{"a name that starts like the state root", "/srv/state2", ""},

		{"the home", sampleHome, "the home folder itself"},
		{"above the home", "/home", "above the home folder"},
		{"the file system root", "/", "file system root"},
		{"directly on the file system root", "/data", "directly on the file system root"},
		{"a dot folder in the home", sampleHome + "/.ssh", `".ssh"`},
		{"below a dot folder", sampleHome + "/.local/share/notes", `".local"`},
		{"a dot folder further down", sampleHome + "/notes/.git", `".git"`},
		{"a dot folder in the middle", sampleHome + "/notes/.cache/x", `".cache"`},
		{"a dot folder outside the home", "/mnt/disk/.notes", `".notes"`},
		{"below a dot folder outside the home", "/mnt/.disk/notes", `".disk"`},
		{"the state root", "/srv/state", "the state root"},
		{"in the state root", "/srv/state/leads/arc-lead/tree", "the state root"},
		{"above the state root", "/srv", "the state root"},
		{"the runtime folder", "/run/user/1000/ataniq", "Ataniq runtime folder"},
		{"in the runtime folder", "/run/user/1000/ataniq/x", "Ataniq runtime folder"},
		{"above the runtime folder", "/run/user/1000", "Ataniq runtime folder"},
		{"the settings folder", sampleHome + "/.config/ataniq", "Ataniq settings folder"},
		{"in the settings folder", sampleHome + "/.config/ataniq/x", "Ataniq settings folder"},
		{"above the settings folder", sampleHome + "/.config", "Ataniq settings folder"},
		{"a system folder", "/etc", "system folder /etc"},
		{"in a system folder", "/usr/local/src/notes", "system folder /usr"},
		{"in the temporary folder of the system", "/var/tmp/notes", "system folder /var"},
		{"in root's home", "/root/notes", "system folder /root"},
		{"relative", "notes", "absolute"},
		{"not clean", sampleHome + "/notes/../.ssh", "clean"},
		{"a trailing slash", sampleHome + "/notes/", "clean"},
		{"empty", "", "empty"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := plainFixture(firstRuntime)
			in.Folder.Dir = tt.dir
			err := in.Validate()
			if tt.reason == "" {
				if err != nil {
					t.Fatalf("%s is refused: %v", tt.dir, err)
				}
				return
			}
			if ref := refusalOf(t, err); ref.Field != "workspace folder" || !strings.Contains(ref.Reason, tt.reason) {
				t.Fatalf("%s: refused at %q with %q, want %q", tt.dir, ref.Field, ref.Reason, tt.reason)
			}
		})
	}
}

// Each system folder is refused itself and in its depth, and a home that lies
// in one (some systems keep the homes in /var) still has usable folders.
func TestPlainFolderSystemFolders(t *testing.T) {
	for _, s := range systemFolders {
		for _, dir := range []string{s, s + "/x/y"} {
			in := plainFixture(firstRuntime)
			in.Folder.Dir = dir
			if in.Validate() == nil {
				t.Errorf("%s is accepted", dir)
			}
		}
		in := plainFixture(firstRuntime)
		in.Folder.Home, in.Folder.Dir = s, s+"/x/y"
		if ref := refusalOf(t, in.Validate()); ref.Field != "home folder" {
			t.Errorf("the home %s: refused at %q", s, ref.Field)
		}
	}
	in := plainFixture(firstRuntime)
	in.Folder.Home, in.Folder.Dir = "/var/home/owner", "/var/home/owner/notes"
	if err := in.Validate(); err != nil {
		t.Errorf("a folder in a home below /var: %v", err)
	}
}

func TestPlainFolderInputs(t *testing.T) {
	for _, tt := range []struct {
		name          string
		mutate        func(*Inputs)
		field, reason string
	}{
		{"an unknown kind", func(in *Inputs) { in.Workspace = "folder" }, "workspace kind", "must be"},
		{"a folder for the empty kind", func(in *Inputs) { in.Workspace = "" }, "workspace folder", "is given for"},
		{"a folder for a clone", func(in *Inputs) { in.Workspace = WorkspaceClone }, "workspace folder", "is given for"},
		{"no folder", func(in *Inputs) { in.Folder = PlainFolder{} }, "workspace folder", "empty"},
		{"no home", func(in *Inputs) { in.Folder.Home = "" }, "home folder", "empty"},
		{"the home is /", func(in *Inputs) { in.Folder.Home = "/" }, "home folder", "file system root"},
		{"no runtime folder", func(in *Inputs) { in.Folder.RuntimeDir = "" }, "Ataniq runtime folder", "empty"},
		{"no settings folder", func(in *Inputs) { in.Folder.SettingsDir = "" }, "Ataniq settings folder", "empty"},
		{"a relative settings folder", func(in *Inputs) { in.Folder.SettingsDir = "x" }, "Ataniq settings folder", "absolute"},
		{"another git metadata folder", func(in *Inputs) { in.GitMeta = sampleFolder + "/.git" }, "git metadata folder", "Layout.GitMeta"},
		{"an info folder without a .git", func(in *Inputs) { *in = userMode(*in); in.GitInfoDir = sampleGitInfo }, "git info folder", "without a .git"},
		{"extra placeholders", func(in *Inputs) {
			in.ExtraPlaceholders = []Placeholder{{Rel: ".envrc", Source: "/srv/owned/envrc"}}
		}, "extra placeholders", "makes no files"},
		{"in a never-mounted folder", func(in *Inputs) { in.Folder.Dir = "/home/owner/work/ataniq/x" }, "bind /work/ataniq", "never-mounted"},
		{"above a never-mounted folder", func(in *Inputs) { in.Folder.Dir = "/home/owner/work" }, "bind /work/ataniq", "never-mounted"},
		{"a source in the folder", func(in *Inputs) { in.LeadSkills = sampleFolder + "/skills" }, "bind " + SkillsInside(firstRuntime), "lead-writable"},
		{"a source above the folder", func(in *Inputs) { in.LeadSkills = sampleHome + "/projects" }, "bind " + SkillsInside(firstRuntime), "lead-writable"},
	} {
		in := plainFixture(firstRuntime)
		tt.mutate(&in)
		if ref := refusalOf(t, in.Validate()); ref.Field != tt.field || !strings.Contains(ref.Reason, tt.reason) {
			t.Errorf("%s: refused at %q with %q, want %q with %q", tt.name, ref.Field, ref.Reason, tt.field, tt.reason)
		}
	}
}

// A clone never turns into a plain folder: without a git metadata folder it is
// refused, whether its kind is named or left empty.
func TestCloneStaysAClone(t *testing.T) {
	for _, rt := range Runtimes() {
		in := fixture(rt)
		want, digest := mustBinds(t, in), mustDigest(t, in)
		in.Workspace = WorkspaceClone
		if got := mustBinds(t, in); !slices.Equal(got, want) {
			t.Errorf("%s: naming the clone kind changes the table", rt)
		}
		if got := mustDigest(t, in); got != digest {
			t.Errorf("%s: naming the clone kind changes the digest", rt)
		}
		for _, kind := range []WorkspaceKind{"", WorkspaceClone} {
			in.Workspace, in.GitMeta = kind, ""
			if ref := refusalOf(t, in.Validate()); ref.Field != "git metadata folder" {
				t.Errorf("%s: kind %q without a git metadata folder: refused at %q", rt, kind, ref.Field)
			}
		}
	}
}

// The table of a plain folder is the clone's with another source of the tree
// row, and without the .git rows when no .git is claimed.
func TestPlainFolderTable(t *testing.T) {
	for _, rt := range Runtimes() {
		want := mustBinds(t, fixture(rt))
		i := slices.IndexFunc(want, func(b Bind) bool { return b.SourceRole == RoleTree })
		want[i].Source = sampleFolder
		if got := mustBinds(t, plainGitFixture(rt)); !slices.Equal(got, want) {
			t.Errorf("%s: with a .git the table is\n%+v\nwant\n%+v", rt, got, want)
		}
		n := len(want)
		want = slices.DeleteFunc(want, isGitRow)
		if n-len(want) != len(GitReadOnlyRel()) {
			t.Fatalf("%s: the clone's table has %d .git rows", rt, n-len(want))
		}
		if got := mustBinds(t, plainFixture(rt)); !slices.Equal(got, want) {
			t.Errorf("%s: without a .git the table is\n%+v\nwant\n%+v", rt, got, want)
		}
	}
}

// The digest names the kind, not the place: a plain folder with a .git has the
// rows and roles of a clone, and still another digest.
func TestPlainFolderDigest(t *testing.T) {
	for _, rt := range Runtimes() {
		for _, mode := range []struct {
			name string
			of   func(Inputs) Inputs
		}{{"root", func(in Inputs) Inputs { return in }}, {"user", userMode}} {
			seen := map[string]string{}
			for name, in := range map[string]Inputs{
				"clone": fixture(rt), "plain": plainFixture(rt), "plain with .git": plainGitFixture(rt),
			} {
				d := mustDigest(t, mode.of(in))
				if other, ok := seen[d]; ok {
					t.Errorf("%s, %s mode: %s and %s have one digest", rt, mode.name, name, other)
				}
				seen[d] = name
			}
		}
	}
	in := plainFixture(firstRuntime)
	if got := mustDigest(t, in); got != goldenPlainNoGit {
		t.Errorf("the digest without a .git is %s, want %s", got, goldenPlainNoGit)
	}
	if got := mustDigest(t, plainGitFixture(firstRuntime)); got != goldenPlainGit {
		t.Errorf("the digest with a .git is %s, want %s", got, goldenPlainGit)
	}
	in.Folder = PlainFolder{Dir: "/mnt/disk/x", Home: "/home/other", RuntimeDir: "/run/user/7/ataniq", SettingsDir: "/home/other/.config/ataniq"}
	if got := mustDigest(t, in); got != goldenPlainNoGit {
		t.Error("the place of the folder changes the digest")
	}
}
