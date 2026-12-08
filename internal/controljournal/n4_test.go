package controljournal

import (
	"strings"
	"testing"
	"time"
)

// The cases of TestN4 are registered by the files of the package, so that a
// slice of the work brings its own cases and the one test name stays.
type n4Case struct {
	name string
	run  func(*testing.T)
}

var n4Cases []n4Case

func n4(name string, run func(*testing.T)) { n4Cases = append(n4Cases, n4Case{name, run}) }

func TestN4(t *testing.T) {
	for _, c := range n4Cases {
		t.Run(c.name, c.run)
	}
}

var testAt = time.Date(2026, 11, 30, 1, 2, 3, 456789012, time.UTC)

const (
	hex32a = "0123456789abcdef0123456789abcdef"
	hex32b = "fedcba9876543210fedcba9876543210"
	hex64a = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	hex64b = "ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100"
)

// sample returns a record of the kind with every field the kind allows set to
// a valid value, at line n.
func sample(kind Kind, n uint64) Record {
	r := Record{N: n, Kind: kind, At: testAt}
	switch kind {
	case KindHeader:
		r.Format, r.JournalID = Format, hex32a
	case KindRun:
		r.RunID = hex32b
	case KindBreakGlass:
		r.Issuer, r.ClientID, r.ConnHash, r.WindowEpoch = "instance", "desk:owner", hex64a, 3
		r.Targets = []TargetLaunch{{"lead-a", "L1"}, {"lead-b", ""}}
		r.Ops = []Op{OpStop, OpSend, OpInterrupt}
	case KindAdmitted:
		r.CommandID, r.AdmissionID, r.DeskSeq = "cmd-1", hex32a, 7
		r.Issuer, r.ClientID, r.ConnHash, r.WindowEpoch = "instance", "desk:owner", hex64a, 3
		r.Target, r.LaunchID, r.Op, r.PayloadDigest = "lead-a", "L1", OpSend, hex64b
		r.ExpectedTurn, r.BoundSession = "12+", "S1"
	case KindOutcome:
		r.Issuer, r.ClientID = "instance", "desk:owner"
		r.CommandID, r.Result, r.Reason, r.LaunchID = "cmd-1", ResultDone, "ok", "L2"
	default: // a desk event
		r.DeskSeq = 5
		r.Issuer, r.ClientID, r.ConnHash, r.RequestID = "instance", "desk:owner", hex64a, "req-1"
		r.WindowEpoch, r.Target, r.LaunchID, r.Reason = 3, "lead-a", "L1", "console"
	}
	switch kind {
	case KindRequested:
		r.RequestID = hex32a
		r.Target, r.LaunchID, r.Reason = "", "", "renew"
		r.Targets, r.Ops = []TargetLaunch{{"lead-a", "L1"}}, []Op{OpStop, OpStart}
		r.ShortCodeDigest, r.NonceDigest, r.CardDigest = hex64a, hex64b, hex64b
		r.IdleLimit, r.AbsoluteLimit, r.RequestTTL = time.Minute, time.Hour, time.Minute
	case KindOpened, KindRenewed, KindDenied:
		r.RequestID = hex32a
		r.Target, r.LaunchID, r.Reason = "", "", ""
		if kind == KindRenewed {
			r.Reason = "2"
		}
		r.DecisionDigest, r.AssertionDigest, r.SeatKeyID = hex64a, hex64b, hex32a[:16]
	case KindLocked, KindClosed:
		r.RequestID = hex32a
		r.Target, r.LaunchID, r.Actor = "", "", "console"
		if kind == KindLocked {
			r.Reason = "lock"
		}
	}
	return r
}

func allKinds() []Kind {
	return append(append([]Kind{KindHeader, KindRun}, DeskKinds()...), KindBreakGlass, KindAdmitted, KindOutcome)
}

func mustEncode(t *testing.T, r Record) string {
	t.Helper()
	b, err := Encode(r)
	if err != nil {
		t.Fatalf("Encode %s: %v", r.Kind, err)
	}
	return string(b)
}

func replaceOnce(t *testing.T, s, old, new string) string {
	t.Helper()
	if strings.Count(s, old) != 1 {
		t.Fatalf("%q does not occur once in %q", old, s)
	}
	return strings.Replace(s, old, new, 1)
}

func TestSeatActRecord(t *testing.T) {
	r := Record{N: 3, At: testAt, Kind: KindSeatAct, Issuer: "desk", ClientID: "desk:owner", Reason: "close", WindowEpoch: 4, SeatKeyID: hex32a[:16]}
	b, err := Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(b)
	if err != nil || got.SeatKeyID != r.SeatKeyID {
		t.Fatalf("%s: %v", b, err)
	}
	r.Issuer, r.ClientID, r.WindowEpoch = "", "", 0
	r.Reason, r.RemoveKeyID = "key-remove", hex32a[16:32]
	b, err = Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	got, err = Decode(b)
	if err != nil || got.SeatKeyID != r.SeatKeyID || got.RemoveKeyID != r.RemoveKeyID {
		t.Fatalf("removal record %s: %v", b, err)
	}
	r.SeatKeyID = ""
	if _, err := Encode(r); err == nil {
		t.Fatal("accepted act without credential")
	}
}
