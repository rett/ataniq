package main

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	"ataniq/internal/clientapi"
)

// The desk screen's request, card and status state is a small machine. Its
// inputs are the seat's decision on the window request and what the desk can
// read of it, and the tests below drive the live worker through every input
// and check what the operator sees and what the desk holds. The cases name the
// inputs:
//
//	seat: pending   the seat has not decided; the card is live
//	      open      the seat approved; the window is open on this connection
//	      start     the window is open and a start card waits for the seat
//	      ended     the seat denied it, it ran out, or the window closed
//	view: readable  the row is listed and window.status answers
//	      refused   the row is listed and the daemon refuses window.status
//	      unoffered the row is listed and hello does not offer window.status
//	      gone      the row is not listed any more
type deskWorld struct{ seat, view string }

func (w deskWorld) String() string { return w.seat + "/" + w.view }

var (
	deskSeats = []string{"pending", "open", "ended"}
	deskViews = []string{"readable", "refused", "unoffered", "gone"}
	unread    = []string{"refused", "unoffered", "gone"}
)

// deskObs is what the screen shows and what the desk holds.
type deskObs struct {
	header    string // a part of the header row
	code      bool   // the comparison code is painted
	card      bool   // the desk keeps a card, painted or not
	held      bool   // the desk keeps the window request it made
	startCode bool   // the comparison code of a start card is painted
	second    bool   // the second of two listed leads is selected
	// What the desk offers.
	closeOK, requestOK, stopOK, startRequestOK, startOK bool
}

// Outcomes of reading the window status, as the screen shows them.
var (
	showsPending = deskObs{header: "seat decision pending", code: true, card: true, held: true, closeOK: true}
	showsOpen    = deskObs{header: "control window open   epoch 7", held: true, closeOK: true, stopOK: true, startRequestOK: true}
	showsEnded   = deskObs{header: "no active control window", requestOK: true}
	// A start card waits for the seat in the open window: its code is shown,
	// and no second start request or start is offered.
	showsStartPending = deskObs{header: "control window open   epoch 7", startCode: true, card: true, held: true, closeOK: true, stopOK: true}
	// The start card ran out while the daemon still reports it pending: no
	// code, no second start request.
	showsStartLate = deskObs{header: "control window open   epoch 7", held: true, closeOK: true, stopOK: true}
)

// onSecond is obs on the second of two listed leads.
func onSecond(o deskObs) deskObs { o.second = true; return o }

// An unreadable status shows no window state and no code, offers no window or
// lead command, and keeps the request (and the card, until it expires) the
// desk held: it cannot tell whether the seat decided.
func unreadable(card, held bool) deskObs {
	return deskObs{header: "window status unavailable", card: card, held: held, closeOK: held}
}

func (f *controlFixture) setWorld(w deskWorld) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending, f.epoch = "", 0
	switch w.seat {
	case "pending":
		f.pending = windowID
	case "open":
		f.epoch = 7
	case "start":
		f.epoch, f.pending = 7, startID
	}
	f.noRows = w.view == "gone"
	f.omitStatusOp = w.view == "unoffered"
	f.refuseOp, f.refuseCode = "", ""
	if w.view == "refused" {
		f.refuseOp = clientapi.OpWindowStatus
	}
}

func (w *controlWorker) observe() deskObs {
	page := w.painted()
	header, _, _ := strings.Cut(page[strings.Index(page, "\x1b[1;1H"):], "\x1b[2;1H")
	return deskObs{
		header:         styleSequence.ReplaceAllString(header, ""),
		code:           strings.Contains(page, "K7Q-4MZ"),
		card:           w.screen.card.ID != "",
		held:           w.screen.requestID != "",
		startCode:      strings.Contains(page, "R2D-9XK"),
		second:         w.screen.row().LeadRole == "other/lead",
		closeOK:        w.screen.can(clientapi.OpWindowClose),
		requestOK:      w.screen.can(clientapi.OpWindowRequest),
		stopOK:         w.screen.can(clientapi.OpLeadStop),
		startRequestOK: w.screen.can(clientapi.OpStartRequest),
		startOK:        w.screen.can(clientapi.OpLeadStart),
	}
}

func (got deskObs) check(t *testing.T, when string, want deskObs) {
	t.Helper()
	header := got.header
	got.header, want.header = "", strings.TrimSpace(want.header)
	if !strings.Contains(header, want.header) || got != (deskObs{code: want.code, card: want.card, held: want.held, startCode: want.startCode, second: want.second, closeOK: want.closeOK, requestOK: want.requestOK, stopOK: want.stopOK, startRequestOK: want.startRequestOK, startOK: want.startOK}) {
		t.Fatalf("%s: header %q, got %+v, want header containing %q and %+v", when, strings.TrimSpace(header), got, want.header, want)
	}
}

