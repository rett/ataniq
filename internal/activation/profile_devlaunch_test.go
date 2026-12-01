//go:build linux && ataniq_devlaunch

package activation

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/hostlayout"
)

// The cases of TestDevWaiver are registered by the sections of this file, so
// that each brings its own cases and the one test name stays.
var devCases []activationCase

func registerDev(name string, run func(*testing.T)) {
	devCases = append(devCases, activationCase{name, run})
}

func TestDevWaiver(t *testing.T) {
	for _, c := range devCases {
		t.Run(c.name, c.run)
	}
}

// devRecord is the golden dev waiver: the release fixture's shared members,
// phase 1, no profile, report or provider, and the five dev members. Every
// value is made up.
func devRecord() Record {
	r := fixtureRecord()
	r.ProfileDigests = nil
	r.ReportDigest = ""
	r.Providers = nil
	r.Waiver = Waiver{
		Machine:              waiverMachineHash,
		NotAfter:             "2026-01-09T03:04:05Z",
		Reason:               "trial of the managed path before its checks exist",
		AbsentChecks:         slices.Clone(knownChecks),
		ProductionPinsSHA256: waiverPinsHash,
	}
	return r
}

func devFile(t *testing.T) []byte {
	t.Helper()
	b, err := Encode(devRecord())
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// devMutate returns the dev fixture file with one change made to its tree.
func devMutate(t *testing.T, change func(root any)) []byte {
	t.Helper()
	root := parseTree(t, devFile(t))
	change(root)
	return emit(t, root)
}

func hexOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func init() {
	registerDev("Golden", func(t *testing.T) {
		pending := make(pendingGoldens)
		file := devFile(t)
		pending.check(t, "waiver.json", file)
		if !*update {
			got, err := Decode(readFixture(t, "waiver.json"))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, devRecord()) {
				t.Fatalf("decoded %+v", got)
			}
			if d := Digest(file); d != waiverGoldenDigest {
				t.Fatalf("digest %s, want %s", d, waiverGoldenDigest)
			}
			if again, err := Encode(got); err != nil || string(again) != string(file) {
				t.Fatal("decoding then encoding changed the bytes", err)
			}
		}
		// The fixture's machine hash and pins hash are the written-out values.
		if hexOf("ataniq.devlaunch.machine\x00"+waiverMachineID) != waiverMachineHash {
			t.Fatal("the machine hash constant is not the hash of the machine ID")
		}
		if hexOf(string(readFixture(t, "production-pins"))) != waiverPinsHash {
			t.Fatal("the pins hash constant is not the hash of testdata/production-pins")
		}
		pending.flush(t)
	})

	registerDev("DigestUsesDevNamespace", func(t *testing.T) {
		if Namespace != "ataniq.devlaunch.waiver.v1" || Format != "ataniq-devlaunch-waiver" {
			t.Fatalf("namespace %q, format %q", Namespace, Format)
		}
		file := devFile(t)
		want := hexOf("ataniq.devlaunch.waiver.v1\x00" + string(file))
		if Digest(file) != want {
			t.Fatal("the digest is not SHA-256 of the dev namespace, a NUL byte and the file")
		}
		if Digest(file) == hexOf("ataniq.managed.activation.v1\x00"+string(file)) {
			t.Fatal("the dev digest equals the release digest of the same bytes")
		}
	})

	registerDev("PathsFromLayout", func(t *testing.T) {
		if RecordPath != "/etc/ataniq-devlaunch/waiver.json" || RecordPath != hostlayout.Current().RecordPath {
			t.Fatalf("record path %q", RecordPath)
		}
		if SignaturePath != "" || SignersPath != "" {
			t.Fatalf("signature path %q, signers path %q", SignaturePath, SignersPath)
		}
	})

	registerDev("StrictMembers", func(t *testing.T) {
		members := []string{"machine", "not_after", "reason", "absent_checks", "production_pins_sha256"}
		for _, m := range members {
			// Missing, and renamed (an unknown member and a missing one).
			wantInvalid(t, devMutate(t, func(root any) { set(root, loc{m}, nil, true) }), m, "")
			wantInvalid(t, devMutate(t, func(root any) {
				v := get(root, loc{m})
				set(root, loc{m}, nil, true)
				set(root, loc{"x_" + m}, v, false)
			}), m, "")
			// The wrong JSON type.
			for _, wrong := range []any{5, true, nil, []any{}, map[string]any{}} {
				if m == "absent_checks" {
					if _, isList := wrong.([]any); isList {
						continue
					}
				}
				wantInvalid(t, devMutate(t, func(root any) { set(root, loc{m}, wrong, false) }), m, "")
			}
		}
		wantInvalid(t, devMutate(t, func(root any) { set(root, loc{"absent_checks", 0}, 7, false) }), "absent_checks", "")
		wantInvalid(t, devMutate(t, func(root any) { set(root, loc{"extra"}, "x", false) }), "extra", "")

		for _, c := range []struct{ member, value string }{
			{"machine", strings.ToUpper(waiverMachineHash)},
			{"machine", waiverMachineHash[:63]},
			{"machine", waiverMachineHash + "0"},
			{"machine", ""},
			{"production_pins_sha256", strings.ToUpper(waiverPinsHash)},
			{"production_pins_sha256", waiverPinsHash[:63]},
			{"production_pins_sha256", ""},
			{"reason", ""},
			{"reason", strings.Repeat("r", 201)},
			{"reason", "a\x01b"},
			{"reason", "a\tb"},
			{"reason", "café"},
			{"reason", "a\x7fb"},
			{"not_after", "2026-01-09 03:04:05"},
			{"not_after", "2026-01-09T03:04:05+00:00"},
			{"not_after", "2026-01-09T03:04:05.000Z"},
			{"not_after", "2026-01-09t03:04:05z"},
			{"not_after", "2026-02-30T03:04:05Z"},
			{"not_after", ""},
		} {
			wantInvalid(t, devMutate(t, func(root any) { set(root, loc{c.member}, c.value, false) }), c.member, "")
		}
		// 1 and 200 bytes of printable ASCII are fine.
		for _, reason := range []string{"x", " ", strings.Repeat("~", 200)} {
			if _, err := Decode(devMutate(t, func(root any) { set(root, loc{"reason"}, reason, false) })); err != nil {
				t.Fatalf("reason of %d bytes: %v", len(reason), err)
			}
		}
		// A report digest is a member only while s6-qualification is not listed.
		wantInvalid(t, devMutate(t, func(root any) {
			set(root, loc{"report_digest"}, strings.Repeat("a", 64), false)
		}), "report_digest", "")
		// A dev waiver keeps the shared rules: the format and the scope.
		wantInvalid(t, devMutate(t, func(root any) { set(root, loc{"format"}, "ataniq-managed-activation", false) }), "format", "")
		wantInvalid(t, devMutate(t, func(root any) { set(root, loc{"signed_at"}, "2026-01-02 03:04:05", false) }), "signed_at", "")
		// Decoding then encoding is byte-identical.
		file := devFile(t)
		if again, err := Encode(mustDecode(t, file)); err != nil || string(again) != string(file) {
			t.Fatal("decoding then encoding changed the bytes", err)
		}
		// The empty lists encode as [], never null.
		for _, want := range []string{`"profile_digests":[]`, `"providers":[]`} {
			if !strings.Contains(string(file), want) {
				t.Fatalf("the file lacks %s", want)
			}
		}
		if strings.Contains(string(file), "null") || strings.Contains(string(file), "report_digest") {
			t.Fatal("the file holds a null or a report digest")
		}
	})

	registerDev("ExpiryOverSevenDays", func(t *testing.T) {
		signed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		form := func(d time.Duration) string { return signed.Add(d).Format(signedAtLayout) }
		const week = 7 * 24 * time.Hour
		for _, d := range []time.Duration{week, week - time.Second, time.Second, time.Hour} {
			if _, err := Decode(devMutate(t, func(root any) { set(root, loc{"not_after"}, form(d), false) })); err != nil {
				t.Fatalf("%v after signed_at: %v", d, err)
			}
		}
		for _, d := range []time.Duration{week + time.Second, 2 * week, 0, -time.Second, -week} {
			wantInvalid(t, devMutate(t, func(root any) { set(root, loc{"not_after"}, form(d), false) }), "not_after", "")
		}
	})

	registerDev("PhaseTwoRefused", func(t *testing.T) {
		wantInvalid(t, devMutate(t, func(root any) { set(root, loc{"phase"}, 2, false) }), "phase", "")
		wantInvalid(t, devMutate(t, func(root any) { set(root, loc{"phase"}, 0, false) }), "phase", "")
		r := mustDecode(t, devFile(t))
		for _, op := range []Op{OpView, OpStart, OpStop, OpBrake} {
			if err := r.CheckPhase(op); err != nil {
				t.Fatalf("%s: %v", op, err)
			}
		}
		for _, op := range []Op{OpSend, OpInterrupt} {
			wantRefused(t, r.CheckPhase(op), ReasonPhase)
		}
	})

	registerDev("AbsentChecksMustNameMissing", func(t *testing.T) {
		set := func(list []string) []byte {
			return devMutate(t, func(root any) {
				l := make([]any, len(list))
				for i, c := range list {
					l[i] = c
				}
				root.(map[string]any)["absent_checks"] = l
			})
		}
		for i, c := range knownChecks {
			wantInvalid(t, set(slices.Delete(slices.Clone(knownChecks), i, i+1)), "absent_checks", c)
		}
		wantInvalid(t, set(nil), "absent_checks", "")
		// cf01-4a left the list: its row is merged.
		wantInvalid(t, set([]string{"assertion-10", "cf01-4a", "g12-go", "pk4-client", "s3-provider-facts", "s6-qualification", "sb2-holder"}), "absent_checks", "")
		wantInvalid(t, set(append(slices.Clone(knownChecks), "zz-unknown")), "absent_checks", "")
		wantInvalid(t, set([]string{"assertion-10", "assertion-10", "g12-go", "pk4-client", "s3-provider-facts", "s6-qualification", "sb2-holder"}), "absent_checks", "")
		wantInvalid(t, set([]string{"g12-go", "assertion-10", "pk4-client", "s3-provider-facts", "s6-qualification", "sb2-holder"}), "absent_checks", "")
		if _, err := Decode(set(knownChecks)); err != nil {
			t.Fatal(err)
		}
	})

	registerDev("QualificationMembersMustBeEmptyWhileAbsent", func(t *testing.T) {
		pair := []any{map[string]any{"pack": "pack-a", "build": "build-1"}}
		wantInvalid(t, devMutate(t, func(root any) {
			root.(map[string]any)["profile_digests"] = []any{strings.Repeat("a", 64)}
		}), "profile_digests", "")
		wantInvalid(t, devMutate(t, func(root any) { root.(map[string]any)["report_digest"] = strings.Repeat("a", 64) }), "report_digest", "")
		wantInvalid(t, devMutate(t, func(root any) { root.(map[string]any)["providers"] = pair }), "providers", "")

		// When a check is not listed, the release rule of its members applies.
		// Today every check is missing, so the case needs a build that lacks
		// only one of them.
		saved := compiledMissing
		t.Cleanup(func() { compiledMissing = saved })
		compiledMissing = []string{checkSB2Holder}
		r := fixtureRecord()
		r.Waiver = devRecord().Waiver
		r.Waiver.AbsentChecks = []string{checkSB2Holder}
		file, err := Encode(r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Decode(file); err != nil {
			t.Fatal(err)
		}
		wantInvalid(t, emitWith(t, file, func(root any) { root.(map[string]any)["profile_digests"] = []any{} }), "profile_digests", "")
		wantInvalid(t, emitWith(t, file, func(root any) { root.(map[string]any)["providers"] = []any{} }), "providers", "")
		wantInvalid(t, emitWith(t, file, func(root any) { delete(root.(map[string]any), "report_digest") }), "report_digest", "")
		// With s6-qualification not listed, the report digest is a member again.
		bad := r
		bad.ReportDigest = ""
		if _, err := Encode(bad); err == nil {
			t.Fatal("encoded a waiver with no report digest while s6-qualification is not listed")
		}
	})

	registerDev("ProjectOutsideScope", func(t *testing.T) {
		r := mustDecode(t, devFile(t))
		for _, s := range r.Scope {
			if err := r.CheckScope(s.Home, s.Project); err != nil {
				t.Fatal(err)
			}
		}
		wantDetail(t, r.CheckScope(r.Scope[2].Home, "alpha"), ReasonOutOfScope, ErrOutOfScope, "scope")
		wantDetail(t, r.CheckScope(r.Scope[0].Home, "gamma"), ReasonOutOfScope, ErrOutOfScope, "scope")
		for _, bad := range []string{"throwaway-x", "scratch-x"} {
			wantInvalid(t, devMutate(t, func(root any) { set(root, loc{"scope", 2, "project"}, bad, false) }), "scope[2].project", "")
		}
	})

	registerDev("EpochRollback", func(t *testing.T) {
		at := func(epoch uint64) Verified {
			r := devRecord()
			r.ActivationEpoch = epoch
			file, err := Encode(r)
			if err != nil {
				t.Fatal(err)
			}
			return Verified{Record: r, Digest: Digest(file)}
		}
		wantDetail(t, at(4).CheckEpoch(Seen{Epoch: 5}), ReasonRollback, ErrRollback, "lower")
		wantDetail(t, at(5).CheckEpoch(Seen{Epoch: 5, Digest: at(4).Digest}), ReasonRollback, ErrRollback, "epoch reused")
		for _, seen := range []Seen{{}, {Epoch: 5, Digest: at(5).Digest}, {Epoch: 5}, {Epoch: 4, Digest: "x"}} {
			if err := at(5).CheckEpoch(seen); err != nil {
				t.Fatalf("seen %+v: %v", seen, err)
			}
		}
	})

	registerDev("ReleaseRecordRefused", func(t *testing.T) {
		_, err := Decode(readFixture(t, "record.json"))
		if e, ok := err.(*Error); !ok || e.Reason != ReasonInvalid {
			t.Fatalf("the dev decoder gave %v for a release record", err)
		}
	})
}

// emitWith returns the file with a change made to its tree.
func emitWith(t *testing.T, file []byte, change func(root any)) []byte {
	t.Helper()
	root := parseTree(t, file)
	change(root)
	return emit(t, root)
}
