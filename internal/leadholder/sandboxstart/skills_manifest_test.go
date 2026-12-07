//go:build linux

package sandboxstart

import (
	"os"
	"path/filepath"
	"testing"

	"ataniq/internal/managedprovision"
	"golang.org/x/sys/unix"
)

func TestSkillsTampering(t *testing.T) {
	for _, tc := range []string{"valid", "modified", "added", "removed", "exec", "symlink", "stale hash", "oversize", "non-regular", "instruction", "path escape", "hard link", "writable", "owner"} {
		t.Run(tc, func(t *testing.T) {
			root := t.TempDir()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(os.MkdirAll(filepath.Join(root, "skills", "pack"), 0755))
			file := filepath.Join(root, "skills", "pack", "file")
			must(os.WriteFile(file, []byte("content"), 0644))
			must(os.WriteFile(filepath.Join(root, "instruction"), []byte("instruction"), 0644))
			rows := []managedprovision.SkillFile{{Path: "file", SHA256: managedprovision.Digest([]byte("content"))}}
			digest, err := managedprovision.PackDigest(rows)
			must(err)
			manifest, err := managedprovision.EncodeManifest(managedprovision.SkillManifest{Packs: []managedprovision.ManifestPack{{Name: "pack", Files: rows}}})
			must(err)
			must(os.WriteFile(filepath.Join(root, "manifest"), manifest, 0644))
			pins := &managedprovision.Skills{ManifestPath: "/manifest", ManifestSHA256: managedprovision.Digest(manifest), InstructionSHA256: managedprovision.Digest([]byte("instruction")), Packs: []managedprovision.SkillPack{{Name: "pack", SHA256: digest, Files: 1}}}
			var in Inputs
			in.Sources.LeadSkills, in.Sources.InstructionFile = "/skills", "/instruction"
			rule := managedprovision.Rule{Root: root, Owner: uint32(os.Getuid())}
			switch tc {
			case "modified":
				must(os.WriteFile(file, []byte("changed"), 0644))
			case "added":
				must(os.WriteFile(filepath.Join(root, "skills", "extra"), nil, 0644))
			case "removed":
				must(os.Remove(file))
			case "exec":
				must(os.Chmod(file, 0755))
			case "symlink":
				must(os.Remove(file))
				must(os.Symlink("/instruction", file))
			case "stale hash":
				pins.ManifestSHA256 = managedprovision.Digest([]byte("stale"))
			case "oversize":
				f, err := os.OpenFile(file, os.O_WRONLY, 0)
				must(err)
				must(f.Truncate(maxSkillBytes + 1))
				must(f.Close())
			case "non-regular":
				must(os.Remove(file))
				must(unix.Mkfifo(file, 0600))
			case "instruction":
				must(os.WriteFile(filepath.Join(root, "instruction"), []byte("changed"), 0644))
			case "path escape":
				must(os.Remove(file))
				must(os.Symlink("../../instruction", file))
			case "hard link":
				must(os.Link(file, filepath.Join(root, "other")))
			case "writable":
				must(os.Chmod(file, 0666))
			case "owner":
				rule.Owner++
			}
			err = VerifySkills(rule, in, pins, false)
			if (err == nil) != (tc == "valid") {
				t.Fatalf("VerifySkills: %v", err)
			}
		})
	}
}

func TestSkillsUnpinned(t *testing.T) {
	for _, allow := range []bool{false, true} {
		err := VerifySkills(managedprovision.Rule{}, Inputs{}, nil, allow)
		if (err == nil) != allow {
			t.Fatalf("allow unpinned %v: %v", allow, err)
		}
	}
}
