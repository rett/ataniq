package managedprovision

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestSkillsV3(t *testing.T) {
	files := []SkillFile{{Path: "SKILL.md", SHA256: sampleProfile}, {Path: "bin/run", SHA256: sampleProfile, Exec: true}}
	digest, err := PackDigest(files)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := EncodeManifest(SkillManifest{Packs: []ManifestPack{{Name: "example", Files: files}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = DecodeManifest(manifest); err != nil {
		t.Fatal(err)
	}
	v2, err := cardDraft(cardSample())
	if err != nil {
		t.Fatal(err)
	}
	m, err := Decode(v2)
	if err != nil || m.Skills != nil {
		t.Fatalf("v2 skills: %v, %v", m.Skills, err)
	}
	m.Skills = &Skills{ManifestPath: "/srv/sample/skills.json", ManifestSHA256: Digest(manifest), InstructionSHA256: sampleProfile, Packs: []SkillPack{{Name: "example", SHA256: digest, Files: 2, Exec: 1, QargiApproval: "0123456789abcdef"}}}
	raw, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Encode(decoded)
	if err != nil || !bytes.Equal(raw, again) {
		t.Fatalf("round trip: %v", err)
	}
	for name, bad := range map[string][]byte{
		"short hash":     bytes.Replace(raw, []byte(digest), []byte("abcd"), 1),
		"unknown member": bytes.Replace(raw, []byte(`"skills":{`), []byte(`"skills":{"unknown":1,`), 1),
		"oversize":       append(bytes.Clone(raw), bytes.Repeat([]byte(" "), MaxBytes)...),
		"path escape":    bytes.Replace(raw, []byte("/srv/sample/skills.json"), []byte("/srv/sample/../skills.json"), 1),
	} {
		if _, err := Decode(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	m.Skills.Packs = append(m.Skills.Packs, m.Skills.Packs[0])
	if _, err := Encode(m); !errors.Is(err, ErrInvalid) {
		t.Errorf("duplicate pack: %v", err)
	}
	for name, bad := range map[string][]byte{
		"escape":     bytes.Replace(manifest, []byte("bin/run"), []byte("../run"), 1),
		"unknown":    bytes.Replace(manifest, []byte(`"exec":true`), []byte(`"exec":true,"unknown":1`), 1),
		"short hash": bytes.Replace(manifest, []byte(sampleProfile), []byte("abcd"), 1),
		"oversize":   []byte(strings.Repeat(" ", MaxManifestBytes+1)),
	} {
		if _, err := DecodeManifest(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("manifest %s: %v", name, err)
		}
	}
}

func TestSkillManifestRefusesAmbiguousPaths(t *testing.T) {
	for _, tc := range []struct {
		name  string
		paths []string
	}{
		{"case collision", []string{"Docs/SKILL.md", "README", "docs/skill.md"}},
		{"directory case collision", []string{"Docs/a", "docs/b"}},
		{"ancestor case collision", []string{"Docs/sub/a", "docs/other/b"}},
		{"file and directory", []string{"a", "a/b"}},
		{"file and folded directory", []string{"A", "a/x"}},
		{"directory and folded file", []string{"A/x", "a"}},
		{"33 segments", []string{strings.Repeat("d/", 32) + "file"}},
		{"line feed", []string{"docs/one\ntwo"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var files []SkillFile
			for _, p := range tc.paths {
				files = append(files, SkillFile{Path: p, SHA256: sampleProfile})
			}
			if _, err := PackDigest(files); !errors.Is(err, ErrInvalid) {
				t.Errorf("PackDigest: %v", err)
			}
			m := SkillManifest{Packs: []ManifestPack{{Name: "pack", Files: files}}}
			if _, err := EncodeManifest(m); !errors.Is(err, ErrInvalid) {
				t.Errorf("EncodeManifest: %v", err)
			}
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DecodeManifest(append(raw, '\n')); !errors.Is(err, ErrInvalid) {
				t.Errorf("DecodeManifest: %v", err)
			}
		})
	}
}

func TestSkillManifestSharedDirectoryAtDepthLimit(t *testing.T) {
	dir := strings.Repeat("D/", 31)
	files := []SkillFile{{Path: dir + "a", SHA256: sampleProfile}, {Path: dir + "b", SHA256: sampleProfile}}
	if _, err := PackDigest(files); err != nil {
		t.Fatal(err)
	}
	raw, err := EncodeManifest(SkillManifest{Packs: []ManifestPack{{Name: "pack", Files: files}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeManifest(raw); err != nil {
		t.Fatal(err)
	}
}

func TestManifestTotalSkillBytes(t *testing.T) {
	files := []SkillFile{}
	for i := 0; i < MaxSkillTotalBytes/MaxSkillFileBytes; i++ {
		files = append(files, SkillFile{Path: fmt.Sprintf("%02d", i), Size: MaxSkillFileBytes, SHA256: sampleProfile})
	}
	m := SkillManifest{Packs: []ManifestPack{{Name: "a", Files: files}, {Name: "b", Files: []SkillFile{{Path: "empty", SHA256: sampleProfile}}}}}
	raw, err := EncodeManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeManifest(raw); err != nil {
		t.Fatal(err)
	}
	m.Packs[1].Files[0].Size++
	raw, err = json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeManifest(append(raw, '\n')); !errors.Is(err, ErrInvalid) {
		t.Fatalf("one byte over budget: %v", err)
	}
}
