package switcher

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// seatUnitFile is the seat's unit as the repository ships it, so that the
// tests below are those of the 0015-style unit: it takes its gate from
// $SEAT_GATE_ARGS and its notifier from $SEAT_NOTIFY_ARGS.
const seatUnitFile = "../../../deploy/authority-host/seat/etc/systemd/system/ataniq-seat.service"

const seatEnvPath = "etc/authority-host/seat/seat.env"

// oldSeatEnv is the seat.env of a host set up before the unit took
// SEAT_GATE_ARGS (a 0013-style one): the single address of SEAT_GATE.
const oldSeatEnv = "SEAT_GATE=203.0.113.20:7443\nSEAT_NOTIFY_ARGS=\n"

// newSeatEnv is the same file after the owner's one added line.
const newSeatEnv = oldSeatEnv + "SEAT_GATE_ARGS=--gate 203.0.113.20:7443 --gate-pin-file /etc/authority-host/seat/gate.pin\n"

// seatRelease writes release id with the shipped seat unit into the root of e.
func seatRelease(t *testing.T, e *env, id string) string {
	t.Helper()
	unit, err := os.ReadFile(seatUnitFile)
	if err != nil {
		t.Fatal(err)
	}
	dir := e.release(id, "s")
	e.write(filepath.Join(dir, "etc/systemd/system/ataniq-seat.service"), string(unit), 0o644)
	e.sums(dir)
	return dir
}

// TestSeatUnitEnvRefusedBeforeAnythingStops is the failure of the day: the
// host's seat.env holds the old SEAT_GATE only, and the new release's unit
// takes SEAT_GATE_ARGS. The switch must refuse at step 1, with nothing run,
// stopped or moved, and pass once the owner adds the line.
func TestSeatUnitEnvRefusedBeforeAnythingStops(t *testing.T) {
	e := newEnv(t)
	e.release(rel1, "s")
	if code := e.switchTo(rel1); code != ExitOK {
		t.Fatalf("first switch: exit %d", code)
	}
	seatRelease(t, e, rel2)
	e.write(filepath.Join(e.root, seatEnvPath), oldSeatEnv, 0o600)
	e.runner.reset()

	if code := e.switchTo(rel2); code != ExitFailed {
		t.Fatalf("switch with the old seat.env: exit %d, want %d", code, ExitFailed)
	}
	for _, want := range []string{
		"step 1/9 verify: FAILED: " + CodeUnitEnv,
		"ataniq-seat.service",
		"$SEAT_GATE_ARGS",
		"/etc/authority-host/seat/seat.env",
		"nothing was stopped or changed",
	} {
		if !strings.Contains(e.last, want) {
			t.Errorf("output lacks %q:\n%s", want, e.last)
		}
	}
	if strings.Contains(e.last, "SEAT_NOTIFY_ARGS") {
		t.Errorf("the optional SEAT_NOTIFY_ARGS, defined but empty, was named:\n%s", e.last)
	}
	if strings.Contains(e.last, "203.0.113.20") {
		t.Errorf("a value of the file was printed:\n%s", e.last)
	}
	if len(e.runner.calls) != 0 {
		t.Errorf("the refusal ran commands, among them a stop: %v", e.runner.calls)
	}
	e.unchanged("releases/"+rel1, "verify")
	if rec := e.record(); rec.Error != CodeUnitEnv {
		t.Errorf("recorded error %q, want %q", rec.Error, CodeUnitEnv)
	}
	if _, err := os.Lstat(filepath.Join(e.root, StateDir, InhibitFile)); err == nil {
		t.Errorf("the refusal left the decision inhibit")
	}

	// The owner adds the line; the same release switches.
	e.write(filepath.Join(e.root, seatEnvPath), newSeatEnv, 0o600)
	e.runner.reset()
	if code := e.switchTo(rel2); code != ExitOK {
		t.Fatalf("switch with SEAT_GATE_ARGS added: exit %d\n%s", code, e.last)
	}
	if !strings.Contains(e.last, "unit environment: 1 variable(s)") {
		t.Errorf("no word of the check in the output:\n%s", e.last)
	}
	if got := e.link("current"); got != "releases/"+rel2 {
		t.Errorf("current -> %q", got)
	}
}

// TestSeatUnitEnvAbsentFile: with no seat.env at all the variable is not set
// either, and the message names the missing file.
func TestSeatUnitEnvAbsentFile(t *testing.T) {
	e := newEnv(t)
	seatRelease(t, e, rel1)
	if code := e.switchTo(rel1); code != ExitFailed {
		t.Fatalf("exit %d, want %d", code, ExitFailed)
	}
	for _, want := range []string{CodeUnitEnv, "$SEAT_GATE_ARGS", "does not exist", "/etc/authority-host/seat/seat.env"} {
		if !strings.Contains(e.last, want) {
			t.Errorf("output lacks %q:\n%s", want, e.last)
		}
	}
	if e.link("current") != "" {
		t.Errorf("current moved: %q", e.link("current"))
	}
}

// TestUnitEnvDryRunRefuses: a dry run refuses as a real one does, and changes
// nothing.
func TestUnitEnvDryRunRefuses(t *testing.T) {
	e := newEnv(t)
	seatRelease(t, e, rel1)
	e.write(filepath.Join(e.root, seatEnvPath), oldSeatEnv, 0o600)
	before := digest(t, e.root)
	code := e.switcher(func(c *Config) { c.Dry = true }).Switch(context.Background(), rel1)
	out := e.out.String()
	if code != ExitFailed || !strings.Contains(out, CodeUnitEnv) || !strings.Contains(out, "dry run") {
		t.Fatalf("dry run: exit %d\n%s", code, out)
	}
	if digest(t, e.root) != before || len(e.runner.calls) != 0 {
		t.Errorf("the dry run changed the tree or ran commands")
	}
}

