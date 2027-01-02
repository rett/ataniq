package localask

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

var realClock = Clock{Now: time.Now, After: time.After}

// asked is one call of Ask that runs in the background.
type asked struct {
	cancel context.CancelFunc
	result chan Result
}

// ask must run inside synctest.Test. It returns when the question is open or
// has its result.
func ask(t *testing.T, q *Queue, agent string, question Question) asked {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	a := asked{cancel, make(chan Result, 1)}
	go func() { a.result <- q.Ask(ctx, agent, question) }()
	synctest.Wait()
	return a
}

func (a asked) want(t *testing.T, want Result) {
	t.Helper()
	synctest.Wait()
	select {
	case got := <-a.result:
		if got != want {
			t.Errorf("result = %d, want %d", got, want)
		}
	default:
		t.Errorf("no result yet, want %d", want)
	}
}

func (a asked) waits(t *testing.T) {
	t.Helper()
	synctest.Wait()
	select {
	case got := <-a.result:
		t.Errorf("result = %d, want none yet", got)
	default:
	}
}

func command(t *testing.T, s string) Question {
	return parse(t, hook("Bash", object1("command", s)))
}

func wantErr(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("error = %v, want %v", got, want)
	}
}

func TestAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewQueue(realClock)
		a := ask(t, q, "notes", command(t, "ls"))
		b := ask(t, q, "notes", command(t, "rm x"))
		list := q.List()
		if len(list) != 2 || list[0].Fields[0].Lines[0] != "ls" || list[1].Fields[0].Lines[0] != "rm x" {
			t.Fatalf("list = %+v", list)
		}
		p := list[0]
		if len(p.ID) != 32 || p.ID == list[1].ID || p.Agent != "notes" ||
			!p.Asked.Equal(time.Now()) || p.Ends.Sub(p.Asked) != 12*time.Hour || len(p.Digest) != 64 {
			t.Errorf("pending = %+v", p)
		}

		wantErr(t, q.Answer(p.ID, list[1].Digest, true, "phone"), ErrChanged)
		wantErr(t, q.Answer(p.ID, "", true, "phone"), ErrChanged)
		wantErr(t, q.Answer("", p.Digest, true, "phone"), ErrUnknown)
		wantErr(t, q.Answer(strings.ToUpper(p.ID)+"x", p.Digest, true, "phone"), ErrUnknown)
		a.waits(t)

		time.Sleep(time.Minute)
		wantErr(t, q.Answer(p.ID, p.Digest, true, "phone\x1b"), nil)
		a.want(t, Allowed)
		b.waits(t)
		wantErr(t, q.Answer(p.ID, p.Digest, false, "other"), ErrDecided)
		wantErr(t, q.Answer(list[1].ID, list[1].Digest, false, "phone"), nil)
		b.want(t, Refused)

		h := q.History()
		if len(h) != 2 || h[0] != (Decided{p.ID, "notes", "Bash", "ls", Allowed, p.Asked.Add(time.Minute), `phone\x1b`}) ||
			h[1].Result != Refused || h[1].Summary != "rm x" {
			t.Errorf("history = %+v", h)
		}
	})
}

// A later caller must not change what the user sees, or what was asked.
func TestCopies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewQueue(realClock)
		question := command(t, "rm x")
		a := ask(t, q, "notes", question)
		question.Fields[0].Lines[0] = "ls"
		p := q.List()[0]
		if p.Fields[0].Lines[0] != "rm x" {
			t.Error("the asker changed an open question")
		}
		p.Fields[0].Lines[0] = "ls"
		p.Fields[0].Name = "x"
		if f := q.List()[0].Fields[0]; f.Lines[0] != "rm x" || f.Name != "command" {
			t.Error("a reader of the list changed an open question")
		}
		_ = q.Answer(p.ID, p.Digest, true, "")
		a.want(t, Allowed)
		q.History()[0].Result = Refused
		if q.History()[0].Result != Allowed {
			t.Error("a reader changed the history")
		}
	})
}

