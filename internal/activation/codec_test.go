package activation

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/wire"
)

func init() {
	register("GoldenRecord", func(t *testing.T) {
		pending := make(pendingGoldens)
		file := fixtureFile(t)
		pending.check(t, "record.json", file)
		key := signerKey(t)
		pin := pinFor(key.Public().(ed25519.PublicKey))
		sig := signRecord(t, key, Namespace, file)
		pending.check(t, "activation-signers", pin)
		pending.check(t, "record.json.sig", []byte(sig))
		if !*update {
			got, err := Decode(readFixture(t, "record.json"))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, fixtureRecord()) {
				t.Fatalf("decoded %+v", got)
			}
			if d := Digest(file); d != goldenDigest {
				t.Fatalf("digest %s, want %s", d, goldenDigest)
			}
		}
		// The signature is Ed25519 (deterministic), and the golden pin accepts it.
		v, err := Verify(file, sig, pin)
		if err != nil || v.Digest != goldenDigest || !reflect.DeepEqual(v.Record, fixtureRecord()) || v.KeyID != wire.KeyID(key.Public().(ed25519.PublicKey)) {
			t.Fatalf("golden signature: %v", err)
		}
		// The digest is the one definition: namespace, NUL, exact bytes.
		sum := sha256.Sum256(append([]byte(Namespace+"\x00"), file...))
		if Digest(file) != hex.EncodeToString(sum[:]) {
			t.Fatal("digest is not SHA-256 of the namespace, a NUL byte and the file")
		}
		if again, err := Encode(mustDecode(t, file)); err != nil || !bytes.Equal(again, file) {
			t.Fatal("decoding then encoding changed the bytes", err)
		}
		pending.flush(t)
	})

	register("StrictDecode", func(t *testing.T) {
		file := fixtureFile(t)
		tree := parseTree(t, file)
		all := nodes(tree, nil)
		t.Run("Unknown", func(t *testing.T) {
			objects := []loc{nil}
			for _, p := range all {
				if _, ok := get(tree, p).(map[string]any); ok {
					objects = append(objects, p)
				}
			}
			if len(objects) < 10 {
				t.Fatalf("found %d objects", len(objects))
			}
			for _, o := range objects {
				b := mutate(t, func(root any) {
					get(root, o).(map[string]any)["zzz"] = "x"
				})
				// The refusal names the object that holds the member, never the
				// member: a name of the file is content, not schema.
				where := o.String()
				if where == "" {
					where = "record"
				}
				wantInvalid(t, b, where+": unknown member", "zzz")
			}
			// A name that looks like an approval, or like a secret, is not copied.
			for _, name := range []string{"approve-token-0123456789", "APPROVE", "secret=hunter2"} {
				for _, o := range []loc{nil, {"home"}, {"scope", 0}} {
					b := mutate(t, func(root any) { get(root, o).(map[string]any)[name] = "x" })
					wantInvalid(t, b, ": unknown member", name)
					if _, err := Decode(b); strings.Contains(err.Error(), name) {
						t.Fatalf("%v holds the member name", err)
					}
				}
			}
		})
		t.Run("Missing", func(t *testing.T) {
			n := 0
			for _, p := range all {
				if _, ok := p[len(p)-1].(string); !ok {
					continue
				}
				n++
				b := mutate(t, func(root any) { set(root, p, nil, true) })
				wantInvalid(t, b, p.String(), "")
			}
			if n < 40 {
				t.Fatalf("tried %d members", n)
			}
		})
		t.Run("WrongType", func(t *testing.T) {
			for _, p := range all {
				b := mutate(t, func(root any) { set(root, p, true, false) })
				wantInvalid(t, b, p.String(), "")
			}
		})
		t.Run("Duplicate", func(t *testing.T) {
			s := string(file)
			dup := strings.Replace(s, `"format":"`+Format+`"`, `"format":"`+Format+`","format":"`+Format+`"`, 1)
			if dup == s {
				t.Fatal("fixture has no format member")
			}
			wantInvalid(t, []byte(dup), "duplicate member", "format")
			dup = strings.Replace(s, `"store":"home-store"`, `"store":"home-store","store":"home-store"`, 1)
			wantInvalid(t, []byte(dup), "duplicate member", "store")
			// The name of a duplicated member is not copied, whatever it is.
			for _, name := range []string{"approve-token-0123456789", "APPROVE", "secret=hunter2"} {
				raw := []byte(`{"` + name + `":1,"` + name + `":2}` + "\n")
				wantInvalid(t, raw, "duplicate member", name)
			}
		})
		t.Run("Counters", func(t *testing.T) {
			for _, key := range []loc{{"activation_epoch"}, {"witness", "slot_epoch"}} {
				for _, bad := range []any{"0", "01", "+1", "1.0", "-1", "", " 1", "1 ", "18446744073709551616", "0x1", json.Number("1")} {
					b := mutate(t, func(root any) { set(root, key, bad, false) })
					wantInvalid(t, b, key.String(), "")
				}
				// The largest counter is accepted.
				b := mutate(t, func(root any) { set(root, key, "18446744073709551615", false) })
				if _, err := Decode(b); err != nil {
					t.Fatalf("%s: %v", key, err)
				}
			}
		})
		t.Run("SchemaFormatPhase", func(t *testing.T) {
			for _, c := range []struct {
				key loc
				bad any
			}{
				{loc{"schema"}, json.Number("2")}, {loc{"schema"}, json.Number("0")}, {loc{"schema"}, "1"},
				{loc{"phase"}, json.Number("0")}, {loc{"phase"}, json.Number("3")}, {loc{"phase"}, "1"},
				{loc{"format"}, "ataniq-witness-activation"}, {loc{"format"}, ""},
			} {
				b := mutate(t, func(root any) { set(root, c.key, c.bad, false) })
				wantInvalid(t, b, c.key.String(), "")
			}
			for _, bad := range []string{`1.5`, `1e0`, `1.0`, `-0`} {
				b := bytes.Replace(file, []byte(`"schema":1`), []byte(`"schema":`+bad), 1)
				wantInvalid(t, b, "", "")
			}
		})
		t.Run("Hex", func(t *testing.T) {
			hexes := []loc{
				{"instance", "authority"}, {"instance", "incarnation"}, {"home", "ledger_id"}, {"home", "incarnation"},
				{"witness", "public_key_sha256"}, {"scope", 0, "home"}, {"scope", 2, "home"}, {"builds", "ataniqd"},
				{"builds", "ataniq-holder"}, {"builds", "ataniq-launcher"}, {"builds", "ataniq-probe"},
				{"builds", "ataniq-hook"}, {"builds", "ataniq-home"}, {"profile_digests", 0}, {"profile_digests", 1},
				{"report_digest"},
			}
			for _, p := range hexes {
				v := get(tree, p).(string)
				upper := strings.Replace(v, "a", "A", 1)
				if upper == v {
					upper = strings.Replace(v, "b", "B", 1)
				}
				if upper == v {
					upper = strings.Replace(v, "c", "C", 1)
				}
				if upper == v {
					t.Fatalf("%s has no letter to upper-case", p)
				}
				for _, bad := range []string{upper, v[1:], v + "0", v[:len(v)-1] + "g", v[:len(v)-1] + "-", ""} {
					b := mutate(t, func(root any) { set(root, p, bad, false) })
					wantInvalid(t, b, p.String(), bad)
				}
			}
		})
		t.Run("Text", func(t *testing.T) {
			long := strings.Repeat("x", assignment.MaxReferenceBytes+1)
			okLong := strings.Repeat("x", assignment.MaxReferenceBytes)
			for _, p := range []loc{{"home", "store"}, {"witness", "slot", "witness"}, {"witness", "slot", "authority"}, {"witness", "slot", "store"}} {
				for _, bad := range []string{"", long, "a\tb", "a\x7fb", "café", "a\nb"} {
					b := mutate(t, func(root any) { set(root, p, bad, false) })
					wantInvalid(t, b, p.String(), "")
				}
				// A space and the longest identifier are accepted.
				for _, good := range []string{okLong, "a b"} {
					b := mutate(t, func(root any) { set(root, p, good, false) })
					if _, err := Decode(b); err != nil {
						t.Fatalf("%s: %v", p, err)
					}
				}
			}
			for _, p := range []loc{{"providers", 0, "pack"}, {"providers", 0, "build"}} {
				for _, bad := range []string{"", strings.Repeat("x", 129), "a b", "a\x7f", "é"} {
					b := mutate(t, func(root any) { set(root, p, bad, false) })
					wantInvalid(t, b, p.String(), "")
				}
			}
			// The first provider's pack must stay the smallest for the good case.
			b := mutate(t, func(root any) { set(root, loc{"providers", 1, "build"}, strings.Repeat("x", 128), false) })
			if _, err := Decode(b); err != nil {
				t.Fatal(err)
			}
		})
		t.Run("Release", func(t *testing.T) {
			for _, bad := range []string{"", "A", "1_0", "a b", strings.Repeat("a", 65), "é"} {
				b := mutate(t, func(root any) { set(root, loc{"builds", "release"}, bad, false) })
				wantInvalid(t, b, "builds.release", "")
			}
			for _, good := range []string{"a", "0.0.14", "1-rc.2", strings.Repeat("a", 64)} {
				b := mutate(t, func(root any) { set(root, loc{"builds", "release"}, good, false) })
				if _, err := Decode(b); err != nil {
					t.Fatalf("%q: %v", good, err)
				}
			}
		})
		t.Run("KeyID", func(t *testing.T) {
			good := fixtureRecord().Home.KeyID
			for _, bad := range []string{
				"", good[len("SHA256:"):], "SHA512:" + good[7:], "sha256:" + good[7:], good + "A", good[:len(good)-1],
				"SHA256:" + strings.Repeat("A", 43) + "=", "SHA256:" + good[7:len(good)-1] + "B", "SHA256:" + good[7:len(good)-1] + "*",
				"SHA256:" + strings.Repeat("-", 43),
			} {
				b := mutate(t, func(root any) { set(root, loc{"home", "key_id"}, bad, false) })
				wantInvalid(t, b, "home.key_id", "")
			}
		})
		t.Run("SignedAt", func(t *testing.T) {
			for _, bad := range []string{
				"", "2026-01-02T03:04:05+00:00", "2026-01-02 03:04:05Z", "2026-13-02T03:04:05Z", "2026-01-02T03:04:05.5Z",
				"2026-02-30T03:04:05Z", "2026-01-02T03:04:60Z", "2026-01-02t03:04:05z", "2026-1-2T3:4:5Z", "2026-01-02T24:00:00Z",
				"2026-01-02T03:04:05", "2026-01-02T03:04:05Z ", "20260102T030405Z",
			} {
				b := mutate(t, func(root any) { set(root, loc{"signed_at"}, bad, false) })
				wantInvalid(t, b, "signed_at", "")
			}
		})
		t.Run("Lists", func(t *testing.T) {
			homeAt := func(i int) string { return fmt.Sprintf("%064x", i+1) }
			digestAt := func(i int) string { return fmt.Sprintf("%064x", i+1) }
			for _, c := range []struct {
				key   string
				max   int
				entry func(i int) any
			}{
				{"scope", MaxScope, func(i int) any { return map[string]any{"home": homeAt(i), "project": "p"} }},
				{"profile_digests", 64, func(i int) any { return digestAt(i) }},
				{"providers", 64, func(i int) any { return map[string]any{"pack": fmt.Sprintf("p%03d", i), "build": "b"} }},
			} {
				mk := func(n int) []any {
					l := make([]any, n)
					for i := range l {
						l[i] = c.entry(i)
					}
					return l
				}
				install := func(l []any) []byte {
					return mutate(t, func(root any) { root.(map[string]any)[c.key] = l })
				}
				// Sorted lists at their bounds are accepted.
				for _, n := range []int{1, c.max} {
					if _, err := Decode(install(mk(n))); err != nil {
						t.Fatalf("%s with %d entries: %v", c.key, n, err)
					}
				}
				wantInvalid(t, install([]any{}), c.key, "")
				wantInvalid(t, install(mk(c.max+1)), c.key, "")
				swapped := mk(3)
				swapped[0], swapped[1] = swapped[1], swapped[0]
				wantInvalid(t, install(swapped), c.key+"[1]", "")
				dup := mk(3)
				dup[2] = dup[1]
				wantInvalid(t, install(dup), c.key+"[2]", "")
			}
			// Providers sort by pack, then build; scope by home, then project.
			ok := func(key string, l ...any) []byte {
				return mutate(t, func(root any) { root.(map[string]any)[key] = l })
			}
			pv := func(pack, build string) any { return map[string]any{"pack": pack, "build": build} }
			sc := func(home, project string) any { return map[string]any{"home": home, "project": project} }
			if _, err := Decode(ok("providers", pv("a", "1"), pv("a", "2"), pv("b", "1"))); err != nil {
				t.Fatal(err)
			}
			wantInvalid(t, ok("providers", pv("a", "2"), pv("a", "1")), "providers[1]", "")
			wantInvalid(t, ok("providers", pv("a", "1"), pv("a", "1")), "providers[1]", "")
			h1, h2 := homeAt(0), homeAt(1)
			if _, err := Decode(ok("scope", sc(h1, "a"), sc(h1, "b"), sc(h2, "a"))); err != nil {
				t.Fatal(err)
			}
			wantInvalid(t, ok("scope", sc(h1, "b"), sc(h1, "a")), "scope[1]", "")
			wantInvalid(t, ok("scope", sc(h2, "a"), sc(h1, "b")), "scope[1]", "")
		})
		t.Run("EncodeRefusesWhatDecodeRefuses", func(t *testing.T) {
			r := fixtureRecord()
			r.Phase = 3
			if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v", err)
			}
			r = fixtureRecord()
			r.ActivationEpoch = 0
			if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v", err)
			}
			r = fixtureRecord()
			r.Scope = nil
			if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v", err)
			}
			r = fixtureRecord()
			r.Format = "x"
			if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v", err)
			}
		})
	})

	register("NonCanonicalRefused", func(t *testing.T) {
		file := fixtureFile(t)
		body := file[:len(file)-1]
		s := string(body)
		replaced := func(old, new string) []byte {
			if !strings.Contains(s, old) {
				t.Fatalf("fixture has no %q", old)
			}
			return []byte(strings.Replace(s, old, new, 1) + "\n")
		}
		// The first member in order is "activation_epoch" (RFC 8785 sorts keys).
		for name, b := range map[string][]byte{
			"space after colon":  replaced(`"phase":1`, `"phase": 1`),
			"space after comma":  replaced(`"phase":1,`, `"phase":1, `),
			"space before value": replaced(`:"home-store"`, `: "home-store"`),
			"members reordered":  []byte(`{"format":"` + Format + `",` + strings.Replace(s[1:], `"format":"`+Format+`",`, "", 1) + "\n"),
			"escaped a":          replaced(`"alpha"`, `"\u0061lpha"`),
			"escaped slash":      replaced(`"home-store"`, `"home\/store"`),
			"no final LF":        body,
			"two LFs":            append(bytes.Clone(file), '\n'),
			"LF in the middle":   replaced(`"phase":1,`, "\"phase\":1,\n"),
			"CRLF":               append(bytes.Clone(body), '\r', '\n'),
			"CR in the middle":   replaced(`"phase":1,`, "\"phase\":1,\r"),
			"byte after LF":      append(bytes.Clone(file), 'x'),
			"leading byte":       append([]byte{' '}, file...),
			"BOM":                append([]byte("\xef\xbb\xbf"), file...),
			"exponent number":    replaced(`"phase":1`, `"phase":1e0`),
			"empty":              nil,
			"only LF":            []byte("\n"),
			"not JSON":           []byte("x\n"),
			"array":              []byte("[]\n"),
			"null":               []byte("null\n"),
			"string":             []byte("\"x\"\n"),
			"trailing comma":     []byte(s[:len(s)-1] + ",}\n"),
			"unpaired surrogate": replaced(`"home-store"`, `"\ud800"`),
			"invalid UTF-8":      replaced(`"home-store"`, "\"home-\xffstore\""),
			"lower-case unicode": replaced(`"home-store"`, `"home-é"`),
		} {
			t.Run(name, func(t *testing.T) { wantInvalid(t, b, "", "") })
		}
		// The fixture itself is canonical, so the rows above prove the rules.
		if _, err := Decode(file); err != nil {
			t.Fatal(err)
		}
	})

	register("OversizeRefused", func(t *testing.T) {
		wantInvalid(t, bytes.Repeat([]byte("x"), MaxRecordBytes+1), "file", "")
		wantInvalid(t, append(fixtureFile(t), bytes.Repeat([]byte(" "), MaxRecordBytes)...), "file", "")
		// A file of exactly the limit decodes: pad the providers' builds.
		r := fixtureRecord()
		r.Scope = r.Scope[:0]
		for i := 0; i < MaxScope; i++ {
			r.Scope = append(r.Scope, Scope{Home: fmt.Sprintf("%064x", i+1), Project: "padding-project-name"})
		}
		r.Providers = nil
		for i := 0; i < 64; i++ {
			r.Providers = append(r.Providers, Provider{Pack: fmt.Sprintf("pack-%03d", i), Build: "b"})
		}
		file, err := Encode(r)
		if err != nil {
			t.Fatal(err)
		}
		need := MaxRecordBytes - len(file)
		for i := 0; need > 0; i = (i + 1) % len(r.Providers) {
			if len(r.Providers[i].Build) < maxProviderLen {
				r.Providers[i].Build += "b"
				need--
			}
		}
		file, err = Encode(r)
		if err != nil || len(file) != MaxRecordBytes {
			t.Fatalf("padded to %d bytes: %v", len(file), err)
		}
		if got, err := Decode(file); err != nil || len(got.Providers) != 64 {
			t.Fatalf("a file of exactly %d bytes: %v", MaxRecordBytes, err)
		}
		over := bytes.Replace(file, []byte(`"ataniq-home"`), []byte(`"ataniq-home" `), 1)
		if len(over) != MaxRecordBytes+1 {
			t.Fatalf("grew by %d bytes", len(over)-len(file))
		}
		wantInvalid(t, over, "file", "")
	})

	register("DigestCoversEveryMember", func(t *testing.T) {
		file := fixtureFile(t)
		base := Digest(file)
		seen := map[string]string{base: "fixture"}
		tree := parseTree(t, file)
		n := 0
		for _, p := range nodes(tree, nil) {
			if !isLeaf(get(tree, p)) {
				continue
			}
			n++
			b := mutate(t, func(root any) {
				switch v := get(root, p).(type) {
				case string:
					set(root, p, v+"x", false)
				default:
					set(root, p, "changed", false)
				}
			})
			if _, err := Verify(b, string(readFixture(t, "record.json.sig")), readFixture(t, "activation-signers")); err == nil {
				t.Fatalf("%s: the fixture signature still verifies", p)
			}
			d := Digest(b)
			if other, dup := seen[d]; dup {
				t.Fatalf("%s: digest equals that of %s", p, other)
			}
			seen[d] = p.String()
		}
		if n < 36 {
			t.Fatalf("changed %d leaves", n)
		}
		// Another namespace prefix, or none, gives another digest.
		for _, prefix := range []string{"ataniq.managed.activation.v2\x00", "ataniq-witness-activation\x00", Namespace, "\x00", ""} {
			sum := sha256.Sum256(append([]byte(prefix), file...))
			if hex.EncodeToString(sum[:]) == base {
				t.Fatalf("prefix %q gives the same digest", prefix)
			}
		}
		if Digest(append(bytes.Clone(file), '\n')) == base {
			t.Fatal("a trailing byte gives the same digest")
		}
	})

	register("ScratchProjectInScopeRefused", func(t *testing.T) {
		for _, bad := range []string{"throwaway-x", "scratch-x", "scratch-0", "throwaway-a-b", "Bad_Name", "-x", "x-", "", "a b", "UPPER", strings.Repeat("a", 64)} {
			b := mutate(t, func(root any) { set(root, loc{"scope", 2, "project"}, bad, false) })
			wantInvalid(t, b, "scope[2].project", "")
		}
		// Neighbours of the reserved prefixes are managed projects.
		for _, good := range []string{"scratch", "throwaway", "scratchpad", "my-scratch-x", "x-throwaway", strings.Repeat("a", 63)} {
			b := mutate(t, func(root any) { set(root, loc{"scope", 2, "project"}, good, false) })
			if _, err := Decode(b); err != nil {
				t.Fatalf("%q: %v", good, err)
			}
		}
		r := fixtureRecord()
		r.Scope[0].Project = "scratch-x"
		if _, err := Encode(r); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Encode of a scratch project: %v", err)
		}
	})
}