// TestUnitEnvRefusedImportIsNotKept: a release refused with --from is not
// imported, so the same command runs again once the host is fixed.
func TestUnitEnvRefusedImportIsNotKept(t *testing.T) {
	e := newEnv(t)
	unit, err := os.ReadFile(seatUnitFile)
	if err != nil {
		t.Fatal(err)
	}
	in := e.incoming(rel1, "s")
	e.write(filepath.Join(in, "etc/systemd/system/ataniq-seat.service"), string(unit), 0o644)
	e.sums(in)
	e.write(filepath.Join(e.root, seatEnvPath), oldSeatEnv, 0o600)
	if code := e.switchTo(rel1, from(in)); code != ExitFailed || !strings.Contains(e.last, CodeUnitEnv) {
		t.Fatalf("exit %d\n%s", code, e.last)
	}
	if _, err := os.Lstat(e.relDir(rel1)); err == nil {
		t.Errorf("the refused release was imported")
	}
	e.write(filepath.Join(e.root, seatEnvPath), newSeatEnv, 0o600)
	if code := e.switchTo(rel1, from(in)); code != ExitOK {
		t.Fatalf("the same command after the fix: exit %d\n%s", code, e.last)
	}
}

// TestUnitEnvRollbackWarns: going back to a release whose unit asks for a
// variable the host no longer sets prints a warning and goes on; a rollback
// is never refused for it.
func TestUnitEnvRollbackWarns(t *testing.T) {
	e := newEnv(t)
	seatRelease(t, e, rel1)
	e.write(filepath.Join(e.root, seatEnvPath), newSeatEnv, 0o600)
	if code := e.switchTo(rel1); code != ExitOK {
		t.Fatalf("switch 1: exit %d\n%s", code, e.last)
	}
	e.release(rel2, "s")
	if code := e.switchTo(rel2); code != ExitOK {
		t.Fatalf("switch 2: exit %d\n%s", code, e.last)
	}
	e.write(filepath.Join(e.root, seatEnvPath), oldSeatEnv, 0o600)
	if code := e.rollBack("previous"); code != ExitOK {
		t.Fatalf("rollback: exit %d\n%s", code, e.last)
	}
	if !strings.Contains(e.last, "unit environment: WARNING") || !strings.Contains(e.last, "$SEAT_GATE_ARGS") {
		t.Errorf("no warning in the rollback output:\n%s", e.last)
	}
}

// problemsOf reads the unit text unit, with the host files given by path
// below the root, and returns what the check finds.
func problemsOf(t *testing.T, unit string, host map[string]string, release map[string]string) (problems, notes []string, checked int) {
	t.Helper()
	problems, notes, checked, err := problemsWith(t, "app.service", unit, host, nil, release)
	if err != nil {
		t.Fatal(err)
	}
	return problems, notes, checked
}

