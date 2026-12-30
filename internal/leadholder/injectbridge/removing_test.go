//go:build linux && (ataniq_canary || ataniq_devlaunch)

package injectbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/inject"
	"ataniq/internal/inject/idle"
	"ataniq/internal/inject/osc7501"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
)

// The tests of a deliverer that removes its own earlier text. No version of
// the tested table has a removal key, and only the library's own tests can set
// one, so no test here shows a removal from end to end. They test the parts:
// what a deliverer gives the fence and what it remembers of the answer, with a
// scripted fence (fakeFence) and with the library's own over recorded screens.

// fakeFence is a scripted fence: it records what each call was given and
// answers with the next result, or with what fn says.
type fakeFence struct {
	results []inject.Result
	fn      func(ctx context.Context, msg inject.Message, opts inject.Options) inject.Result

	mu     sync.Mutex
	texts  []string
	given  []*inject.Removal // copies of Options.Removal
	inside int
	most   int
}

func (f *fakeFence) deliver(ctx context.Context, _ inject.Session, msg inject.Message, opts inject.Options) inject.Result {
	f.mu.Lock()
	n := len(f.texts)
	f.texts = append(f.texts, msg.Text)
	var given *inject.Removal
	if opts.Removal != nil {
		c := *opts.Removal
		given = &c
	}
	f.given = append(f.given, given)
	f.inside++
	f.most = max(f.most, f.inside)
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.inside--
		f.mu.Unlock()
	}()
	if f.fn != nil {
		return f.fn(ctx, msg, opts)
	}
	return f.results[n]
}

// withFence makes f the fence of d.
func withFence(d *Deliverer, f *fakeFence) *Deliverer {
	d.fence = f.deliver
	return d
}

