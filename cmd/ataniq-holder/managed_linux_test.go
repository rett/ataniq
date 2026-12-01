//go:build linux

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/hostlayout"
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
				// The managed mode of this build can only mark an empty
				// folder name as usage, never read one.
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
		for name, s := range map[string]actSpec{
			"signed by another key":        {signer: testOtherActKey()},
			"a byte changed after signing": {flip: true},
		} {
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

	// The launcher's instance file is read by its rules: its place, its owner
	// and mode, its form and its values. The launch record is never read after a
	// fault of it (it is removed in these cases).
	t.Run("InstanceFileRulesRefused", func(t *testing.T) {
		valid := func(lines []string) string { return strings.Join(lines, "\n") + "\n" }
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
			{"a home-key that is no key", func(f *mfix) { f.writeInstanceFile(withLine(3, "home-key ssh-ed25519 AAAA")) }},
		}
		_ = valid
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