// problemsWith is problemsOf with the symbolic links of the host too (each
// path below the root and the target it holds, as written), and with the
// error of the check returned.
func problemsWith(t *testing.T, name, unit string, host, links, release map[string]string) (problems, notes []string, checked int, err error) {
	t.Helper()
	e := newEnv(t)
	dir := e.release(rel1, "s")
	e.write(filepath.Join(dir, "etc/systemd/system", name), unit, 0o644)
	for p, text := range release {
		e.write(filepath.Join(dir, p), text, 0o644)
	}
	e.sums(dir)
	for p, text := range host {
		e.write(filepath.Join(e.root, p), text, 0o600)
	}
	for p, target := range links {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(e.root, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(e.root, p)); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	id, _ := ParseID(rel1)
	rel, err := newRelease(id, root, dir, dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return e.switcher().unitEnvProblems(rel)
}

func TestUnitEnvSources(t *testing.T) {
	const head = "[Service]\n"
	for _, tc := range []struct {
		name string
		unit string
		// unitName: the file name of the unit, app.service when empty.
		unitName string
		host     map[string]string
		links    map[string]string // host symbolic links: path below the root -> target
		release  map[string]string
		// wantErr: a string the refusal of the check holds, with no problems.
		wantErr string
		// bad: strings each problem line must hold, one problem per entry.
		bad     [][]string
		notes   int
		checked int
	}{
		{name: "no reference", unit: head + "ExecStart=/bin/app --flag\n"},
		{name: "braces and plain", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app ${A} $B\n",
			host: map[string]string{"etc/app.env": "A=1\nB=two\n"}, checked: 2},
		{name: "plain missing", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app ${A} $B\n",
			host: map[string]string{"etc/app.env": "A=1\n"}, checked: 2,
			bad: [][]string{{"unit app.service", "$B", "/etc/app.env"}}},
		{name: "Environment line", unit: head + "Environment=A=1 \"B=two words\"\nExecStart=/bin/app $A $B\n", checked: 2},
		{name: "PassEnvironment", unit: head + "PassEnvironment=A\nExecStart=/bin/app $A\n", checked: 1},
		{name: "systemd's own", unit: head + "ExecStart=/bin/app $MAINPID $HOME\nExecReload=/bin/kill -HUP $MAINPID\n"},
		// What systemd expands (envRefs): $NAME only as a whole word, ${NAME}
		// anywhere, nothing after the ":" prefix, nothing inside a shell's word.
		{name: "braceless inside a word is not counted", unit: head + "ExecStart=/bin/app --opt=$A\n"},
		{name: "braces inside a word are counted", unit: head + "ExecStart=/bin/app --opt=${A}\n", checked: 1,
			bad: [][]string{{"$A"}}},
		{name: "a shell's word is not counted", unit: head + "ExecStart=/bin/sh -c 'exec /bin/app $A ${B:-x}'\n"},
		{name: "colon prefix expands nothing", unit: head + "ExecStart=:/bin/app $A ${B}\n"},
		{name: "colon among other prefixes expands nothing", unit: head + "ExecStart=-:/bin/app $A\n"},
		{name: "other prefixes still expand", unit: head + "ExecStart=-@/bin/app app $A\n", checked: 1,
			bad: [][]string{{"$A"}}},
		{name: "a quoted whole word is counted", unit: head + "ExecStart=/bin/app \"$A\"\n", checked: 1,
			bad: [][]string{{"$A"}}},
		{name: "a word that is not only a name is not counted", unit: head + "ExecStart=/bin/app $A,x $B${C}\n"},
		{name: "literal dollar", unit: head + "ExecStart=/bin/sh -c 'echo $$HOME $${X}'\n"},
		{name: "required empty is refused", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env": "A=\n"}, checked: 1,
			bad: [][]string{{"$A", "/etc/app.env", "empty"}}},
		{name: "required quoted empty is refused", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env": "A=\"\"\n"}, checked: 1,
			bad: [][]string{{"$A", "empty"}}},
		{name: "optional empty is accepted", unit: "# " + OptionalEnvComment + " OPT\n" + head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $OPT\n",
			host: map[string]string{"etc/app.env": "OPT=\n"}},
		{name: "optional absent is accepted", unit: "# " + OptionalEnvComment + " OPT OTHER\n" + head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $OPT $OTHER\n",
			host: map[string]string{"etc/app.env": "X=1\n"}},
		{name: "later file overrides an empty value", unit: head + "EnvironmentFile=/etc/a.env\nEnvironmentFile=/etc/b.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/a.env": "A=\n", "etc/b.env": "A=1\n"}, checked: 1},
		{name: "later file empties a value", unit: head + "EnvironmentFile=/etc/a.env\nEnvironmentFile=/etc/b.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/a.env": "A=1\n", "etc/b.env": "A=\n"}, checked: 1,
			bad: [][]string{{"$A", "/etc/b.env", "empty"}}},
		{name: "comments, quotes and continuations", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A $B\n",
			host:    map[string]string{"etc/app.env": "# A=1\n; A=2\nA='x y'\nB=\"one \\\ntwo\"\n"},
			checked: 2},
		// A quote opens only at the start of a value (B6).
		{name: "an apostrophe inside a value is a plain byte", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env": "NOTE=owner's host\nA=1\n"}, checked: 1},
		{name: "a double quote inside a value is a plain byte", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A $B\n",
			host: map[string]string{"etc/app.env": "B=say \"hi\nA=1\n"}, checked: 2},
		{name: "a quote after a closing quote opens again", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A $B\n",
			host: map[string]string{"etc/app.env": "A=\"one\" 'two\nthree'\nB=1\n"}, checked: 2},
		{name: "a quote after a value does not open", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env": "X=a 'b\nA=1\n"}, checked: 1},
		{name: "blanks before a quote", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A $B\n",
			host: map[string]string{"etc/app.env": "A= 'x\ny'\nB=1\n"}, checked: 2},
		{name: "a quoted empty value stays empty after blanks", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env": "A= \"\"\n"}, checked: 1,
			bad: [][]string{{"$A", "empty"}}},
		{name: "an escaped quote is a plain byte", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env": "X=\\'a\nA=1\n"}, checked: 1},
		{name: "optional file missing", unit: head + "EnvironmentFile=-/etc/app.env\nExecStart=/bin/app $A\n", checked: 1,
			bad: [][]string{{"$A", "unit app.service"}}},
		{name: "optional file missing, variable from Environment", unit: head + "Environment=A=1\nEnvironmentFile=-/etc/app.env\nExecStart=/bin/app $A\n", checked: 1},
		{name: "required file missing is named", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n", checked: 1,
			bad: [][]string{{"$A", "does not exist", "/etc/app.env"}}},
		{name: "a file overrides Environment", unit: head + "Environment=A=1\nEnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env": "A=\n"}, checked: 1,
			bad: [][]string{{"$A", "empty"}}},
		{name: "empty EnvironmentFile resets", unit: head + "EnvironmentFile=/etc/app.env\nEnvironmentFile=\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env": "A=1\n"}, checked: 1,
			bad: [][]string{{"$A"}}},
		{name: "glob", unit: head + "EnvironmentFile=/etc/app.d/*.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.d/10.env": "A=1\n", "etc/app.d/skip.txt": "B=1\n"}, checked: 1},
		{name: "glob matching nothing", unit: head + "EnvironmentFile=/etc/app.d/*.env\nExecStart=/bin/app $A\n", checked: 1,
			bad: [][]string{{"$A", "/etc/app.d/*.env"}}},
		// An optional file sets nothing whatever fails (B5), and a glob may
		// stand in any component.
		{name: "optional file that is a folder", unit: head + "Environment=A=1\nEnvironmentFile=-/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env/x": "A=2\n"}, checked: 1},
		{name: "optional folder, variable from nowhere is named", unit: head + "EnvironmentFile=-/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env/x": "A=2\n"}, checked: 1,
			bad: [][]string{{"$A", "/etc/app.env", "cannot be read"}}},
		{name: "optional relative path", unit: head + "Environment=A=1\nEnvironmentFile=-app.env\nExecStart=/bin/app $A\n", checked: 1},
		{name: "optional file that cannot be read", unit: head + "Environment=A=1\nEnvironmentFile=-/etc/app.env\nExecStart=/bin/app $A\n",
			links: map[string]string{"etc/app.env": "../../outside.env"}, checked: 1},
		{name: "optional file that is a loop", unit: head + "Environment=A=1\nEnvironmentFile=-/etc/app.env\nExecStart=/bin/app $A\n",
			links: map[string]string{"etc/app.env": "app.env"}, checked: 1},
		{name: "optional file below a file", unit: head + "Environment=A=1\nEnvironmentFile=-/etc/app.env/x.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env": "A=2\n"}, checked: 1},
		{name: "required folder is refused", unit: head + "Environment=A=1\nEnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env/x": "A=2\n"}, wantErr: "is a folder"},
		{name: "required relative path is refused", unit: head + "Environment=A=1\nEnvironmentFile=app.env\nExecStart=/bin/app $A\n",
			wantErr: "not an absolute path"},
		{name: "glob in a folder component", unit: head + "EnvironmentFile=/etc/app*/x.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app1/x.env": "A=1\n", "etc/app2/y.env": "B=1\n", "etc/other/x.env": "C=1\n"}, checked: 1},
		{name: "glob in a folder component, second file overrides", unit: head + "EnvironmentFile=/etc/app*/x.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app1/x.env": "A=1\n", "etc/app2/x.env": "A=\n"}, checked: 1,
			bad: [][]string{{"$A", "/etc/app2/x.env", "empty"}}},
		{name: "glob in two components", unit: head + "EnvironmentFile=/etc/a?/*.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/a1/one.env": "X=1\n", "etc/a2/two.env": "A=1\n", "etc/bb/three.env": "A=2\n"}, checked: 1},
		{name: "glob in a folder component matching nothing", unit: head + "EnvironmentFile=/etc/app*/x.env\nExecStart=/bin/app $A\n", checked: 1,
			bad: [][]string{{"$A", "/etc/app*/x.env"}}},
		{name: "glob skips folders and hidden names", unit: head + "EnvironmentFile=/etc/app.d/*\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.d/.hidden": "A=1\n", "etc/app.d/sub/x.env": "A=1\n"}, checked: 1,
			bad: [][]string{{"$A", "/etc/app.d/*"}}},
		{name: "glob through a folder link", unit: head + "EnvironmentFile=/etc/app*/x.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"srv/real/x.env": "A=1\n"}, links: map[string]string{"etc/app1": "/srv/real"}, checked: 1},
		{name: "specifier cannot be resolved", unit: head + "EnvironmentFile=%h/app.env\nExecStart=/bin/app $A\n", checked: 1, notes: 1},
		{name: "percent percent resolves", unit: head + "EnvironmentFile=/etc/100%%/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/100%/app.env": "A=1\n"}, checked: 1},
		{name: "every Exec key", unit: head + "ExecStartPre=/bin/p $P\nExecStart=/bin/app\nExecStartPost=/bin/q $Q\nExecStop=/bin/s $S\nExecReload=/bin/r $R\n", checked: 4,
			bad: [][]string{{"ExecStartPre", "$P"}, {"ExecStartPost", "$Q"}, {"ExecReload", "$R"}, {"ExecStop", "$S"}}},
		{name: "only the Service section", unit: "[Unit]\nDescription=$A\n[Service]\nExecStart=/bin/app\n[Install]\nExecStart=$B\n"},
		{name: "empty Exec line resets", unit: head + "ExecStart=/bin/app $A\nExecStart=\nExecStart=/bin/app\n"},
		{name: "continued Exec line", unit: head + "Environment=A=1\nExecStart=/bin/app \\\n  $A \\\n  $B\n", checked: 2,
			bad: [][]string{{"$B"}}},
		{name: "release drop-in", unit: head + "ExecStart=/bin/app $A\n",
			release: map[string]string{"etc/systemd/system/app.service.d/a.conf": "[Service]\nEnvironment=A=1\n"}, checked: 1},
		{name: "host drop-in", unit: head + "ExecStart=/bin/app $A\n",
			host: map[string]string{"etc/systemd/system/app.service.d/gate.conf": "[Service]\nEnvironment=A=1\n"}, checked: 1},
		// The drop-in folders systemd reads (hostDropinDirs).
		{name: "drop-in of /run", unit: head + "ExecStart=/bin/app $A\n",
			host: map[string]string{"run/systemd/system/app.service.d/env.conf": "[Service]\nEnvironment=A=1\n"}, checked: 1},
		{name: "drop-in of /usr/lib", unit: head + "ExecStart=/bin/app $A\n",
			host: map[string]string{"usr/lib/systemd/system/app.service.d/env.conf": "[Service]\nEnvironment=A=1\n"}, checked: 1},
		{name: "type-wide drop-in", unit: head + "ExecStart=/bin/app $A\n",
			host: map[string]string{"etc/systemd/system/service.d/env.conf": "[Service]\nEnvironment=A=1\n"}, checked: 1},
		{name: "prefix drop-in", unit: head + "ExecStart=/bin/app $A\n", unitName: "ataniq-seat.service",
			host: map[string]string{"etc/systemd/system/ataniq-.service.d/env.conf": "[Service]\nEnvironment=A=1\n"}, checked: 1},
		{name: "longer and shorter prefix drop-ins", unit: head + "ExecStart=/bin/app $A $B\n", unitName: "a-b-c.service",
			host: map[string]string{
				"etc/systemd/system/a-b-.service.d/env.conf": "[Service]\nEnvironment=A=1\n",
				"etc/systemd/system/a-.service.d/env.conf":   "[Service]\nEnvironment=B=1\n"}, checked: 2,
			bad: [][]string{{"$B"}}}, // the same name in a later folder is hidden
		{name: "a prefix drop-in of another unit is not read", unit: head + "ExecStart=/bin/app $A\n", unitName: "ataniq-seat.service",
			host: map[string]string{"etc/systemd/system/other-.service.d/env.conf": "[Service]\nEnvironment=A=1\n"}, checked: 1,
			bad: [][]string{{"$A"}}},
		{name: "an earlier folder hides a later one of the same name", unit: head + "ExecStart=/bin/app $A\n",
			host: map[string]string{
				"etc/systemd/system/app.service.d/env.conf":     "[Service]\nEnvironment=B=1\n",
				"usr/lib/systemd/system/app.service.d/env.conf": "[Service]\nEnvironment=A=1\n"}, checked: 1,
			bad: [][]string{{"$A"}}},
		{name: "drop-ins of two folders under different names", unit: head + "ExecStart=/bin/app $A $B\n",
			host: map[string]string{
				"etc/systemd/system/app.service.d/10.conf":     "[Service]\nEnvironment=B=1\n",
				"usr/lib/systemd/system/app.service.d/20.conf": "[Service]\nEnvironment=A=1\n"}, checked: 2},
		{name: "the manager's environment is named when it is not read", unit: head + "ExecStart=/bin/app $A\n",
			host: map[string]string{"etc/systemd/system.conf.d/env.conf": "[Manager]\nDefaultEnvironment=A=1\n"}, checked: 1,
			bad: [][]string{{"$A", "DefaultEnvironment=", "set-environment", "not read"}}},
		{name: "host drop-in with an environment file", unit: head + "ExecStart=/bin/app $A\n",
			host: map[string]string{"etc/systemd/system/app.service.d/env.conf": "[Service]\nEnvironmentFile=/etc/x.env\n", "etc/x.env": "A=1\n"}, checked: 1},
		{name: "empty Environment keeps the PassEnvironment names", unit: head + "PassEnvironment=A\nExecStart=/bin/app $A $B\n",
			host: map[string]string{"etc/systemd/system/app.service.d/r.conf": "[Service]\nEnvironment=\nEnvironment=B=1\n"}, checked: 2},
		{name: "empty PassEnvironment resets its list only", unit: head + "PassEnvironment=A\nEnvironment=B=1\nPassEnvironment=\nExecStart=/bin/app $A $B\n", checked: 2,
			bad: [][]string{{"$A"}}},
		{name: "PassEnvironment after an empty one", unit: head + "PassEnvironment=A\nPassEnvironment=\nPassEnvironment=B\nExecStart=/bin/app $A $B\n", checked: 2,
			bad: [][]string{{"$A"}}},
		{name: "a file overrides PassEnvironment", unit: head + "PassEnvironment=A\nEnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env": "A=\n"}, checked: 1,
			bad: [][]string{{"$A", "empty"}}},
		{name: "host drop-in resets Environment", unit: head + "Environment=A=1\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/systemd/system/app.service.d/r.conf": "[Service]\nEnvironment=\n"}, checked: 1,
			bad: [][]string{{"$A"}}},
		// Links as systemd follows them (hostpath.go): an absolute target
		// starts again at the root.
		{name: "absolute link to an environment file", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"srv/real.env": "A=1\n"}, links: map[string]string{"etc/app.env": "/srv/real.env"}, checked: 1},
		{name: "absolute link in a folder of the path", unit: head + "EnvironmentFile=/etc/app.d/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"srv/app.d/app.env": "A=1\n"}, links: map[string]string{"etc/app.d": "/srv/app.d"}, checked: 1},
		{name: "relative link and a chain of links", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host:  map[string]string{"srv/real.env": "A=1\n"},
			links: map[string]string{"etc/app.env": "step.env", "etc/step.env": "../srv/real.env"}, checked: 1},
		{name: "link to an environment file that lacks the variable", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"srv/real.env": "B=1\n"}, links: map[string]string{"etc/app.env": "/srv/real.env"}, checked: 1,
			bad: [][]string{{"$A", "/etc/app.env", "no A line"}}},
		{name: "absolute link in a glob", unit: head + "EnvironmentFile=/etc/app.d/*.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"srv/real.env": "A=1\n"}, links: map[string]string{"etc/app.d/10.env": "/srv/real.env"}, checked: 1},
		{name: "environment file linked to /dev/null sets nothing", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			links: map[string]string{"etc/app.env": "/dev/null"}, checked: 1,
			bad: [][]string{{"$A", "/etc/app.env", "no A line"}}},
		{name: "link that leaves the root is refused", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			links: map[string]string{"etc/app.env": "../../outside.env"}, wantErr: "leads out of the root"},
		{name: "link loop is refused", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			links: map[string]string{"etc/app.env": "app.env"}, wantErr: "too many levels"},
		{name: "masked host drop-in sets nothing", unit: head + "ExecStart=/bin/app $A\n",
			links: map[string]string{"etc/systemd/system/app.service.d/vendor.conf": "/dev/null"}, checked: 1,
			bad: [][]string{{"$A"}}},
		{name: "masked host drop-in by a relative link", unit: head + "ExecStart=/bin/app $A\n",
			links: map[string]string{"etc/systemd/system/app.service.d/vendor.conf": "../../../../dev/null"}, checked: 1,
			bad: [][]string{{"$A"}}},
		{name: "masked host drop-in hides the release's of the same name", unit: head + "ExecStart=/bin/app $A\n",
			release: map[string]string{"etc/systemd/system/app.service.d/a.conf": "[Service]\nEnvironment=A=1\n"},
			links:   map[string]string{"etc/systemd/system/app.service.d/a.conf": "/dev/null"}, checked: 1,
			bad: [][]string{{"$A"}}},
		{name: "masked drop-in leaves the others", unit: head + "ExecStart=/bin/app $A\n",
			host:  map[string]string{"etc/systemd/system/app.service.d/b.conf": "[Service]\nEnvironment=A=1\n"},
			links: map[string]string{"etc/systemd/system/app.service.d/a.conf": "/dev/null"}, checked: 1},
		{name: "drop-in folder is a link", unit: head + "ExecStart=/bin/app $A\n",
			host:  map[string]string{"srv/dropins/gate.conf": "[Service]\nEnvironment=A=1\n"},
			links: map[string]string{"etc/systemd/system/app.service.d": "/srv/dropins"}, checked: 1},
		{name: "drop-in linked to a file", unit: head + "ExecStart=/bin/app $A\n",
			host:  map[string]string{"srv/gate.conf": "[Service]\nEnvironment=A=1\n"},
			links: map[string]string{"etc/systemd/system/app.service.d/gate.conf": "/srv/gate.conf"}, checked: 1},
		{name: "drop-in link that leaves the root is refused", unit: head + "ExecStart=/bin/app $A\n",
			links: map[string]string{"etc/systemd/system/app.service.d/gate.conf": "../../../../../outside.conf"}, wantErr: "leads out of the root"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problems, notes, checked, err := problemsWith(t, orDefault(tc.unitName, "app.service"), tc.unit, tc.host, tc.links, tc.release)
			t.Logf("problems %q notes %q err %v", problems, notes, err)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), CodeUnitEnv) || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %v, want %s with %q", err, CodeUnitEnv, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(problems) != len(tc.bad) {
				t.Fatalf("%d problems, want %d: %q", len(problems), len(tc.bad), problems)
			}
			for i, want := range tc.bad {
				for _, w := range want {
					if !strings.Contains(problems[i], w) {
						t.Errorf("problem %d lacks %q: %s", i, w, problems[i])
					}
				}
			}
			if len(notes) != tc.notes {
				t.Errorf("%d notes, want %d: %q", len(notes), tc.notes, notes)
			}
			if checked != tc.checked {
				t.Errorf("%d variables checked, want %d", checked, tc.checked)
			}
		})
	}
}

