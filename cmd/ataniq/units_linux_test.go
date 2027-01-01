package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestSystemdRun(t *testing.T) {
	got := systemdRun(unit{
		Name: "x.service", Description: "An X", Properties: []string{"Restart=no"}, Env: []string{"A=b"},
		Argv: []string{"/bin/x", "--flag", "$HOME; a b"},
	})
	want := []string{
		"systemd-run", "--user", "--quiet", "--collect", "--expand-environment=no",
		"--unit=x.service", "--description=An X",
		"--property=Type=exec", "--property=KillMode=control-group", "--property=NoNewPrivileges=yes",
		"--property=Restart=no", "--setenv=A=b", "--", "/bin/x", "--flag", "$HOME; a b",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%q, want\n%q", got, want)
	}
	got = systemdRun(unit{Name: "x.service", Argv: []string{"/bin/x"}, AskOne: true})
	if all := strings.Join(got, " "); strings.Count(all, "KillMode=") != 1 || !strings.Contains(all, " --property=KillMode=mixed ") {
		t.Errorf("a unit whose program alone is asked to stop: %q", got)
	}
}

// answering is a systemd whose programs give one answer.
func answering(r result, err error) (systemd, *[]string) {
	var asked []string
	return systemd{func(argv ...string) (result, error) {
		asked = argv
		return r, err
	}}, &asked
}

func TestSystemdRunning(t *testing.T) {
	for state, want := range map[string]bool{
		"active": true, "activating": true, "deactivating": true, "reloading": true, "inactive": false, "failed": false,
	} {
		s, asked := answering(result{out: state + "\n"}, nil)
		if got, err := s.Running("x.service"); got != want || err != nil {
			t.Errorf("%s: %v, %v", state, got, err)
		}
		if got := strings.Join(*asked, " "); got != "systemctl --user show --property=ActiveState --value x.service" {
			t.Errorf("asked %q", got)
		}
	}
	for _, r := range []result{{}, {code: 1, errout: "Failed to connect to bus\nmore"}} {
		s, _ := answering(r, nil)
		if _, err := s.Running("x.service"); err == nil {
			t.Errorf("%+v is an answer", r)
		}
	}
}

func TestSystemdVersion(t *testing.T) {
	for out, want := range map[string]int{"257.4-1\n": 257, "255 (255.4)": 255, "v254~rc1": 254} {
		s, _ := answering(result{out: out}, nil)
		if got, err := s.Version(); got != want || err != nil {
			t.Errorf("%q: %d, %v", out, got, err)
		}
	}
	s, _ := answering(result{out: "new"}, nil)
	if _, err := s.Version(); err == nil {
		t.Error("a version without a number is one")
	}
	s, _ = answering(result{}, errors.New("not found"))
	if _, err := s.Version(); err == nil {
		t.Error("a missing systemctl has a version")
	}
}

func TestSystemdStop(t *testing.T) {
	s, asked := answering(result{code: notLoaded, errout: "Unit x.service not loaded."}, nil)
	if err := s.Stop("x.service", "y.service"); err != nil {
		t.Errorf("a unit that is not there: %v", err)
	}
	if got := strings.Join(*asked, " "); got != "systemctl --user stop x.service y.service" {
		t.Errorf("asked %q", got)
	}
	s, _ = answering(result{code: 1, errout: "Job \x1b failed\nmore"}, nil)
	if err := s.Stop("x.service"); err == nil || err.Error() != "systemctl says: Job ? failed" {
		t.Errorf("the error is %v", err)
	}
}

func TestSystemdTimer(t *testing.T) {
	for _, c := range []struct {
		state, want string // of the timer, and the last call
		enable      bool
		err         error
	}{
		{"loaded", "systemctl --user enable --now --quiet x.timer", true, nil},
		{"loaded", "systemctl --user disable --now --quiet x.timer", false, nil},
		{"not-found", "systemctl --user show --property=LoadState --value x.timer", true, errNotInstalled},
		{"not-found", "systemctl --user show --property=LoadState --value x.timer", false, nil},
	} {
		s, asked := answering(result{out: c.state + "\n"}, nil)
		turn := s.Disable
		if c.enable {
			turn = s.Enable
		}
		if err := turn("x.timer"); err != c.err {
			t.Errorf("%+v: %v", c, err)
		}
		if got := strings.Join(*asked, " "); got != c.want {
			t.Errorf("%+v: asked %q", c, got)
		}
	}
	s, _ := answering(result{code: 1, errout: "no bus"}, nil)
	if s.Enable("x.timer") == nil || s.Disable("x.timer") == nil {
		t.Error("a failure is none")
	}
}

func TestSystemdGetenv(t *testing.T) {
	s, _ := answering(result{out: "HOME=/h\nXDG_STATE_HOME=/a=b\nODD=$'a\\nb'\n"}, nil)
	for name, want := range map[string]string{"XDG_STATE_HOME": "/a=b", "STATE_HOME": "", "HOME": "/h"} {
		if got, err := s.Getenv(name); got != want || err != nil {
			t.Errorf("%s is %q, %v", name, got, err)
		}
	}
	if got, err := s.Getenv("ODD"); err == nil {
		t.Errorf("a quoted value is %q", got)
	}
}

func TestRunProgram(t *testing.T) {
	r, err := runProgram("/bin/sh", "-c", "echo out; echo err >&2; exit 3")
	if err != nil || r != (result{3, "out\n", "err\n"}) {
		t.Errorf("got %+v, %v", r, err)
	}
	if _, err := runProgram("/nonexistent/program"); err == nil {
		t.Error("a missing program is no error")
	}
}
