package pushrequest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// TestSecretIsNotPrinted: a value that holds the token prints without it.
func TestSecretIsNotPrinted(t *testing.T) {
	l := newLab(t)
	token := secret(func() string { return theToken })
	a := newAPI(&l.s, l.clock)
	a.actions = token
	a.made = []secret{token}
	for _, f := range []string{"%v", "%+v", "%#v", "%s", "%x"} {
		l.noSecret(f, fmt.Sprintf(f, a))
		l.noSecret(f, fmt.Sprintf(f, token))
	}
}

// TestJournalThatCannotBeUsed: without a journal the push is not made.
func TestJournalThatCannotBeUsed(t *testing.T) {
	for name, spoil := range map[string]func(l *lab){
		"others can write it":        func(l *lab) { l.write("journal/"+journalName, "", 0o666) },
		"it holds something else":    func(l *lab) { l.write("journal/"+journalName, "x\n", 0o600) },
		"others can open the folder": func(l *lab) { l.must(os.Chmod(l.s.Journal, 0o750)) },
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			l.feature("one", map[string]string{"one.txt": "1\n"})
			spoil(l)
			out, err, _ := l.run(func(p *Program) error { return p.Push(context.Background(), "") })
			if err == nil {
				t.Fatal("no error")
			}
			l.want(out, Stopped)
			l.untouched()
		})
	}
	t.Run("the line before the push cannot be written", func(t *testing.T) {
		l := newLab(t)
		l.feature("one", map[string]string{"one.txt": "1\n"})
		// A scanner is the last thing that runs before the push and can still
		// change something: it puts a link in the journal's place.
		l.write("scan-name", "#!/bin/sh\ncat >/dev/null; ln -s '"+l.dir+"/elsewhere' '"+l.s.Journal+"/"+journalName+"'; echo '[]'\n", 0o755)
		out, err, _ := l.run(func(p *Program) error { return p.Push(context.Background(), "") })
		if err == nil {
			t.Fatal("no error")
		}
		l.want(out, Stopped)
		l.untouched()
	})
}

// TestStopSignal: the program is told to stop while git is at work on the push.
// It notes that the end is not known, and the next start finds it.
func TestStopSignal(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	ctx, cancel := context.WithCancel(context.Background())
	out, err, _ := l.run(func(p *Program) error {
		step := p.step
		p.step = func(name string) {
			step(name)
			if name == "push-noted" {
				cancel()
			}
		}
		return p.Push(ctx, "")
	})
	if err != nil {
		t.Fatal(err)
	}
	l.refused(out, Unclear, "not-read")
	if len(l.gh.revoked) != 1 {
		t.Fatal("cancellation prevented revocation")
	}
	if l.pushes() != 0 {
		t.Fatal("GitHub moved")
	}
	l.want(l.push(), Pushed, RunStarted)
	if l.pushes() != 1 || l.farHead(r.Branch) != r.New {
		t.Fatalf("%d pushes", l.pushes())
	}

	// Told to stop before that, it says nothing about GitHub.
	l = newLab(t)
	l.feature("one", map[string]string{"one.txt": "1\n"})
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	out, err, _ = l.run(func(p *Program) error { return p.Push(ctx, "") })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v", err)
	}
	l.want(out, Stopped)
	l.untouched()
}

// killedLab names the bench for the process of TestKilledStart that is killed.
const killedLab = "ATANIQ_TEST_KILLED_LAB"

