//go:build linux

package sandboxstart

import (
	"errors"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
)

// The recordings folder of a managed start (HolderConfig.RecordingsDir and
// WorkloadConfig.RecordingsDir): a holder path of both halves when their
// commands give it, and nothing at all when they give none.

// rigRecordings is the recordings folder of a rig: a folder of the test's own
// tree, apart from the workspace and the launch and hook folders, whose parent
// is no other folder of the rig either.
func rigRecordings(r *wRig) string { return r.base + "/var/rec" }

// leadSkillsAt is an edit of the managed file that binds src as the lead's
// skills, a row Ataniq supplies.
func leadSkillsAt(src func(r *wRig) string) func(r *wRig, m *managedprovision.Managed) {
	return func(r *wRig, m *managedprovision.Managed) {
		*m = editInner(r.t, *m, func(o map[string]any) { sub(o, "sources")["lead_skills"] = src(r) })
	}
}

// reachingSources are the bind sources that reach the recordings folder by
// name: the folder, a folder below it, and its parent.
var reachingSources = []struct {
	name string
	src  func(r *wRig) string
}{
	{"TheFolder", rigRecordings},
	{"BelowIt", func(r *wRig) string { return rigRecordings(r) + "/sample" }},
	{"ItsParent", func(r *wRig) string { return path.Dir(rigRecordings(r)) }},
}

// linkResolver makes a real symbolic link in the rig's tree whose target is
// target, and returns a resolver that resolves the row of the host row through
// that link with the real file system (filepath.EvalSymlinks), and every other
// path to itself. A test cannot make a row of the host (a path below /etc) a
// link on the host it runs on, so the link stands in the rig's tree, and the
// row's path is mapped to it: what the resolver gives is what the kernel
// resolves the link to.
func linkResolver(t *testing.T, r *wRig, row, target string) func(string) (string, error) {
	t.Helper()
	link := r.base + "/hostlink" + row
	mkdir(t, filepath.Dir(link), 0o755)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return func(p string) (string, error) {
		if p == row {
			return filepath.EvalSymlinks(link)
		}
		return p, nil
	}
}

// linkRows are rows of the host that the link cases resolve, through a link
// of the host, to the recordings folder (a folder row) or into it (a file row).
var linkRows = []string{"/etc/ssl", "/etc/localtime"}

// linkTarget makes the project's folder and a file in it below the rig's
// recordings folder, and returns the target of the link of row: the folder
// itself for /etc/ssl, the file below it for the other row.
func linkTarget(t *testing.T, r *wRig, row string) string {
	t.Helper()
	rec := rigRecordings(r)
	mkdir(t, rec+"/sample", 0o750)
	writeFile(t, rec+"/sample/screen", []byte("sample\n"), 0o640)
	if row == "/etc/ssl" {
		return rec
	}
	return rec + "/sample/screen"
}

// boundFrom says whether the plan binds the row inside by path from the host
// path src: the case is a link only if the plan binds what the link resolves to.
func boundFrom(r *wRig, inside, src string) bool {
	return slices.ContainsFunc(r.expected().Mounts, func(m plan.Mount) bool { return m.Inside == inside && m.Source == src && m.FD == 0 })
}

func TestRecordingsHolderPaths(t *testing.T) {
	t.Run("ListOnlyGrowsWhenGiven", func(t *testing.T) {
		r := newWRig(t, nil)
		pin, err := r.pin()
		if err != nil {
			t.Fatal(err)
		}
		launchDir, _ := LaunchFolderOf(r.hook)
		without := []string{launchDir, r.hook, pin.Layout().Holder()}
		if got := managedHolderPaths(launchDir, r.hook, "", pin); !slices.Equal(got, without) {
			t.Errorf("no folder: %q, want exactly %q", got, without)
		}
		rec := rigRecordings(r)
		if got := managedHolderPaths(launchDir, r.hook, rec, pin); !slices.Equal(got, append(slices.Clone(without), rec)) {
			t.Errorf("a folder: %q, want %q and the folder", got, without)
		}
	})
	t.Run("FolderMustBeAbsoluteAndClean", func(t *testing.T) {
		for _, ok := range []string{"", "/var/lib/ataniq-recordings", "/var/lib/ataniq-devlaunch-recordings"} {
			if err := checkRecordingsDir(ok); err != nil {
				t.Errorf("%q: %v", ok, err)
			}
		}
		for _, bad := range []string{"/", "var/lib/rec", "/var/lib/rec/", "/var/lib/../rec", "/var/lib/./rec", "/var//lib", "/var/lib/rec\n"} {
			if err := checkRecordingsDir(bad); !errors.Is(err, errRecordingsDir) {
				t.Errorf("%q: %v, want the refusal", bad, err)
			}
		}
	})
}

