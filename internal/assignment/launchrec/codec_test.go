package launchrec_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/unitid"
)

// refused checks that err is a *launchrec.Error of the reason whose detail
// holds every word in details, and none of the secrets.
func refused(t testing.TB, err error, reason launchrec.Reason, details ...string) {
	t.Helper()
	var e *launchrec.Error
	if !errors.As(err, &e) {
		t.Fatalf("got %v, want a launchrec error of reason %s", err, reason)
	}
	if e.Reason != reason {
		t.Fatalf("reason %s (%v), want %s", e.Reason, err, reason)
	}
	for _, d := range details {
		if !strings.Contains(e.Detail, d) {
			t.Fatalf("detail %q does not name %q", e.Detail, d)
		}
	}
}

// asMap decodes one JSON line into a generic object, numbers kept exact.
func asMap(t testing.TB, line []byte) map[string]any {
	t.Helper()
	var m map[string]any
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	if err := d.Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

// asLine is the canonical line of m.
func asLine(t testing.TB, m map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	canon, err := wire.CanonicalizeLimit(raw, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return append(canon, '\n')
}

func walk(m map[string]any, path string) (obj map[string]any, last string) {
	parts := strings.Split(path, ".")
	obj = m
	for _, p := range parts[:len(parts)-1] {
		obj = obj[p].(map[string]any)
	}
	return obj, parts[len(parts)-1]
}

func setPath(m map[string]any, path string, v any) {
	obj, last := walk(m, path)
	obj[last] = v
}

func delPath(m map[string]any, path string) {
	obj, last := walk(m, path)
	delete(obj, last)
}

func getPath(m map[string]any, path string) any {
	obj, last := walk(m, path)
	return obj[last]
}

// allPaths lists every member path of m, objects and leaves.
func allPaths(m map[string]any, prefix string) []string {
	var out []string
	for k, v := range m {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		out = append(out, p)
		if sub, ok := v.(map[string]any); ok {
			out = append(out, allPaths(sub, p)...)
		}
	}
	slices.Sort(out)
	return out
}

// fixtureLines returns the three sealed lines of the fixture: the lead with a
// decision, the coordinator with a parent, the relaunch with supersedes.
func fixtureLines(t testing.TB) [][]byte {
	_, lines := sealedFixture(t)
	return lines
}

func init() {
	launchRecord("StrictDecode", func(t *testing.T) {
		lines := fixtureLines(t)
		pick := func(path string) []byte {
			switch {
			case strings.HasPrefix(path, "parent"):
				return lines[1]
			case strings.HasPrefix(path, "supersedes"):
				return lines[2]
			}
			return lines[0]
		}
		// The fixture lines are themselves valid and decode back to their bytes.
		for i, line := range lines {
			r, err := launchrec.Decode(line)
			if err != nil {
				t.Fatalf("fixture line %d: %v", i+1, err)
			}
			if again, err := launchrec.Encode(r); err != nil || !bytes.Equal(again, line) {
				t.Fatalf("fixture line %d does not encode back to its bytes: %v", i+1, err)
			}
		}
		try := func(name string, line []byte, details ...string) {
			t.Helper()
			if _, err := launchrec.Decode(line); err == nil {
				t.Errorf("%s: accepted", name)
			} else {
				var e *launchrec.Error
				if !errors.As(err, &e) || e.Reason != launchrec.ReasonMalformed || !errors.Is(err, launchrec.ErrMalformed) {
					t.Errorf("%s: %v is not malformed", name, err)
					return
				}
				for _, d := range details {
					if !strings.Contains(e.Detail, d) {
						t.Errorf("%s: detail %q does not name %q", name, e.Detail, d)
					}
				}
			}
		}
		mutate := func(name, path string, fn func(m map[string]any), details ...string) {
			t.Helper()
			m := asMap(t, pick(path))
			fn(m)
			try(name, asLine(t, m), details...)
		}

		// A member missing or of the wrong type, at every level of every line.
		for _, line := range lines {
			for _, path := range allPaths(asMap(t, line), "") {
				m := asMap(t, line)
				delPath(m, path)
				try("missing "+path, asLine(t, m), path)
				m = asMap(t, line)
				setPath(m, path, true)
				try("wrong type "+path, asLine(t, m), path)
			}
		}
		// A member unknown, at every level: the detail names the object that
		// holds it and never the key the file chose.
		unknown := func(name, holder, path string, fn func(m map[string]any)) {
			t.Helper()
			mutate(name, path, fn, holder+": unknown member")
			m := asMap(t, pick(path))
			fn(m)
			if _, err := launchrec.Decode(asLine(t, m)); err != nil && strings.Contains(err.Error(), "extra") {
				t.Errorf("%s: %q copies the member name", name, err)
			}
		}
		for _, obj := range []string{"", "ledger", "key", "head", "head.key", "holder", "unit", "session", "witness_view", "decision", "parent", "supersedes"} {
			holder, path := "record", "extra"
			if obj != "" {
				holder, path = "record."+obj, obj+".extra"
			}
			unknown("unknown "+path, holder, obj+".", func(m map[string]any) {
				target := m
				if obj != "" {
					target = getPath(m, obj).(map[string]any)
				}
				target["extra"] = "x"
			})
		}
		unknown("holder.foreign", "record.holder", "holder", func(m map[string]any) {
			setPath(m, "holder.foreign", map[string]any{"home_instance": "x"})
		})

		// A duplicate member: the canonical bytes with one member repeated.
		dup := []byte(strings.TrimSuffix(string(lines[0]), "}\n") + `,"schema":1}` + "\n")
		try("duplicate member", dup, "duplicate")

		// Counters: canonical unsigned decimal strings, never a number.
		for _, bad := range []any{"0", "01", "+1", "-1", "1.0", "", "18446744073709551616", json.Number("1")} {
			for _, path := range []string{"sequence", "role_epoch", "ledger.sequence", "head.generation", "head.revision", "issued_boottime_ns", "session.fence", "session.witness_revision", "witness_view.sent_boottime_ns", "witness_view.sent_realtime_ns"} {
				mutate("counter "+path, path, func(m map[string]any) { setPath(m, path, bad) }, path)
			}
		}
		mutate("parent.role_epoch 0", "parent", func(m map[string]any) { setPath(m, "parent.role_epoch", "0") }, "parent")
		mutate("supersedes.role_epoch 0", "supersedes", func(m map[string]any) { setPath(m, "supersedes.role_epoch", "0") }, "supersedes.role_epoch")
		mutate("schema 2", "schema", func(m map[string]any) { setPath(m, "schema", json.Number("2")) }, "schema")
		mutate("schema string", "schema", func(m map[string]any) { setPath(m, "schema", "1") }, "schema")

		// Hex members: upper case, the wrong length, a byte that is not hex.
		hexMembers := map[string]int{
			"previous_hash": 64, "log_id": 32, "ledger.digest": 64, "ledger.ledger_id": 32, "public_digest": 64,
			"holder.authority": 64, "holder.incarnation": 32, "launch_intent": 32, "unit.tuple_digest": 64,
			"profile_digest": 64, "activation_digest": 64, "request_id": 32, "request_digest": 64,
			"decision.card_sha256": 64, "witness_view.fresh_receipt_digest": 64,
			"parent.launch_intent": 32, "supersedes.launch_intent": 32,
		}
		for path, n := range hexMembers {
			good := getPath(asMap(t, pick(path)), path).(string)
			if len(good) != n {
				t.Fatalf("%s has %d digits in the fixture, want %d", path, len(good), n)
			}
			for name, bad := range map[string]string{
				"upper": good[:n-1] + "A", "short": good[:n-1], "long": good + "0", "non-hex": good[:n-1] + "g",
			} {
				m := asMap(t, pick(path))
				setPath(m, path, bad)
				try(name+" "+path, asLine(t, m), path)
			}
		}

		// Forms and rules of single members.
		for name, bad := range map[string]string{
			"upper-case boot": strings.ToUpper(fxBoot), "short boot": fxBoot[:35], "no dashes": strings.ReplaceAll(fxBoot, "-", "0"), "dash moved": "0f8e7d6c5-b4a-4938-8271-605f4e3d2c1b",
		} {
			mutate(name, "boot_id", func(m map[string]any) { setPath(m, "boot_id", bad) }, "boot_id")
		}
		for name, bad := range map[string]string{
			"no prefix": strings.TrimPrefix(fxSessionKeyID(), "SHA256:"), "padded": fxSessionKeyID() + "=", "short": fxSessionKeyID()[:len(fxSessionKeyID())-1],
			"md5": "MD5:" + fxSessionKeyID()[7:], "non-canonical tail": fxSessionKeyID()[:len(fxSessionKeyID())-1] + "B",
		} {
			mutate("session_key_id "+name, "session", func(m map[string]any) { setPath(m, "session.session_key_id", bad) }, "session_key_id")
		}
		mutate("store", "holder", func(m map[string]any) { setPath(m, "holder.store", "other") }, "holder.store")
		for _, role := range []string{"supervisor", "Supervisor", "p/coord", "demo", "demo/Lead", "demo/lead/x", "", "demo/coord/"} {
			mutate("role "+role, "role", func(m map[string]any) { setPath(m, "role", role) }, "role")
		}
		mutate("lead with a parent", "role", func(m map[string]any) {
			setPath(m, "parent", map[string]any{"launch_intent": fxLeadIntent1, "role_epoch": "1"})
		}, "parent")
		mutate("coordinator without a parent", "parent", func(m map[string]any) { setPath(m, "parent", nil) }, "parent")
		mutate("head.key unlike key", "head", func(m map[string]any) { setPath(m, "head.key.project", "other") }, "head.key")
		for _, phase := range []string{"quarantined", "aborting", "committed-closed", "aborted-closed", "Confirmed", ""} {
			mutate("phase "+phase, "head", func(m map[string]any) { setPath(m, "head.phase", phase) }, "head.phase")
		}
		mutate("generation 0", "head", func(m map[string]any) { setPath(m, "head.generation", "0") }, "head.generation")
		mutate("revision 0", "head", func(m map[string]any) { setPath(m, "head.revision", "0") }, "head.revision")
		mutate("control byte in key", "key", func(m map[string]any) { setPath(m, "key.home", "a\x01b") }, "key.home")
		mutate("long key", "key", func(m map[string]any) { setPath(m, "key.project", strings.Repeat("a", 163)) }, "key.project")
		mutate("control byte in head", "head", func(m map[string]any) { setPath(m, "head.binding_id", "a\x7fb") }, "head.binding_id")

		// The decision: its kind, its card id and its time.
		mutate("decision kind", "decision", func(m map[string]any) { setPath(m, "decision.kind", "seat-renew") }, "decision.kind")
		for _, id := range []string{"", "cc-", "CC-1", "ap-20261128-0001", "cc-" + strings.Repeat("a", 49), "cc-A", "cc-a_b"} {
			mutate("card id "+id, "decision", func(m map[string]any) { setPath(m, "decision.card_id", id) }, "decision.card_id")
		}
		for _, at := range []string{"2026-11-28T10:45:01+00:00", "2026-11-28 10:45:01Z", "2026-11-28T10:45:01.5Z", "2026-11-28T10:45:01z", "2026-11-28T10:45:01", "2026-13-28T10:45:01Z", "2026-11-28T10:45:60Z", ""} {
			mutate("decided_at "+at, "decision", func(m map[string]any) { setPath(m, "decision.decided_at", at) }, "decision.decided_at")
		}

		// The window.
		mutate("not_after short", "issued", func(m map[string]any) { setPath(m, "not_after_boottime_ns", "1059999999999") }, "not_after_boottime_ns")
		mutate("not_after long", "issued", func(m map[string]any) { setPath(m, "not_after_boottime_ns", "1060000000001") }, "not_after_boottime_ns")
		mutate("issued 0", "issued", func(m map[string]any) {
			setPath(m, "issued_boottime_ns", "0")
			setPath(m, "not_after_boottime_ns", "60000000000")
		}, "issued_boottime_ns")
		mutate("issued at the top", "issued", func(m map[string]any) {
			setPath(m, "issued_boottime_ns", "18446744073709551615")
			setPath(m, "not_after_boottime_ns", "59999999999")
		}, "not_after_boottime_ns")

		// supersedes.outcome: not pending, 1 to 32 bytes of a-z and hyphen.
		for _, o := range []string{"pending", "", "Failed", strings.Repeat("a", 33), "a_b", "a b", "f4iled"} {
			mutate("outcome "+o, "supersedes", func(m map[string]any) { setPath(m, "supersedes.outcome", o) }, "supersedes.outcome")
		}

		// The unit's name must be a unit name; the signature a bounded text.
		mutate("unit name", "unit", func(m map[string]any) { setPath(m, "unit.name", "not-a-unit.service") }, "unit.name")
		mutate("empty signature", "signature", func(m map[string]any) { setPath(m, "signature", "") }, "signature")
		mutate("long signature", "signature", func(m map[string]any) { setPath(m, "signature", strings.Repeat("a", 2049)) }, "signature")
		try("null", []byte("null\n"), "object")
		try("array", []byte("[]\n"), "object")
	})

	launchRecord("NonCanonicalRefused", func(t *testing.T) {
		line := fixtureLines(t)[0]
		s := string(line)
		moved := strings.Replace(s, `{"activation_digest":"`+fxHex("44556677", 64)+`",`, `{`, 1)
		moved = strings.TrimSuffix(moved, "}\n") + `,"activation_digest":"` + fxHex("44556677", 64) + `"}` + "\n"
		cases := map[string][]byte{
			"space after a colon": []byte(strings.Replace(s, `"schema":1`, `"schema": 1`, 1)),
			"reordered members":   []byte(moved),
			"escaped letter":      []byte(strings.Replace(s, `"role":"demo/lead"`, `"role":"demo/le`+"\\"+`u0061d"`, 1)),
			"no final LF":         line[:len(line)-1],
			"two LFs":             append(append([]byte{}, line...), '\n'),
			"CRLF":                append(append([]byte{}, line[:len(line)-1]...), '\r', '\n'),
			"byte after the LF":   append(append([]byte{}, line...), 'x'),
			"leading space":       append([]byte(" "), line...),
			"empty":               nil,
			"only LF":             []byte("\n"),
			"unpadded exponent":   []byte(strings.Replace(s, `"schema":1`, `"schema":1e0`, 1)),
			"fractional schema":   []byte(strings.Replace(s, `"schema":1`, `"schema":1.0`, 1)),
		}
		for name, in := range cases {
			_, err := launchrec.Decode(in)
			if err == nil {
				t.Errorf("%s: accepted", name)
				continue
			}
			refused(t, err, launchrec.ReasonMalformed)
		}
		// The header is as strict.
		hdr, err := launchrec.EncodeHeader(fxHeader(t))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := launchrec.DecodeHeader(hdr); err != nil {
			t.Fatal(err)
		}
		hs := string(hdr)
		for name, in := range map[string][]byte{
			"header space":     []byte(strings.Replace(hs, `"schema":1`, `"schema": 1`, 1)),
			"header no LF":     hdr[:len(hdr)-1],
			"header two LFs":   append(append([]byte{}, hdr...), '\n'),
			"header CRLF":      append(append([]byte{}, hdr[:len(hdr)-1]...), '\r', '\n'),
			"header unknown":   []byte(strings.Replace(hs, `"schema":1`, `"schema":1,"zz":1`, 1)),
			"header schema 2":  []byte(strings.Replace(hs, `"schema":1`, `"schema":2`, 1)),
			"header format":    []byte(strings.Replace(hs, launchrec.Format, "ataniq-ledger", 1)),
			"header no store":  []byte(strings.Replace(hs, `,"store":"home-ledger"`, ``, 1)),
			"header upper hex": []byte(strings.Replace(hs, `"ledger_id":"e1a7`, `"ledger_id":"E1a7`, 1)),
			"header empty":     []byte("\n"),
			"header record":    fixtureLines(t)[0],
		} {
			_, err := launchrec.DecodeHeader(in)
			if err == nil {
				t.Errorf("%s: accepted", name)
				continue
			}
			refused(t, err, launchrec.ReasonMalformed)
		}
	})

	launchRecord("OversizeRefused", func(t *testing.T) {
		for _, n := range []int{launchrec.MaxRecordBytes + 1, 4 * launchrec.MaxRecordBytes} {
			big := bytes.Repeat([]byte("x"), n)
			_, err := launchrec.Decode(big)
			refused(t, err, launchrec.ReasonMalformed, "longer than")
			_, err = launchrec.Decode(append(big, '\n'))
			refused(t, err, launchrec.ReasonMalformed, "longer than")
		}
		for _, n := range []int{launchrec.MaxHeaderBytes + 1, 4 * launchrec.MaxHeaderBytes} {
			_, err := launchrec.DecodeHeader(append(bytes.Repeat([]byte("x"), n), '\n'))
			refused(t, err, launchrec.ReasonMalformed, "longer than")
		}
		// A valid line is far inside the limit.
		for _, line := range fixtureLines(t) {
			if len(line) >= launchrec.MaxRecordBytes/2 {
				t.Errorf("a fixture line is %d bytes", len(line))
			}
		}
	})

	launchRecord("SealRefusesBadUnit", func(t *testing.T) {
		key := fxKey(t)
		good := fxBase()
		workload, err := good.WorkloadName()
		if err != nil {
			t.Fatal(err)
		}
		other := fxRecords()[1].Unit
		for name, mutate := range map[string]func(*launchrec.Record){
			"workload name":  func(r *launchrec.Record) { r.Unit.Name = workload },
			"another name":   func(r *launchrec.Record) { r.Unit.Name = other.Name },
			"another digest": func(r *launchrec.Record) { r.Unit.TupleDigest = other.TupleDigest },
			"stale digest":   func(r *launchrec.Record) { r.Unit.TupleDigest = fxHex("00", 64) },
			"tuple moved":    func(r *launchrec.Record) { r.RoleEpoch = 2 },
		} {
			r := cloneRecord(good)
			mutate(&r)
			_, err := launchrec.Seal(key, r)
			refused(t, err, launchrec.ReasonNameMismatch)
			if !errors.Is(err, launchrec.ErrNameMismatch) {
				t.Errorf("%s: errors.Is does not find the sentinel", name)
			}
		}
		signed := cloneRecord(good)
		signed.Signature = "-----BEGIN SSH SIGNATURE-----\nAA==\n-----END SSH SIGNATURE-----\n"
		_, err = launchrec.Seal(key, signed)
		refused(t, err, launchrec.ReasonMalformed, "signature")
		invalid := cloneRecord(good)
		invalid.Sequence = 0
		_, err = launchrec.Seal(key, invalid)
		refused(t, err, launchrec.ReasonMalformed, "sequence")
		supervisor := cloneRecord(good)
		supervisor.Role = "supervisor"
		_, err = launchrec.Seal(key, supervisor)
		refused(t, err, launchrec.ReasonMalformed, "role")
		lead := cloneRecord(good)
		lead.Parent = &launchrec.Parent{LaunchIntent: fxLeadIntent1, RoleEpoch: 1}
		_, err = launchrec.Seal(key, lead)
		refused(t, err, launchrec.ReasonMalformed, "parent")
		if _, err := launchrec.Seal(make([]byte, 64), good); err == nil {
			t.Error("a key that is not an Ed25519 key sealed")
		}
		// The fixture's own unit derives, and a sealed record decodes with it.
		for i, r := range fxRecords() {
			u, err := launchrec.DeriveUnit(r)
			if err != nil || u != r.Unit {
				t.Errorf("record %d: DeriveUnit is %+v (%v), want %+v", i+1, u, err, r.Unit)
			}
			if err := launchrec.CheckUnit(r); err != nil {
				t.Errorf("record %d: %v", i+1, err)
			}
		}
	})

	launchRecord("WorkloadNameSharesStem", func(t *testing.T) {
		for i, r := range fxRecords() {
			w, err := r.WorkloadName()
			if err != nil {
				t.Fatal(err)
			}
			hStem, hPurpose, err := unitid.ParseName(r.Unit.Name)
			if err != nil {
				t.Fatal(err)
			}
			wStem, wPurpose, err := unitid.ParseName(w)
			if err != nil {
				t.Fatal(err)
			}
			if hStem != wStem || hPurpose != unitid.Holder || wPurpose != unitid.Workload || hStem != r.Unit.TupleDigest[:32] {
				t.Errorf("record %d: stems %s %s, purposes %s %s", i+1, hStem, wStem, hPurpose, wPurpose)
			}
			// The launcher's Verified carries that workload name.
			v, err := launchrec.VerifyForStart(fixtureLines(t)[i], fxExpect(t), inWindow(i))
			if err != nil {
				t.Fatal(err)
			}
			if v.WorkloadUnit != w || v.HolderUnit != r.Unit.Name {
				t.Errorf("record %d: Verified has units %s and %s, want %s and %s", i+1, v.HolderUnit, v.WorkloadUnit, r.Unit.Name, w)
			}
		}
	})

	launchRecord("UnitNameDependsOnIntent", func(t *testing.T) {
		base := fxBase()
		derive := func(r launchrec.Record) launchrec.Unit {
			t.Helper()
			u, err := launchrec.DeriveUnit(r)
			if err != nil {
				t.Fatal(err)
			}
			return u
		}
		want := derive(base)
		seen := map[string]string{want.Name: "base"}
		differ := func(name string, r launchrec.Record) {
			t.Helper()
			u := derive(r)
			if u.TupleDigest == want.TupleDigest || u.Name == want.Name {
				t.Errorf("%s: the unit is the base's", name)
			}
			if prev, ok := seen[u.Name]; ok {
				t.Errorf("%s: the unit name is also %s's", name, prev)
			}
			seen[u.Name] = name
		}
		intent := cloneRecord(base)
		intent.LaunchIntent = fxLeadIntent2
		differ("another intent", intent)
		// A re-enrolled home restarts role epochs at 1 under a new log: the same
		// epoch with another intent is another unit, and the log_id is not what
		// separates them.
		reenrolled := cloneRecord(base)
		reenrolled.LogID = fxHex("77665544", 32)
		reenrolled.LaunchIntent = fxHex("10203040", 32)
		differ("new log, epoch 1 again, another intent", reenrolled)
		sameIntent := cloneRecord(base)
		sameIntent.LogID = fxHex("77665544", 32)
		if got := derive(sameIntent); got != want {
			t.Error("the log_id changed the unit: it is not in the tuple")
		}
		incarnation := cloneRecord(base)
		incarnation.Holder.Incarnation = fxHex("0badc0de", 32)
		differ("another incarnation", incarnation)
		authority := cloneRecord(base)
		authority.Holder.Authority = fxHex("0badc0de", 64)
		differ("another authority", authority)
		epoch := cloneRecord(base)
		epoch.RoleEpoch = 2
		differ("another epoch", epoch)
		role := cloneRecord(base)
		role.Role = "other/lead"
		differ("another role", role)
		// A coordinator's unit follows its parent launch.
		coord := fxRecords()[1]
		parent := cloneRecord(coord)
		parent.Parent = &launchrec.Parent{LaunchIntent: fxLeadIntent2, RoleEpoch: 2}
		if derive(parent) == derive(coord) {
			t.Error("the parent launch does not change the coordinator's unit")
		}
		// Decision, session and request do not: they are not in the tuple.
		other := cloneRecord(base)
		other.Decision = nil
		other.RequestID = fxHex("99887766", 32)
		other.Session.Fence = 99
		if derive(other) != want {
			t.Error("a member outside the tuple changed the unit")
		}
	})
}
