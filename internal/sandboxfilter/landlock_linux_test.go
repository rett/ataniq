package sandboxfilter

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

// fakeLandlock is a kernel with a chosen ABI that accepts the rights up to it.
type fakeLandlock struct {
	version   int
	versionEr error
	fs        uint64 // the rights this kernel knows
	net       uint64
	scope     uint64
	created   []rulesetAttr
	restricts int
	open      int
	probeErr  func(rulesetAttr) error // a failure of one Create call
}

func (f *fakeLandlock) Version() (int, error) { return f.version, f.versionEr }

func (f *fakeLandlock) Create(a rulesetAttr) (int, error) {
	if f.probeErr != nil {
		if err := f.probeErr(a); err != nil {
			return -1, err
		}
	}
	if a.handledFS&^f.fs != 0 || a.handledNet&^f.net != 0 || a.scoped&^f.scope != 0 {
		return -1, unix.EINVAL
	}
	f.created = append(f.created, a)
	f.open++
	return 100 + len(f.created), nil
}

func (f *fakeLandlock) Close(int) { f.open-- }

func (f *fakeLandlock) Restrict(int) error { f.restricts++; return nil }

func (f *fakeLandlock) last() rulesetAttr { return f.created[len(f.created)-1] }

func init() {
	n4Case("LandlockMissingFailsClosed", func(t *testing.T) {
		const all = 1<<17 - 1
		for _, tc := range []struct {
			name string
			k    fakeLandlock
			min  int
			want error
		}{
			{"no syscall", fakeLandlock{versionEr: unix.ENOSYS}, 1, ErrLandlockMissing},
			{"disabled at boot", fakeLandlock{versionEr: unix.EOPNOTSUPP}, 1, ErrLandlockMissing},
			{"abi below required", fakeLandlock{version: 3, fs: 0x7fff}, 4, ErrLandlockABI},
			{"abi zero is below the floor", fakeLandlock{version: 0, fs: all}, 0, ErrLandlockABI},
			{"answers like another syscall", fakeLandlock{version: 1}, 1, ErrLandlockMissing},
			{"abi 3 without truncate", fakeLandlock{version: 3, fs: 0x3fff}, 1, ErrLandlockRights},
			{"abi 2 without refer", fakeLandlock{version: 2, fs: 0x1fff}, 1, ErrLandlockRights},
			{"abi 5 without ioctl", fakeLandlock{version: 5, fs: 0x7fff}, 1, ErrLandlockRights},
			{"abi 1 without a make right", fakeLandlock{version: 1, fs: 0x1fff &^ unix.LANDLOCK_ACCESS_FS_MAKE_SYM}, 1, ErrLandlockRights},
		} {
			k := tc.k
			_, err := restrictFiles(&k, tc.min)
			if !errors.Is(err, tc.want) {
				t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
			}
			if k.restricts != 0 || k.open != 0 {
				t.Errorf("%s: restricted %d times, %d rulesets open", tc.name, k.restricts, k.open)
			}
		}
		// A probe that fails for another reason than an unknown right leaves
		// the handled set unknown: ENOMEM on any one of them is a failure and
		// nothing is restricted.
		for _, tc := range []struct {
			name string
			fail func(rulesetAttr) error
		}{
			{"file right", func(a rulesetAttr) error {
				if a.handledFS == unix.LANDLOCK_ACCESS_FS_TRUNCATE {
					return unix.ENOMEM
				}
				return nil
			}},
			{"first file right", func(a rulesetAttr) error {
				if a.handledFS == unix.LANDLOCK_ACCESS_FS_EXECUTE {
					return unix.ENOMEM
				}
				return nil
			}},
			{"net right", func(a rulesetAttr) error {
				if a.handledNet == unix.LANDLOCK_ACCESS_NET_BIND_TCP {
					return unix.ENOMEM
				}
				return nil
			}},
			{"scope", func(a rulesetAttr) error {
				if a.scoped == unix.LANDLOCK_SCOPE_SIGNAL {
					return unix.EPERM
				}
				return nil
			}},
			{"final ruleset", func(a rulesetAttr) error {
				if a.handledFS == 1<<17-1 {
					return unix.ENOMEM
				}
				return nil
			}},
		} {
			k := fakeLandlock{version: 99, fs: all, net: 0xf, scope: 0x3, probeErr: tc.fail}
			_, err := restrictFiles(&k, 1)
			if err == nil || errors.Is(err, ErrLandlockMissing) || errors.Is(err, ErrLandlockABI) {
				t.Errorf("probe failure (%s): %v", tc.name, err)
			}
			if k.restricts != 0 || k.open != 0 {
				t.Errorf("probe failure (%s): restricted %d times, %d rulesets open", tc.name, k.restricts, k.open)
			}
		}
		k0 := fakeLandlock{version: 99, fs: all, net: 0xf, scope: 0x3, probeErr: func(a rulesetAttr) error {
			if a.handledFS == unix.LANDLOCK_ACCESS_FS_TRUNCATE {
				return unix.ENOMEM
			}
			return nil
		}}
		if _, err := restrictFiles(&k0, 1); !errors.Is(err, unix.ENOMEM) {
			t.Errorf("the probe's error is lost: %v", err)
		}
		// Another failure is no success either.
		k := fakeLandlock{versionEr: unix.EPERM}
		if _, err := restrictFiles(&k, 1); err == nil || k.restricts != 0 {
			t.Errorf("a failed version query was taken for success: %v", err)
		}
		// The architecture check comes first and is not Landlock's.
		if err := RequireArch("arm64"); !errors.Is(err, ErrUnsupportedArch) {
			t.Fatal(err)
		}
	})
	n4Case("LandlockHandlesWhatTheKernelKnowsAndGrantsNone", func(t *testing.T) {
		var every uint64
		for _, r := range fsRights {
			every |= r
		}
		for _, tc := range []struct {
			name           string
			k              fakeLandlock
			fs, net, scope uint64
		}{
			{"abi 1", fakeLandlock{version: 1, fs: 0x1fff}, 0x1fff, 0, 0},
			{"abi 3", fakeLandlock{version: 3, fs: 0x7fff}, 0x7fff, 0, 0},
			{"newest known", fakeLandlock{version: 99, fs: every, net: 0xf, scope: 0x3}, every, 0xf, 0x3},
			{"kernel knows a right this build does not", fakeLandlock{version: 99, fs: every | 1<<40, net: 0xf, scope: 0x3}, every, 0xf, 0x3},
		} {
			k := tc.k
			abi, err := restrictFiles(&k, 1)
			if err != nil || abi != tc.k.version {
				t.Fatalf("%s: abi %d: %v", tc.name, abi, err)
			}
			got := k.last()
			if got.handledFS != tc.fs || got.handledNet != tc.net || got.scoped != tc.scope {
				t.Errorf("%s: handled %#x %#x %#x, want %#x %#x %#x", tc.name, got.handledFS, got.handledNet, got.scoped, tc.fs, tc.net, tc.scope)
			}
			if k.restricts != 1 || k.open != 0 {
				t.Errorf("%s: restricted %d times, %d rulesets left open", tc.name, k.restricts, k.open)
			}
		}
	})
}
