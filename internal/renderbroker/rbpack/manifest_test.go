package rbpack

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestManifestVectors(t *testing.T) {
	raw, err := os.ReadFile("../testdata/render-broker/vectors/common/skill-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct {
			Name, Refused, SHA256 string
			Text                  string `json:"manifest_text"`
			Hex                   string `json:"manifest_hex"`
			Entries               []struct {
				Path, Type string
				Mode       uint32
				Content    []byte `json:"content_b64"`
			}
		}
		Reject []struct {
			Name string
			Hex  string `json:"manifest_hex"`
		} `json:"reject_manifests"`
		Fixtures map[string]string
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Cases) == 0 || len(vectors.Reject) == 0 {
		t.Fatal("missing manifest entry or text cases")
	}
	entryCases := make(map[string]bool)
	for _, tc := range vectors.Cases {
		entryCases[tc.Name] = true
		t.Run(tc.Name, func(t *testing.T) {
			var entries []ManifestEntry
			for _, e := range tc.Entries {
				entries = append(entries, ManifestEntry(e))
			}
			text, digest, err := BuildManifest(".", entries)
			if tc.Refused != "" {
				if err == nil || err.Error() != tc.Refused {
					t.Fatalf("BuildManifest error = %v, want %s", err, tc.Refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(text) != tc.Text || hex.EncodeToString(text) != tc.Hex || digest != tc.SHA256 {
				t.Fatalf("got manifest %q (%s), want %q (%s)", text, digest, tc.Text, tc.SHA256)
			}
			if err := CheckManifestText(text); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, tc := range vectors.Reject {
		name := tc.Name
		if entryCases[name] {
			name += "/text" // Also has an entry-list refusal of the same name.
		}
		t.Run(name, func(t *testing.T) {
			text, err := hex.DecodeString(tc.Hex)
			if err != nil {
				t.Fatal(err)
			}
			if CheckManifestText(text) == nil {
				t.Errorf("accepted invalid manifest text %q", text)
			}
		})
	}

	// These vectors pin on-disk pack digests for the later pack row.
	// Keep the list explicit so a new fixture requires an ownership decision.
	const reason = "digest of a fixture directory on disk"
	deferred := map[string]string{
		"pack-bad-param":          reason,
		"pack-empty-domain":       reason,
		"pack-fixture":            reason,
		"pack-huge-domain":        reason,
		"pack-missing-param":      reason,
		"pack-numeric-states":     reason,
		"pack-ready-pending":      reason,
		"pack-unlisted-reference": reason,
		"pack-unsupported":        reason,
	}
	for name := range vectors.Fixtures {
		pack, ok := strings.CutPrefix(name, "vectors/flux-3-1/")
		if !ok || deferred[pack] == "" {
			t.Errorf("unaccounted fixture %q", name)
		}
		delete(deferred, pack)
	}
	for name := range deferred {
		t.Errorf("missing deferred fixture %q", name)
	}
}

func TestManifestPathRules(t *testing.T) {
	file := ManifestEntry{Path: "dir/file", Type: "file"}
	dir := ManifestEntry{Path: "dir", Type: "dir"}
	for _, tc := range []struct {
		name, root string
		entries    []ManifestEntry
		refused    string
	}{
		{"empty-root", "", []ManifestEntry{file}, "ROOT_INVALID"},
		{"parent-in-root", "/pack/../pack", []ManifestEntry{file}, "ROOT_INVALID"},
		{"duplicate-file", ".", []ManifestEntry{file, file}, "DUPLICATE_PATH"},
		{"duplicate-dir", ".", []ManifestEntry{dir, file, dir}, "DUPLICATE_PATH"},
		{"dir-after-child", "./pack//", []ManifestEntry{file, dir}, ""},
		{"file-after-child", ".", []ManifestEntry{file, {Path: "dir", Type: "file"}}, "FILE_DIRECTORY_CLASH"},
		{"dir-too-deep", ".", []ManifestEntry{{Path: strings.Repeat("d/", 32) + "d", Type: "dir"}}, "PATH_TOO_DEEP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := BuildManifest(tc.root, tc.entries)
			if tc.refused == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || err.Error() != tc.refused {
				t.Errorf("error = %v, want %s", err, tc.refused)
			}
		})
	}
	for _, path := range []string{"", ".", "./a", "/a", "a/", "a\tb", "a\x00b", "a\x7fb", "a\"b", "a\\b", "a<b", "a>b"} {
		_, _, err := BuildManifest(".", []ManifestEntry{{Path: path, Type: "file"}})
		if err == nil || err.Error() != "PATH_INVALID" {
			t.Errorf("path %q: error = %v, want PATH_INVALID", path, err)
		}
	}
}
