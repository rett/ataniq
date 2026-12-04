//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/approval/seatpair"
	"ataniq/internal/assignment/launchrec"
	cp "ataniq/internal/checkpoint"
	"ataniq/internal/homegate"
	"ataniq/internal/hostlayout"
)

// showSHA256 is the sha256 of the dev golden's file bytes at epoch 7, made
// outside Go once:
//
//	sed 's/"activation_epoch":"3"/"activation_epoch":"7"/' \
//	  internal/activation/testdata/waiver.json | sha256sum
const showSHA256 = "2ba6f4aa7ef5bee06e8a1eab8221aceec15f49b03381d4f262dca4ce664a4de0"

// showRecord is the dev golden of the activation package's tests
// (internal/activation/testdata/waiver.json) at epoch 7, read from that file so
// that a change of the dev profile that the activation package follows does not
// break this test.
func showRecord() activation.Record {
	file, err := os.ReadFile("../../internal/activation/testdata/waiver.json")
	if err != nil {
		panic(err)
	}
	rec, err := activation.Decode(file)
	if err != nil {
		panic(err)
	}
	rec.ActivationEpoch = 7
	return rec
}

// devExe is the one place the dev home runs from: the dev folder and the
// home's name, as the layout names them.
func devExe() string {
	l := hostlayout.Current()
	return path.Join(l.LibDir, l.HomeExe)
}

// ownExe makes the seam answer exe for the rest of the test. These tests do
// not run in parallel.
func ownExe(t *testing.T, exe string, err error) {
	t.Helper()
	old := devOwnExe
	devOwnExe = func() (string, error) { return exe, err }
	t.Cleanup(func() { devOwnExe = old })
}

// enter runs entry over the host root and returns the exit code, the standard
// output and the diagnostics. It runs entry in a goroutine and fails after 30
// seconds: a test that expects a refusal must not hang when none comes.
func enter(t *testing.T, root string, args ...string) (int, string, string) {
	t.Helper()
	type result struct {
		code      int
		out, diag string
	}
	done := make(chan result, 1)
	go func() {
		var out, diag bytes.Buffer
		code := entry(root, args, &out, &diag, 1000)
		done <- result{code, out.String(), diag.String()}
	}()
	select {
	case r := <-done:
		return r.code, r.out, r.diag
	case <-time.After(30 * time.Second):
		t.Fatalf("entry %q did not return", args)
		return 0, "", ""
	}
}

// refusedLine is what a refused start writes to the diagnostics: the mark
// line and the refusal's line.
func refusedLine(code, marker, detail string) string {
	return hostlayout.StartLine() + "\n" + (&hostlayout.Refusal{Code: code, Marker: marker, Detail: detail}).Error() + "\n"
}

// seed makes a folder, or a file with its folder, under the host root.
func seed(t *testing.T, root, name string, file bool) {
	t.Helper()
	full := filepath.Join(root, name)
	if file {
		must(t, os.MkdirAll(filepath.Dir(full), 0755))
		must(t, os.WriteFile(full, nil, 0644))
		return
	}
	must(t, os.MkdirAll(full, 0755))
}