// TestDelivererRemembersPaste: a removing deliverer gives each call of the
// fence what the call before said to remember, whatever its outcome was, and
// nothing at first. A call that did not reach the fence changes nothing, and
// the text is in no printed form of the deliverer.
func TestDelivererRemembersPaste(t *testing.T) {
	const secret = "sample-secret-91ce"
	removal := func(text string, begun bool) inject.Removal {
		return inject.Removal{Text: text, Marker: true, MarkerLines: 5, Begun: begun}
	}

	t.Run("after every outcome", func(t *testing.T) {
		results := []inject.Result{
			{Outcome: inject.OutcomeNotIdle, Written: inject.WrittenNothing},
			{Outcome: inject.OutcomeSubmitted, Written: inject.WrittenPasteAndEnter, Pasted: removal("one", false)},
			{Outcome: inject.OutcomeNotIdle, Written: inject.WrittenNothing, Pasted: removal("one", false), HeldText: true},
			{Outcome: inject.OutcomeNotIdle, Written: inject.WrittenNothing, Pasted: removal("one", true), Keys: 3},
			{Outcome: inject.OutcomeBlocked, Written: inject.WrittenNothing, Pasted: removal("one", true)},
			{Outcome: inject.OutcomeNotSubmitted, Written: inject.WrittenPaste, Pasted: removal("two", false), Keys: 1},
			{Outcome: inject.OutcomeUntestedVersion, Written: inject.WrittenNothing, Pasted: removal("two", false)},
			{Outcome: inject.OutcomeRefusedText, Written: inject.WrittenNothing, Pasted: removal("two", false)},
			{Outcome: inject.OutcomeDied, Written: inject.WrittenUnknown, Pasted: removal("three", false)},
			{Outcome: inject.OutcomeDied, Written: inject.WrittenNothing, Pasted: inject.Removal{}, Keys: 1},
			// A result that the wire does not take is remembered as well.
			{Outcome: inject.OutcomeSubmitted, Written: inject.WrittenNothing, Pasted: removal("four", false)},
			{Outcome: inject.OutcomeNotIdle, Written: inject.WrittenNothing},
		}
		f := &fakeFence{results: results}
		d := withFence(NewRemovingDeliverer(nil, "sample-mode"), f)
		for i, r := range results {
			if got, want := d.Deliver(context.Background(), "msg-1", sampleText("msg-1")), WireResult(r); got != want {
				t.Errorf("call %d answers %+v, want %+v", i, got, want)
			}
			// A text without the message's header does not reach the fence.
			refused := d.Deliver(context.Background(), "msg-1", "no header\n"+secret)
			wantWords(t, "no header", refused, wire.InjectOutcomeRefused, wire.InjectReasonText, wire.InjectWrittenNothing)
		}
		if len(f.given) != len(results) {
			t.Fatalf("the fence was called %d times, want %d", len(f.given), len(results))
		}
		want := inject.Removal{}
		for i, given := range f.given {
			if given == nil {
				t.Fatalf("call %d asked for no removal", i)
			}
			if *given != want {
				t.Errorf("call %d was given %v, want %v", i, given, want)
			}
			want = results[i].Pasted
		}
	})

	t.Run("after a result that nobody waited for", func(t *testing.T) {
		f := &fakeFence{fn: func(ctx context.Context, msg inject.Message, _ inject.Options) inject.Result {
			<-ctx.Done()
			return inject.Result{Outcome: inject.OutcomeNotSubmitted, Written: inject.WrittenPaste, Pasted: inject.Removal{Text: msg.Text}}
		}}
		d := withFence(NewRemovingDeliverer(nil, ""), f)
		for range 2 {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			d.Deliver(ctx, "msg-1", sampleText("msg-1"))
			cancel()
		}
		if got := f.given[1]; got == nil || got.Text != sampleText("msg-1") {
			t.Errorf("the second call was given %v, want the text of the first", got)
		}
	})

	t.Run("a fence that panics changes nothing and frees the turn", func(t *testing.T) {
		boom := true
		f := &fakeFence{}
		f.fn = func(_ context.Context, msg inject.Message, opts inject.Options) inject.Result {
			if boom {
				panic("sample panic")
			}
			return inject.Result{Outcome: inject.OutcomeNotIdle, Written: inject.WrittenNothing, Pasted: *opts.Removal}
		}
		d := withFence(NewRemovingDeliverer(nil, ""), f)
		d.own.last = &inject.Removal{Text: "one"}
		func() {
			defer func() { _ = recover() }()
			d.Deliver(testCtx(t), "msg-1", sampleText("msg-1"))
		}()
		boom = false
		d.Deliver(testCtx(t), "msg-1", sampleText("msg-1"))
		if got := f.given[len(f.given)-1]; len(f.given) != 2 || got == nil || got.Text != "one" {
			t.Errorf("after the panic the fence was given %v in call %d", got, len(f.given))
		}
	})

	// The control server runs one delivery at a time. The memory does not rest
	// on that: of many calls at once each gets the text of the one before it.
	t.Run("calls at once", func(t *testing.T) {
		f := &fakeFence{fn: func(_ context.Context, msg inject.Message, _ inject.Options) inject.Result {
			time.Sleep(time.Millisecond)
			return inject.Result{Outcome: inject.OutcomeSubmitted, Written: inject.WrittenPasteAndEnter, Pasted: inject.Removal{Text: msg.Text}}
		}}
		d := withFence(NewRemovingDeliverer(nil, ""), f)
		var wg sync.WaitGroup
		for i := range 40 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				id := fmt.Sprintf("msg-%d", i)
				d.Deliver(testCtx(t), id, sampleText(id))
				_ = fmt.Sprintf("%+v", d)
			}()
		}
		wg.Wait()
		if f.most != 1 || len(f.texts) != 40 {
			t.Fatalf("%d calls, at most %d at once, want 40 one after the other", len(f.texts), f.most)
		}
		last := ""
		for i, given := range f.given {
			if given == nil || given.Text != last {
				t.Fatalf("call %d was given %v, not the text of the call before", i, given)
			}
			last = f.texts[i]
		}
	})

	t.Run("a call that ends while it waits for its turn", func(t *testing.T) {
		entered, free := make(chan struct{}), make(chan struct{})
		f := &fakeFence{}
		f.fn = func(ctx context.Context, msg inject.Message, opts inject.Options) inject.Result {
			if ctx.Err() != nil {
				// The library's own answer, over a bridge without a session.
				pair := testedPairs(t)[0]
				return inject.Deliver(ctx, New(nil, Config{Runtime: pair.Runtime, Version: pair.Version}), msg, opts)
			}
			if opts.Removal.Text == "" {
				close(entered)
				<-free
			}
			return inject.Result{Outcome: inject.OutcomeSubmitted, Written: inject.WrittenPasteAndEnter, Pasted: inject.Removal{Text: msg.Text}}
		}
		d := withFence(NewRemovingDeliverer(nil, ""), f)
		done := make(chan struct{})
		go func() {
			defer close(done)
			d.Deliver(testCtx(t), "msg-1", sampleText("msg-1"))
		}()
		<-entered
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		got := d.Deliver(ctx, "msg-2", sampleText("msg-2"))
		wantWords(t, "ended while waiting", got, wire.InjectOutcomeNotNow, wire.InjectReasonNotReady, wire.InjectWrittenNothing)
		close(free)
		<-done
		d.Deliver(testCtx(t), "msg-3", sampleText("msg-3"))
		if f.given[1] != nil {
			t.Errorf("the call without the turn was given %v, want no removal", f.given[1])
		}
		if got := f.given[2]; got == nil || got.Text != sampleText("msg-1") {
			t.Errorf("the third call was given %v, want the text of the first", got)
		}
	})

	t.Run("no printed form has the text", func(t *testing.T) {
		f := &fakeFence{results: []inject.Result{{Outcome: inject.OutcomeDied, Written: inject.WrittenUnknown, Pasted: removal(secret, false)}}}
		d := withFence(NewRemovingDeliverer(nil, ""), f)
		got := d.Deliver(context.Background(), "msg-1", sampleText("msg-1"))
		if d.own.last.Text != secret {
			t.Fatal("the deliverer does not hold the text, so the test shows nothing")
		}
		holder := struct{ d *Deliverer }{d}
		value := struct{ d Deliverer }{*d}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
			for name, v := range map[string]any{"pointer": d, "value": *d, "in a struct": holder, "value in a struct": value, "in a list": []any{d, *d}, "result": got} {
				if out := fmt.Sprintf(verb, v); strings.Contains(out, secret) || strings.Contains(out, fmt.Sprintf("%x", secret)) {
					t.Errorf("%s with %s shows the text: %s", name, verb, out)
				}
			}
		}
		if out, err := json.Marshal(d); err != nil || strings.Contains(string(out), secret) {
			t.Errorf("as JSON: %s, %v", out, err)
		}
	})

	// The library's own fence over recorded screens: a paste that the client
	// shows as one marker and that is submitted, then the marker back in the
	// composer. The deliverer remembers the text with the marker's lines, and
	// the second send, for a version without a key, leaves the composer as it
	// is, says so, and the first text is still the one remembered.
	t.Run("with the library's fence", func(t *testing.T) {
		b, s := replaySession(t, "msg-1")
		d := NewRemovingDeliverer(b, replayMode(t))
		first := d.Deliver(testCtx(t), "msg-1", sampleText("msg-1"))
		wantWords(t, "the first send", first, wire.InjectOutcomeSubmitted, wire.InjectReasonNone, wire.InjectWrittenWhole)
		want := inject.Removal{Text: sampleText("msg-1"), Marker: true, MarkerLines: 5}
		if *d.own.last != want {
			t.Errorf("after the first send the deliverer remembers %v, want %v", d.own.last, want)
		}
		waitAtRest(t, b, "#2 +5 lines")
		second := d.Deliver(testCtx(t), "msg-2", sampleText("msg-2"))
		wantWords(t, "the second send", second, wire.InjectOutcomeNotNow, wire.InjectReasonComposer, wire.InjectWrittenNothing)
		if second.Keys != 0 {
			t.Errorf("%d keys were written for a version that has none", second.Keys)
		}
		if *d.own.last != want {
			t.Errorf("after the second send the deliverer remembers %v, want %v", d.own.last, want)
		}
		onlyProbeAfterReplay(t, s)
	})
}

