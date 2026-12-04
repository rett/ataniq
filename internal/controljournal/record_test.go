package controljournal

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// documentedKeys is the format's key list of each kind, written out here
// separately from the code: a change to the format changes this table.
var documentedKeys = map[Kind][]string{
	KindHeader:    {"format", "journal_id"},
	KindRun:       {"run_id"},
	KindRequested: {"desk_seq", "issuer", "client_id", "conn_hash", "request_id", "window_epoch", "targets", "ops", "reason", "short_code_digest", "nonce_digest", "card_digest", "idle_limit_ns", "absolute_limit_ns", "request_ttl_ns"},
	KindOpened:    decisionKeys, KindDenied: decisionKeys, KindRenewed: append(slices.Clone(decisionKeys), "reason"),
	KindLocked: closeKeys, KindClosed: closeKeys,
	KindBreakGlass: {"issuer", "client_id", "conn_hash", "window_epoch", "targets", "ops"},
	KindAdmitted: {"command_id", "admission_id", "desk_seq", "issuer", "client_id", "conn_hash", "window_epoch",
		"target", "launch_id", "op", "payload_digest", "expected_turn", "bound_session"},
	KindOutcome: {"issuer", "client_id", "command_id", "outcome", "reason", "launch_id"},
}

var decisionKeys = []string{"desk_seq", "issuer", "client_id", "conn_hash", "request_id", "window_epoch", "decision_digest", "assertion_digest", "seat_key_id"}
var closeKeys = []string{"desk_seq", "issuer", "client_id", "conn_hash", "request_id", "window_epoch", "reason", "actor"}
var deskKeys = []string{"desk_seq", "issuer", "client_id", "conn_hash", "request_id", "window_epoch", "target", "launch_id", "reason"}