// TestKilledStart: a start that is killed cannot remove its work folder. The
// next one that takes the lock does, and takes nothing else away.
func TestKilledStart(t *testing.T) {
	if dir := os.Getenv(killedLab); dir != "" {
		p, err := New(sampleSettings(dir), func(Outcome) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		p.from, p.LoadPolicy = "file://"+dir+"/far.git", policyOfTest
		t.Fatal("not killed: ", p.Push(context.Background(), ""))
	}
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "not public yet\n"})
	scanner := l.read(l.dir + "/scan-secret")
	l.write("scan-secret", "#!/bin/sh\ncat >/dev/null\nkill -9 $PPID\n", 0o755)
	kill := func() string {
		t.Helper()
		before := l.inWork()
		cmd := exec.Command(os.Args[0], "-test.run=^TestKilledStart$")
		cmd.Env = append(os.Environ(), killedLab+"="+l.dir)
		out, _ := cmd.CombinedOutput()
		if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || ws.Signal() != syscall.SIGKILL {
			t.Fatalf("the start was not killed: %v\n%s", cmd.ProcessState, out)
		}
		left := slices.DeleteFunc(l.inWork(), func(n string) bool { return slices.Contains(before, n) })
		if len(left) != 1 || !strings.Contains(l.read(filepath.Join(l.s.Journal, worksName, left[0], "material")), "not public yet") {
			t.Fatalf("the killed start left %q", left)
		}
		return left[0]
	}
	// A second killed start removes what the first left.
	first := kill()
	second := kill()
	if slices.Contains(l.inWork(), first) {
		t.Error("the first folder is still there")
	}
	l.write("scan-secret", scanner, 0o755)

	works := filepath.Join(l.s.Journal, worksName)
	in := func(name string) string { return filepath.Join(works, name) }
	other := filepath.Join(l.dir, "elsewhere")
	for _, d := range []string{other, in("ataniq-push-"), in("ataniq-push-12x"), in("ataniq-push-12345678901"), in("ataniq-push-3"), in("ataniq-push-4"), in("x")} {
		l.must(os.Mkdir(d, 0o700))
	}
	l.must(os.WriteFile(filepath.Join(other, "keep"), nil, 0o600))
	l.must(os.Symlink(other, in("ataniq-push-1")))
	l.must(os.WriteFile(in("ataniq-push-2"), nil, 0o700))
	l.must(os.Chmod(in("ataniq-push-3"), 0o750))
	unlock, err := lockWorkDir(in("ataniq-push-4")) // a check that is at work
	l.must(err)

	// check does not hold the lock of the journal and removes nothing.
	l.left = l.inWork()
	if !slices.Contains(l.left, second) {
		t.Fatalf("beside the journal is %q", l.left)
	}
	l.want(l.check(), Ready)
	l.left = slices.DeleteFunc(l.left, func(n string) bool { return n == second })
	l.want(l.push(), Pushed, RunStarted)
	if l.pushes() != 1 || l.farHead(r.Branch) != r.New {
		t.Errorf("%d pushes", l.pushes())
	}
	if _, err := os.Stat(filepath.Join(other, "keep")); err != nil {
		t.Error("the program followed a link")
	}
	unlock()
	l.left = slices.DeleteFunc(l.left, func(n string) bool { return n == "ataniq-push-4" })
	l.want(l.verdict(""), RunWaits)

	// The folder itself must be the user's own.
	l.must(os.Chmod(works, 0o755))
	out, err, _ := l.run(func(p *Program) error { return p.Push(context.Background(), "") })
	if err == nil {
		t.Error("no error")
	}
	l.want(out, Stopped)
}

// TestStatus shows requests that are closed, that wait, and that were tried.
func TestStatus(t *testing.T) {
	l := newLab(t)
	status := func(commit string) []Outcome {
		t.Helper()
		return l.do(func(p *Program) error { return p.Status(commit) })
	}
	l.want(status(""))
	a := l.feature("a", map[string]string{"x": "SECRETMARK\n"})
	l.refused(l.push(), ScanRefused, "secret-found")
	b := l.feature("b", map[string]string{".github/workflows/ci.yml": "other\n"})
	l.refused(l.push(), OwnerFirst, "content")
	l.refused(l.push(), OwnerFirst, "content")
	if n := strings.Count(l.read(l.s.Journal+"/"+journalName), "\n"); n != 2 {
		t.Errorf("%d lines for two refusals", n)
	}
	out := status("")
	l.want(out, ScanRefused, OwnerFirst)
	if !out[0].Noted || out[0].New != a.New || out[1].New != b.New || len(out[1].Paths) != 1 {
		t.Errorf("status %+v", out)
	}
	l.want(status(b.New), OwnerFirst)
	l.want(status(l.develop))
	if len(l.gh.asked) != 0 {
		t.Errorf("GitHub was asked: %q", l.gh.asked)
	}
	c := l.feature("c", map[string]string{"c": "c\n"})
	l.write("far.git/hooks/pre-receive", "#!/bin/sh\nexit 1\n", 0o755)
	l.refused(l.push(), Unclear, "not-there")
	l.want(status(c.New), Unclear)
	l.verdict("")
	l.want(status(c.New), Unclear)
	l.must(os.Remove(l.far + "/hooks/pre-receive"))
	l.want(l.push(), Pushed, RunStarted)
	l.want(status(c.New), Pushed)
}

// TestMirrorOfAnotherAccount: the mirror must belong to the account that the
// settings name, and to the running user when they name none.
func TestMirrorOfAnotherAccount(t *testing.T) {
	l := newLab(t)
	l.feature("one", map[string]string{"one.txt": "1\n"})
	me, other := uint32(os.Geteuid()), uint32(os.Geteuid())+1
	l.s.MirrorOwner = &me
	l.want(l.check(), Ready)
	l.s.MirrorOwner = &other
	out, err, _ := l.run(func(p *Program) error { return p.Check(context.Background()) })
	if err == nil {
		t.Error("no error")
	}
	l.want(out, Stopped)
}