func addOtherLead(f *controlFixture) clientapi.DirectoryRow {
	other := f.row
	other.ProjectID, other.LeadRole, other.BindingID = "other", "other/lead", "binding-other"
	other.Target = other.DirectoryTarget.ID()
	other.Launch = &clientapi.DirectoryLaunch{Epoch: 14, Intent: strings.Repeat("c", 32)}
	f.others = []clientapi.DirectoryRow{other}
	f.otherOps = []string{clientapi.OpWindowStatus, clientapi.OpWindowRequest, clientapi.OpStartRequest, clientapi.OpLeadStop}
	return other
}

// deskStart is the screen after a window request: pending, or the seat's
// approval read. With two it lists a second lead with its own launch and offers.
func deskStart(t *testing.T, start string, two bool) (*controlFixture, *controlWorker) {
	f := newControlPeer(t)
	if two {
		addOtherLead(f)
	}
	w := f.worker()
	w.press('w')
	w.observe().check(t, "after the request", showsPending)
	if start == "open" {
		f.approveWorkerWindow(w)
		w.observe().check(t, "after the approval", showsOpen)
	}
	return f, w
}

// deskStep is one change of the world, the keys then pressed, and what the
// screen then shows.
type deskStep struct {
	world  deskWorld
	late   bool // the daemon still reports the request pending, past its expiry
	drop   bool // the daemon closes the parent connection
	expire bool // time passes until the card has run out
	// hold acts on the screen as it is shown: the world changed, but the
	// desk has not read it yet.
	hold bool
	// refuse is the code of the daemon's refusal of a refused view
	// (forbidden when empty).
	refuse clientapi.ErrorCode
	// keys are pressed after the change; the last one is the key that ends
	// the session when ends is set: the worker then must end with the
	// refusal named by ends, send no close, and publish no other screen.
	keys string
	ends clientapi.ErrorCode
	// relaunch gives the lead a new recorded launch.
	relaunch bool
	// requests, when set, is how many window requests the desk has sent in
	// all by the end of the step.
	requests int
	want     deskObs
}

func (s deskStep) String() string {
	return fmt.Sprintf("%v late=%v drop=%v expire=%v hold=%v refuse=%q keys=%q ends=%q", s.world, s.late, s.drop, s.expire, s.hold, s.refuse, s.keys, s.ends)
}

func (s deskStep) run(t *testing.T, f *controlFixture, w *controlWorker) {
	t.Helper()
	f.setWorld(s.world)
	f.mu.Lock()
	f.lateExpiry = s.late
	if s.refuse != "" {
		f.refuseCode = s.refuse
	}
	if s.relaunch {
		f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("b", 32)}
	}
	f.mu.Unlock()
	switch {
	case s.hold:
	case s.drop:
		f.mu.Lock()
		f.parent.Close()
		f.mu.Unlock()
		w.next() // the reconnecting screen
		w.next() // the new parent
	case s.expire:
		for range 40 { // the 1 minute card runs out
			w.next()
		}
	default:
		w.next()
	}
	keys := []byte(s.keys)
	if s.ends != "" {
		before := f.requestIndex()
		for _, k := range keys[:len(keys)-1] {
			w.press(k)
		}
		w.ends(s.ends, keys[len(keys)-1])
		for _, r := range f.requests[before:] {
			if r.Op == clientapi.OpWindowClose {
				t.Fatalf("%s: the session ended, but not before the close was sent", s)
			}
		}
		return
	}
	for _, k := range keys {
		w.press(k)
	}
	w.observe().check(t, s.String(), s.want)
	if s.requests != 0 {
		f.mu.Lock()
		defer f.mu.Unlock()
		sent := 0
		for _, r := range f.requests {
			if r.Op == clientapi.OpWindowRequest {
				sent++
			}
		}
		if sent != s.requests {
			t.Fatalf("%s: the desk sent %d window requests, want %d", s, sent, s.requests)
		}
	}
}

