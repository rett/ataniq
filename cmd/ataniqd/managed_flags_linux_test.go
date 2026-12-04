package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadunit"
)

// managedRig is a test app for run --managed: temporary XDG folders that must
// stay empty, a valid config file in a temporary tree that must stay
// unchanged, and a count of every call that would read or make something.
type managedRig struct {
	*testApp
	base, xdgState, xdgRuntime, config string
	managerCalls                       int
	// seamCalls counts the calls of every seam of managed mode, by name.
	seamCalls map[string]int
}

func newManagedRig(t *testing.T) *managedRig {
	t.Helper()
	base := shortDir(t)
	r := &managedRig{base: base, xdgState: filepath.Join(base, "xdg-state"), xdgRuntime: filepath.Join(base, "xdg-run")}
	for _, d := range []string{r.xdgState, r.xdgRuntime, filepath.Join(base, "home"), filepath.Join(base, "etc")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r.config = filepath.Join(base, "etc", "managed.json")
	if err := os.WriteFile(r.config, []byte(goldenConfig()), 0o600); err != nil {
		t.Fatal(err)
	}
	r.testApp = newTestApp(t, map[string]string{
		"HOME": filepath.Join(base, "home"), "XDG_STATE_HOME": r.xdgState, "XDG_RUNTIME_DIR": r.xdgRuntime,
	})
	r.newManager = func(context.Context) (leadunit.Manager, error) {
		r.managerCalls++
		return r.fake, nil
	}
	r.seamCalls = map[string]int{}
	r.readManagedConfig = func(string) (managedConfig, error) {
		r.seamCalls["readManagedConfig"]++
		return managedConfig{}, errors.New("the test's config reader")
	}
	r.loadActivation = func() activation.State {
		r.seamCalls["loadActivation"]++
		return activation.State{Status: activation.Invalid}
	}
	r.hashExe = func(string) (string, error) {
		r.seamCalls["hashExe"]++
		return "", errors.New("the test's hasher")
	}
	r.now = func() time.Time {
		r.seamCalls["now"]++
		return time.Time{}
	}
	r.geteuid = func() int {
		r.seamCalls["geteuid"]++
		return 61001
	}
	return r
}

// managedTree is a listing of every entry below base: its path, its mode and, for
// a file, the SHA-256 of its bytes, for a link its target.
func managedTree(t *testing.T, base string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		line := fmt.Sprintf("%s %v", strings.TrimPrefix(p, base), info.Mode())
		switch {
		case info.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(b)
			line += " " + hex.EncodeToString(sum[:])
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			line += " -> " + target
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// untouched checks that the run read and made nothing: no call that reads or
// builds, nothing on standard output, the XDG folders empty and the tree as it
// was.
func (r *managedRig) untouched(t *testing.T, before []string) {
	t.Helper()
	if r.managerCalls != 0 {
		t.Errorf("the manager factory was called %d times", r.managerCalls)
	}
	for name, n := range r.seamCalls {
		if n != 0 {
			t.Errorf("the seam %s was called %d times", name, n)
		}
	}
	if r.out.Len() != 0 {
		t.Errorf("stdout %q", r.out.String())
	}
	for _, d := range []string{r.xdgState, r.xdgRuntime} {
		entries, err := os.ReadDir(d)
		if err != nil || len(entries) != 0 {
			t.Errorf("%s: %v %v", d, entries, err)
		}
	}
	if after := managedTree(t, r.base); !slices.Equal(before, after) {
		t.Errorf("the tree changed:\nbefore %q\nafter  %q", before, after)
	}
}

// composedOnly checks a run of a build that composes (the dev launch build):
// no not-ready line, and the run went through the rig's config reader, which
// refuses, and nothing else; the read is then forgotten, for untouched.
func (r *managedRig) composedOnly(t *testing.T, code int) {
	t.Helper()
	if code != leaddaemon.ExitConfig || strings.Contains(r.err.String(), notReadyLine) || r.seamCalls["readManagedConfig"] != 1 {
		t.Errorf("exit %d, stderr %q, config reads %d", code, r.err.String(), r.seamCalls["readManagedConfig"])
	}
	delete(r.seamCalls, "readManagedConfig")
}

// taggedBuild is a build that refuses --managed for its tag.
const taggedBuild = canaryBuild || ownerChannelBuild

// tagRefusal checks the refusal of a tagged build: exit 2 and a line that
// names every tag of the build.
func tagRefusal(t *testing.T, code int, stderr string) {
	t.Helper()
	if code != leaddaemon.ExitUsage || !strings.Contains(stderr, "never runs managed") {
		t.Errorf("exit %d, stderr %q; want the tag refusal at exit 2", code, stderr)
	}
	for tag, on := range map[string]bool{"ataniq_canary": canaryBuild, "ataniq_ownerchannel": ownerChannelBuild} {
		if strings.Contains(stderr, tag) != on {
			t.Errorf("stderr %q: names %s %v, want %v", stderr, tag, !on, on)
		}
	}
}

// refusedRuns are the command lines of run --managed that every build refuses
// at exit 2 before it reads anything, by the refusal the case names.
func refusedRuns(config string) map[string][][]string {
	return map[string][][]string{
		"scratch": {{"run", "--managed", config, "--scratch", config}, {"run", "--scratch", config, "--managed", config}},
		"canary":  {{"run", "--managed", config, "--canary", config}, {"run", "--canary", config, "--managed", config}},
		"owner": {
			{"run", "--managed", config, "--owner-channel"}, {"run", "--owner-channel", "--managed", config},
			{"run", "--managed", config, "--trial"}, {"run", "--managed", config, "--owner-settings", "/srv/settings"},
			{"run", "--managed", config, "--check"},
		},
		"seat-gate": {{"run", "--managed", config, "--seat-gate", "192.0.2.10:7443"}, {"run", "--seat-gate", "192.0.2.10:7443", "--managed", config}},
		"roots": {
			{"run", "--state-dir", "/srv/state", "--managed", config}, {"run", "--managed", config, "--state-dir", "/srv/state"},
			{"run", "--runtime-dir", "/srv/run", "--managed", config}, {"run", "--managed", config, "--runtime-dir", "/srv/run"},
		},
		"path": {
			{"run", "--managed", ""}, {"run", "--managed", "etc/managed.json"}, {"run", "--managed", "/"},
			{"run", "--managed", "/etc/../etc/managed.json"}, {"run", "--managed", "/etc//managed.json"},
			{"run", "--managed", "/etc/managed.json/"}, {"run", "--managed", "/etc/managed\x00.json"},
		},
		"twice": {{"run", "--managed", config, "--managed", config}},
	}
}

func TestManagedFlags(t *testing.T) {
	// The flags of the other modes: undefined in a build without their tag (the
	// flag package refuses them), refused for the tag in a build with one.
	for name, group := range map[string]string{
		"RefusesScratch": "scratch", "RefusesCanary": "canary", "RefusesOwnerChannel": "owner", "RefusesSeatGate": "seat-gate",
	} {
		t.Run(name, func(t *testing.T) {
			for _, args := range refusedRuns("/etc/managed.json")[group] {
				r := newManagedRig(t)
				before := managedTree(t, r.base)
				if code := r.run(args); code != leaddaemon.ExitUsage {
					t.Errorf("%q: exit %d, want 2; stderr %q", args, code, r.err.String())
				}
				if taggedBuild {
					// The tag refusal comes first, unless the flag package
					// refused a flag this build does not define.
					if !strings.Contains(r.err.String(), "flag provided but not defined") {
						tagRefusal(t, leaddaemon.ExitUsage, r.err.String())
					}
				}
				r.untouched(t, before)
			}
		})
	}

	t.Run("RefusesRoots", func(t *testing.T) {
		for _, args := range refusedRuns("/etc/managed.json")["roots"] {
			r := newManagedRig(t)
			before := managedTree(t, r.base)
			code := r.run(args)
			if taggedBuild {
				tagRefusal(t, code, r.err.String())
			} else {
				flagName := "--state-dir"
				if slices.Contains(args, "--runtime-dir") {
					flagName = "--runtime-dir"
				}
				want := "ataniqd run: " + flagName + " is refused with --managed: the roots and the mode are the config's\n"
				if code != leaddaemon.ExitUsage || r.err.String() != want {
					t.Errorf("%q: exit %d, stderr %q; want 2 and %q", args, code, r.err.String(), want)
				}
			}
			r.untouched(t, before)
		}
	})

	t.Run("ReadsNothingOnRefusal", func(t *testing.T) {
		r0 := newManagedRig(t)
		for group, runs := range refusedRuns(r0.config) {
			for _, args := range runs {
				r := newManagedRig(t)
				// The config of this rig, not of r0, so that a read of it
				// would be a read in the tree under watch.
				for i, a := range args {
					if a == r0.config {
						args[i] = r.config
					}
				}
				before := managedTree(t, r.base)
				if code := r.run(args); code != leaddaemon.ExitUsage {
					t.Errorf("%s %q: exit %d, want 2", group, args, code)
				}
				r.untouched(t, before)
			}
		}
		r := newManagedRig(t)
		if code := r.run([]string{"run", "--managed", r.config, "--managed", r.config}); code != leaddaemon.ExitUsage ||
			!strings.Contains(r.err.String(), "--managed is given more than once") {
			t.Errorf("--managed twice: exit %d, stderr %q", code, r.err.String())
		}
	})

	t.Run("NeedsAbsoluteConfig", func(t *testing.T) {
		for _, args := range refusedRuns("")["path"] {
			r := newManagedRig(t)
			before := managedTree(t, r.base)
			code := r.run(args)
			if taggedBuild {
				tagRefusal(t, code, r.err.String())
			} else if code != leaddaemon.ExitUsage || !strings.Contains(r.err.String(), "CONFIG must be a clean absolute path") {
				t.Errorf("%q: exit %d, stderr %q", args, code, r.err.String())
			}
			r.untouched(t, before)
		}
	})

	t.Run("NotReadyRefusedInRelease", func(t *testing.T) {
		r := newManagedRig(t)
		before := managedTree(t, r.base)
		code := r.run([]string{"run", "--managed", "/abs/CONFIG"})
		if taggedBuild {
			tagRefusal(t, code, r.err.String())
		} else if managedComposes {
			r.composedOnly(t, code)
		} else if code != leaddaemon.ExitConfig || r.err.String() != notReadyLine+"\n" {
			t.Errorf("exit %d, stderr %q; want 10 and the not-ready line", code, r.err.String())
		}
		r.untouched(t, before)
	})

	t.Run("NotReadyReadsNothing", func(t *testing.T) {
		r := newManagedRig(t)
		before := managedTree(t, r.base)
		code := r.run([]string{"run", "--managed", r.config})
		if taggedBuild {
			tagRefusal(t, code, r.err.String())
		} else if managedComposes {
			r.composedOnly(t, code)
		} else if code != leaddaemon.ExitConfig || !strings.Contains(r.err.String(), "managed-not-ready") {
			t.Errorf("exit %d, stderr %q; want 10 and managed-not-ready", code, r.err.String())
		}
		r.untouched(t, before)
	})

	t.Run("UsageNamesManaged", func(t *testing.T) {
		for _, want := range []string{"run --managed CONFIG", "activation draft", "activation check", "managed-not-ready (exit\n10)", "builds with trial tags refuse it at exit 2", "read-only", "With no flags or only the directory flags", "dev launch build only, takes no other flag"} {
			if !strings.Contains(usage, want) {
				t.Errorf("the usage lacks %q", want)
			}
		}
		for _, word := range []string{"--start", "--stop", "--define", "--launch"} {
			if strings.Contains(usage, word) {
				t.Errorf("the usage mentions %s", word)
			}
		}
	})
}

// TestTaggedBuildRefusesManaged: a build with the ataniq_canary or the
// ataniq_ownerchannel tag refuses run --managed at exit 2, naming its tags,
// before it reads anything; a build without them has no tag refusal.
func TestTaggedBuildRefusesManaged(t *testing.T) {
	r := newManagedRig(t)
	before := managedTree(t, r.base)
	code := r.run([]string{"run", "--managed", r.config})
	if taggedBuild {
		tagRefusal(t, code, r.err.String())
	} else if managedComposes {
		r.composedOnly(t, code)
	} else if code != leaddaemon.ExitConfig || r.err.String() != notReadyLine+"\n" || strings.Contains(r.err.String(), "never runs managed") {
		t.Errorf("exit %d, stderr %q; want no tag refusal and the not-ready line", code, r.err.String())
	}
	r.untouched(t, before)
}
