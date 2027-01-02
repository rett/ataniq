package phonesetup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/phonectl"
)

const (
	enable  = "systemctl --user enable --now ataniq-phone.service"
	restart = "systemctl --user restart ataniq-phone.service"
)

func TestSetupWithTailscale(t *testing.T) {
	m := newMachine(t)
	m.linger = "no\n"
	m.svc.test = phonectl.Test{Phones: 1, Taken: 1}
	out, err := m.cmd(context.Background(), "setup",
		step{see: "becomes public", typed: ""},
		step{see: question, typed: "yes\n"},
		step{see: "Press Enter", typed: "\n"},
		m.comes(words), step{see: question, typed: "yes\n"},
		step{see: "test notice go out", typed: ""}, step{see: question, typed: "yes\n"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantShown(t, out, "https://"+tailname, "tailscale serve --bg 18674\n", "put sudo before it", "Add to Home Screen",
		"A test notice is on its way", "loginctl enable-linger", "Done.")
	if want := (phonectl.Settings{Origin: "https://" + tailname, Port: firstPort, Notices: true}); m.settings() != want {
		t.Errorf("settings %+v, want %+v", m.settings(), want)
	}
	if !m.ran(enable) || m.ran(restart) || len(m.svc.phones) != 1 {
		t.Errorf("it ran %q, and the phones are %v", m.argvs, m.svc.phones)
	}

	// Again: nothing is asked of Tailscale, nothing restarts and the phone stays.
	m.argvs, m.linger = nil, "yes\n"
	out, err = m.cmd(context.Background(), "setup", step{see: "Press Enter", typed: "\n"},
		step{see: "Phones on the list: 1"}, step{see: question, typed: "\n"}, step{see: question, typed: "\n"})
	if err != nil || strings.Contains(out, "linger") {
		t.Errorf("%v\n%s", err, out)
	}
	if slices.ContainsFunc(m.argvs, func(s string) bool { return strings.Contains(s, "tailscale") }) || m.ran(restart) || len(m.svc.phones) != 1 {
		t.Errorf("it ran %q, and the phones are %v", m.argvs, m.svc.phones)
	}
}

func TestSetupWithAnAddress(t *testing.T) {
	m := newMachine(t)
	m.busy[firstPort] = true
	out, err := m.cmd(context.Background(), "setup HTTPS://Box.Example.net:443", step{see: "Press Enter", typed: "\n"},
		m.comes(words), step{see: question, typed: "yes\n"}, step{see: question, typed: "yes\n"})
	if err != nil {
		t.Fatal(err)
	}
	wantShown(t, out, "http://127.0.0.1:18675 ", "leave the Host header as it is: box.example.net", "the address is public",
		"That did not work: no phone has notices on")
	if want := (phonectl.Settings{Origin: own, Port: firstPort + 1, Notices: true}); m.settings() != want {
		t.Errorf("settings %+v, want %+v", m.settings(), want)
	}
	if strings.Contains(out, "tailscale") {
		t.Errorf("it speaks of Tailscale:\n%s", out)
	}
	_, err = newMachine(t).cmd(context.Background(), "setup http://box.example.net")
	wantError(t, err, "must begin with https://")
}

// Other people can have devices in the user's Tailscale network, so setup does not
// say that only the user's own ones reach the address.
func TestSetupSaysWhoReachesTailscale(t *testing.T) {
	for name, err := range map[string]error{"with an address": nil, "without one": notThere} {
		m := newMachine(t)
		m.tailscaleErr = err
		var steps []step
		if err == nil {
			steps = []step{{see: question, typed: "\n"}}
		}
		out, err := m.cmd(context.Background(), "setup", steps...)
		wantError(t, err, "nothing was set up")
		if text := strings.Join(strings.Fields(out), " "); !strings.Contains(text, "nly the devices of your Tailscale network reach") || strings.Contains(text, "own devices") {
			t.Errorf("%s, it says:\n%s", name, out)
		}
	}
}

// TestNoAddress has every state of Tailscale in which setup cannot go on, and
// answers of it that no Tailscale gives. Nothing may be set up then.
func TestNoAddress(t *testing.T) {
	ok := `["` + tailname + `"]`
	for name, tc := range map[string]struct {
		r    Result
		err  error
		says string
	}{
		"not installed":    {err: notThere, says: "There are two ways"},
		"cannot run":       {err: errors.New("no \x1b[31mway\nx"), says: "does not answer: no ?[31mway?x"},
		"no service":       {r: Result{Code: 1, Errout: "failed to \x1b]0;connect\nmore"}, says: "failed to ?]0;connect\n"},
		"not signed in":    {r: tailscaleSays("NeedsLogin", "", "null"), says: "not signed in"},
		"off":              {r: tailscaleSays("Stopped", tailname+".", ok), says: "turned off"},
		"not let in":       {r: tailscaleSays("NeedsMachineAuth", tailname+".", ok), says: "has not let this computer in"},
		"another state":    {r: tailscaleSays(`\u001b[2J`, tailname+".", ok), says: "its state is"},
		"no certificates":  {r: tailscaleSays("Running", tailname+".", "null"), says: "HTTPS certificates are off"},
		"no name":          {r: tailscaleSays("Running", "", ok), says: "no name that a phone can use"},
		"name as a text":   {r: tailscaleSays("Running", `x\u001b[2J.ts.net`, `["x\u001b[2J.ts.net"]`), says: "no name that a phone can use"},
		"name with a path": {r: tailscaleSays("Running", "a.ts.net/x#", `["a.ts.net/x#"]`), says: "no name that a phone can use"},
		"name of another":  {r: tailscaleSays("Running", "other.ts.net.", ok), says: "no name that a phone can use"},
		"no computer":      {r: Result{Out: `{"BackendState":"Running","CertDomains":` + ok + `}`}, says: "does not say the name"},
		"no JSON":          {r: Result{Out: "\x1b[2Jhello"}, says: "its state cannot be read"},
		"wrong JSON":       {r: Result{Out: `{"BackendState":"Running","CertDomains":"x"}`}, says: "its state cannot be read"},
		"too much":         {r: Result{Out: tailscaleRuns.Out + strings.Repeat(" ", maxOutput)}, says: "more than Ataniq reads"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.tailscale, m.tailscaleErr = tc.r, tc.err
			out, err := m.cmd(context.Background(), "setup")
			wantError(t, err, "nothing was set up")
			wantShown(t, out, tc.says, "ataniq phone setup https://NAME")
			if len(m.argvs) != 1 {
				t.Errorf("it ran %q", m.argvs)
			}
			if _, err := os.Stat(m.places.State); err == nil {
				t.Error("it left a folder")
			}
		})
	}
	m := newMachine(t)
	_, err := m.cmd(context.Background(), "setup", step{see: question, typed: "\n"})
	wantError(t, err, "nothing was set up")
}

func TestAnotherAddress(t *testing.T) {
	m := paired(t)
	m.svc.phones = []phonectl.Phone{{ID: "old", Paired: testTime}}
	m.svc.open = 2
	_, err := m.cmd(context.Background(), "setup https://new.example.net", step{see: "must pair every phone again"}, step{see: question, typed: "\n"})
	wantError(t, err, "stays as it was")
	if m.settings().Origin != own || len(m.argvs) != 0 {
		t.Errorf("settings %+v, ran %q", m.settings(), m.argvs)
	}
	// The pairing follows with no question, because the old phone is of no use.
	out, err := m.cmd(context.Background(), "setup https://new.example.net", step{see: question, typed: "yes\n"}, step{see: "Press Enter", typed: "\n"},
		m.comes(words), step{see: question, typed: "yes\n"}, step{see: question, typed: "\n"})
	if err != nil {
		t.Fatal(err)
	}
	wantShown(t, out, "without an answer: 2")
	if m.settings().Origin != "https://new.example.net" || m.settings().Port != firstPort || !m.ran(restart) || len(m.svc.phones) != 2 {
		t.Errorf("settings %+v, ran %q, phones %v", m.settings(), m.argvs, m.svc.phones)
	}
}

// TestPortTaken holds that a port is changed only for a service that does not run.
func TestPortTaken(t *testing.T) {
	m := paired(t)
	m.busy[firstPort] = true // by the service itself
	ctx, cancel := context.WithCancel(context.Background())
	_, err := m.cmd(ctx, "setup", step{see: "Press Enter", do: cancel})
	wantError(t, err, "stopped")
	if m.settings().Port != firstPort {
		t.Errorf("port %d", m.settings().Port)
	}
	m.down()
	ctx, cancel = context.WithCancel(context.Background())
	_, err = m.cmd(ctx, "setup", step{see: "Tell your proxy"}, step{see: "Press Enter", do: cancel})
	wantError(t, err, "stopped")
	if m.settings().Port != firstPort+1 {
		t.Errorf("port %d", m.settings().Port)
	}
}

// TestCtrlCInSetup stops at each question and then goes on to the end.
func TestCtrlCInSetup(t *testing.T) {
	m := newMachine(t)
	yes := step{see: question, typed: "yes\n"}
	enter := step{see: "Press Enter", typed: "\n"}
	for _, before := range [][]step{
		{{see: question}},
		{yes, {see: "Press Enter"}},
		{enter, {see: waiting}},
		{enter, m.comes(words), {see: question}},
		{enter, m.comes(words), yes, {see: question}},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		last := len(before) - 1
		before[last].do = cancel
		_, err := m.cmd(ctx, "setup", before...)
		wantError(t, err, "stopped. Go on with: ataniq phone setup")
		if p := m.svc.Pairing(); p != (phonectl.Pairing{}) {
			t.Errorf("a pairing is left: %+v", p)
		}
	}
	if _, err := m.cmd(context.Background(), "setup", enter, step{see: question, typed: "\n"}, step{see: question, typed: "\n"}); err != nil {
		t.Error(err)
	}
	if len(m.svc.phones) != 1 {
		t.Errorf("phones %v", m.svc.phones)
	}
}

func TestServiceDoesNotStart(t *testing.T) {
	m := newMachine(t)
	m.deaf = true
	m.times[startTime] = "soon"
	_, err := m.cmd(context.Background(), "setup "+own)
	wantError(t, err, "journalctl --user -n 20 -u ataniq-phone.service")

	m = newMachine(t)
	m.failing = "enable"
	_, err = m.cmd(context.Background(), "setup "+own)
	wantError(t, err, "systemctl says: Unit is ?[31mbad")
}

func TestState(t *testing.T) {
	m := newMachine(t)
	out, err := m.cmd(context.Background(), "")
	if err != nil || out != "No phone is set up. Begin with: ataniq phone setup\n" {
		t.Errorf("%q, %v", out, err)
	}
	m.setUp(phonectl.Settings{Origin: own, Port: 2000})
	m.noTerminal = true
	m.svc.open = 3
	m.svc.phones = []phonectl.Phone{{ID: "a", Paired: testTime}, {ID: "b", Paired: testTime.AddDate(0, 0, 1)}}
	out, err = m.cmd(context.Background(), "")
	want := "Address    https://box.example.net\nService    runs\nNotices    off\nQuestions  3 waiting\n" +
		"Phone 1    paired 2030-03-04 21:30\nPhone 2    paired 2030-03-05 21:30\n"
	if err != nil || out != want {
		t.Errorf("%v\n%s\nwant\n%s", err, out, want)
	}
	m.down()
	out, err = m.cmd(context.Background(), "")
	if err != nil {
		t.Error(err)
	}
	wantShown(t, out, "does not run. Start it with: ataniq phone setup")
	if len(m.argvs) != 0 {
		t.Errorf("it ran %q", m.argvs)
	}
}

func TestRemove(t *testing.T) {
	m := paired(t)
	m.svc.phones = []phonectl.Phone{{ID: "a", Paired: testTime}, {ID: "b", Paired: testTime.AddDate(0, 0, 1)}}
	for _, number := range []string{"0", "3", "-1", "a", "99999999999999999999"} {
		_, err := m.cmd(context.Background(), "remove "+number)
		wantError(t, err, "there is no phone with this number")
	}
	_, err := m.cmd(context.Background(), "remove 2", step{see: question, typed: "no\n"})
	wantError(t, err, "the phone stays paired")
	if len(m.svc.log) != 0 {
		t.Errorf("the service got %q", m.svc.log)
	}
	if _, err := m.cmd(context.Background(), "remove 2", step{see: "paired 2030-03-05 21:30"}, step{see: question, typed: "yes\n"}); err != nil {
		t.Error(err)
	}
	if !slices.Equal(m.svc.log, []string{"forget b"}) {
		t.Errorf("the service got %q", m.svc.log)
	}
	m.down()
	_, err = m.cmd(context.Background(), "remove 1")
	wantError(t, err, "is not running: start it with: ataniq phone setup")
}

func TestNoticesAndTest(t *testing.T) {
	m := newMachine(t)
	_, err := m.cmd(context.Background(), "notices on")
	wantError(t, err, "begin with: ataniq phone setup")
	m = paired(t)
	if _, err := m.cmd(context.Background(), "notices on"); err != nil || m.ran(restart) {
		t.Errorf("%v, ran %q", err, m.argvs)
	}
	if _, err := m.cmd(context.Background(), "notices off"); err != nil || m.settings().Notices || !m.ran(restart) || m.svc.settings.Notices {
		t.Errorf("%v, ran %q", err, m.argvs)
	}
	m.down()
	m.argvs = nil
	out, err := m.cmd(context.Background(), "notices on")
	if err != nil || !m.settings().Notices || len(m.argvs) != 0 {
		t.Errorf("%v, ran %q", err, m.argvs)
	}
	wantShown(t, out, "from the next start")
	m.up()
	m.svc.test = phonectl.Test{Phones: 2, Taken: 1}
	_, err = m.cmd(context.Background(), "test")
	wantError(t, err, "1 of 2 phones")
	m.svc.test = phonectl.Test{Phones: 2, Taken: 2}
	if _, err := m.cmd(context.Background(), "test"); err != nil {
		t.Error(err)
	}
}

func TestOff(t *testing.T) {
	m := paired(t)
	// Settings that cannot be read must not keep the service running.
	if err := os.WriteFile(m.places.State+"/settings.json", []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.cmd(context.Background(), "off"); err != nil || m.stop != nil {
		t.Errorf("%v, and the service runs: %v", err, m.stop != nil)
	}
}

func TestUsage(t *testing.T) {
	m := newMachine(t)
	for _, args := range []string{"secret", "setup a secret", "pair secret", "test 1", "remove", "remove 1 2", "off 1", "notices", "notices secret", "notices on off"} {
		_, err := m.cmd(context.Background(), args)
		var usage UsageError
		if !errors.As(err, &usage) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: %v", args, err)
		}
	}
	if err := Run(context.Background(), []string{"setup", ""}, World{}); err != errUsage {
		t.Errorf("an empty address: %v", err)
	}
	for l := range strings.Lines(Usage) {
		if !strings.HasPrefix(l, "  ataniq phone ") || len(l) > 81 {
			t.Errorf("line %q", l)
		}
	}
}

func TestRunProgram(t *testing.T) {
	ctx := context.Background()
	if r, err := RunProgram(ctx, "sh", "-c", "echo a; echo b >&2; exit 3"); err != nil || r != (Result{3, "a\n", "b\n"}) {
		t.Errorf("%+v, %v", r, err)
	}
	if r, err := RunProgram(ctx, "sh", "-c", "head -c 1100000 /dev/zero"); err == nil || !strings.Contains(err.Error(), "more than") || len(r.Out) != maxOutput {
		t.Errorf("%d bytes, %v", len(r.Out), err)
	}
	if _, err := RunProgram(ctx, "ataniq-no-such-program"); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("a program that is not there: %v", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := RunProgram(ctx, "sh", "-c", ":"); err == nil {
		t.Error("it runs after the end")
	}
}