// TestDelivererCanaryUnchanged: the deliverer of NewDeliverer, which is the
// canary's, gives the fence no removal and the settings it always gave, before
// and after a paste, and its answers are those of the library's fence called
// without a removal: a composer that holds text is still not-ready.
func TestDelivererCanaryUnchanged(t *testing.T) {
	t.Run("the settings", func(t *testing.T) {
		clock := newFakeClock(clockStart)
		var opts []inject.Options
		f := &fakeFence{fn: func(_ context.Context, msg inject.Message, o inject.Options) inject.Result {
			opts = append(opts, o)
			return inject.Result{Outcome: inject.OutcomeNotSubmitted, Written: inject.WrittenPaste, Pasted: inject.Removal{Text: msg.Text}}
		}}
		d := withFence(NewDeliverer(New(nil, Config{Now: clock.now}), "sample-mode"), f)
		for range 3 {
			d.Deliver(context.Background(), "msg-1", sampleText("msg-1"))
		}
		if len(opts) != 3 || d.own != nil {
			t.Fatalf("%d calls of the fence, a memory %t", len(opts), d.own != nil)
		}
		for i, o := range opts {
			if o.Now == nil || !o.Now().Equal(clockStart) {
				t.Errorf("call %d: the clock was not handed on", i)
			}
			o.Now = nil
			if got, want := fmt.Sprintf("%#v", o), fmt.Sprintf("%#v", inject.Options{ExpectedMode: "sample-mode", Deadline: clockStart.Add(DeliverTimeout)}); got != want {
				t.Errorf("call %d: the fence was given %s, want %s", i, got, want)
			}
			if o.Removal != nil {
				t.Errorf("call %d asked for a removal", i)
			}
		}
	})

	t.Run("the results", func(t *testing.T) {
		b, s := replaySession(t, "msg-1")
		d := NewDeliverer(b, replayMode(t))
		first := d.Deliver(testCtx(t), "msg-1", sampleText("msg-1"))
		wantWords(t, "the first send", first, wire.InjectOutcomeSubmitted, wire.InjectReasonNone, wire.InjectWrittenWhole)
		waitAtRest(t, b, "#2 +5 lines")
		second := d.Deliver(testCtx(t), "msg-2", sampleText("msg-2"))
		wantWords(t, "the second send", second, wire.InjectOutcomeNotNow, wire.InjectReasonNotReady, wire.InjectWrittenNothing)
		if want := "not idle, written nothing: composer not empty; "; !strings.HasPrefix(second.Detail, want) {
			t.Errorf("the detail is %q, want it to start with %q", second.Detail, want)
		}
		onlyProbeAfterReplay(t, s)
	})
}

