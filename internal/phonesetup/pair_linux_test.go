package phonesetup

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"ataniq/internal/phonectl"
	"ataniq/internal/qr"
)

func uid() string { return strconv.Itoa(os.Geteuid()) }

func paired(t *testing.T) *machine {
	t.Helper()
	m := newMachine(t)
	m.setUp(phonectl.Settings{Origin: own, Port: firstPort, Notices: true})
	return m
}

const waiting, question = "Waiting for your phone", "anything else for no: "

func (m *machine) comes(words string) step {
	return step{see: waiting, do: func() { m.svc.present(words, "id1") }}
}

func TestPair(t *testing.T) {
	m := paired(t)
	out, err := m.cmd(context.Background(), "pair", m.comes(words), step{see: "  " + words + "\n", typed: ""}, step{see: question, typed: "yes\n"})
	if err != nil {
		t.Fatal(err)
	}
	wantShown(t, out, "Address  "+own+"/pair\n", "Code     "+shownCode+"\n", "The phone is paired.")
	if m.svc.did("start") != 1 || m.svc.did("confirm") != 1 || m.svc.did("reject") != 0 {
		t.Errorf("the service got %q", m.svc.log)
	}
}

// TestOnlyYes gives every other answer, and each must reject the phone.
func TestOnlyYes(t *testing.T) {
	for _, answer := range []string{"\n", "y\n", "Yes\n", "YES\n", "yes please\n", "no\nyes\n", "ye\x08s\n", "yes\x00\n", "ｙｅｓ\n", strings.Repeat(" ", 2*maxLine) + "yes\n", "^D"} {
		m := paired(t)
		_, err := m.cmd(context.Background(), "pair", m.comes(words), step{see: question, typed: answer})
		if answer == "^D" {
			wantError(t, err, "the input has ended")
		} else {
			wantError(t, err, "you did not type yes")
		}
		if m.svc.did("confirm") != 0 || m.svc.did("reject") != 1 || len(m.svc.phones) != 0 {
			t.Errorf("after %q the service got %q", answer, m.svc.log)
		}
	}
}

// TestYesBeforeTheWords types ahead: that yes was for no words.
func TestYesBeforeTheWords(t *testing.T) {
	m := paired(t)
	_, err := m.cmd(context.Background(), "pair",
		step{see: waiting, typed: "yes\nyes\n", do: func() {
			time.AfterFunc(50*time.Millisecond, func() { m.svc.present(words, "id1") })
		}},
		step{see: question, typed: "no\n"})
	wantError(t, err, "you did not type yes")
	if m.svc.did("confirm") != 0 || m.svc.did("reject") != 1 {
		t.Errorf("the service got %q", m.svc.log)
	}
}

// TestLinesBeforeAQuestion has them come in one piece, when the first of them is
// taken only after the question.
func TestLinesBeforeAQuestion(t *testing.T) {
	out := &strings.Builder{}
	c := &command{World: World{In: strings.NewReader("yes\nyes\nyes\n"), Out: out}}
	defer c.listenToUser()()
	time.Sleep(20 * time.Millisecond)
	if yes, err := c.agree(context.Background(), "Is it so? "); yes || err != errNoInput {
		t.Errorf("%v, %v", yes, err)
	}
}

func TestCtrlCEndsThePairing(t *testing.T) {
	for name, steps := range map[string]func(*machine, func()) []step{
		"while the code is open": func(m *machine, cancel func()) []step { return []step{{see: waiting, do: cancel}} },
		"at the question": func(m *machine, cancel func()) []step {
			return []step{m.comes(words), {see: question, do: cancel}}
		},
		"with a yes at the same moment": func(m *machine, cancel func()) []step {
			return []step{m.comes(words), {see: question, do: cancel, typed: "yes\n"}}
		},
		"during the start": func(m *machine, cancel func()) []step {
			m.svc.starts = make(chan struct{})
			go func() { <-m.svc.starts; cancel() }()
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := paired(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := m.cmd(ctx, "pair", steps(m, cancel)...)
			wantError(t, err, "stopped")
			if m.svc.did("start") != 1 || m.svc.did("confirm") != 0 || m.svc.did("reject") != 1 || m.svc.Pairing() != (phonectl.Pairing{}) {
				t.Errorf("the service got %q and has %+v", m.svc.log, m.svc.Pairing())
			}
			m.svc.starts = nil
			if _, err := m.cmd(context.Background(), "pair", m.comes(words), step{see: question, typed: "yes\n"}); err != nil {
				t.Errorf("the next pairing: %v", err)
			}
		})
	}
}

func TestNoAnswerInFiveMinutes(t *testing.T) {
	m := paired(t)
	m.times[answerTime] = "soon"
	_, err := m.cmd(context.Background(), "pair", m.comes(words), step{see: question})
	wantError(t, err, "within five minutes")
	if m.svc.did("confirm") != 0 || m.svc.did("reject") != 1 {
		t.Errorf("the service got %q", m.svc.log)
	}
}

