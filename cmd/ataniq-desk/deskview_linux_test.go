package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/viewwire"
)

// Each row describes the operator's keys from the desk guide, with all
// capabilities offered. Upper-case S is the second use of s (approved start).
// Cross each row with independent hello offers, lock, clock-independent
// directory sizes and counts. Expectations do not call the fact mapper.
func TestDeskViewTuples(t *testing.T) {
	now := time.Unix(123456, 0)
	later := now.Add(time.Minute)
	a := clientapi.WindowTarget{Target: "a", Launch: "one"}
	b := clientapi.WindowTarget{Target: "b", Launch: "two"}
	rebound := clientapi.WindowTarget{Target: "a", Launch: "two"}
	ops := []string{viewwire.OpViewOpen, clientapi.OpWindowRequest, clientapi.OpStartRequest, clientapi.OpLeadStart, clientapi.OpLeadStop, clientapi.OpBrakeStop, clientapi.OpWindowClose, clientapi.OpDeskLock}
	const letters = "vwsSxbcL"
	status := clientapi.DeskWindowStatus{Target: a.Target, Launch: a.Launch}
	empty := viewInput{Confirmable: true, Selected: a, Read: statusRead{status, readOK}, Now: now}
	held := empty
	held.RequestID, held.RequestRow = "window", a
	pending := held
	pending.Read.PendingID, pending.Read.ShortCode = "window", "K7Q-4MZ"
	pending.Card = clientapi.DeskCard{ID: "window", Code: "K7Q-4MZ", Expires: later}
	opened := held
	opened.Opened = true
	opened.Read.WindowLaunch = &a.Launch
	opened.Read.Epoch, opened.Read.OpenedRequest, opened.Read.ExpiresAt = 7, "window", &later
	approved := opened
	approved.Read.ApprovedCardID, approved.Read.GrantExpiresAt = "start", &later
	approved.StartID, approved.StartRow, approved.StartEpoch = "start", a, 7
	grantExpired := approved
	grantExpired.Read.GrantExpiresAt = &now
	start := approved
	start.Card = clientapi.DeskCard{ID: "start", Code: "R2D-9XK", Expires: later}
	start.Read.PendingID, start.Read.ShortCode = start.Card.ID, start.Card.Code

	type example struct {
		name           string
		in             viewInput
		keys           string
		header         headerKind
		code, navigate bool
	}
	cases := []example{
		{"empty", empty, "vwbL", headerNone, false, true},
		{"waiting for read", held, "vbcL", headerUnresolved, false, false},
		{"seat deciding", pending, "vbcL", headerPending, true, false},
		{"window open", opened, "vsxbcL", headerOpen, false, true},
		{"grant deadline", grantExpired, "vxbcL", headerOpen, false, false},
		{"start approved", approved, "vSxbcL", headerOpen, false, false},
		{"start pending", start, "vxbcL", headerOpen, true, false},
	}
	add := func(name string, in viewInput, keys string, h headerKind, code, nav bool) {
		cases = append(cases, example{name, in, keys, h, code, nav})
	}
	pendingOnly := opened
	pendingOnly.Read.PendingID = "start"
	add("status pending after local start card expiry", pendingOnly, "vxbcL", headerOpen, false, false)
	expired := pending
	expired.Now = later
	add("expired pending card", expired, "vbcL", headerUnresolved, false, false)
	away := expired
	away.Selected = b
	away.Read = statusRead{clientapi.DeskWindowStatus{Target: b.Target, Launch: b.Launch}, readOK}
	add("expired card on A while B reports empty", away, "vbcL", headerUnresolved, false, false)
	away.Now = now
	away.Read.PendingID = "different"
	away.Read.ShortCode = pending.Card.Code
	add("live card on A while B has a different pending ID", away, "vbcL", headerUnresolved, false, false)
	away.Read.PendingID = "window"
	add("matching card ID on another row", away, "vbcL", headerUnresolved, false, false)
	mismatch := pending
	mismatch.Read.PendingID = "different"
	add("wrong pending ID", mismatch, "vbcL", headerUnresolved, false, false)
	mismatch = pending
	mismatch.Read.ShortCode = "R2D-9XK"
	add("wrong comparison code", mismatch, "vbcL", headerUnresolved, false, false)
	mismatch = pending
	mismatch.Read.PendingExpiresAt = &now
	add("pending deadline", mismatch, "vbcL", headerUnresolved, false, false)
	for _, row := range []clientapi.WindowTarget{b, rebound} {
		foreign := opened
		foreign.Selected = row
		foreign.Read.Target, foreign.Read.Launch = row.Target, row.Launch
		add("opening outside request "+row.Target+row.Launch, foreign, "vbcL", headerForeign, false, true)
		stale := opened
		stale.Selected = row
		add("read for another row "+row.Target+row.Launch, stale, "vcL", headerUnavailable, false, true)
		wrong := approved
		wrong.StartRow = row
		add("start card on another row "+row.Target+row.Launch, wrong, "vxbcL", headerOpen, false, false)
	}
	wrong := approved
	wrong.StartEpoch++
	add("start card from superseded epoch", wrong, "vxbcL", headerOpen, false, false)
	wrong = approved
	wrong.Read.PendingID = "other"
	add("second card pending", wrong, "vxbcL", headerOpen, false, false)
	foreign := opened
	foreign.Read.OpenedRequest = "other"
	add("foreign opening", foreign, "vbcL", headerForeign, false, true)
	noClock := approved
	noClock.Now = time.Time{}
	add("zero clock with approved start", noClock, "vbcL", headerForeign, false, false)
	noClock = pending
	noClock.Now = time.Time{}
	add("zero clock with pending card", noClock, "vbcL", headerUnresolved, false, false)
	for _, deadline := range []*time.Time{nil, &now} {
		expired := opened
		expired.Read.ExpiresAt = deadline
		add("no live deadline", expired, "vbcL", headerForeign, false, true)
	}
	stale := empty
	stale.Selected.Launch = ""
	stale.Read.Launch = ""
	add("first launch", stale, "wL", headerNone, false, true)
	stale.StaleFirst = true
	add("stale first launch", stale, "L", headerNone, false, true)
	for _, outcome := range []readOutcome{notRead, readRefused, 99} {
		unread := pending
		unread.Read.Outcome = outcome
		add("no authoritative status", unread, "vcL", headerUnavailable, false, false)
	}
	gone := held
	gone.Selected = clientapi.WindowTarget{}
	add("vanished request target", gone, "cL", headerUnavailable, false, false)
	broken := opened
	broken.Read.Outcome = notOffered
	add("break-glass", broken, "vbcL", headerUnavailable, false, true)

	// All, none, each operation alone, and each omitted on the row.
	masks := []int{255, 0}
	for i := range ops {
		masks = append(masks, 1<<i, 255^(1<<i))
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			check := func(in viewInput, count int) {
				t.Helper()
				got := deriveView(in)
				header, code := c.header, c.code
				if in.Waiting {
					header = headerWaiting
				}
				locked := in.Read.Locked && c.header != headerUnavailable
				if locked {
					header, code = headerLocked, false
				}
				if got.Header != header || got.Code != code || got.Select != (in.Rows >= 2 && c.navigate) || (got.Epoch != 0) != (header == headerOpen) || (header == headerOpen && got.Epoch != 7) {
					t.Fatalf("presentation %+v for %+v", got, in)
				}
				for i, op := range ops {
					key := letters[i]
					offer := slices.Contains(in.RowOps, op)
					if key == 'c' || key == 'L' {
						offer = slices.Contains(in.DirectoryOps, op)
					}
					want := offer && strings.IndexByte(c.keys, key) >= 0
					if locked && strings.IndexByte("wsSxL", key) >= 0 {
						want = false
					}
					if count < 0 && (key == 'x' || key == 'b') {
						want = false
					}
					if got.Ops.has(op) != want {
						t.Fatalf("%s offered = %t, want %t for %+v", op, got.Ops.has(op), want, in)
					}
				}
			}
			for _, locked := range []bool{false, true} {
				for _, waiting := range []bool{false, true} {
					for _, rows := range []int{0, 1, 2, 3} {
						for _, count := range []int{-1, 0, 1, 2, 16} {
							for _, mask := range masks {
								for dir := range 4 {
									in := c.in
									in.Read.Locked, in.Waiting, in.Rows = locked, waiting, rows
									if count >= 0 {
										in.DirectoryCount, in.Read.Coordinators = &count, &count
									}
									if in.Read.Outcome != notOffered {
										in.RowOps = []string{clientapi.OpWindowStatus}
									}
									if dir&1 != 0 {
										in.DirectoryOps = append(in.DirectoryOps, clientapi.OpWindowClose)
									}
									if dir&2 != 0 {
										in.DirectoryOps = append(in.DirectoryOps, clientapi.OpDeskLock)
									}
									for i, op := range ops {
										if mask&(1<<i) != 0 {
											in.RowOps = append(in.RowOps, op)
										}
									}

									check(in, count)
									if count >= 0 && in.Read.Outcome == readOK {
										different := count + 1
										in.DirectoryCount = &different
										check(in, -1)
									}
								}
							}
						}
					}
				}
			}
		})
	}
	if got := deriveView(viewInput{}); got != (deskView{}) {
		t.Fatalf("empty view = %+v", got)
	}
}