// The recorded screens of the replay, by their names in the library's folder of
// one tested version: an empty composer, one marker for pasted text alone, and
// that marker back in the composer after an interrupt.
const (
	replayIdle   = "offline-idle-empty"
	replayPasted = "offline-paste-collapsed"
	replayBack   = "offline-marker-back"
)

// replayPair is the tested pair whose folder holds the replay's screens, and
// the folder.
func replayPair(t *testing.T) (idle.Entry, string) {
	t.Helper()
	for _, e := range testedPairs(t) {
		dir := filepath.Join("..", "..", "inject", "screen", "testdata", e.Runtime+"-"+e.Version)
		if _, err := os.Stat(filepath.Join(dir, replayBack+".json")); err == nil {
			return e, dir
		}
	}
	t.Fatalf("no tested pair has the recorded screen %s", replayBack)
	return idle.Entry{}, ""
}

// recorded is one recorded screen: its size and the bytes that draw it.
type recorded struct {
	Cols    int    `json:"cols"`
	Rows    int    `json:"rows"`
	CursorX int    `json:"cursor_x"`
	CursorY int    `json:"cursor_y"`
	Hidden  bool   `json:"cursor_hidden"`
	Faint   []any  `json:"faint"`
	Want    wanted `json:"want"`

	draw string
}

