package launcher

import (
	"errors"
	"fmt"
	"os"
	"path"

	"golang.org/x/sys/unix"

	"ataniq/internal/launcher/brokerwire"
	holderwire "ataniq/internal/leadholder/wire"
)

// The runtime folders of a launch (N2 3.5), under Layout.InstanceRun/<inst16>:
//
//	holder/<stem>/              root, 0755: launch.record and peer (root, the
//	                            holder's group, 0440), and ctl/
//	holder/<stem>/ctl/          holder user, the daemon's group, 02750
//	hook/<stem>/                holder user, the workload's group, 02750
//
// The four parents (the instance run folder, the instance, holder and hook)
// are made at install time and must be root's, mode 0755. Owners are set
// through the Chown seam on the open descriptor and modes with fchmod after it,
// so the setgid bit survives.

func fchmod(f *os.File, mode uint32) error { return unix.Fchmod(int(f.Fd()), mode) }

// launchFolders is the pair of folders of one launch.
type launchFolders struct {
	cfg    *Config
	inst   *instanceConf
	proj   *projectConf
	stem   string
	launch string // absolute path of the launch folder
	hook   string // absolute path of the hook folder
}

func newLaunchFolders(cfg *Config, inst *instanceConf, proj *projectConf, holderName string) (*launchFolders, error) {
	stem, err := folderStem(holderName)
	if err != nil {
		return nil, err
	}
	return &launchFolders{
		cfg: cfg, inst: inst, proj: proj, stem: stem,
		launch: launchFolder(cfg.Root, cfg.Layout, inst.Inst16, stem),
		hook:   hookFolder(cfg.Root, cfg.Layout, inst.Inst16, stem),
	}, nil
}

// checkParents holds the four parent folders to their rules: they exist, are
// root's and have mode 0755. A missing or wrong one is a trust-root refusal.
func (lf *launchFolders) checkParents() *Refusal {
	run, err := relOf(lf.cfg.Layout.InstanceRun)
	if err != nil {
		return trustRefusal(err)
	}
	for _, rel := range []string{run, run + "/" + lf.inst.Inst16, run + "/" + lf.inst.Inst16 + "/" + holderFolderName, run + "/" + lf.inst.Inst16 + "/" + hookFolderName} {
		d, err := openTrusted(lf.cfg.Root, rel, classDir)
		if err != nil {
			return trustRefusal(err)
		}
		var st unix.Stat_t
		err = unix.Fstat(int(d.Fd()), &st)
		d.Close()
		if err != nil || st.Mode&0o7777 != 0o755 {
			return refuse(brokerwire.CodeTrustRoot, "%s: is not a folder of mode 0755", rel)
		}
	}
	return nil
}

// exists reports whether anything is at p, without following a link.
func exists(p string) (bool, error) {
	_, err := os.Lstat(p)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	}
	return false, err
}

// checkAbsent refuses a launch whose folders exist already.
func (lf *launchFolders) checkAbsent() *Refusal {
	for _, p := range []string{lf.launch, lf.hook} {
		switch ok, err := exists(p); {
		case err != nil:
			return refuse(brokerwire.CodeUnavailable, "a runtime folder cannot be examined")
		case ok:
			return refuse(brokerwire.CodeFolderExists, "%s exists", path.Base(path.Dir(p))+"/"+path.Base(p))
		}
	}
	return nil
}

