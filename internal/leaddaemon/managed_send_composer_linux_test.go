package leaddaemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadunit"
)

// The tests of what a send's receipt says of the text that was in the
// composer before the message.

// sendAnswerKeys is sendAnswer for a holder that wrote keys to remove its own
// earlier unsent text.
func sendAnswerKeys(o wire.InjectOutcome, r wire.InjectReason, w wire.InjectWritten, keys int) func(string, string) (wire.Response, error) {
	return func(string, string) (wire.Response, error) {
		return wire.Response{OK: true, Inject: &wire.InjectResult{Outcome: o, Reason: r, Written: w, Keys: keys}}, nil
	}
}

// sendReading is what a send becomes for one answer of the holder.
type sendReading struct{ result, reason string }

// TestSendResultComposer holds the reading of every result that the wire
// carries, without keys and with the fewest and the most, and the receipt and
// the journal's outcome that a send gets from it. A result that the wire does
// not carry is uncertain and unproven.
func TestSendResultComposer(t *testing.T) {
	type words struct {
		outcome wire.InjectOutcome
		reason  wire.InjectReason
		written wire.InjectWritten
	}
	const nothing, partial, whole, unknown = wire.InjectWrittenNothing, wire.InjectWrittenPartial, wire.InjectWrittenWhole, wire.InjectWrittenUnknown
	died, notSubmitted := sendReading{resultUncertain, "died"}, sendReading{resultUncertain, "not-submitted"}
	removed := sendReading{resultNotDone, clientapi.SendEarlierRemoved}
	// The reading without keys and with them; none for a result that takes no
	// keys.
	none := sendReading{}
	want := map[words][2]sendReading{
		{wire.InjectOutcomeSubmitted, wire.InjectReasonNone, whole}:           {{resultDone, ""}, {resultDone, clientapi.SendEarlierRemoved}},
		{wire.InjectOutcomeNotNow, wire.InjectReasonNotReady, nothing}:        {{resultNotDone, clientapi.SendNotReady}, removed},
		{wire.InjectOutcomeNotNow, wire.InjectReasonBlocked, nothing}:         {{resultNotDone, clientapi.SendBlocked}, removed},
		{wire.InjectOutcomeNotNow, wire.InjectReasonComposer, nothing}:        {{resultNotDone, clientapi.SendComposer}, none},
		{wire.InjectOutcomeRefused, wire.InjectReasonUntested, nothing}:       {{resultNotDone, clientapi.SendUntested}, none},
		{wire.InjectOutcomeRefused, wire.InjectReasonText, nothing}:           {{resultNotDone, clientapi.SendTextRefused}, none},
		{wire.InjectOutcomeUncertain, wire.InjectReasonNotSubmitted, partial}: {notSubmitted, notSubmitted},
		{wire.InjectOutcomeUncertain, wire.InjectReasonDied, nothing}:         {died, died},
		{wire.InjectOutcomeUncertain, wire.InjectReasonDied, partial}:         {died, died},
		{wire.InjectOutcomeUncertain, wire.InjectReasonDied, whole}:           {died, died},
		{wire.InjectOutcomeUncertain, wire.InjectReasonDied, unknown}:         {died, died},
	}

	f := newSendFixture(t)
	f.openWindow(deskcontrol.OpSend)
	clock := f.x.cfg.Clock.(*leadunit.FakeClock)
	valid, uncertain := 0, ""
	for _, o := range []wire.InjectOutcome{wire.InjectOutcomeSubmitted, wire.InjectOutcomeNotNow, wire.InjectOutcomeRefused, wire.InjectOutcomeUncertain} {
		for _, r := range []wire.InjectReason{wire.InjectReasonNone, wire.InjectReasonNotReady, wire.InjectReasonBlocked, wire.InjectReasonComposer,
			wire.InjectReasonUntested, wire.InjectReasonText, wire.InjectReasonNotSubmitted, wire.InjectReasonDied} {
			for _, w := range []wire.InjectWritten{nothing, partial, whole, unknown} {
				for _, keys := range []int{-1, 0, 1, wire.MaxInjectKeys, wire.MaxInjectKeys + 1} {
					answer := sendAnswerKeys(o, r, w, keys)
					resp, _ := answer("", "")
					name := fmt.Sprintf("%s %q %s with %d keys", o, r, w, keys)
					reading := sendReading{resultUncertain, sendUnproven}
					carried := resp.Inject.Validate() == nil
					if carried {
						row, ok := want[words{o, r, w}]
						reading = row[0]
						if keys > 0 {
							reading = row[1]
						}
						if !ok || reading == none {
							t.Fatalf("%s: the wire carries it and the table does not have it", name)
						}
					}
					if result, reason := sendResult(resp, nil); result != reading.result || reason != reading.reason {
						t.Errorf("%s: read as %s %q, want %s %q", name, result, reason, reading.result, reading.reason)
					}
					if !carried {
						continue
					}
					// The receipt. Six sends a minute, and each names the
					// uncertain one before it, if any.
					if valid > 0 && valid%maxSendsPerMinute == 0 {
						clock.Advance(time.Minute)
					}
					valid++
					id := "k" + strconv.Itoa(valid)
					f.holder.set(true, answer)
					f.want(id, uncertain, reading.result, reading.reason)
					if c := f.command(id); string(c.State) != reading.result || c.Reason != reading.reason {
						t.Errorf("%s: journal %+v", name, c)
					}
					if uncertain = ""; reading.result == resultUncertain {
						uncertain = id
					}
				}
			}
		}
	}
	// Eleven results of the wire, three of which take no keys.
	if want := 8*3 + 3; valid != want || len(f.holder.calls()) != want {
		t.Fatalf("%d results of the wire and %d holder requests, want %d", valid, len(f.holder.calls()), want)
	}
}