// The starter's half: the folder its command gives is a holder path of its
// spec and of its own outside check, and the plan and the profile digest are
// the same with it and without it.
func TestRecordingsWorkload(t *testing.T) {
	t.Run("SpecListsTheFolderAndNothingElseChanges", func(t *testing.T) {
		for _, dir := range []string{"", "folder"} {
			r := newWRig(t, nil)
			if dir != "" {
				dir = rigRecordings(r)
			}
			r.cfg.RecordingsDir = dir
			var rdy startwire.Ready
			r.onReady = func(c net.Conn, got startwire.Ready) bool { rdy = got; c.Close(); return true }
			if res := r.run(); res.Code != startwire.CodeHolderGone || res.Step != stepReady {
				t.Fatalf("%q: result %+v, want the ready sent", dir, res)
			}
			spec, err := assert.DecodeSpecBytes(rdy.Spec)
			if err != nil {
				t.Fatal(err)
			}
			pin, _ := r.pin()
			launchDir, _ := LaunchFolderOf(r.hook)
			want := []string{launchDir, r.hook, pin.Layout().Holder()}
			if dir != "" {
				want = append(want, dir)
			}
			if !slices.Equal(spec.HolderPaths, want) {
				t.Errorf("%q: the spec's holder paths are %q, want %q", dir, spec.HolderPaths, want)
			}
			// The plan is the one the rig builds without any folder (expected
			// never sees one): the same digest and the same argument vector.
			// Each rig has a tree of its own, so its vector names its own
			// paths, and the plans of two rigs are never compared.
			if rdy.Plan != planRef(r.expected()) || rdy.Plan.Digest != r.m.ProfileDigest || spec.Digest != r.m.ProfileDigest {
				t.Errorf("%q: plan %+v, spec digest %q, pinned %q", dir, rdy.Plan, spec.Digest, r.m.ProfileDigest)
			}
		}
	})
	t.Run("BadFolderRefusedBeforeAnyFrame", func(t *testing.T) {
		for _, bad := range []string{"/", "rec", "/var/rec/"} {
			r := newWRig(t, nil)
			r.cfg.RecordingsDir = bad
			res := r.run()
			if res.Code != startwire.CodeCheckFailed || res.Step != stepHello || len(r.frames) != 0 || len(r.host.callList()) != 0 || r.lch.launches() != 0 {
				t.Errorf("%q: result %+v, frames %+v, calls %v", bad, res, r.frames, r.host.callList())
			}
		}
	})
	for _, c := range reachingSources {
		t.Run("BindOf"+c.name+"Refused", func(t *testing.T) {
			r := newWRig(t, leadSkillsAt(c.src))
			r.cfg.RecordingsDir = rigRecordings(r)
			r.refusedAt(r.run(), startwire.CodeCheckFailed, StepOutside)
		})
		t.Run("BindOf"+c.name+"WithoutTheFolderGoesOn", func(t *testing.T) {
			r := newWRig(t, leadSkillsAt(c.src))
			r.onReady = func(c net.Conn, _ startwire.Ready) bool { c.Close(); return true }
			if res := r.run(); res.Code != startwire.CodeHolderGone || res.Step != stepReady {
				t.Errorf("result %+v, want the ready sent", res)
			}
		})
	}
	t.Run("RowOfTheHostThroughALinkRefused", func(t *testing.T) {
		for _, row := range linkRows {
			for _, dir := range []string{"", "folder"} {
				r := newWRig(t, nil)
				target := linkTarget(t, r, row)
				r.host.resolve = linkResolver(t, r, row, target)
				if !boundFrom(r, row, target) {
					t.Fatalf("%s: the plan does not bind it from %s: the case proves nothing", row, target)
				}
				if dir == "" {
					r.onReady = func(c net.Conn, _ startwire.Ready) bool { c.Close(); return true }
					if res := r.run(); res.Code != startwire.CodeHolderGone || res.Step != stepReady {
						t.Errorf("%s without the folder: result %+v, want the ready sent", row, res)
					}
					continue
				}
				r.cfg.RecordingsDir = rigRecordings(r)
				r.refusedAt(r.run(), startwire.CodeCheckFailed, StepOutside)
			}
		}
	})
	// The starter collects the folder's identity by the same function and
	// the same skip as the holder (identityFolders): a folder that exists is
	// forbidden by identity, a missing one gives none and no refusal, and
	// without the field nothing of it is collected.
	t.Run("SpecForbidsTheFolderByIdentity", func(t *testing.T) {
		for _, c := range []struct {
			name                 string
			given, exists, wants bool
		}{
			{"GivenAndThere", true, true, true},
			{"GivenAndMissing", true, false, false},
			{"NotGiven", false, true, false},
		} {
			t.Run(c.name, func(t *testing.T) {
				r := newWRig(t, nil)
				rec := rigRecordings(r)
				if c.exists {
					mkdir(t, rec, 0o750)
				}
				r.host.idRoot = rec
				if c.given {
					r.cfg.RecordingsDir = rec
				}
				var rdy startwire.Ready
				r.onReady = func(c net.Conn, got startwire.Ready) bool { rdy = got; c.Close(); return true }
				if res := r.run(); res.Code != startwire.CodeHolderGone || res.Step != stepReady {
					t.Fatalf("result %+v, want the ready sent", res)
				}
				spec, err := assert.DecodeSpecBytes(rdy.Spec)
				if err != nil {
					t.Fatal(err)
				}
				has := c.exists && slices.Contains(spec.ForbiddenIdentities, identityOf(t, rec))
				if has != c.wants {
					t.Errorf("the spec forbids the folder's identity: %v, want %v (%v)", has, c.wants, spec.ForbiddenIdentities)
				}
			})
		}
	})
	// Without a recordings folder the check of the rows of the host still
	// holds for every holder path: a row of the host that resolves through a
	// link to the launch folder is refused. This is a deliberate tightening:
	// before, the starter checked only the names of the table.
	t.Run("RowOfTheHostIntoTheLaunchFolderRefusedWithoutAFolder", func(t *testing.T) {
		r := newWRig(t, nil)
		launchDir, _ := LaunchFolderOf(r.hook)
		if err := os.MkdirAll(launchDir, 0o700); err != nil {
			t.Fatal(err)
		}
		r.host.resolve = linkResolver(t, r, "/etc/ssl", launchDir)
		if !boundFrom(r, "/etc/ssl", launchDir) {
			t.Fatal("the plan does not bind /etc/ssl from the launch folder: the case proves nothing")
		}
		r.refusedAt(r.run(), startwire.CodeCheckFailed, StepOutside)
	})
}