// productionMarkers is each marker of hostlayout.CheckHost, relative to the
// root, with the way a test seeds it alone.
var productionMarkers = []struct {
	name, marker string
	seed         func(t *testing.T, root string)
}{
	{"authority-host etc", "etc/authority-host", func(t *testing.T, root string) { seed(t, root, "etc/authority-host", false) }},
	{"authority-host opt", "opt/authority-host", func(t *testing.T, root string) { seed(t, root, "opt/authority-host", false) }},
	{"authority-host var", "var/lib/authority-host", func(t *testing.T, root string) { seed(t, root, "var/lib/authority-host", false) }},
	{"record", "etc/ataniq/managed-activation.json", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/managed-activation.json", true) }},
	{"signature", "etc/ataniq/managed-activation.json.sig", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/managed-activation.json.sig", true) }},
	{"signers", "etc/ataniq/activation-signers", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/activation-signers", true) }},
	{"launcher instance", "etc/ataniq/launcher/instances", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/launcher/instances/one", true) }},
	{"production executable", "usr/lib/ataniq", func(t *testing.T, root string) { seed(t, root, "usr/lib/ataniq/ataniqd", true) }},
	{"roster anchor", "etc/ataniq/roster-anchor", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/roster-anchor", true) }},
	{"dangling link", "var/lib/authority-host", func(t *testing.T, root string) {
		must(t, os.MkdirAll(filepath.Join(root, "var/lib"), 0755))
		must(t, os.Symlink("/nonexistent/target", filepath.Join(root, "var/lib/authority-host")))
	}},
}

// listing is every path under dir, with its mode, for "nothing was created".
func listing(t *testing.T, dir string) []string {
	t.Helper()
	var all []string
	must(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		all = append(all, p+" "+info.Mode().String())
		return nil
	}))
	return all
}

func TestDevHome(t *testing.T) {
	t.Run("ProductionHostRefused", func(t *testing.T) {
		ownExe(t, devExe(), nil)
		r := newHomeRig(t)
		state, binding := snapshotTree(t, r.c.State), snapshotTree(t, r.bindingDir)
		for _, tc := range productionMarkers {
			root := t.TempDir()
			tc.seed(t, root)
			code, out, diag := enter(t, root, r.serveArgs()...)
			if code != 1 || out != "" || diag != refusedLine(hostlayout.CodeProductionHost, tc.marker, "present") {
				t.Errorf("%s: exit %d, out %q, diag %q", tc.name, code, out, diag)
			}
		}
		t.Run("UnreadableFolder", func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Fatal("this test needs an unprivileged user: a folder of mode 0000 is readable by root")
			}
			root := t.TempDir()
			must(t, os.MkdirAll(filepath.Join(root, "usr/lib/ataniq"), 0755))
			must(t, os.Chmod(filepath.Join(root, "usr/lib/ataniq"), 0))
			t.Cleanup(func() { os.Chmod(filepath.Join(root, "usr/lib/ataniq"), 0755) })
			code, out, diag := enter(t, root, r.serveArgs()...)
			if code != 1 || out != "" || diag != refusedLine(hostlayout.CodeProductionHost, "usr/lib/ataniq", "unreadable") {
				t.Errorf("exit %d, out %q, diag %q", code, out, diag)
			}
		})
		t.Run("OwnPathUnderProductionLib", func(t *testing.T) {
			ownExe(t, "/usr/lib/ataniq/ataniq-home", nil)
			code, out, diag := enter(t, t.TempDir(), r.serveArgs()...)
			want := refusedLine(hostlayout.CodeProductionHost, "usr/lib/ataniq", "the executable lies under the production folder")
			if code != 1 || out != "" || diag != want {
				t.Errorf("exit %d, out %q, diag %q", code, out, diag)
			}
		})
		if !sameFiles(state, snapshotTree(t, r.c.State)) || !sameFiles(binding, snapshotTree(t, r.bindingDir)) {
			t.Error("a refused start changed the state root or the binding folder")
		}
		r.noLaunchLog()
		r.expectCalls()
	})
	t.Run("OutsideDevLibRefused", func(t *testing.T) {
		configPath, _ := fixture(t)
		for _, exe := range []string{"/tmp/x/ataniq-home-devlaunch", "/usr/lib/ataniq-devlaunch/sub/ataniq-home-devlaunch",
			"ataniq-home-devlaunch", "/usr/lib/ataniq-devlaunch/../ataniq-devlaunch/ataniq-home-devlaunch"} {
			ownExe(t, exe, nil)
			for _, args := range [][]string{{"pins", "--config", configPath}, {"--help"}} {
				code, out, diag := enter(t, t.TempDir(), args...)
				if code != 1 || out != "" || !strings.HasPrefix(diag, hostlayout.StartLine()+"\nhostlayout: refused: "+hostlayout.CodeOutsideTrustRoot+": own-path") || strings.Count(diag, "\n") != 2 {
					t.Errorf("%s %v: exit %d, out %q, diag %q", exe, args, code, out, diag)
				}
			}
		}
		relative := refusedLine(hostlayout.CodeOutsideTrustRoot, "own-path", "not absolute and clean")
		ownExe(t, "ataniq-home-devlaunch", nil)
		if _, _, diag := enter(t, t.TempDir(), "help"); diag != relative {
			t.Errorf("a relative own path: %q, want %q", diag, relative)
		}
	})
	t.Run("OtherDevExecutableRefused", func(t *testing.T) {
		ownExe(t, "/usr/lib/ataniq-devlaunch/ataniqd-devlaunch", nil)
		configPath, _ := fixture(t)
		code, out, diag := enter(t, t.TempDir(), "pins", "--config", configPath)
		if want := refusedLine(hostlayout.CodeOutsideTrustRoot, "own-path", "not the home executable"); code != 1 || out != "" || diag != want {
			t.Errorf("exit %d, out %q, diag %q", code, out, diag)
		}
	})
	t.Run("UnreadableOwnPathRefused", func(t *testing.T) {
		ownExe(t, "", errors.New("no /proc"))
		configPath, _ := fixture(t)
		code, out, diag := enter(t, t.TempDir(), "pins", "--config", configPath)
		if want := refusedLine(hostlayout.CodeOutsideTrustRoot, "own-path", "unreadable"); code != 1 || out != "" || diag != want {
			t.Errorf("exit %d, out %q, diag %q", code, out, diag)
		}
	})
	t.Run("HomeExecutableProceeds", func(t *testing.T) {
		ownExe(t, devExe(), nil)
		configPath, _ := fixture(t)
		call(t, configPath, "identity-init")
		wantCode, wantOut, wantDiag := invoke(configPath, "pins", 1000)
		if wantCode != 0 || wantDiag != "" {
			t.Fatalf("run: exit %d, %q", wantCode, wantDiag)
		}
		code, out, diag := enter(t, t.TempDir(), "pins", "--config", configPath)
		if code != 0 || out != wantOut || diag != hostlayout.StartLine()+"\n" {
			t.Errorf("pins: exit %d, out %q, diag %q", code, out, diag)
		}
		code, out, diag = enter(t, t.TempDir(), "help")
		if code != 0 || out != usage+"\n" || diag != hostlayout.StartLine()+"\n" {
			t.Errorf("help: exit %d, out %q, diag %q", code, out, diag)
		}
	})
	t.Run("StartLineOnDiag", func(t *testing.T) {
		configPath, _ := fixture(t)
		call(t, configPath, "identity-init")
		old := loadActivation
		loadActivation = func() activation.State {
			return activation.State{Status: activation.Off, Reason: &activation.Error{Reason: activation.ReasonAbsent, Detail: "missing"}}
		}
		t.Cleanup(func() { loadActivation = old })
		for _, tc := range []struct {
			exe  string
			pass bool
		}{{"/tmp/x/ataniq-home-devlaunch", false}, {devExe(), true}} {
			ownExe(t, tc.exe, nil)
			for _, args := range [][]string{{"pins", "--config", configPath}, {"status", "--config", configPath},
				{"activation", "show", "--config", configPath}, {"help"}} {
				code, out, diag := enter(t, t.TempDir(), args...)
				first, _, _ := strings.Cut(diag, "\n")
				if first != hostlayout.StartLine() || !strings.Contains(first, hostlayout.Mark) {
					t.Errorf("%s %v: first line %q", tc.exe, args, first)
				}
				if strings.Contains(out, hostlayout.Mark) {
					t.Errorf("%s %v: the mark is on the standard output: %q", tc.exe, args, out)
				}
				if tc.pass == (code == 1) {
					t.Errorf("%s %v: exit %d", tc.exe, args, code)
				}
				if !tc.pass && out != "" {
					t.Errorf("%s %v: a refusal wrote %q", tc.exe, args, out)
				}
			}
		}
	})
	t.Run("KeyOrder", func(t *testing.T) {
		r := newHomeRig(t)
		var got []string
		e := r.env()
		e.checkKeys = func(ids []string) error { got = ids; return errors.New("stop here") }
		var out, diag bytes.Buffer
		if code := runEnv(e, r.serveArgs(), &out, &diag, 1000); code != 1 || diag.String() != "stop here\n" {
			t.Fatalf("exit %d, stderr %q", code, &diag)
		}
		if want := r.keyIDs(t); !slices.Equal(got, want) {
			t.Fatalf("the check was given %v, want the home, witness and daemon keys %v", got, want)
		}
		r.expectCalls()
		r.noLaunchLog()
	})
	t.Run("ProductionKeyRefused", func(t *testing.T) {
		r := newHomeRig(t)
		ids := r.keyIDs(t)
		for i, name := range []string{"home", "witness", "daemon"} {
			root := pinsRoot(t, "# production keys", otherPin1, ids[i], "", otherPin2)
			code, out, diag := r.runKeys(root, r.serveArgs()...)
			if want := "hostlayout: refused: production-host: production-pins: " + ids[i] + "\n"; code != 1 || out != "" || diag != want {
				t.Errorf("%s key: exit %d, out %q, diag %q", name, code, out, diag)
			}
			r.expectCalls()
			r.noLaunchLog()
		}
	})
	t.Run("PinsMissingRefused", func(t *testing.T) {
		r := newHomeRig(t)
		for _, tc := range []struct {
			name   string
			lines  []string
			absent bool
			want   string
		}{
			{"absent", nil, true, "hostlayout: refused: production-pins-missing: production-pins: absent\n"},
			{"only comments", []string{"# none yet", "", "# nor here"}, false, "hostlayout: refused: production-pins-missing: production-pins: no pin\n"},
			{"malformed", []string{otherPin1, "SHA256:short"}, false, "hostlayout: refused: production-pins-invalid: production-pins: a line is not a fingerprint\n"},
		} {
			root := t.TempDir()
			if !tc.absent {
				root = pinsRoot(t, tc.lines...)
			}
			code, out, diag := r.runKeys(root, r.serveArgs()...)
			if code != 1 || out != "" || diag != tc.want {
				t.Errorf("%s: exit %d, out %q, diag %q", tc.name, code, out, diag)
			}
			r.expectCalls()
			r.noLaunchLog()
		}
	})
	t.Run("UnusableKeyRefused", func(t *testing.T) {
		root := pinsRoot(t, otherPin1)
		ids := keyIDs(ed25519.PublicKey(make([]byte, 31)))
		if len(ids) != 1 || ids[0] != "" {
			t.Fatalf("ids %q for a key of the wrong length", ids)
		}
		if err := devKeyCheck(root)(ids); err == nil || !strings.Contains(err.Error(), hostlayout.CodePinsInvalid) {
			t.Fatalf("a key with no fingerprint: %v", err)
		}
	})
	t.Run("OtherPinsProceed", func(t *testing.T) {
		r := newHomeRig(t)
		root := pinsRoot(t, otherPin1, otherPin2)
		s := r.startServeKeys(root)
		if got := r.recorded(); !slices.Equal(got, []string{"link-listen", "witness-connect", "store-start", "gate-listen"}) {
			t.Fatalf("start calls %v", got)
		}
		code, out, diag := s.stop()
		if code != 0 || !strings.HasSuffix(out, "home serve managed stopped yielded=true\n") || diag != "" {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, diag)
		}
		r.yielded()
	})
	t.Run("EntryChecksKeys", func(t *testing.T) {
		ownExe(t, devExe(), nil)
		r := newHomeRig(t)
		root := pinsRoot(t, otherPin1, r.keyIDs(t)[0])
		state, binding := snapshotTree(t, r.c.State), snapshotTree(t, r.bindingDir)
		code, out, diag := enter(t, root, r.serveArgs()...)
		want := hostlayout.StartLine() + "\nhostlayout: refused: production-host: production-pins: " + r.keyIDs(t)[0] + "\n"
		if code != 1 || out != "" || diag != want {
			t.Fatalf("exit %d, out %q, diag %q", code, out, diag)
		}
		if !sameFiles(state, snapshotTree(t, r.c.State)) || !sameFiles(binding, snapshotTree(t, r.bindingDir)) {
			t.Error("the refused start changed the state root or the binding folder")
		}
		r.noLaunchLog()
		r.expectCalls()
		// project enroll opens the witness session too, so it runs the key
		// check: with the same pins file, the home key listed, it is
		// refused the same way, before anything is opened.
		code, out, diag = enter(t, root, r.projectArgs("alpha")...)
		if code != 1 || out != "" || diag != want {
			t.Fatalf("project enroll: exit %d, out %q, diag %q", code, out, diag)
		}
		if !sameFiles(state, snapshotTree(t, r.c.State)) || !sameFiles(binding, snapshotTree(t, r.bindingDir)) {
			t.Error("the refused project enroll changed the state root or the binding folder")
		}
		r.noLaunchLog()
		r.expectCalls()
	})
	t.Run("ProjectEnrollChecksKeys", func(t *testing.T) {
		r := newHomeRig(t)
		ids := r.keyIDs(t)
		before := r.witness()
		state, binding := snapshotTree(t, r.c.State), snapshotTree(t, r.bindingDir)
		refused := func(what, root, want string) {
			t.Helper()
			code, out, diag := r.runKeys(root, r.projectArgs("alpha")...)
			if code != 1 || out != "" || diag != want {
				t.Errorf("%s: exit %d, out %q, diag %q", what, code, out, diag)
			}
			r.expectCalls()
			r.noLaunchLog()
			if !sameFiles(state, snapshotTree(t, r.c.State)) || !sameFiles(binding, snapshotTree(t, r.bindingDir)) {
				t.Errorf("%s: the refused command changed the state root or the binding folder", what)
			}
			if !reflect.DeepEqual(before, r.witness()) {
				t.Errorf("%s: the witness's slot changed: a session was claimed", what)
			}
		}
		for i, name := range []string{"home", "witness", "daemon"} {
			pins := []string{otherPin1, otherPin2}
			pins = slices.Insert(pins, 1, ids[i])
			refused(name+" key", pinsRoot(t, pins...), "hostlayout: refused: production-host: production-pins: "+ids[i]+"\n")
		}
		refused("pins file absent", t.TempDir(), "hostlayout: refused: production-pins-missing: production-pins: absent\n")
		// Pins that list none of the keys: the command runs to completion.
		code, out, diag := r.runKeys(pinsRoot(t, otherPin1, otherPin2), r.projectArgs("alpha")...)
		if code != 0 || !strings.Contains(out, "project alpha open done ") || diag != "" {
			t.Fatalf("exit %d, out %q, diag %q", code, out, diag)
		}
		if got := r.recorded(); len(got) < 3 || !slices.Equal(got[:3], []string{"link-listen", "witness-connect", "store-start"}) {
			t.Fatalf("calls %v", got)
		}
	})
	t.Run("WaiverDigestInLaunchBound", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		rec := r.activationRecord(5, "alpha")
		rec.Waiver = activation.Waiver{Machine: fill("machine", 64), NotAfter: "2026-12-05T10:00:00Z",
			Reason: "trial of the managed path", AbsentChecks: showRecord().Waiver.AbsentChecks,
			ProductionPinsSHA256: fill("pins", 64)}
		rec.ProfileDigests, rec.ReportDigest, rec.Providers = nil, "", nil
		file, err := activation.Encode(rec)
		must(t, err)
		again, err := activation.Decode(file)
		must(t, err)
		if reencoded, err := activation.Encode(again); err != nil || !bytes.Equal(reencoded, file) || again.ActivationEpoch != 5 {
			t.Fatalf("the waiver does not decode to itself: %v", err)
		}
		// The digest, computed here and not by activation.Digest: SHA-256 of the
		// waiver's namespace, a zero byte and the file, which cannot equal the
		// release record's digest of the same bytes.
		sum := func(namespace string) string {
			h := sha256.Sum256(append([]byte(namespace+"\x00"), file...))
			return hex.EncodeToString(h[:])
		}
		want, release := sum("ataniq.devlaunch.waiver.v1"), sum("ataniq.managed.activation.v1")
		if got := activation.Digest(file); got != want || want == release {
			t.Fatalf("Digest %s, want %s, which must differ from the release digest %s", got, want, release)
		}
		st := activation.State{Status: activation.Valid, Verified: &activation.Verified{Record: rec, Digest: activation.Digest(file)}}
		r.setState(st)
		s := r.startServe()
		line, err := s.daemon().BindLaunch(t.Context(), s.bindBody(reqID(1), "alpha"))
		must(t, err)
		pins := call(t, r.path, "pins")
		logID := pins[strings.Index(pins, "log_id=")+len("log_id=") : len(pins)-1]
		v, err := launchrec.VerifyForStart(append(bytes.Clone(line), '\n'), launchrec.Expect{
			HomeKey: r.p.home.key.Public().(ed25519.PublicKey), LogID: logID, Authority: r.authority,
			Incarnation: testIncarnation, BootID: testBoot}, r.clock.Boottime())
		must(t, err)
		if v.Record.ActivationDigest != want || v.Record.Sequence != 1 {
			t.Fatalf("the record names digest %s at sequence %d, want %s at 1", v.Record.ActivationDigest, v.Record.Sequence, want)
		}
		logFile := string(read(t, filepath.Join(r.c.State, "launches.v1.jsonl")))
		if n := strings.Count(logFile, `"activation_digest":"`+want+`"`); n != 1 {
			t.Fatalf("the launch log names the waiver's digest %d times", n)
		}
		if got := string(read(t, filepath.Join(r.bindingDir, seenName))); got != "5 "+want+"\n" {
			t.Fatalf("activation.seen %q", got)
		}
		raw, _ := hex.DecodeString(want)
		var words []string
		for _, b := range raw[:8] {
			words = append(words, strings.ToLower(seatpair.WordList()[b]))
		}
		fileSum := sha256.Sum256(file)
		wantLine := "activation ok epoch 5 sha256 " + hex.EncodeToString(fileSum[:]) + " digest " + strings.Join(words, " ") + "\n"
		if code, out, diag := show(t, st); code != 0 || out != wantLine || diag != "" {
			t.Fatalf("activation show: exit %d, stdout %q, stderr %q; want %q", code, out, diag, wantLine)
		}
		if _, out, _ := s.stop(); !strings.Contains(out, "\n"+wantLine) {
			t.Fatalf("serve --managed printed %q, want it to hold %q", out, wantLine)
		}
	})
	t.Run("ReleaseRecordRefused", func(t *testing.T) {
		l := hostlayout.Current()
		if l.RecordPath != "/etc/ataniq-devlaunch/waiver.json" || l.RecordSigPath != "" || l.RecordSignersPath != "" ||
			activation.Namespace != "ataniq.devlaunch.waiver.v1" || activation.Format != "ataniq-devlaunch-waiver" {
			t.Fatalf("the build reads %q, %q, %q as %q in %q", l.RecordPath, l.RecordSigPath, l.RecordSignersPath, activation.Format, activation.Namespace)
		}
		ownExe(t, devExe(), nil)
		r := newHomeRig(t)
		for _, tc := range productionMarkers {
			if tc.name != "record" && tc.name != "signature" && tc.name != "signers" {
				continue
			}
			root := t.TempDir()
			tc.seed(t, root)
			missing := filepath.Join(root, "no-such-config")
			want := refusedLine(hostlayout.CodeProductionHost, tc.marker, "present")
			for _, args := range [][]string{{"serve", "--managed", "--config", missing}, {"activation", "show", "--config", missing},
				r.serveArgs(), {"activation", "show", "--config", r.path}} {
				if code, out, diag := enter(t, root, args...); code != 1 || out != "" || diag != want {
					t.Errorf("%s, %q: exit %d, out %q, diag %q", tc.name, args, code, out, diag)
				}
			}
		}
		// The release golden's bytes where the waiver should be: the build's
		// decoder refuses them, and the state the reader makes of that
		// refusal keeps the home from issuing anything.
		golden, err := os.ReadFile("../../internal/activation/testdata/record.json")
		must(t, err)
		_, err = activation.Decode(golden)
		var refusal *activation.Error
		if !errors.As(err, &refusal) {
			t.Fatalf("the release record decodes in this build: %v", err)
		}
		r.enrollProject("alpha")
		st := activation.State{Status: activation.Invalid, Reason: refusal}
		r.setState(st)
		s := r.startServe()
		ref := s.refusedBind(s.daemon(), s.bindBody(reqID(1), "alpha"), homegate.CodeActivationOff)
		if !strings.HasPrefix(ref.Detail, "invalid") {
			t.Fatalf("detail %q", ref.Detail)
		}
		if got := s.logState(); got.store.Sequence != 0 || got.file.Sequence != 0 {
			t.Fatalf("a record was written: %+v", got)
		}
		_, out, _ := s.stop()
		if want := "\nactivation invalid reason " + safeText(refusal.Detail) + "\n"; !strings.Contains(out, want) {
			t.Fatalf("stdout %q, want it to hold %q", out, want)
		}
		if code, out, diag := show(t, st); code != exitActivationInvalid || !strings.HasPrefix(out, "activation invalid reason ") || diag != "" {
			t.Fatalf("activation show: exit %d, stdout %q, stderr %q", code, out, diag)
		}
	})
	t.Run("SunsetBindRefusedLookupsServed", func(t *testing.T) {
		r := newHomeRig(t)
		r.enrollProject("alpha")
		// As the reader returns it at the compiled sunset date.
		sunset := hostlayout.CheckSunset(hostlayout.Sunset)
		if sunset == nil {
			t.Fatal("the sunset date does not refuse")
		}
		r.setState(activation.State{Status: activation.Invalid,
			Reason: &activation.Error{Reason: activation.ReasonSunset, Detail: "sunset: " + hostlayout.Sunset.Format(time.RFC3339)}})
		s := r.startServe()
		conn := s.daemon()
		ref := s.refusedBind(conn, s.bindBody(reqID(1), "alpha"), homegate.CodeActivationOff)
		if !strings.HasPrefix(ref.Detail, "devlaunch-sunset") {
			t.Fatalf("detail %q", ref.Detail)
		}
		if got := s.logState(); got.store.Sequence != 0 || got.file.Sequence != 0 {
			t.Fatalf("a record was written: %+v", got)
		}
		if _, err := conn.LookupLaunch(t.Context(), homegate.LookupLaunchRequest{RequestID: reqID(1)}); err != nil {
			t.Fatalf("lookup-launch: %v", err)
		}
		if _, err := conn.Snapshot(t.Context(), homegate.Raw(`"all"`), ""); err != nil {
			t.Fatalf("snapshot: %v", err)
		}
		if code, out, diag := s.stop(); code != 0 || !strings.HasSuffix(out, "home serve managed stopped yielded=true\n") || diag != "" {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, diag)
		}
		r.yielded()
	})
}

