package localagent

import (
	"errors"
	"os"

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
	if rep.OK() {
		return nil
	}
	return a.words(rep.Problems[0])
}

// words says what a problem means to the user.
func (a Agent) words(p *mountpoints.Problem) error {
	git := a.Folder + "/.git"
	if p.Path == git && p.Kind == mountpoints.ErrPlainFolder {
		info, err := os.Lstat(git)
		switch {
		case err != nil:
			return refuse(p, "%s was there when the agent %q was made and is gone: put it back, or make a new agent for the folder", git, a.Name)
		case !info.IsDir():
			return refuse(p, "%s is a file, so the folder is a worktree or a submodule and its repository lies elsewhere, out of the agent's reach: name the folder of the whole repository", git)
		}
		return refuse(p, "%s was not there when the agent %q was made. Ataniq keeps a repository's own settings read-only, and must do so from an agent's first start on: make a new agent for the folder, or move .git away", git, a.Name)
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

// hasGit says that the folder has an entry .git of any kind.
func hasGit(folder string) bool {
	_, err := os.Lstat(folder + "/.git")
	return err == nil
}
