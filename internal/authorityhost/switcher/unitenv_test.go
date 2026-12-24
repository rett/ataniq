package switcher

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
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
	all, notes, checked, err := e.switcher().unitEnvProblems(rel, 0)
	if all.more != 0 {
		t.Errorf("%d problems left out", all.more)
	}
	return all.lines, notes, checked, err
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
			bad: [][]string{{"/etc/app.env", "requires, does not exist"}, {"$A", "does not exist", "/etc/app.env"}}},
		{name: "a file overrides Environment", unit: head + "Environment=A=1\nEnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env": "A=\n"}, checked: 1,
			bad: [][]string{{"$A", "empty"}}},
		{name: "empty EnvironmentFile resets", unit: head + "EnvironmentFile=/etc/app.env\nEnvironmentFile=\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.env": "A=1\n"}, checked: 1,
			bad: [][]string{{"$A"}}},
		{name: "glob", unit: head + "EnvironmentFile=/etc/app.d/*.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.d/10.env": "A=1\n", "etc/app.d/skip.txt": "B=1\n"}, checked: 1},
		{name: "glob matching nothing", unit: head + "EnvironmentFile=/etc/app.d/*.env\nExecStart=/bin/app $A\n", checked: 1,
			bad: [][]string{{"/etc/app.d/*.env", "requires, matches no file"}, {"$A", "/etc/app.d/*.env"}}},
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
			host: map[string]string{"etc/app.env/x": "A=2\n"}, bad: [][]string{{"/etc/app.env cannot be read", "is a folder"}}},
		{name: "required relative path is refused", unit: head + "Environment=A=1\nEnvironmentFile=app.env\nExecStart=/bin/app $A\n",
			bad: [][]string{{"app.env", "the path must be absolute"}}},
		{name: "glob in a folder component", unit: head + "EnvironmentFile=/etc/app*/x.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app1/x.env": "A=1\n", "etc/app2/y.env": "B=1\n", "etc/other/x.env": "C=1\n"}, checked: 1},
		{name: "glob in a folder component, second file overrides", unit: head + "EnvironmentFile=/etc/app*/x.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app1/x.env": "A=1\n", "etc/app2/x.env": "A=\n"}, checked: 1,
			bad: [][]string{{"$A", "/etc/app2/x.env", "empty"}}},
		{name: "glob in two components", unit: head + "EnvironmentFile=/etc/a?/*.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/a1/one.env": "X=1\n", "etc/a2/two.env": "A=1\n", "etc/bb/three.env": "A=2\n"}, checked: 1},
		{name: "glob in a folder component matching nothing", unit: head + "EnvironmentFile=/etc/app*/x.env\nExecStart=/bin/app $A\n", checked: 1,
			bad: [][]string{{"/etc/app*/x.env", "requires, matches no file"}, {"$A", "/etc/app*/x.env"}}},
		{name: "glob skips folders and hidden names", unit: head + "EnvironmentFile=/etc/app.d/*\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/app.d/.hidden": "A=1\n", "etc/app.d/sub/x.env": "A=1\n"}, checked: 1,
			bad: [][]string{{"/etc/app.d/*", "requires, matches no file"}, {"$A", "/etc/app.d/*"}}},
		{name: "glob through a folder link", unit: head + "EnvironmentFile=/etc/app*/x.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"srv/real/x.env": "A=1\n"}, links: map[string]string{"etc/app1": "/srv/real"}, checked: 1},
		{name: "specifier cannot be resolved", unit: head + "EnvironmentFile=%h/app.env\nExecStart=/bin/app $A\n", notes: 1},
		{name: "specifier cannot be resolved, another variable is set", unit: head + "Environment=B=1\nEnvironmentFile=%h/app.env\nExecStart=/bin/app $A $B\n", checked: 1, notes: 1},
		{name: "percent percent resolves", unit: head + "EnvironmentFile=/etc/100%%/app.env\nExecStart=/bin/app $A\n",
			host: map[string]string{"etc/100%/app.env": "A=1\n"}, checked: 1},
		{name: "every Exec key", unit: head + "ExecStartPre=/bin/p $P\nExecStart=/bin/app\nExecStartPost=/bin/q $Q\nExecStop=/bin/s $S\nExecReload=/bin/r $R\n", checked: 4,
			bad: [][]string{{"ExecStartPre", "$P"}, {"ExecStartPost", "$Q"}, {"ExecReload", "$R"}, {"ExecStop", "$S"}}},
		{name: "only the Service section", unit: "[Unit]\nDescription=$A\n[Service]\nExecStart=/bin/app\n[Install]\nExecStart=$B\n"},
		{name: "empty Exec line resets", unit: head + "ExecStart=/bin/app $A\nExecStart=\nExecStart=/bin/app\n"},
		{name: "continued Exec line", unit: head + "Environment=A=1\nExecStart=/bin/app \\\n  $A \\\n  $B\n", checked: 2,
			bad: [][]string{{"$B"}}},
		{name: "release drop-in", unit: head + "ExecStart=/bin/app $A\n",
			release: map[string]string{"etc/systemd/system/app.service.d/a.conf": "[Service]\nEnvironment=A=1\n"}, checked: 1,
			bad: [][]string{{"$A", "a.conf of the release sets it, but no link of the host leads to it"}}},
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
			links: map[string]string{"etc/app.env": "../../outside.env"}, bad: [][]string{{"/etc/app.env cannot be read", "leads out of the root"}}},
		{name: "link loop is refused", unit: head + "EnvironmentFile=/etc/app.env\nExecStart=/bin/app $A\n",
			links: map[string]string{"etc/app.env": "app.env"}, bad: [][]string{{"/etc/app.env cannot be read", "too many levels"}}},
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