// Fingerprints of keys nobody holds, in the form of the pins file.
var (
	otherPin1 = "SHA256:" + fill("other one", 43)
	otherPin2 = "SHA256:" + fill("other two", 43)
)

// pinsRoot makes a host root whose production pins file holds the lines.
func pinsRoot(t *testing.T, lines ...string) string {
	t.Helper()
	root := t.TempDir()
	name := filepath.Join(root, strings.TrimPrefix(hostlayout.Current().ProductionPinsPath, "/"))
	must(t, os.MkdirAll(filepath.Dir(name), 0755))
	must(t, os.WriteFile(name, []byte(strings.Join(lines, "\n")+"\n"), 0644))
	return root
}

// keyIDs are the fingerprints serve --managed checks, in its order: the
// home's key, the witness key the binding pins and the daemon's key.
func (r *homeRig) keyIDs(t *testing.T) []string {
	t.Helper()
	var ids []string
	for _, k := range []ed25519.PublicKey{r.p.home.key.Public().(ed25519.PublicKey), r.b.WitnessPin, r.daemon.Public().(ed25519.PublicKey)} {
		id, err := cp.KeyID(k)
		must(t, err)
		ids = append(ids, id)
	}
	return ids
}

// runKeys runs a command with the rig's environment and the dev key check
// over the host root.
func (r *homeRig) runKeys(root string, args ...string) (int, string, string) {
	r.t.Helper()
	e := r.env()
	e.checkKeys = devKeyCheck(root)
	var out, diag bytes.Buffer
	code := runEnv(e, args, &out, &diag, 1000)
	return code, out.String(), diag.String()
}

