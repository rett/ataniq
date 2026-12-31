package localagent

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/profile"
)

// CheckFolder judges the user's folder, and the agent's own folders, as they are
// now. Call it before the mount points are prepared and before every start.
func (a Agent) CheckFolder() error {
	rep, err := mountpoints.CheckPlainFolder(a.Profile, uint32(os.Geteuid()))
	if err != nil {
		return placeErr(a.Folder, err)
	}
	if !rep.OK() {
		return a.words(rep.Problems[0])
	}
	if a.GitChanged() {
		return refuse(nil, "%s/.git is not the one that Ataniq made its protected copy of: open the agent %q again", a.Folder, a.Name)
	}
	return nil
}

// lookFolder refuses what a first start would refuse in the user's folder. It
// needs nothing of the agent on the disk.
func (a Agent) lookFolder() error {
	err := mountpoints.LookPlainFolder(a.Profile)
	var p *mountpoints.Problem
	if errors.As(err, &p) && p.Kind == mountpoints.ErrMissing && strings.HasPrefix(p.Path, a.Folder+"/.git/") {
		return refuse(p, "%s/.git is not a whole repository: %s does not exist. Move .git away, or name another folder", a.Folder, p.Path)
	}
	if err != nil {
		return a.gitErr(err)
	}
	return nil
}

// words says what a problem means to the user.
func (a Agent) words(p *mountpoints.Problem) error {
	git := a.Folder + "/.git"
	if p.Path == git && p.Kind == mountpoints.ErrPlainFolder {
		info, err := os.Lstat(git)
		switch {
		case err != nil:
			return refuse(p, "%s was there when the agent %q was made and is gone: open the agent again without it, or put it back", git, a.Name)
		case !info.IsDir():
			return refuse(p, "%s is a file, so the folder is a worktree or a submodule and its repository lies elsewhere, out of the agent's reach: name the folder of the whole repository, or move .git away", git)
		}
		return refuse(p, "%s was not there when the agent %q was made. Ataniq has made no protected copy of its settings yet: open the agent again, or move .git away", git, a.Name)
	}
	if p.Path == git || strings.HasPrefix(p.Path, git+"/") {
		what, do := "cannot be used ("+p.Detail+")", "Mend it"
		switch p.Kind {
		case mountpoints.ErrSymlink:
			what, do = "is a symbolic link or lies behind one, and Ataniq follows none there", "Put the thing itself in its place"
		case mountpoints.ErrInclude:
			what, do = "has an include section, with which git reads settings from another file that Ataniq does not protect", "Remove that section"
		case mountpoints.ErrPlainFolder:
			what, do = "sends git to another folder for its settings, which Ataniq does not protect", "Name the folder of the whole repository"
		case mountpoints.ErrMissing:
			return refuse(p, "%s was not there when the agent %q was made, and it is not a whole repository: %s does not exist. Move .git away, or make a new agent for another folder", git, a.Name, p.Path)
		}
		return refuse(p, "%s %s. %s, move .git away, or make a new agent for another folder", p.Path, what, do)
	}
	switch p.Kind {
	case mountpoints.ErrMissing:
		if p.Path == a.Folder {
			return refuse(p, "the folder %s does not exist: make it first", p.Path)
		}
		return refuse(p, "%s does not exist", p.Path)
	case mountpoints.ErrWrongType:
		return refuse(p, "%s is not a folder", p.Path)
	case mountpoints.ErrOwner:
		return refuse(p, "%s belongs to another user", p.Path)
	case mountpoints.ErrMode:
		return refuse(p, "%s must be open to you alone, because an agent's own folders can hold its login: chmod 0700 %s", p.Path, p.Path)
	}
	return placeErr(p.Path, p)
}

// placeErr puts a refusal of a folder's place into words. The reasons of the
// profile's refusals are written to follow the folder's name.
func placeErr(folder string, err error) error {
	var r *profile.Refusal
	var p *mountpoints.Problem
	switch {
	case errors.As(err, &r) && r.Field == "workspace folder":
		return refuse(err, "the folder %s %s", folder, r.Reason)
	case errors.As(err, &r):
		return refuse(err, "the %s cannot be used: it %s", r.Field, r.Reason)
	case errors.As(err, &p):
		return refuse(err, "the folder %s cannot be used: %s", folder, p.Detail)
	}
	return refuse(err, "the folder %s cannot be used: %v", folder, err)
}

// GitChanged says that a .git came into the folder, went from it or was made anew
// since the record was written. [Store.RenewGit] helps.
func (a Agent) GitChanged() bool {
	return hasGit(a.Folder) != a.Profile.HasGitRows() || gitID(a.Folder) != a.gitID
}

// hasGit says that the folder has an entry .git of any kind.
func hasGit(folder string) bool {
	_, err := os.Lstat(folder + "/.git")
	return err == nil
}

// gitID tells the .git of the folder from another one with its name, or is ""
// without one. It has the inode number, which a file system can give out again,
// and the time at which the inode was made, which some file systems do not have
// and nobody can set. Both stay when the .git is moved away and back. The number
// of the device is left out, because it can change with a restart.
func gitID(folder string) string {
	var st unix.Statx_t
	if unix.Statx(unix.AT_FDCWD, folder+"/.git", unix.AT_SYMLINK_NOFOLLOW, unix.STATX_INO|unix.STATX_BTIME, &st) != nil {
		return ""
	}
	id := strconv.FormatUint(st.Ino, 10)
	if st.Mask&unix.STATX_BTIME != 0 {
		id += fmt.Sprintf("-%d.%09d", st.Btime.Sec, st.Btime.Nsec)
	}
	return id
}
