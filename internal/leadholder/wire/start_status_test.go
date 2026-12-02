package wire_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// startAnswer encodes an ok status answer whose start member is st.
func startAnswer(t *testing.T, st *wire.StartStatus) []byte {
	t.Helper()
	s := sampleStatus
	s.Start = st
	b, err := wire.EncodeResponse(wire.Response{OK: true, Status: &s})
	if err != nil {
		t.Fatalf("encode %+v: %v", st, err)
	}
	return b
}

// startFixture reads a one-line fixture of the daemon's tests' folder.
func startFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "prestart", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// withStart is the scratch holder's answer with a raw start member put last
// in its status.
func withStart(t *testing.T, member string) []byte {
	t.Helper()
	b := startFixture(t, "status-v1")
	if !bytes.HasSuffix(b, []byte("}}")) {
		t.Fatalf("status-v1.json ends otherwise: %s", b[len(b)-10:])
	}
	return append(bytes.Clone(b[:len(b)-2]), []byte(`,"start":`+member+`}}`)...)
}

func mustRefuse(t *testing.T, what string, payload []byte, leak ...string) {
	t.Helper()
	_, err := wire.DecodeResponse(payload)
	if !errors.Is(err, wire.ErrInvalid) {
		t.Errorf("%s: decode err = %v, want ErrInvalid", what, err)
		return
	}
	for _, l := range leak {
		if l != "" && strings.Contains(err.Error(), l) {
			t.Errorf("%s: the refusal holds the value that was sent: %v", what, err)
		}
	}
}

