//go:build linux

package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/hostlayout"
	"ataniq/internal/launchhandoff/definition"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	holderwire "ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrole"
	"ataniq/internal/managedprovision"
)

// TestManagedHolder holds the cases of the managed command line. Every case
// runs in a build without the ataniq_canary tag; in a build with it each case
// asserts the managed-tag refusal instead (h.underTag), never a skip.
func TestManagedHolder(t *testing.T) {
	// The line the holder accepts is the one the root launcher builds, which
	// the launcher's own source says: the holder case of buildSpec passes
	// exactly --managed and --launch-dir after the executable, the record
	// copy is launch.record, the launch folders are below "holder" and an
	// instance file is inst16 + ".conf". The two are commands of one module
	// and cannot import each other, so the source is read.
	t.Run("CommandLineIsTheLaunchers", func(t *testing.T) {
		spec := readLauncherSource(t, "spec.go")
		m := regexp.MustCompile(`Argv = \[\]string\{hostJoin\(in\.Root, in\.Layout\.LibDir, in\.Layout\.HolderExe\)((?:, "[^"]*")+), lf\}`).FindStringSubmatch(spec)
		if m == nil {
			t.Fatal("the holder case of buildSpec is not in the launcher's source in the form this test reads")
		}
		if want := `, "` + managedFlag + `", "` + launchDirFlag + `"`; m[1] != want {
			t.Errorf("the launcher passes %s after the holder's executable, the holder reads %s", m[1], want)
		}
		names := readLauncherSource(t, "names.go")
		for _, c := range []struct{ name, value string }{{"recordFileName", "launch.record"}, {"holderFolderName", holderFolder}} {
			if !regexp.MustCompile(`\b` + c.name + `\s*=\s*"` + regexp.QuoteMeta(c.value) + `"`).MatchString(names) {
				t.Errorf("the launcher's %s is not %q", c.name, c.value)
			}
		}
		if !strings.Contains(readLauncherSource(t, "parse.go"), `inst16+".conf"`) {
			t.Error(`the launcher's instance file is not inst16 + ".conf"`)
		}

		keys := regexp.MustCompile(`var instanceKeys = \[\]string\{([^}]*)\}`).FindStringSubmatch(readLauncherSource(t, "parse.go"))
		if keys == nil {
			t.Fatal("the instance file's keys are not in the launcher's source in the form this test reads")
		}
		if want := `"` + strings.Join(instanceKeys, `", "`) + `"`; keys[1] != want {
			t.Errorf("the launcher reads the keys %s, the holder %s", keys[1], want)
		}

		// The holder accepts exactly that line: it reaches the checks, and the
		// activation record is read once.
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		if out := f.refusedWith(codeNotReady, f.lineArgs()...); out != f.notReady() {
			t.Errorf("stderr %q, want %q", out, f.notReady())
		}
		if f.actCalls != 1 {
			t.Errorf("the activation record was read %d times, want once", f.actCalls)
		}
	})

	// The managed line is exactly --managed --launch-dir DIR: nothing of the
	// scratch or canary lines may go with it, and a form the flag package
	// would read otherwise is no form of it.
	t.Run("ExclusiveModes", func(t *testing.T) {
		h := newMHost(t)
		dir := h.launchDir(testInst16, testStem)
		managed := []string{managedFlag, launchDirFlag, dir}
		with := func(extra ...string) []string { return append(append([]string(nil), managed...), extra...) }
		const marker = "ARGMARKER-31337"
		cases := map[string][]string{
			"with --scratch":         with("--scratch"),
			"scratch first":          append([]string{"--scratch"}, managed...),
			"with --canary":          with("--canary"),
			"with --sandbox-inputs":  with("--sandbox-inputs", marker),
			"with --expected-mode":   with("--expected-mode", marker),
			"with --inject":          with("--inject"),
			"with --role":            with("--role", marker),
			"with --epoch":           with("--epoch", "1"),
			"with --launch-intent":   with("--launch-intent", marker),
			"with --state-dir":       with("--state-dir", marker),
			"with --runtime-dir":     with("--runtime-dir", marker),
			"with --role-lock":       with("--role-lock", marker),
			"with --tree":            with("--tree", marker),
			"with --env":             with("--env", "A="+marker),
			"with a dash and agent":  with("--", "/bin/true", marker),
			"with a bare dash":       with("--"),
			"a fourth argument":      with(marker),
			"given twice":            with(managedFlag),
			"as --managed=true":      {"--managed=true", launchDirFlag, dir},
			"as -managed":            {"-managed", launchDirFlag, dir},
			"as -managed=true":       {"-managed=true", launchDirFlag, dir},
			"as --launch-dir=DIR":    {managedFlag, launchDirFlag + "=" + dir},
			"another order":          {launchDirFlag, dir, managedFlag},
			"no folder":              {managedFlag, launchDirFlag},
			"no --launch-dir":        {managedFlag},
			"the folder first":       {managedFlag, dir, launchDirFlag},
			"with -h":                with("-h"),
			"-h alone with managed":  {managedFlag, "-h"},
			"the folder is a marker": {managedFlag, marker, dir},
		}
		for name, args := range cases {
			t.Run(name, func(t *testing.T) {
				h := newMHost(t)
				if h.underTag(args...) {
					return
				}
				out := h.refusedBeforeRead(codeManagedUsage, args...)
				if strings.Contains(out, marker) || strings.Contains(out, dir) {
					t.Errorf("stderr names an argument: %q", out)
				}
			})
		}
	})

	// The holder of the managed line has no flag of the scratch line's: not the
	// lock of the daemon, not the folder of a recording, not the injection of
	// canary mode. Each is refused as usage.
	for _, c := range []struct {
		name  string
		extra []string
	}{
		{"NoDaemonLockFlag", []string{"--daemon-lock", "/x/daemon.lock"}},
		{"NoRecordDir", []string{"--record-dir", "/x/record"}},
		{"NoInject", []string{"--inject"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newMHost(t)
			args := append([]string{managedFlag, launchDirFlag, h.launchDir(testInst16, testStem)}, c.extra...)
			if h.underTag(args...) {
				return
			}
			out := h.refusedBeforeRead(codeManagedUsage, args...)
			for _, e := range c.extra {
				if strings.Contains(out, e) {
					t.Errorf("stderr names %q: %q", e, out)
				}
			}
		})
	}

	// The launch folder is below the layout's run folder of the instances, as
	// <inst16>/holder/<stem>, and is read from nowhere else.
	t.Run("LaunchDirOutsideLayoutRefused", func(t *testing.T) {
		h := newMHost(t)
		lay := hostlayout.Current()
		run := hostJoin(h.root, lay.InstanceRun)
		inst := func(inst16 string) string { return filepath.Join(run, inst16) }
		good := h.launchDir(testInst16, testStem)
		cases := map[string]string{
			"a relative path":        "run/" + testInst16 + "/holder/" + testStem,
			"an unclean path":        run + "/" + testInst16 + "/../" + testInst16 + "/holder/" + testStem,
			"a trailing slash":       good + "/",
			"a double slash":         run + "//" + testInst16 + "/holder/" + testStem,
			"outside the run folder": filepath.Join(h.root, "elsewhere", testInst16, "holder", testStem),
			"the real root's":        hostJoin("/", lay.InstanceRun, testInst16, "holder", testStem),
			"the run folder":         run,
			"an instance folder":     inst(testInst16),
			"nothing below holder":   filepath.Join(inst(testInst16), holderFolder),
			"one more folder":        good + "/more",
			"15 hex of instance":     h.launchDir(testInst16[:15], testStem),
			"17 hex of instance":     h.launchDir(testInst16+"0", testStem),
			"upper-case instance":    h.launchDir(strings.ToUpper(testInst16), testStem),
			"a non-hex instance":     h.launchDir("0123456789abcdeg", testStem),
			"another parent":         filepath.Join(inst(testInst16), "hook", testStem),
			"the parent upper-case":  filepath.Join(inst(testInst16), "Holder", testStem),
			"no stem":                inst(testInst16) + "/holder/",
			"a stem of another name": h.launchDir(testInst16, "ataniq-m1-"+testHex32),
			"a stem of 31 hex":       h.launchDir(testInst16, testStem[:len(testStem)-1]),
			"a stem of 33 hex":       h.launchDir(testInst16, testStem+"0"),
			"an upper-case stem":     h.launchDir(testInst16, "ataniq-m2-"+strings.ToUpper(testHex32)),
			"a non-hex stem":         h.launchDir(testInst16, "ataniq-m2-"+testHex32[:31]+"g"),
			"a stem with a suffix":   h.launchDir(testInst16, testStem+"-holder.service"),
			"a stem with a dash":     h.launchDir(testInst16, testStem+"-x"),
			"a control character":    good + "\x01",
			"an empty folder":        "",
			"over 4096 bytes":        good + "/" + strings.Repeat("a", 4100),
		}
		for name, dir := range cases {
			t.Run(name, func(t *testing.T) {
				h := newMHost(t)
				args := []string{managedFlag, launchDirFlag, dir}
				if h.underTag(args...) {
					return
				}
				// The place rule refuses each of them before anything is read,
				// and no refusal names the argument.
				out := h.refusedBeforeRead(codeLaunchDir, args...)
				for _, p := range []string{h.root, dir} {
					if p != "" && strings.Contains(out, p) {
						t.Errorf("stderr names the path %q: %q", p, out)
					}
				}
			})
		}
		if h.underTag(managedFlag, launchDirFlag, good) {
			return
		}
		// A launch folder of the layout passes the place rule: the next check,
		// the installed activation record, is then read (once), and the host has none.
		h.refusedWith(codeActivationOff, managedFlag, launchDirFlag, good)
		if h.actCalls != 1 {
			t.Errorf("the activation record was read %d times, want once", h.actCalls)
		}
	})

	// With no installed activation record, or one that does not verify, the
	// holder refuses before it opens anything else: the instance file, the
	// launch folder and the executables are gone in these cases, and the
	// refusal is the same.
	t.Run("ActivationAbsentZeroSteps", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		f.act = nil
		f.removeAllFiles()
		f.expect(codeActivationOff, "absent")
	})

	t.Run("ActivationBadSignatureZeroSteps", func(t *testing.T) {
		// A dev launch build verifies no signature: its one case is a waiver
		// the dev profile refuses.
		specs := map[string]actSpec{"a waiver the dev profile refuses": {unverifiable: true}}
		if fixtureSigned {
			specs = map[string]actSpec{
				"signed by another key":        {signer: testOtherActKey()},
				"a byte changed after signing": {flip: true},
			}
		}
		for name, s := range specs {
			t.Run(name, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				f.installActivation(s)
				if f.act.Status != activation.Invalid {
					t.Fatalf("the fixture's state is %v, want invalid", f.act.Status)
				}
				f.removeAllFiles()
				f.expect(codeActivationInvalid, "invalid")
			})
		}
	})

	// The record verifies and the launch record names another one, or one that
	// does not cover this launch: refused, with the executables never hashed
	// (the probe's bytes here would not match the record).
	t.Run("ActivationDigestNotBindingsZeroSteps", func(t *testing.T) {
		resealTo := func(f *mfix, digest string) {
			f.line = f.seal(func(r *launchrec.Record) { r.ActivationDigest = digest }, testHomeKey())
			f.writeRecord(f.line)
			f.flipByte(f.probe)
		}
		for _, c := range []struct {
			name, want string
			spec       actSpec
			reseal     bool
		}{
			{"another record, the same launch", "(activation_digest)", actSpec{mutate: func(r *activation.Record) { r.ActivationEpoch = 2 }}, false},
			{"another instance", "(instance)", actSpec{mutate: func(r *activation.Record) { r.Instance.Incarnation = hexOf('9', 32) }}, true},
			{"another authority", "(instance)", actSpec{mutate: func(r *activation.Record) { r.Instance.Authority = hexOf('9', 64) }}, true},
			{"another project", "(scope)", actSpec{mutate: func(r *activation.Record) { r.Scope[0].Project = "other" }}, true},
			{"another home", "(scope)", actSpec{mutate: func(r *activation.Record) { r.Scope[0].Home = hexOf('7', 64) }}, true},
		} {
			t.Run(c.name, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				digest := f.installActivation(c.spec)
				if f.act.Status != activation.Valid {
					t.Fatalf("the fixture's state is %v, want valid", f.act.Status)
				}
				if c.reseal {
					resealTo(f, digest)
				} else {
					f.flipByte(f.probe)
				}
				f.expect(codeActivationMismatch, c.want)
			})
		}
	})

	// The installed record's phase must allow a start. activation.Verify refuses
	// every phase that would fail the holder's check today (1 or 2, in a release
	// record and a dev launch waiver alike), so the check is defence in depth
	// against a later phase, and these cases reach it through the activation
	// seam: the refusal
	// comes before the instance file, the launch folder and the executables are
	// opened (they are gone here).
	t.Run("ActivationPhaseRefusedZeroSteps", func(t *testing.T) {
		for _, phase := range []int{0, 3} {
			t.Run(fmt.Sprintf("phase %d", phase), func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				f.installPhase(phase)
				f.removeAllFiles()
				f.expect(codeActivationMismatch, "(phase)")
			})
		}
		// A record signed with phase 3 never gets so far: Verify refuses it.
		t.Run("a record signed with phase 3 is invalid", func(t *testing.T) {
			f := newMFix(t)
			if f.underTag(f.lineArgs()...) {
				return
			}
			f.installActivation(actSpec{editFile: func(b []byte) []byte {
				if n := bytes.Count(b, []byte(`"phase":1`)); n != 1 {
					t.Fatalf("the encoded record has %d phase members, want 1", n)
				}
				return bytes.Replace(b, []byte(`"phase":1`), []byte(`"phase":3`), 1)
			}})
			if f.act.Status != activation.Invalid {
				t.Fatalf("the fixture's state is %v, want invalid", f.act.Status)
			}
			f.expect(codeActivationInvalid, "invalid")
		})
		// Phase 2 allows a start, in a release record and a dev launch waiver
		// alike: the launch goes on to the end of the checks. A canary build
		// refuses the managed line before it reads the record, at any phase.
		t.Run("a record with phase 2 reaches not-ready", func(t *testing.T) {
			f := newMFix(t)
			if f.underTag(f.lineArgs()...) {
				return
			}
			digest := f.installActivation(actSpec{mutate: func(r *activation.Record) { r.Phase = 2 }})
			if f.act.Status != activation.Valid {
				t.Fatalf("the fixture's state is %v, want valid", f.act.Status)
			}
			f.line = f.seal(func(r *launchrec.Record) { r.ActivationDigest = digest }, testHomeKey())
			f.writeRecord(f.line)
			if out := f.refusedWith(codeNotReady, f.lineArgs()...); out != f.notReady() {
				t.Errorf("stderr %q, want %q", out, f.notReady())
			}
		})
	})

	// The launcher's instance file is read by its rules: its place, its owner
	// and mode, its form and its values. The launch record is never read after a
	// fault of it (it is removed in these cases).
	t.Run("InstanceFileRulesRefused", func(t *testing.T) {
		withLine := func(i int, l string) func([]string) []string {
			return func(lines []string) []string { lines[i] = l; return lines }
		}
		cases := []struct {
			name string
			set  func(f *mfix)
		}{
			{"missing", func(f *mfix) { os.Remove(f.instFile) }},
			{"a symbolic link", func(f *mfix) { f.linkInstead(f.instFile) }},
			{"the folder is a symbolic link", func(f *mfix) { f.linkInstead(f.instDir) }},
			{"group-writable", func(f *mfix) { os.Chmod(f.instFile, 0o664) }},
			{"mode 0666", func(f *mfix) { os.Chmod(f.instFile, 0o666) }},
			{"mode 0755", func(f *mfix) { os.Chmod(f.instFile, 0o755) }},
			{"a setuid bit", func(f *mfix) { os.Chmod(f.instFile, os.ModeSetuid|0o644) }},
			{"another owner", func(f *mfix) { managedOwner++ }},
			{"two links", func(f *mfix) {
				if err := os.Link(f.instFile, f.instFile+".twin"); err != nil {
					f.t.Fatal(err)
				}
			}},
			{"a folder group-writable", func(f *mfix) { os.Chmod(f.instDir, 0o775) }},
			{"a fifo", func(f *mfix) {
				os.Remove(f.instFile)
				if err := syscall.Mkfifo(f.instFile, 0o644); err != nil {
					f.t.Fatal(err)
				}
			}},
			{"over 64 KiB", func(f *mfix) {
				f.writeFile(f.instFile, []byte(strings.Repeat("x", maxInstanceFile+1)+"\n"), 0o644)
			}},
			{"empty", func(f *mfix) { f.writeFile(f.instFile, nil, 0o644) }},
			{"no final LF", func(f *mfix) {
				b, _ := os.ReadFile(f.instFile)
				f.writeFile(f.instFile, b[:len(b)-1], 0o644)
			}},
			{"a CR", func(f *mfix) { f.writeInstanceFile(withLine(4, "daemon-uid 4242\r")) }},
			{"a NUL", func(f *mfix) { f.writeInstanceFile(withLine(4, "daemon-uid 42\x0042")) }},
			{"an unknown key", func(f *mfix) {
				f.writeInstanceFile(func(l []string) []string { return append(l, "extra 1") })
			}},
			{"a key twice", func(f *mfix) {
				f.writeInstanceFile(func(l []string) []string { return append(l, "daemon-uid 4242") })
			}},
			{"a key missing", func(f *mfix) {
				f.writeInstanceFile(func(l []string) []string { return l[:len(l)-1] })
			}},
			{"an empty value", func(f *mfix) { f.writeInstanceFile(withLine(4, "daemon-uid ")) }},
			{"a tab in a value", func(f *mfix) { f.writeInstanceFile(withLine(4, "daemon-uid 4\t2")) }},
			{"a blank line", func(f *mfix) {
				f.writeInstanceFile(func(l []string) []string { return append(l, "") })
			}},
			{"an authority of another instance", func(f *mfix) {
				f.writeInstanceFile(withLine(0, "authority f"+testAuthority[1:]))
			}},
			{"an authority of 63 digits", func(f *mfix) { f.writeInstanceFile(withLine(0, "authority "+testAuthority[1:])) }},
			{"an upper-case authority", func(f *mfix) {
				f.writeInstanceFile(withLine(0, "authority "+strings.ToUpper(testAuthority)))
			}},
			{"a short incarnation", func(f *mfix) { f.writeInstanceFile(withLine(1, "incarnation "+hexOf('d', 31))) }},
			{"a short log-id", func(f *mfix) { f.writeInstanceFile(withLine(2, "log-id "+hexOf('d', 31))) }},
			{"a home-key of another type", func(f *mfix) { f.writeInstanceFile(withLine(3, "home-key ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAAAgQ")) }},
			{"a relative daemon-cgroup", func(f *mfix) { f.writeInstanceFile(withLine(6, "daemon-cgroup test.slice/test.service")) }},
			{"a daemon-cgroup that is no service", func(f *mfix) { f.writeInstanceFile(withLine(6, "daemon-cgroup /test.slice/test.scope")) }},
			{"a daemon-cgroup with a dot element", func(f *mfix) { f.writeInstanceFile(withLine(6, "daemon-cgroup /test.slice/../test.service")) }},
			{"a daemon-uid of zero", func(f *mfix) { f.writeInstanceFile(withLine(4, "daemon-uid 0")) }},
			{"a daemon-uid in the dynamic range", func(f *mfix) { f.writeInstanceFile(withLine(4, "daemon-uid 61184")) }},
			{"a daemon-uid with a leading zero", func(f *mfix) { f.writeInstanceFile(withLine(4, "daemon-uid 04242")) }},
			{"a daemon-uid with a sign", func(f *mfix) { f.writeInstanceFile(withLine(4, "daemon-uid +4242")) }},
			{"a daemon-uid over the maximum", func(f *mfix) { f.writeInstanceFile(withLine(4, "daemon-uid 2147483648")) }},
			{"a daemon-gid of zero", func(f *mfix) { f.writeInstanceFile(withLine(5, "daemon-gid 0")) }},
			{"a daemon-gid that is no number", func(f *mfix) { f.writeInstanceFile(withLine(5, "daemon-gid x")) }},
			{"a home-key that is no key", func(f *mfix) { f.writeInstanceFile(withLine(3, "home-key ssh-ed25519 AAAA")) }},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				if err := os.RemoveAll(f.dir); err != nil {
					t.Fatal(err)
				}
				c.set(f)
				f.expect(codeInstanceFile, "the launcher's instance file")
			})
		}
		// Stricter than the launcher's own mode is not a fault.
		t.Run("mode 0600 is accepted", func(t *testing.T) {
			f := newMFix(t)
			if f.underTag(f.lineArgs()...) {
				return
			}
			os.Chmod(f.instFile, 0o600)
			f.refusedWith(codeNotReady, f.lineArgs()...)
		})
		// The rules of the file's own stat, for owners the test user cannot be.
		t.Run("the judge", func(t *testing.T) {
			ok := unix.Stat_t{Mode: unix.S_IFREG | 0o644, Uid: 5, Nlink: 1, Size: 100}
			if rule := judgeInstanceFile(&ok, 5); rule != "" {
				t.Fatalf("a good file is refused: %s", rule)
			}
			for name, mod := range map[string]func(*unix.Stat_t){
				"another owner": func(s *unix.Stat_t) { s.Uid = 6 },
				"a setgid bit":  func(s *unix.Stat_t) { s.Mode |= unix.S_ISGID },
				"a sticky bit":  func(s *unix.Stat_t) { s.Mode |= unix.S_ISVTX },
				"a directory":   func(s *unix.Stat_t) { s.Mode = unix.S_IFDIR | 0o644 },
				"two links":     func(s *unix.Stat_t) { s.Nlink = 2 },
				"too large":     func(s *unix.Stat_t) { s.Size = maxInstanceFile + 1 },
			} {
				st := ok
				mod(&st)
				if judgeInstanceFile(&st, 5) == "" {
					t.Errorf("%s is not refused", name)
				}
			}
		})
	})

	// The launch folder and the record copy in it are read by the rules of the
	// launcher's own writing of them.
	t.Run("RecordFileRulesRefused", func(t *testing.T) {
		cases := []struct {
			name string
			set  func(f *mfix, rec string)
		}{
			{"missing", func(f *mfix, rec string) { os.Remove(rec) }},
			{"a symbolic link", func(f *mfix, rec string) { f.linkInstead(rec) }},
			{"a fifo", func(f *mfix, rec string) {
				os.Remove(rec)
				if err := syscall.Mkfifo(rec, 0o440); err != nil {
					f.t.Fatal(err)
				}
				os.Chmod(rec, 0o440)
			}},
			{"mode 0444", func(f *mfix, rec string) { os.Chmod(rec, 0o444) }},
			{"mode 0400", func(f *mfix, rec string) { os.Chmod(rec, 0o400) }},
			{"mode 0640", func(f *mfix, rec string) { os.Chmod(rec, 0o640) }},
			{"mode 0660", func(f *mfix, rec string) { os.Chmod(rec, 0o660) }},
			{"a setuid bit", func(f *mfix, rec string) { os.Chmod(rec, os.ModeSetuid|0o440) }},
			{"two links", func(f *mfix, rec string) {
				if err := os.Link(rec, rec+".twin"); err != nil {
					f.t.Fatal(err)
				}
			}},
			{"empty", func(f *mfix, rec string) { f.writeFile(rec, nil, 0o440) }},
			{"over its size bound", func(f *mfix, rec string) {
				f.writeFile(rec, append([]byte(strings.Repeat("x", launchrec.MaxRecordBytes+1)), '\n'), 0o440)
			}},
			{"no LF", func(f *mfix, rec string) { f.writeFile(rec, f.line[:len(f.line)-1], 0o440) }},
			{"a second line", func(f *mfix, rec string) { f.writeFile(rec, append(append([]byte(nil), f.line...), f.line...), 0o440) }},
			{"garbage", func(f *mfix, rec string) { f.writeFile(rec, []byte("not a record\n"), 0o440) }},
			{"the folder group-writable", func(f *mfix, rec string) { os.Chmod(f.dir, 0o775) }},
			{"the folder world-writable", func(f *mfix, rec string) { os.Chmod(f.dir, 0o757) }},
			{"the folder a symbolic link", func(f *mfix, rec string) { f.linkInstead(f.dir) }},
			{"the folder missing", func(f *mfix, rec string) { os.RemoveAll(f.dir) }},
			{"the folder a file", func(f *mfix, rec string) {
				os.RemoveAll(f.dir)
				f.writeFile(f.dir, []byte("x"), 0o644)
			}},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				c.set(f, filepath.Join(f.dir, recordFile))
				f.expect(codeLaunchRecord, "")
			})
		}
		// The owner and the group of the files, which the test user cannot
		// change: the rules judge any stat.
		t.Run("the judges", func(t *testing.T) {
			ok := unix.Stat_t{Mode: unix.S_IFREG | 0o440, Uid: 5, Gid: 7, Nlink: 1, Size: 100}
			if rule := judgeLaunchCopy(&ok, 5, 7, launchrec.MaxRecordBytes+1); rule != "" {
				t.Fatalf("a good record copy is refused: %s", rule)
			}
			for name, mod := range map[string]func(*unix.Stat_t){
				"another owner": func(s *unix.Stat_t) { s.Uid = 6 },
				"another group": func(s *unix.Stat_t) { s.Gid = 8 },
				"mode 0444":     func(s *unix.Stat_t) { s.Mode = unix.S_IFREG | 0o444 },
				"a directory":   func(s *unix.Stat_t) { s.Mode = unix.S_IFDIR | 0o440 },
				"a fifo":        func(s *unix.Stat_t) { s.Mode = unix.S_IFIFO | 0o440 },
				"two links":     func(s *unix.Stat_t) { s.Nlink = 2 },
				"empty":         func(s *unix.Stat_t) { s.Size = 0 },
				"too large":     func(s *unix.Stat_t) { s.Size = launchrec.MaxRecordBytes + 2 },
			} {
				st := ok
				mod(&st)
				if judgeLaunchCopy(&st, 5, 7, launchrec.MaxRecordBytes+1) == "" {
					t.Errorf("%s is not refused", name)
				}
			}
			if judgeLaunchCopy(&unix.Stat_t{Mode: unix.S_IFREG | 0o440, Uid: 5, Gid: 7, Nlink: 1, Size: launchrec.MaxRecordBytes + 1}, 5, 7, launchrec.MaxRecordBytes+1) != "" {
				t.Error("a record and its LF is refused")
			}
			dir := unix.Stat_t{Mode: unix.S_IFDIR | 0o755, Uid: 5}
			if rule := judgeLaunchFolder(&dir, 5); rule != "" {
				t.Fatalf("a good launch folder is refused: %s", rule)
			}
			for name, mod := range map[string]func(*unix.Stat_t){
				"another owner":  func(s *unix.Stat_t) { s.Uid = 6 },
				"group-writable": func(s *unix.Stat_t) { s.Mode |= 0o020 },
				"world-writable": func(s *unix.Stat_t) { s.Mode |= 0o002 },
				"a file":         func(s *unix.Stat_t) { s.Mode = unix.S_IFREG | 0o755 },
			} {
				st := dir
				mod(&st)
				if judgeLaunchFolder(&st, 5) == "" {
					t.Errorf("a launch folder with %s is not refused", name)
				}
			}
		})
	})

	// The signature, the log, the instance, the boot and the start window of
	// the record are the launcher's own start check: the holder runs it.
	t.Run("RecordBadSignatureRefused", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		f.writeRecord(f.seal(nil, testOtherHomeKey()))
		f.expect(codeLaunchRecord, "bad-signature")
	})

	t.Run("RecordForeignInstanceRefused", func(t *testing.T) {
		for _, c := range []struct {
			name, want string
			mut        func(*launchrec.Record)
		}{
			{"another log", "foreign-log", func(r *launchrec.Record) { r.LogID = hexOf('9', 32) }},
			{"another authority", "foreign-instance", func(r *launchrec.Record) { r.Holder.Authority = testInst16 + hexOf('b', 48) }},
			{"another incarnation", "foreign-instance", func(r *launchrec.Record) { r.Holder.Incarnation = hexOf('9', 32) }},
		} {
			t.Run(c.name, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				f.writeRecord(f.seal(c.mut, testHomeKey()))
				f.expect(codeLaunchRecord, c.want)
			})
		}
	})

	t.Run("RecordOtherBootRefused", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		boot := filepath.Join(f.root, "proc", "sys", "kernel", "random", "boot_id")
		f.writeFile(boot, []byte("00000000-1111-2222-3333-444444444444\n"), 0o644)
		f.expect(codeLaunchRecord, "other-boot")
		// A boot identity that cannot be read refuses as well.
		if err := os.Remove(boot); err != nil {
			t.Fatal(err)
		}
		f.expect(codeLaunchRecord, "boot identity")
	})

	t.Run("RecordExpiredRefused", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		issued, notAfter := f.base.IssuedBoottimeNS, f.base.NotAfterBoottimeNS
		// The window's ends are inside it.
		for _, ok := range []uint64{issued, issued + 1, notAfter} {
			f.boot = ok
			f.refusedWith(codeNotReady, f.lineArgs()...)
		}
		for _, bad := range []uint64{notAfter + 1, issued - 1, 0, ^uint64(0)} {
			f.boot = bad
			f.expect(codeLaunchRecord, "expired")
		}
		f.bootErr = errors.New("clock unreadable")
		f.expect(codeLaunchRecord, "boot clock")
	})

	// The launch folder is the one the verified record names: its stem is the
	// record's holder unit and its instance the record's authority.
	t.Run("BindingMustMatchLaunchDir", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		other := f.launchDir(f.inst16, stemPrefix+hexOf('c', 32))
		if err := os.Rename(f.dir, other); err != nil {
			t.Fatal(err)
		}
		out := f.refusedWith(codeBindingMismatch, managedFlag, launchDirFlag, other)
		if f.actCalls != 1 {
			t.Errorf("the activation record was read %d times, want once", f.actCalls)
		}
		// Under another instance the launcher's instance file there is another
		// one, whose authority cannot be this record's (it starts with the
		// folder's instance): the record is refused as another instance's.
		inst2 := "fedcba9876543210"
		third := f.launchDir(inst2, f.stem)
		mkdirs(f.t, f.root, filepath.Dir(third))
		if err := os.Rename(other, third); err != nil {
			t.Fatal(err)
		}
		f.instFile = filepath.Join(f.instDir, inst2+confSuffix)
		f.writeInstanceFile(func(l []string) []string { l[0] = "authority " + inst2 + testAuthority[16:]; return l })
		out = f.refusedWith(codeLaunchRecord, managedFlag, launchDirFlag, third)
		if !strings.Contains(out, "foreign-instance") {
			t.Errorf("stderr %q does not say foreign-instance", out)
		}
	})

	// The guard of the authority's slice: a verified record whose authority is
	// shorter than an instance's 16 hex digits is a binding mismatch, never a
	// panic. VerifyForStart cannot make one today, so bindLaunch is called
	// directly. It reads no tree and runs the same in a build with the tag.
	t.Run("BindingShortAuthorityRefused", func(t *testing.T) {
		place := launchPlace{inst16: testInst16, stem: testStem}
		for name, authority := range map[string]string{"empty": "", "15 digits": testInst16[:15]} {
			t.Run(name, func(t *testing.T) {
				var rec launchrec.Verified
				rec.HolderUnit = place.stem + holderUnitSuffix
				rec.Holder.Authority = authority
				bad := bindLaunch(place, rec, activation.Verified{})
				if bad == nil || bad.code != codeBindingMismatch {
					t.Errorf("bindLaunch gave %v, want a %s fault", bad, codeBindingMismatch)
				}
			})
		}
	})

	// The probe and the hook executable are hashed and compared with the
	// record's builds, the probe first.
	t.Run("ProbeHashMismatchZeroSteps", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		f.flipByte(f.probe)
		// The hook is not read after the probe's fault.
		if err := os.Remove(f.hook); err != nil {
			t.Fatal(err)
		}
		f.expect(codeBuildMismatch, "probe")
	})

	t.Run("HookHashMismatchZeroSteps", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		f.flipByte(f.hook)
		f.expect(codeBuildMismatch, "hook")
	})

	t.Run("ExecutableTrustRefused", func(t *testing.T) {
		for _, which := range []string{"probe", "hook"} {
			for _, c := range []struct {
				name string
				// folder is a fault of the library folder, which the probe, the
				// first executable, meets first.
				folder bool
				set    func(f *mfix, p string)
			}{
				{"group-writable", false, func(f *mfix, p string) { os.Chmod(p, 0o775) }},
				{"world-writable", false, func(f *mfix, p string) { os.Chmod(p, 0o757) }},
				{"a setuid bit", false, func(f *mfix, p string) { os.Chmod(p, os.ModeSetuid|0o755) }},
				{"a setgid bit", false, func(f *mfix, p string) { os.Chmod(p, os.ModeSetgid|0o755) }},
				{"a symbolic link", false, func(f *mfix, p string) { f.linkInstead(p) }},
				{"missing", false, func(f *mfix, p string) { os.Remove(p) }},
				{"a fifo", false, func(f *mfix, p string) {
					os.Remove(p)
					if err := syscall.Mkfifo(p, 0o755); err != nil {
						f.t.Fatal(err)
					}
				}},
				{"the library folder group-writable", true, func(f *mfix, p string) { os.Chmod(f.libDir, 0o775) }},
				{"the library folder a symbolic link", true, func(f *mfix, p string) { f.linkInstead(f.libDir) }},
			} {
				t.Run(which+" "+c.name, func(t *testing.T) {
					f := newMFix(t)
					if f.underTag(f.lineArgs()...) {
						return
					}
					p := f.probe
					if which == "hook" {
						p = f.hook
					}
					c.set(f, p)
					want := which
					if c.folder {
						want = "probe"
					}
					f.expect(codeExecutable, want)
				})
			}
		}
		// A mode stricter than 0755 is fine, and the owner and the bits of any
		// stat are judged.
		t.Run("the judge", func(t *testing.T) {
			ok := unix.Stat_t{Mode: unix.S_IFREG | 0o755, Uid: 5, Nlink: 1, Size: 100}
			if rule := judgeExecutable(&ok, 5); rule != "" {
				t.Fatalf("a good executable is refused: %s", rule)
			}
			for name, mod := range map[string]func(*unix.Stat_t){
				"another owner":  func(s *unix.Stat_t) { s.Uid = 6 },
				"group-writable": func(s *unix.Stat_t) { s.Mode |= 0o020 },
				"setuid":         func(s *unix.Stat_t) { s.Mode |= unix.S_ISUID },
				"setgid":         func(s *unix.Stat_t) { s.Mode |= unix.S_ISGID },
				"a directory":    func(s *unix.Stat_t) { s.Mode = unix.S_IFDIR | 0o755 },
				"too large":      func(s *unix.Stat_t) { s.Size = maxExecutable + 1 },
			} {
				st := ok
				mod(&st)
				if judgeExecutable(&st, 5) == "" {
					t.Errorf("%s is not refused", name)
				}
			}
			dir := unix.Stat_t{Mode: unix.S_IFDIR | 0o755, Uid: 5}
			if judgeFolder(&dir, 5) != "" || judgeFolder(&dir, 6) == "" {
				t.Error("a folder's owner is not judged")
			}
		})
	})

	// Every check passed, and there is no release path: the one line, with the
	// launch it names in the record's own words.
	t.Run("RefusedBeforeLaunchWithoutRelease", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		out := f.refusedWith(codeNotReady, f.lineArgs()...)
		want := "ataniq-holder: refused: managed-not-ready: launch demo/lead epoch 1 intent a3f1c0: this build does not start managed leads yet; nothing was started\n"
		if out != want {
			t.Errorf("stderr %q, want %q", out, want)
		}
		if out != f.notReady() {
			t.Errorf("stderr %q is not the fixture's own line %q", out, f.notReady())
		}
	})

	// The refusal starts, locks and writes nothing: no seam of the scratch start
	// is called (the host's seams fail the test), the tree is what it was, and no
	// descriptor is left open.
	t.Run("ZeroLauncherCallsWithoutRelease", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		f.refusedWith(codeNotReady, f.lineArgs()...)
		if f.actCalls != 1 {
			t.Errorf("the activation record was read %d times, want once", f.actCalls)
		}
		for _, p := range allPaths(t, f.root) {
			switch filepath.Base(p) {
			case StateFileName, eventlog.FileName, session.FinalName, "role.lock", "daemon.lock", serve.AttachSocket, serve.ControlSocket, "ctl":
				t.Errorf("the refusal left %s", p)
			}
		}
	})

	// The launch folder's parents are walked with the rule of the other two
	// reads: every folder from the root to the launch folder owned by the
	// trusted owner, not writable by group or others, no link. The probe is
	// flipped in every case, so a walk that lets a parent pass would go on to
	// hash it and say build-mismatch.
	t.Run("LaunchFolderParentsTrustWalked", func(t *testing.T) {
		probe := newMFix(t)
		parents := probe.parents()
		if len(parents) < 3 {
			t.Fatalf("only %d folders between the root and the launch folder", len(parents))
		}
		for i, p := range parents {
			name, _ := filepath.Rel(probe.root, p)
			for _, c := range []struct {
				what string
				set  func(f *mfix, p string)
				want string
			}{
				{"group-writable", func(f *mfix, p string) { os.Chmod(p, 0o775) }, ""},
				{"world-writable", func(f *mfix, p string) { os.Chmod(p, 0o757) }, ""},
				{"a symbolic link", func(f *mfix, p string) { f.linkInstead(p) }, "symbolic link"},
			} {
				t.Run(name+" "+c.what, func(t *testing.T) {
					f := newMFix(t)
					if f.underTag(f.lineArgs()...) {
						return
					}
					p := f.parents()[i]
					c.set(f, p)
					f.flipByte(f.probe)
					out := f.expect(codeLaunchRecord, "the launch folder or its record copy")
					if c.want != "" && !strings.Contains(out, c.want) {
						t.Errorf("stderr %q does not say %q", out, c.want)
					}
				})
			}
		}
		// The owner of a folder on the way, which the test user cannot change.
		t.Run("the judge", func(t *testing.T) {
			dir := unix.Stat_t{Mode: unix.S_IFDIR | 0o755, Uid: 5}
			if judgeFolder(&dir, 5) != "" || judgeFolder(&dir, 6) == "" {
				t.Error("a folder's owner is not judged")
			}
		})
	})

	// A folder on the way needs search permission only: the walk opens folders
	// with O_PATH, as the path open of the launch folder did, and reads none. As
	// root the case passes without proving the point.
	t.Run("SearchOnlyFoldersAccepted", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		dirs := []string{filepath.Dir(f.dir), f.instDir, f.libDir}
		f.restoreModeAfter(0o755, dirs...)
		for _, d := range dirs {
			if err := os.Chmod(d, 0o111); err != nil {
				t.Fatal(err)
			}
		}
		fdsBefore := openFDs(t)
		got := f.run(f.lineArgs()...)
		if got != exitRefuse || f.stderr() != f.notReady() {
			t.Errorf("exit %d, stderr %q; want exit %d and %q", got, f.stderr(), exitRefuse, f.notReady())
		}
		if after := openFDs(t); after != fdsBefore {
			t.Errorf("the process had %d descriptors open before the run and %d after", fdsBefore, after)
		}
	})

	managedReadOnlyCases(t)
	managedServeCases(t)

	// Two faults report the earlier check's code.
	t.Run("RefusalOrder", func(t *testing.T) {
		cases := []struct {
			name, code string
			set        func(f *mfix)
		}{
			{"activation before the record", codeActivationOff, func(f *mfix) {
				f.act = nil
				f.writeRecord([]byte("not a record\n"))
			}},
			{"activation before the instance file", codeActivationInvalid, func(f *mfix) {
				f.installActivation(actSpec{unverifiable: true})
				os.Remove(f.instFile)
			}},
			{"the instance file before the record", codeInstanceFile, func(f *mfix) {
				os.Remove(f.instFile)
				f.writeRecord([]byte("not a record\n"))
			}},
			{"the phase before the instance file", codeActivationMismatch, func(f *mfix) {
				f.installPhase(3)
				os.Remove(f.instFile)
			}},
			{"the instance file before the launch folder's parents", codeInstanceFile, func(f *mfix) {
				os.Remove(f.instFile)
				os.Chmod(f.parents()[0], 0o775)
			}},
			{"the launch folder's parents before the probe", codeLaunchRecord, func(f *mfix) {
				ps := f.parents()
				os.Chmod(ps[len(ps)-1], 0o775)
				f.flipByte(f.probe)
			}},
			{"the record before the probe", codeLaunchRecord, func(f *mfix) {
				f.writeRecord(f.seal(nil, testOtherHomeKey()))
				f.flipByte(f.probe)
			}},
			{"the binding before the probe", codeBindingMismatch, func(f *mfix) {
				other := f.launchDir(f.inst16, stemPrefix+hexOf('c', 32))
				if err := os.Rename(f.dir, other); err != nil {
					f.t.Fatal(err)
				}
				f.dir = other
				f.flipByte(f.probe)
			}},
			{"the activation digest before the probe", codeActivationMismatch, func(f *mfix) {
				f.installActivation(actSpec{mutate: func(r *activation.Record) { r.ActivationEpoch = 2 }})
				f.flipByte(f.probe)
			}},
			{"the probe before the hook", codeBuildMismatch, func(f *mfix) {
				f.flipByte(f.probe)
				f.flipByte(f.hook)
			}},
			{"the hook before the lead role", codeBuildMismatch, func(f *mfix) {
				f.flipByte(f.hook)
				f.coordinator()
			}},
			{"the lead role before the projects file", codeSandboxInputs, func(f *mfix) {
				f.coordinator()
				os.Remove(f.projects)
			}},
			{"the projects file before the own unit", codeProjectsFile, func(f *mfix) {
				os.Remove(f.projects)
				os.Remove(f.cgroup)
			}},
			{"the own unit before the inputs", codeBindingMismatch, func(f *mfix) {
				os.Remove(f.cgroup)
				os.Remove(f.inputs)
			}},
			{"the inputs before the hook folder", codeSandboxInputs, func(f *mfix) {
				os.Remove(f.inputs)
				os.Chmod(f.hookDir, 0o750)
			}},
			{"the agent before the hook folder", codeAgentDigest, func(f *mfix) {
				f.flipByte(f.agent)
				os.Chmod(f.hookDir, 0o750)
			}},
			{"the hook folder before the state folder", codeHookFolder, func(f *mfix) {
				os.Chmod(f.hookDir, 0o750)
				os.Chmod(f.stateDir, 0o750)
			}},
			{"the state folder before not-ready", codeStateFolder, func(f *mfix) { os.Chmod(f.stateDir, 0o750) }},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				c.set(f)
				f.refusedWith(c.code, managedFlag, launchDirFlag, f.dir)
			})
		}
		// The place of the launch folder is checked before anything is read.
		t.Run("the place before everything", func(t *testing.T) {
			f := newMFix(t)
			if f.underTag(f.lineArgs()...) {
				return
			}
			f.act = nil
			f.removeAllFiles()
			f.refusedBeforeRead(codeLaunchDir, managedFlag, launchDirFlag, filepath.Join(f.root, "elsewhere"))
		})
		// The dumpable step is first of all, and called once with false.
		t.Run("the dumpable step before everything", func(t *testing.T) {
			f := newMFix(t)
			if f.underTag(f.lineArgs()...) {
				return
			}
			f.dumpableErr = errors.New("refused by the test")
			f.refusedBeforeRead(codeLaunchHandoff, managedFlag, launchDirFlag, filepath.Join(f.root, "elsewhere"))
			if len(f.dumpable) != 1 || f.dumpable[0] {
				t.Errorf("dumpable calls %v, want one with false", f.dumpable)
			}
		})
	})

	// A refusal names the check and the rule and nothing of what was read: no
	// path of the tree, no key or its hex, no signature text, and no member of
	// the record but the three of the not-ready line.
	t.Run("NoContentInRefusals", func(t *testing.T) {
		faults := []struct {
			name string
			set  func(f *mfix)
		}{
			{"activation absent", func(f *mfix) { f.act = nil }},
			{"activation invalid", func(f *mfix) { f.installActivation(actSpec{unverifiable: true}) }},
			{"activation digest", func(f *mfix) {
				f.installActivation(actSpec{mutate: func(r *activation.Record) { r.ActivationEpoch = 2 }})
			}},
			{"activation phase", func(f *mfix) { f.installPhase(3) }},
			{"instance file missing", func(f *mfix) { os.Remove(f.instFile) }},
			{"instance file loose", func(f *mfix) { os.Chmod(f.instFile, 0o666) }},
			{"instance file form", func(f *mfix) {
				f.writeInstanceFile(func(l []string) []string { return append(l, "extra 1") })
			}},
			{"instance home key", func(f *mfix) {
				f.writeInstanceFile(func(l []string) []string { l[3] = "home-key ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAAAgQ"; return l })
			}},
			{"launch folder parent writable", func(f *mfix) { os.Chmod(f.parents()[1], 0o775) }},
			{"launch folder parent link", func(f *mfix) { f.linkInstead(f.parents()[0]) }},
			{"record missing", func(f *mfix) { os.Remove(filepath.Join(f.dir, recordFile)) }},
			{"record mode", func(f *mfix) { os.Chmod(filepath.Join(f.dir, recordFile), 0o444) }},
			{"record garbage", func(f *mfix) { f.writeRecord([]byte("not a record\n")) }},
			{"record signature", func(f *mfix) { f.writeRecord(f.seal(nil, testOtherHomeKey())) }},
			{"record log", func(f *mfix) {
				f.writeRecord(f.seal(func(r *launchrec.Record) { r.LogID = hexOf('9', 32) }, testHomeKey()))
			}},
			{"record instance", func(f *mfix) {
				f.writeRecord(f.seal(func(r *launchrec.Record) { r.Holder.Incarnation = hexOf('9', 32) }, testHomeKey()))
			}},
			{"record boot", func(f *mfix) {
				f.writeFile(filepath.Join(f.root, "proc", "sys", "kernel", "random", "boot_id"), []byte("00000000-1111-2222-3333-444444444444\n"), 0o644)
			}},
			{"record window", func(f *mfix) { f.boot = f.base.NotAfterBoottimeNS + 1 }},
			{"binding", func(f *mfix) {
				other := f.launchDir(f.inst16, stemPrefix+hexOf('c', 32))
				if err := os.Rename(f.dir, other); err != nil {
					f.t.Fatal(err)
				}
				f.dir = other
			}},
			{"probe hash", func(f *mfix) { f.flipByte(f.probe) }},
			{"hook hash", func(f *mfix) { f.flipByte(f.hook) }},
			{"probe trust", func(f *mfix) { os.Chmod(f.probe, 0o775) }},
			{"hook missing", func(f *mfix) { os.Remove(f.hook) }},
			{"coordinator", func(f *mfix) { f.coordinator() }},
			{"projects no line", func(f *mfix) {
				f.writeProjects(func(l []string) []string { l[1] = f.projectLineOf("other"); return l })
			}},
			{"projects form", func(f *mfix) {
				f.writeProjects(func(l []string) []string { return append(l, "project=other holder=x") })
			}},
			{"own unit", func(f *mfix) { f.writeCgroup("/other.slice/" + f.base.Unit.Name) }},
			{"inputs loose", func(f *mfix) { os.Chmod(f.inputs, 0o664) }},
			{"inputs workspace", func(f *mfix) {
				f.writeProjects(func(l []string) []string { l[1] = strings.Replace(l[1], testWorkspace, "/srv/demo/other", 1); return l })
			}},
			{"inputs of another project", func(f *mfix) { f.writeInputsFile(f.inputsRel, "other", nil) }},
			{"inputs source", func(f *mfix) { os.Chmod(f.settings, 0o664) }},
			{"agent digest", func(f *mfix) { f.flipByte(f.agent) }},
			{"hook folder entry", func(f *mfix) { f.writeFile(filepath.Join(f.hookDir, "start.sock"), nil, 0o600) }},
			{"hook folder mode", func(f *mfix) { os.Chmod(f.hookDir, 0o750) }},
			{"state folder entry", func(f *mfix) { f.writeFile(filepath.Join(f.stateDir, "role.lock"), nil, 0o600) }},
			{"not ready", func(f *mfix) {}},
		}
		// Only a record that can pin profile digests has this fault.
		if fixtureSigned {
			faults = append(faults, struct {
				name string
				set  func(f *mfix)
			}{"profile digest", func(f *mfix) {
				f.reseal(actSpec{mutate: func(r *activation.Record) { r.ProfileDigests = []string{hexOf('7', 64)} }})
			}})
		}
		for _, c := range faults {
			t.Run(c.name, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				c.set(f)
				f.run(managedFlag, launchDirFlag, f.dir)
				out := f.stderr()
				lay := hostlayout.Current()
				wl, err := f.base.WorkloadName()
				if err != nil {
					t.Fatal(err)
				}
				secrets := append(f.parents(), []string{
					f.root, filepath.Dir(f.root), f.dir, f.stem, strings.TrimPrefix(f.stem, stemPrefix), f.inst16,
					lay.InstanceRun, lay.LauncherInstances, lay.LibDir, lay.ProbeExe, lay.HookExe,
					recordFile, confSuffix, "boot_id",
					hex.EncodeToString(testHomeKey().Public().(ed25519.PublicKey)), hex.EncodeToString(testHomeKey().Seed()),
					hex.EncodeToString(testActKey().Seed()), "fixture home key", "fixture act key",
					base64.StdEncoding.EncodeToString(testHomeKey().Public().(ed25519.PublicKey)),
					sshKeyLine(testHomeKey().Public().(ed25519.PublicKey))[len("ssh-ed25519 "):],
					"SIGNATURE", "BEGIN",
					testAuthority, f.base.LogID, f.base.Holder.Incarnation, testBootID, f.base.Key.Home, f.base.RequestID,
					f.base.PublicDigest, f.base.ProfileDigest, f.base.ActivationDigest, f.digest, f.base.Unit.Name, f.base.Unit.TupleDigest,
					f.base.LaunchIntent[6:], f.base.Decision.CardID, f.base.Session.SessionKeyID, f.base.Head.BindingID,
					f.base.Ledger.Digest, f.base.PreviousHash,
					testWorkspace, "/srv/demo", lay.HolderUserPrefix + "01", lay.WorkloadUserPrefix + "01",
					strconv.Itoa(testWorkloadUID), strconv.Itoa(testWorkloadGID), lay.LauncherProjects, lay.SandboxInputs,
					f.inputsRel, f.base.Role + ".json", sha256Hex(testAgentBytes), f.ownCgroup(), filepath.Dir(f.ownCgroup())[1:],
					wl, f.hookDir, f.stateDir, hooksFolder + "/", stateFolderName + "/", hexOf('6', 64), hexOf('7', 64),
				}...)
				for _, secret := range secrets {
					if secret != "" && strings.Contains(out, secret) {
						t.Errorf("stderr %q holds %q", out, secret)
					}
				}
				if strings.Count(out, "\n") != 1 {
					t.Errorf("stderr %q is not one line", out)
				}
				// Only the not-ready line holds a member of the record: its role,
				// its epoch and the first 6 hex of its intent.
				if strings.Contains(out, f.base.Role) && !strings.HasPrefix(out, "ataniq-holder: refused: "+codeNotReady+": launch "+f.base.Role+" epoch 1 intent "+f.intent6()+": ") {
					t.Errorf("a refusal other than the not-ready one names the role: %q", out)
				}
			})
		}
	})
}