type wanted struct {
	Mode string `json:"mode"`
}

func readRecorded(t *testing.T, name string) recorded {
	t.Helper()
	_, dir := replayPair(t)
	raw, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var r recorded
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Faint) != 0 || r.Hidden {
		t.Fatalf("the screen %s has faint text or a hidden cursor, which the replay does not draw", name)
	}
	text, err := os.ReadFile(filepath.Join(dir, name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("\x1b[H\x1b[2J")
	for i, line := range strings.Split(strings.TrimRight(string(text), "\n"), "\n") {
		fmt.Fprintf(&b, "\x1b[%d;1H%s", i+1, line)
	}
	fmt.Fprintf(&b, "\x1b[%d;%dH", r.CursorY+1, r.CursorX+1)
	r.draw = b.String()
	return r
}

// replayMode is the permission mode that the replay's first screen shows.
func replayMode(t *testing.T) string {
	t.Helper()
	mode := readRecorded(t, replayIdle).Want.Mode
	if mode == "" {
		t.Fatal("the recorded idle screen names no mode")
	}
	return mode
}

// replaySession is a session whose agent shows the recorded empty composer and
// reports idle, shows the pasted-text marker when it has read the paste of
// sampleText(id), and when it has read the Enter shows the marker back in the
// composer. From then on it echoes what it reads.
func replaySession(t *testing.T, id string) (*Bridge, *session.Session) {
	t.Helper()
	pair, _ := replayPair(t)
	first := readRecorded(t, replayIdle)
	dir := t.TempDir()
	write := func(name, data string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	paste := len("\x1b[200~") + len(sampleText(id)) + len("\x1b[201~")
	script := strings.Join([]string{
		"raw", "mode alt paste",
		"printfile " + write("1", first.draw+"\x1b]7501;state=idle:app="+pair.App+"\x07"),
		fmt.Sprintf("echo %d", paste),
		"printfile " + write("2", readRecorded(t, replayPasted).draw),
		"echo 1",
		"printfile " + write("3", readRecorded(t, replayBack).draw),
		"echo",
	}, "; ")
	tracker := new(osc7501.Tracker)
	s := startSession(t, script, func(c *session.Config) {
		c.Cols, c.Rows = first.Cols, first.Rows
		c.OSC = []session.OSCHook{Hook(tracker, nil)}
	})
	b := New(s, Config{Runtime: pair.Runtime, Version: pair.Version, Tracker: tracker})
	waitAtRest(t, b, "\u276f")
	return b, s
}

// waitAtRest waits until the session has a report and its screen shows want and
// has been quiet for longer than the fence asks for.
func waitAtRest(t *testing.T, b *Bridge, want string) {
	t.Helper()
	var text string
	poll(t, func() string { return "a screen at rest with " + want + "; it shows\n" + text }, func() (ok bool) {
		inFrozen(t, b, func(v inject.View, _ func([]byte) error) {
			text = v.Snapshot().Text
			ok = v.Report().Has && strings.Contains(text, want) && v.ScreenQuiet() > 2*inject.DefaultTiming().ScreenQuiet
		})
		return ok
	})
}

// onlyProbeAfterReplay shows that nothing was written since the replay's last
// screen: the writer types one key, and it is all that the agent then reads.
func onlyProbeAfterReplay(t *testing.T, s *session.Session) {
	t.Helper()
	if got := received(s); len(got) != 0 {
		t.Errorf("the agent received %q after its last screen", got)
	}
	onlyProbeReceived(t, s)
}