func deskCases() map[string][]deskStep {
	cases := map[string][]deskStep{}
	add := func(name string, steps ...deskStep) { cases[name] = steps }
	read := func(seat string, want deskObs) deskStep {
		return deskStep{world: deskWorld{seat, "readable"}, want: want}
	}
	seen := func(seat, view string, card, held bool) deskStep {
		return deskStep{world: deskWorld{seat, view}, want: unreadable(card, held)}
	}
	// A request waiting for the seat.
	add("pending/seat undecided", read("pending", showsPending))
	add("pending/denied", read("ended", showsEnded))
	add("pending/approved", read("open", showsOpen))
	add("pending/reconnect", deskStep{world: deskWorld{"ended", "readable"}, drop: true, want: showsEnded})
	add("open/reconnect", deskStep{world: deskWorld{"ended", "readable"}, drop: true, want: showsEnded})
	add("open/still open", read("open", showsOpen))
	add("open/closed", read("ended", showsEnded))
	// The seat's decision is read as pending after the card ran out, as when
	// the daemon has not yet swept the request: the desk cannot tell it
	// ended, so it keeps the request, its close and no second request.
	lateObs := deskObs{header: "request pending or unknown", held: true, closeOK: true}
	late := deskStep{world: deskWorld{"pending", "readable"}, late: true, want: lateObs}
	add("pending/still pending after the card ran out", late)
	add("pending/still pending after the card ran out, then denied", late, read("ended", showsEnded))
	add("pending/still pending after the card ran out, then approved", late, read("open", showsOpen))
	for _, view := range unread {
		add("pending/still pending after the card ran out, then "+view, late, seen("pending", view, false, true))
	}
	for _, view := range unread {
		// Reading goes wrong while the request waits.
		add("pending/"+view, seen("pending", view, true, true))
		add("pending/"+view+" then undecided", seen("pending", view, true, true), read("pending", showsPending))
		add("pending/"+view+" then denied", seen("pending", view, true, true), read("ended", showsEnded))
		add("pending/"+view+" then approved", seen("pending", view, true, true), read("open", showsOpen))
		add("pending/"+view+" and the seat denies", seen("pending", view, true, true), seen("ended", view, true, true), read("ended", showsEnded))
		add("pending/"+view+" and the seat approves", seen("pending", view, true, true), seen("open", view, true, true), read("open", showsOpen))
		add("pending/"+view+" and the card runs out", seen("pending", view, true, true), deskStep{world: deskWorld{"ended", view}, expire: true, want: unreadable(false, true)})
		add("pending/"+view+" and the card runs out, then denied", seen("pending", view, true, true), deskStep{world: deskWorld{"ended", view}, expire: true, want: unreadable(false, true)}, read("ended", showsEnded))
		add("pending/"+view+" then reconnect", seen("pending", view, true, true), deskStep{world: deskWorld{"ended", "readable"}, drop: true, want: showsEnded})
		// Reading goes wrong while the window is open.
		add("open/"+view, seen("open", view, false, true))
		add("open/"+view+" then open", seen("open", view, false, true), read("open", showsOpen))
		add("open/"+view+" then closed", seen("open", view, false, true), read("ended", showsEnded))
		add("open/"+view+" and the window closes", seen("open", view, false, true), seen("ended", view, false, true), read("ended", showsEnded))
		add("open/"+view+" then reconnect", seen("open", view, false, true), deskStep{world: deskWorld{"ended", "readable"}, drop: true, want: showsEnded})
		// Reading goes wrong after the request ended.
		add("ended/"+view, read("ended", showsEnded), seen("ended", view, false, false))
		add("ended/"+view+" then readable", read("ended", showsEnded), seen("ended", view, false, false), read("ended", showsEnded))
	}
	// The read before a confirmed close is refused with a code that ends the
	// session. It is not the close's refusal: the desk ends before it sends
	// the close, and leaves no screen that shows the card it cannot confirm.
	closeThenRefused := func(seat string, card bool) []deskStep {
		return []deskStep{
			seen(seat, "refused", card, true),
			{world: deskWorld{seat, "refused"}, hold: true, keys: "c", want: unreadable(card, true)},
			{world: deskWorld{seat, "refused"}, hold: true, refuse: clientapi.CodeInternal, keys: "y", ends: clientapi.CodeInternal},
		}
	}
	add("pending/refused, then the read before the close is refused", closeThenRefused("pending", true)...)
	add("open/refused, then the read before the close is refused", closeThenRefused("open", false)...)
	// The selection stays on the lead while the desk holds a request that
	// has not ended, even after its card ran out: the daemon still reports
	// the request pending on that lead only, and the other lead would offer
	// a second request that withdraws it.
	add("two/pending/the card ran out, then the selection key moves nowhere", late,
		deskStep{world: deskWorld{"pending", "readable"}, late: true, hold: true, keys: "j", requests: 1, want: lateObs},
		deskStep{world: deskWorld{"pending", "readable"}, late: true, hold: true, keys: "w", requests: 1, want: lateObs})
	add("two/pending/the card ran out, then the request is denied and the selection moves",
		late, read("ended", showsEnded),
		deskStep{world: deskWorld{"ended", "readable"}, hold: true, keys: "j", want: onSecond(showsEnded)})
	add("two/pending/the card ran out and the status cannot be read",
		late, seen("pending", "refused", false, true),
		deskStep{world: deskWorld{"pending", "refused"}, hold: true, keys: "j", want: unreadable(false, true)})
	add("two/open/the window is open, the selection moves", read("open", showsOpen),
		deskStep{world: deskWorld{"open", "readable"}, hold: true, keys: "jw", requests: 1, want: onSecond(deskObs{header: "control window unavailable", held: true, closeOK: true})})
	// The window is open and a status the desk cannot read, on this lead or
	// the one it moves to, does not take the selection back: the request is
	// answered, so only a request still waiting for the seat pins it.
	add("two/open/the window is open and a status cannot be read, the selection moves and returns",
		deskStep{world: deskWorld{"open", "refused"}, keys: "j", want: onSecond(unreadable(false, true))},
		deskStep{world: deskWorld{"open", "refused"}, hold: true, keys: "k", want: unreadable(false, true)},
		read("open", showsOpen))
	// A start card inside the open window: its code shows while it is
	// pending, and neither a second start request nor a start is offered
	// while the daemon reports it, also after the card ran out.
	add("open/start card pending",
		deskStep{world: deskWorld{"open", "readable"}, keys: "s", want: showsStartPending},
		read("start", showsStartPending))
	add("two/open/start card pending after the card ran out",
		deskStep{world: deskWorld{"open", "readable"}, keys: "s", want: showsStartPending},
		deskStep{world: deskWorld{"start", "readable"}, late: true, want: showsStartLate},
		deskStep{world: deskWorld{"start", "readable"}, late: true, hold: true, keys: "sj", want: showsStartLate})
	// The row leaves the directory while a start card waits, and returns. The
	// desk keeps the card it raised and, once the row is back with the same
	// window and launch, shows its code and offers no second start request
	// or start. A changed window or launch, or a card that ran out, forgets it.
	startCard := deskStep{world: deskWorld{"open", "readable"}, keys: "s", want: showsStartPending}
	add("open/start card pending, the row leaves and returns", startCard,
		seen("start", "gone", true, true), read("start", showsStartPending))
	add("open/start card pending, the row is gone while the card runs out", startCard,
		deskStep{world: deskWorld{"start", "gone"}, expire: true, want: unreadable(false, true)},
		deskStep{world: deskWorld{"start", "readable"}, want: showsStartLate})
	add("open/start card pending, the row is gone and the window closes", startCard,
		seen("start", "gone", true, true), read("ended", showsEnded))
	add("open/start card pending, the row is gone and returns with a new launch", startCard,
		seen("start", "gone", true, true),
		deskStep{world: deskWorld{"start", "readable"}, relaunch: true, want: showsStartLate})
	return cases
}

