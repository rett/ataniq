//go:build linux

package sandboxstart

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/managedprovision"
	"golang.org/x/sys/unix"
)

type skillFixture struct {
	rule managedprovision.Rule
	in   Inputs
	pins *managedprovision.Skills
}

func skillCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newSkillFixture(t *testing.T, packs []managedprovision.ManifestPack) skillFixture {
	t.Helper()
	raw, err := managedprovision.EncodeManifest(managedprovision.SkillManifest{Packs: packs})
	skillCheck(t, err)
	instruction := []byte("instruction")
	p := &managedprovision.Skills{ManifestSHA256: managedprovision.Digest(raw), InstructionSHA256: managedprovision.Digest(instruction)}
	gen := filepath.Join("/skills", p.InstructionSHA256, "sets", p.ManifestSHA256)
	p.ManifestPath = filepath.Join(gen, "lead.skills.json")
	f := skillFixture{rule: managedprovision.Rule{Root: t.TempDir(), Owner: uint32(os.Getuid())}, pins: p}
	f.in.Sources.LeadSkills, f.in.Sources.InstructionFile = filepath.Join(gen, "packs"), filepath.Join(gen, "instructions.md")
	skillCheck(t, os.MkdirAll(f.path(f.in.Sources.LeadSkills), 0755))
	skillCheck(t, os.WriteFile(f.path(f.in.Sources.InstructionFile), instruction, 0644))
	skillCheck(t, os.WriteFile(f.path(p.ManifestPath), raw, 0644))
	for _, pack := range packs {
		digest, err := managedprovision.PackDigest(pack.Files)
		skillCheck(t, err)
		pin := managedprovision.SkillPack{Name: pack.Name, SHA256: digest, Files: len(pack.Files)}
		for _, row := range pack.Files {
			if row.Exec {
				pin.Exec++
			}
		}
		p.Packs = append(p.Packs, pin)
	}
	return f
}

func (f skillFixture) path(name string) string { return filepath.Join(f.rule.Root, name) }
func (f skillFixture) verify() error           { return VerifySkills(f.rule, f.in, f.pins, false) }

func TestSkillsTampering(t *testing.T) {
	for _, tc := range []string{"valid", "modified", "added", "removed", "exec", "symlink", "stale hash", "non-regular", "instruction", "path escape", "hard link", "writable", "extra directory", "mutable skills", "mutable instructions", "moved manifest"} {
		t.Run(tc, func(t *testing.T) {
			content := []byte("content")
			if tc == "non-regular" {
				content = nil // A nonblocking FIFO without a writer also reads as empty.
			}
			rows := []managedprovision.SkillFile{{Path: "sub/file", SHA256: managedprovision.Digest(content), Size: int64(len(content))}}
			f := newSkillFixture(t, []managedprovision.ManifestPack{{Name: "pack", Files: rows}})
			root := f.path(f.in.Sources.LeadSkills)
			file := filepath.Join(root, "pack/sub/file")
			skillCheck(t, os.MkdirAll(filepath.Dir(file), 0755))
			skillCheck(t, os.WriteFile(file, content, 0644))
			switch tc {
			case "modified":
				skillCheck(t, os.WriteFile(file, []byte("changed"), 0644))
			case "added":
				skillCheck(t, os.WriteFile(filepath.Join(root, "extra"), nil, 0644))
			case "removed":
				skillCheck(t, os.Remove(file))
			case "exec":
				skillCheck(t, os.Chmod(file, 0755))
			case "symlink":
				// Following the link would give the exact content and mode in the manifest.
				dest := f.path("/target")
				skillCheck(t, os.Rename(file, dest))
				skillCheck(t, os.Symlink(dest, file))
			case "path escape":
				skillCheck(t, os.Remove(file))
				skillCheck(t, os.Symlink("../../../instructions.md", file))
			case "stale hash":
				old := filepath.Dir(f.pins.ManifestPath)
				f.pins.ManifestSHA256 = managedprovision.Digest([]byte("stale"))
				gen := filepath.Join(filepath.Dir(old), f.pins.ManifestSHA256)
				skillCheck(t, os.Rename(f.path(old), f.path(gen)))
				f.pins.ManifestPath = filepath.Join(gen, "lead.skills.json")
				f.in.Sources.LeadSkills = filepath.Join(gen, "packs")
				f.in.Sources.InstructionFile = filepath.Join(gen, "instructions.md")
			case "non-regular":
				skillCheck(t, os.Remove(file))
				skillCheck(t, unix.Mkfifo(file, 0600))
			case "instruction":
				skillCheck(t, os.WriteFile(f.path(f.in.Sources.InstructionFile), []byte("changed"), 0644))
			case "hard link":
				skillCheck(t, os.Link(file, f.path("other")))
			case "writable":
				skillCheck(t, os.Chmod(file, 0666))
			case "extra directory":
				skillCheck(t, os.Mkdir(filepath.Join(root, "pack", "extra"), 0755))
			case "mutable skills":
				skillCheck(t, os.Rename(root, f.path("/current")))
				f.in.Sources.LeadSkills = "/current"
				skillCheck(t, os.WriteFile(f.path("/current/pack/sub/file"), content, 0644))
			case "mutable instructions":
				skillCheck(t, os.Rename(f.path(f.in.Sources.InstructionFile), f.path("/current.md")))
				f.in.Sources.InstructionFile = "/current.md"
			case "moved manifest":
				skillCheck(t, os.Rename(f.path(f.pins.ManifestPath), f.path("/manifest")))
				f.pins.ManifestPath = "/manifest"
			}
			if err := f.verify(); (err == nil) != (tc == "valid") {
				t.Fatalf("verify: %v", err)
			}
		})
	}
}

