package main

import (
	"fmt"
	"testing"
)

// offeredSets are the sets of operations the daemon can offer that matter to
// the rules: all of them, none, each one alone and each one missing. Rules
// that differ per operation then meet every operation both offered and not.
func offeredSets() []deskOps {
	all := deskOps{true, true, true, true, true, true, true, true}
	sets := []deskOps{all, {}}
	for i := range 8 {
		for _, on := range []bool{true, false} {
			set := deskOps{}
			if !on {
				set = all
			}
			f := []*bool{&set.View, &set.Request, &set.StartRequest, &set.Start, &set.Stop, &set.Brake, &set.Close, &set.Lock}
			*f[i] = on
			sets = append(sets, set)
		}
	}
	return sets
}

// forEachView calls fn with every combination of the facts deriveView reads,
// among them values it does not know, and returns how many it made.
func forEachView(fn func(viewInput)) int {
	var n int
	bools := []bool{false, true}
	for _, waiting := range bools {
		for _, locked := range bools {
			for rows := range 3 {
				for _, present := range bools {
					for _, launch := range bools {
						for _, staleFirst := range bools {
							for _, status := range []statusFact{statusUnreadable, statusNone, statusPending, statusOpen, statusOpenPending, statusForeign, statusDenied, 7, 200} {
								for _, request := range []requestFact{requestHeldAway, requestHeldHere, requestNone, 9} {
									for _, opened := range bools {
										for _, card := range []cardFact{cardExpired, cardLive, cardNone, 9} {
											for _, start := range bools {
												for _, epoch := range []uint64{0, 7} {
													for _, count := range []int{-1, 0, 2} {
														for _, offered := range offeredSets() {
															n++
															fn(viewInput{waiting, locked, rows, present, launch, staleFirst, status, request, opened, card, start, epoch, count, offered})
														}
													}
												}
											}
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}
	return n
}

// TestDeskViewTuples enumerates the whole state of the desk screen and checks
// what the one function that derives its view lets through. Every rule the
// screen, the keys and the selection follow is one of the invariants below;
// a state found wrong later is a missing invariant, not another predicate.
func TestDeskViewTuples(t *testing.T) {
	failures := map[string]int{}
	example := map[string]string{}
	violate := func(rule string, in viewInput, v deskView) {
		if failures[rule]++; failures[rule] == 1 {
			example[rule] = fmt.Sprintf("%+v -> %+v", in, v)
		}
	}
	ran := forEachView(func(in viewInput) {
		v := deriveView(in)
		known := in.Status <= statusDenied
		readable := known && in.Status != statusUnreadable && in.RowPresent
		pending := readable && (in.Status == statusPending || in.Status == statusOpenPending)
		ours := readable && in.Epoch != 0 && (in.Status == statusOpen || in.Status == statusOpenPending)
		held := in.Request != requestNone
		check := func(rule string, ok bool) {
			if !ok {
				violate(rule, in, v)
			}
		}
		o, off := v.Ops, in.Offered

		// The daemon's offer bounds the keys.
		check("an operation is offered that the daemon does not offer",
			(!o.View || off.View) && (!o.Request || off.Request) && (!o.StartRequest || off.StartRequest) && (!o.Start || off.Start) &&
				(!o.Stop || off.Stop) && (!o.Brake || off.Brake) && (!o.Close || off.Close) && (!o.Lock || off.Lock))

		// No comparison code unless a live card is pending in a status that
		// could be read: never from a denied, unreadable or unknown one.
		check("a comparison code is shown outside a readable pending status with a live card",
			!v.Code || (pending && in.Card == cardLive && !in.Locked))
		check("a comparison code is shown from a denied, unreadable or unknown status",
			!v.Code || (in.Status != statusDenied && readable))
		check("a pending status with a live card in an unlocked desk shows no code",
			!(pending && in.Card == cardLive && !in.Locked) || v.Code)

		// w: never while a request is held or pending, or the status is
		// unknown; exactly when nothing is held, pending or open.
		check("w is offered while a request is held, pending or open, or its status is unknown",
			!o.Request || (in.Status == statusNone && readable && !held && in.Card == cardNone && in.Epoch == 0))
		check("w is withheld although nothing is held, pending or open",
			o.Request == (off.Request && in.Status == statusNone && readable && !held && in.Card == cardNone && in.Epoch == 0 && !in.StaleFirst && !in.Locked))

		// c: exactly when a request or a window may exist.
		check("c does not follow whether a request or window may exist",
			o.Close == (off.Close && (held || in.Epoch != 0)))

		// j and k never lose what the desk holds.
		check("the selection moves while the desk holds a card or a start card",
			!v.Select || (in.Card == cardNone && !in.StartCard))
		check("the selection moves while a request is held that no open window answers",
			!v.Select || !held || ours || in.Opened)
		check("the selection moves while a card is pending",
			!v.Select || !pending)
		check("the selection moves with fewer than two rows",
			!v.Select || in.Rows >= 2)
		check("the selection is pinned although nothing is held",
			v.Select == (in.Rows >= 2 && in.Card == cardNone && !in.StartCard && (!held || ours || in.Opened) && !pending))

		// A status the desk cannot read offers nothing that opens or starts.
		if !readable {
			check("an unreadable status offers a window or lead command that opens or starts",
				!o.Request && !o.StartRequest && !o.Start && !o.Stop && !v.Code)
			check("an unreadable status shows a window state",
				v.Header == headerLocked && in.Locked || v.Header == headerWaiting && in.Waiting && !in.Locked || v.Header == headerUnavailable && !in.Locked && !in.Waiting)
		}
		check("a start request, a start or a stop is offered outside the desk's open window",
			(!o.StartRequest && !o.Start && !o.Stop) || ours)
		check("a start request is offered with a card or start card held, or a card pending",
			!o.StartRequest || (in.Card == cardNone && !in.StartCard && !pending))
		check("a start is offered without an approved start card or with a card pending",
			!o.Start || (in.StartCard && in.Card == cardNone))
		check("a stop, a brake-stop or a view is offered without what names a launch or a count",
			(!o.Stop || (in.Count >= 0 && in.HasLaunch)) && (!o.Brake || (in.Count >= 0 && in.HasLaunch)) && (!o.View || in.HasLaunch))
		check("a locked desk offers its lock",
			!(o.Lock && in.Locked))

		// The header.
		check("the header is not the lock's while locked", !in.Locked || v.Header == headerLocked)
		check("the header is not the waiting one while waiting", in.Locked || !in.Waiting || v.Header == headerWaiting)
		check("an open header without the desk's own open window", v.Header != headerOpen || (ours && v.Epoch == in.Epoch))
		check("a pending header without a pending status and a live card", v.Header != headerPending || (pending && in.Card == cardLive))
		check("an epoch shown outside the open header", v.Header == headerOpen || v.Epoch == 0)
	})
	if ran != 5971968 {
		t.Fatalf("enumerated %d states, want 5971968", ran)
	}
	for rule, n := range failures {
		t.Errorf("%s: %d states, e.g. %s", rule, n, example[rule])
	}

	// Fail closed: nothing known offers nothing.
	if v := deriveView(viewInput{}); v != (deskView{}) {
		t.Errorf("the zero state derived %+v", v)
	}
}
