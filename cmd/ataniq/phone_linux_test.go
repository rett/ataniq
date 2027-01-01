package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"ataniq/internal/phonectl"
	"ataniq/internal/phonesetup"
)

// phone is the phone service of the machine, which runs, with the user at the
// terminal who says yes to all and holds a phone. It also stands for the programs that
// "ataniq phone" runs. The tests of package phonesetup have all the other ways.
type phone struct {
	m        *machine
	settings phonectl.Settings

	mu      sync.Mutex
	pairing phonectl.Pairing
	phones  []phonectl.Phone
	ran     []string

	late   bool // no phone comes with the code
	silent bool // no phone has notices on
}

const phoneWords = "acorn badge cabin daisy eagle fabric galaxy harbor"

func newPhone(m *machine) *phone {
	m.t.Helper()
	p := &phone{m: m, settings: phonectl.Settings{Origin: "https://box.tail1234.ts.net", Port: 18674, Notices: true}}
	places, err := phonectl.FindPlaces(func(n string) string { return m.env[n] })
	if err == nil {
		err = errors.Join(places.Make(), phonectl.WriteSettings(places.State, p.settings))
	}
	if err != nil {
		m.t.Fatal(err)
	}
	link, err := phonectl.Listen(places.Control, p)
	if err != nil {
		m.t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- link.Serve(ctx) }()
	m.t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			m.t.Error(err)
		}
	})
	return p
}

func (p *phone) State() (phonectl.State, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return phonectl.State{Version: "1", Origin: p.settings.Origin, Notices: p.settings.Notices, Phones: append([]phonectl.Phone{}, p.phones...)}, nil
}

func (p *phone) StartPairing() (string, error) {
	p.pair(phonectl.Pairing{Open: true})
	return "0123456789ABCDEFGHJK", nil
}

func (p *phone) pair(is phonectl.Pairing) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pairing = is
}

func (p *phone) Pairing() phonectl.Pairing {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pairing
}

func (p *phone) Confirm(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.phones = append(p.phones, phonectl.Phone{ID: id, Paired: p.m.now().UTC()})
	return nil
}

func (p *phone) Reject()             { p.pair(phonectl.Pairing{}) }
func (p *phone) Forget(string) error { return errors.New("not in this fake") }
func (p *phone) TestNotice(context.Context) (phonectl.Test, error) {
	if p.silent {
		return phonectl.Test{}, nil
	}
	return phonectl.Test{Phones: 1, Taken: 1}, nil
}

func (p *phone) tool(_ context.Context, argv ...string) (phonesetup.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ran = append(p.ran, strings.Join(argv, " "))
	if argv[0] == "loginctl" {
		return phonesetup.Result{Out: "no\n"}, nil
	}
	return phonesetup.Result{}, nil
}

// terminal shows what it gets and answers for the user.
type terminal struct {
	io.Writer
	p     *phone
	typed io.Writer
}

func (t terminal) Write(b []byte) (int, error) {
	text, answer := string(b), ""
	switch {
	case strings.Contains(text, "Waiting for your phone"):
		if t.p.late {
			t.p.pair(phonectl.Pairing{})
		} else {
			t.p.pair(phonectl.Pairing{Words: phoneWords, ID: "id1"})
		}
	case strings.HasSuffix(text, "anything else for no: "):
		answer = "yes\n"
	case strings.HasSuffix(text, "Press Enter when that is done: "):
		answer = "\n"
	}
	if answer != "" {
		go io.WriteString(t.typed, answer)
	}
	return t.Writer.Write(b)
}

// try is "ataniq phone" with the words after it.
func (p *phone) try(words ...string) said {
	p.m.t.Helper()
	in, typed := io.Pipe()
	defer in.Close()
	return p.m.runAs(context.Background(), func(a *app) {
		a.in, a.out, a.tool = in, terminal{a.out, p, typed}, p.tool
	}, append([]string{"phone"}, words...)...)
}

// run is a try that succeeds.
func (p *phone) run(words ...string) said {
	p.m.t.Helper()
	s := p.try(words...)
	if s.code != exitOK {
		p.m.t.Fatalf("ataniq phone %v: status %d\n%s%s", words, s.code, s.out, s.errout)
	}
	return s
}

func TestPhone(t *testing.T) {
	m := newMachine(t)
	if s := m.ok("phone"); s.out != "No phone is set up. Begin with: ataniq phone setup\n" {
		t.Errorf("without a phone it says %q", s.out)
	}
	p := newPhone(m)
	has(t, p.run("setup").out, "tailscale serve --bg 18674\n", phoneWords, "The phone is paired.", "Done.")
	if !slices.Contains(p.ran, "systemctl --user enable --now ataniq-phone.service") {
		t.Errorf("it ran %q", p.ran)
	}
	// In the time zone of the machine.
	has(t, m.ok("phone").out, "Service    runs\n", "Phone 1    paired 2027-01-01 12:00\n")
	m.refused([]string{"phone", "remove", "2"}, "ataniq: there is no phone with this number")

	m.noTerminal = true
	m.refused([]string{"phone", "setup"}, "needs a terminal")
	m.uid = 0
	m.refused([]string{"phone"}, "does not run as root", "without sudo")
}

func TestPhoneHelp(t *testing.T) {
	m := newMachine(t)
	for _, args := range [][]string{{"phone", "--help"}, {"help", "phone"}, {"phone", "setup", "-h"}} {
		if s := m.ok(args...); s.out != phonesetup.Usage {
			t.Errorf("%v does not print the help, but\n%s", args, s.out)
		}
	}
	for _, args := range [][]string{{"phone", "SECRET"}, {"phone", "setup", "https://SECRET", "SECRET"}, {"phone", "setup", ""}, {"phone", "notices"}} {
		s := m.runCtx(context.Background(), args...)
		if s.code != exitUsage || !strings.HasSuffix(s.errout, "\n\n"+phonesetup.Usage) || strings.Contains(s.errout, "SECRET") || s.out != "" {
			t.Errorf("%q: status %d, %q", args, s.code, s.errout)
		}
	}
}