// TestAnotherKeyAtTheQuestion has another pairing take the place of the one whose
// words are on the terminal. The yes must not go to its key.
func TestAnotherKeyAtTheQuestion(t *testing.T) {
	m := paired(t)
	_, err := m.cmd(context.Background(), "pair", m.comes(words),
		step{see: question, do: func() { m.svc.present("zebra zebra zebra", "id2") }, typed: "yes\n"})
	wantError(t, err, "this pairing has ended")
	if m.svc.did("confirm") != 0 || len(m.svc.phones) != 0 {
		t.Errorf("the service got %q", m.svc.log)
	}
}

func TestPairingThatEnds(t *testing.T) {
	m := paired(t)
	_, err := m.cmd(context.Background(), "pair", step{see: waiting, do: m.svc.closeCode})
	wantError(t, err, "a wrong code came five times")

	m = paired(t)
	_, err = m.cmd(context.Background(), "pair", step{see: waiting, typed: "^D"})
	wantError(t, err, "the input has ended")
	if m.svc.did("reject") != 1 {
		t.Errorf("the service got %q", m.svc.log)
	}
}

func (s *service) closeCode() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pairing = phonectl.Pairing{}
}

// TestHostileService has a service that sends what would act on the terminal. The
// check of every run finds a control character.
func TestHostileService(t *testing.T) {
	m := paired(t)
	out, err := m.cmd(context.Background(), "pair", m.comes("acorn\x1b[2J\nbadge\u009b"), step{see: question, typed: "no\n"})
	wantError(t, err, "you did not type yes")
	wantShown(t, out, "acorn?[2J?badge?\n")

	for _, bad := range []string{"\x1b]0;x\x07AAAAAAAAAAAAAAAAAAA", code + "A", code[1:], strings.ToLower(code)} {
		m := paired(t)
		m.svc.code = bad
		out, err := m.cmd(context.Background(), "pair")
		wantError(t, err, "gave no code")
		if m.svc.did("reject") != 1 || strings.Contains(out+err.Error(), bad) {
			t.Errorf("code %q: %q, %v, %q", bad, out, err, m.svc.log)
		}
	}
}

func TestQRCode(t *testing.T) {
	c, err := qr.Encode(own+"/pair#"+code, qr.L)
	if err != nil {
		t.Fatal(err)
	}
	wide, narrow := c.HalfBlocks(qr.DefaultQuiet), c.HalfBlocks(qr.MinQuiet)
	width := func(rows []string) int { return len([]rune(rows[0])) }
	const below = 5 // the lines below the code, with that of the cursor
	for name, tc := range map[string]struct {
		cols, rows int
		want       []string
	}{
		"just enough rows":    {80, len(wide) + below, wide},
		"just enough columns": {width(wide) + 1, 80, wide},
		"less margin":         {width(wide), 80, narrow},
		"fewest rows":         {80, len(narrow) + below, narrow},
		"a row less":          {80, len(narrow) + below - 1, nil},
		"a column less":       {width(narrow), 80, nil},
		"the text wraps":      {width(wide) + 1, len(narrow) + below, nil},
		"a terminal of 80x24": {80, 24, wide},
		"no size":             {0, 0, nil},
	} {
		out := (&command{World: World{
			Terminal: func() (int, int, bool) { return tc.cols, tc.rows, true }, Getenv: func(string) string { return "" },
		}}).invitation(own, code)
		var got []string
		for l := range strings.Lines(out) {
			if row, ok := strings.CutPrefix(l, ink); ok {
				got = append(got, strings.TrimSuffix(row, noInk+"\n"))
			}
		}
		if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
			t.Errorf("%s: %d rows of a QR code, want %d", name, len(got), len(tc.want))
		}
		if small := strings.Contains(out, "too small"); small != (tc.want == nil) || !strings.Contains(out, shownCode) {
			t.Errorf("%s: it says\n%s", name, out)
		}
	}
	if drawn(strings.Repeat("x", 300), 500, 500) != nil {
		t.Error("a text that no code holds is drawn")
	}
}

// TestNeedsATerminal covers all that asks a question.
func TestNeedsATerminal(t *testing.T) {
	m := paired(t)
	m.noTerminal = true
	for _, args := range []string{"pair", "setup", "setup " + own, "remove 1"} {
		out, err := m.cmd(context.Background(), args)
		wantError(t, err, "needs a terminal")
		if out != "" || len(m.argvs) != 0 || len(m.svc.log) != 0 {
			t.Errorf("%s: it said %q, ran %q, and the service got %q", args, out, m.argvs, m.svc.log)
		}
	}
}