func TestStartStatus(t *testing.T) {
	t.Run("RoundTrip", func(t *testing.T) {
		phases, reasons := wire.StartPhases(), wire.StartReasons()
		wantPhases := []wire.StartPhase{"waiting", "preparing", "launched", "reported", "judged", "released", "refused"}
		wantReasons := []wire.StartReason{
			"workload-silent", "starter-refused", "plan-mismatch", "spec-refused", "gate-silent", "gate-noise",
			"gate-unclosed", "report-timeout", "inside-failed", "outside-failed", "not-qualified", "daemon-silent", "no-release",
		}
		if len(phases) != 7 || len(reasons) != 13 {
			t.Fatalf("%d phases, %d reasons", len(phases), len(reasons))
		}
		for i, p := range wantPhases {
			if phases[i] != p {
				t.Errorf("phase %d is %q, want %q", i, phases[i], p)
			}
		}
		for i, r := range wantReasons {
			if reasons[i] != r {
				t.Errorf("reason %d is %q, want %q", i, reasons[i], r)
			}
		}
		// A fresh slice on every call.
		phases[0], reasons[0] = "changed", "changed"
		if wire.StartPhases()[0] != wire.StartWaiting || wire.StartReasons()[0] != wire.StartWorkloadSilent {
			t.Error("a change to a returned slice reached the next call")
		}
		cases := []wire.StartStatus{}
		for _, p := range wantPhases[:6] {
			cases = append(cases, wire.StartStatus{Phase: p})
		}
		for _, r := range wantReasons {
			cases = append(cases, wire.StartStatus{Phase: wire.StartRefused, Reason: r})
		}
		for _, st := range cases {
			p := startAnswer(t, &st)
			if !bytes.HasSuffix(p, []byte(`}}}`)) || !strings.Contains(string(p), `"facts":{"stream_ended":"no","tui_exited":"unknown","tree_gone":"yes"},"start":{`) {
				t.Errorf("start is not the last member of status: %s", p)
			}
			got, err := wire.DecodeResponse(p)
			if err != nil || got.Status == nil || got.Status.Start == nil || *got.Status.Start != st {
				t.Fatalf("decode %s: %+v, %v", p, got, err)
			}
			again, err := wire.EncodeResponse(got)
			if err != nil || !bytes.Equal(again, p) {
				t.Errorf("not stable: %s then %s (%v)", p, again, err)
			}
		}
		for name, member := range map[string]string{
			"status-start-v1":         `{"phase":"judged"}`,
			"status-start-refused-v1": `{"phase":"refused","reason":"gate-silent"}`,
		} {
			b := startFixture(t, name)
			if bytes.ContainsAny(b, "\r\n") || !bytes.HasSuffix(b, []byte(`,"start":`+member+`}}`)) {
				t.Errorf("%s.json is not one line ending with its start member", name)
			}
			got, err := wire.DecodeResponse(b)
			if err != nil || got.Status == nil || got.Status.Start == nil {
				t.Fatalf("%s: %+v, %v", name, got, err)
			}
			again, err := wire.EncodeResponse(got)
			if err != nil || !bytes.Equal(again, b) {
				t.Errorf("%s does not encode to its own bytes: %s (%v)", name, again, err)
			}
		}
	})

	t.Run("UnknownPhaseRefused", func(t *testing.T) {
		for _, c := range []struct{ name, member, leak string }{
			{"running", `{"phase":"running"}`, "running"},
			{"empty", `{"phase":""}`, ""},
			{"capital", `{"phase":"Judged"}`, "Judged"},
			{"missing", `{"reason":"gate-silent"}`, ""},
			{"null phase", `{"phase":null}`, ""},
			{"null start", `null`, ""},
			{"empty object", `{}`, ""},
			{"unknown member", `{"phase":"judged","extra":1}`, ""},
			{"start on a refusal", `{"phase":"judged"}`, ""},
		} {
			if c.name == "start on a refusal" {
				// A refusal never carries a status, so never a start.
				mustRefuse(t, c.name, bytes.Replace(withStart(t, c.member), []byte(`{"ok":true,`), []byte(`{"ok":false,"code":"wrong-epoch",`), 1))
				continue
			}
			mustRefuse(t, c.name, withStart(t, c.member), c.leak)
		}
		for _, ph := range []wire.StartPhase{"running", "", "Judged", "refused "} {
			s := sampleStatus
			s.Start = &wire.StartStatus{Phase: ph}
			_, err := wire.EncodeResponse(wire.Response{OK: true, Status: &s})
			if !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("phase %q: encode err = %v", ph, err)
			} else if ph != "" && strings.Contains(err.Error(), string(ph)) {
				t.Errorf("phase %q: the refusal holds the value", ph)
			}
			if err := (wire.StartStatus{Phase: ph}).Validate(); !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("phase %q: Validate err = %v", ph, err)
			}
		}
	})

	t.Run("UnknownReasonRefused", func(t *testing.T) {
		for _, c := range []struct{ name, member, leak string }{
			{"unknown", `{"phase":"refused","reason":"because"}`, "because"},
			{"a daemon code", `{"phase":"refused","reason":"holder-refused"}`, "holder-refused"},
			{"empty", `{"phase":"refused","reason":""}`, ""},
			{"null", `{"phase":"refused","reason":null}`, ""},
			{"capital", `{"phase":"refused","reason":"Gate-silent"}`, "Gate-silent"},
		} {
			mustRefuse(t, c.name, withStart(t, c.member), c.leak)
		}
		for _, r := range []wire.StartReason{"because", "holder-refused", "Gate-silent"} {
			s := sampleStatus
			s.Start = &wire.StartStatus{Phase: wire.StartRefused, Reason: r}
			_, err := wire.EncodeResponse(wire.Response{OK: true, Status: &s})
			if !errors.Is(err, wire.ErrInvalid) {
				t.Errorf("reason %q: encode err = %v", r, err)
			} else if strings.Contains(err.Error(), string(r)) {
				t.Errorf("reason %q: the refusal holds the value", r)
			}
		}
	})

	t.Run("ReasonOnlyWithRefused", func(t *testing.T) {
		for _, ph := range wire.StartPhases() {
			if ph == wire.StartRefused {
				continue
			}
			for _, r := range []wire.StartReason{wire.StartGateSilent, "because"} {
				s := sampleStatus
				s.Start = &wire.StartStatus{Phase: ph, Reason: r}
				if _, err := wire.EncodeResponse(wire.Response{OK: true, Status: &s}); !errors.Is(err, wire.ErrInvalid) {
					t.Errorf("%s with %q: encode err = %v", ph, r, err)
				}
				mustRefuse(t, string(ph)+" with "+string(r), withStart(t, `{"phase":"`+string(ph)+`","reason":"`+string(r)+`"}`))
			}
			for _, null := range []string{`null`, `""`} {
				mustRefuse(t, string(ph)+" with reason "+null, withStart(t, `{"phase":"`+string(ph)+`","reason":`+null+`}`))
			}
		}
		s := sampleStatus
		s.Start = &wire.StartStatus{Phase: wire.StartRefused}
		if _, err := wire.EncodeResponse(wire.Response{OK: true, Status: &s}); !errors.Is(err, wire.ErrInvalid) {
			t.Errorf("refused with no reason: encode err = %v", err)
		}
		mustRefuse(t, "refused with no reason", withStart(t, `{"phase":"refused"}`))
	})

	t.Run("AbsentOnAScratchHolder", func(t *testing.T) {
		if p := startAnswer(t, nil); bytes.Contains(p, []byte(`"start"`)) {
			t.Errorf("a status with no start has the member: %s", p)
		}
		b := startFixture(t, "status-v1")
		got, err := wire.DecodeResponse(b)
		if err != nil || got.Status == nil || got.Status.Start != nil {
			t.Fatalf("status-v1.json: %+v, %v", got, err)
		}
		again, err := wire.EncodeResponse(got)
		if err != nil || !bytes.Equal(again, b) {
			t.Errorf("status-v1.json does not encode to its own bytes: %s (%v)", again, err)
		}
	})

	t.Run("JudgedIsNotReleased", func(t *testing.T) {
		for _, ph := range wire.StartPhases() {
			if got := (wire.StartStatus{Phase: ph}).Released(); got != (ph == wire.StartReleased) {
				t.Errorf("Released() of %s is %v", ph, got)
			}
		}
		j := startAnswer(t, &wire.StartStatus{Phase: wire.StartJudged})
		r := startAnswer(t, &wire.StartStatus{Phase: wire.StartReleased})
		if bytes.Equal(j, r) {
			t.Fatal("a judged answer and a released answer are the same bytes")
		}
		for want, p := range map[wire.StartPhase][]byte{wire.StartJudged: j, wire.StartReleased: r} {
			got, err := wire.DecodeResponse(p)
			if err != nil || got.Status.Start.Phase != want {
				t.Errorf("%s: %+v, %v", want, got, err)
			}
		}
		if !wire.StartStepAllowed(wire.StartJudged, wire.StartReleased) || wire.StartStepAllowed(wire.StartReported, wire.StartReleased) {
			t.Error("judged to released is the step, reported to released is a skip")
		}
	})

	t.Run("RefusedMayFollowJudged", func(t *testing.T) {
		order := []wire.StartPhase{"waiting", "preparing", "launched", "reported", "judged", "released", "refused"}
		// The table written out: the ten steps there are, and nothing else.
		want := map[[2]wire.StartPhase]bool{
			{"waiting", "preparing"}: true, {"preparing", "launched"}: true, {"launched", "reported"}: true,
			{"reported", "judged"}: true, {"judged", "released"}: true,
			{"waiting", "refused"}: true, {"preparing", "refused"}: true, {"launched", "refused"}: true,
			{"reported", "refused"}: true, {"judged", "refused"}: true,
		}
		if len(want) != 10 {
			t.Fatalf("the table has %d steps", len(want))
		}
		for _, from := range order {
			for _, to := range order {
				if got := wire.StartStepAllowed(from, to); got != want[[2]wire.StartPhase{from, to}] {
					t.Errorf("%s to %s: %v, want %v", from, to, got, !got)
				}
			}
		}
		for _, p := range []wire.StartPhase{"", "running", "Judged"} {
			for _, q := range order {
				if wire.StartStepAllowed(p, q) || wire.StartStepAllowed(q, p) {
					t.Errorf("a step with the unknown phase %q is allowed (with %s)", p, q)
				}
			}
			if wire.StartStepAllowed(p, p) {
				t.Errorf("a step from %q to itself is allowed", p)
			}
		}
	})
}
