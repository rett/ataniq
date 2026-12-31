package profile

import (
	"path"
	"strings"
)

// WorkspaceKind says what the folder bound read-write at TreeInside is on the
// host. The caller names it: nothing here works it out from what a folder
// holds.
type WorkspaceKind string

const (
	// WorkspaceClone is the lead's own full clone, Layout.Tree. The empty kind
	// means it.
	WorkspaceClone WorkspaceKind = "clone"
	// WorkspacePlain is an ordinary folder of the user, at a place the user
	// chose outside the state root (Inputs.Folder), with or without a .git.
	WorkspacePlain WorkspaceKind = "plain-folder"
)

// PlainFolder is the user's folder of WorkspacePlain, and the places its own
// place is judged by. The profile looks at none of them: whether the folder is
// real, whose it is and whether it holds a .git is for the mountpoints package.
type PlainFolder struct {
	// Dir is the folder.
	Dir string
	// Home is the user's home folder.
	Home string
	// RuntimeDir and SettingsDir are Ataniq's runtime and settings folders of
	// this user. The third folder of Ataniq's is the state root.
	RuntimeDir  string
	SettingsDir string
}

const workspaceField = "workspace folder"

// systemFolders are the folders of a host that no workspace lies in, unless
// the user's home does.
var systemFolders = []string{
	"/bin", "/boot", "/dev", "/efi", "/etc", "/lib", "/lib32", "/lib64", "/libx32",
	"/lost+found", "/nix", "/opt", "/proc", "/root", "/run", "/sbin", "/snap",
	"/sys", "/usr", "/var",
}

// PlainWorkspace says the workspace is a plain folder of the user.
func (in Inputs) PlainWorkspace() bool { return in.Workspace == WorkspacePlain }

// TreeDir is the host folder bound read-write at TreeInside: the lead's own
// clone, or the user's folder.
func (in Inputs) TreeDir() string {
	if in.PlainWorkspace() {
		return in.Folder.Dir
	}
	return in.Layout().Tree()
}

// HasGitRows says the table covers the config, hooks and info of the
// workspace's .git. A clone always has the three rows. For a plain folder the
// caller claims them by naming GitMeta, and the mountpoints package refuses a
// claim that does not match the folder, in both directions.
func (in Inputs) HasGitRows() bool { return !in.PlainWorkspace() || in.GitMeta != "" }

// CheckPlace refuses a folder at a place no workspace may have: the home folder
// or one above it, one whose path has a component that starts with a dot (below
// the home, for a folder in it), one in or above a folder of Ataniq's, a system folder or one in
// it, the root of the file system and a folder directly on it. It is lexical,
// so the mountpoints package calls it again with the real path of every
// argument.
func (f PlainFolder) CheckPlace(stateRoot string) error {
	own := []struct{ field, p string }{
		{"folder of Ataniq's own files, the state root", stateRoot},
		{"Ataniq runtime folder", f.RuntimeDir},
		{"Ataniq settings folder", f.SettingsDir},
	}
	for _, r := range append([]struct{ field, p string }{{workspaceField, f.Dir}, {"home folder", f.Home}}, own...) {
		if err := CheckPath(r.field, r.p); err != nil {
			return err
		}
		if r.p == "/" {
			return refuse(r.field, "must not be the file system root")
		}
	}
	for _, s := range systemFolders {
		if f.Home == s {
			return refuse("home folder", "is the system folder %s: a workspace below it cannot be told from the system's own", s)
		}
	}
	switch {
	case f.Dir == f.Home:
		return refuse(workspaceField, "is the home folder itself: choose a folder in it")
	case below(f.Home, f.Dir):
		return refuse(workspaceField, "lies above the home folder")
	}
	for _, o := range own {
		if related(f.Dir, o.p) {
			return refuse(workspaceField, "is, lies in or lies above the %s %s", o.field, o.p)
		}
	}
	if below(f.Dir, f.Home) {
		for _, c := range strings.Split(f.Dir[len(f.Home)+1:], "/") {
			if strings.HasPrefix(c, ".") {
				return refuse(workspaceField, "has the component %q below the home folder: folders whose name starts with a dot hold settings and logins", c)
			}
		}
		return nil
	}
	for _, c := range strings.Split(f.Dir[1:], "/") {
		if strings.HasPrefix(c, ".") {
			return refuse(workspaceField, "has the component %q: folders whose name starts with a dot hold settings and logins", c)
		}
	}
	for _, s := range systemFolders {
		if f.Dir == s || below(f.Dir, s) {
			return refuse(workspaceField, "is or lies in the system folder %s", s)
		}
	}
	if path.Dir(f.Dir) == "/" {
		return refuse(workspaceField, "lies directly on the file system root: choose a folder in it")
	}
	return nil
}

// checkWorkspace holds the folder's fields to the kind.
func (in Inputs) checkWorkspace() error {
	switch in.Workspace {
	case "", WorkspaceClone:
		if in.Folder != (PlainFolder{}) {
			return refuse(workspaceField, "is given for the %q kind, whose folder is the layout's: name the kind %q", WorkspaceClone, WorkspacePlain)
		}
		return nil
	case WorkspacePlain:
	default:
		return refuse("workspace kind", "must be %q or %q (empty means %q)", WorkspaceClone, WorkspacePlain, WorkspaceClone)
	}
	if err := in.Folder.CheckPlace(in.StateRoot); err != nil {
		return err
	}
	// A placeholder would be a file Ataniq makes in the user's own folder.
	if len(in.ExtraPlaceholders) > 0 {
		return refuse("extra placeholders", "are given for the %q kind, in which Ataniq makes no files", WorkspacePlain)
	}
	if !in.HasGitRows() && in.GitInfoDir != "" {
		return refuse("git info folder", "is given for a folder without a .git (no git metadata folder is named)")
	}
	return nil
}