// startServeKeys is startServe with the dev key check over the host root.
func (r *homeRig) startServeKeys(root string) *served {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e := r.env()
	e.ctx = ctx
	e.checkKeys = devKeyCheck(root)
	s := &served{r: r, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		s.code = runEnv(e, r.serveArgs(), &s.out, &s.diag, 1000)
	}()
	r.t.Cleanup(func() { cancel(); <-s.done })
	select {
	case s.gate = <-r.gateReady:
	case <-s.done:
		r.t.Fatalf("serve --managed ended: exit %d, stdout %q, stderr %q", s.code, s.out.String(), s.diag.String())
	case <-time.After(60 * time.Second):
		r.t.Fatal("serve --managed opened no gate")
	}
	return s
}

// sameFiles reports whether two file maps hold the same names and bytes.
func sameFiles(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || !bytes.Equal(v, w) {
			return false
		}
	}
	return true
}

// TestDevStartRefusesProductionHost is the per-command case: with one
// production marker present, every command line of the usage and help exits 1
// with the mark line and the marker's line and nothing else, never a
// configuration error, and creates nothing.
func TestDevStartRefusesProductionHost(t *testing.T) {
	ownExe(t, devExe(), nil)
	root := t.TempDir()
	seed(t, root, "etc/authority-host", false)
	before := listing(t, root)
	golden, err := os.ReadFile("testdata/usage.golden")
	must(t, err)
	commands := [][]string{{"help"}, {"--help"}}
	for line := range strings.Lines(strings.TrimSuffix(string(golden), "\n")) {
		lines, _ := expandUsage(t, strings.TrimSuffix(line, "\n"))
		for _, units := range lines {
			commands = append(commands, flatten(units))
		}
	}
	want := refusedLine(hostlayout.CodeProductionHost, "etc/authority-host", "present")
	for _, args := range commands {
		if code, out, diag := enter(t, root, args...); code != 1 || out != "" || diag != want {
			t.Errorf("%q: exit %d, out %q, diag %q", args, code, out, diag)
		}
	}
	if len(commands) < 20 {
		t.Errorf("only %d command lines were run", len(commands))
	}
	if after := listing(t, root); !slices.Equal(before, after) {
		t.Errorf("the root changed: %v, was %v", after, before)
	}
}