// readLauncherSource reads a file of the root launcher's source.
func readLauncherSource(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "internal", "launcher", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// allPaths lists every path below dir.
func allPaths(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		out = append(out, p)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestManagedReadOnlyChecks calls the checks after the six directly, on the
// fixture: each passes on a whole valid launch and gives what the later steps
// use. The refusals of each, through the command line and in their order, are
// TestManagedHolder's cases.
func TestManagedReadOnlyChecks(t *testing.T) {
	f := newMFix(t)
	lay := hostlayout.Current()
	place := launchPlace{inst16: f.inst16, stem: f.stem}
	rec := launchrec.Verified{Record: f.base, HolderUnit: f.base.Unit.Name}
	wl, err := f.base.WorkloadName()
	if err != nil {
		t.Fatal(err)
	}
	rec.WorkloadUnit = wl
	if bad := checkLeadRole(rec); bad != nil {
		t.Fatalf("the lead role is refused: %v", bad)
	}
	p, bad := readProjectsFile(f.root, lay, "demo")
	if bad != nil {
		t.Fatalf("the projects file is refused: %v", bad)
	}
	if p.workloadUID != testWorkloadUID || p.workloadGID != testWorkloadGID || p.workspace != testWorkspace {
		t.Errorf("the project's line reads as %+v", p)
	}
	u, bad := checkOwnUnit(filepath.Join(f.root, "proc"), lay, place, rec, p)
	if bad != nil {
		t.Fatalf("the own unit is refused: %v", bad)
	}
	if u.cgroup != f.ownCgroup() || u.peer.Unit != filepath.Join(filepath.Dir(f.ownCgroup()), wl) || u.peer.UID != testWorkloadUID {
		t.Errorf("the own unit reads as %+v", u)
	}
	act := *f.act.Verified
	in, bad := checkSandboxInputs(f.deps().managed, lay, place, rec, act, p)
	if bad != nil {
		t.Fatalf("the inputs are refused: %v", bad)
	}
	if in.path != f.inputsRel || in.mi.Workspace != testWorkspace || in.rule.Root != f.root {
		t.Errorf("the inputs read as path %q, workspace %q, root %q", in.path, in.mi.Workspace, in.rule.Root)
	}
	fd, hook, bad := openHookFolder(f.root, lay, place)
	if bad != nil {
		t.Fatalf("the hook folder is refused: %v", bad)
	}
	unix.Close(fd)
	if hook != f.hookDir {
		t.Errorf("the hook folder is %q, want %q", hook, f.hookDir)
	}
	if bad := checkStateFolder(f.root, lay, place); bad != nil {
		t.Fatalf("the state folder is refused: %v", bad)
	}
	// The judge of the hook folder, for owners the test user cannot be.
	ok := unix.Stat_t{Mode: unix.S_IFDIR | 0o2750, Uid: 5}
	if rule := judgeHookFolder(&ok, 5); rule != "" {
		t.Fatalf("a good hook folder is refused: %s", rule)
	}
	for name, mod := range map[string]func(*unix.Stat_t){
		"another owner": func(s *unix.Stat_t) { s.Uid = 6 },
		"mode 0750":     func(s *unix.Stat_t) { s.Mode = unix.S_IFDIR | 0o750 },
		"mode 02770":    func(s *unix.Stat_t) { s.Mode = unix.S_IFDIR | 0o2770 },
		"a file":        func(s *unix.Stat_t) { s.Mode = unix.S_IFREG | 0o2750 },
	} {
		st := ok
		mod(&st)
		if judgeHookFolder(&st, 5) == "" {
			t.Errorf("a hook folder with %s is not refused", name)
		}
	}
}

// mcase is one fault of a fixture.
type mcase struct {
	name string
	set  func(f *mfix)
}

// expectEach runs each case on a fixture of its own and requires the refusal
// of code that says substr, with nothing changed and nothing sent.
func expectEach(t *testing.T, code, substr string, cases []mcase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newMFix(t)
			if f.underTag(f.lineArgs()...) {
				return
			}
			c.set(f)
			f.expect(code, substr)
		})
	}
}