func mustDecode(t *testing.T, file []byte) Record {
	t.Helper()
	r, err := Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// emitWith returns the file with a change made to its tree.
func emitWith(t *testing.T, file []byte, change func(root any)) []byte {
	t.Helper()
	root := parseTree(t, file)
	change(root)
	return emit(t, root)
}

func checkRenderBuilds(t *testing.T, base Record, baseFile []byte) {
	t.Helper()
	rh, wh := strings.Repeat("7", 64), strings.Repeat("8", 64)
	// A record with the render pair decodes to it, re-encodes to its own
	// bytes, and keeps the pair after the probe's member, in RFC 8785 order.
	r := base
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
	// The record without the pair, the golden one, has no render member.
	if bytes.Contains(baseFile, []byte("ataniq-render")) {
		t.Fatal("a record without the pair names a render member")
	}
	// Check knows the pair when it is held, and refuses it when not.
	for exe, h := range map[Executable]string{ExeRender: rh, ExeRenderWitness: wh} {
		if err := got.Builds.Check(exe, h); err != nil {
			t.Fatalf("%s: %v", exe, err)
		}
		wantDetail(t, got.Builds.Check(exe, r.Builds.Ataniqd), ReasonBuildMismatch, ErrBuildMismatch, "builds."+string(exe))
		wantRefused(t, base.Builds.Check(exe, h), ReasonBuildMismatch)
	}
	// Both or neither: one member alone is the other's absence.
	for _, c := range []struct{ has, missing string }{{"ataniq-render", "ataniq-render-witness"}, {"ataniq-render-witness", "ataniq-render"}} {
		b := emitWith(t, file, func(root any) { set(root, loc{"builds", c.missing}, nil, true) })
		wantInvalid(t, b, "builds."+c.missing+": missing member", "")
		r := base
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
	wantInvalid(t, emitWith(t, file, func(root any) {
		set(root, loc{"builds", "ataniq-render"}, "", false)
		set(root, loc{"builds", "ataniq-render-witness"}, "", false)
	}), "", "")
	for _, m := range []string{"ataniq-render", "ataniq-render-witness"} {
		v := get(parseTree(t, file), loc{"builds", m}).(string)
		for _, bad := range []string{strings.Repeat("A", 64), v[1:], v + "0", v[:63] + "g", ""} {
			wantInvalid(t, emitWith(t, file, func(root any) { set(root, loc{"builds", m}, bad, false) }), "builds."+m, bad)
		}
	}
	// A misspelt member of the pair is an unknown member of builds.
	b := emitWith(t, baseFile, func(root any) { set(root, loc{"builds", "ataniq-renderer"}, rh, false) })
	wantInvalid(t, b, "builds: unknown member", rh)
}