func TestDigest(t *testing.T) {
	now := time.Unix(1, 0)
	base := func() Pending {
		return Pending{ID: "i", Agent: "a", Asked: now, Ends: now.Add(Wait), Question: Question{
			Tool: "t", Folder: "f", Fields: []Field{{Name: "n", Lines: []string{"x", "y"}}},
		}}
	}
	seen := map[string]string{digest(base()): "base"}
	for name, change := range map[string]func(*Pending){
		"id":          func(p *Pending) { p.ID = "j" },
		"agent":       func(p *Pending) { p.Agent = "b" },
		"asked":       func(p *Pending) { p.Asked = now.Add(1) },
		"ends":        func(p *Pending) { p.Ends = now },
		"tool":        func(p *Pending) { p.Tool = "u" },
		"folder":      func(p *Pending) { p.Folder = "" },
		"escaped":     func(p *Pending) { p.Escaped = true },
		"cut":         func(p *Pending) { p.Cut = true },
		"no fields":   func(p *Pending) { p.Fields = nil },
		"field name":  func(p *Pending) { p.Fields[0].Name = "m" },
		"line":        func(p *Pending) { p.Fields[0].Lines[1] = "z" },
		"joined line": func(p *Pending) { p.Fields[0].Lines = []string{"xy"} },
		"not shown":   func(p *Pending) { p.Fields[0].NotShown = 1 },
		"id to agent": func(p *Pending) { p.ID, p.Agent = "", "ia" },
	} {
		p := base()
		change(&p)
		d := digest(p)
		if other := seen[d]; other != "" {
			t.Errorf("%s has the digest of %s", name, other)
		}
		seen[d] = name
	}
	if digest(base()) != digest(base()) {
		t.Error("the digest is not stable")
	}
}

func TestCutCannotBeAllowed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewQueue(realClock)
		a := ask(t, q, "notes", command(t, strings.Repeat("a", MaxShown)))
		p := q.List()[0]
		wantErr(t, q.Answer(p.ID, p.Digest, true, "phone"), ErrNotShown)
		a.waits(t)
		wantErr(t, q.Answer(p.ID, p.Digest, false, "phone"), nil)
		a.want(t, TooLong)
	})
}

// A content that is left out counts as much as a text that ends early. The agent
// gets to know why the answer is no, also when nobody gave one.
func TestHiddenCannotBeAllowed(t *testing.T) {
	long := strings.Repeat("a", MaxShown)
	for name, input := range map[string]string{
		"Write": `{"file_path":"a","content":"` + long + `"}`,
		"Edit":  `{"file_path":"a","old_string":"` + long + `","new_string":"b"}`,
		"Read":  `{"file_path":"a","pages":"` + long + `"}`,
		"Bash":  `{"command":"` + long + `"}`,
	} {
		synctest.Test(t, func(t *testing.T) {
			q := NewQueue(realClock)
			question := parse(t, hook(name, input))
			if question.Whole() {
				t.Fatalf("%s: the question is whole", name)
			}
			a := ask(t, q, "notes", question)
			p := q.List()[0]
			wantErr(t, q.Answer(p.ID, p.Digest, true, "phone"), ErrNotShown)
			a.waits(t)
			wantErr(t, q.Answer(p.ID, p.Digest, false, "phone"), nil)
			a.want(t, TooLong)
			b := ask(t, q, "notes", question)
			p = q.List()[0]
			time.Sleep(Wait)
			b.want(t, TooLong)
			wantErr(t, q.Answer(p.ID, p.Digest, false, "phone"), ErrEnded)
			if h := q.History(); len(h) != 2 || h[0].Result != Refused || h[1].Result != TimedOut {
				t.Errorf("%s: the history is %+v", name, h)
			}
		})
	}
}

func TestTimeOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewQueue(realClock)
		a := ask(t, q, "notes", command(t, "ls"))
		p := q.List()[0]
		time.Sleep(Wait - 1)
		a.waits(t)
		time.Sleep(1)
		a.want(t, TimedOut)
		wantErr(t, q.Answer(p.ID, p.Digest, true, "phone"), ErrEnded)
		if h := q.History(); len(h) != 1 || h[0].Result != TimedOut || h[0].Who != "" || !h[0].At.Equal(p.Ends) {
			t.Errorf("history = %+v", h)
		}
	})
}

// shifted is a clock whose wall time can jump away from its timers, as on a
// machine that slept.
func shifted(shift *atomic.Int64) Clock {
	return Clock{
		Now:   func() time.Time { return time.Now().Add(time.Duration(shift.Load())) },
		After: time.After,
	}
}

func TestClockJumps(t *testing.T) {
	t.Run("forward", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var shift atomic.Int64
			q := NewQueue(shifted(&shift))
			a := ask(t, q, "notes", command(t, "ls"))
			p := q.List()[0]
			shift.Store(int64(Wait))
			wantErr(t, q.Answer(p.ID, p.Digest, true, "phone"), ErrEnded)
			a.want(t, TimedOut)
		})
	})
	t.Run("back", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var shift atomic.Int64
			q := NewQueue(shifted(&shift))
			a := ask(t, q, "notes", command(t, "ls"))
			shift.Store(-int64(100 * Wait))
			time.Sleep(Wait)
			a.want(t, TimedOut)
			if len(q.List()) != 0 {
				t.Error("the question is still open")
			}
		})
	})
}