// managedReadOnlyCases are TestManagedHolder's cases of the steps after the
// six (7 to 12): each fault is refused by its own code, before anything is
// sent to the launcher, and reading changes nothing.
func managedReadOnlyCases(t *testing.T) {
	t.Run("ProjectsFileRefused", func(t *testing.T) {
		holder := fmt.Sprintf(":%d:%d ", os.Geteuid(), os.Getegid())
		account := func(uid, gid int) func(f *mfix) {
			return func(f *mfix) {
				f.writeProjects(func(l []string) []string {
					l[1] = strings.Replace(l[1], holder, fmt.Sprintf(":%d:%d ", uid, gid), 1)
					return l
				})
			}
		}
		edit := func(e func(f *mfix, l []string) []string) func(f *mfix) {
			return func(f *mfix) { f.writeProjects(func(l []string) []string { return e(f, l) }) }
		}
		expectEach(t, codeProjectsFile, "the launcher's projects file", []mcase{
			{"no line for the project", edit(func(f *mfix, l []string) []string { l[1] = f.projectLineOf("other"); return l })},
			{"two lines for it", edit(func(f *mfix, l []string) []string { return append(l, l[1]) })},
			{"the holder's uid not this process's", account(4301, os.Getegid())},
			{"the holder's gid not this process's", account(os.Geteuid(), 4302)},
			{"the file loose", func(f *mfix) { os.Chmod(f.projects, 0o664) }},
			{"a link", func(f *mfix) { f.linkInstead(f.projects) }},
			{"a CR", edit(func(f *mfix, l []string) []string { l[0] += "\r"; return l })},
			{"a malformed line elsewhere", edit(func(f *mfix, l []string) []string { return append(l, "project=other holder=x") })},
			{"missing", func(f *mfix) { os.Remove(f.projects) }},
		})
	})

	t.Run("OwnUnitNotTheHoldersRefused", func(t *testing.T) {
		expectEach(t, codeBindingMismatch, "the holder's own unit", []mcase{
			{"the leaf another unit", func(f *mfix) {
				f.writeCgroup(filepath.Dir(f.ownCgroup()) + "/" + stemPrefix + hexOf('c', 32) + holderUnitSuffix)
			}},
			{"the parent not the instance's slice", func(f *mfix) { f.writeCgroup("/other.slice/" + f.base.Unit.Name) }},
			{"two lines", func(f *mfix) {
				f.writeFile(f.cgroup, []byte("0::"+f.ownCgroup()+"\n0::"+f.ownCgroup()+"\n"), 0o444)
			}},
			{"another hierarchy", func(f *mfix) { f.writeFile(f.cgroup, []byte("1:name=x:"+f.ownCgroup()+"\n"), 0o444) }},
			{"unreadable", func(f *mfix) { os.Remove(f.cgroup) }},
		})
	})

	t.Run("ApprovedDefinition", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			replace func(*mfix)
		}{
			{"reprovision after bind", func(f *mfix) {
				f.skillSuffix = "second generation"
				f.writeInputs(nil)
			}},
			{"missing envelope", func(f *mfix) {
				if err := os.Remove(filepath.Join(f.dir, definition.FileName)); err != nil {
					f.t.Fatal(err)
				}
			}},
			{"zero digest", func(f *mfix) {
				p := filepath.Join(f.dir, definition.FileName)
				b, err := os.ReadFile(p)
				if err != nil {
					f.t.Fatal(err)
				}
				clear(b[1:33])
				f.writeFile(p, b, 0o440)
			}},
			{"launcher substitutes both inputs and approval", func(f *mfix) {
				signed := bytes.Clone(f.line)
				f.skillSuffix = "substituted generation"
				f.writeInputs(nil)
				f.approveInputs()
				f.writeRecord(signed)
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				tc.replace(f)
				line := f.refusedWith(codeSandboxInputs, f.lineArgs()...)
				if line != "ataniq-holder: refused: sandbox-inputs: root's sandbox inputs of the role: the approved definition cannot be verified\n" {
					t.Fatalf("unexpected refusal %q", line)
				}
				f.approveInputs()
				f.expect(codeNotReady, managedNotReadyText)
			})
		}
	})

	t.Run("UnpinnedCardInputs", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		f.writeInputs(func(_ map[string]any, m *managedprovision.Managed) { m.Skills = nil })
		f.approveInputs()
		rig := newCarrierRig(t)
		f.tweak = func(d *deps) { d.managed.refusalFD = int(rig.holder.Fd()) }
		code := codeSkillsDigest
		if hostlayout.Mode == "devlaunch" {
			code = codeNotReady
			f.expect(code, managedNotReadyText)
		} else {
			f.expect(code, "skills or instructions do not match their pins")
		}
		rig.closeHolder()
		var packet [64]byte
		n, err := rig.launcher.Read(packet[:])
		if err != nil || holderwire.ReadPreflightPacket(packet[:n]) != code {
			t.Fatalf("preflight refusal %x, %v; want %s", packet[:n], err, code)
		}
	})

	t.Run("SandboxInputsNotRootOwnedRefused", func(t *testing.T) {
		expectEach(t, codeSandboxInputs, "root's sandbox inputs of the role", []mcase{
			{"mode 0664", func(f *mfix) { os.Chmod(f.inputs, 0o664) }},
			{"a folder on its way writable by its group", func(f *mfix) { os.Chmod(filepath.Dir(f.inputs), 0o775) }},
			{"a link", func(f *mfix) { f.linkInstead(f.inputs) }},
			{"absent", func(f *mfix) { os.Remove(f.inputs) }},
			{"a source it names writable by its group", func(f *mfix) { os.Chmod(f.settings, 0o664) }},
		})
	})

	// The one path is the layout's folder and the record's role: the
	// launcher's workload line names the same file, and no other file
	// stands in for it.
	t.Run("InputsPathIsTheLayoutsAndTheRecords", func(t *testing.T) {
		lay := hostlayout.Current()
		role, err := leadrole.Lead("demo")
		if err != nil {
			t.Fatal(err)
		}
		want, err := managedprovision.PathFor(lay.SandboxInputs, role)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(readLauncherSource(t, "testdata/workload-argv.golden"), "\n")
		// valueOf is the line after the flag line, the flag's value.
		valueOf := func(flag string) string {
			t.Helper()
			i := slices.Index(lines, flag)
			if i < 0 || i+1 >= len(lines) {
				t.Fatalf("the launcher's workload lines %q have no value of %s", lines, flag)
			}
			return lines[i+1]
		}
		subst := strings.NewReplacer("@SANDBOX_INPUTS@", lay.SandboxInputs, "@ROLE@", "demo/lead")
		if got := subst.Replace(valueOf(managedprovision.InputsFlag)); got != want {
			t.Errorf("the launcher's workload line names %q, the holder reads %q", got, want)
		}
		// This pins only the golden's recordings line: the value after
		// --recordings is the layout folder's placeholder and nothing else,
		// and this build's layout has a folder. What the holder itself gives
		// RunHolder (the layout's folder below the root) is held by the
		// RecordingsDir assertion of ReleaseSeamGetsTheLaunch.
		if got := valueOf("--recordings"); got != "@RECORDINGS@" || lay.RecordingsDir == "" {
			t.Errorf("the launcher's recordings line is %q (want the placeholder @RECORDINGS@), the layout's folder %q", got, lay.RecordingsDir)
		}
		f := newMFix(t)
		if f.inputsRel != want {
			t.Errorf("the fixture writes %q, the holder reads %q", f.inputsRel, want)
		}
		otherRole, err := leadrole.Lead("other")
		if err != nil {
			t.Fatal(err)
		}
		otherPath, err := managedprovision.PathFor(lay.SandboxInputs, otherRole)
		if err != nil {
			t.Fatal(err)
		}
		expectEach(t, codeSandboxInputs, "root's sandbox inputs of the role", []mcase{
			{"another project's file at its own path", func(f *mfix) {
				p := hostJoin(f.root, otherPath)
				mkdirs(f.t, f.root, filepath.Dir(p))
				f.writeInputsFile(otherPath, "other", nil)
				os.Remove(f.inputs)
			}},
			{"another project's file at this path", func(f *mfix) { f.writeInputsFile(f.inputsRel, "other", nil) }},
			{"the workspace not the projects file's", func(f *mfix) {
				f.writeProjects(func(l []string) []string { l[1] = strings.Replace(l[1], testWorkspace, "/srv/demo/other", 1); return l })
			}},
		})
		// Reprovisioning after preflight cannot change the start sequence's bytes.
		t.Run("the start is given it", func(t *testing.T) {
			f := newMFix(t)
			if f.underTag(f.lineArgs()...) {
				return
			}
			checked, err := os.ReadFile(f.inputs)
			if err != nil {
				t.Fatal(err)
			}
			r := newSRig(t, f)
			r.serving()
			f.writeFile(f.inputs, []byte("replacement"), 0o644)
			r.open(serve.ProvenAgreement)
			r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
			if got := r.ranWith(); got == nil || !bytes.Equal(got.InputsRaw, checked) {
				t.Errorf("RunHolder was given %+v", got)
			}
		})
	})

	// A coordinator has no sandbox inputs in this stage: its record is
	// refused by its role, before any inputs file is looked for.
	t.Run("CoordinatorRecordRefused", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		args := f.coordinator()
		out := f.refusedWith(codeSandboxInputs, args...)
		if !strings.Contains(out, "only a project's lead has sandbox inputs in this stage") {
			t.Errorf("stderr %q is not the lead-role rule", out)
		}
		folder := hostJoin(f.root, hostlayout.Current().SandboxInputs)
		f.restoreModeAfter(0o755, folder)
		if err := os.Chmod(folder, 0); err != nil {
			t.Fatal(err)
		}
		if got := f.run(args...); got != exitRefuse || f.stderr() != out {
			t.Errorf("with the inputs folder unreadable: exit %d, stderr %q; want %q", got, f.stderr(), out)
		}
	})

	t.Run("AgentDigestMismatchRefused", func(t *testing.T) {
		expectEach(t, codeAgentDigest, "the agent's file", []mcase{
			{"the agent's bytes changed", func(f *mfix) { f.flipByte(f.agent) }},
		})
		// Only a record that can pin profile digests lists one (a dev waiver
		// pins none: TestDevManagedFixture/ProfileDigestNotPinnedWhileS6Absent).
		if fixtureSigned {
			expectEach(t, codeAgentDigest, "profile digest", []mcase{
				{"a profile digest the installed record does not list", func(f *mfix) {
					f.reseal(actSpec{mutate: func(r *activation.Record) { r.ProfileDigests = []string{hexOf('7', 64)} }})
				}},
			})
		}
	})

	t.Run("HookFolderRefused", func(t *testing.T) {
		expectEach(t, codeHookFolder, "the launch's hook folder", []mcase{
			{"mode 0750", func(f *mfix) { os.Chmod(f.hookDir, 0o750) }},
			{"mode 02770", func(f *mfix) { os.Chmod(f.hookDir, os.ModeSetgid|0o770) }},
			{"an entry inside", func(f *mfix) { f.writeFile(filepath.Join(f.hookDir, "start.sock"), nil, 0o600) }},
			{"a link", func(f *mfix) { f.linkInstead(f.hookDir) }},
			{"a parent writable by its group", func(f *mfix) { os.Chmod(filepath.Dir(f.hookDir), 0o775) }},
			{"missing", func(f *mfix) { os.Remove(f.hookDir) }},
		})
	})

	t.Run("StateNotEmptyRefused", func(t *testing.T) {
		expectEach(t, codeStateFolder, "the state folder", []mcase{
			{"a file", func(f *mfix) { f.writeFile(filepath.Join(f.stateDir, "planted"), []byte("x"), 0o600) }},
			{"a folder", func(f *mfix) { mkdirMode(f.t, filepath.Join(f.stateDir, "planted"), 0o700) }},
			{"a symbolic link", func(f *mfix) {
				if err := os.Symlink("/nowhere", filepath.Join(f.stateDir, "planted")); err != nil {
					f.t.Fatal(err)
				}
			}},
			{"a role lock", func(f *mfix) { f.writeFile(filepath.Join(f.stateDir, "role.lock"), nil, 0o600) }},
			{"mode 0750", func(f *mfix) { os.Chmod(f.stateDir, 0o750) }},
			{"a link to a folder", func(f *mfix) { f.linkInstead(f.stateDir) }},
		})
	})
}