// The holder's half: the folder its command gives is a holder path no bind of
// its plan may reach, and a starter that names another folder, or none, is
// refused, as is one that names a folder when the holder names none.
func TestRecordingsHolder(t *testing.T) {
	t.Run("BothHalvesNameTheSameFolderReleased", func(t *testing.T) {
		r := newHRig(t)
		r.hcfg.RecordingsDir = rigRecordings(r.wRig)
		r.starterRecordings = r.hcfg.RecordingsDir
		r.released(r.run())
	})
	for _, c := range []struct {
		name            string
		holder, starter func(r *wRig) string
	}{
		{"OnlyTheHolderNamesOne", rigRecordings, func(*wRig) string { return "" }},
		{"OnlyTheStarterNamesOne", func(*wRig) string { return "" }, rigRecordings},
		{"TwoDifferentFolders", rigRecordings, func(r *wRig) string { return r.base + "/other/rec" }},
		{"AFolderBelowTheHolders", rigRecordings, func(r *wRig) string { return rigRecordings(r) + "/sample" }},
	} {
		t.Run(c.name+"Refused", func(t *testing.T) {
			r := newHRig(t)
			r.hcfg.RecordingsDir, r.starterRecordings = c.holder(r.wRig), c.starter(r.wRig)
			_, err := r.run()
			r.refusedWith(err, wire.StartSpecRefused, false)
		})
	}
	t.Run("BadFolderRefused", func(t *testing.T) {
		for _, bad := range []string{"/", "rec", "/var/rec/"} {
			r := newHRig(t)
			r.hcfg.RecordingsDir = bad
			_, err := r.run()
			r.refusedWith(err, wire.StartNotQualified, false)
			if !errors.Is(err, errRecordingsDir) {
				t.Errorf("%q: %v", bad, err)
			}
		}
	})
	for _, c := range reachingSources {
		t.Run("BindOf"+c.name+"Refused", func(t *testing.T) {
			r := newHRigWith(t, leadSkillsAt(c.src))
			r.hcfg.RecordingsDir = rigRecordings(r.wRig)
			r.starterRecordings = r.hcfg.RecordingsDir
			_, err := r.run()
			r.refusedWith(err, wire.StartPlanMismatch, false)
		})
		t.Run("BindOf"+c.name+"WithoutTheFolderReleased", func(t *testing.T) {
			r := newHRigWith(t, leadSkillsAt(c.src))
			r.released(r.run())
		})
	}
	t.Run("RowOfTheHostThroughALinkRefused", func(t *testing.T) {
		for _, row := range linkRows {
			for _, dir := range []string{"", "folder"} {
				r := newHRig(t)
				target := linkTarget(t, r.wRig, row)
				resolve := linkResolver(t, r.wRig, row, target)
				r.host.resolve, r.hh.resolve = resolve, resolve
				if !boundFrom(r.wRig, row, target) {
					t.Fatalf("%s: the plan does not bind it from %s: the case proves nothing", row, target)
				}
				if dir == "" {
					r.released(r.run())
					continue
				}
				r.hcfg.RecordingsDir = rigRecordings(r.wRig)
				r.starterRecordings = r.hcfg.RecordingsDir
				_, err := r.run()
				r.refusedWith(err, wire.StartPlanMismatch, false)
			}
		}
	})
	// The holder collects the folder's identity itself (identityFolders) and
	// requires it of the spec: a starter that drops it is refused. A folder
	// that is missing gives no identity on either side and the start is
	// released; without the field the holder requires nothing of it.
	t.Run("FolderIdentityRequired", func(t *testing.T) {
		for _, c := range []struct {
			name                         string
			given, exists, drop, refused bool
		}{
			{"ThereAndForbiddenReleased", true, true, false, false},
			{"ThereAndDroppedRefused", true, true, true, true},
			{"MissingOnBothSidesReleased", true, false, false, false},
			{"NotGivenAndDroppedReleased", false, true, true, false},
		} {
			t.Run(c.name, func(t *testing.T) {
				r := newHRig(t)
				rec := rigRecordings(r.wRig)
				if c.exists {
					mkdir(t, rec, 0o750)
				}
				r.hh.idRoot, r.host.idRoot = rec, rec
				if c.given {
					r.hcfg.RecordingsDir, r.starterRecordings = rec, rec
				}
				if c.drop {
					id := identityOf(t, rec)
					r.editReady = editSpec(t, func(s *assert.Spec) {
						s.ForbiddenIdentities = slices.DeleteFunc(s.ForbiddenIdentities, func(f assert.FileIdentity) bool { return f == id })
					})
				}
				st, err := r.run()
				if c.refused {
					r.refusedWith(err, wire.StartSpecRefused, false)
					return
				}
				r.released(st, err)
			})
		}
	})
	// The holder's half of the deliberate tightening without a folder: a row
	// of the host that resolves through a link to the launch folder is
	// refused at the plan.
	t.Run("RowOfTheHostIntoTheLaunchFolderRefusedWithoutAFolder", func(t *testing.T) {
		r := newHRig(t)
		if err := os.MkdirAll(r.hcfg.LaunchFolder, 0o700); err != nil {
			t.Fatal(err)
		}
		resolve := linkResolver(t, r.wRig, "/etc/ssl", r.hcfg.LaunchFolder)
		r.host.resolve, r.hh.resolve = resolve, resolve
		if !boundFrom(r.wRig, "/etc/ssl", r.hcfg.LaunchFolder) {
			t.Fatal("the plan does not bind /etc/ssl from the launch folder: the case proves nothing")
		}
		_, err := r.run()
		r.refusedWith(err, wire.StartPlanMismatch, false)
	})
}