// TestUnitEnvDanglingDropin: a drop-in link of the host to nothing is passed
// over when the unit's text is the same whichever way systemd reads it, and
// refused, with both files named, when it is not. No other drop-in that
// cannot be read is passed over.
func TestUnitEnvDanglingDropin(t *testing.T) {
	const (
		unit  = "[Service]\nExecStart=/bin/app $A\n"
		setsA = "[Service]\nEnvironment=A=1\n"
		etc   = "etc/systemd/system/app.service.d/"
		run   = "run/systemd/system/app.service.d/"
		lib   = "usr/lib/systemd/system/app.service.d/"
	)
	both := func(link, other string) []string {
		return []string{"unit app.service", link, other, "does not exist", "remove the link or restore its target"}
	}
	inBase := []string{"unit app.service", "/" + etc + "z.conf", "cannot be read", "through /" + BaseDir, "remove the link", "after the switch"}
	for _, tc := range []struct {
		name                 string
		host, links, release map[string]string
		// wantErr: strings the refusal holds. Without it the link is passed
		// over, and unset says whether $A is then found unset.
		wantErr []string
		unset   bool
	}{
		{name: "absolute, alone", links: map[string]string{etc + "z.conf": "/srv/gone.conf"},
			host: map[string]string{etc + "a.conf": setsA}},
		{name: "relative, alone", links: map[string]string{etc + "z.conf": "../gone.conf"},
			host: map[string]string{etc + "a.conf": setsA}},
		{name: "a link to a link to nothing", links: map[string]string{etc + "z.conf": "/srv/step.conf", "srv/step.conf": "gone.conf"},
			host: map[string]string{etc + "a.conf": setsA}},
		{name: "it gives no variable", links: map[string]string{etc + "z.conf": "/srv/gone.conf"}, unset: true},
		{name: "the release's drop-in of another name counts", links: map[string]string{etc + "z.conf": "/srv/gone.conf"},
			release: map[string]string{etc + "a.conf": setsA}},

		{name: "the same name with text later on the host", links: map[string]string{etc + "z.conf": "/srv/gone.conf"},
			host: map[string]string{lib + "z.conf": setsA}, wantErr: both("/"+etc+"z.conf", "/"+lib+"z.conf")},
		{name: "the first link and the first text are named", links: map[string]string{etc + "z.conf": "/srv/gone.conf", run + "z.conf": "/srv/gone.conf"},
			host: map[string]string{lib + "z.conf": setsA}, wantErr: both("/"+etc+"z.conf", "/"+lib+"z.conf")},
		{name: "of two such names the first in order is reported", links: map[string]string{etc + "z.conf": "/srv/gone.conf", etc + "b.conf": "/srv/gone.conf"},
			host: map[string]string{lib + "z.conf": setsA, lib + "b.conf": setsA}, wantErr: both("/"+etc+"b.conf", "/"+lib+"b.conf")},
		{name: "the same name with text in the release", links: map[string]string{lib + "z.conf": "/srv/gone.conf"},
			release: map[string]string{etc + "z.conf": setsA}, wantErr: both("/"+lib+"z.conf", etc+"z.conf of the release")},

		{name: "the same name empty later on the host", links: map[string]string{etc + "z.conf": "/srv/gone.conf"},
			host: map[string]string{lib + "z.conf": "", etc + "a.conf": setsA}},
		{name: "the same name empty in the release", links: map[string]string{etc + "z.conf": "/srv/gone.conf"},
			host: map[string]string{etc + "a.conf": setsA}, release: map[string]string{etc + "z.conf": ""}},
		{name: "the same name masked later on the host", links: map[string]string{etc + "z.conf": "/srv/gone.conf", lib + "z.conf": "/dev/null"},
			host: map[string]string{etc + "a.conf": setsA}},
		{name: "masked later on the host, with text in the release", links: map[string]string{etc + "z.conf": "/srv/gone.conf", lib + "z.conf": "/dev/null"},
			release: map[string]string{etc + "z.conf": setsA}, unset: true},
		{name: "a file of an earlier folder hides the link", links: map[string]string{lib + "z.conf": "/srv/gone.conf"},
			host: map[string]string{etc + "z.conf": setsA}},

		{name: "a loop", links: map[string]string{etc + "z.conf": "z.conf"}, wantErr: []string{"cannot be read", "too many levels"}},
		{name: "a target below a file", links: map[string]string{etc + "z.conf": "/srv/file/x.conf"},
			host: map[string]string{"srv/file": "x\n"}, wantErr: []string{"cannot be read", "not a directory"}},
		{name: "a target that is a folder", links: map[string]string{etc + "z.conf": "/srv/dir"},
			host: map[string]string{"srv/dir/x.conf": setsA}, wantErr: []string{"cannot be read", "not a regular file"}},
		{name: "a climb above the root", links: map[string]string{etc + "z.conf": "../../../../../gone.conf"},
			wantErr: []string{"cannot be read", "leads out of the root"}},

		// The root of these cases is that of a first switch: it has neither
		// current nor previous.
		{name: "through current before the first switch", links: map[string]string{etc + "z.conf": "/" + BaseDir + "/current/etc/systemd/extra.conf"},
			wantErr: inBase},
		{name: "through previous before the first switch", links: map[string]string{etc + "z.conf": "/" + BaseDir + "/previous/etc/systemd/extra.conf"},
			wantErr: inBase},
		{name: "beside current", links: map[string]string{etc + "z.conf": "/" + BaseDir + "/other/x.conf"}, wantErr: inBase},
		{name: "a name that begins as current does", links: map[string]string{etc + "z.conf": "/" + BaseDir + "/current.old/x.conf"}, wantErr: inBase},
		{name: "through a link of the base folder to a missing place elsewhere",
			links: map[string]string{etc + "z.conf": "/" + BaseDir + "/current/x.conf", BaseDir + "/current": "/srv/gone"}, wantErr: inBase},

		{name: "elsewhere in the parent of the base folder", links: map[string]string{etc + "z.conf": "/opt/other/x.conf"},
			host: map[string]string{etc + "a.conf": setsA}},
		{name: "elsewhere in /etc", links: map[string]string{etc + "z.conf": "/etc/nowhere.conf"},
			host: map[string]string{etc + "a.conf": setsA}},
		{name: "a folder whose name begins as the base folder's does", links: map[string]string{etc + "z.conf": "/" + BaseDir + ".old/x.conf"},
			host: map[string]string{etc + "a.conf": setsA}},
		{name: "into the base folder and out again with dots", links: map[string]string{etc + "z.conf": "/" + BaseDir + "/../other/x.conf"},
			host: map[string]string{etc + "a.conf": setsA}},
		{name: "a folder named current elsewhere", links: map[string]string{etc + "z.conf": "/srv/current/x.conf"},
			host: map[string]string{etc + "a.conf": setsA}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problems, _, checked, err := problemsWith(t, "app.service", unit, tc.host, tc.links, tc.release)
			t.Logf("problems %q err %v", problems, err)
			if tc.wantErr != nil {
				if err == nil || !strings.Contains(err.Error(), CodeUnitEnv) {
					t.Fatalf("error %v, want %s", err, CodeUnitEnv)
				}
				for _, w := range tc.wantErr {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("the refusal lacks %q: %v", w, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if checked != 1 || (len(problems) == 1) != tc.unset || len(problems) > 1 {
				t.Errorf("%d checked, problems %q, want $A unset: %v", checked, problems, tc.unset)
			}
		})
	}
}

// TestUnitEnvUnreadableDropinTarget: a drop-in link whose target exists but
// may not be read is refused, not passed over as a dangling one.
func TestUnitEnvUnreadableDropinTarget(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file of any mode")
	}
	e := newEnv(t)
	e.release(rel1, "s")
	e.write(filepath.Join(e.root, "srv/secret.conf"), "[Service]\n", 0)
	link := filepath.Join(e.root, "etc/systemd/system/app.service.d/z.conf")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/srv/secret.conf", link); err != nil {
		t.Fatal(err)
	}
	if code := e.switchTo(rel1); code != ExitFailed {
		t.Fatalf("exit %d, want %d\n%s", code, ExitFailed, e.last)
	}
	for _, want := range []string{CodeUnitEnv, "app.service.d/z.conf cannot be read", "permission denied"} {
		if !strings.Contains(e.last, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, e.last)
		}
	}
}

