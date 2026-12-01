package launchrec_test

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"math"
	"testing"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
)

func fxExpect(t testing.TB) launchrec.Expect {
	return launchrec.Expect{
		HomeKey: fxPub(t), LogID: fxLogID, Authority: fxAuthority, Incarnation: fxIncarnation, BootID: fxBoot,
	}
}

func otherPub() ed25519.PublicKey { return otherKey().Public().(ed25519.PublicKey) }

// inWindow is a boot time inside the start window of the fixture record i.
func inWindow(i int) uint64 { return fxRecords()[i].IssuedBoottimeNS + 1_000_000_000 }

func start(t testing.TB, line []byte, e launchrec.Expect, now uint64) error {
	t.Helper()
	_, err := launchrec.VerifyForStart(line, e, now)
	return err
}

func stop(t testing.TB, line []byte, e launchrec.Expect) error {
	t.Helper()
	_, err := launchrec.VerifyForStop(line, e)
	return err
}

// badSignatureLines returns lines the fixture key's launch signature does not
// cover, each named.
func badSignatureLines(t testing.TB, line []byte) map[string][]byte {
	r, err := launchrec.Decode(line)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	// A flipped byte in the record, leaving it well formed.
	flipped := cloneRecord(r)
	flipped.ProfileDigest = fxHex("c0c1c2c3", 64)
	out["a flipped byte in the record"], err = launchrec.Encode(flipped)
	if err != nil {
		t.Fatal(err)
	}
	// A flipped byte in the signature.
	sig := []byte(r.Signature)
	i := 120
	for sig[i] == '\n' || sig[i] == 'A' {
		i++
	}
	sig[i] = 'A'
	forged := cloneRecord(r)
	forged.Signature = string(sig)
	out["a flipped signature byte"], err = launchrec.Encode(forged)
	if err != nil {
		t.Fatal(err)
	}
	// A signature by another key.
	out["another key"] = signRaw(t, otherKey(), r)
	// The signature over the same bytes in the event namespace.
	r.Signature = ""
	msg, err := launchrec.SigningBytes(r)
	if err != nil {
		t.Fatal(err)
	}
	r.Signature, err = wire.SignNamespace(fxKey(t), wire.Namespace, msg)
	if err != nil {
		t.Fatal(err)
	}
	out["the event namespace"], err = launchrec.Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// mismatches returns validly signed lines of the first fixture record whose
// unit does not derive from its tuple, each named.
func mismatches(t testing.TB) map[string][]byte {
	good := fxRecords()[0]
	other := fxRecords()[1]
	workload, err := good.WorkloadName()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for name, change := range map[string]func(*launchrec.Record){
		"the workload name":      func(r *launchrec.Record) { r.Unit.Name = workload },
		"another launch's name":  func(r *launchrec.Record) { r.Unit.Name = other.Unit.Name },
		"another tuple's digest": func(r *launchrec.Record) { r.Unit.TupleDigest = other.Unit.TupleDigest },
		"another launch's unit":  func(r *launchrec.Record) { r.Unit = other.Unit },
		"a stale digest":         func(r *launchrec.Record) { r.Unit.TupleDigest = fxHex("00", 64) },
		"a name of random hex":   func(r *launchrec.Record) { r.Unit.Name = "ataniq-m2-" + fxHex("ab", 32) + "-holder.service" },
		"the tuple moved on":     func(r *launchrec.Record) { r.RoleEpoch = 9 },
		"the intent moved on":    func(r *launchrec.Record) { r.LaunchIntent = fxLeadIntent2 },
		"another incarnation": func(r *launchrec.Record) {
			r.Holder.Incarnation = fxHex("0badc0de", 32)
			r.Unit = withUnit(*r).Unit
		},
	} {
		r := cloneRecord(good)
		change(&r)
		out[name] = signRaw(t, fxKey(t), r)
	}
	return out
}

func init() {
	launchRecord("VerifyForStart/Valid", func(t *testing.T) {
		e := fxExpect(t)
		file, _ := sealedFixture(t)
		ls := lines(file)[1:]
		for i, rec := range fxRecords() {
			v, err := launchrec.VerifyForStart(ls[i], e, inWindow(i))
			if err != nil {
				t.Fatalf("record %d: %v", i+1, err)
			}
			if v.Sequence != uint64(i+1) || !bytes.Equal(v.Line, ls[i]) || v.LaunchID.Epoch != rec.RoleEpoch || v.LaunchID.Intent != rec.LaunchIntent {
				t.Errorf("record %d: Verified is %+v", i+1, v.LaunchID)
			}
			w, _ := rec.WorkloadName()
			if v.TupleDigest != goldenDigests[i] || v.HolderUnit != goldenHolderNames[i] || v.WorkloadUnit != goldenWorkloadNames[i] || v.WorkloadUnit != w {
				t.Errorf("record %d: digest %s, units %s %s", i+1, v.TupleDigest, v.HolderUnit, v.WorkloadUnit)
			}
			if v.Role != rec.Role || v.Unit != rec.Unit || v.Signature == "" {
				t.Errorf("record %d: the embedded record is not the record", i+1)
			}
			v.Line[0] = 'X'
			if ls[i][0] == 'X' {
				t.Error("Verified.Line aliases the caller's line")
			}
		}
		// A line that does not decode is malformed, never a pass.
		for _, in := range [][]byte{nil, []byte("{}\n"), ls[0][:len(ls[0])-1]} {
			refused(t, start(t, in, e, inWindow(0)), launchrec.ReasonMalformed)
			refused(t, stop(t, in, e), launchrec.ReasonMalformed)
		}
		// An Expect that is not filled in refuses everything.
		if err := start(t, ls[0], launchrec.Expect{}, inWindow(0)); err == nil {
			t.Error("an empty Expect passed")
		}
		if err := start(t, ls[0], launchrec.Expect{LogID: fxLogID, Authority: fxAuthority, Incarnation: fxIncarnation, BootID: fxBoot}, inWindow(0)); err == nil {
			t.Error("an Expect with no key passed")
		}
	})

	launchRecord("VerifyForStart/Expired", func(t *testing.T) {
		e := fxExpect(t)
		line := fixtureLines(t)[0]
		r := fxRecords()[0]
		issued, notAfter := r.IssuedBoottimeNS, r.NotAfterBoottimeNS
		if notAfter != issued+launchrec.StartWindowNS {
			t.Fatal("the fixture window is not 60 seconds")
		}
		for name, now := range map[string]uint64{"issue": issued, "inside": issued + 1, "not_after": notAfter} {
			if err := start(t, line, e, now); err != nil {
				t.Errorf("now at %s: %v", name, err)
			}
		}
		for name, now := range map[string]uint64{
			"not_after + 1": notAfter + 1, "issued - 1": issued - 1, "zero": 0, "far past": notAfter + 3_600_000_000_000, "the largest": math.MaxUint64,
		} {
			err := start(t, line, e, now)
			refused(t, err, launchrec.ReasonExpired)
			if !errors.Is(err, launchrec.ErrExpired) {
				t.Errorf("%s: errors.Is does not find ErrExpired", name)
			}
		}
	})

	launchRecord("VerifyForStart/OtherBoot", func(t *testing.T) {
		e := fxExpect(t)
		line := fixtureLines(t)[0]
		for _, boot := range []string{"1f8e7d6c-5b4a-4938-8271-605f4e3d2c1b", "", fxBoot[:35]} {
			e.BootID = boot
			err := start(t, line, e, inWindow(0))
			refused(t, err, launchrec.ReasonOtherBoot)
			if !errors.Is(err, launchrec.ErrOtherBoot) {
				t.Error("errors.Is does not find ErrOtherBoot")
			}
		}
	})

	launchRecord("VerifyForStart/BadSig", func(t *testing.T) {
		e := fxExpect(t)
		line := fixtureLines(t)[0]
		for name, bad := range badSignatureLines(t, line) {
			err := start(t, bad, e, inWindow(0))
			refused(t, err, launchrec.ReasonBadSignature)
			if !errors.Is(err, launchrec.ErrBadSignature) {
				t.Errorf("%s: errors.Is does not find ErrBadSignature", name)
			}
		}
		// The right signature against another pinned key.
		e.HomeKey = otherPub()
		refused(t, start(t, line, e, inWindow(0)), launchrec.ReasonBadSignature)
	})

	launchRecord("VerifyForStart/NameMismatch", func(t *testing.T) {
		e := fxExpect(t)
		for name, bad := range mismatches(t) {
			err := start(t, bad, e, fxRecords()[0].IssuedBoottimeNS+1)
			if name == "another incarnation" {
				// A record of another incarnation's own tuple is a foreign
				// instance, not a bad name: its unit derives.
				refused(t, err, launchrec.ReasonForeignInstance)
				continue
			}
			refused(t, err, launchrec.ReasonNameMismatch)
			if !errors.Is(err, launchrec.ErrNameMismatch) {
				t.Errorf("%s: errors.Is does not find ErrNameMismatch", name)
			}
		}
	})

	launchRecord("VerifyForStart/ForeignLog", func(t *testing.T) {
		e := fxExpect(t)
		line := fixtureLines(t)[0]
		e.LogID = fxHex("11223344", 32)
		err := start(t, line, e, inWindow(0))
		refused(t, err, launchrec.ReasonForeignLog)
		if !errors.Is(err, launchrec.ErrForeignLog) {
			t.Error("errors.Is does not find ErrForeignLog")
		}
		// A validly signed record of another log, against this log's Expect.
		r := fxRecords()[0]
		r.LogID = fxHex("11223344", 32)
		refused(t, start(t, signRaw(t, fxKey(t), r), fxExpect(t), inWindow(0)), launchrec.ReasonForeignLog)
	})

	launchRecord("VerifyForStart/ForeignInstance", func(t *testing.T) {
		line := fixtureLines(t)[0]
		e := fxExpect(t)
		e.Authority = fxHex("0badc0de", 64)
		err := start(t, line, e, inWindow(0))
		refused(t, err, launchrec.ReasonForeignInstance, "authority")
		if !errors.Is(err, launchrec.ErrForeignInstance) {
			t.Error("errors.Is does not find ErrForeignInstance")
		}
		e = fxExpect(t)
		e.Incarnation = fxHex("0badc0de", 32)
		refused(t, start(t, line, e, inWindow(0)), launchrec.ReasonForeignInstance, "incarnation")
	})

	launchRecord("VerifyForStart/LeadWithoutDecisionRefused", func(t *testing.T) {
		e := fxExpect(t)
		lead := fxRecords()[0]
		lead.Decision = nil
		line, err := launchrec.Seal(fxKey(t), lead)
		if err != nil {
			t.Fatal(err)
		}
		err = start(t, line, e, inWindow(0))
		refused(t, err, launchrec.ReasonDecisionMissing)
		if !errors.Is(err, launchrec.ErrDecisionMissing) {
			t.Error("errors.Is does not find ErrDecisionMissing")
		}
		// The relaunch has its own decision; the coordinator has none and passes.
		for _, i := range []int{1, 2} {
			if err := start(t, fixtureLines(t)[i], e, inWindow(i)); err != nil {
				t.Errorf("record %d: %v", i+1, err)
			}
		}
		if fxRecords()[1].Decision != nil {
			t.Fatal("the fixture coordinator has a decision")
		}
		// A stop needs no decision.
		if err := stop(t, line, e); err != nil {
			t.Errorf("a stop of a lead with no decision: %v", err)
		}
	})

	launchRecord("VerifyForStop/ExpiredStillStops", func(t *testing.T) {
		e := fxExpect(t)
		line := fixtureLines(t)[0]
		r := fxRecords()[0]
		for _, now := range []uint64{r.NotAfterBoottimeNS + 1, r.IssuedBoottimeNS - 1, math.MaxUint64} {
			refused(t, start(t, line, e, now), launchrec.ReasonExpired)
		}
		v, err := launchrec.VerifyForStop(line, e)
		if err != nil {
			t.Fatalf("an expired record does not stop: %v", err)
		}
		if v.HolderUnit != goldenHolderNames[0] || v.WorkloadUnit != goldenWorkloadNames[0] || v.LaunchID.Epoch != 1 {
			t.Errorf("Verified is %+v", v.LaunchID)
		}
		for i := range fxRecords() {
			if err := stop(t, fixtureLines(t)[i], e); err != nil {
				t.Errorf("record %d: %v", i+1, err)
			}
		}
	})

	launchRecord("VerifyForStop/OtherBootRefused", func(t *testing.T) {
		e := fxExpect(t)
		e.BootID = "1f8e7d6c-5b4a-4938-8271-605f4e3d2c1b"
		refused(t, stop(t, fixtureLines(t)[0], e), launchrec.ReasonOtherBoot)
	})

	launchRecord("VerifyForStop/BadSigRefused", func(t *testing.T) {
		e := fxExpect(t)
		line := fixtureLines(t)[0]
		for name, bad := range badSignatureLines(t, line) {
			if err := stop(t, bad, e); !errors.Is(err, launchrec.ErrBadSignature) {
				t.Errorf("%s: %v", name, err)
			}
		}
		e.HomeKey = otherPub()
		refused(t, stop(t, line, e), launchrec.ReasonBadSignature)
		e = fxExpect(t)
		e.LogID = fxHex("11223344", 32)
		refused(t, stop(t, line, e), launchrec.ReasonForeignLog)
	})

	launchRecord("VerifyForStop/NameMismatchRefused", func(t *testing.T) {
		e := fxExpect(t)
		for name, bad := range mismatches(t) {
			err := stop(t, bad, e)
			if name == "another incarnation" {
				refused(t, err, launchrec.ReasonForeignInstance)
				continue
			}
			refused(t, err, launchrec.ReasonNameMismatch)
		}
	})

	launchRecord("VerifyForStop/ForeignIncarnationRefused", func(t *testing.T) {
		// A daemon restored from a backup has a new store incarnation: every
		// name it derives differs, and the old daemon's records are foreign.
		e := fxExpect(t)
		e.Incarnation = fxHex("0badc0de", 32)
		for i, line := range fixtureLines(t) {
			err := stop(t, line, e)
			refused(t, err, launchrec.ReasonForeignInstance)
			if !errors.Is(err, launchrec.ErrForeignInstance) {
				t.Errorf("record %d: errors.Is does not find ErrForeignInstance", i+1)
			}
		}
		e = fxExpect(t)
		e.Authority = fxHex("0badc0de", 64)
		refused(t, stop(t, fixtureLines(t)[0], e), launchrec.ReasonForeignInstance)
		// The unit a restored daemon derives is another name for the same
		// launch members.
		moved := fxRecords()[0]
		moved.Holder.Incarnation = fxHex("0badc0de", 32)
		if withUnit(moved).Unit.Name == fxRecords()[0].Unit.Name {
			t.Error("a new incarnation derives the same name")
		}
	})
}
