package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestHelpFitsOneScreen(t *testing.T) {
	m := newMachine(t)
	for _, args := range [][]string{{"--help"}, {"help"}, {"-h"}, {"open", "--help"}} {
		if s := m.ok(args...); s.out != usageText {
			t.Errorf("%v does not print the help", args)
		}
	}
	lines := strings.Split(strings.TrimSpace(usageText), "\n")
	if len(lines) > 23 {
		t.Errorf("the help has %d lines", len(lines))
	}
	for _, l := range lines {
		if len(l) > 80 {
			t.Errorf("a line of the help is too long: %s", l)
		}
	}
}

func TestVersion(t *testing.T) {
	m := newMachine(t)
	for _, verb := range []string{"version", "--version"} {
		if s := m.ok(verb); s.out != "ataniq "+version+"\n" {
			t.Errorf("%s says %q", verb, s.out)
		}
	}
}

func TestWrongUsage(t *testing.T) {
	m := newMachine(t)
	for _, args := range [][]string{
		{}, {"new"}, {"new", "a", "/b", "SECRET"}, {"new", "a", ""}, {"open"}, {"open", "a", "SECRET"},
		{"stop"}, {"remove"}, {"remove", "a", "SECRET"}, {"list", "SECRET"}, {"version", "SECRET"}, {"SECRET"}, {""},
	} {
		s := m.runCtx(context.Background(), args...)
		if s.code != exitUsage || !strings.Contains(s.errout, "ataniq new NAME") || s.out != "" {
			t.Errorf("%q: status %d, %q", args, s.code, s.errout)
		}
		if strings.Contains(s.errout, "SECRET") {
			t.Errorf("%q: an argument is repeated", args)
		}
	}
}

func TestNotAsRoot(t *testing.T) {
	m := newMachine(t)
	m.uid = 0
	for _, args := range [][]string{{"new", "notes"}, {"open", "notes"}, {"stop", "notes"}, {"remove", "notes"}, {"list"}} {
		m.refused(args, "does not run as root", "without sudo")
	}
}

func TestNoLogin(t *testing.T) {
	m := newMachine(t)
	delete(m.env, "XDG_RUNTIME_DIR")
	m.refused([]string{"list"}, "ordinary login")
}

func TestNew(t *testing.T) {
	m := newMachine(t)
	s := m.ok("new", "notes")
	has(t, s.out, m.base+"/h/ataniq/notes", clientVersion, pinSHA256, "like a download",
		"reach all that your own account can reach", "Nobody outside the project has audited the sandbox",
		"ataniq open notes")
	has(t, s.out, "taken from "+m.base+"/bin/"+program(t)+"\n")
	if ag := m.agent("notes"); ag.Inputs.Executables.Bwrap != m.base+"/tools/bwrap" || ag.Inputs.Executables.Probe != "/usr/lib/ataniq/ataniq-probe" {
		t.Errorf("the tools are %+v", ag.Inputs.Executables)
	}
	if got := m.startedNames(); len(got) != 0 {
		t.Errorf("new started %v", got)
	}
	m.refused([]string{"new", "notes"}, `already an agent "notes"`, "ataniq open notes")
}

func TestNewInAFolder(t *testing.T) {
	m := newMachine(t)
	t.Chdir(m.base + "/h")
	m.ok("new", "one", "notes")
	if got := m.agent("one").Folder; got != m.base+"/h/notes" {
		t.Errorf("the folder is %s", got)
	}
}

func TestNewRefusals(t *testing.T) {
	m := newMachine(t)
	t.Chdir(m.base + "/h")
	m.refused([]string{"new", "two", m.base + "/h"}, "home")
	m.refused([]string{"new", "Two"}, "a-z, 0-9 and -")
	m.refused([]string{"new", "two-"}, "must not end with -")
}

func TestNewInAMissingFolder(t *testing.T) {
	m := newMachine(t)
	t.Chdir(m.base + "/h")
	m.refused([]string{"new", "two", "missing"}, m.base+"/h/missing", "make it first")
}