// TestIsDangling: only a link whose target does not exist is dangling. A
// regular file that vanished between the listing and the read is not.
func TestIsDangling(t *testing.T) {
	missing := &fs.PathError{Op: "statat", Path: "x.conf", Err: syscall.ENOENT}
	for _, tc := range []struct {
		name string
		typ  fs.FileMode
		err  error
		want bool
	}{
		{"a link to nothing", fs.ModeSymlink, missing, true},
		{"a regular file that vanished", 0, missing, false},
		{"a link that can be read", fs.ModeSymlink, nil, false},
		{"a link to a file without permission", fs.ModeSymlink, fs.ErrPermission, false},
		{"a link to a place below a file", fs.ModeSymlink, syscall.ENOTDIR, false},
		{"a loop", fs.ModeSymlink, errHostLoop, false},
		{"a climb above the root", fs.ModeSymlink, errHostEscape, false},
	} {
		if got := isDangling(tc.typ, tc.err); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestUnitEnvDanglingDropinInBase: the switch moves current and previous and
// imports the new release, so a drop-in link through its base folder that
// dangles when the units are read may lead to a file once the switch is done.
// Here that file drops the variable of the unit, so a switch that passed over
// the link would start the service without it. It is refused before anything
// is stopped, moved or kept, however the link gets there.
func TestUnitEnvDanglingDropinInBase(t *testing.T) {
	const (
		dropin = "etc/systemd/system/app.service.d/z.conf"
		drops  = "[Service]\nEnvironment=\n"
		// extra is a file of the new release only, old one of the live
		// release, which previous leads to after the switch.
		extra = "etc/systemd/extra.conf"
		old   = "etc/systemd/old.conf"
	)
	modes := []struct {
		name      string
		from, dry bool
	}{{"in place", false, false}, {"from", true, false}, {"from, dry", true, true}}
	for _, tc := range []struct {
		name     string
		links    map[string]string
		fromOnly bool // the target exists when the release is in place
	}{
		{"current, absolute", map[string]string{dropin: "/" + BaseDir + "/current/" + extra}, false},
		{"current, relative", map[string]string{dropin: "../../../../" + BaseDir + "/current/" + extra}, false},
		{"current, by a chain", map[string]string{dropin: "/srv/step.conf", "srv/step.conf": "live/extra.conf", "srv/live": "../" + BaseDir + "/current/etc/systemd"}, false},
		{"current, with dots", map[string]string{dropin: "/" + BaseDir + "/releases/../current/" + extra}, false},
		{"previous", map[string]string{dropin: "/" + BaseDir + "/previous/" + old}, false},
		{"the release to import", map[string]string{dropin: "/" + BaseDir + "/releases/" + rel3 + "/" + extra}, true},
	} {
		for _, m := range modes {
			if tc.fromOnly && !m.from {
				continue
			}
			t.Run(tc.name+", "+m.name, func(t *testing.T) {
				e := newEnv(t)
				for _, id := range []string{rel1, rel2} {
					live := e.release(id, "s")
					if id == rel2 {
						e.write(filepath.Join(live, old), drops, 0o644)
						e.sums(live)
					}
					if code := e.switchTo(id); code != ExitOK {
						t.Fatalf("switch to %s: exit %d\n%s", id, code, e.last)
					}
				}
				for p, target := range tc.links {
					p = filepath.Join(e.root, p)
					if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(target, p); err != nil {
						t.Fatal(err)
					}
				}
				var dir string
				var mods []func(*Config)
				if m.from {
					dir = e.incoming(rel3, "s")
					mods = append(mods, from(dir))
				} else {
					dir = e.release(rel3, "s")
				}
				if m.dry {
					mods = append(mods, func(c *Config) { c.Dry = true })
				}
				e.write(filepath.Join(dir, "etc/systemd/system/app.service"), "[Service]\nEnvironment=A=1\nExecStart=/bin/app $A\n", 0o644)
				e.write(filepath.Join(dir, extra), drops, 0o644)
				e.sums(dir)
				e.runner.reset()
				if code := e.switchTo(rel3, mods...); code != ExitFailed {
					t.Fatalf("exit %d, want %d\n%s", code, ExitFailed, e.last)
				}
				for _, want := range []string{CodeUnitEnv, "/" + dropin, "cannot be read", "through /" + BaseDir, "remove the link", "after the switch"} {
					if !strings.Contains(e.last, want) {
						t.Errorf("the refusal lacks %q:\n%s", want, e.last)
					}
				}
				if len(e.runner.calls) != 0 {
					t.Errorf("the refusal ran commands: %v", e.runner.calls)
				}
				if cur, prev := e.link("current"), e.link("previous"); cur != "releases/"+rel2 || prev != "releases/"+rel1 {
					t.Errorf("links moved: current -> %q, previous -> %q", cur, prev)
				}
				if _, err := os.Lstat(e.relDir(rel3)); m.from && err == nil {
					t.Errorf("the refused release was imported")
				}
				// The remedy: without the link the same command passes.
				if err := os.Remove(filepath.Join(e.root, dropin)); err != nil {
					t.Fatal(err)
				}
				if code := e.switchTo(rel3, mods...); code != ExitOK {
					t.Errorf("without the link: exit %d\n%s", code, e.last)
				}
			})
		}
	}
}

// TestResolveHostRefusesEscapeOnTheRealRoot: a link that climbs above the
// root is refused on the host's own root too, not only below a --root.
func TestResolveHostRefusesEscapeOnTheRealRoot(t *testing.T) {
	root, err := os.OpenRoot("/")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	up := strings.Repeat("../", strings.Count(dir, "/"))
	for name, target := range map[string]string{"top": up + "dev/null", "above": "../" + up + "dev/null"} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := resolveHost(root, filepath.Join(dir, "top")); err != nil || got != devNull {
		t.Errorf("a link that climbs to the root: %q, %v, want %q", got, err, devNull)
	}
	if got, err := resolveHost(root, filepath.Join(dir, "above")); !errors.Is(err, errHostEscape) {
		t.Errorf("a link that climbs above the root: %q, %v, want %v", got, err, errHostEscape)
	}
}

// TestEnvRefs holds the expansion rules of an Exec line apart from the host.
func TestEnvRefs(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []string
	}{
		{"/bin/app", nil},
		{"/bin/app $A ${B}", []string{"A", "B"}},
		{"/bin/app --x=$A", nil},
		{"/bin/app --x=${A}", []string{"A"}},
		{"/bin/app x${A}y${B}z", []string{"A", "B"}},
		{"/bin/app ${A", nil},
		{"/bin/app $", nil},
		{"/bin/app ${A:-d}", nil},
		{"/bin/app $A${B}", nil},
		{"/bin/app $$A", nil},
		{"/bin/app $${A}", nil},
		{"/bin/app '$A'", []string{"A"}},
		{"/bin/app $1", nil},
		{":/bin/app $A", nil},
		{"+:/bin/app $A", nil},
		{"!/bin/app $A", []string{"A"}},
		{"/bin/sh -c 'echo $A'", nil},
	} {
		got := envRefs(tc.line)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("envRefs(%q) = %q, want %q", tc.line, got, tc.want)
		}
	}
}

// TestUnitEnvNeverPrintsAValue: a problem line holds names and paths only.
func TestUnitEnvNeverPrintsAValue(t *testing.T) {
	problems, _, _ := problemsOf(t, "[Service]\nEnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
		map[string]string{"etc/app.env": "SECRET=hunter2\nA=\n"}, nil)
	if len(problems) != 1 || strings.Contains(problems[0], "hunter2") {
		t.Errorf("problems: %q", problems)
	}
}

// TestUnitEnvManyProblemsAreBounded keeps a refusal short.
func TestUnitEnvManyProblemsAreBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString("[Service]\nExecStart=/bin/app")
	for _, n := range "ABCDEFGHIJ" {
		b.WriteString(" $V_" + string(n))
	}
	e := newEnv(t)
	dir := e.release(rel1, "s")
	e.write(filepath.Join(dir, "etc/systemd/system/app.service"), b.String()+"\n", 0o644)
	e.sums(dir)
	if code := e.switchTo(rel1); code != ExitFailed {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(e.last, "and 4 more") || strings.Contains(e.last, "$V_J") {
		t.Errorf("the refusal is not bounded:\n%s", e.last)
	}
}

func orDefault(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
