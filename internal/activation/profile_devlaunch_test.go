//go:build linux && ataniq_devlaunch

package activation

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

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

	registerDev("RenderBuilds", func(t *testing.T) {
		rh, wh := strings.Repeat("7", 64), strings.Repeat("8", 64)
		// A waiver with the render pair decodes to it, re-encodes to its own
		// bytes, and keeps the pair after the probe's member, in RFC 8785 order.
		r := devRecord()
		r.Builds.Render, r.Builds.RenderWitness = rh, wh
		file, err := Encode(r)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Decode(file)
		if err != nil || !reflect.DeepEqual(got, r) {
			t.Fatalf("decoded %+v, %v", got, err)
		}
		pair := `"ataniq-probe":"` + r.Builds.Probe + `","ataniq-render":"` + rh + `","ataniq-render-witness":"` + wh + `","ataniqd":"`
		if !bytes.Contains(file, []byte(pair)) {
			t.Fatalf("the pair is not between the probe and the daemon:\n%s", file)
		}
		// The waiver without the pair, the golden one, has no render member.
		if bytes.Contains(devFile(t), []byte("ataniq-render")) {
			t.Fatal("a waiver without the pair names a render member")
		}
		// Check knows the pair when it is held, and refuses it when not.
		for exe, h := range map[Executable]string{ExeRender: rh, ExeRenderWitness: wh} {
			if err := got.Builds.Check(exe, h); err != nil {
				t.Fatalf("%s: %v", exe, err)
			}
			wantDetail(t, got.Builds.Check(exe, r.Builds.Ataniqd), ReasonBuildMismatch, ErrBuildMismatch, "builds."+string(exe))
			wantRefused(t, devRecord().Builds.Check(exe, h), ReasonBuildMismatch)
		}
		// Both or neither: one member alone is the other's absence.
		for _, c := range []struct{ has, missing string }{{"ataniq-render", "ataniq-render-witness"}, {"ataniq-render-witness", "ataniq-render"}} {
			b := emitWith(t, file, func(root any) { set(root, loc{"builds", c.missing}, nil, true) })
			wantInvalid(t, b, "builds."+c.missing+": missing member", "")
			r := devRecord()
			if c.has == "ataniq-render" {
				r.Builds.Render = rh
			} else {
				r.Builds.RenderWitness = wh
			}
			if _, err := Encode(r); err == nil || !strings.Contains(err.Error(), "builds."+c.missing+": expected 64 lower hex") {
				t.Fatalf("Encode with %s alone: %v", c.has, err)
			}
		}
		// Each member is 64 lower hex, and its value is never quoted.
		for _, m := range []string{"ataniq-render", "ataniq-render-witness"} {
			v := get(parseTree(t, file), loc{"builds", m}).(string)
			for _, bad := range []string{strings.Repeat("A", 64), v[1:], v + "0", v[:63] + "g", ""} {
				wantInvalid(t, emitWith(t, file, func(root any) { set(root, loc{"builds", m}, bad, false) }), "builds."+m, bad)
			}
		}
		// A misspelt member of the pair is an unknown member of builds.
		b := emitWith(t, devFile(t), func(root any) { set(root, loc{"builds", "ataniq-renderer"}, rh, false) })
		wantInvalid(t, b, "builds: unknown member", rh)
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
		wantInvalid(t, devMutate(t, func(root any) { set(root, loc{"extra"}, "x", false) }), "record: unknown member", "extra")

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
		wantDetail(t, at(4).CheckEpoch(Seen{Epoch: 5, Digest: at(5).Digest}), ReasonRollback, ErrRollback, "lower")
		wantDetail(t, at(5).CheckEpoch(Seen{Epoch: 5, Digest: at(4).Digest}), ReasonRollback, ErrRollback, "epoch reused")
		for _, seen := range []Seen{{}, {Epoch: 5, Digest: at(5).Digest}, {Epoch: 4, Digest: at(4).Digest}} {
			if err := at(5).CheckEpoch(seen); err != nil {
				t.Fatalf("seen %+v: %v", seen, err)
			}
		}
		// A stored state that is partial or malformed is refused, not trusted: an
		// epoch with no digest would let any record of that epoch pass.
		for _, seen := range []Seen{{Epoch: 5}, {Epoch: 4, Digest: "x"}, {Digest: at(5).Digest}} {
			wantDetail(t, at(5).CheckEpoch(seen), ReasonRollback, ErrRollback, "stored")
		}
	})

	registerDev("ReleaseRecordRefused", func(t *testing.T) {
		_, err := Decode(readFixture(t, "record.json"))
		if e, ok := err.(*Error); !ok || e.Reason != ReasonInvalid {
			t.Fatalf("the dev decoder gave %v for a release record", err)
		}
		// The dev reader looks at no release path: a tree with only the release
		// record, its signature and its pin is not an installed waiver.
		base := installTree(t)
		before := listing(t, base)
		wantState(t, loadDev(base, devNow), Off, ReasonAbsent)
		if !reflect.DeepEqual(before, listing(t, base)) {
			t.Fatal("the tree changed")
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

// The files of a dev tree, below its base.
const (
	waiverRel     = "etc/ataniq-devlaunch/waiver.json"
	devPinsRel    = "etc/ataniq-devlaunch/production-pins"
	devSigRel     = "etc/ataniq-devlaunch/waiver.json.sig"
	devSignersRel = "etc/ataniq-devlaunch/waiver-signers"
	machineIDRel  = "etc/machine-id"
)

// devNow is a clock inside the fixture's window: an hour after signed_at.
var devNow = time.Date(2026, 1, 2, 4, 4, 5, 0, time.UTC)

// devSigned is the fixture's signed_at; devEnd its not_after.
var (
	devSigned = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	devEnd    = devSigned.Add(maxLifetime)
)

func loadDev(base string, now time.Time) State {
	return loadAt(base, ownerIsMe, func() time.Time { return now })
}

// installDevTree makes a temporary tree with the good waiver, the pins file
// and the machine's identity, mode 0644 in directories of mode 0755.
func installDevTree(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "etc/ataniq-devlaunch"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"", "etc", "etc/ataniq-devlaunch"} {
		if err := os.Chmod(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	put(t, base, waiverRel, readFixture(t, "waiver.json"))
	put(t, base, devPinsRel, readFixture(t, "production-pins"))
	put(t, base, machineIDRel, []byte(waiverMachineID+"\n"))
	return base
}

// waiverWith returns the fixture waiver's file with a change to its record.
func waiverWith(t *testing.T, change func(*Record)) []byte {
	t.Helper()
	r := devRecord()
	change(&r)
	b, err := Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// wantDevReason fails unless st is invalid with reason, and its detail holds no
// element of never.
func wantDevReason(t *testing.T, st State, reason Reason, never ...string) {
	t.Helper()
	wantState(t, st, Invalid, reason)
	for _, n := range never {
		if strings.Contains(st.Reason.Detail, n) {
			t.Fatalf("detail %q holds %q", st.Reason.Detail, n)
		}
	}
}

func init() {
	registerDev("ValidTree", func(t *testing.T) {
		st := loadDev(installDevTree(t), devNow)
		wantState(t, st, Valid, "")
		if st.Verified.Digest != waiverGoldenDigest || st.Verified.KeyID != "" || !reflect.DeepEqual(st.Verified.Record, devRecord()) {
			t.Fatalf("verified %+v", st.Verified)
		}
		// The first and last moments of the window.
		wantState(t, loadDev(installDevTree(t), devSigned), Valid, "")
		wantState(t, loadDev(installDevTree(t), devEnd.Add(-time.Second)), Valid, "")
	})

	registerDev("AbsentIsOff", func(t *testing.T) {
		empty := t.TempDir()
		onlyEtc := t.TempDir()
		if err := os.Mkdir(filepath.Join(onlyEtc, "etc"), 0o755); err != nil {
			t.Fatal(err)
		}
		onlyPins := installDevTree(t)
		if err := os.Remove(filepath.Join(onlyPins, waiverRel)); err != nil {
			t.Fatal(err)
		}
		for name, base := range map[string]string{"empty tree": empty, "no etc/ataniq-devlaunch": onlyEtc, "pins file only": onlyPins} {
			before := listing(t, base)
			wantState(t, loadDev(base, devNow), Off, ReasonAbsent)
			if !reflect.DeepEqual(before, listing(t, base)) {
				t.Fatalf("%s: the tree changed", name)
			}
		}
	})

	registerDev("NoSignatureRead", func(t *testing.T) {
		base := installDevTree(t)
		put(t, base, devSigRel, []byte("not a signature"))
		put(t, base, devSignersRel, []byte("not a pin"))
		wantState(t, loadDev(base, devNow), Valid, "")
		// A FIFO at either name must not block the reader: it is never opened.
		for _, rel := range []string{devSigRel, devSignersRel} {
			base := installDevTree(t)
			if err := unix.Mkfifo(filepath.Join(base, rel), 0o644); err != nil {
				t.Fatal(err)
			}
			done := make(chan State, 1)
			go func() { done <- loadDev(base, devNow) }()
			select {
			case st := <-done:
				wantState(t, st, Valid, "")
			case <-time.After(10 * time.Second):
				t.Fatalf("%s: the reader blocked on a FIFO", rel)
			}
		}
	})

	registerDev("Expired", func(t *testing.T) {
		for _, at := range []time.Time{devEnd, devEnd.Add(time.Second), devEnd.Add(48 * time.Hour)} {
			wantDevReason(t, loadDev(installDevTree(t), at), ReasonWaiverExpired)
		}
		wantState(t, loadDev(installDevTree(t), devEnd.Add(-time.Second)), Valid, "")
		if st := loadDev(installDevTree(t), devEnd); !errors.Is(st.Reason, ErrWaiverExpired) {
			t.Fatalf("%v is not the sentinel", st.Reason)
		}
	})

	registerDev("SignedInFutureRefused", func(t *testing.T) {
		wantDevReason(t, loadDev(installDevTree(t), devSigned.Add(-5*time.Minute-time.Second)), ReasonWaiverNotYetValid)
		wantState(t, loadDev(installDevTree(t), devSigned.Add(-5*time.Minute)), Valid, "")
		if st := loadDev(installDevTree(t), devSigned.Add(-time.Hour)); !errors.Is(st.Reason, ErrWaiverNotYetValid) {
			t.Fatalf("%v is not the sentinel", st.Reason)
		}
	})

	registerDev("SunsetRefused", func(t *testing.T) {
		base := installDevTree(t)
		signed := hostlayout.Sunset.Add(-24 * time.Hour)
		put(t, base, waiverRel, waiverWith(t, func(r *Record) {
			r.SignedAt = signed.Format(signedAtLayout)
			r.Waiver.NotAfter = signed.Add(maxLifetime).Format(signedAtLayout)
		}))
		wantState(t, loadDev(base, hostlayout.Sunset.Add(-time.Second)), Valid, "")
		for _, at := range []time.Time{hostlayout.Sunset, hostlayout.Sunset.Add(time.Hour)} {
			st := loadDev(base, at)
			wantDevReason(t, st, ReasonSunset)
			if !errors.Is(st.Reason, ErrSunset) {
				t.Fatalf("%v is not the sentinel", st.Reason)
			}
		}
	})

	registerDev("MachineMismatch", func(t *testing.T) {
		other := "ffeeddccbbaa99887766554433221100"
		for _, content := range map[string][]byte{
			"another machine": []byte(other + "\n"),
			"malformed":       []byte("not-a-machine-id\n"),
			"upper case":      []byte(strings.ToUpper(waiverMachineID) + "\n"),
			"two lines":       []byte(waiverMachineID + "\n\n"),
			"empty":           nil,
			"short":           []byte(waiverMachineID[:31]),
		} {
			base := installDevTree(t)
			put(t, base, machineIDRel, content)
			wantDevReason(t, loadDev(base, devNow), ReasonMachineMismatch, other, waiverMachineID, strings.ToUpper(waiverMachineID))
		}
		base := installDevTree(t)
		if err := os.Remove(filepath.Join(base, machineIDRel)); err != nil {
			t.Fatal(err)
		}
		wantDevReason(t, loadDev(base, devNow), ReasonMachineMismatch, waiverMachineID)
		if st := loadDev(base, devNow); !errors.Is(st.Reason, ErrMachineMismatch) {
			t.Fatalf("%v is not the sentinel", st.Reason)
		}
	})

	registerDev("MalformedWaiverNamesNoMember", func(t *testing.T) {
		// The waiver is unsigned and its names are content: neither an unknown
		// member nor a duplicated one reaches the state's detail, which the
		// daemon's activation check prints.
		const name = "approve-secret-0123456789"
		unknown := devMutate(t, func(root any) { set(root, loc{name}, "x", false) })
		dup := []byte(`{"` + name + `":1,"` + name + `":2}` + "\n")
		for what, file := range map[string][]byte{"unknown": unknown, "duplicate": dup} {
			base := installDevTree(t)
			put(t, base, waiverRel, file)
			st := loadDev(base, devNow)
			wantDevReason(t, st, ReasonInvalid, name, "secret", "approve")
			if !strings.Contains(st.Reason.Detail, what+" member") {
				t.Fatalf("%s: detail %q", what, st.Reason.Detail)
			}
		}
	})

	registerDev("MachineIDUntrusted", func(t *testing.T) {
		// The machine identity is evidence like the waiver: a file a group or
		// others can write, a link, a file with more than one link, a folder
		// that is not trusted, and a file over 33 bytes are all refused, though
		// every one of them holds the right identity.
		type tree func(t *testing.T, base string)
		chmod := func(rel string, mode os.FileMode) tree {
			return func(t *testing.T, base string) {
				if err := os.Chmod(filepath.Join(base, rel), mode); err != nil {
					t.Fatal(err)
				}
			}
		}
		for name, change := range map[string]tree{
			"group-writable file": chmod(machineIDRel, 0o664),
			"other-writable file": chmod(machineIDRel, 0o646),
			"group-writable etc":  chmod("etc", 0o775),
			"a link": func(t *testing.T, base string) {
				put(t, base, "real-id", []byte(waiverMachineID+"\n"))
				if err := os.Remove(filepath.Join(base, machineIDRel)); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(base, "real-id"), filepath.Join(base, machineIDRel)); err != nil {
					t.Fatal(err)
				}
			},
			"a second link": func(t *testing.T, base string) {
				if err := os.Link(filepath.Join(base, machineIDRel), filepath.Join(base, "elsewhere")); err != nil {
					t.Fatal(err)
				}
			},
			"etc as a link": func(t *testing.T, base string) {
				if err := os.Rename(filepath.Join(base, "etc/machine-id"), filepath.Join(base, "machine-id")); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(base, "real-etc"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(filepath.Join(base, "machine-id"), filepath.Join(base, "real-etc/machine-id")); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(filepath.Join(base, "etc/ataniq-devlaunch"), filepath.Join(base, "real-etc/ataniq-devlaunch")); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(filepath.Join(base, "etc")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("real-etc", filepath.Join(base, "etc")); err != nil {
					t.Fatal(err)
				}
			},
			"over 33 bytes": func(t *testing.T, base string) {
				put(t, base, machineIDRel, []byte(waiverMachineID+"\n"+strings.Repeat("0", 64)))
			},
			"a folder": func(t *testing.T, base string) {
				if err := os.Remove(filepath.Join(base, machineIDRel)); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(base, machineIDRel), 0o755); err != nil {
					t.Fatal(err)
				}
			},
		} {
			t.Run(name, func(t *testing.T) {
				base := installDevTree(t)
				change(t, base)
				st := loadDev(base, devNow)
				if name == "etc as a link" || name == "group-writable etc" {
					// The walk to the waiver's own folder refuses etc first.
					wantState(t, st, Invalid, ReasonInvalid)
					return
				}
				wantDevReason(t, st, ReasonMachineMismatch, waiverMachineID)
				if !errors.Is(st.Reason, ErrMachineMismatch) {
					t.Fatalf("%v is not the sentinel", st.Reason)
				}
			})
		}
	})

	registerDev("PinsFileMissingRefused", func(t *testing.T) {
		good := string(readFixture(t, "production-pins"))
		for name, content := range map[string]*string{
			"absent":      nil,
			"empty":       ptr(""),
			"comments":    ptr("# only a comment\n# and another\n"),
			"malformed":   ptr(good + "SHA256:short\n"),
			"not a pin":   ptr("hello\n"),
			"blank lines": ptr("\n\n"),
		} {
			base := installDevTree(t)
			if content == nil {
				if err := os.Remove(filepath.Join(base, devPinsRel)); err != nil {
					t.Fatal(err)
				}
			} else {
				put(t, base, devPinsRel, []byte(*content))
			}
			st := loadDev(base, devNow)
			wantDevReason(t, st, ReasonProductionPinsMissing)
			if !errors.Is(st.Reason, ErrProductionPinsMissing) {
				t.Fatalf("%s: %v is not the sentinel", name, st.Reason)
			}
		}
	})

	registerDev("PinsHashMismatchRefused", func(t *testing.T) {
		good := string(readFixture(t, "production-pins"))
		extra := "SHA256:" + strings.Repeat("A", 43) + "\n"
		changed := strings.Replace(good, "SHA256:M", "SHA256:N", 1)
		if changed == good {
			t.Fatal("the fixture changed under the test")
		}
		for name, content := range map[string]string{
			"one more pin":     good + extra,
			"one byte changed": changed,
			"no final newline": strings.TrimSuffix(good, "\n"),
			"comment changed":  strings.Replace(good, "made-up", "made-up!", 1),
		} {
			base := installDevTree(t)
			put(t, base, devPinsRel, []byte(content))
			st := loadDev(base, devNow)
			wantDevReason(t, st, ReasonProductionPinsMissing)
			if !strings.Contains(st.Reason.Detail, "production_pins_sha256") {
				t.Fatalf("%s: detail %q does not name the hash", name, st.Reason.Detail)
			}
		}
	})

	registerDev("WritableRefused", func(t *testing.T) {
		for _, rel := range []string{waiverRel, devPinsRel} {
			for _, mode := range []os.FileMode{0o664, 0o646, 0o666, 0o744, 0o645, 0o755, os.ModeSetuid | 0o644, os.ModeSetgid | 0o644, os.ModeSticky | 0o644} {
				base := installDevTree(t)
				if err := os.Chmod(filepath.Join(base, rel), mode); err != nil {
					t.Fatal(err)
				}
				wantState(t, loadDev(base, devNow), Invalid, ReasonInvalid)
			}
			for _, mode := range []os.FileMode{0o600, 0o640, 0o444, 0o644} {
				base := installDevTree(t)
				if err := os.Chmod(filepath.Join(base, rel), mode); err != nil {
					t.Fatal(err)
				}
				wantState(t, loadDev(base, devNow), Valid, "")
			}
			// A second hard link.
			base := installDevTree(t)
			if err := os.Link(filepath.Join(base, rel), filepath.Join(base, "second-name")); err != nil {
				t.Fatal(err)
			}
			wantState(t, loadDev(base, devNow), Invalid, ReasonInvalid)
			// A FIFO and a directory at the name do not block and are invalid.
			base = installDevTree(t)
			p := filepath.Join(base, rel)
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := unix.Mkfifo(p, 0o644); err != nil {
				t.Fatal(err)
			}
			done := make(chan State, 1)
			go func() { done <- loadDev(base, devNow) }()
			select {
			case st := <-done:
				// A FIFO where the waiver belongs is not an absent waiver.
				wantState(t, st, Invalid, ReasonInvalid)
			case <-time.After(10 * time.Second):
				t.Fatalf("%s: the reader blocked on a FIFO", rel)
			}
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
			wantState(t, loadDev(base, devNow), Invalid, ReasonInvalid)
		}
		// Damage and size limits of the waiver.
		file := readFixture(t, "waiver.json")
		for name, content := range map[string][]byte{
			"empty":           nil,
			"extra newline":   append(bytes.Clone(file), '\n'),
			"oversize":        bytes.Repeat([]byte("#"), MaxRecordBytes+1),
			"release file":    readFixture(t, "record.json"),
			"project renamed": bytes.Replace(file, []byte("gamma"), []byte("gammb"), 1),
		} {
			base := installDevTree(t)
			put(t, base, waiverRel, content)
			st := loadDev(base, devNow)
			if name == "project renamed" {
				// Another project name is still a canonical waiver; the clock and
				// the pins decide, and they are good.
				wantState(t, st, Valid, "")
				continue
			}
			wantState(t, st, Invalid, ReasonInvalid)
		}
		base := installDevTree(t)
		put(t, base, devPinsRel, bytes.Repeat([]byte("#"), maxPinsBytes+1))
		wantState(t, loadDev(base, devNow), Invalid, ReasonInvalid)
	})

	registerDev("AncestorWritableRefused", func(t *testing.T) {
		for _, rel := range []string{"etc/ataniq-devlaunch", "etc", "."} {
			for _, bits := range []os.FileMode{0o020, 0o002} {
				base := installDevTree(t)
				p := filepath.Join(base, rel)
				info, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(p, info.Mode().Perm()|bits); err != nil {
					t.Fatal(err)
				}
				wantState(t, loadDev(base, devNow), Invalid, ReasonInvalid)
			}
		}
		base := installDevTree(t)
		if err := os.RemoveAll(filepath.Join(base, "etc")); err != nil {
			t.Fatal(err)
		}
		put(t, base, "etc", []byte("x"))
		wantState(t, loadDev(base, devNow), Invalid, ReasonInvalid)
	})

	registerDev("SymlinkRefused", func(t *testing.T) {
		for _, rel := range []string{waiverRel, devPinsRel} {
			base := installDevTree(t)
			target := filepath.Join(base, "good-copy")
			if err := os.Rename(filepath.Join(base, rel), target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(base, rel)); err != nil {
				t.Fatal(err)
			}
			wantState(t, loadDev(base, devNow), Invalid, ReasonInvalid)
		}
		for _, dir := range []string{"etc/ataniq-devlaunch", "etc"} {
			base := installDevTree(t)
			real := filepath.Join(base, "real-dir")
			if err := os.Rename(filepath.Join(base, dir), real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, filepath.Join(base, dir)); err != nil {
				t.Fatal(err)
			}
			wantState(t, loadDev(base, devNow), Invalid, ReasonInvalid)
		}
		// A dangling link at the waiver name is not an absent waiver.
		base := installDevTree(t)
		if err := os.Remove(filepath.Join(base, waiverRel)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(base, "nowhere"), filepath.Join(base, waiverRel)); err != nil {
			t.Fatal(err)
		}
		wantState(t, loadDev(base, devNow), Invalid, ReasonInvalid)
	})

	registerDev("NotRootOwnedRefused", func(t *testing.T) {
		stat := func(uid, gid uint32, mode uint32) unix.Stat_t {
			return unix.Stat_t{Uid: uid, Gid: gid, Mode: mode}
		}
		for _, c := range []struct {
			name string
			st   unix.Stat_t
			ok   bool
		}{
			{"file 0644", stat(0, 0, unix.S_IFREG|0o644), true},
			{"dir 0755", stat(0, 0, unix.S_IFDIR|0o755), true},
			{"file uid 1000", stat(1000, 0, unix.S_IFREG|0o644), false},
			{"file gid 1000", stat(0, 1000, unix.S_IFREG|0o644), false},
			{"dir uid 1000", stat(1000, 0, unix.S_IFDIR|0o755), false},
			{"dir gid 1000", stat(0, 1000, unix.S_IFDIR|0o755), false},
		} {
			if err := rootOnly(c.st); (err == nil) != c.ok {
				t.Errorf("%s: %v", c.name, err)
			}
		}
		// The dev mode rule is the file's own, over the reader's: root owns
		// these, and they are refused.
		rule := devFileTrust(rootOnly)
		for _, c := range []struct {
			name string
			st   unix.Stat_t
			ok   bool
		}{
			{"0644", stat(0, 0, unix.S_IFREG|0o644), true},
			{"0600", stat(0, 0, unix.S_IFREG|0o600), true},
			{"0444", stat(0, 0, unix.S_IFREG|0o444), true},
			{"0744", stat(0, 0, unix.S_IFREG|0o744), false},
			{"0645", stat(0, 0, unix.S_IFREG|0o645), false},
			{"0654", stat(0, 0, unix.S_IFREG|0o654), false},
			{"04644", stat(0, 0, unix.S_IFREG|unix.S_ISUID|0o644), false},
			{"02644", stat(0, 0, unix.S_IFREG|unix.S_ISGID|0o644), false},
			{"01644", stat(0, 0, unix.S_IFREG|unix.S_ISVTX|0o644), false},
			{"0664", stat(0, 0, unix.S_IFREG|0o664), false},
			{"uid 1000", stat(1000, 0, unix.S_IFREG|0o644), false},
		} {
			if err := rule(c.st); (err == nil) != c.ok {
				t.Errorf("%s: %v", c.name, err)
			}
		}
		// This host's tree of the test user is not root's: on an unprivileged
		// run the real rule refuses the temporary tree.
		if os.Geteuid() != 0 {
			wantState(t, loadAt(installDevTree(t), rootOnly, func() time.Time { return devNow }), Invalid, ReasonInvalid)
		}
	})

	registerDev("LayoutShape", func(t *testing.T) {
		l := hostlayout.Current()
		if err := devLayout(l); err != nil {
			t.Fatal(err)
		}
		for name, change := range map[string]func(*hostlayout.Layout){
			"signature":      func(l *hostlayout.Layout) { l.RecordSigPath = "/etc/ataniq-devlaunch/waiver.json.sig" },
			"signers":        func(l *hostlayout.Layout) { l.RecordSignersPath = "/etc/ataniq-devlaunch/signers" },
			"no pins":        func(l *hostlayout.Layout) { l.ProductionPinsPath = "" },
			"pins elsewhere": func(l *hostlayout.Layout) { l.ProductionPinsPath = "/etc/elsewhere/production-pins" },
			"no record":      func(l *hostlayout.Layout) { l.RecordPath = "" },
		} {
			l := l
			change(&l)
			if err := devLayout(l); err == nil {
				t.Errorf("%s: accepted", name)
			}
		}
	})
}

func ptr[T any](v T) *T { return &v }

func init() {
	registerDev("VerifyRefused", func(t *testing.T) {
		const detail = "signature: a dev launch build verifies no signed record"
		key := signerKey(t)
		pub := key.Public().(ed25519.PublicKey)
		file := devFile(t)
		const releaseNamespace = "ataniq.managed.activation.v1"
		releasePin := []byte(principal + ` namespaces="` + releaseNamespace + `" ssh-ed25519 ` + keyBase64(pub) + "\n")
		for _, c := range []struct {
			name string
			ns   string
			pin  []byte
		}{
			{"the dev namespace", Namespace, pinFor(pub)},
			{"the release namespace", releaseNamespace, releasePin},
		} {
			sig := signRecord(t, key, c.ns, file)
			got, err := Verify(file, sig, c.pin)
			wantRefused(t, err, ReasonInvalid)
			var e *Error
			if !errors.As(err, &e) || e.Detail != detail {
				t.Fatalf("%s: Verify detail %v, want %q", c.name, err, detail)
			}
			if !reflect.DeepEqual(got, Verified{}) {
				t.Fatalf("%s: Verify returned %+v", c.name, got)
			}
			k, id, err := ParseSigners(c.pin)
			wantRefused(t, err, ReasonInvalid)
			if !errors.As(err, &e) || e.Detail != detail {
				t.Fatalf("%s: ParseSigners detail %v, want %q", c.name, err, detail)
			}
			if k != nil || id != "" {
				t.Fatalf("%s: ParseSigners returned a key %v %q", c.name, k, id)
			}
		}
	})
}

func init() {
	registerDev("EmptyAbsentChecksEncodeAsList", func(t *testing.T) {
		// A later row empties the set of checks the build lacks; the waiver
		// then lists none, and set-builds decodes and encodes it again.
		saved := compiledMissing
		t.Cleanup(func() { compiledMissing = saved })
		r := fixtureRecord()
		r.Waiver = devRecord().Waiver
		r.Waiver.AbsentChecks = nil

		// While the build lacks checks, a waiver that lists none is refused.
		if _, err := Encode(r); err == nil {
			t.Fatal("encoded a waiver that lists none of the checks this build lacks")
		}

		compiledMissing = nil
		file, err := Encode(r)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(file, []byte(`"absent_checks":[]`)) || bytes.Contains(file, []byte(`"absent_checks":null`)) {
			t.Fatalf("absent_checks is not an empty list: %s", file)
		}
		got, err := Decode(file)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Encode(got)
		if err != nil || !bytes.Equal(again, file) {
			t.Fatal("decoding then encoding changed the bytes", err)
		}
	})
}