func TestWithdraw(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewQueue(realClock)
		a := ask(t, q, "notes", command(t, "ls"))
		p := q.List()[0]
		// No wait between the two: the goroutine in Ask has not run yet, and
		// an answer must fail all the same.
		a.cancel()
		wantErr(t, q.Answer(p.ID, p.Digest, true, "phone"), ErrEnded)
		a.want(t, NoDecision)
		if len(q.List()) != 0 || len(q.History()) != 0 {
			t.Error("a withdrawn question is left behind")
		}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if r := q.Ask(ctx, "notes", command(t, "ls")); r != NoDecision {
			t.Errorf("a client that is gone got %d", r)
		}
		if r := q.Ask(t.Context(), "notes", Question{}); r != NoDecision {
			t.Errorf("a question that Parse did not make got %d", r)
		}
	})
}

func TestClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewQueue(realClock)
		a, b := ask(t, q, "a", command(t, "ls")), ask(t, q, "b", command(t, "ls"))
		p := q.List()[0]
		q.Close()
		a.want(t, NoDecision)
		b.want(t, NoDecision)
		wantErr(t, q.Answer(p.ID, p.Digest, true, "phone"), ErrEnded)
		ask(t, q, "a", command(t, "ls")).want(t, NoDecision)
		q.Close()
	})
}

func TestLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewQueue(realClock)
		question := command(t, "ls")
		var flood []asked
		for range MaxPerAgent {
			flood = append(flood, ask(t, q, "greedy", question))
		}
		ask(t, q, "greedy", question).want(t, TooMany)
		other := ask(t, q, "notes", question)
		other.waits(t)
		for i := range MaxOpen - MaxPerAgent - 1 {
			ask(t, q, fmt.Sprint("agent", i/MaxPerAgent), question).waits(t)
		}
		ask(t, q, "late", question).want(t, TooMany)
		if n := len(q.List()); n != MaxOpen {
			t.Errorf("%d open questions", n)
		}
		if len(q.History()) != 0 {
			t.Error("a question that was turned away is in the history")
		}
		// A withdrawn question gives its place back at once.
		flood[0].cancel()
		ask(t, q, "greedy", question).waits(t)
		ask(t, q, "greedy", question).want(t, TooMany)
		q.Close()
	})
}

// An agent alone cannot push the user's answers out of the history.
func TestHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewQueue(realClock)
		var ids []string
		for range maxHistory + 5 {
			a := ask(t, q, "notes", command(t, "ls"))
			p := q.List()[0]
			ids = append(ids, p.ID)
			wantErr(t, q.Answer(p.ID, p.Digest, false, "phone"), nil)
			a.want(t, Refused)
		}
		for range maxEnded {
			a := ask(t, q, "notes", command(t, "ls"))
			a.cancel()
			a.want(t, NoDecision)
		}
		h := q.History()
		if len(h) != maxHistory || h[0].ID != ids[5] || h[maxHistory-1].ID != ids[len(ids)-1] {
			t.Errorf("history has %d entries", len(h))
		}
		if len(q.ended) != maxEnded {
			t.Errorf("%d ended ids are kept", len(q.ended))
		}
	})
}

func TestChanged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewQueue(realClock)
		closes := func(what string, want bool, do func()) {
			t.Helper()
			c := q.Changed()
			do()
			synctest.Wait()
			select {
			case <-c:
				if !want {
					t.Errorf("%s: told of a change", what)
				}
			default:
				if want {
					t.Errorf("%s: not told", what)
				}
			}
		}
		var a asked
		closes("ask", true, func() { a = ask(t, q, "notes", command(t, "ls")) })
		p := q.List()[0]
		closes("list", false, func() { q.List(); q.History() })
		closes("wrong answer", false, func() { _ = q.Answer(p.ID, "", true, "") })
		closes("answer", true, func() { _ = q.Answer(p.ID, p.Digest, true, "") })
		closes("ask", true, func() { a = ask(t, q, "notes", command(t, "ls")) })
		closes("withdraw", true, func() { a.cancel() })
		closes("ask", true, func() { a = ask(t, q, "notes", command(t, "ls")) })
		closes("time out", true, func() { time.Sleep(Wait) })
		closes("close, nothing open", false, q.Close)
	})
}