func TestMissingPrerequisites(t *testing.T) {
	denied := errors.New("bwrap: setting up uid map: Permission denied")
	for name, tc := range map[string]struct {
		lack  func(*machine)
		words []string
	}{
		"bubblewrap": {func(m *machine) { m.bwrapErr = errors.New("no") }, []string{"1. bubblewrap", "sudo apt install bubblewrap"}},
		"namespaces off": {func(m *machine) { m.sandboxErr = denied; m.settings["user.max_user_namespaces"] = "0" },
			[]string{"1. user namespaces", "user.max_user_namespaces=15000", "/etc/sysctl.d", "Permission denied"}},
		"namespaces for root": {func(m *machine) { m.sandboxErr = denied; m.settings["kernel.unprivileged_userns_clone"] = "0" },
			[]string{"1. user namespaces", "kernel.unprivileged_userns_clone=1"}},
		"AppArmor, its profile lost": {func(m *machine) {
			m.sandboxErr = denied
			m.settings["kernel.apparmor_restrict_unprivileged_userns"] = "1"
		}, []string{"1. user namespaces", "AppArmor", "\n   sudo apt install --reinstall -o Dpkg::Options::=--force-confmiss apparmor\n   sudo systemctl reload apparmor\n", "Permission denied"}},
		"AppArmor, its profile is an extra": {func(m *machine) {
			m.sandboxErr = denied
			m.settings["kernel.apparmor_restrict_unprivileged_userns"] = "1"
			m.files = map[string]bool{"/usr/share/apparmor/extra-profiles/bwrap-userns-restrict": true}
		}, []string{"1. user namespaces", "\n   sudo cp /usr/share/apparmor/extra-profiles/bwrap-userns-restrict /etc/apparmor.d/\n   sudo systemctl reload apparmor\n"}},
		"AppArmor, its profile not loaded": {func(m *machine) {
			m.sandboxErr = denied
			m.settings["kernel.apparmor_restrict_unprivileged_userns"] = "1"
			m.files = map[string]bool{"/etc/apparmor.d/bwrap-userns-restrict": true}
		}, []string{"1. user namespaces", "its AppArmor profile:\n   sudo systemctl reload apparmor\n"}},
		"namespaces, no reason": {func(m *machine) { m.sandboxErr = denied }, []string{"1. user namespaces", "container", "Permission denied"}},
		"systemd":               {func(m *machine) { m.systemdErr = errors.New("no bus") }, []string{"1. a systemd of your own login", "dbus-user-session", "no bus"}},
		"old systemd":           {func(m *machine) { m.systemdVersion = 252 }, []string{"1. a newer systemd", "252", "254"}},
		"probe":                 {func(m *machine) { m.noProgram = probeProgram }, []string{"1. ataniq-probe", "Install the package of Ataniq again"}},
		"console":               {func(m *machine) { m.noProgram = consoleProgram }, []string{"1. ataniq-console"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			tc.lack(m)
			s := m.refused([]string{"new", "notes"}, append(tc.words, "nothing was made", "run the same command again")...)
			if strings.Contains(s.errout, "\n2. ") {
				t.Errorf("more than one thing is missing:\n%s", s.errout)
			}
			if _, err := os.Lstat(m.base + "/h/.local"); err == nil {
				t.Error("something was made")
			}
		})
	}
}

func TestAllMissingAreNamed(t *testing.T) {
	m := newMachine(t)
	m.bwrapErr, m.systemdErr, m.noProgram = errors.New("no"), errors.New("no bus"), holderProgram
	m.settings["user.max_user_namespaces"] = "0"
	m.refused([]string{"new", "notes"}, "1. bubblewrap", "2. user namespaces", "3. a systemd", "4. ataniq-holder")
	if err := os.Remove(m.base + "/bin/" + program(t)); err != nil {
		t.Fatal(err)
	}
	m.refused([]string{"new", "notes"}, "1. bubblewrap", "4. ataniq-holder", "5. the client", "install version "+builtInPin+" or newer")
}

// A setting that forbids user namespaces to others does not matter where
// bubblewrap itself may use them.
func TestTheTrialDecides(t *testing.T) {
	m := newMachine(t)
	m.settings["kernel.apparmor_restrict_unprivileged_userns"] = "1"
	m.ok("new", "notes")
}

func TestMissingClient(t *testing.T) {
	m := newMachine(t)
	if err := os.Remove(m.base + "/bin/" + program(t)); err != nil {
		t.Fatal(err)
	}
	m.refused([]string{"new", "notes"}, "in your PATH", "install version "+builtInPin+" or newer")
	m.installClient(clientData + "changed")
	m.refused([]string{"new", "notes"}, "not version "+clientVersion)
	m.clientSays("2.1.350")
	m.refused([]string{"new", "notes"}, "is version 2.1.350 of the client, and Ataniq needs version "+builtInPin+" or newer")
	m.clientSays("hello")
	m.refused([]string{"new", "notes"}, "does not say which version")
	if s := m.ok("list"); !strings.Contains(s.out, "no agents yet") {
		t.Errorf("there is an agent:\n%s", s.out)
	}
	// Without a sandbox to ask it in, it is not known to be a wrong one.
	m.sandboxErr = errors.New("no")
	if s := m.refused([]string{"new", "notes"}, "1. user namespaces"); strings.Contains(s.errout, "\n2. ") {
		t.Errorf("the client is blamed:\n%s", s.errout)
	}
}

const notTested = "Ataniq was not tested with version "

func TestNewWithAnUntestedClient(t *testing.T) {
	m := newMachine(t)
	if s := m.ok("new", "one"); strings.Contains(s.out, notTested) {
		t.Errorf("the tested client is not known:\n%s", s.out)
	}
	m.installClient("\x7fELF a later client\n")
	m.clientSays("9.9.10 (x)")
	s := m.ok("new", "notes")
	if n := strings.Count(s.out, notTested+"9.9.10 of the client. Its sandbox is checked at every start, as always, so you can go on.\n"); n != 1 {
		t.Errorf("it is told %d times:\n%s", n, s.out)
	}
	has(t, s.out, "version 9.9.10, in")
	for range 2 {
		if s := m.ok("open", "notes"); strings.Contains(s.out, notTested) {
			t.Errorf("open says it again:\n%s", s.out)
		}
		m.ok("stop", "notes")
	}
}

// The key of the window's commands does nothing before the window is there. Without
// ignoreQuit this ends the test program.
func TestQuitKeyBeforeTheWindow(t *testing.T) {
	ignoreQuit()
	for range 3 {
		if err := syscall.Kill(os.Getpid(), syscall.SIGQUIT); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(50 * time.Millisecond)
}