// TestUnitEnvRequiredFile: a required environment file that does not exist is
// a problem of its own, whatever sets the variables of the unit and also when it
// refers to none, since systemd would not start the unit. The problem names the
// line's file and what to do by the place the path leads to: nothing is ever
// created in the base folder.
func TestUnitEnvRequiredFile(t *testing.T) {
	const (
		exec    = "ExecStart=/bin/app\n"
		line    = "EnvironmentFile=/etc/app.env\n"
		unit    = "etc/systemd/system/app.service of the release"
		zconf   = "etc/systemd/system/app.service.d/z.conf"
		base    = "/" + BaseDir + "/"
		place   = base + "releases/" + rel1 + "/"
		noFile  = "does not exist"
		noMatch = "matches no file"
	)
	// absent is the problem of path, as it is printed, which a line of origin
	// requires.
	absent := func(path, origin, fault, remedy string) string {
		return "unit app.service: " + path + ", which EnvironmentFile= of " + origin + " requires, " + fault + ", so systemd would not start the unit: " + remedy
	}
	create := []string{absent("/etc/app.env", unit, noFile, "create it")}
	// relative is the problem of the path app.env in a line of origin.
	relative := func(origin, remedy string) string {
		return "unit app.service: app.env, which EnvironmentFile= of " + origin + " names, is not absolute, and the path must be absolute: " + remedy
	}
	for _, tc := range []struct {
		name                 string
		lines                string // of the unit, below [Service]
		host, links, release map[string]string
		want                 []string // the problems, whole
		notes                []string // the ends of the notes
	}{
		{name: "the variable is set elsewhere", lines: "Environment=A=1\n" + line + needsA, want: create},
		{name: "the variable is set elsewhere, optional", lines: "Environment=A=1\nEnvironmentFile=-/etc/app.env\n" + needsA},
		{name: "no variable", lines: line + exec, want: create},
		{name: "no variable, optional", lines: "EnvironmentFile=-/etc/app.env\n" + exec},
		{name: "the file exists", lines: line + exec, host: map[string]string{"etc/app.env": "A=1\n"}},
		{name: "an empty file", lines: line + exec, host: map[string]string{"etc/app.env": ""}},
		{name: "a link to /dev/null", lines: line + exec, links: map[string]string{"etc/app.env": "/dev/null"}},
		{name: "a link to nothing", lines: line + exec, links: map[string]string{"etc/app.env": "/srv/gone.env"}, want: create},
		{name: "a link to nothing, optional", lines: "EnvironmentFile=-/etc/app.env\n" + exec, links: map[string]string{"etc/app.env": "/srv/gone.env"}},
		{name: "a glob", lines: "EnvironmentFile=/etc/app.d/*.env\n" + exec, host: map[string]string{"etc/app.d/x.txt": ""},
			want: []string{absent("/etc/app.d/*.env", unit, noMatch, "create it")}},
		{name: "a glob, optional", lines: "EnvironmentFile=-/etc/app.d/*.env\n" + exec},
		{name: "a glob that matches", lines: "EnvironmentFile=/etc/app.d/*.env\n" + exec, host: map[string]string{"etc/app.d/x.env": ""}},
		{name: "the same path twice", lines: line + "EnvironmentFile=/etc//app.env\n" + exec, want: create},
		{name: "the same path optional and required", lines: "EnvironmentFile=-/etc/app.env\n" + line + exec, want: create},
		{name: "two files", lines: line + "EnvironmentFile=/etc/b.env\n" + exec,
			want: append(create[:1:1], absent("/etc/b.env", unit, noFile, "create it"))},
		{name: "an empty line after it", lines: line + "EnvironmentFile=\n" + exec},
		{name: "an empty line of a drop-in after it", lines: line + exec, host: map[string]string{zconf: "[Service]\nEnvironmentFile=\n"}},
		{name: "a folder", lines: line + exec, host: map[string]string{"etc/app.env/x": ""}, want: []string{"unit app.service: /etc/app.env cannot be read: \"is a folder\""}},
		{name: "a folder, named twice", lines: line + line + exec, host: map[string]string{"etc/app.env/x": ""}, want: []string{"unit app.service: /etc/app.env cannot be read: \"is a folder\""}},
		{name: "a folder, and a file that is missing", lines: line + "EnvironmentFile=/etc/b.env\n" + needsA, host: map[string]string{"etc/app.env/x": ""},
			want: []string{"unit app.service: /etc/app.env cannot be read: \"is a folder\"", absent("/etc/b.env", unit, noFile, "create it")}},
		{name: "a folder, optional", lines: "EnvironmentFile=-/etc/app.env\n" + exec, host: map[string]string{"etc/app.env/x": ""}},
		{name: "a relative path", lines: "EnvironmentFile=app.env\n" + exec,
			want: []string{relative(unit, "take a release that names an absolute path")}},
		{name: "a relative path, optional", lines: "EnvironmentFile=-app.env\n" + exec},
		{name: "a relative path in a drop-in of the host", lines: exec, host: map[string]string{zconf: "[Service]\nEnvironmentFile=app.env\n"},
			want: []string{relative("/"+zconf, "correct the line")}},

		{name: "a drop-in of the host", lines: exec, host: map[string]string{zconf: "[Service]\n" + line},
			want: []string{absent("/etc/app.env", "/"+zconf, noFile, "create it or take the line out of that drop-in")}},
		{name: "a drop-in of the host, optional", lines: exec, host: map[string]string{zconf: "[Service]\nEnvironmentFile=-/etc/app.env\n"}},
		{name: "a drop-in link into the release", lines: exec,
			links: map[string]string{zconf: base + "current/etc/extra.conf"}, release: map[string]string{"etc/extra.conf": "[Service]\n" + line},
			want: []string{absent("/etc/app.env", "/"+zconf+" (after the switch "+place+"etc/extra.conf)", noFile, "create it")}},

		{name: "a specifier", lines: "EnvironmentFile=%h/app.env\n" + exec,
			notes: []string{"EnvironmentFile= %h/app.env uses a specifier the switch does not resolve; whether it exists and the variables it may set are not checked"}},
		{name: "a specifier, optional", lines: "EnvironmentFile=-%h/app.env\n" + exec},
		{name: "a specifier and a variable", lines: "EnvironmentFile=%h/app.env\nEnvironmentFile=-%t/b.env\n" + needsA,
			notes: []string{"%h/app.env uses a specifier the switch does not resolve; whether it exists and the variables it may set are not checked",
				"%t/b.env uses a specifier the switch does not resolve; the variables it may set are not checked"}},

		// Globs that path.Match does not read as systemd does: whether a file
		// matches is not known, and none is asked for.
		{name: "a negated bracket", lines: "EnvironmentFile=/etc/app.d/[!_]*.env\n" + exec, host: map[string]string{"etc/app.d/x.env": ""},
			notes: []string{"[!_]*.env uses a pattern the switch does not read as systemd does; whether it exists and the variables it may set are not checked"}},
		{name: "a negated bracket and a variable", lines: "EnvironmentFile=/etc/app.d/[!_]*.env\n" + needsA, host: map[string]string{"etc/app.d/x.env": "A=1\n"},
			notes: []string{"whether it exists and the variables it may set are not checked"}},
		{name: "a negated bracket and a variable, optional", lines: "EnvironmentFile=-/etc/app.d/[!_]*.env\n" + needsA, host: map[string]string{"etc/app.d/x.env": "A=1\n"},
			notes: []string{"uses a pattern the switch does not read as systemd does; the variables it may set are not checked"}},
		{name: "a negated bracket, optional", lines: "EnvironmentFile=-/etc/app.d/[!_]*.env\n" + exec},
		{name: "a character class in a folder", lines: "EnvironmentFile=/etc/app[[:digit:]]/x.env\n" + exec, host: map[string]string{"etc/app1/x.env": ""},
			notes: []string{"whether it exists and the variables it may set are not checked"}},
		{name: "an unclosed bracket", lines: "EnvironmentFile=/etc/app.d/[a.env\n" + exec, host: map[string]string{"etc/app.d/[a.env": ""},
			notes: []string{"[a.env uses a pattern the switch does not read as systemd does; whether it exists and the variables it may set are not checked"}},
		// A file that is not looked at may give a value to what is empty before
		// it, and not to what a later file empties.
		{name: "an empty variable before a negated bracket", lines: "Environment=A=\nEnvironmentFile=/etc/app.d/[!_]*.env\n" + needsA, host: map[string]string{"etc/app.d/x.env": "A=1\n"},
			notes: []string{"the variables it may set are not checked"}},
		{name: "an empty variable before a negated bracket, optional", lines: "Environment=A=\nEnvironmentFile=-/etc/app.d/[!_]*.env\n" + needsA, host: map[string]string{"etc/app.d/x.env": "A=1\n"},
			notes: []string{"the variables it may set are not checked"}},
		{name: "an empty variable before a specifier", lines: "Environment=A=\nEnvironmentFile=%h/app.env\n" + needsA,
			notes: []string{"the variables it may set are not checked"}},
		{name: "a file that empties a variable before a negated bracket", lines: line + "EnvironmentFile=/etc/app.d/[!_]*.env\n" + needsA, host: map[string]string{"etc/app.env": "A=\n"},
			notes: []string{"the variables it may set are not checked"}},
		{name: "a file that empties a variable after a negated bracket", lines: "EnvironmentFile=/etc/app.d/[!_]*.env\n" + line + needsA, host: map[string]string{"etc/app.d/x.env": "A=1\n", "etc/app.env": "A=\n"},
			want:  []string{"unit app.service: ExecStart refers to $A, which /etc/app.env sets empty; give it a value"},
			notes: []string{"the variables it may set are not checked"}},
		{name: "a plain bracket", lines: "EnvironmentFile=/etc/app.d/[a-x]*.env\n" + exec, host: map[string]string{"etc/app.d/x.env": ""}},

		// Paths that lead into the base folder.
		{name: "through current", lines: "EnvironmentFile=" + base + "current/etc/x.env\n" + exec,
			want: []string{absent(base+"current/etc/x.env (after the switch "+place+"etc/x.env)", unit, noFile, "take a release that ships it")}},
		{name: "through current, shipped", lines: "EnvironmentFile=" + base + "current/etc/x.env\n" + exec, release: map[string]string{"etc/x.env": ""}},
		{name: "through current, optional", lines: "EnvironmentFile=-" + base + "current/etc/x.env\n" + exec},
		{name: "a glob through current", lines: "EnvironmentFile=" + base + "current/etc/*.env\n" + exec,
			want: []string{absent(base+"current/etc/*.env (after the switch "+place+"etc/*.env)", unit, noMatch, "take a release that ships it")}},
		{name: "a link into current", lines: line + exec, links: map[string]string{"etc/app.env": base + "current/etc/x.env"},
			want: []string{absent("/etc/app.env (after the switch "+place+"etc/x.env)", unit, noFile, "correct the link that leads there or take a release that ships it")}},
		{name: "a folder link into current", lines: "EnvironmentFile=/etc/app/x.env\n" + exec, links: map[string]string{"etc/app": base + "current/etc"},
			want: []string{absent("/etc/app/x.env (after the switch "+place+"etc/x.env)", unit, noFile, "correct the link that leads there or take a release that ships it")}},
		{name: "a drop-in of the host with a path through current", lines: exec,
			host: map[string]string{zconf: "[Service]\nEnvironmentFile=" + base + "current/etc/x.env\n"},
			want: []string{absent(base+"current/etc/x.env (after the switch "+place+"etc/x.env)", "/"+zconf, noFile, "take a release that ships it or correct the line")}},
		{name: "a drop-in of the host with a link into current", lines: exec,
			host: map[string]string{zconf: "[Service]\n" + line}, links: map[string]string{"etc/app.env": base + "current/etc/x.env"},
			want: []string{absent("/etc/app.env (after the switch "+place+"etc/x.env)", "/"+zconf, noFile, "correct the link that leads there or take a release that ships it or correct the line")}},
		{name: "through previous", lines: "EnvironmentFile=" + base + "previous/etc/x.env\n" + exec,
			want: []string{absent(base+"previous/etc/x.env (after the switch "+base+"previous)", unit, noFile, "take a release that names another path")}},
		{name: "through previous, to an older release", lines: "EnvironmentFile=" + base + "previous/etc/x.env\n" + exec,
			host: map[string]string{BaseDir + "/releases/0000-eeeeeee/MANIFEST": ""}, links: map[string]string{BaseDir + "/previous": "releases/0000-eeeeeee"},
			want: []string{absent(base+"previous/etc/x.env (after the switch "+base+"releases/0000-eeeeeee/etc)", unit, noFile, "take a release that names another path")}},
		{name: "another folder of the base folder", lines: "EnvironmentFile=" + base + "shared/x.env\n" + exec, host: map[string]string{BaseDir + "/shared/y.env": ""},
			want: []string{absent(base+"shared/x.env", unit, noFile, "take a release that names another path")}},
		{name: "a link into previous", lines: line + exec, links: map[string]string{"etc/app.env": base + "previous/etc/x.env"},
			want: []string{absent("/etc/app.env (after the switch "+base+"previous)", unit, noFile, "correct the link that leads there")}},
		{name: "a drop-in of the host with a path through previous", lines: exec,
			host: map[string]string{zconf: "[Service]\nEnvironmentFile=" + base + "previous/etc/x.env\n"},
			want: []string{absent(base+"previous/etc/x.env (after the switch "+base+"previous)", "/"+zconf, noFile, "correct the line")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problems, notes, _, err := problemsWith(t, "app.service", "[Service]\n"+tc.lines, tc.host, tc.links, tc.release)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(problems, tc.want) {
				t.Errorf("problems\n%q, want\n%q", problems, tc.want)
			}
			for _, p := range problems {
				if named, _, _ := strings.Cut(p, ", which "); strings.Contains(named, base) && strings.Contains(p, "create") {
					t.Errorf("the owner is told to create a file of the base folder: %q", p)
				}
			}
			if !slices.EqualFunc(notes, tc.notes, strings.HasSuffix) {
				t.Errorf("notes\n%q, want the ends\n%q", notes, tc.notes)
			}
		})
	}
}

// The ways a new release reaches the unit environment check of a command.
const (
	wayInPlace = "in place"
	wayFrom    = "from"
	wayDry     = "from, dry"
	wayStage   = "stage"
)

var ways = []string{wayInPlace, wayFrom, wayDry, wayStage}

// offer puts release rel3 with the given files where the command of way reads
// it, beside the live rel2 of active, and returns that command. A stage reads
// the archive with its digest, as a matching second build gives it: the
// release then passes whatever it changes.
func (e *env) offer(way string, files map[string]string) (command func() int) {
	e.t.Helper()
	const snapshot = "2026-11-01"
	var dir string
	if way == wayInPlace {
		dir = e.release(rel3, snapshot)
	} else {
		dir = e.incoming(rel3, snapshot)
	}
	for p, text := range files {
		e.write(filepath.Join(dir, p), text, 0o644)
	}
	e.sums(dir)
	switch way {
	case wayInPlace:
		return func() int { return e.switchTo(rel3) }
	case wayFrom:
		return func() int { return e.switchTo(rel3, from(dir)) }
	case wayDry:
		return func() int { return e.switchTo(rel3, from(dir), func(c *Config) { c.Dry = true }) }
	}
	archive, data := e.archiveOf(dir)
	return func() int {
		return e.stage(rel3, archive, func(c *Config) { c.SecondBuilderDigest = sha256Hex(data) })
	}
}

// refused runs command, which offer gave for way, and checks that the unit
// environment check refuses it with wants in its output, and that nothing was
// run, moved, imported or kept.
func (e *env) refused(way string, command func() int, wants ...string) {
	e.t.Helper()
	e.runner.reset()
	before := e.outside()
	if code := command(); code != ExitFailed {
		e.t.Fatalf("exit %d, want %d\n%s", code, ExitFailed, e.last)
	}
	step := "step 1/9 verify: FAILED: "
	if way == wayStage {
		step = "stage: FAILED: "
	}
	for _, w := range append(wants, step+CodeUnitEnv) {
		if !strings.Contains(e.last, w) {
			e.t.Errorf("the refusal lacks %q:\n%s", w, e.last)
		}
	}
	if len(e.runner.calls) != 0 {
		e.t.Errorf("the refusal ran commands: %v", e.runner.calls)
	}
	if cur, prev := e.link("current"), e.link("previous"); cur != "releases/"+rel2 || prev != "releases/"+rel1 {
		e.t.Errorf("links moved: current -> %q, previous -> %q", cur, prev)
	}
	if _, err := os.Lstat(e.relDir(rel3)); way != wayInPlace && err == nil {
		e.t.Errorf("the refused release was imported")
	}
	if got := e.stages(); len(got) != 0 {
		e.t.Errorf("stages %v", got)
	}
	if (way == wayDry || way == wayStage) && e.outside() != before {
		e.t.Errorf("%s changed the host", way)
	}
}

