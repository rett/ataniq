//go:build linux

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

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

		h := newMHost(t)
		line := []string{managedFlag, launchDirFlag, h.launchDir(testInst16, testStem)}
		if h.underTag(line...) {
			return
		}
		out := h.refusedWith(codeNotReady, line...)
		if !strings.Contains(out, managedNotReadyText) {
			t.Errorf("stderr %q does not say why", out)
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
				out := h.refusedWith(codeManagedUsage, args...)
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
			out := h.refusedWith(codeManagedUsage, args...)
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
				out := h.refusedWith(codeLaunchDir, args...)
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
		// A launch folder of the layout passes the place rule (and is then
		// refused as not ready).
		h.refusedWith(codeNotReady, managedFlag, launchDirFlag, good)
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
