package managedprovision

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"strings"
)

// Skills pins the manifest and instruction file in a version 3 inputs file.
// ManifestPath names the manifest in the immutable generation. Packs are sorted
// by name. QargiApproval is an optional 16-digit display value, not a pin.
type Skills struct {
	ManifestPath      string      `json:"manifest_path"`
	ManifestSHA256    string      `json:"manifest_sha256"`
	InstructionSHA256 string      `json:"instruction_sha256"`
	Packs             []SkillPack `json:"packs"`
}

// SkillPack identifies a pack's content and the number of files and executable
// files in it. SHA256 is the skill-manifest/1 digest computed by PackDigest.
type SkillPack struct {
	Name          string `json:"name"`
	SHA256        string `json:"sha256"`
	Files         int    `json:"files"`
	Exec          int    `json:"exec"`
	QargiApproval string `json:"qargi_approval,omitempty"`
}

// SkillFile is a regular file relative to its pack, with its full hash and
// executable flag, which is true if any stored execute bit is set.
type SkillFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Exec   bool   `json:"exec"`
	Size   int64  `json:"size"`
}

// ManifestPack is a named pack and its complete, sorted file list.
type ManifestPack struct {
	Name  string      `json:"name"`
	Files []SkillFile `json:"files"`
}

// SkillManifest is the canonical manifest; packs are sorted by name.
type SkillManifest struct {
	Packs []ManifestPack `json:"packs"`
}

// SkillManifestRule names the pack content digest shared with Qargi.
const SkillManifestRule = "skill-manifest/1"

const MaxSkillPacks = 256
const MaxSkillFileBytes = 16 << 20
const MaxSkillTotalBytes = 256 << 20
const MaxSkillFiles = 4096
const MaxSkillDepth = 32
const MaxManifestBytes = 1 << 20

func validPackName(s string) bool { return cardWord(s) && s[0] != '-' && s[len(s)-1] != '-' }

func validateSkills(s Skills) error {
	if !plainPath(s.ManifestPath) || s.ManifestPath == "/" || len(s.ManifestPath) > 4096 || !lowerHex64(s.ManifestSHA256) || !lowerHex64(s.InstructionSHA256) || s.Packs == nil || len(s.Packs) > MaxSkillPacks {
		return invalid("skills manifest, instruction hash or pack list is invalid")
	}
	prev := ""
	for _, p := range s.Packs {
		if !validPackName(p.Name) || p.Name <= prev || !lowerHex64(p.SHA256) || p.Files < 0 || p.Files > MaxSkillFiles || p.Exec < 0 || p.Exec > p.Files || (p.QargiApproval != "" && (len(p.QargiApproval) != 16 || strings.Trim(p.QargiApproval, "0123456789abcdef") != "")) {
			return invalid("skills pack row is invalid or not sorted")
		}
		prev = p.Name
	}
	return nil
}

func validateFiles(files []SkillFile) error {
	if files == nil || len(files) > MaxSkillFiles {
		return invalid("manifest file list is invalid")
	}
	prev := ""
	type pathEntry struct {
		spelling string
		isFile   bool
	}
	seen := make(map[string]pathEntry, len(files))
	for _, f := range files {
		if f.Size < 0 || f.Size > MaxSkillFileBytes || len(f.Path) == 0 || len(f.Path) > 4096 || !printable(f.Path) || path.IsAbs(f.Path) || path.Clean(f.Path) != f.Path || f.Path == "." || f.Path == ".." || strings.HasPrefix(f.Path, "../") || f.Path <= prev || !lowerHex64(f.SHA256) {
			return invalid("manifest file row is invalid or not sorted")
		}
		if strings.Count(f.Path, "/")+1 > MaxSkillDepth {
			return invalid("manifest file path exceeds the depth limit")
		}
		// printable restricts paths to ASCII, so folding preserves prefix lengths.
		folded := strings.ToLower(f.Path)
		for p := f.Path; p != "."; p = path.Dir(p) {
			key := folded[:len(p)]
			entry := pathEntry{spelling: p, isFile: p == f.Path}
			if prior, ok := seen[key]; ok {
				if prior != entry {
					return invalid("manifest paths conflict in case or file type")
				}
				break // This directory and its ancestors are already recorded.
			}
			seen[key] = entry
		}
		prev = f.Path
	}
	return nil
}

// PackDigest computes skill-manifest/1. Files must be sorted by relative path
// bytes, with at most 32 segments per path. Within a pack, no two paths or
// path prefixes are equal under ASCII case folding, and no path is both a file
// and a directory. Each row is the original path,
// a tab, the lowercase SHA-256 of the file, a tab, and the stored execute flag
// (0 or 1) followed by LF. An empty pack hashes empty bytes.
func PackDigest(files []SkillFile) (string, error) {
	if err := validateFiles(files); err != nil {
		return "", err
	}
	var b bytes.Buffer
	for _, f := range files {
		bit := 0
		if f.Exec {
			bit = 1
		}
		fmt.Fprintf(&b, "%s\t%s\t%d\n", f.Path, f.SHA256, bit)
	}
	return Digest(b.Bytes()), nil
}

// EncodeManifest validates and serializes a manifest as compact JSON and one LF.
func EncodeManifest(m SkillManifest) ([]byte, error) {
	if m.Packs == nil || len(m.Packs) > MaxSkillPacks {
		return nil, invalid("manifest pack list is invalid")
	}
	prev, total := "", 0
	var totalBytes int64
	for _, p := range m.Packs {
		if !validPackName(p.Name) || p.Name <= prev {
			return nil, invalid("manifest packs are invalid or not sorted")
		}
		if err := validateFiles(p.Files); err != nil {
			return nil, err
		}
		for _, f := range p.Files {
			totalBytes += f.Size
		}
		if totalBytes > MaxSkillTotalBytes {
			return nil, invalid("manifest exceeds the total skill byte limit")
		}
		total += len(p.Files)
		if total > MaxSkillFiles {
			return nil, invalid("manifest has too many files")
		}
		prev = p.Name
	}
	raw, err := json.Marshal(m)
	if err != nil || len(raw)+1 > MaxManifestBytes {
		return nil, invalid("manifest cannot be encoded within its size bound")
	}
	return append(raw, '\n'), nil
}

// DecodeManifest refuses noncanonical JSON, including missing, repeated and
// unknown members, and applies the same bounds as EncodeManifest.
func DecodeManifest(raw []byte) (SkillManifest, error) {
	var m SkillManifest
	if len(raw) > MaxManifestBytes || json.Unmarshal(raw, &m) != nil {
		return m, invalid("manifest is too large or malformed")
	}
	encoded, err := EncodeManifest(m)
	if err != nil {
		return SkillManifest{}, err
	}
	if !bytes.Equal(raw, encoded) {
		return SkillManifest{}, invalid("manifest is not canonical")
	}
	return m, nil
}