// TestUnitEnvRequiredFileRemedy: every command that takes a new release
// refuses one with a unit whose required environment file does not exist, and
// passes once the owner has made that file, be it an empty one. A rollback
// warns and goes on.
func TestUnitEnvRequiredFileRemedy(t *testing.T) {
	const (
		unit    = "etc/systemd/system/app.service"
		text    = "[Service]\nEnvironmentFile=/etc/app.env\nExecStart=/bin/app\n"
		problem = "unit app.service: /etc/app.env, which EnvironmentFile= of " + unit + " of the release requires, does not exist, so systemd would not start the unit: create it"
	)
	for _, way := range ways {
		t.Run(way, func(t *testing.T) {
			e := active(t)
			command := e.offer(way, map[string]string{unit: text})
			e.refused(way, command, problem)
			e.write(filepath.Join(e.root, "etc/app.env"), "", 0o600)
			if code := command(); code != ExitOK {
				t.Fatalf("with an empty file: exit %d\n%s", code, e.last)
			}
		})
	}
	t.Run("rollback", func(t *testing.T) {
		e := newEnv(t)
		file := filepath.Join(e.root, "etc/app.env")
		e.write(file, "", 0o600)
		dir := e.release(rel1, "s")
		e.write(filepath.Join(dir, unit), text, 0o644)
		e.sums(dir)
		if code := e.switchTo(rel1); code != ExitOK {
			t.Fatalf("switch 1: exit %d\n%s", code, e.last)
		}
		e.release(rel2, "s")
		if code := e.switchTo(rel2); code != ExitOK {
			t.Fatalf("switch 2: exit %d\n%s", code, e.last)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if code := e.rollBack("previous"); code != ExitOK {
			t.Fatalf("rollback: exit %d\n%s", code, e.last)
		}
		if !strings.Contains(e.last, "step 1/9 verify: unit environment: WARNING: "+problem) {
			t.Errorf("no warning in the rollback output:\n%s", e.last)
		}
		if got := e.link("current"); got != "releases/"+rel1 {
			t.Errorf("current -> %q", got)
		}
	})
}

// TestUnitEnvUnreadableFileOfOneUnit: a required file that cannot be read is a
// problem of its unit alone. The others are judged too, so a refusal names what
// is wrong with each, and a rollback warns about each and goes on.
func TestUnitEnvUnreadableFileOfOneUnit(t *testing.T) {
	const units = "etc/systemd/system/"
	wants := []string{"unit first.service: /etc/first.env cannot be read: \"is a folder\"", "unit second.service: ExecStart refers to $A, which nothing sets"}
	e := newEnv(t)
	first, second := filepath.Join(e.root, "etc/first.env"), filepath.Join(e.root, "etc/second.env")
	e.write(first, "A=1\n", 0o600)
	e.write(second, "A=1\n", 0o600)
	dir := e.release(rel1, "s")
	for _, n := range []string{"first", "second"} {
		e.write(filepath.Join(dir, units+n+".service"), "[Service]\nEnvironmentFile=/etc/"+n+".env\n"+needsA, 0o644)
	}
	e.sums(dir)
	breaks := func() {
		e.write(second, "B=1\n", 0o600)
		if err := os.Remove(first); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(first, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mends := func() {
		if err := os.Remove(first); err != nil {
			t.Fatal(err)
		}
		e.write(first, "A=1\n", 0o600)
		e.write(second, "A=1\n", 0o600)
	}

	breaks()
	if code := e.switchTo(rel1); code != ExitFailed {
		t.Fatalf("exit %d, want %d\n%s", code, ExitFailed, e.last)
	}
	for _, w := range append(wants, "FAILED: "+CodeUnitEnv, "nothing was stopped or changed: correct what is named here") {
		if !strings.Contains(e.last, w) {
			t.Errorf("the refusal lacks %q:\n%s", w, e.last)
		}
	}
	if len(e.runner.calls) != 0 || e.link("current") != "" {
		t.Errorf("the refusal ran %v, current -> %q", e.runner.calls, e.link("current"))
	}

	mends()
	if code := e.switchTo(rel1); code != ExitOK {
		t.Fatalf("switch 1: exit %d\n%s", code, e.last)
	}
	e.release(rel2, "s")
	if code := e.switchTo(rel2); code != ExitOK {
		t.Fatalf("switch 2: exit %d\n%s", code, e.last)
	}
	breaks()
	if code := e.rollBack("previous"); code != ExitOK {
		t.Fatalf("rollback: exit %d\n%s", code, e.last)
	}
	for _, w := range wants {
		if !strings.Contains(e.last, "unit environment: WARNING: "+w) {
			t.Errorf("the rollback lacks the warning %q:\n%s", w, e.last)
		}
	}
}

// TestUnitEnvReleaseDropin: systemd reads the drop-ins of its own folders and
// none beside the target of a unit's link. A drop-in the release ships counts
// when a link of the host leads to it, whatever its name and folder there; one
// that no link leads to sets, drops, requires and hides nothing. A refusal
// names it when it would set the variable, and says which link to make.
func TestUnitEnvReleaseDropin(t *testing.T) {
	const (
		own      = afterDir + "/a.conf" // in the release, and by its name on the host
		zconf    = afterDir + "/z.conf"
		vendor   = "usr/lib/systemd/system/app.service.d/a.conf"
		current  = "/" + BaseDir + "/current/"
		sets     = "[Service]\nEnvironment=A=1\n"
		drops    = "[Service]\nEnvironment=\n"
		setsIt   = own + " of the release sets it, but "
		noLink   = "no link of the host leads to it, so systemd does not read it"
		linkHint = "link /" + own + " to " + current + own
		elseSet  = "set it in a drop-in of the host or take a release that sets it"
	)
	for _, tc := range []struct {
		name        string
		lines       string // of the unit, besides its ExecStart=
		text        string // of the release's drop-in own
		host, links map[string]string
		release     map[string]string // more files of the release
		want        []string          // strings the problem of $A holds; nil: there is none
		not         string
		hint        string // its last words
	}{
		// No link leads to it.
		{name: "sets it", text: sets, want: []string{setsIt + noLink}, hint: linkHint},
		{name: "passes it", text: "[Service]\nPassEnvironment=A\n", want: []string{setsIt + noLink}, hint: linkHint},
		{name: "drops it", lines: "Environment=A=1\n", text: drops},
		{name: "replaces the command", lines: "Environment=A=1\n", text: "[Service]\nExecStart=\nExecStart=/bin/app $A $B\n"},
		{name: "requires a missing file", lines: "Environment=A=1\n", text: "[Service]\nEnvironmentFile=/etc/gone.env\n"},
		{name: "requires a file by a specifier", lines: "Environment=A=1\n", text: "[Service]\nEnvironmentFile=%h/gone.env\n"},
		{name: "drops the environment files", lines: "EnvironmentFile=/etc/app.env\n", text: "[Service]\nEnvironmentFile=\n",
			host: map[string]string{"etc/app.env": "A=1\n"}},
		{name: "declares it optional", text: "# " + OptionalEnvComment + " A\n", want: []string{"no Environment= line of the unit gives it"}, not: own, hint: elseSet},
		{name: "names environment files", text: "[Service]\nEnvironmentFile=/etc/app.env\n", host: map[string]string{"etc/app.env": "A=1\n"},
			want: []string{own + " of the release names environment files, but " + noLink}, hint: elseSet},
		{name: "sets another variable", text: "[Service]\nEnvironment=B=1\n", want: []string{"$A"}, not: own, hint: elseSet},
		{name: "sets it empty", text: "[Service]\nEnvironment=A=\n", want: []string{setsIt + noLink}, hint: elseSet},
		{name: "sets it empty, and the next one to a value", text: "[Service]\nEnvironment=A=\n", release: map[string]string{zconf: sets},
			want: []string{setsIt + noLink, zconf + " of the release sets it, but " + noLink}, hint: "link /" + zconf + " to " + current + zconf},
		{name: "sets it, and a file lacks it", lines: "EnvironmentFile=/etc/app.env\n", text: sets, host: map[string]string{"etc/app.env": "B=1\n"},
			want: []string{setsIt + noLink, "/etc/app.env has no A line"}, hint: linkHint},
		{name: "sets it, and a drop-in of the host dropped it", lines: "Environment=A=1\n", text: sets, host: map[string]string{zconf: drops},
			want: []string{"line of /" + zconf + " drops it", setsIt + noLink}, hint: "change or remove /" + zconf},
		// A link would not help: the later drop-in drops it again.
		{name: "sets it, and a later drop-in of the host would drop it", text: sets, host: map[string]string{zconf: drops},
			want: []string{setsIt + noLink}, hint: elseSet},
		// There the owner would write into the live release.
		{name: "sets it, and the host's folder is linked elsewhere in the release", text: sets, links: map[string]string{afterDir: current + "etc/extra"},
			want: []string{setsIt + noLink}, hint: "take a release that sets it"},
		{name: "sets it, beside a drop-in of the host with its name", text: sets, host: map[string]string{own: "[Service]\nEnvironment=B=1\n"},
			want: []string{setsIt + "/" + own + " of the host has its name"}, not: "no link", hint: elseSet},
		{name: "sets it, and its link is hidden", text: sets, host: map[string]string{own: "[Service]\nEnvironment=B=1\n"}, links: map[string]string{vendor: current + own},
			want: []string{setsIt + "/" + own + " of the host has its name"}, not: "no link", hint: elseSet},
		{name: "sets it, beside a masked name", text: sets, links: map[string]string{own: "/dev/null"},
			want: []string{setsIt + "/" + own + " of the host has its name"}, hint: elseSet},
		{name: "sets it, beside a dangling link with its name", text: sets, links: map[string]string{own: "/srv/gone.conf"},
			want: []string{setsIt + noLink}, hint: "make the link /" + own + " lead to " + current + own},
		{name: "sets it, beside a dangling link into the release", text: sets, links: map[string]string{vendor: current + "etc/gone.conf"},
			want: []string{setsIt + noLink}, hint: "make the link /" + vendor + " lead to " + current + own},
		// Other units read that folder too.
		{name: "sets it, beside a dangling link with its name in the folder of the type", text: sets, links: map[string]string{"etc/systemd/system/service.d/a.conf": "/srv/gone.conf"},
			want: []string{setsIt + noLink}, not: "make the link", hint: linkHint},
		{name: "sets it, and the unit sets it empty", lines: "Environment=A=\n", text: sets,
			want: []string{"which etc/systemd/system/app.service of the release sets empty, and " + setsIt + noLink}, hint: linkHint},
		{name: "sets it, and an earlier drop-in of the host sets it empty", text: sets, host: map[string]string{afterDir + "/0.conf": "[Service]\nEnvironment=A=\n"},
			want: []string{"which /" + afterDir + "/0.conf sets empty, and " + setsIt + noLink}, hint: linkHint},
		{name: "sets it, and a drop-in of the host with its name sets it empty", text: sets, host: map[string]string{own: "[Service]\nEnvironment=A=\n"},
			want: []string{setsIt + "/" + own + " of the host has its name"}, hint: "give it a value"},
		// There its value would not be the last one.
		{name: "sets it, and a later drop-in of the host sets it empty", text: sets, host: map[string]string{zconf: "[Service]\nEnvironment=A=\n"},
			want: []string{"which /" + zconf + " sets empty; "}, not: own, hint: "give it a value"},
		{name: "sets it, and an environment file sets it empty", lines: "EnvironmentFile=/etc/app.env\n", text: sets, host: map[string]string{"etc/app.env": "A=\n"},
			want: []string{"which /etc/app.env sets empty; "}, not: own, hint: "give it a value"},
		{name: "sets it empty, and so does the unit", lines: "Environment=A=\n", text: "[Service]\nEnvironment=A=\n",
			want: []string{"of the release sets empty; "}, not: own, hint: "take a release that gives it a value"},

		// A link leads to it.
		{name: "linked", text: sets, links: map[string]string{own: current + own}},
		{name: "linked under another name", text: sets, links: map[string]string{afterDir + "/10-b.conf": current + own}},
		{name: "linked by the folder", text: sets, links: map[string]string{afterDir: current + afterDir}},
		{name: "linked by its release", text: sets, links: map[string]string{own: "/" + BaseDir + "/releases/" + rel1 + "/" + own}},
		{name: "linked from /usr/lib", text: sets, links: map[string]string{vendor: current + own}},
		{name: "linked, declares it optional", text: "# " + OptionalEnvComment + " A\n", links: map[string]string{own: current + own}},
		{name: "linked, drops it", lines: "Environment=A=1\n", text: drops, links: map[string]string{own: current + own},
			want: []string{"an empty Environment= line of /" + own + " (after the switch /" + BaseDir + "/releases/" + rel1 + "/" + own + ") drops it"}, hint: elseSet},
		{name: "linked under another name, drops it", lines: "Environment=A=1\n", text: drops, links: map[string]string{zconf: current + own},
			want: []string{"an empty Environment= line of /" + zconf + " (after the switch /" + BaseDir + "/releases/" + rel1 + "/" + own + ") drops it"}, hint: elseSet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := map[string]string{own: tc.text}
			maps.Copy(release, tc.release)
			problems, notes, _, err := problemsWith(t, "app.service", "[Service]\n"+tc.lines+needsA, tc.host, tc.links, release)
			t.Logf("problems %q", problems)
			if err != nil {
				t.Fatal(err)
			}
			if len(notes) != 0 {
				t.Errorf("notes %q", notes)
			}
			if tc.want == nil {
				if len(problems) != 0 {
					t.Errorf("problems, want none")
				}
				return
			}
			if len(problems) != 1 {
				t.Fatalf("%d problems, want 1", len(problems))
			}
			for _, w := range append(tc.want, "$A") {
				if !strings.Contains(problems[0], w) {
					t.Errorf("the problem lacks %q", w)
				}
			}
			if tc.not != "" && strings.Contains(problems[0], tc.not) {
				t.Errorf("the problem holds %q", tc.not)
			}
			if hint := problems[0][strings.LastIndex(problems[0], "; ")+2:]; hint != tc.hint {
				t.Errorf("hint %q, want %q", hint, tc.hint)
			}
		})
	}
	t.Run("linked, requires a missing file", func(t *testing.T) {
		problems, _, _, err := problemsWith(t, "app.service", "[Service]\nExecStart=/bin/app\n", nil,
			map[string]string{own: current + own}, map[string]string{own: "[Service]\nEnvironmentFile=/etc/gone.env\n"})
		if err != nil || len(problems) != 1 || !strings.Contains(problems[0], "/etc/gone.env, which EnvironmentFile= of /"+own+" (after") {
			t.Errorf("problems %q, err %v", problems, err)
		}
	})
}

// TestUnitEnvReleaseDropinRemedy: every command that takes a new release
// refuses one that needs a drop-in of its own to which no link of the host
// leads, and passes once the owner has made the very link it names, while
// current still leads to the live release, which has no such file.
func TestUnitEnvReleaseDropinRemedy(t *testing.T) {
	const (
		units = "etc/systemd/system/"
		app   = "app.service"
	)
	// shipped is the release's files for unit: its unit file and the drop-in it
	// needs, whose path is own.
	shipped := func(unit string) (files map[string]string, own string) {
		own = units + unit + ".d/a.conf"
		return map[string]string{units + unit: "[Service]\n" + needsA, own: "[Service]\nEnvironment=A=1\n"}, own
	}
	for _, tc := range []struct {
		name, unit   string
		dangling     string // a link of the host to nothing, with the drop-in's name
		link         string // the link the refusal names, "" for the drop-in's own path
		before, then string // the words around it
	}{
		{"no link", app, "", "", "; link ", " to "},
		{"a dangling link", app, "usr/lib/systemd/system/app.service.d/a.conf", "usr/lib/systemd/system/app.service.d/a.conf", "; make the link ", " lead to "},
		// Links several units read are left alone.
		{"a dangling link of the type", app, units + "service.d/a.conf", "", "; link ", " to "},
		{"a dangling link of a prefix", "ataniq-x.service", units + "ataniq-.service.d/a.conf", "", "; link ", " to "},
	} {
		for _, way := range ways {
			t.Run(tc.name+", "+way, func(t *testing.T) {
				files, own := shipped(tc.unit)
				e := active(t)
				if tc.dangling != "" {
					e.symlink("/srv/gone.conf", tc.dangling)
				}
				command := e.offer(way, files)
				e.refused(way, command, "$A", own+" of the release sets it, but no link of the host leads to it")

				_, rest, _ := strings.Cut(e.last, tc.before)
				link, rest, _ := strings.Cut(rest, tc.then)
				target, _, ok := strings.Cut(rest, ";")
				if !ok {
					t.Fatalf("the refusal names no link:\n%s", e.last)
				}
				if want := "/" + orDefault(tc.link, own); link != want {
					t.Errorf("the refusal names the link %q, want %q", link, want)
				}
				if tc.link != "" {
					if err := os.Remove(filepath.Join(e.root, link)); err != nil {
						t.Fatal(err)
					}
				}
				e.symlink(target, strings.TrimPrefix(link, "/"))
				if code := command(); code != ExitOK {
					t.Fatalf("with the link: exit %d\n%s", code, e.last)
				}
				if way == wayInPlace || way == wayFrom {
					if got := e.link("current"); got != "releases/"+rel3 {
						t.Errorf("current -> %q", got)
					}
					if problems := e.unitProblems(rel3); len(problems) != 0 {
						t.Errorf("the live release is judged otherwise: %q", problems)
					}
				}
			})
		}
	}
	t.Run("rollback", func(t *testing.T) {
		files, own := shipped(app)
		e := newEnv(t)
		link := filepath.Join(e.root, own)
		e.symlink("/"+BaseDir+"/current/"+own, own)
		dir := e.release(rel1, "s")
		for p, text := range files {
			e.write(filepath.Join(dir, p), text, 0o644)
		}
		e.sums(dir)
		if code := e.switchTo(rel1); code != ExitOK {
			t.Fatalf("switch 1: exit %d\n%s", code, e.last)
		}
		e.release(rel2, "s")
		if code := e.switchTo(rel2); code != ExitOK {
			t.Fatalf("switch 2: exit %d\n%s", code, e.last)
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if code := e.rollBack("previous"); code != ExitOK {
			t.Fatalf("rollback: exit %d\n%s", code, e.last)
		}
		if !strings.Contains(e.last, "unit environment: WARNING: ") || !strings.Contains(e.last, own+" of the release sets it, but no link") {
			t.Errorf("no warning in the rollback output:\n%s", e.last)
		}
	})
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
	for _, tc := range []struct {
		name                 string
		host, links, release map[string]string
		// wantErr: strings the refusal holds. Without it the link is passed
		// over, and unset says whether $A is then found unset. notErr is a
		// string the refusal does not hold.
		wantErr []string
		notErr  string
		unset   bool
	}{
		{name: "absolute, alone", links: map[string]string{etc + "z.conf": "/srv/gone.conf"},
			host: map[string]string{etc + "a.conf": setsA}},
		{name: "relative, alone", links: map[string]string{etc + "z.conf": "../gone.conf"},
			host: map[string]string{etc + "a.conf": setsA}},
		{name: "a link to a link to nothing", links: map[string]string{etc + "z.conf": "/srv/step.conf", "srv/step.conf": "gone.conf"},
			host: map[string]string{etc + "a.conf": setsA}},
		{name: "it gives no variable", links: map[string]string{etc + "z.conf": "/srv/gone.conf"}, unset: true},
		{name: "the release's drop-in of another name is not read", links: map[string]string{etc + "z.conf": "/srv/gone.conf"},
			release: map[string]string{etc + "a.conf": setsA}, unset: true},

		{name: "the same name with text later on the host", links: map[string]string{etc + "z.conf": "/srv/gone.conf"},
			host: map[string]string{lib + "z.conf": setsA}, wantErr: both("/"+etc+"z.conf", "/"+lib+"z.conf")},
		{name: "the first link and the first text are named", links: map[string]string{etc + "z.conf": "/srv/gone.conf", run + "z.conf": "/srv/gone.conf"},
			host: map[string]string{lib + "z.conf": setsA}, wantErr: both("/"+etc+"z.conf", "/"+lib+"z.conf")},
		{name: "of two such names the first in order is reported", links: map[string]string{etc + "z.conf": "/srv/gone.conf", etc + "b.conf": "/srv/gone.conf"},
			host: map[string]string{lib + "z.conf": setsA, lib + "b.conf": setsA}, wantErr: both("/"+etc+"b.conf", "/"+lib+"b.conf")},
		{name: "the release's drop-in of the same name is not read", links: map[string]string{lib + "z.conf": "/srv/gone.conf"},
			release: map[string]string{etc + "z.conf": setsA}, unset: true},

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
		// current nor previous. The release, which current leads to after the
		// switch, does not hold the file, so nothing will be there.
		{name: "through current before the first switch", links: map[string]string{etc + "z.conf": "/" + BaseDir + "/current/etc/systemd/extra.conf"}, unset: true},
		{name: "through previous before the first switch", links: map[string]string{etc + "z.conf": "/" + BaseDir + "/previous/etc/systemd/extra.conf"}, unset: true},
		{name: "beside current", links: map[string]string{etc + "z.conf": "/" + BaseDir + "/other/x.conf"}, unset: true},
		{name: "a name that begins as current does", links: map[string]string{etc + "z.conf": "/" + BaseDir + "/current.old/x.conf"}, unset: true},
		{name: "through a link of the base folder to a missing place elsewhere",
			links: map[string]string{etc + "z.conf": "/" + BaseDir + "/current/x.conf", BaseDir + "/current": "/srv/gone"}, unset: true},
		{name: "through current, beside the same name with text later on the host",
			links: map[string]string{etc + "z.conf": "/" + BaseDir + "/current/etc/systemd/extra.conf"},
			host:  map[string]string{lib + "z.conf": setsA},
			wantErr: []string{"unit app.service", "/" + etc + "z.conf (after the switch /" + BaseDir + "/releases/" + rel1 + "/etc/systemd/extra.conf)",
				"/" + lib + "z.conf of the host", "does not exist after the switch", "remove the link"},
			notErr: "restore"},

		{name: "a folder of the release", links: map[string]string{etc + "z.conf": "/" + BaseDir + "/current/etc"},
			wantErr: []string{etc + "z.conf (after the switch /" + BaseDir + "/releases/" + rel1 + "/etc) cannot be read", "not a regular file"}},
		{name: "below a file of the release", links: map[string]string{etc + "z.conf": "/" + BaseDir + "/current/bin/app/x.conf"},
			wantErr: []string{etc + "z.conf (after the switch /" + BaseDir + "/releases/" + rel1 + "/bin/app/x.conf) cannot be read",
				" /" + BaseDir + "/releases/" + rel1 + "/bin/app/x.conf: ", "not a directory"}},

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
				if tc.notErr != "" && strings.Contains(err.Error(), tc.notErr) {
					t.Errorf("the refusal holds %q: %v", tc.notErr, err)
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

// afterFile is a file of a release that a link or path of the host leads to in
// the tests of the host as a switch leaves it, afterDir the host's folder of
// drop-ins of the unit app.service, and needsA the line of it that needs $A.
const (
	afterFile = "etc/extra/a.conf"
	afterDir  = "etc/systemd/system/app.service.d"
	needsA    = "ExecStart=/bin/app $A\n"
)

// unitProblems reads release id of releases/ again, as the host is now.
func (e *env) unitProblems(id string) []string {
	e.t.Helper()
	root, err := os.OpenRoot(e.relDir(id))
	if err != nil {
		e.t.Fatal(err)
	}
	defer root.Close()
	rid, _ := ParseID(id)
	rel, err := newRelease(rid, root, e.relDir(id), e.relDir(id), nil, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	problems, _, _, err := e.switcher().unitEnvProblems(rel, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	return problems.lines
}

// symlink makes the link p of the host, a path below the root, to target.
func (e *env) symlink(target, p string) {
	e.t.Helper()
	p = filepath.Join(e.root, p)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		e.t.Fatal(err)
	}
}

// TestUnitEnvAfterTheSwitch: a path of the host that leads through current,
// previous or releases/ID is read as the switch leaves it. The file it leads
// to today, that of the live or the previous release, never decides: a
// release is refused although today's file sets the variable, passes although
// today's lacks it, and is judged the same once it is live.
func TestUnitEnvAfterTheSwitch(t *testing.T) {
	const (
		base  = "/" + BaseDir + "/"
		sets  = "[Service]\nEnvironment=A=1\n"
		lacks = "[Service]\nEnvironment=B=1\n"
		drops = "[Service]\nEnvironment=\n"
	)
	type row struct {
		name  string
		lines string // of the unit, besides its ExecStart=
		link  string // a link of the host, below the root, and its target
		to    string
		host  string // the path of the host a refusal names
		// today is the release whose afterFile is read before the switch,
		// "" when there is none, and after the one whose is read after it.
		today, after string
		pass, fail   string // the file's text that sets A, and that does not
	}
	var (
		dropin = "/" + afterDir + "/z.conf"
		rows   = []row{
			{"drop-in link", "", afterDir + "/z.conf", base + "current/" + afterFile, dropin, rel2, rel3, sets, lacks},
			{"drop-in link, dropping", "Environment=A=1\n", afterDir + "/z.conf", base + "current/" + afterFile, dropin, rel2, rel3, sets, drops},
			{"drop-in folder link", "", afterDir, base + "current/etc/extra", "/" + afterDir + "/a.conf", rel2, rel3, sets, lacks},
			{"environment file", "EnvironmentFile=/etc/app.env\n", "etc/app.env", base + "current/" + afterFile, "/etc/app.env", rel2, rel3, "A=1\n", "B=1\n"},
			{"environment file set empty", "EnvironmentFile=/etc/app.env\n", "etc/app.env", base + "current/" + afterFile, "/etc/app.env", rel2, rel3, "A=1\n", "A=\n"},
			{"glob", "EnvironmentFile=" + base + "cur*/etc/extra/*.conf\n", "", "", base + "current/" + afterFile, rel2, rel3, "A=1\n", "B=1\n"},
			// What an interrupted switch left beside a link goes when that
			// link moves. The glob would read it last.
			{"glob, with a left-over current.new", "EnvironmentFile=" + base + "cur*/etc/extra/*.conf\n", BaseDir + "/current.new", "releases/" + rel2, base + "current/" + afterFile, rel2, rel3, "A=1\n", "B=1\n"},
			{"glob, with a left-over previous.new", "EnvironmentFile=" + base + "prev*/etc/extra/*.conf\n", BaseDir + "/previous.new", "releases/" + rel1, base + "previous/" + afterFile, rel1, rel2, "A=1\n", "B=1\n"},
			{"a left-over current.new by its name", "EnvironmentFile=-" + base + "current.new/" + afterFile + "\nEnvironmentFile=" + base + "current/" + afterFile + "\n", BaseDir + "/current.new", "releases/" + rel2, base + "current/" + afterFile, rel2, rel3, "A=1\n", "B=1\n"},
			{"drop-in link through previous", "", afterDir + "/z.conf", base + "previous/" + afterFile, dropin, rel1, rel2, sets, lacks},
			{"drop-in link through the release", "", afterDir + "/z.conf", base + "releases/" + rel3 + "/" + afterFile, dropin, "", rel3, sets, lacks},
			{"drop-in link through the release, dropping", "Environment=A=1\n", afterDir + "/z.conf", base + "releases/" + rel3 + "/" + afterFile, dropin, "", rel3, sets, drops},
			{"glob over the releases", "EnvironmentFile=" + base + "releases/0003*/" + afterFile + "\n", "", "", base + "releases/" + rel3 + "/" + afterFile, "", rel3, "A=1\n", "B=1\n"},
		}
	)
	const (
		inPlace = "in place"
		fromIn  = "from"
		fromDry = "from, dry"
		staged  = "stage"
	)
	for _, tc := range rows {
		for _, refused := range []bool{true, false} {
			for _, m := range []string{inPlace, fromIn, fromDry, staged} {
				if tc.today == "" && m == inPlace {
					continue // the release is in its place already
				}
				want := "passes"
				if refused {
					want = "refused"
				}
				t.Run(tc.name+", "+want+", "+m, func(t *testing.T) {
					today, after := tc.fail, tc.pass
					if refused {
						today, after = tc.pass, tc.fail
					}
					e := newEnv(t)
					texts := map[string]string{tc.today: today, tc.after: after}
					put := func(dir, id string) {
						if text, ok := texts[id]; ok {
							e.write(filepath.Join(dir, afterFile), text, 0o644)
						}
						if id == rel3 {
							e.write(filepath.Join(dir, "etc/systemd/system/app.service"), "[Service]\n"+tc.lines+needsA, 0o644)
						}
						e.sums(dir)
					}
					for _, id := range []string{rel1, rel2} {
						put(e.release(id, "s"), id)
						if code := e.switchTo(id); code != ExitOK {
							t.Fatalf("switch to %s: exit %d\n%s", id, code, e.last)
						}
					}
					if tc.link != "" {
						e.symlink(tc.to, tc.link)
					}
					var in string
					var mods []func(*Config)
					if m == inPlace {
						put(e.release(rel3, "s"), rel3)
					} else {
						in = e.incoming(rel3, "s")
						put(in, rel3)
						mods = append(mods, from(in))
					}
					if m == fromDry {
						mods = append(mods, func(c *Config) { c.Dry = true })
					}
					e.runner.reset()
					before := e.outside()
					code := 0
					if m == staged {
						code = e.stage(rel3, in)
					} else {
						code = e.switchTo(rel3, mods...)
					}
					if m == fromDry || m == staged {
						if e.outside() != before {
							t.Errorf("%s changed the host", m)
						}
						if len(e.runner.calls) != 0 {
							t.Errorf("%s ran commands: %v", m, e.runner.calls)
						}
					}
					if !refused {
						if !strings.Contains(e.last, "unit environment: 1 variable(s)") {
							t.Errorf("the check did not pass:\n%s", e.last)
						}
						if m == staged {
							return // the comparison with the live release is not this test's
						}
						if code != ExitOK {
							t.Fatalf("exit %d\n%s", code, e.last)
						}
						if m != fromDry {
							if got := e.link("current"); got != "releases/"+rel3 {
								t.Errorf("current -> %q", got)
							}
							if problems := e.unitProblems(rel3); len(problems) != 0 {
								t.Errorf("the live release is judged otherwise: %q", problems)
							}
						}
						return
					}
					if code != ExitFailed {
						t.Fatalf("exit %d, want %d\n%s", code, ExitFailed, e.last)
					}
					place := base + "releases/" + tc.after + "/" + afterFile
					wants := []string{"FAILED: " + CodeUnitEnv, "$A", tc.host}
					if tc.host != place {
						wants = append(wants, tc.host+" (after the switch "+place+")")
					}
					for _, w := range wants {
						if !strings.Contains(e.last, w) {
							t.Errorf("the refusal lacks %q:\n%s", w, e.last)
						}
					}
					if len(e.runner.calls) != 0 {
						t.Errorf("the refusal ran commands: %v", e.runner.calls)
					}
					if cur, prev := e.link("current"), e.link("previous"); cur != "releases/"+rel2 || prev != "releases/"+rel1 {
						t.Errorf("links moved: current -> %q, previous -> %q", cur, prev)
					}
					if _, err := os.Lstat(e.relDir(rel3)); m != inPlace && err == nil {
						t.Errorf("the refused release was imported")
					}
				})
			}
		}
	}

	// A first switch: current is made, and previous is not touched.
	t.Run("first switch", func(t *testing.T) {
		e := newEnv(t)
		dir := e.release(rel1, "s")
		e.write(filepath.Join(dir, afterFile), "A=1\n", 0o644)
		e.write(filepath.Join(dir, "etc/systemd/system/app.service"), "[Service]\nEnvironmentFile="+base+"cur*/"+afterFile+"\n"+needsA, 0o644)
		e.sums(dir)
		e.symlink(base+"previous/"+afterFile, afterDir+"/z.conf")
		if code := e.switchTo(rel1); code != ExitOK {
			t.Fatalf("exit %d\n%s", code, e.last)
		}
		if got := e.link("previous"); got != "" {
			t.Errorf("previous -> %q", got)
		}
		if problems := e.unitProblems(rel1); len(problems) != 0 {
			t.Errorf("the live release is judged otherwise: %q", problems)
		}
	})
	t.Run("without current, previous stays", func(t *testing.T) {
		const old = "0000-eeeeeee"
		problems, _, _, err := problemsWith(t, "app.service", "[Service]\n"+needsA,
			map[string]string{BaseDir + "/releases/" + old + "/" + afterFile: sets},
			map[string]string{BaseDir + "/previous": "releases/" + old, afterDir + "/z.conf": base + "previous/" + afterFile}, nil)
		if err != nil || len(problems) != 0 {
			t.Errorf("problems %q, err %v", problems, err)
		}
	})
}

// TestUnitEnvRollbackReadsPrevious: a rollback reads current as the release it
// goes back to, not as the live one, and so does its dry run. It warns when
// that release lacks the variable, and goes on.
func TestUnitEnvRollbackReadsPrevious(t *testing.T) {
	const (
		sets  = "[Service]\nEnvironment=A=1\n"
		lacks = "[Service]\nEnvironment=B=1\n"
	)
	for _, tc := range []struct {
		name     string
		old, now string // the file's text in the release gone back to, and in the live one
		warns    bool
	}{
		{"the release gone back to lacks it", lacks, sets, true},
		{"the live release lacks it", sets, lacks, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			// A of the first switches, before the link is there.
			first := filepath.Join(e.root, afterDir, "first.conf")
			e.write(first, sets, 0o644)
			for id, text := range map[string]string{rel1: tc.old, rel2: tc.now} {
				dir := e.incoming(id, "s")
				e.write(filepath.Join(dir, afterFile), text, 0o644)
				e.write(filepath.Join(dir, "etc/systemd/system/app.service"), "[Service]\n"+needsA, 0o644)
				e.sums(dir)
			}
			for _, id := range []string{rel1, rel2} {
				if code := e.switchTo(id, from(filepath.Join(e.in, id))); code != ExitOK {
					t.Fatalf("switch to %s: exit %d\n%s", id, code, e.last)
				}
			}
			if err := os.Remove(first); err != nil {
				t.Fatal(err)
			}
			e.symlink("/"+BaseDir+"/current/"+afterFile, afterDir+"/z.conf")

			check := func(what, out string) {
				t.Helper()
				warned := strings.Contains(out, "unit environment: WARNING: ") && strings.Contains(out, "$A") &&
					strings.Contains(out, "(after the switch /"+BaseDir+"/releases/"+rel1+"/"+afterFile+")")
				if warned != tc.warns || !tc.warns && strings.Contains(out, "WARNING") {
					t.Errorf("%s: warned %v, want %v:\n%s", what, warned, tc.warns, out)
				}
			}
			before := digest(t, e.root)
			code := e.switcher(func(c *Config) { c.Dry = true }).RollBack(context.Background(), "previous")
			out := e.out.String()
			e.out.Reset()
			if code != ExitOK {
				t.Fatalf("dry rollback: exit %d\n%s", code, out)
			}
			check("dry rollback", out)
			if digest(t, e.root) != before {
				t.Errorf("the dry rollback changed the host")
			}
			if code := e.rollBack("previous"); code != ExitOK {
				t.Fatalf("rollback: exit %d\n%s", code, e.last)
			}
			check("rollback", e.last)
			if got := e.link("current"); got != "releases/"+rel1 {
				t.Errorf("current -> %q", got)
			}
			if problems := e.unitProblems(rel1); len(problems) != 0 != tc.warns {
				t.Errorf("the live release is judged otherwise: %q", problems)
			}
		})
	}
}

// TestUnitEnvNamesWhatDropsIt: a refusal names the file that dropped a
// variable or lacks it, and what to do about it. It never sends the owner
// into a release: they change or remove what is theirs, or take another
// release.
func TestUnitEnvNamesWhatDropsIt(t *testing.T) {
	const (
		zconf   = afterDir + "/z.conf"
		current = "/" + BaseDir + "/current/"
		place   = "/" + BaseDir + "/releases/" + rel1 + "/"
		extra   = "etc/extra.conf"
		sets    = "Environment=A=1\n"
		elseSet = "set it in a drop-in of the host or take a release that sets it"
		// Where the host links the folder of drop-ins into a release, the
		// owner adds none there and removes nothing behind the link.
		release  = "take a release that sets it"
		folder   = "etc/extra"
		noFolder = "remove the link that leads from /" + afterDir + " to " + place + folder
	)
	for _, tc := range []struct {
		name                 string
		lines                string // of the unit, besides its ExecStart=
		host, links, release map[string]string
		want                 []string // strings the problem holds; nil: there is none
		not                  string
		hint                 string // its last words
		// absent: the last words of the problem of a required file that does
		// not exist, which comes first; "" when there is none.
		absent string
	}{
		{name: "a host drop-in with an empty Environment=", lines: sets,
			host: map[string]string{zconf: "[Service]\nEnvironment=\n"},
			want: []string{"an empty Environment= line of /" + zconf + " drops it"}, hint: "change or remove /" + zconf},
		{name: "a host drop-in with an empty PassEnvironment=", lines: "PassEnvironment=A\n",
			host: map[string]string{zconf: "[Service]\nPassEnvironment=\n"},
			want: []string{"an empty PassEnvironment= line of /" + zconf + " drops it"}, hint: "change or remove /" + zconf},
		{name: "dropped, then set again", lines: sets,
			host: map[string]string{afterDir + "/a.conf": "[Service]\nEnvironment=\n", zconf: "[Service]\nEnvironment=A=2\n"}},
		{name: "set again and dropped by another file", lines: sets,
			host: map[string]string{afterDir + "/a.conf": "[Service]\nEnvironment=\n", afterDir + "/b.conf": "[Service]\nEnvironment=A=2\n", zconf: "[Service]\nEnvironment=\n"},
			want: []string{"line of /" + zconf + " drops it"}, not: "a.conf", hint: "change or remove /" + zconf},
		{name: "dropped, then set empty and dropped again", lines: sets,
			host: map[string]string{afterDir + "/a.conf": "[Service]\nEnvironment=\n", afterDir + "/b.conf": "[Service]\nEnvironment=A=\n", zconf: "[Service]\nEnvironment=\n"},
			want: []string{"no Environment= line of the unit gives it"}, not: "drops it", hint: elseSet},
		{name: "a host drop-in with an empty EnvironmentFile=", lines: "EnvironmentFile=/etc/app.env\n",
			host: map[string]string{"etc/app.env": "A=1\n", zconf: "[Service]\nEnvironmentFile=\n"},
			want: []string{"an empty EnvironmentFile= line of /" + zconf + " drops the files"}, hint: "change or remove /" + zconf},
		{name: "an empty EnvironmentFile=, and a file that lacks it", lines: "EnvironmentFile=/etc/app.env\n",
			host: map[string]string{"etc/app.env": "A=1\n", "etc/b.env": "B=1\n", zconf: "[Service]\nEnvironmentFile=\nEnvironmentFile=/etc/b.env\n"},
			want: []string{"an empty EnvironmentFile= line of /" + zconf, "/etc/b.env has no A line"}, hint: "add A=... to /etc/b.env"},
		{name: "a drop-in of the release that no link leads to drops nothing", lines: sets,
			release: map[string]string{zconf: "[Service]\nEnvironment=\n"}},
		{name: "a drop-in link through current drops it", lines: sets,
			links: map[string]string{zconf: current + extra}, release: map[string]string{extra: "[Service]\nEnvironment=\n"},
			want: []string{"line of /" + zconf + " (after the switch " + place + extra + ") drops it"},
			hint: "remove the link that leads from /" + zconf + " to " + place + extra},
		// The host's link to a drop-in the release ships for the unit: the
		// owner is not told to undo what the release means to apply.
		{name: "a link to the release's own drop-in", lines: sets,
			links: map[string]string{zconf: current + zconf}, release: map[string]string{zconf: "[Service]\nEnvironment=\n"},
			want: []string{"line of /" + zconf + " (after the switch " + place + zconf + ") drops it"}, hint: elseSet},
		{name: "a folder link through current, with an empty Environment=", lines: sets,
			links: map[string]string{afterDir: current + folder}, release: map[string]string{folder + "/a.conf": "[Service]\nEnvironment=\n"},
			want: []string{"line of /" + afterDir + "/a.conf (after the switch " + place + folder + "/a.conf) drops it"}, hint: noFolder},
		{name: "a folder link through current, with an empty EnvironmentFile=", lines: "EnvironmentFile=/etc/app.env\n",
			host:  map[string]string{"etc/app.env": "A=1\n"},
			links: map[string]string{afterDir: current + folder}, release: map[string]string{folder + "/a.conf": "[Service]\nEnvironmentFile=\n"},
			want: []string{"line of /" + afterDir + "/a.conf (after the switch " + place + folder + "/a.conf) drops the files"}, hint: noFolder},
		{name: "a folder link through a link of the host", lines: sets,
			links: map[string]string{afterDir: "/srv/step", "srv/step": current + folder}, release: map[string]string{folder + "/a.conf": "[Service]\nEnvironment=\n"},
			want: []string{"line of /" + afterDir + "/a.conf "}, hint: noFolder},
		{name: "a folder link to the release's own drop-ins", lines: sets,
			links: map[string]string{afterDir: current + afterDir}, release: map[string]string{zconf: "[Service]\nEnvironment=\n"},
			want: []string{"line of /" + zconf + " (after the switch " + place + zconf + ") drops it"}, hint: release},
		{name: "a folder link through current lacks it",
			links: map[string]string{afterDir: current + folder}, release: map[string]string{folder + "/a.conf": "[Service]\nEnvironment=B=1\n"},
			want: []string{"the drop-in /" + afterDir + "/a.conf (after the switch " + place + folder + "/a.conf) does not set it"}, hint: release},
		{name: "a folder link through current to nothing", links: map[string]string{afterDir: current + folder},
			want: []string{"no Environment= line of the unit gives it"}, hint: release},
		{name: "a drop-in link through current lacks it",
			links: map[string]string{zconf: current + extra}, release: map[string]string{extra: "[Service]\nEnvironment=B=1\n"},
			want: []string{"the drop-in /" + zconf + " (after the switch " + place + extra + ") does not set it"}, hint: elseSet},
		{name: "a drop-in link through current sets it, and another file drops it",
			links: map[string]string{afterDir + "/a.conf": current + extra}, release: map[string]string{extra: "[Service]\n" + sets},
			host: map[string]string{zconf: "[Service]\nEnvironment=\n"},
			want: []string{"line of /" + zconf + " drops it"}, not: "does not set it", hint: "change or remove /" + zconf},
		{name: "a file of the release lacks it", lines: "EnvironmentFile=/etc/app.env\n",
			links: map[string]string{"etc/app.env": current + extra}, release: map[string]string{extra: "B=1\n"},
			want: []string{"/etc/app.env (after the switch " + place + extra + ") has no A line"}, hint: elseSet},
		{name: "a file of the host lacks it, and a later one of the release", lines: "EnvironmentFile=/etc/a.env\nEnvironmentFile=/etc/b.env\n",
			host: map[string]string{"etc/a.env": "B=1\n"}, links: map[string]string{"etc/b.env": current + extra}, release: map[string]string{extra: "B=1\n"},
			want: []string{"/etc/a.env has no A line", "/etc/b.env (after the switch " + place + extra + ") has no A line"}, hint: "add A=... to /etc/a.env"},
		{name: "a file of the release sets it empty", lines: "EnvironmentFile=/etc/app.env\n",
			links: map[string]string{"etc/app.env": current + extra}, release: map[string]string{extra: "A=\n"},
			want: []string{"which /etc/app.env (after the switch " + place + extra + ") sets empty"}, hint: "take a release that gives it a value"},
		{name: "the unit of the release sets it empty", lines: "Environment=A=\n",
			want: []string{"which etc/systemd/system/app.service of the release sets empty"}, hint: "take a release that gives it a value"},
		{name: "a file of the host sets it empty", lines: "EnvironmentFile=/etc/app.env\n",
			host: map[string]string{"etc/app.env": "A=\n"},
			want: []string{"which /etc/app.env sets empty"}, hint: "give it a value"},
		{name: "a required file through current is missing", lines: "EnvironmentFile=/etc/app.env\n",
			links: map[string]string{"etc/app.env": current + extra},
			want:  []string{"/etc/app.env (after the switch " + place + extra + "), which the unit requires, does not exist"}, hint: elseSet,
			absent: "unit: correct the link that leads there or take a release that ships it"},
		{name: "a required file named through current is missing", lines: "EnvironmentFile=" + current + extra + "\n",
			want: []string{current + extra + " (after the switch " + place + extra + "), which the unit requires, does not exist"}, hint: elseSet, absent: "unit: take a release that ships it"},
		{name: "a required file of the host is missing", lines: "EnvironmentFile=/etc/app.env\n",
			want: []string{"/etc/app.env, which the unit requires, does not exist"}, hint: "create /etc/app.env with the line A=...", absent: "unit: create it"},
		{name: "no source at all", want: []string{"no Environment= line of the unit gives it"}, hint: elseSet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problems, _, _, err := problemsWith(t, "app.service", "[Service]\n"+tc.lines+needsA, tc.host, tc.links, tc.release)
			t.Logf("problems %q err %v", problems, err)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == nil {
				if len(problems) != 0 {
					t.Errorf("problems %q", problems)
				}
				return
			}
			if tc.absent != "" && len(problems) > 0 {
				if !strings.HasSuffix(problems[0], tc.absent) {
					t.Errorf("the first problem does not end in %q", tc.absent)
				}
				problems = problems[1:]
			}
			if len(problems) != 1 {
				t.Fatalf("%d problems, want 1", len(problems))
			}
			for _, w := range append(tc.want, "$A") {
				if !strings.Contains(problems[0], w) {
					t.Errorf("the problem lacks %q", w)
				}
			}
			if tc.not != "" && strings.Contains(problems[0], tc.not) {
				t.Errorf("the problem holds %q", tc.not)
			}
			hint := problems[0][strings.LastIndex(problems[0], "; ")+2:]
			if hint != tc.hint {
				t.Errorf("hint %q, want %q", hint, tc.hint)
			}
			if strings.Contains(hint, "/"+BaseDir) && !strings.HasPrefix(hint, "remove the link ") {
				t.Errorf("the hint sends the owner into a release: %q", hint)
			}
			// What is offered for removal is a link of the host itself, and
			// never a file behind one.
			if rest, ok := strings.CutPrefix(hint, "remove the link that leads from /"); ok {
				from, _, _ := strings.Cut(rest, " ")
				if _, ok := tc.links[from]; !ok {
					t.Errorf("/%s is no link of the host: %q", from, hint)
				}
			}
		})
	}
}

// TestUnitEnvDropinFolder: a drop-in folder that is not there, or is no
// folder, holds no drop-in and is passed over. One that cannot be read is
// refused, since the switch cannot know what it holds, and a rollback goes on.
func TestUnitEnvDropinFolder(t *testing.T) {
	const own = "etc/systemd/system/app.service.d"
	link := func(target, p string) func(*env) { return func(e *env) { e.symlink(target, p) } }
	for _, tc := range []struct {
		name   string
		folder string
		make   func(*env)
		want   string // the reason of the refusal; "" when it is passed over
		remedy string // "correct or remove it" when empty
	}{
		{"a link to nothing", own, link("/srv/gone", own), "", ""},
		{"a link to nothing in the release", own, link("/"+BaseDir+"/current/etc/gone", own), "", ""},
		{"a link to a regular file", own, func(e *env) {
			e.write(filepath.Join(e.root, "srv/file"), "x\n", 0o644)
			e.symlink("/srv/file", own)
		}, "", ""},
		{"a link below a regular file", own, func(e *env) {
			e.write(filepath.Join(e.root, "srv/file"), "x\n", 0o644)
			e.symlink("/srv/file/below", own)
		}, "", ""},
		{"a link to /dev/null", own, link("/dev/null", own), "", ""},
		{"a fifo", own, func(e *env) {
			if err := os.MkdirAll(filepath.Join(e.root, filepath.Dir(own)), 0o755); err != nil {
				e.t.Fatal(err)
			}
			if err := syscall.Mkfifo(filepath.Join(e.root, own), 0o644); err != nil {
				e.t.Fatal(err)
			}
		}, "", ""},
		{"a loop", own, link("app.service.d", own), "too many levels", ""},
		{"a loop of the folder of the type", "run/systemd/system/service.d", link("service.d", "run/systemd/system/service.d"), "too many levels", ""},
		{"a climb above the root", own, link("../../../../gone", own), "leads out of the root", ""},
		{"a folder without permission", own, func(e *env) {
			if os.Geteuid() == 0 {
				e.t.Skip("root reads a folder of any mode")
			}
			dir := filepath.Join(e.root, own)
			e.write(filepath.Join(dir, "z.conf"), "[Service]\nEnvironment=\n", 0o644)
			if err := os.Chmod(dir, 0); err != nil {
				e.t.Fatal(err)
			}
			e.t.Cleanup(func() { os.Chmod(dir, 0o755) })
		}, "permission denied", ""},
		// previous leads to rel2 after the switch.
		{"a folder without permission in a release", own, func(e *env) {
			if os.Geteuid() == 0 {
				e.t.Skip("root reads a folder of any mode")
			}
			dir := filepath.Join(e.relDir(rel2), "etc/gone")
			if err := os.Mkdir(dir, 0); err != nil {
				e.t.Fatal(err)
			}
			e.t.Cleanup(func() { os.Chmod(dir, 0o755) })
			e.symlink("/"+BaseDir+"/previous/etc/gone", own)
		}, "permission denied", "remove the link that leads from /" + own + " to /" + BaseDir + "/releases/" + rel2 + "/etc/gone\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			for _, id := range []string{rel1, rel2} {
				e.release(id, "s")
				if code := e.switchTo(id); code != ExitOK {
					t.Fatalf("switch to %s: exit %d\n%s", id, code, e.last)
				}
			}
			dir := e.release(rel3, "s")
			e.write(filepath.Join(dir, "etc/systemd/system/app.service"), "[Service]\nEnvironment=A=1\n"+needsA, 0o644)
			e.sums(dir)
			tc.make(e)
			e.runner.reset()
			code := e.switchTo(rel3)
			if tc.want == "" {
				if code != ExitOK || !strings.Contains(e.last, "unit environment: 1 variable(s)") {
					t.Errorf("exit %d\n%s", code, e.last)
				}
				return
			}
			if code != ExitFailed {
				t.Fatalf("exit %d, want %d\n%s", code, ExitFailed, e.last)
			}
			remedy, named := "correct or remove it", "/"+tc.folder+" cannot be read: "
			if tc.remedy != "" {
				remedy, named = tc.remedy, "/"+tc.folder+" (after the switch "
			}
			for _, w := range []string{"step 1/9 verify: FAILED: " + CodeUnitEnv, "unit app.service: drop-in folder " + named, tc.want, "; " + remedy} {
				if !strings.Contains(e.last, w) {
					t.Errorf("the refusal lacks %q:\n%s", w, e.last)
				}
			}
			if len(e.runner.calls) != 0 {
				t.Errorf("the refusal ran commands: %v", e.runner.calls)
			}
			e.unchanged("releases/"+rel2, "verify")

			if code := e.rollBack("previous"); code != ExitOK {
				t.Fatalf("rollback: exit %d\n%s", code, e.last)
			}
			if !strings.Contains(e.last, "unit environment: not checked: ") || !strings.Contains(e.last, "/"+tc.folder) {
				t.Errorf("the rollback does not say what was not checked:\n%s", e.last)
			}
			if got := e.link("current"); got != "releases/"+rel1 {
				t.Errorf("current -> %q", got)
			}
		})
	}
}

// TestUnitEnvSwappedWhileOpened: in a dry run with --from the files of the
// release are those of the incoming folder, whose owner can swap one between
// the look at it and its open, while the switch holds its lock. A fifo nobody
// writes to is never waited on, and nothing that was swapped is read or taken
// for a drop-in that is not there.
func TestUnitEnvSwappedWhileOpened(t *testing.T) {
	const extra = BaseDir + "/releases/" + rel3 + "/etc/extra"
	fifo := func(p string) error { return syscall.Mkfifo(p, 0o644) }
	gone := func(string) error { return nil }
	for _, tc := range []struct {
		name     string
		link, to string // the link of the host
		opened   string // the entry that is swapped as it is opened
		swap     func(p string) error
	}{
		{"a drop-in for a fifo", afterDir + "/z.conf", "/current/" + afterFile, extra + "/a.conf", fifo},
		{"a drop-in for another file", afterDir + "/z.conf", "/current/" + afterFile, extra + "/a.conf",
			func(p string) error { return os.WriteFile(p, []byte("[Service]\n"), 0o644) }},
		{"a drop-in for a link to another file", afterDir + "/z.conf", "/current/" + afterFile, extra + "/a.conf",
			func(p string) error { return os.Symlink("../systemd/app.service", p) }},
		{"a drop-in that goes away", afterDir + "/z.conf", "/current/" + afterFile, extra + "/a.conf", gone},
		{"a drop-in folder for a fifo", afterDir, "/current/etc/extra", extra, fifo},
		{"a drop-in folder for another folder", afterDir, "/current/etc/extra", extra, func(p string) error { return os.Mkdir(p, 0o755) }},
		{"a drop-in folder that goes away", afterDir, "/current/etc/extra", extra, gone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := active(t)
			in := e.incoming(rel3, "2026-11-01")
			e.write(filepath.Join(in, afterFile), "[Service]\nEnvironment=\n", 0o644)
			e.write(filepath.Join(in, "etc/systemd/system/app.service"), "[Service]\nEnvironment=A=1\n"+needsA, 0o644)
			e.sums(in)
			e.symlink("/"+BaseDir+tc.to, tc.link)
			before := e.outside()
			swapped := false
			hostOpenHook = func(p string) {
				if p != tc.opened || swapped {
					return
				}
				swapped = true
				real := filepath.Join(in, strings.TrimPrefix(p, BaseDir+"/releases/"+rel3))
				if err := os.Rename(real, real+".gone"); err != nil {
					t.Error(err)
				}
				if err := tc.swap(real); err != nil {
					t.Error(err)
				}
				t.Cleanup(func() {
					// Wakes an open that waits for a writer.
					if f, err := os.OpenFile(real, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
						f.Close()
					}
				})
			}
			t.Cleanup(func() { hostOpenHook = nil })
			done := make(chan int, 1)
			go func() {
				done <- e.switcher(from(in), func(c *Config) { c.Dry = true }).Switch(context.Background(), rel3)
			}()
			select {
			case code := <-done:
				if code != ExitFailed {
					t.Errorf("exit %d, want %d", code, ExitFailed)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the switch waits on a fifo with the lock held")
			}
			out := e.out.String()
			if !swapped {
				t.Fatalf("%s was never opened:\n%s", tc.opened, out)
			}
			for _, w := range []string{"FAILED: " + CodeUnitEnv, "/" + tc.link, "/" + tc.opened, "changed while it was opened"} {
				if !strings.Contains(out, w) {
					t.Errorf("the refusal lacks %q:\n%s", w, out)
				}
			}
			if e.outside() != before {
				t.Errorf("the dry run changed the host")
			}
		})
	}
}

// TestUnitEnvAfterPackageStep: the packages of the package step may bring a
// drop-in, or the target of a dangling link, that the check of step 1 could
// not see. The units are judged again once the step is done, before a link
// moves: a refusal there is a failure on a changed host.
func TestUnitEnvAfterPackageStep(t *testing.T) {
	const (
		old, now = "2026-11-01", "2026-11-15"
		unit     = "etc/systemd/system/app.service"
		drops    = "[Service]\nEnvironment=\n"
		zconf    = afterDir + "/z.conf"
		vendor   = "usr/lib/systemd/system/app.service.d/v.conf"
		first    = "step 1/9 verify: unit environment: 1 variable(s)"
		second   = "step 3/9 packages: unit environment: 1 variable(s)"
	)
	setsA := func(e *env, dir string) {
		e.write(filepath.Join(dir, unit), "[Service]\nEnvironment=A=1\n"+needsA, 0o644)
		e.sums(dir)
	}
	// setup is a host with rel1 and rel2 switched and rel3, of the given
	// snapshot, whose unit sets $A itself.
	setup := func(t *testing.T, snapshot string) *env {
		e := active(t)
		setsA(e, e.release(rel3, snapshot))
		return e
	}
	// installs makes the package step write text to the file p of the host.
	installs := func(e *env, p, text string, mode os.FileMode) {
		e.runner.hook = func(argv []string) {
			if filepath.Base(argv[0]) == filepath.Base(PackageStepProgram) {
				e.write(filepath.Join(e.root, p), text, mode)
			}
		}
	}
	inhibited := func(e *env) bool {
		_, err := os.Stat(filepath.Join(e.root, StateDir, InhibitFile))
		return err == nil
	}

	for _, tc := range []struct {
		name    string
		link    string // the target of the host's drop-in link zconf
		file    string // what the packages install
		mode    os.FileMode
		from    bool // rel3 is imported by the switch
		wants   []string
		correct string // what the owner removes
	}{
		{"the target of a dangling link", "/usr/share/app/z.conf", "usr/share/app/z.conf", 0o644, false, []string{"$A", "line of /" + zconf + " drops it", "change or remove /" + zconf}, zconf},
		{"a new drop-in, with --from", "", vendor, 0o644, true, []string{"$A", "line of /" + vendor + " drops it", "change or remove /" + vendor}, vendor},
		{"a new drop-in that cannot be read", "", vendor, 0, false, []string{"/" + vendor + " cannot be read", "permission denied"}, vendor},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.mode == 0 && os.Geteuid() == 0 {
				t.Skip("root reads a file of any mode")
			}
			e := active(t)
			var mods []func(*Config)
			if tc.from {
				in := e.incoming(rel3, now)
				setsA(e, in)
				mods = append(mods, from(in))
			} else {
				setsA(e, e.release(rel3, now))
			}
			if tc.link != "" {
				e.symlink(tc.link, zconf)
			}
			installs(e, tc.file, drops, tc.mode)
			highest := e.highest()
			if code := e.switchTo(rel3, mods...); code != ExitFailed {
				t.Fatalf("exit %d, want %d\n%s", code, ExitFailed, e.last)
			}
			for _, w := range append(tc.wants, first, "step 3/9 packages: FAILED: "+CodeUnitEnv,
				"current was not moved, but the packages were changed: correct what is named here, acknowledge the outcome owed and switch again without --from") {
				if !strings.Contains(e.last, w) {
					t.Errorf("the output lacks %q:\n%s", w, e.last)
				}
			}
			if strings.Contains(e.last, "nothing was stopped or changed") {
				t.Errorf("the refusal says that nothing was changed:\n%s", e.last)
			}
			e.unchanged("releases/"+rel2, "packages")
			if got := e.link("previous"); got != "releases/"+rel1 {
				t.Errorf("previous -> %q", got)
			}
			if got := e.highest(); got != highest {
				t.Errorf("highest counter %s, want %s: no counter is used", got, highest)
			}
			if rec := e.record(); rec.Error != CodeUnitEnv || rec.PackageSnapshot != now || rec.PackageState == PackageUnknown || !rec.ServicesStopped {
				t.Errorf("record: %+v", rec)
			}
			if !inhibited(e) {
				t.Errorf("decisions are not inhibited")
			}
			if e.runner.called("stop-all") != 1 || e.runner.called("ah-noaicheck") != 1 || e.runner.called("validate-units") != 0 {
				t.Errorf("commands: %v", e.runner.calls)
			}

			// The owner corrects it, and the same switch passes, without --from.
			if err := os.Remove(filepath.Join(e.root, tc.correct)); err != nil {
				t.Fatal(err)
			}
			e.runner.hook = nil
			e.runner.reset()
			if code := e.switchTo(rel3); code != ExitOK {
				t.Fatalf("after the correction: exit %d\n%s", code, e.last)
			}
			if e.runner.called("ah-pkgstep") != 0 {
				t.Errorf("the package step ran again: %v", e.runner.calls)
			}
			if e.link("current") != "releases/"+rel3 || inhibited(e) {
				t.Errorf("current -> %q, inhibited %v", e.link("current"), inhibited(e))
			}
		})
	}

	t.Run("a harmless install", func(t *testing.T) {
		e := setup(t, now)
		installs(e, vendor, "[Service]\nEnvironment=B=1\n", 0o644)
		if code := e.switchTo(rel3); code != ExitOK {
			t.Fatalf("exit %d\n%s", code, e.last)
		}
		done, again, moved := strings.Index(e.last, "package step done"), strings.Index(e.last, second), strings.Index(e.last, "previous -> ")
		if !strings.Contains(e.last, first) || done < 0 || again < done || moved < again {
			t.Errorf("not checked in step 1, and again between the package step and the links:\n%s", e.last)
		}
	})
	t.Run("an unchanged snapshot is checked once", func(t *testing.T) {
		e := setup(t, old)
		if code := e.switchTo(rel3); code != ExitOK {
			t.Fatalf("exit %d\n%s", code, e.last)
		}
		if !strings.Contains(e.last, first) || strings.Contains(e.last, second) {
			t.Errorf("not checked once:\n%s", e.last)
		}
	})
	t.Run("a rollback over two snapshots", func(t *testing.T) {
		e := newEnv(t)
		setsA(e, e.release(rel1, old))
		if code := e.switchTo(rel1); code != ExitOK {
			t.Fatalf("switch 1: exit %d\n%s", code, e.last)
		}
		e.release(rel2, now)
		if code := e.switchTo(rel2); code != ExitOK {
			t.Fatalf("switch 2: exit %d\n%s", code, e.last)
		}
		installs(e, vendor, drops, 0o644)
		if code := e.rollBack("previous"); code != ExitOK {
			t.Fatalf("rollback: exit %d\n%s", code, e.last)
		}
		if !strings.Contains(e.last, first) || !strings.Contains(e.last, "step 3/9 packages: unit environment: WARNING: ") || !strings.Contains(e.last, "/"+vendor) {
			t.Errorf("no warning after the package step:\n%s", e.last)
		}
		if got := e.link("current"); got != "releases/"+rel1 {
			t.Errorf("current -> %q", got)
		}
	})
	t.Run("a dry run", func(t *testing.T) {
		e := setup(t, now)
		before := digest(t, e.root)
		if code := e.switchTo(rel3, func(c *Config) { c.Dry = true }); code != ExitOK {
			t.Fatalf("exit %d\n%s", code, e.last)
		}
		if want := "\nstep 3/9 packages: would check the unit environment again: this dry run cannot see what the packages change\n"; !strings.Contains(e.last, want) {
			t.Errorf("the output lacks %q:\n%s", want, e.last)
		}
		if digest(t, e.root) != before || len(e.runner.calls) != 0 {
			t.Errorf("the dry run changed the host or ran commands: %v", e.runner.calls)
		}
	})
}

// TestUnitEnvDropinFolderListingBreaksOff: the entries a listing gave before it
// broke off are not taken for all of them.
func TestUnitEnvDropinFolderListingBreaksOff(t *testing.T) {
	e := active(t)
	dir := e.release(rel3, "2026-11-01")
	e.write(filepath.Join(dir, "etc/systemd/system/app.service"), "[Service]\nEnvironment=A=1\n"+needsA, 0o644)
	e.sums(dir)
	e.write(filepath.Join(e.root, afterDir, "a.conf"), "[Service]\n", 0o644)
	e.write(filepath.Join(e.root, afterDir, "z.conf"), "[Service]\nEnvironment=\n", 0o644)
	read := readHostDir
	t.Cleanup(func() { readHostDir = read })
	readHostDir = func(f *os.File) ([]fs.DirEntry, error) {
		ents, err := read(f)
		if err != nil {
			return nil, err
		}
		return ents[:1], &fs.PathError{Op: "readdirent", Path: f.Name(), Err: syscall.EIO}
	}
	if code := e.switchTo(rel3); code != ExitFailed {
		t.Fatalf("exit %d, want %d\n%s", code, ExitFailed, e.last)
	}
	for _, w := range []string{"step 1/9 verify: FAILED: " + CodeUnitEnv, "unit app.service: drop-in folder /" + afterDir + " cannot be read: readdirent /" + afterDir + ": ", "input/output error", "correct or remove it"} {
		if !strings.Contains(e.last, w) {
			t.Errorf("the refusal lacks %q:\n%s", w, e.last)
		}
	}
	if len(e.runner.calls) != 0 {
		t.Errorf("the refusal ran commands: %v", e.runner.calls)
	}
	e.unchanged("releases/"+rel2, "verify")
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
// dangles today may lead to a file once the switch is done. Here that file
// drops the variable of the unit, so a switch that passed over the link would
// start the service without it. The check reads the file, and refuses before
// anything is stopped, moved or kept, however the link gets there.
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
				for _, want := range []string{CodeUnitEnv, "$A", "/" + dropin, "remove the link", "after the switch"} {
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
	if got, err := resolveHost(&hostView{root: root}, filepath.Join(dir, "top")); err != nil || got != devNull {
		t.Errorf("a link that climbs to the root: %q, %v, want %q", got, err, devNull)
	}
	if got, err := resolveHost(&hostView{root: root}, filepath.Join(dir, "above")); !errors.Is(err, errHostEscape) {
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

// TestUnitEnvProblemsPastTheBound: the problems a refusal does not show are
// counted and get no line, and those it shows are the first of all.
func TestUnitEnvProblemsPastTheBound(t *testing.T) {
	made := 0
	p := envProblems{max: 2}
	for _, s := range []string{"a", "b", "c", "d"} {
		p.add(func() string { made++; return s })
	}
	if made != 2 || !slices.Equal(p.lines, []string{"a", "b"}) || p.more != 2 {
		t.Errorf("%d lines made, %+v", made, p)
	}

	e := newEnv(t)
	dir := e.release(rel1, "s")
	e.write(filepath.Join(dir, "etc/systemd/system/app.service"), "[Service]\nEnvironmentFile=/etc/gone.env\nEnvironment=B=\nExecStart=/bin/app $A $B $C $D $E $F $G\n", 0o644)
	e.write(filepath.Join(dir, afterDir+"/a.conf"), "[Service]\nEnvironment=A=1 C=1\n", 0o644)
	e.sums(dir)
	all := e.unitProblems(rel1)
	if len(all) != 8 {
		t.Fatalf("%d problems, want 8: %q", len(all), all)
	}
	if code := e.switchTo(rel1); code != ExitFailed {
		t.Fatalf("exit %d", code)
	}
	if want := strings.Join(all[:maxEnvProblems], "; ") + "; and 2 more; nothing was stopped"; !strings.Contains(e.last, want) {
		t.Errorf("the refusal lacks %q:\n%s", want, e.last)
	}
}

func orDefault(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