func TestSkillExecFromStoredMode(t *testing.T) {
	row := managedprovision.SkillFile{Path: "run", SHA256: managedprovision.Digest(nil), Exec: true}
	f := newSkillFixture(t, []managedprovision.ManifestPack{{Name: "pack", Files: []managedprovision.SkillFile{row}}})
	dir := filepath.Join(f.path(f.in.Sources.LeadSkills), "pack")
	skillCheck(t, os.Mkdir(dir, 0755))
	file := filepath.Join(dir, row.Path)
	skillCheck(t, os.WriteFile(file, nil, 0600))
	// The test user owns the file. Only the "other" execute bit is set.
	skillCheck(t, os.Chmod(file, 0601))
	skillCheck(t, f.verify())
}

func TestSkillReportedSize(t *testing.T) {
	empty := managedprovision.SkillFile{Size: 0, SHA256: managedprovision.Digest(nil)}
	buf := make([]byte, 32)
	if !skillContentMatches(bytes.NewReader(nil), empty, buf) {
		t.Fatal("refused an empty file")
	}
	if skillContentMatches(bytes.NewReader([]byte("x")), empty, buf) {
		t.Fatal("accepted data beyond the reported size")
	}
}

func TestSkillFileSizeLimit(t *testing.T) {
	const limit = 16 << 20
	for _, size := range []int{limit, limit + 1} {
		data := make([]byte, size)
		row := managedprovision.SkillFile{Path: "file", SHA256: managedprovision.Digest(data), Size: int64(size)}
		pack := managedprovision.ManifestPack{Name: "pack", Files: []managedprovision.SkillFile{row}}
		raw, err := json.Marshal(managedprovision.SkillManifest{Packs: []managedprovision.ManifestPack{pack}})
		skillCheck(t, err)
		_, err = managedprovision.DecodeManifest(append(raw, '\n'))
		if (err == nil) != (size == limit) {
			t.Errorf("decode manifest with file size %d: %v", size, err)
		}

		name := filepath.Join(t.TempDir(), "file")
		skillCheck(t, os.WriteFile(name, data, 0644))
		file, err := os.Open(name)
		skillCheck(t, err)
		var st unix.Stat_t
		skillCheck(t, unix.Fstat(int(file.Fd()), &st))
		remaining := int64(managedprovision.MaxSkillTotalBytes)
		ok := checkSkillFile(file, st, uint32(os.Getuid()), row, &remaining, make([]byte, 32<<10))
		skillCheck(t, file.Close())
		if ok != (size == limit) {
			t.Errorf("file size %d: accepted %v", size, ok)
		}
	}
}

func TestSkillDirectories(t *testing.T) {
	f := newSkillFixture(t, []managedprovision.ManifestPack{})
	skillCheck(t, f.verify())
	skillCheck(t, os.Mkdir(filepath.Join(f.path(f.in.Sources.LeadSkills), "extra"), 0755))
	if f.verify() == nil {
		t.Fatal("accepted directory under zero-pack manifest")
	}
	f = newSkillFixture(t, []managedprovision.ManifestPack{{Name: "empty", Files: []managedprovision.SkillFile{}}})
	if f.verify() == nil {
		t.Fatal("accepted missing declared pack")
	}
	skillCheck(t, os.Mkdir(filepath.Join(f.path(f.in.Sources.LeadSkills), "empty"), 0755))
	skillCheck(t, f.verify())
}