// belief is what the desk can know after reading: it keeps the request and
// the card until a readable status shows them over, and a card shows only for
// a request the seat has not decided.
type belief struct{ card, held bool }

func (b *belief) after(w deskWorld) deskObs {
	if w.view != "readable" {
		return unreadable(b.card, b.held)
	}
	switch w.seat {
	case "open":
		b.card, b.held = false, true
		return showsOpen
	case "ended":
		b.card, b.held = false, false
		return showsEnded
	}
	return showsPending
}

func init() {
	n4Case("DeskStates", func(t *testing.T) {
		for name, steps := range deskCases() {
			// The name's first words say how it starts: "two/" for two listed
			// leads, then "open/" for a window the seat approved.
			rest, two := strings.CutPrefix(name, "two/")
			start := "pending"
			if strings.HasPrefix(rest, "open/") {
				start = "open"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f, w := deskStart(t, start, two)
					for _, step := range steps {
						step.run(t, f, w)
					}
				})
			})
		}
	})
	// Every sequence of three changes of the world, with the seat's decision
	// only moving forward: a request that was denied does not become pending.
	n4Case("DeskStateSweep", func(t *testing.T) {
		var worlds []deskWorld
		for _, seat := range deskSeats {
			for _, view := range deskViews {
				worlds = append(worlds, deskWorld{seat, view})
			}
		}
		rank := func(w deskWorld) int {
			for i, s := range deskSeats {
				if s == w.seat {
					return i
				}
			}
			return -1
		}
		ran := 0
		for _, a := range worlds {
			for _, b := range worlds {
				for _, c := range worlds {
					if rank(a) > rank(b) || rank(b) > rank(c) {
						continue
					}
					ran++
					seq := []deskWorld{a, b, c}
					t.Run(fmt.Sprint(seq), func(t *testing.T) {
						synctest.Test(t, func(t *testing.T) {
							f, w := deskStart(t, "pending", false)
							know := belief{card: true, held: true}
							for _, world := range seq {
								deskStep{world: world, want: know.after(world)}.run(t, f, w)
							}
						})
					})
				}
			}
		}
		if ran != 640 {
			t.Fatalf("swept %d sequences, want 640", ran)
		}
	})
}

func TestDeskSelectionHint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "pending", true)
		if strings.Contains(w.painted(), "j/k select") {
			t.Fatal("advertised selection while pinned")
		}
		f.approveWorkerWindow(w)
		if !strings.Contains(w.painted(), "j/k select") {
			t.Fatal("hid selection after approval")
		}
	})
}