// Many phones, clients and readers at once. The checks hold without the race
// detector: each question has at most one accepted answer, and the client
// gets exactly that one.
func TestRace(t *testing.T) {
	q := NewQueue(realClock)
	questions := []Question{command(t, "ls"), command(t, strings.Repeat("a", MaxShown))}
	type vote struct{ yes, no atomic.Int32 }
	var votes sync.Map // id to *vote
	stop := make(chan struct{})
	var phones, clients sync.WaitGroup
	for i := range 6 {
		phones.Go(func() {
			for {
				c := q.Changed()
				list := q.List()
				if len(list) > MaxOpen {
					t.Errorf("%d open questions", len(list))
				}
				for _, p := range list {
					if p.Asked != p.Asked.Round(0) {
						t.Error("the time holds a monotonic reading, which stops while the machine sleeps")
					}
					if p.Digest != digest(p) {
						t.Error("the list and the digest differ")
					}
					v, _ := votes.LoadOrStore(p.ID, new(vote))
					allow := i%2 == 0
					err := q.Answer(p.ID, p.Digest, allow, "phone")
					switch {
					case err == nil && allow && p.Cut:
						t.Error("a cut question was allowed")
					case err == nil && allow:
						v.(*vote).yes.Add(1)
					case err == nil:
						v.(*vote).no.Add(1)
					case errors.Is(err, ErrChanged):
						t.Error(err)
					}
				}
				select {
				case <-c:
				case <-stop:
					return
				}
			}
		})
	}
	var got [TooMany + 1]atomic.Int32
	for i := range 40 {
		clients.Go(func() {
			for j := range 50 {
				ctx, cancel := context.WithCancel(t.Context())
				if (i+j)%5 == 0 {
					go cancel()
				}
				got[q.Ask(ctx, fmt.Sprint("agent", i%4), questions[j%2])].Add(1)
				cancel()
			}
		})
	}
	clients.Wait()
	close(stop)
	phones.Wait()
	var yes, no int32
	votes.Range(func(id, v any) bool {
		y, n := v.(*vote).yes.Load(), v.(*vote).no.Load()
		if y+n > 1 {
			t.Errorf("question %v has %d answers", id, y+n)
		}
		yes, no = yes+y, no+n
		return true
	})
	if yes != got[Allowed].Load() || no != got[Refused].Load()+got[TooLong].Load() || yes == 0 || no == 0 {
		t.Errorf("the phones said %d yes and %d no, the clients got %d and %d+%d",
			yes, no, got[Allowed].Load(), got[Refused].Load(), got[TooLong].Load())
	}
	if n := len(q.List()); n != 0 {
		t.Errorf("%d questions are left", n)
	}
}

// Yes, no, the end of the client and Close all meet one question.
func TestRaceOneQuestion(t *testing.T) {
	question := command(t, "ls")
	for range 2000 {
		q := NewQueue(realClock)
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan Result, 1)
		c := q.Changed()
		go func() { result <- q.Ask(ctx, "notes", question) }()
		<-c
		p := q.List()[0]
		var yes, no error
		var all sync.WaitGroup
		start := make(chan struct{})
		all.Go(func() { <-start; yes = q.Answer(p.ID, p.Digest, true, "a") })
		all.Go(func() { <-start; no = q.Answer(p.ID, p.Digest, false, "b") })
		all.Go(func() { <-start; cancel() })
		all.Go(func() { <-start; q.Close() })
		close(start)
		all.Wait()
		want := NoDecision
		switch {
		case yes == nil && no == nil:
			t.Fatal("two answers were accepted")
		case yes == nil:
			want = Allowed
		case no == nil:
			want = Refused
		}
		if got := <-result; got != want {
			t.Fatalf("result = %d, want %d (yes: %v, no: %v)", got, want, yes, no)
		}
	}
}

func TestResultJSON(t *testing.T) {
	deny := func(message string) string {
		return `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"` + message + `"}}}`
	}
	for r, want := range map[Result]string{
		NoDecision: `{}`,
		Allowed:    `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`,
		Refused:    deny("The user said no."),
		TimedOut:   deny("Nobody answered in time, so the answer is no."),
		TooLong:    deny("The text was too long to be shown, so the answer is no. You can do it in smaller parts."),
		TooMany:    deny("There are too many questions, so the answer is no."),
		Result(99): `{}`,
		Result(-1): `{}`,
	} {
		got := string(r.JSON())
		if got != want || !json.Valid([]byte(got)) {
			t.Errorf("%d: %s", r, got)
		}
	}
	if !slices.Equal(Result(0).JSON(), NoDecision.JSON()) {
		t.Error("the zero result decides something")
	}
}