// TestSkillDepth holds the accepted depth of a skill's path, 32 segments in its
// pack, at both guards: the manifest refuses 33, and so does the folder rule of
// the walk, which no tree reaches through VerifySkills.
func TestSkillDepth(t *testing.T) {
	const limit = 32
	row := func(segments int) []managedprovision.SkillFile {
		name := strings.Repeat("d/", segments-1) + "file"
		return []managedprovision.SkillFile{{Path: name, SHA256: managedprovision.Digest(nil)}}
	}
	f := newSkillFixture(t, []managedprovision.ManifestPack{{Name: "pack", Files: row(limit)}})
	file := filepath.Join(f.path(f.in.Sources.LeadSkills), "pack", row(limit)[0].Path)
	skillCheck(t, os.MkdirAll(filepath.Dir(file), 0755))
	skillCheck(t, os.WriteFile(file, nil, 0644))
	skillCheck(t, f.verify())

	tooDeep := managedprovision.SkillManifest{Packs: []managedprovision.ManifestPack{{Name: "pack", Files: row(limit + 1)}}}
	if _, err := managedprovision.EncodeManifest(tooDeep); err == nil {
		t.Errorf("the manifest accepted a path of %d segments", limit+1)
	}

	var folder, regular unix.Stat_t
	skillCheck(t, unix.Stat(filepath.Dir(file), &folder))
	skillCheck(t, unix.Stat(file, &regular))
	// An unprivileged test cannot chown. Change only the copy of the stat.
	foreign, group, other := folder, folder, folder
	foreign.Uid++
	group.Mode |= 0020
	other.Mode |= 0002
	for _, tc := range []struct {
		name  string
		st    unix.Stat_t
		depth int
		want  bool
	}{
		{"the packs folder", folder, 0, true},
		{"depth 32", folder, limit, true},
		{"depth 33", folder, limit + 1, false},
		{"a foreign owner", foreign, limit, false},
		{"a folder its group can write", group, limit, false},
		{"a folder others can write", other, limit, false},
		{"a file", regular, limit, false},
	} {
		if got := skillFolderAllowed(tc.st, f.rule.Owner, tc.depth); got != tc.want {
			t.Errorf("%s: allowed %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSkillFileBudgetAndOwner(t *testing.T) {
	data := []byte("content")
	row := managedprovision.SkillFile{Path: "file", SHA256: managedprovision.Digest(data), Size: int64(len(data))}
	f := newSkillFixture(t, []managedprovision.ManifestPack{{Name: "pack", Files: []managedprovision.SkillFile{row}}})
	p := filepath.Join(f.in.Sources.LeadSkills, "pack/file")
	skillCheck(t, os.Mkdir(filepath.Dir(f.path(p)), 0755))
	skillCheck(t, os.WriteFile(f.path(p), data, 0644))
	skillCheck(t, f.verify())
	file, err := managedprovision.OpenTrusted(f.rule, p)
	skillCheck(t, err)
	defer file.Close()
	var st unix.Stat_t
	skillCheck(t, unix.Fstat(int(file.Fd()), &st))
	remaining := 2*row.Size - 1
	buf := make([]byte, 32)
	// An unprivileged test cannot chown. Change only the opened child's stat.
	foreign := st
	foreign.Uid++
	if checkSkillFile(file, foreign, f.rule.Owner, row, &remaining, buf) {
		t.Fatal("accepted foreign child")
	}
	if !checkSkillFile(file, st, f.rule.Owner, row, &remaining, buf) || remaining != row.Size-1 {
		t.Fatal("first file did not consume its bytes")
	}
	_, err = file.Seek(0, 0)
	skillCheck(t, err)
	if checkSkillFile(file, st, f.rule.Owner, row, &remaining, buf) {
		t.Fatal("read past the remaining start budget")
	}
}

func TestSkillsUnpinned(t *testing.T) {
	for _, allow := range []bool{false, true} {
		if err := VerifySkills(managedprovision.Rule{}, Inputs{}, nil, allow); (err == nil) != allow {
			t.Fatalf("allow unpinned %v: %v", allow, err)
		}
	}
}
