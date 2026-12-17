package managedprovision

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func committedSample(t *testing.T) []byte {
	t.Helper()
	card, err := os.ReadFile("testdata/inputs-card.golden")
	if err != nil {
		t.Fatal(err)
	}
	m, err := Decode(card)
	if err != nil {
		t.Fatal(err)
	}
	m.Skills = &Skills{
		ManifestPath:      "/srv/sample/skills.json",
		ManifestSHA256:    Digest([]byte("skills")),
		InstructionSHA256: Digest([]byte("instructions")),
		Packs:             []SkillPack{{Name: "example", SHA256: Digest([]byte("pack")), Files: 1}},
	}
	body, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// Build test bytes independently, including malformed cases that the encoder refuses.
func committedSampleWire(body []byte, hash string) []byte {
	return []byte(`{"version":4,"static_manifest_sha256":"` + hash + `","body":` + string(body) + "}\n")
}

func refuseCommitted(t *testing.T, name string, raw []byte, approved string) {
	t.Helper()
	body, hash, err := DecodeCommitted(raw, approved)
	refused(t, name, err, ErrInvalid)
	if body != nil || hash != "" {
		t.Errorf("%s: returned data on refusal", name)
	}
}

func TestCommittedRoundTrip(t *testing.T) {
	body := committedSample(t)
	manifest := []byte(`{"definition_sha256":"` + Digest(body) + `"}` + "\n")
	hash := Digest(manifest)
	raw, err := EncodeCommitted(body, hash)
	if err != nil || !bytes.Equal(raw, committedSampleWire(body, hash)) {
		t.Fatalf("unexpected version 4 encoding: %v", err)
	}
	if _, err := Decode(raw); err == nil {
		t.Fatal("ordinary Decode accepted the offline candidate")
	}
	got, pin, err := DecodeCommitted(raw, Digest(raw))
	if err != nil || !bytes.Equal(got, body) || pin != hash {
		t.Fatalf("projection or manifest pin changed: %v", err)
	}
	clear(raw)
	if !bytes.Equal(got, body) {
		t.Fatal("projection aliases the wrapper")
	}
}

func TestCommittedSubstitution(t *testing.T) {
	body := committedSample(t)
	hash := Digest([]byte("static manifest"))
	raw := committedSampleWire(body, hash)
	approved := Digest(raw)
	for name, bad := range map[string]string{
		"absent": "", "zero": strings.Repeat("0", 64), "upper": strings.ToUpper(approved),
		"projection only": Digest(body), "manifest only": hash,
	} {
		refuseCommitted(t, name, raw, bad)
	}
	changed := bytes.Replace(body, []byte("sample budget"), []byte("other budget"), 1)
	for name, replacement := range map[string][]byte{
		"body":     committedSampleWire(changed, hash),
		"manifest": committedSampleWire(body, Digest([]byte("another manifest"))),
	} {
		if _, _, err := DecodeCommitted(replacement, Digest(replacement)); err != nil {
			t.Fatalf("%s replacement is not independently valid: %v", name, err)
		}
		refuseCommitted(t, name, replacement, approved)
	}
}

func TestCommittedMalformed(t *testing.T) {
	body := committedSample(t)
	hash := Digest([]byte("static manifest"))
	wire := string(committedSampleWire(body, hash))
	for name, bad := range map[string]string{
		"unwrapped": string(body),
		"version":   strings.Replace(wire, `"version":4`, `"version":3`, 1),
		"space":     strings.Replace(wire, `"body":`, `"body": `, 1),
		"case":      strings.Replace(wire, `"body"`, `"Body"`, 1),
		"escape":    strings.Replace(wire, `"body"`, `"bod\u0079"`, 1),
		"duplicate": strings.Replace(wire, `"body":`, `"body":null,"body":`, 1),
		"unknown":   strings.Replace(wire, `"body":`, `"zzmark":1,"body":`, 1),
		"no LF":     strings.TrimSuffix(wire, "\n"),
		"trailing":  wire + "\n",
		"second":    wire + wire,
	} {
		raw := []byte(bad)
		refuseCommitted(t, name, raw, Digest(raw))
	}
	zero := strings.Repeat("0", 64)
	check := func(name string, projection []byte, pin string) {
		t.Helper()
		_, err := EncodeCommitted(projection, pin)
		refused(t, name, err, ErrInvalid)
		raw := committedSampleWire(projection, pin)
		refuseCommitted(t, name, raw, Digest(raw))
	}
	for _, pin := range []string{"", zero, hash[:63], hash + "0", strings.ToUpper(hash), strings.Repeat("z", 64)} {
		check("bad static manifest digest", body, pin)
	}
	m, err := Decode(body)
	if err != nil {
		t.Fatal(err)
	}
	for _, digest := range []string{m.Agent.SHA256, m.ProfileDigest, m.Skills.ManifestSHA256, m.Skills.InstructionSHA256, m.Skills.Packs[0].SHA256} {
		check("zero projection digest", bytes.Replace(body, []byte(digest), []byte(zero), 1), hash)
	}
	m.Skills = nil
	v2, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	check("version 1", []byte(golden(t)), hash)
	check("version 2", v2, hash)
	check("nested version 4", []byte(wire), hash)
	check("null", []byte("null"), hash)
	check("no projection LF", body[:len(body)-1], hash)
	check("extra projection LF", append(body, '\n'), hash)
	check("invalid card", bytes.Replace(body, []byte(`"remote_control_off":true`), []byte(`"remote_control_off":false`), 1), hash)
}

func TestCommittedSize(t *testing.T) {
	body := committedSample(t)
	hash := Digest([]byte("static manifest"))
	padding := MaxBytes - len(committedSampleWire(body, hash))
	fill := func(n int) []byte {
		const marker = "sample-guard-marker"
		return bytes.Replace(body, []byte(marker), bytes.Repeat([]byte("x"), len(marker)+n), 1)
	}
	raw, err := EncodeCommitted(fill(padding), hash)
	if err != nil || len(raw) != MaxBytes {
		t.Fatalf("at limit: got %d bytes, %v", len(raw), err)
	}
	if _, _, err := DecodeCommitted(raw, Digest(raw)); err != nil {
		t.Fatal(err)
	}
	over := fill(padding + 1)
	if _, err := Decode(over); err != nil {
		t.Fatalf("projection alone should fit: %v", err)
	}
	_, err = EncodeCommitted(over, hash)
	refused(t, "over limit", err, ErrInvalid)
	raw = committedSampleWire(over, hash)
	refuseCommitted(t, "over limit", raw, Digest(raw))
}