func keysOf(t *testing.T, line string) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatal(err)
	}
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func init() {
	n4("CodecRoundTrip", func(t *testing.T) {
		for _, k := range allKinds() {
			r := sample(k, 4)
			line := mustEncode(t, r)
			if !strings.HasSuffix(line, "\n") || strings.Count(line, "\n") != 1 {
				t.Fatalf("%s: not one line: %q", k, line)
			}
			got, err := Decode([]byte(line))
			if err != nil {
				t.Fatalf("%s: %v", k, err)
			}
			if !reflect.DeepEqual(got, r) {
				t.Fatalf("%s: round trip\n got %+v\nwant %+v", k, got, r)
			}
			if again := mustEncode(t, got); again != line {
				t.Fatalf("%s: re-encoding differs", k)
			}
		}
		// The key order is the format's, with the line's own three first.
		line := mustEncode(t, sample(KindAdmitted, 2))
		want := `{"n":2,"kind":"admitted","at":"2026-11-30T01:02:03.456789012Z","desk_seq":7,"command_id":"cmd-1","admission_id":"` +
			hex32a + `","issuer":"instance","client_id":"desk:owner","conn_hash":"` + hex64a +
			`","window_epoch":3,"target":"lead-a","launch_id":"L1","op":"send","payload_digest":"` + hex64b +
			`","expected_turn":"12+","bound_session":"S1"}` + "\n"
		if line != want {
			t.Fatalf("admitted line\n got %s\nwant %s", line, want)
		}
	})

	n4("NoTextInRecords", func(t *testing.T) {
		// The key set of every kind is the documented one, and holds no word
		// that could carry text.
		forbidden := []string{"code", "short_code", "nonce", "text", "instruction", "input", "secret", "payload", "message"}
		for _, k := range allKinds() {
			want, ok := documentedKeys[k]
			if !ok {
				want = deskKeys
			}
			want = append([]string{"n", "kind", "at"}, want...)
			slices.Sort(want)
			got := keysOf(t, mustEncode(t, sample(k, 1)))
			if !slices.Equal(got, want) {
				t.Fatalf("%s: keys %v, want %v", k, got, want)
			}
			for _, key := range got {
				if slices.Contains(forbidden, key) {
					t.Fatalf("%s: forbidden key %q", k, key)
				}
			}
		}
		// Every string field refuses every value that could hold text.
		bad := []string{
			"a b", " ", "a\nb", "a\tb", "a\rb", `a"b`, `a\b`, "a\x00b", "caf\xc3\xa9", "a\x7fb", "a\xffb",
			strings.Repeat("a", 300),
		}
		badHex := []string{strings.Repeat("0", 31), strings.Repeat("0", 33), strings.Repeat("0", 63), strings.Repeat("0", 65)}
		isHex := map[string]bool{"journal_id": true, "run_id": true, "admission_id": true, "conn_hash": true, "payload_digest": true}
		setters := map[string]func(*Record, string){
			"format":         func(r *Record, v string) { r.Format = v },
			"journal_id":     func(r *Record, v string) { r.JournalID = v },
			"run_id":         func(r *Record, v string) { r.RunID = v },
			"command_id":     func(r *Record, v string) { r.CommandID = v },
			"admission_id":   func(r *Record, v string) { r.AdmissionID = v },
			"issuer":         func(r *Record, v string) { r.Issuer = v },
			"client_id":      func(r *Record, v string) { r.ClientID = v },
			"conn_hash":      func(r *Record, v string) { r.ConnHash = v },
			"request_id":     func(r *Record, v string) { r.RequestID = v },
			"target":         func(r *Record, v string) { r.Target = v },
			"launch_id":      func(r *Record, v string) { r.LaunchID = v },
			"op":             func(r *Record, v string) { r.Op = Op(v) },
			"payload_digest": func(r *Record, v string) { r.PayloadDigest = v },
			"expected_turn":  func(r *Record, v string) { r.ExpectedTurn = v },
			"bound_session":  func(r *Record, v string) { r.BoundSession = v },
			"outcome":        func(r *Record, v string) { r.Result = Result(v) },
			"reason":         func(r *Record, v string) { r.Reason = v },
		}
		checked := 0
		for _, k := range allKinds() {
			for _, key := range keysOf(t, mustEncode(t, sample(k, 1))) {
				set, ok := setters[key]
				if !ok {
					continue
				}
				values := bad
				if isHex[key] {
					values = append(slices.Clone(bad), badHex...)
				}
				for _, v := range values {
					r := sample(k, 1)
					set(&r, v)
					if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
						t.Fatalf("%s.%s = %q was not refused: %v", k, key, v, err)
					}
					checked++
				}
			}
		}
		if checked < 500 {
			t.Fatalf("only %d cases ran", checked)
		}
		// The two lists of a break-glass record hold the same kind of value.
		for _, v := range bad {
			r := sample(KindBreakGlass, 1)
			r.Targets = []TargetLaunch{{v, "L1"}}
			if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
				t.Fatalf("target %q: %v", v, err)
			}
			r = sample(KindBreakGlass, 1)
			r.Targets = []TargetLaunch{{"lead-a", v}}
			if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
				t.Fatalf("target launch %q: %v", v, err)
			}
			r = sample(KindBreakGlass, 1)
			r.Ops = []Op{Op(v)}
			if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
				t.Fatalf("op %q: %v", v, err)
			}
		}
	})

	n4("FieldRules", func(t *testing.T) {
		ok := func(name string, r Record) {
			t.Helper()
			if _, err := Encode(r); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		no := func(name string, r Record, want string) {
			t.Helper()
			_, err := Encode(r)
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
				t.Fatalf("%s: %v, want %q", name, err, want)
			}
		}
		// An identifier is 1 to 256 printable bytes; the longest is allowed.
		r := sample(KindWithdrawn, 1)
		r.RequestID = strings.Repeat("~", 256)
		ok("256-byte ID", r)
		r.RequestID = strings.Repeat("~", 257)
		no("257-byte ID", r, "request_id")
		// A reason is [a-z0-9-], 1 to 64 bytes, and the old epoch of a renewal.
		r = sample(KindRenewed, 1)
		r.WindowEpoch = 18
		r.Reason = "17"
		ok("decimal epoch reason", r)
		r = sample(KindWithdrawn, 1)
		r.Reason = strings.Repeat("a", 64)
		ok("64-byte reason", r)
		r.Reason = strings.Repeat("a", 65)
		no("65-byte reason", r, "reason")
		for _, bad := range []string{"Idle", "a_b", "a.b", "a b"} {
			r.Reason = bad
			no("reason "+bad, r, "reason")
		}
		// Hex is exact length and lower case.
		r = sample(KindRequested, 1)
		r.ConnHash = strings.ToUpper(hex64a)
		no("upper-case hash", r, "conn_hash")
		r.ConnHash = hex64a[:63]
		no("short hash", r, "conn_hash")
		// A desk event needs its counter; zero is absent.
		r = sample(KindDenied, 1)
		r.DeskSeq = 0
		no("no desk_seq", r, "missing field: desk_seq")
		// The principal is both or neither.
		r = sample(KindVoid, 1)
		r.Issuer, r.ClientID = "", ""
		ok("void for an unknown request", r)
		r.Issuer = "instance"
		no("half a principal", r, "issuer and client_id")
		// A desk event holds nothing of another kind.
		r = sample(KindClosed, 1)
		r.CommandID = "cmd-1"
		no("command on an event", r, "not allowed: command_id")
		r = sample(KindBrake, 1)
		r.Ops = []Op{OpStop}
		no("ops on an event", r, "not allowed: ops")
		// Break-glass has no desk counter and holds a bounded target list.
		r = sample(KindBreakGlass, 1)
		r.DeskSeq = 1
		no("desk_seq on break-glass", r, "not allowed: desk_seq")
		r = sample(KindBreakGlass, 1)
		r.Targets = []TargetLaunch{{"a", "L"}, {"a", "L2"}}
		no("target twice", r, "named twice")
		r = sample(KindBreakGlass, 1)
		r.Ops = []Op{OpStop, OpStop}
		no("op twice", r, "distinct")
		r = sample(KindBreakGlass, 1)
		r.Ops = []Op{OpStop, OpStart}
		no("start on break-glass", r, "start is never accepted")
		r = sample(KindBreakGlass, 1)
		r.Ops = nil
		no("no ops", r, "missing field: ops")
		// The header and run records.
		r = sample(KindHeader, 1)
		r.Format = "other/1"
		no("format", r, "format")
		// Line number and time.
		r = sample(KindRun, 0)
		no("n 0", r, "n must be")
		r = sample(KindRun, 1)
		r.At = r.At.AddDate(9000, 0, 0)
		no("at out of range", r, "at is out of range")
		r.At = testAt
		ok("at", r)
		// An unknown kind.
		r = sample(KindRun, 1)
		r.Kind = "mystery"
		no("kind", r, "unknown kind")
	})

	n4("AdmittedFieldRules", func(t *testing.T) {
		no := func(name string, mod func(*Record)) {
			t.Helper()
			r := sample(KindAdmitted, 1)
			mod(&r)
			if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
				t.Fatalf("%s: not refused: %v", name, err)
			}
		}
		no("no admission_id", func(r *Record) { r.AdmissionID = "" })
		no("upper-case admission_id", func(r *Record) { r.AdmissionID = strings.ToUpper(hex32a) })
		no("31-digit admission_id", func(r *Record) { r.AdmissionID = hex32a[:31] })
		no("no desk_seq", func(r *Record) { r.DeskSeq = 0 })
		no("window_epoch 0", func(r *Record) { r.WindowEpoch = 0 })
		no("no command_id", func(r *Record) { r.CommandID = "" })
		no("no conn_hash", func(r *Record) { r.ConnHash = "" })
		no("no target", func(r *Record) { r.Target = "" })
		no("no op", func(r *Record) { r.Op = "" })
		no("unknown op", func(r *Record) { r.Op = "kill" })
		no("no payload_digest", func(r *Record) { r.PayloadDigest = "" })
		no("no principal", func(r *Record) { r.Issuer, r.ClientID = "", "" })
		// The launch is empty only for a start of a target never launched.
		for _, op := range []Op{OpStop, OpSend, OpInterrupt} {
			no("empty launch for "+string(op), func(r *Record) { r.Op, r.LaunchID = op, "" })
		}
		r := sample(KindAdmitted, 1)
		r.Op, r.LaunchID, r.ExpectedTurn, r.BoundSession = OpStart, "", "", ""
		if _, err := Encode(r); err != nil {
			t.Fatalf("start without a launch: %v", err)
		}
		// The turn token: the canonical decimal, then "+" when a turn runs.
		for _, tok := range []string{"+", "01", "1++", "-1", "1+1", "0x1", "1.0", " 1", "", "18446744073709551616", "00", "+1"} {
			if tok == "" {
				continue // absent
			}
			no("turn "+tok, func(r *Record) { r.ExpectedTurn = tok })
		}
		for _, tok := range []string{"0", "0+", "12", "12+", "18446744073709551615+"} {
			r := sample(KindAdmitted, 1)
			r.ExpectedTurn = tok
			if _, err := Encode(r); err != nil {
				t.Fatalf("turn %s: %v", tok, err)
			}
		}
		if TurnToken(12, false) != "12" || TurnToken(12, true) != "12+" || TurnToken(0, true) != "0+" {
			t.Fatal("TurnToken")
		}
	})

	n4("CodecStrictDecode", func(t *testing.T) {
		const bs = "\x5c" // a backslash, spelled so that a tool cannot read an escape in the source
		run := mustEncode(t, sample(KindRun, 2))
		req := mustEncode(t, sample(KindWithdrawn, 3))
		hdr := mustEncode(t, sample(KindHeader, 1))
		cases := []struct {
			name string
			line string
			want string
		}{
			{"unknown key", replaceOnce(t, run, `"run_id"`, `"extra":"x","run_id"`), "unknown field"},
			{"unknown key at the end", replaceOnce(t, run, "}\n", `,"extra":1}`+"\n"), "unknown field"},
			{"unknown kind", replaceOnce(t, run, `"run"`, `"mystery"`), "unknown kind"},
			{"field not allowed for the kind", replaceOnce(t, run, `"run_id"`, `"desk_seq":1,"run_id"`), "not allowed: desk_seq"},
			{"command on an event", replaceOnce(t, req, `"issuer"`, `"command_id":"c","issuer"`), "not allowed: command_id"},
			{"missing required field", replaceOnce(t, hdr, `,"journal_id":"`+hex32a+`"`, ""), "missing field: journal_id"},
			{"missing desk_seq", replaceOnce(t, req, `"desk_seq":5,`, ""), "missing field: desk_seq"},
			{"value out of its rule", replaceOnce(t, run, hex32b, strings.ToUpper(hex32b)), "run_id"},
			{"space in a value", replaceOnce(t, req, `"req-1"`, `"req 1"`), "request_id"},
			{"escaped letter", replaceOnce(t, req, `"req-1"`, `"req`+bs+`u002d1"`), "canonical"},
			{"other spacing", replaceOnce(t, run, `"n":2,`, `"n": 2,`), "canonical"},
			{"other order", replaceOnce(t, run, `"n":2,"kind":"run"`, `"kind":"run","n":2`), "canonical"},
			{"duplicate key", replaceOnce(t, run, `"run_id":"`+hex32b+`"`, `"run_id":"`+hex32a+`","run_id":"`+hex32b+`"`), "canonical"},
			{"trailing bytes", strings.TrimSuffix(run, "\n") + "x\n", "canonical"},
			{"a second object", strings.TrimSuffix(run, "\n") + "{}\n", "canonical"},
			{"two lines", run + run, "canonical"},
			{"no newline", strings.TrimSuffix(run, "\n"), "newline"},
			{"empty line", "\n", "EOF"},
			{"empty", "", "newline"},
			{"upper-case Z", replaceOnce(t, run, `789012Z`, `789012z`), "at"},
			{"offset instead of Z", replaceOnce(t, run, `789012Z`, `789012+00:00`), "at"},
			{"fewer fraction digits", replaceOnce(t, run, `.456789012Z`, `.456Z`), "at"},
			{"n as a float", replaceOnce(t, run, `"n":2`, `"n":2.0`), "number"},
			{"n zero", replaceOnce(t, run, `"n":2`, `"n":0`), "n must be"},
			{"null value", replaceOnce(t, run, `"run_id":"`+hex32b+`"`, `"run_id":null`), "missing field"},
			{"not an object", `[]` + "\n", "cannot unmarshal"},
			{"explicit zero", replaceOnce(t, req, `"window_epoch":3`, `"window_epoch":0`), "canonical"},
			{"explicit empty string", replaceOnce(t, req, `"reason":"console"`, `"reason":"","target":"x"`), "canonical"},
		}
		for _, c := range cases {
			_, err := Decode([]byte(c.line))
			if !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v, want a corrupt line mentioning %q", c.name, err, c.want)
			}
		}
		for _, line := range []string{run, req, hdr} {
			if _, err := Decode([]byte(line)); err != nil {
				t.Errorf("good line refused: %v", err)
			}
		}
	})
}