// Cross the ownership evidence independently as well: granting an operation
// or painting a code implies the corresponding evidence, even for tuples a
// well-behaved peer and worker would never produce together.
func TestDeskViewEvidenceTuples(t *testing.T) {
	now := time.Unix(123456, 0)
	later := now.Add(time.Minute)
	a := clientapi.WindowTarget{Target: "a", Launch: "1"}
	rows := []clientapi.WindowTarget{a, {Target: "a", Launch: "2"}, {Target: "b", Launch: "1"}, {}}
	ops := []string{clientapi.OpWindowStatus, clientapi.OpWindowRequest, clientapi.OpStartRequest, clientapi.OpLeadStart, clientapi.OpLeadStop, clientapi.OpBrakeStop}
	count := 1
	check := func(in viewInput) {
		t.Helper()
		v := deriveView(in)
		read := in.Selected.Target != "" && in.Read.Target == in.Selected.Target && in.Read.Launch == in.Selected.Launch && in.Read.Outcome == readOK && slices.Contains(in.RowOps, clientapi.OpWindowStatus)
		if read && in.Read.PendingID != "" && v.Select {
			t.Fatal("selection moved while status still reports a pending card")
		}
		if v.Code || v.Ops.Start || v.Ops.Stop || v.Ops.StartRequest || v.Ops.Request {
			if in.Read.Locked || in.Selected.Target == "" || in.Read.Target != in.Selected.Target || in.Read.Launch != in.Selected.Launch || in.Read.Outcome != readOK || !slices.Contains(in.RowOps, clientapi.OpWindowStatus) {
				t.Fatalf("trusted unrelated, unreadable or locked status: %+v -> %+v", in, v)
			}
		}
		if v.Code && (in.Selected != a || in.Card.ID == "" || in.Card.ID != in.Read.PendingID || !in.Card.Expires.After(now) || (in.Card.ID != in.RequestID && in.Card.ID != in.StartID)) {
			t.Fatalf("displayed an unconfirmed card: %+v", in)
		}
		if v.Ops.Start || v.Ops.Stop || v.Ops.StartRequest {
			if in.Selected != a || in.RequestID == "" || in.RequestID != in.Read.OpenedRequest || in.Read.Epoch == 0 || !in.Read.ExpiresAt.After(now) {
				t.Fatalf("window command outside the grant: %+v", in)
			}
		}
		if v.Ops.Start && (in.Read.PendingID != "" || in.Card.ID != "" || in.StartID == "") {
			t.Fatalf("start without a settled card: %+v", in)
		}
		if v.Ops.Request && (in.RequestID != "" || in.Card.ID != "" || in.Read.PendingID != "" || in.Read.Epoch != 0 || in.Read.OpenedRequest != "") {
			t.Fatalf("second request offered: %+v", in)
		}
	}
	for _, selected := range rows {
		for _, readRow := range rows {
			for _, outcome := range []readOutcome{notRead, readRefused, notOffered, readOK, 255} {
				for _, opening := range []string{"", "window", "foreign"} {
					for _, pending := range []string{"", "window", "start", "foreign"} {
						for _, card := range []string{"", "window", "start", "foreign"} {
							for bits := range 256 {
								st := clientapi.DeskWindowStatus{
									Target: readRow.Target, Launch: readRow.Launch, ApprovedCardID: "start", GrantExpiresAt: &later, WindowLaunch: &a.Launch, OpenedRequest: opening,
									Locked: bits&1 != 0, PendingID: pending, Coordinators: &count, ShortCode: "K7Q-4MZ", ExpiresAt: &later,
								}
								in := viewInput{
									Confirmable: true, Selected: selected, RequestRow: a, StartRow: a, StartEpoch: 7, Rows: 2, RowOps: ops,
									Read: statusRead{st, outcome}, Now: now, Opened: bits&2 != 0,
								}
								if bits&4 != 0 {
									in.RequestID = "window"
								}
								if bits&8 != 0 {
									in.StartID = "start"
								}
								if bits&16 != 0 {
									in.Read.Epoch = 7
								}
								if bits&32 != 0 {
									in.Read.ExpiresAt = &now
								}
								in.Card = clientapi.DeskCard{ID: card, Code: "K7Q-4MZ", Expires: now}
								if bits&64 != 0 {
									in.Card.Expires = later
								}
								if bits&128 != 0 {
									in.RowOps = ops[1:]
								}
								check(in)
							}
						}
					}
				}
			}
		}
	}
}
