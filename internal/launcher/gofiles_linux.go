package launcher

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"

	"ataniq/internal/unitid"
)

// diskGoFiles is the go-file store on the file system: Root, then
// Layout.LauncherRun, then the go folder, one empty file per unit name. A
// start of a bound unit is conditional on its go-file (ConditionPathExists), so
// removing the file takes the start away from every job that has not run.
type diskGoFiles struct {
	cfg *Config
}

// newDiskGoFiles returns the store of cfg's run folder.
func newDiskGoFiles(cfg *Config) *diskGoFiles { return &diskGoFiles{cfg: cfg} }

func (g *diskGoFiles) rel() (string, error) {
	r, err := relOf(g.cfg.Layout.LauncherRun)
	if err != nil {
		return "", err
	}
	return r + "/" + goFolderName, nil
}

func checkGoName(name string) error {
	if _, _, err := unitid.ParseName(name); err != nil {
		return fmt.Errorf("launcher: %q is not a managed unit name", name)
	}
	return nil
}

// Path returns the go-file path of a unit name: Root, the run folder, the go
// folder and the name.
func (g *diskGoFiles) Path(name string) string {
	return g.cfg.hostPath(g.cfg.Layout.LauncherRun, goFolderName, name)
}

// Place makes the go-file with O_CREAT|O_EXCL and O_NOFOLLOW, owned by rootUID,
// mode 0644, and syncs it and the folder. A file that exists is
// ErrGoFilePresent, and nothing is changed.
func (g *diskGoFiles) Place(name string) error {
	if err := checkGoName(name); err != nil {
		return err
	}
	rel, err := g.rel()
	if err != nil {
		return err
	}
	d, err := openTrusted(g.cfg.Root, rel, classDir)
	if err != nil {
		return err
	}
	defer d.Close()
	f, err := openAt(d, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, goFileMode)
	if err != nil {
		if errors.Is(err, unix.EEXIST) {
			return fmt.Errorf("%w: %s", ErrGoFilePresent, name)
		}
		return err
	}
	defer f.Close()
	if err := unix.Fchown(int(f.Fd()), rootUID, -1); err != nil {
		unix.Unlinkat(int(d.Fd()), name, 0)
		return err
	}
	if err := f.Chmod(goFileMode); err != nil {
		unix.Unlinkat(int(d.Fd()), name, 0)
		return err
	}
	if err := syncFile(f); err != nil {
		unix.Unlinkat(int(d.Fd()), name, 0)
		return err
	}
	return syncFile(d)
}

// Remove removes the go-file and syncs the folder. An absent file is no error.
func (g *diskGoFiles) Remove(name string) error {
	if err := checkGoName(name); err != nil {
		return err
	}
	rel, err := g.rel()
	if err != nil {
		return err
	}
	d, err := openTrusted(g.cfg.Root, rel, classDir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := unix.Unlinkat(int(d.Fd()), name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return syncFile(d)
}

// Present reports whether an entry of that name exists in the go folder.
func (g *diskGoFiles) Present(name string) (bool, error) {
	if err := checkGoName(name); err != nil {
		return false, err
	}
	rel, err := g.rel()
	if err != nil {
		return false, err
	}
	d, err := openTrusted(g.cfg.Root, rel, classDir)
	if err != nil {
		return false, err
	}
	defer d.Close()
	var st unix.Stat_t
	switch err := unix.Fstatat(int(d.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); {
	case err == nil:
		return true, nil
	case errors.Is(err, unix.ENOENT):
		return false, nil
	default:
		return false, err
	}
}

var _ GoFiles = (*diskGoFiles)(nil)
