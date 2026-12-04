package tests

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	devSeatScript   = "qualification/devlaunch/seat-kit.sh"
	devSeatFixtures = "qualification/devlaunch/seat-kit-self-test"
)

func seatKitRun(t *testing.T, opts devLaunchKitRunOpts, code int, args ...string) string {
	t.Helper()
	if opts.script == "" {
		opts.script = filepath.Join(root(t), devSeatScript)
	}
	out, rc := devLaunchKitRun(t, opts, args...)
	if rc != code {
		t.Fatalf("%v: exit %d, want %d\n%s", args, rc, code, out)
	}
	return out
}

func seatKitRoot(t *testing.T) string {
	t.Helper()
	r := t.TempDir()
	for _, dir := range []string{"/etc/ataniq-devlaunch", "/usr/lib/ataniq-devlaunch"} {
		if err := os.MkdirAll(r+dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(r+"/.devlaunch-seat-kit-sample", nil, 0600); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDevLaunchSeatKit(t *testing.T) {
	devLaunchKitUnprivileged(t)
	stubs, called := devLaunchKitStubs(t, append(slices.Clone(devLaunchKitForbidden), "ataniqd-devlaunch", "ataniq-seat", "journalctl", "systemd-socket-proxyd")...)
	opts := devLaunchKitRunOpts{stubs: stubs}
	defer devLaunchKitNoCalls(t, called, "seat kit")
	if out := seatKitRun(t, opts, 0, "--self-test"); !strings.Contains(out, "all checks passed") {
		t.Fatal(out)
	}
	dry := seatKitRun(t, opts, 0, "--dry")
	r := seatKitRoot(t)
	out := r + "/rendered"
	printed := seatKitRun(t, opts, 0, "--self-test", "write", r, out)
	golden := devSeatFixtures + "/golden/"
	wantSteps := string(devLaunchKitRead(t, golden+"STEPS"))
	checkSteps := func(text, dir, gatePort, end string) {
		t.Helper()
		at := strings.Index(text, "step account ")
		if at < 0 {
			t.Fatal("no account step")
		}
		steps := strings.TrimSuffix(text[at:], end)
		steps = strings.ReplaceAll(steps, "'"+dir+"/", "'OUT/")
		steps = strings.ReplaceAll(steps, "127.0.0.1:"+gatePort, "127.0.0.1:7443")
		if steps != wantSteps {
			t.Errorf("unexpected steps:\n%s", steps)
		}
	}
	checkSteps(dry, "OUT", "PORT", "dry: nothing was written, installed or started\n")
	checkSteps(printed, out, "7443", "write: ok\n")
	fi, err := os.Stat(out)
	if err != nil || fi.Mode().Perm() != 0700 {
		t.Fatalf("OUT: %v, %v", fi, err)
	}
	files, err := os.ReadDir(out)
	if err != nil || len(files) != 5 {
		t.Fatalf("output files: %v, %v", files, err)
	}
	for _, f := range files {
		path := filepath.Join(out, f.Name())
		info, err := f.Info()
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			t.Fatalf("%s: %v, %v", path, info, err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if f.Name() == "STEPS" {
			b = bytes.ReplaceAll(b, []byte(out+"/"), []byte("OUT/"))
		}
		if !bytes.Equal(b, devLaunchKitRead(t, golden+f.Name())) {
			t.Errorf("%s differs from its golden", f.Name())
		}
	}
}

func TestDevLaunchSeatKitRefusals(t *testing.T) {
	r := seatKitRoot(t)
	out := r + "/out"
	listing := t.TempDir()
	markerLiteralListing(t, listing)
	refused := func(code string, args ...string) {
		t.Helper()
		got := seatKitRun(t, devLaunchKitRunOpts{stubs: listing}, 2, args...)
		if !strings.HasPrefix(got, "refused: "+code+" ") {
			t.Fatal(got)
		}
	}
	// Substitute id only. All modes refuse root before looking at a host or OUT.
	stubs := t.TempDir()
	if err := os.WriteFile(stubs+"/id", []byte(testShebang+"echo 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--dry"}, {"--self-test"}, {"--write"}} {
		got := seatKitRun(t, devLaunchKitRunOpts{stubs: stubs}, 2, args...)
		if !strings.HasPrefix(got, "refused: root ") {
			t.Fatal(got)
		}
	}
	refused("sample", "--self-test", "write", "/", out)
	refused("sample", "--self-test", "write", t.TempDir(), out)
	refused("sample", "--self-test", "write", r, t.TempDir()+"/out")
	if err := os.Symlink(root(t), r+"/checkout"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{r, r + "/missing/out", r + "/checkout/new-seat-kit-out", root(t) + "/new-seat-kit-out"} {
		refused("out", "--self-test", "write", r, p)
	}
	// Both kinds of production marker are checked against the sample root.
	if err := os.MkdirAll(r+"/usr/lib/ataniq", 0700); err != nil {
		t.Fatal(err)
	}
	// Even an entry made solely of newlines makes the directory nonempty.
	entry := r + "/usr/lib/ataniq/\n"
	if err := os.WriteFile(entry, nil, 0600); err != nil {
		t.Fatal(err)
	}
	refused("production-host", "--self-test", "write", r, out)
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("absent", r+"/etc/authority-host"); err != nil {
		t.Fatal(err)
	}
	refused("production-host", "--self-test", "write", r, out)
	if err := os.Remove(r + "/etc/authority-host"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r + "/usr/lib/ataniq-devlaunch"); err != nil {
		t.Fatal(err)
	}
	refused("no-dev-libdir", "--self-test", "write", r, out)
	if err := os.Remove(r + "/etc/ataniq-devlaunch"); err != nil {
		t.Fatal(err)
	}
	refused("no-dev-config", "--self-test", "write", r, out)
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("refusal left OUT: %v", err)
	}
}

func TestDevLaunchSeatKitOutputAtMarker(t *testing.T) {
	r := seatKitRoot(t)
	check := func(out string) {
		t.Helper()
		got := seatKitRun(t, devLaunchKitRunOpts{}, 2, "--self-test", "write", r, out)
		if !strings.HasPrefix(got, "refused: out ") {
			t.Fatal(got)
		}
		if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("marker destination %s: %v", out, err)
		}
	}
	check(r + "/etc/authority-host")
	check(r + "/usr/lib/ataniq")
	if err := os.Mkdir(r+"/usr/lib/ataniq", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("usr/lib/ataniq", r+"/alias"); err != nil {
		t.Fatal(err)
	}
	check(r + "/alias/out")
	// The marker's own parent can also have a different physical path.
	if err := os.Mkdir(r+"/etc/ataniq", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../..", r+"/etc/ataniq/launcher"); err != nil {
		t.Fatal(err)
	}
	check(r + "/instances")
	seatKitRun(t, devLaunchKitRunOpts{}, 0, "--self-test", "write", r, r+"/usr/lib/ataniq-other")
}

func TestDevLaunchSeatKitPorts(t *testing.T) {
	// Give a private copy of the renderer different sample arguments. Exercise
	// the same flag parser and write path as --write without a host write.
	tree := t.TempDir()
	script := filepath.Join(tree, devSeatScript)
	argsDir := filepath.Join(tree, devSeatFixtures, "sample")
	if err := os.MkdirAll(argsDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, devLaunchKitRead(t, devSeatScript), 0600); err != nil {
		t.Fatal(err)
	}
	r := seatKitRoot(t)
	out := r + "/out"
	run := func(code int, args ...string) string {
		t.Helper()
		if err := os.WriteFile(argsDir+"/args", []byte(strings.Join(args, "\n")+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return seatKitRun(t, devLaunchKitRunOpts{script: script}, code, "--self-test", "write", r, out)
	}
	for _, bad := range []string{"0", "01", "-1", "65536", "1%u", "80 81", "1;false"} {
		run(2, "--gate-address", "127.0.0.1:"+bad)
		run(2, "--gate-address", "127.0.0.1:1", "--front-port", bad)
	}
	run(2, "--gate-address", "127.0.0.1:1", "--gate-address", "127.0.0.1:2")
	// The same invalid args in the positive fixture are a failed self-test.
	if got := seatKitRun(t, devLaunchKitRunOpts{script: script}, 1, "--self-test"); !strings.Contains(got, "refused: usage") {
		t.Fatalf("invalid positive fixture: %s", got)
	}
	got := run(0, "--front-port", "65535", "--gate-address", "127.0.0.1:1")
	b, err := os.ReadFile(out + "/ataniq-dev-seat-front.socket")
	if err != nil || !bytes.Contains(b, []byte("\nListenStream=65535\n")) || !strings.Contains(got, "port 65535") || !strings.Contains(got, "seat_gate_address 127.0.0.1:1'") {
		t.Fatalf("custom ports: %s\n%s\n%v", b, got, err)
	}
}

func TestDevLaunchSeatKitContracts(t *testing.T) {
	kit := string(devLaunchKitRead(t, devSeatScript))
	for _, deploy := range []string{"deploy.sh", "deploy-root.sh"} {
		script := string(devLaunchKitRead(t, "qualification/devlaunch/"+deploy))
		for _, c := range []string{"K_SEAT_EXE", "K_SEAT_UNIT"} {
			line := regexp.MustCompile("(?m)^" + c + "=[^ ]+ # kit$").FindString(script)
			if line == "" || !strings.Contains(kit, "\n"+line+"\n") {
				t.Errorf("%s differs from %s", c, deploy)
			}
		}
		if deploy == "deploy-root.sh" && (!slices.Equal(devLaunchKitBlock(kit, "L_MARKERS"), devLaunchKitBlock(script, "L_MARKERS")) || devLaunchKitFunc(kit, "marker_hit") != devLaunchKitFunc(script, "marker_hit")) {
			t.Error("production marker check differs from deploy-root.sh")
		}
	}
	forbidden := regexp.MustCompile("(^|[\\s;|&(\"'$])(" + strings.Join(devLaunchKitForbidden, "|") + ")([\\s;|&)\"']|$)")
	for _, line := range devLaunchKitCode(kit) {
		if forbidden.MatchString(line) || strings.Contains(line, "$L_LIB/") && !strings.HasPrefix(line, "ExecStart=") {
			t.Errorf("outside step text: %s", line)
		}
	}
	goldenDir := devSeatFixtures + "/golden/"
	unit := string(devLaunchKitRead(t, goldenDir+"ataniq-dev-seat.service"))
	production := string(devLaunchKitRead(t, "deploy/authority-host/seat/etc/systemd/system/ataniq-seat.service"))
	_, hardening, ok := strings.Cut(production, "\n# Hardening.\n")
	if !ok || !strings.HasSuffix(unit, "\n"+hardening) {
		t.Fatal("seat hardening differs from the installed release unit")
	}
	files, err := os.ReadDir(filepath.Join(root(t), goldenDir))
	if err != nil {
		t.Fatal(err)
	}
	origin := regexp.MustCompile(`https?://[^/'"\s]+`)
	v4 := regexp.MustCompile(`\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b`)
	for _, file := range files {
		data := string(devLaunchKitRead(t, goldenDir+file.Name()))
		for _, host := range origin.FindAllString(data, -1) {
			if host != "https://NAME" && host != "http://127.0.0.1" {
				t.Errorf("%s holds a host name", file.Name())
			}
		}
		for _, ip := range v4.FindAllString(data, -1) {
			if ip != "127.0.0.1" {
				t.Errorf("%s holds a non-loopback address", file.Name())
			}
		}
	}
}
