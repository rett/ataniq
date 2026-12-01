package launchrec_test

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
)

// leadLaunch is the lead's launch of the given epoch, superseding the
// previous epoch's, with a decision. Intents and request IDs are unique per
// epoch.
func leadLaunch(epoch uint64) launchrec.Record {
	r := fxBase()
	r.RoleEpoch = epoch
	r.LaunchIntent = fmt.Sprintf("%032x", 0xa000+epoch)
	r.RequestID = fmt.Sprintf("%032x", 0xb000+epoch)
	r.RequestDigest = fmt.Sprintf("%064x", 0xc000+epoch)
	if epoch > 1 {
		r.Supersedes = &launchrec.Supersedes{
			LaunchIntent: fmt.Sprintf("%032x", 0xa000+epoch-1), Outcome: "stopped", RoleEpoch: epoch - 1,
		}
	}
	return withUnit(r)
}

func leadChain(n int) []launchrec.Record {
	var recs []launchrec.Record
	for i := 1; i <= n; i++ {
		recs = append(recs, leadLaunch(uint64(i)))
	}
	return recs
}

// lines splits a file into its lines, each with its LF.
func lines(file []byte) [][]byte {
	var out [][]byte
	for len(file) > 0 {
		i := bytes.IndexByte(file, '\n')
		out = append(out, file[:i+1])
		file = file[i+1:]
	}
	return out
}

func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func replay(t testing.TB, file []byte) (*launchrec.Log, error) {
	t.Helper()
	return launchrec.Replay(file, fxPub(t), fxLedgerHeader(t), fxAt())
}

// wantCorrupt checks that err is a corrupt replay error whose detail names the
// record and the check.
func wantCorrupt(t testing.TB, err error, record, check string) {
	t.Helper()
	if err == nil {
		t.Fatalf("a log that fails %q at %s was accepted", check, record)
	}
	refused(t, err, launchrec.ReasonCorrupt, record, check)
	if !errors.Is(err, launchrec.ErrCorrupt) {
		t.Errorf("errors.Is does not find ErrCorrupt in %v", err)
	}
}

