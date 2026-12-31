//go:build linux

package mountpoints

import (
	"errors"
	"os"
	"path"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/safefile"
)

const (
	gitRel       = ".git"
	commonDirRel = ".git/commondir"
)

// CheckPlainFolder is [CheckOwnClone] for a workspace of the kind
// [profile.WorkspacePlain]. The user's folder must:
//
//   - lie, by its real path and the real paths of the home and of Ataniq's
//     folders, at a place [profile.PlainFolder.CheckPlace] accepts;
//   - be a folder with no symbolic link at it or on the way to it, not the root
//     of a mounted file system, and owned by uid. Its mode is the user's own
//     business and is not looked at;
//   - have a .git folder exactly when the inputs name the git metadata folder.
//     A .git file, a link and a .git folder with a commondir are refused: git
//     would then read its configuration from a place that no row covers.
//
// The home, the config folder and the records, requests and mail folders are
// held to the rules of CheckOwnClone. The caller runs it before [Prepare] and
// again before every start, because the user can change the folder in between.
// It is read-only. The error is set only when the inputs are refused, or name a
// clone (a *Problem of kind ErrInvalid).
func CheckPlainFolder(in profile.Inputs, uid uint32) (Report, error) {
	if err := in.Validate(); err != nil {
		p := problem(ErrInvalid, "", "%v", err)
		p.Err = err
		return Report{}, p
	}
	if !in.PlainWorkspace() {
		return Report{}, problem(ErrInvalid, in.TreeDir(), "the inputs name a clone: CheckOwnClone checks it")
	}
	var rep Report
	rs := newRootSet(in)
	defer rs.close()
	folder, prob := lookPlain(rs, in)
	rep.add(prob)
	if folder != nil {
		info, err := folder.Lstat(".")
		switch {
		case err != nil:
			rep.add(fromErr(in.Folder.Dir, err))
		case info.UID != uid:
			rep.add(problem(ErrOwner, in.Folder.Dir, "the workspace folder is owned by uid %d, want %d", info.UID, uid))
		}
	}
	state, prob := rs.stateHandle()
	if prob != nil {
		rep.add(prob)
		return rep, nil
	}
	for _, f := range stateFolders(in) {
		if r := checkFolder(state, in.StateRoot, f.name, f.dir, uid, &rep); r != nil {
			r.Close()
		}
	}
	return rep, nil
}

// lookPlain looks at the user's folder: its place, the folder itself and its
// .git. It returns the first problem, and the folder's handle once it is open;
// the handle belongs to rs.
func lookPlain(rs *rootSet, in profile.Inputs) (*safefile.Root, *Problem) {
	if prob := realPlace(in); prob != nil {
		return nil, prob
	}
	root, prob := rs.get(in.Folder.Dir)
	if root == nil {
		return nil, prob
	}
	return root, lookPlainGit(root, in)
}

// realPlace runs the profile's rules about the place again on real paths: a
// home reached through a link would otherwise hide that the folder lies in one
// of its dot folders. It compares names and opens nothing.
func realPlace(in profile.Inputs) *Problem {
	f, state := in.Folder, in.StateRoot
	for _, p := range []*string{&f.Dir, &f.Home, &f.RuntimeDir, &f.SettingsDir, &state} {
		r, err := realOf(RealResolver, os.Readlink, *p)
		if err != nil {
			return problem(ErrUnreadable, *p, "the path cannot be resolved: %v", err)
		}
		*p = r
	}
	if f.Dir != in.Folder.Dir {
		return problem(ErrSymlink, in.Folder.Dir, "the workspace folder is reached through a symbolic link: its real path is %s", f.Dir)
	}
	if err := f.CheckPlace(state); err != nil {
		p := problem(ErrPlainFolder, in.Folder.Dir, "on real paths: %v", err)
		p.Err = err
		return p
	}
	return nil
}

// openPlain opens the user's folder. It lies outside the state root, so the
// folder that holds it is looked up from the root of the file system without
// following a link, and the folder itself beneath that handle. That is the walk
// the plan's pass-through step makes for the row, and it crosses no mount point
// at the last step, which refuses the root of a mounted file system.
func openPlain(dir string) (*safefile.Root, *Problem) {
	parent, err := safefile.OpenRootNoLinks(path.Dir(dir))
	if err != nil {
		return nil, fromErr(dir, err)
	}
	defer parent.Close()
	r, err := parent.SubRoot(path.Base(dir))
	if errors.Is(err, safefile.ErrEscapes) {
		p := problem(ErrPlainFolder, dir, "is the root of a mounted file system: choose a folder in it")
		p.Err = err
		return nil, p
	}
	if err != nil {
		return nil, fromErr(dir, err)
	}
	afterSubRoot(dir)
	return r, nil
}

// lookPlainGit compares the folder's .git with what the inputs claim.
func lookPlainGit(root *safefile.Root, in profile.Inputs) *Problem {
	host := in.Folder.Dir + "/" + gitRel
	info, err := root.Lstat(gitRel)
	switch {
	case isNotExist(err):
		if in.HasGitRows() {
			return problem(ErrPlainFolder, host, "does not exist, and the inputs name a git metadata folder for it")
		}
		return nil
	case err != nil:
		return fromErr(host, err)
	case info.IsSymlink():
		return problem(ErrSymlink, host, "the .git entry is a symbolic link")
	case info.IsRegular():
		return problem(ErrPlainFolder, host, "a .git file means a worktree or a submodule, whose repository lies elsewhere")
	case !info.IsDir():
		return problem(ErrWrongType, host, "the .git entry is %s, not a folder", describe(info))
	case !in.HasGitRows():
		return problem(ErrPlainFolder, host, "exists, and the inputs name no git metadata folder: its config, hooks and info would not be covered")
	}
	switch _, err := root.Lstat(commonDirRel); {
	case err == nil:
		return problem(ErrPlainFolder, in.Folder.Dir+"/"+commonDirRel, "sends git to another folder for its configuration, which no row covers")
	case !isNotExist(err):
		return fromErr(in.Folder.Dir+"/"+commonDirRel, err)
	}
	return nil
}
