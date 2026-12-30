package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ataniq/internal/instanceid"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadlock"
	"ataniq/internal/leadregistry"
	"golang.org/x/sys/unix"
)

type initOptions struct {
	managed, restored, leaveJournal bool
}

func (a *app) initCmd(args []string) int {
	var stateDir string
	var label *string
	var opts initOptions
	if code := a.flags("init", args, func(fs *flag.FlagSet) {
		fs.StringVar(&stateDir, "state-dir", "", "state folder")
		fs.BoolVar(&opts.managed, "managed", false, "initialize managed control and identity, leaving the registry for first start")
		fs.BoolVar(&opts.restored, "restored", false, "start a fresh store incarnation for a restored authority key")
		fs.BoolVar(&opts.leaveJournal, "leave-old-journal", false, "acknowledge that the journal left in place will be unusable after restore")
		fs.Func("label", "display label", func(value string) error {
			label = &value
			return instanceid.ValidateLabel(value)
		})
	}); code >= 0 {
		return code
	}
	if opts.managed && opts.restored {
		fmt.Fprintln(a.stderr, "ataniqd init: --managed and --restored exclude each other")
		return leaddaemon.ExitUsage
	}
	if os.Geteuid() == 0 {
		fmt.Fprintln(a.stderr, "ataniqd init: refusing to initialize as root")
		return leaddaemon.ExitConfig
	}
	if stateDir == "" {
		var err error
		if stateDir, err = leaddaemon.DefaultStateDir(a.getenv); err != nil {
			fmt.Fprintln(a.stderr, "ataniqd init:", err)
			return leaddaemon.ExitConfig
		}
	}
	if opts.restored && label != nil {
		fmt.Fprintln(a.stderr, "ataniqd init: --restored and --label exclude each other")
		return leaddaemon.ExitUsage
	}
	if opts.leaveJournal && !opts.restored {
		fmt.Fprintln(a.stderr, "ataniqd init: --leave-old-journal requires --restored")
		return leaddaemon.ExitUsage
	}
	result, err := a.initializeInstance(stateDir, label, opts)
	if err != nil {
		fmt.Fprintln(a.stderr, "ataniqd init:", leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitState
	}
	id := result.Identity
	fmt.Fprintf(a.stdout, "authority=%s\nincarnation=%s\n", id.Authority, id.Incarnation)
	if id.Label != "" {
		fmt.Fprintf(a.stdout, "label=%s\n", leaddaemon.SafeText(id.Label))
	}
	switch result.Journal {
	case "migrated":
		fmt.Fprintf(a.stdout, "journal=migrated records=%d backup=%s/%s\n", result.Records, leaddaemon.RegistryDirName, leadregistry.LegacyFileName)
	case "none", "created", "existing":
		fmt.Fprintf(a.stdout, "journal=%s\n", result.Journal)
	}
	return leaddaemon.ExitOK
}

func (a *app) initializeInstance(stateDir string, label *string, opts initOptions) (leadregistry.InitResult, error) {
	// Do not follow an alias to create directories or lock the wrong root.
	if opts.managed || opts.restored {
		if err := checkControlPath(stateDir); err != nil {
			return leadregistry.InitResult{}, err
		}
	}
	root, err := instanceid.OpenRoot(stateDir, !opts.restored)
	if err != nil {
		return leadregistry.InitResult{}, err
	}
	defer root.Close()
	// Serialize initializers, including restore on a root with no journal.
	if err := unix.Flock(int(root.Fd()), unix.LOCK_EX); err != nil {
		return leadregistry.InitResult{}, err
	}
	if opts.managed || opts.restored {
		if err := checkPinnedControlRoot(root); err != nil {
			return leadregistry.InitResult{}, err
		}
	}
	if !opts.managed {
		if err := a.cleanRegistryChecks(root); err != nil {
			return leadregistry.InitResult{}, err
		}
	}
	current, err := instanceid.CheckInit(root, opts.restored)
	if errors.Is(err, instanceid.ErrMissing) {
		return leadregistry.InitResult{}, missingKeyError(stateDir, root)
	}
	if err != nil {
		return leadregistry.InitResult{}, err
	}
	if current.Authority != "" && label != nil {
		return leadregistry.InitResult{}, fmt.Errorf("%s already exists; --label is accepted only on first init", filepath.Join(stateDir, instanceid.FileName))
	}
	// Never take the creating, PID-writing lock on a managed retry.
	create := opts.managed && current.Authority == ""
	var provision bool
	if opts.restored || create {
		if create && current.Incarnation != "" {
			return leadregistry.InitResult{}, fmt.Errorf("managed init: missing key with existing incarnation; see %s", restoreGuide)
		}
		provision, err = cleanControlRoot(root)
		if err != nil {
			return leadregistry.InitResult{}, err
		}
		if create && !provision {
			return leadregistry.InitResult{}, errors.New("managed init requires a new root without a registry")
		}
		lock, err := acquireInitLock(root)
		if err != nil {
			return leadregistry.InitResult{}, err
		}
		defer lock.Release()
	}
	var display string
	if label != nil {
		display = *label
	}
	var result leadregistry.InitResult
	switch {
	case opts.restored:
		header, err := leadregistry.ReadHeaderAt(root)
		if err != nil {
			return leadregistry.InitResult{}, fmt.Errorf("%s: %w", journalPath(stateDir), err)
		}
		if header != nil {
			warning := fmt.Sprintf("the journal at %s will be unusable in the new incarnation", journalPath(stateDir))
			if !opts.leaveJournal {
				return leadregistry.InitResult{}, fmt.Errorf("%s; move it offline or acknowledge with --leave-old-journal; see %s", warning, restoreGuide)
			}
			fmt.Fprintf(a.stderr, "ataniqd init: warning: %s; see %s\n", leaddaemon.SafeText(warning), restoreGuide)
		}
		// Restore precedes the choice of managed or ordinary registry. Only
		// this call can attest that the incarnation really is new.
		result.Identity, err = instanceid.RestoreAt(root)
		if err != nil {
			return result, err
		}
	case opts.managed:
		result, err = leadregistry.InitManagedInstanceAt(root, display)
	default:
		result, err = leadregistry.InitInstanceAt(root, leaddaemon.RegistryDirName, display)
	}
	if err != nil {
		if errors.Is(err, instanceid.ErrMissing) {
			return result, missingKeyError(stateDir, root)
		}
		var pe *os.PathError
		if errors.As(err, &pe) {
			if !filepath.IsAbs(pe.Path) {
				return result, &os.PathError{Op: pe.Op, Path: filepath.Join(stateDir, pe.Path), Err: pe.Err}
			}
			return result, err
		}
		return result, fmt.Errorf("%s: %w", journalPath(stateDir), err)
	}
	if provision {
		err = leaddaemon.InitManagedControl(root, result.Binding)
	} else if opts.managed {
		_, err = leaddaemon.VerifyStoppedControl(stateDir, uint32(os.Geteuid()), result.Binding)
	}
	if err != nil {
		return result, fmt.Errorf("managed control requires owner review: %w", err)
	}
	return result, nil
}

// Acquire writes a PID. A linked lock could overwrite another file, and
// the stopped verifier requires a private 0600 lock.
func acquireInitLock(root *os.File) (*leadlock.Lock, error) {
	path := leadlock.DaemonPath(root.Name())
	var st unix.Stat_t
	err := unix.Fstatat(int(root.Fd()), filepath.Base(path), &st, unix.AT_SYMLINK_NOFOLLOW)
	if err != nil && err != unix.ENOENT {
		return nil, err
	}
	if err == nil && (st.Mode != unix.S_IFREG|0600 || st.Nlink != 1 || st.Uid != uint32(os.Geteuid())) {
		return nil, fmt.Errorf("%s: %w", path, leadlock.ErrUnsafeFile)
	}
	return leadlock.Acquire(path)
}

// Check for old stores before publishing an identity or replacing its
// incarnation. InitManagedControl checks again under both locks.
func cleanControlRoot(root *os.File) (bool, error) {
	var st unix.Stat_t
	for _, name := range []string{leaddaemon.SeatGateDirName, managedControlDirName, "control.pin", "control.pin.tmp"} {
		if err := unix.Fstatat(int(root.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != unix.ENOENT {
			return false, fmt.Errorf("cannot establish absence of %s; preserve the old root and see %s", name, restoreGuide)
		}
	}
	// An ordinary restore may leave an old registry in place.
	err := unix.Fstatat(int(root.Fd()), leaddaemon.RegistryDirName, &st, unix.AT_SYMLINK_NOFOLLOW)
	if err == unix.ENOENT {
		return true, nil
	}
	return false, err
}

func initHint(stateDir string) string {
	return "ataniqd init --state-dir '" + strings.ReplaceAll(stateDir, "'", `'"'"'`) + "'"
}

func journalPath(stateDir string) string {
	return filepath.Join(stateDir, leaddaemon.RegistryDirName, leadregistry.FileName)
}

const restoreGuide = "docs/federation.md#restore-an-instance"

func missingKeyError(state string, root *os.File) error {
	hint := "for a new or pre-identity root use " + initHint(state) + "; for a restore see " + restoreGuide
	if root != nil {
		header, err := leadregistry.ReadHeaderAt(root)
		switch {
		case err != nil:
			hint = fmt.Sprintf("cannot inspect %s: %v; see %s", journalPath(state), err, restoreGuide)
		case header == nil:
			if remaining, err := instanceid.CheckInit(root, false); err == nil && remaining.Incarnation != "" {
				hint = "no journal confirms the missing key; follow the restore procedure in " + restoreGuide + "; if first init was interrupted, retry " + initHint(state)
			}
		case header.Authority != "":
			remaining, err := instanceid.CheckInit(root, false)
			if err == nil && remaining.Incarnation == header.Incarnation {
				hint = fmt.Sprintf("the journal matches this store incarnation; if the root is intact, put the original key for authority %s back in place", header.Authority)
			} else {
				hint = "the journal belongs to another or missing incarnation; follow the restore procedure in " + restoreGuide
			}
		}
	}
	return fmt.Errorf("%s: %w; %s", filepath.Join(state, instanceid.FileName), instanceid.ErrMissing, hint)
}

func (a *app) requireInstance(cfg leaddaemon.Config, inspect func(*os.File, instanceid.Binding) error) error {
	if os.Geteuid() == 0 {
		return &leaddaemon.StartupError{Step: leaddaemon.StepConfig, Err: errors.New("refusing to run as root")}
	}
	root, err := instanceid.OpenRoot(cfg.StateDir, false)
	var id instanceid.Identity
	if err == nil {
		defer root.Close()
		id, err = instanceid.LoadRoot(root)
	}
	if err == nil && inspect != nil {
		if err := inspect(root, id.Binding); err != nil {
			return &leaddaemon.StartupError{Step: leaddaemon.StepRegistry, Err: err}
		}
	}
	if err == nil {
		return nil
	}
	// Keep the place refusal ahead of any suggestion to initialize a
	// scratch directory. The daemon checks the place on successful runs.
	if placeErr := checkInstancePlace(cfg, a.getenv); placeErr != nil {
		return &leaddaemon.StartupError{Step: leaddaemon.StepConfig, Err: placeErr}
	}
	if errors.Is(err, instanceid.ErrMissing) {
		err = missingKeyError(cfg.StateDir, root)
	}
	return &leaddaemon.StartupError{Step: leaddaemon.StepState, Err: err}
}

func checkRegistryHeader(root *os.File, binding instanceid.Binding) error {
	header, err := leadregistry.ReadHeaderAt(root)
	if err == nil && header != nil {
		switch {
		case header.Authority == "":
			err = leadregistry.ErrUnbound
		case *header != binding:
			err = leadregistry.ErrForeignInstance
		}
	}
	return err
}