func wantReplays(t testing.TB, file []byte) *launchrec.Log {
	t.Helper()
	l, err := replay(t, file)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// nextLead builds and seals the next launch of the lead after the log's head.
func nextLead(t testing.TB, l *launchrec.Log, fix func(*launchrec.Record)) []byte {
	t.Helper()
	seq, chain := l.Head()
	key := fxBase().Key
	epoch, err := l.NextEpoch(key, fxLead)
	if err != nil {
		t.Fatal(err)
	}
	r := leadLaunch(epoch)
	if prev, ok := l.Latest(key, fxLead); ok {
		r.Supersedes = &launchrec.Supersedes{LaunchIntent: prev.LaunchIntent, Outcome: "stopped", RoleEpoch: prev.RoleEpoch}
	}
	r.Sequence = seq + 1
	r.PreviousHash = chain
	r.Ledger.Sequence = 6
	if fix != nil {
		fix(&r)
	}
	r = withUnit(r)
	line, err := launchrec.Seal(fxKey(t), r)
	if err != nil {
		t.Fatal(err)
	}
	return line
}

func init() {
	launchRecord("Replay/Gap", func(t *testing.T) {
		file, _ := buildLog(t, leadChain(4), nil)
		ls := lines(file)
		h, r1, r2, r3, r4 := ls[0], ls[1], ls[2], ls[3], ls[4]
		wantReplays(t, file)
		wantCorrupt(t, errOf(replay(t, join(h, r1, r3))), "record 2", "sequence")
		wantCorrupt(t, errOf(replay(t, join(h, r1, r3, r4))), "record 2", "sequence")
		wantCorrupt(t, errOf(replay(t, join(h, r1, r2, r4))), "record 3", "sequence")
		wantCorrupt(t, errOf(replay(t, join(h, r2, r3, r4))), "record 1", "sequence")
		wantCorrupt(t, errOf(replay(t, join(h, r2))), "record 1", "sequence")
		// A log cut after a whole record is a shorter log: the head file and
		// the witness catch that, not the replay.
		if l := wantReplays(t, join(h, r1, r2)); l != nil {
			if seq, _ := l.Head(); seq != 2 {
				t.Errorf("the cut log has head %d", seq)
			}
		}
	})

	launchRecord("Replay/Duplicate", func(t *testing.T) {
		file, _ := buildLog(t, leadChain(3), nil)
		ls := lines(file)
		h, r1, r2, r3 := ls[0], ls[1], ls[2], ls[3]
		wantCorrupt(t, errOf(replay(t, join(h, r1, r2, r2, r3))), "record 3", "sequence")
		wantCorrupt(t, errOf(replay(t, join(h, r1, r1))), "record 2", "sequence")
		wantCorrupt(t, errOf(replay(t, join(h, r2, r1, r3))), "record 1", "sequence")
		wantCorrupt(t, errOf(replay(t, join(h, r1, r3, r2))), "record 2", "sequence")
		wantCorrupt(t, errOf(replay(t, join(h, h, r1))), "record 1", "")
	})

	launchRecord("Replay/EpochNotRising", func(t *testing.T) {
		for _, epoch := range []uint64{2, 1} {
			recs := append(leadChain(2), leadLaunch(3))
			file, _ := buildLog(t, recs, func(i int, r *launchrec.Record) {
				if i == 2 {
					// Validly signed, chained and superseding the latest, but
					// the epoch does not rise.
					r.RoleEpoch = epoch
				}
			})
			wantCorrupt(t, errOf(replay(t, file)), "record 3", "role_epoch")
		}
		// Another role's lower epoch is fine: the coordinator counts apart.
		recs := append(leadChain(2), fxRecords()[1])
		file, _ := buildLog(t, recs, nil)
		l := wantReplays(t, file)
		if got, _ := l.NextEpoch(fxBase().Key, fxCoord); got != 2 {
			t.Errorf("the coordinator's next epoch is %d", got)
		}
		// So is the same epoch under another key.
		other := leadLaunch(1)
		other.Key.Project, other.Head.Key.Project = "other", "other"
		other.Role = "other/lead"
		other.RequestID = fxHex("3d4e5f60", 32)
		file, _ = buildLog(t, append(leadChain(2), other), nil)
		wantReplays(t, file)
	})

	launchRecord("Replay/ForeignLog", func(t *testing.T) {
		file, _ := buildLog(t, leadChain(3), func(i int, r *launchrec.Record) {
			if i == 1 {
				r.LogID = fxHex("11223344", 32)
			}
		})
		err := errOf(replay(t, file))
		wantCorrupt(t, err, "record 2", "log_id")
		if !errors.Is(err, launchrec.ErrForeignLog) {
			t.Errorf("another log's id is not ErrForeignLog: %v", err)
		}
		// Also in record 1, where the chain would otherwise be right.
		file, _ = buildLog(t, leadChain(1), func(i int, r *launchrec.Record) { r.LogID = fxHex("55667788", 32) })
		wantCorrupt(t, errOf(replay(t, file)), "record 1", "log_id")
		// A record of the right log in a log of another header's log_id.
		file, _ = buildLog(t, leadChain(2), nil)
		ls := lines(file)
		other := fxHeader(t)
		other.LogID = fxHex("99887766", 32)
		hdr, err2 := launchrec.EncodeHeader(other)
		if err2 != nil {
			t.Fatal(err2)
		}
		wantCorrupt(t, errOf(replay(t, join(hdr, ls[1], ls[2]))), "record 1", "previous_hash")
	})

	launchRecord("Replay/LedgerAhead", func(t *testing.T) {
		file, _ := buildLog(t, fxRecords(), nil)
		// The third record's ledger.sequence is 6, the checkpoint's: equal passes.
		wantReplays(t, file)
		at := fxAt()
		at.Sequence = 5
		_, err := launchrec.Replay(file, fxPub(t), fxLedgerHeader(t), at)
		wantCorrupt(t, err, "record 3", "ledger.sequence")
		file, _ = buildLog(t, fxRecords(), func(i int, r *launchrec.Record) {
			if i == 1 {
				r.Ledger.Sequence = 7
			}
		})
		wantCorrupt(t, errOf(replay(t, file)), "record 2", "ledger.sequence")
		at.Sequence = 0
		_, err = launchrec.Replay(file, fxPub(t), fxLedgerHeader(t), at)
		wantCorrupt(t, err, "record 1", "ledger.sequence")
	})

	launchRecord("Replay/LedgerFalls", func(t *testing.T) {
		file, _ := buildLog(t, fxRecords(), func(i int, r *launchrec.Record) {
			if i == 1 {
				r.Ledger.Sequence = 4
			}
		})
		wantCorrupt(t, errOf(replay(t, file)), "record 2", "ledger.sequence")
		// Equal, and rising, are fine.
		file, _ = buildLog(t, fxRecords(), func(i int, r *launchrec.Record) { r.Ledger.Sequence = uint64(i) + 4 })
		wantReplays(t, file)
		file, _ = buildLog(t, fxRecords(), func(i int, r *launchrec.Record) {
			if i == 1 {
				r.Ledger.LedgerID = fxHex("99aabbcc", 32)
			}
		})
		wantCorrupt(t, errOf(replay(t, file)), "record 2", "ledger.ledger_id")
	})

	launchRecord("Replay/ChainBroken", func(t *testing.T) {
		for name, bad := range map[string]string{
			"wrong": fxHex("abababab", 64), "header hash again": "", "zeroes": strings.Repeat("0", 64),
		} {
			file, _ := buildLog(t, leadChain(3), func(i int, r *launchrec.Record) {
				if i == 1 {
					r.PreviousHash = bad
					if bad == "" {
						hdr, err := launchrec.EncodeHeader(fxHeader(t))
						if err != nil {
							t.Fatal(err)
						}
						r.PreviousHash = launchrec.HeaderHash(hdr)
					}
				}
			})
			if name == "wrong" || name == "zeroes" || name == "header hash again" {
				wantCorrupt(t, errOf(replay(t, file)), "record 2", "previous_hash")
			}
		}
		// Record 1 must chain to the header hash.
		file, _ := buildLog(t, leadChain(2), func(i int, r *launchrec.Record) {
			if i == 0 {
				r.PreviousHash = fxHex("abababab", 64)
			}
		})
		wantCorrupt(t, errOf(replay(t, file)), "record 1", "previous_hash")
		// A line that was edited after signing fails its signature.
		ok, _ := buildLog(t, leadChain(2), nil)
		ls := lines(ok)
		edited := bytes.Replace(ls[2], []byte(fxHex("b0b1b2b3", 64)), []byte(fxHex("c0c1c2c3", 64)), 1)
		err := errOf(replay(t, join(ls[0], ls[1], edited)))
		wantCorrupt(t, err, "record 2", "signature")
		if !errors.Is(err, launchrec.ErrBadSignature) {
			t.Errorf("the edited record is not a bad signature: %v", err)
		}
		// A record signed by another key is refused, and so is one whose unit
		// does not derive.
		other, _ := buildLog(t, leadChain(1), nil)
		r, err2 := launchrec.Decode(lines(other)[1])
		if err2 != nil {
			t.Fatal(err2)
		}
		r.Sequence = 2
		r.PreviousHash = launchrec.ChainHash(lines(ok)[1])
		r.RequestID = fxHex("4e5f6071", 32)
		r.RoleEpoch = 2
		r.LaunchIntent = fxHex("1a2b3c4d", 32)
		r.Supersedes = &launchrec.Supersedes{LaunchIntent: leadLaunch(1).LaunchIntent, Outcome: "stopped", RoleEpoch: 1}
		r = withUnit(r)
		wrongKey := signRaw(t, otherKey(), r)
		wantCorrupt(t, errOf(replay(t, join(ls[0], ls[1], wrongKey))), "record 2", "signature")
		r.Unit.Name = fxBase().Unit.Name
		badUnit := signRaw(t, fxKey(t), r)
		err = errOf(replay(t, join(ls[0], ls[1], badUnit)))
		wantCorrupt(t, err, "record 2", "unit")
		if !errors.Is(err, launchrec.ErrNameMismatch) {
			t.Errorf("the bad unit is not a name mismatch: %v", err)
		}
		// A key.home that is not the header's authority is refused.
		file, _ = buildLog(t, leadChain(2), func(i int, r *launchrec.Record) {
			if i == 1 {
				r.Key.Home, r.Head.Key.Home = fxHex("0badc0de", 64), fxHex("0badc0de", 64)
			}
		})
		wantCorrupt(t, errOf(replay(t, file)), "record 2", "key.home")
		// A line that does not decode is corrupt, not torn.
		wantCorrupt(t, errOf(replay(t, join(ls[0], ls[1], []byte("not a record\n")))), "record 2", "signature")
		wantCorrupt(t, errOf(replay(t, join(ls[0], ls[1], []byte("\n")))), "record 2", "signature")
	})

	launchRecord("Replay/HeaderNotLedger", func(t *testing.T) {
		file, _ := buildLog(t, fxRecords(), nil)
		wantReplays(t, file)
		for name, change := range map[string]func(*assignment.Header){
			"authority":   func(h *assignment.Header) { h.Authority = fxHex("0badc0de", 64) },
			"store":       func(h *assignment.Header) { h.Store = "another-store" },
			"incarnation": func(h *assignment.Header) { h.Incarnation = fxHex("0badc0de", 32) },
			"ledger_id":   func(h *assignment.Header) { h.LedgerID = fxHex("0badc0de", 32) },
			"key_id":      func(h *assignment.Header) { h.KeyID = fxSessionKeyID() },
		} {
			l := fxLedgerHeader(t)
			change(&l)
			_, err := launchrec.Replay(file, fxPub(t), l, fxAt())
			wantCorrupt(t, err, "header", "names another ledger")
			if !strings.Contains(err.Error(), name) {
				t.Errorf("%s: the error does not name the member: %v", name, err)
			}
			if !errors.Is(err, launchrec.ErrForeignLedger) {
				t.Errorf("%s: the cause is not ErrForeignLedger: %v", name, err)
			}
		}
		// A pin whose KeyID is not the header's.
		other := otherKey().Public().(ed25519.PublicKey)
		l := fxLedgerHeader(t)
		l.KeyID = wire.KeyID(other)
		_, err := launchrec.Replay(file, other, l, fxAt())
		wantCorrupt(t, err, "header", "key_id")
		_, err = launchrec.Replay(file, other, fxLedgerHeader(t), fxAt())
		wantCorrupt(t, err, "header", "key_id")
		_, err = launchrec.Replay(file, nil, fxLedgerHeader(t), fxAt())
		wantCorrupt(t, err, "header", "key_id")
		// A header that does not decode, and a log with no header.
		ls := lines(file)
		_, err = replay(t, join([]byte("{}\n"), ls[1]))
		wantCorrupt(t, err, "header", "decode")
		_, err = replay(t, join(ls[1], ls[2]))
		wantCorrupt(t, err, "header", "decode")
		_, err = replay(t, nil)
		wantCorrupt(t, err, "header", "empty")
		// A header alone is a log of no records, at head 0.
		l0 := wantReplays(t, ls[0])
		hdr, _ := launchrec.EncodeHeader(fxHeader(t))
		if seq, hash := l0.Head(); seq != 0 || hash != launchrec.HeaderHash(hdr) {
			t.Errorf("a fresh log has head %d %s", seq, hash)
		}
		if l0.Header() != fxHeader(t) {
			t.Error("Header does not return the header")
		}
	})

	launchRecord("Replay/SupersedesWrong", func(t *testing.T) {
		withSupersedes := func(s *launchrec.Supersedes) chainFix {
			return func(i int, r *launchrec.Record) {
				if i == 0 {
					r.Supersedes = s
				}
			}
		}
		// A first launch that supersedes something.
		file, _ := buildLog(t, leadChain(1), withSupersedes(&launchrec.Supersedes{LaunchIntent: fxHex("a1a2a3a4", 32), Outcome: "failed", RoleEpoch: 1}))
		wantCorrupt(t, errOf(replay(t, file)), "record 1", "supersedes")
		// A relaunch with null.
		file, _ = buildLog(t, leadChain(2), func(i int, r *launchrec.Record) {
			if i == 1 {
				r.Supersedes = nil
			}
		})
		wantCorrupt(t, errOf(replay(t, file)), "record 2", "supersedes")
		// A relaunch that names an older launch.
		file, _ = buildLog(t, leadChain(3), func(i int, r *launchrec.Record) {
			if i == 2 {
				r.Supersedes = &launchrec.Supersedes{LaunchIntent: leadLaunch(1).LaunchIntent, Outcome: "stopped", RoleEpoch: 1}
			}
		})
		wantCorrupt(t, errOf(replay(t, file)), "record 3", "supersedes")
		// The right epoch with another intent, and the right intent with
		// another epoch.
		for name, s := range map[string]*launchrec.Supersedes{
			"intent": {LaunchIntent: fxHex("a1a2a3a4", 32), Outcome: "stopped", RoleEpoch: 1},
			"epoch":  {LaunchIntent: leadLaunch(1).LaunchIntent, Outcome: "stopped", RoleEpoch: 5},
		} {
			file, _ = buildLog(t, leadChain(2), func(i int, r *launchrec.Record) {
				if i == 1 {
					r.Supersedes = s
				}
			})
			wantCorrupt(t, errOf(replay(t, file)), "record 2", "supersedes")
			_ = name
		}
		// The outcome is the daemon's word and is not compared.
		file, _ = buildLog(t, leadChain(2), func(i int, r *launchrec.Record) {
			if i == 1 {
				r.Supersedes.Outcome = "failed"
			}
		})
		wantReplays(t, file)
	})

	launchRecord("Replay/RequestIDReused", func(t *testing.T) {
		file, _ := buildLog(t, leadChain(3), func(i int, r *launchrec.Record) {
			if i == 2 {
				r.RequestID = leadLaunch(1).RequestID
			}
		})
		wantCorrupt(t, errOf(replay(t, file)), "record 3", "request_id")
		// A coordinator may not take a lead's request ID either.
		file, _ = buildLog(t, fxRecords(), func(i int, r *launchrec.Record) {
			if i == 1 {
				r.RequestID = fxRecords()[0].RequestID
			}
		})
		wantCorrupt(t, errOf(replay(t, file)), "record 2", "request_id")
	})

	launchRecord("Replay/TornRefused", func(t *testing.T) {
		file, _ := sealedFixture(t)
		file, _ = buildLog(t, fxRecords(), nil)
		cut := file[:len(file)-1]
		wantOffset := bytes.LastIndexByte(cut, '\n') + 1
		_, err := replay(t, cut)
		refused(t, err, launchrec.ReasonTorn)
		var e *launchrec.Error
		if !errors.As(err, &e) || e.Offset != wantOffset || !errors.Is(err, launchrec.ErrTorn) || errors.Is(err, launchrec.ErrCorrupt) {
			t.Fatalf("torn error %+v, want offset %d", e, wantOffset)
		}
		complete, tail := launchrec.SplitTorn(cut)
		if len(complete) != wantOffset || !bytes.Equal(complete, file[:wantOffset]) || !bytes.Equal(tail, file[wantOffset:len(file)-1]) {
			t.Error("SplitTorn does not split at the last LF")
		}
		// The complete prefix is a log, and the torn tail is never read: a tail
		// that does not decode is torn too.
		wantReplays(t, complete)
		_, err = replay(t, join(complete, []byte("garbage")))
		refused(t, err, launchrec.ReasonTorn)
		// A whole file has an empty tail.
		c, tl := launchrec.SplitTorn(file)
		if !bytes.Equal(c, file) || len(tl) != 0 {
			t.Error("a complete file has a tail")
		}
		// No LF at all: everything is tail, and the header is torn.
		c, tl = launchrec.SplitTorn([]byte("abc"))
		if len(c) != 0 || string(tl) != "abc" {
			t.Errorf("SplitTorn of a file with no LF: %q %q", c, tl)
		}
		_, err = replay(t, file[:10])
		refused(t, err, launchrec.ReasonTorn)
		if !errors.As(err, &e) || e.Offset != 0 {
			t.Errorf("a torn header has offset %d", e.Offset)
		}
		c, tl = launchrec.SplitTorn(nil)
		if len(c) != 0 || len(tl) != 0 {
			t.Error("SplitTorn of nothing")
		}
		// A torn tail is not hidden behind a corrupt record: torn first.
		ls := lines(file)
		_, err = replay(t, join(ls[0], []byte("bad\n"), ls[2][:5]))
		refused(t, err, launchrec.ReasonTorn)
	})

	launchRecord("Replay/RoundTrip", func(t *testing.T) {
		file, err := readGolden()
		if err != nil {
			t.Fatal(err)
		}
		l := wantReplays(t, file)
		ls := lines(file)
		seq, chain := l.Head()
		if seq != 3 || chain != goldenChain[2] {
			t.Errorf("Head is %d %s, want 3 %s", seq, chain, goldenChain[2])
		}
		key := fxBase().Key
		recs := fxRecords()
		if r, ok := l.Latest(key, fxLead); !ok || r.RoleEpoch != 2 || r.LaunchIntent != fxLeadIntent2 {
			t.Errorf("Latest lead is %+v, %v", r.LaunchID(), ok)
		}
		if r, ok := l.Latest(key, fxCoord); !ok || r.RoleEpoch != 1 || r.Parent == nil {
			t.Errorf("Latest coordinator is %+v, %v", r.LaunchID(), ok)
		}
		if _, ok := l.Latest(key, "demo/coord/other"); ok {
			t.Error("Latest finds a role that has no launch")
		}
		if _, ok := l.Latest(assignment.Key{Home: key.Home, Project: "demo", Role: "other"}, fxLead); ok {
			t.Error("Latest finds another key's role")
		}
		for i, rec := range recs {
			got, line, ok := l.Lookup(rec.RequestID)
			if !ok || !bytes.Equal(line, ls[i+1]) || got.Sequence != uint64(i+1) || got.Unit != rec.Unit {
				t.Errorf("Lookup of request %d: %v, %v", i+1, got.Sequence, ok)
			}
		}
		if _, line, ok := l.Lookup(fxHex("77777777", 32)); ok || line != nil {
			t.Error("Lookup finds a request that was never made")
		}
		if got := l.Since(0, 64); len(got) != 3 || !bytes.Equal(got[0], ls[1]) || !bytes.Equal(got[2], ls[3]) {
			t.Errorf("Since(0, 64) has %d lines", len(got))
		}
		if got := l.Since(1, 1); len(got) != 1 || !bytes.Equal(got[0], ls[2]) {
			t.Error("Since(1, 1) is not record 2")
		}
		if got := l.Since(2, 64); len(got) != 1 || !bytes.Equal(got[0], ls[3]) {
			t.Error("Since(2, 64) is not record 3")
		}
		if l.Since(3, 64) != nil || l.Since(9, 64) != nil || l.Since(0, 0) != nil || l.Since(0, -1) != nil {
			t.Error("Since returns lines it should not")
		}
		for role, want := range map[string]uint64{fxLead: 3, fxCoord: 2, "demo/coord/new": 1} {
			if got, err := l.NextEpoch(key, role); err != nil || got != want {
				t.Errorf("NextEpoch(%s) is %d, %v, want %d", role, got, err, want)
			}
		}
		// What a caller changes in what it got does not change the log.
		got, line, _ := l.Lookup(recs[0].RequestID)
		got.Decision.CardID = "cc-changed"
		line[0] = 'X'
		again, line2, _ := l.Lookup(recs[0].RequestID)
		if again.Decision.CardID == "cc-changed" || !bytes.Equal(line2, ls[1]) {
			t.Error("Lookup shares memory with the log")
		}
		since := l.Since(0, 64)
		since[0][0] = 'X'
		if !bytes.Equal(l.Since(0, 1)[0], ls[1]) {
			t.Error("Since shares memory with the log")
		}

		// A refused Append leaves the log as it was.
		at := fxAt()
		bad := nextLead(t, l, func(r *launchrec.Record) { r.PreviousHash = fxHex("abababab", 64) })
		if err := l.Append(bad, at); err == nil {
			t.Fatal("a record with a wrong previous_hash was appended")
		}
		for _, in := range [][]byte{bad[:len(bad)-1], []byte("x\n"), nil, join(bad, bad)} {
			if err := l.Append(in, at); err == nil {
				t.Errorf("Append accepted %q", in[:min(len(in), 8)])
			}
		}
		if s, c := l.Head(); s != 3 || c != goldenChain[2] {
			t.Error("a refused Append moved Head")
		}
		if e, _ := l.NextEpoch(key, fxLead); e != 3 {
			t.Error("a refused Append moved the epoch")
		}
		if _, _, ok := l.Lookup(leadLaunch(3).RequestID); ok {
			t.Error("a refused Append left a request ID behind")
		}
		// A good fourth record moves the head, and the Log equals a replay.
		fourth := nextLead(t, l, nil)
		if err := l.Append(fourth, at); err != nil {
			t.Fatal(err)
		}
		if s, c := l.Head(); s != 4 || c != launchrec.ChainHash(fourth) {
			t.Errorf("Head after Append is %d %s", s, c)
		}
		if e, _ := l.NextEpoch(key, fxLead); e != 4 {
			t.Errorf("NextEpoch after Append is %d", e)
		}
		whole := wantReplays(t, join(file, fourth))
		if s, c := whole.Head(); s != 4 || c != launchrec.ChainHash(fourth) {
			t.Error("a replay of the grown file has another head")
		}
		// The same line cannot be appended twice.
		if err := l.Append(fourth, at); err == nil {
			t.Error("a record was appended twice")
		}
	})

	launchRecord("EpochCounters", func(t *testing.T) {
		file, _ := buildLog(t, fxRecords(), nil)
		l := wantReplays(t, file)
		key := fxBase().Key
		at := fxAt()
		if got, _ := l.NextEpoch(key, fxLead); got != 3 {
			t.Errorf("lead: %d", got)
		}
		if got, _ := l.NextEpoch(key, fxCoord); got != 2 {
			t.Errorf("coordinator: %d, it counts apart from its lead", got)
		}
		// The same role text under another key is counted apart.
		otherKey := key
		otherKey.Role = "lead-b"
		if got, _ := l.NextEpoch(otherKey, fxLead); got != 1 {
			t.Errorf("another key: %d", got)
		}
		// And so is another project's lead, once it has a launch.
		seq, chain := l.Head()
		other := leadLaunch(1)
		other.Key.Project, other.Head.Key.Project = "other", "other"
		other.Role = "other/lead"
		other.RequestID = fxHex("5f607182", 32)
		other.Sequence, other.PreviousHash = seq+1, chain
		other.Ledger.Sequence = 6
		line, err := launchrec.Seal(fxKey(t), withUnit(other))
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Append(line, at); err != nil {
			t.Fatal(err)
		}
		if got, _ := l.NextEpoch(other.Key, "other/lead"); got != 2 {
			t.Errorf("other project's lead: %d", got)
		}
		if got, _ := l.NextEpoch(key, fxLead); got != 3 {
			t.Errorf("the first lead's counter moved: %d", got)
		}
		// At the largest epoch there is no next one.
		seq, chain = l.Head()
		last := leadLaunch(1)
		last.Key.Project, last.Head.Key.Project = "last", "last"
		last.Role = "last/lead"
		last.RoleEpoch = math.MaxUint64
		last.RequestID = fxHex("60718293", 32)
		last.Sequence, last.PreviousHash = seq+1, chain
		last.Ledger.Sequence = 6
		line, err = launchrec.Seal(fxKey(t), withUnit(last))
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Append(line, at); err != nil {
			t.Fatal(err)
		}
		_, err = l.NextEpoch(last.Key, "last/lead")
		refused(t, err, launchrec.ReasonEpochExhausted)
		if !errors.Is(err, launchrec.ErrEpochExhausted) {
			t.Error("errors.Is does not find ErrEpochExhausted")
		}
		if r, ok := l.Latest(last.Key, "last/lead"); !ok || r.RoleEpoch != math.MaxUint64 {
			t.Error("the record at the largest epoch is not the latest")
		}
		// Nothing can follow it for that role: the epoch cannot rise.
		seq, chain = l.Head()
		after := last
		after.Sequence, after.PreviousHash = seq+1, chain
		after.RequestID = fxHex("71829304", 32)
		after.LaunchIntent = fxHex("0a0b0c0d", 32)
		after.Supersedes = &launchrec.Supersedes{LaunchIntent: last.LaunchIntent, Outcome: "stopped", RoleEpoch: math.MaxUint64}
		line, err = launchrec.Seal(fxKey(t), withUnit(after))
		if err != nil {
			t.Fatal(err)
		}
		wantCorrupt(t, l.Append(line, at), "record 6", "role_epoch")
	})
}

func errOf(_ *launchrec.Log, err error) error { return err }
