//go:build linux

package sandboxstart

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/safefile"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
)

// PrepareConfig is what the prepare mode gives PrepareWorkspace: the inputs
// path of its command line, the identities of its working folder and of its
// own executable, its user and group (the lock's), the read rule (RootRule in
// production) and the host whose checks it runs after the making.
type PrepareConfig struct {
	InputsPath    string
	WorkDir, Self assert.FileIdentity
	UID, GID      uint32
	Rule          managedprovision.Rule
	Host          WorkloadHost
}

// prepareErr is a refusal of the prepare: its code and fixed words, never a
// value or a path.
func prepareErr(code, words string) (string, error) {
	return code, fmt.Errorf("sandboxstart: prepare refused: %s: %s", code, words)
}

// PrepareWorkspace is steps P4 to P8 of the prepare mode (N7 2.4), run once
// per project and role as the workload user, in the workspace, before root
// writes the stamp. P4: root's file by the read rule; its key is the path's,
// its workspace the working folder and the caller's own folder of mode 0700,
// and no stamp is there; it is judged for the role <project>/lead. P5: the
// tools, as the starter checks them; none is run. P6: the workspace lock. P7:
// the lead's folders (managedprovisionFolders) and the mount points; an entry
// in the way is refused and nothing is replaced or removed. P8: the own-clone
// and check steps, after the making. It returns a code of startwire.Codes()
// and an error that holds no value, or "" and nil. It writes no stamp, runs no
// git and starts no process.
func PrepareWorkspace(cfg PrepareConfig) (code string, err error) {
	m, raw, err := managedprovision.Read(cfg.Rule, cfg.InputsPath)
	if err != nil {
		return prepareErr(startwire.CodeInputsRefused, "root's inputs file is refused or its key is not its path's")
	}
	var st unix.Stat_t
	if unix.Lstat(m.Workspace, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != cfg.UID || st.Mode&0o7777 != 0o700 ||
		(assert.FileIdentity{Device: st.Dev, Inode: st.Ino}) != cfg.WorkDir {
		return prepareErr(startwire.CodeInputsRefused, "the workspace is not the working folder, the caller's own of mode 0700")
	}
	stamp, err := managedprovision.StampPath(cfg.InputsPath)
	if err != nil {
		return prepareErr(startwire.CodeInputsRefused, "the inputs path has no stamp beside it")
	}
	if there, err := managedprovision.CheckStamp(cfg.Rule, stamp); err != nil || there {
		return prepareErr(startwire.CodeInputsRefused, "the workspace is stamped as provisioned, or its stamp is damaged")
	}
	mi, err := judgeManaged(m, raw, m.Project+"/"+managedprovision.LayoutRoleLead)
	if err != nil {
		return prepareErr(startwire.CodeInputsRefused, "root's inputs are refused")
	}
	in := mi.Inputs
	if checkTools(cfg.Rule, in.Executables, cfg.Self) != nil {
		return prepareErr(startwire.CodeToolRefused, "a tool is refused")
	}
	lockPath, err := managedprovision.LockPath(cfg.InputsPath)
	var lock *managedprovision.Lock
	if err == nil {
		lock, err = managedprovision.OpenLock(cfg.Rule, lockPath, cfg.GID)
	}
	defer lock.Close()
	if err == nil {
		err = lock.Take()
	}
	switch {
	case errors.Is(err, managedprovision.ErrLockHeld):
		return prepareErr(startwire.CodeWorkspaceBusy, "the workspace lock is held")
	case err != nil:
		return prepareErr(startwire.CodeInputsRefused, "the lock file is refused")
	}
	pin, err := in.trial(cfg.UID, cfg.GID)
	if err != nil {
		return prepareErr(startwire.CodeWorkspaceRefused, "the inputs fail the sequence's checks")
	}
	if err := makeLeadFolders(m.Workspace, in, pin); err != nil {
		return prepareErr(startwire.CodeWorkspaceRefused, "a folder of the lead cannot be made, or an entry is in the way")
	}
	if mountpoints.Prepare(pin, mountpoints.PrepareOptions{NoLeadHasRun: true}) != nil {
		return prepareErr(startwire.CodeWorkspaceRefused, "a mount point cannot be made, or the clone is missing")
	}
	if rep, err := cfg.Host.CheckOwnClone(pin, cfg.UID); err != nil || !rep.OK() {
		return prepareErr(startwire.CodeWorkspaceRefused, "the own-clone check fails after the making")
	}
	if rep, err := cfg.Host.CheckMountPoints(pin); err != nil || !rep.OK() {
		return prepareErr(startwire.CodeWorkspaceRefused, "the check of the mount points fails after the making")
	}
	return "", nil
}

// managedprovisionFolders is the one written-out list of the lead's folders a
// managed workspace needs, relative to the workspace, top down: every folder
// below <state_root> that the own-clone check and the mount-point check
// require, other than the tree (root's clone) and the mirror, then
// <runtime_root>/leads/<layout_role>. The git metadata folder and the mount
// points are mountpoints.Prepare's.
func managedprovisionFolders(ws string, in Inputs, pin profile.Inputs) ([]string, error) {
	l := pin.Layout()
	cfg, err := l.ConfigDir(pin.Runtime)
	if err != nil {
		return nil, err
	}
	abs := []string{
		path.Join(l.StateRoot, "leads"), l.LeadDir(), l.Home(), l.ConfigRoot(), cfg,
		l.QargiRecords(), l.Requests(), l.Mail(),
		path.Join(in.RuntimeRoot, "leads"), RuntimeFolder(in.RuntimeRoot, in.LayoutRole),
	}
	rels := make([]string, len(abs))
	for i, p := range abs {
		rel, ok := strings.CutPrefix(p, ws+"/")
		if !ok {
			return nil, errors.New("a folder of the lead lies outside the workspace")
		}
		rels[i] = rel
	}
	return rels, nil
}

// makeLeadFolders makes the list by handle, from a handle of the workspace.
func makeLeadFolders(ws string, in Inputs, pin profile.Inputs) error {
	rels, err := managedprovisionFolders(ws, in, pin)
	if err != nil {
		return err
	}
	root, err := safefile.OpenRoot(ws)
	if err != nil {
		return err
	}
	defer root.Close()
	return managedprovision.MakeFolders(&managedprovision.Area{Root: root, Base: ws}, rels)
}