// mkdirOwned makes the folder name in the open folder parent, gives it to uid
// and gid (a negative id leaves it) through the Chown seam and its mode, and
// returns it open.
func (lf *launchFolders) mkdirOwned(parent *os.File, name string, uid, gid int, mode uint32) (*os.File, error) {
	if err := unix.Mkdirat(int(parent.Fd()), name, 0o700); err != nil {
		return nil, err
	}
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	d := os.NewFile(uintptr(fd), name)
	if err := lf.cfg.Chown(d, uid, gid); err != nil {
		d.Close()
		return nil, err
	}
	if err := fchmod(d, mode); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// writeRoot writes a file of the launch folder: created exclusively without
// following a link, given to rootUID and the holder's group, mode 0440, then
// written and synced.
func (lf *launchFolders) writeRoot(dir *os.File, name string, content []byte) error {
	f, err := openAt(dir, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lf.cfg.Chown(f, rootUID, int(lf.proj.HolderGID)); err != nil {
		return err
	}
	if err := fchmod(f, recordFileMode); err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		return err
	}
	return syncFile(f)
}

// make makes both folders and what the holder finds in them: the signed line
// (with its LF) as launch.record and the peer file. It removes what it made on a failure.
func (lf *launchFolders) make(line []byte) (err error) {
	run, rerr := relOf(lf.cfg.Layout.InstanceRun)
	if rerr != nil {
		return rerr
	}
	holderParent, err := openTrusted(lf.cfg.Root, run+"/"+lf.inst.Inst16+"/"+holderFolderName, classDir)
	if err != nil {
		return err
	}
	defer holderParent.Close()
	hookParent, err := openTrusted(lf.cfg.Root, run+"/"+lf.inst.Inst16+"/"+hookFolderName, classDir)
	if err != nil {
		return err
	}
	defer hookParent.Close()
	// A failure removes only what this call made: a folder that was there
	// before is not the launcher's to remove.
	var made []string
	defer func() {
		if err != nil {
			for _, parent := range made {
				lf.removeIn(parent)
			}
		}
	}()

	peer, err := holderwire.EncodeEnrolledPeer(holderwire.EnrolledPeer{Version: 1, UID: lf.inst.DaemonUID, GID: lf.inst.DaemonGID, Cgroup: lf.inst.DaemonCgroup})
	if err != nil {
		return err
	}
	launch, err := lf.mkdirOwned(holderParent, lf.stem, rootUID, -1, launchFolderMode)
	if err != nil {
		return fmt.Errorf("the launch folder: %w", err)
	}
	made = append(made, holderFolderName)
	defer launch.Close()
	if err := lf.writeRoot(launch, recordFileName, line); err != nil {
		return fmt.Errorf("the record copy: %w", err)
	}
	if err := lf.writeRoot(launch, holderwire.PeerFileName, peer); err != nil {
		return fmt.Errorf("the peer file: %w", err)
	}
	ctl, err := lf.mkdirOwned(launch, holderwire.ControlFolderName, int(lf.proj.HolderUID), int(lf.inst.DaemonGID), ctlFolderMode)
	if err != nil {
		return fmt.Errorf("the control folder: %w", err)
	}
	ctl.Close()
	hook, err := lf.mkdirOwned(hookParent, lf.stem, int(lf.proj.HolderUID), int(lf.proj.WorkloadGID), hookFolderMode)
	if err != nil {
		return fmt.Errorf("the hook folder: %w", err)
	}
	made = append(made, hookFolderName)
	defer hook.Close()
	for _, d := range []*os.File{launch, holderParent, hook, hookParent} {
		if err := syncFile(d); err != nil {
			return err
		}
	}
	return nil
}

// remove removes both folders of the launch below their parents, without
// following a link and no deeper than the launcher made them. A folder that is
// not there is no error.
func (lf *launchFolders) remove() error {
	return errors.Join(lf.removeIn(holderFolderName), lf.removeIn(hookFolderName))
}

// removeIn removes the launch's folder below one of the two parents.
func (lf *launchFolders) removeIn(parent string) error {
	run, err := relOf(lf.cfg.Layout.InstanceRun)
	if err != nil {
		return err
	}
	d, err := openTrusted(lf.cfg.Root, run+"/"+lf.inst.Inst16+"/"+parent, classDir)
	if err != nil {
		return err
	}
	defer d.Close()
	rerr := removeBelow(int(d.Fd()), lf.stem, 0)
	syncFile(d)
	return rerr
}

// errTooDeep is returned by removeBelow for a folder deeper than the launcher
// made: it is not the launcher's to remove.
var errTooDeep = errors.New("launcher: a runtime folder is deeper than the launcher made it")

// removeBelow removes the entry name of the folder dirfd and everything under
// it with unlinkat, never following a link, and refuses to go deeper than
// removeDepth.
func removeBelow(dirfd int, name string, depth int) error {
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	switch {
	case errors.Is(err, unix.ENOENT):
		return nil
	case errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.ELOOP):
		return unlinkOne(dirfd, name, 0)
	case err != nil:
		return err
	}
	d := os.NewFile(uintptr(fd), name)
	defer d.Close()
	if depth >= removeDepth {
		return errTooDeep
	}
	names, err := d.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, n := range names {
		var st unix.Stat_t
		if err := unix.Fstatat(fd, n, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return err
		}
		if st.Mode&unix.S_IFMT == unix.S_IFDIR {
			if err := removeBelow(fd, n, depth+1); err != nil {
				return err
			}
			continue
		}
		if err := unlinkOne(fd, n, 0); err != nil {
			return err
		}
	}
	return unlinkOne(dirfd, name, unix.AT_REMOVEDIR)
}

func unlinkOne(dirfd int, name string, flags int) error {
	if err := unix.Unlinkat(dirfd, name, flags); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
}