// TestSendEarlierRemovedReceipt holds that a done and a not-done with the
// reason earlier-removed are the same receipt from the send, its repeat and a
// lookup, before and after a restart; that the uncertain send before each of
// them stays uncertain with its own reason; and that a done without a reason
// keeps the receipt it had.
func TestSendEarlierRemovedReceipt(t *testing.T) {
	f := newSendFixture(t)
	f.openWindow(deskcontrol.OpSend)
	left := sendAnswer(wire.InjectOutcomeUncertain, wire.InjectReasonNotSubmitted, wire.InjectWrittenPartial)
	sends := []struct {
		id, uncertain  string
		answer         func(string, string) (wire.Response, error)
		result, reason string
	}{
		{"plain", "", injectSubmitted, resultDone, ""},
		{"left1", "", left, resultUncertain, "not-submitted"},
		{"dialog", "left1", sendAnswerKeys(wire.InjectOutcomeNotNow, wire.InjectReasonBlocked, wire.InjectWrittenNothing, 2), resultNotDone, clientapi.SendEarlierRemoved},
		{"left2", "", left, resultUncertain, "not-submitted"},
		{"after", "left2", sendAnswerKeys(wire.InjectOutcomeSubmitted, wire.InjectReasonNone, wire.InjectWrittenWhole, 3), resultDone, clientapi.SendEarlierRemoved},
	}
	params, lookups, first := map[string]string{}, map[string]string{}, map[string][]byte{}
	for _, s := range sends {
		f.holder.set(true, s.answer)
		params[s.id] = f.params(s.id, s.uncertain, "hello")
		q, err := json.Marshal(clientapi.ReceiptLookup{Op: clientapi.OpLeadSend, Command: clientapi.LeadSend{Version: 1, CommandID: s.id,
			Launch: f.launch, WindowEpoch: f.epoch, UncertainID: s.uncertain, Text: "hello"}.Command()})
		if err != nil {
			t.Fatal(err)
		}
		lookups[s.id] = string(q)
		r := f.ask(clientapi.OpLeadSend, params[s.id])
		if !r.OK {
			t.Fatalf("lead.send %s = %+v", s.id, r.Error)
		}
		first[s.id] = r.Result
	}
	if member := []byte(`"receipt":{"result":"done","launch":"` + f.launch + `"}`); !bytes.Contains(first["plain"], member) {
		t.Fatalf("a done without a reason is %s, want %s in it", first["plain"], member)
	}
	written := f.commands()

	check := func(when string) {
		t.Helper()
		for _, s := range sends {
			want := clientapi.LeadReceipt{Result: s.result, Reason: s.reason, Launch: f.launch}
			for op, ask := range map[string]string{clientapi.OpLeadSend: params[s.id], clientapi.OpReceiptLookup: lookups[s.id]} {
				r := f.ask(op, ask)
				if got, err := clientapi.DecodeDeskReceipt(r.Result, s.id); !r.OK || err != nil || got != want || !bytes.Equal(r.Result, first[s.id]) {
					t.Errorf("%s, %s of %s = %s %+v, %v, want %s", when, op, s.id, r.Result, r.Error, err, first[s.id])
				}
			}
			if c := f.command(s.id); c.State != controljournal.State(s.result) || c.Reason != s.reason {
				t.Errorf("%s, journal of %s: %+v", when, s.id, c)
			}
		}
		if n, w := len(f.holder.calls()), f.commands(); n != len(sends) || w != written {
			t.Errorf("%s: %d holder requests and %d command records, want %d and %d", when, n, w, len(sends), written)
		}
	}
	check("before the restart")
	f.restart()
	check("after the restart")
}
