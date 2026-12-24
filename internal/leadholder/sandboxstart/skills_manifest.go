//go:build linux

package sandboxstart

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"strings"

	"ataniq/internal/managedprovision"
	"golang.org/x/sys/unix"
)

var errSkillsDigest = errors.New("skills digest refused")

// VerifySkills checks skill-manifest/1 pack digests against the pinned tree,
// refusing symbolic links and special files and reading execute bits from the
// opened files' modes. It runs before the release frame in the holder's
// pre-filter inputs check because directory enumeration needs getdents.
// The trusted owner alone can change the tree after this check.
func VerifySkills(rule managedprovision.Rule, in Inputs, pins *managedprovision.Skills, allowUnpinned bool) error {
	if pins == nil {
		if allowUnpinned {
			return nil
		}
		return errSkillsDigest
	}
	gen := path.Dir(pins.ManifestPath)
	if path.Base(gen) != pins.ManifestSHA256 || path.Base(path.Dir(gen)) != "sets" ||
		path.Base(path.Dir(path.Dir(gen))) != pins.InstructionSHA256 ||
		pins.ManifestPath != path.Join(gen, "lead.skills.json") || in.Sources.LeadSkills != path.Join(gen, "packs") ||
		in.Sources.InstructionFile != path.Join(gen, "instructions.md") {
		return errSkillsDigest
	}
	read := func(p string, limit int64) ([]byte, error) {
		f, err := managedprovision.OpenTrusted(rule, p)
		if err != nil {
			return nil, errSkillsDigest
		}
		defer f.Close()
		var st unix.Stat_t
		if unix.Fstat(int(f.Fd()), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != rule.Owner || st.Mode&022 != 0 || st.Nlink != 1 || st.Size > limit {
			return nil, errSkillsDigest
		}
		b, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil || int64(len(b)) > limit {
			return nil, errSkillsDigest
		}
		return b, nil
	}
	raw, err := read(pins.ManifestPath, managedprovision.MaxManifestBytes)
	if err != nil || managedprovision.Digest(raw) != pins.ManifestSHA256 {
		return errSkillsDigest
	}
	m, err := managedprovision.DecodeManifest(raw)
	if err != nil || len(m.Packs) != len(pins.Packs) {
		return errSkillsDigest
	}
	want := make(map[string]managedprovision.SkillFile)
	dirs := make(map[string]bool)
	for i, pack := range m.Packs {
		dirs[pack.Name] = true
		p := pins.Packs[i]
		digest, err := managedprovision.PackDigest(pack.Files)
		exec := 0
		for _, f := range pack.Files {
			if f.Exec {
				exec++
			}
			rel := path.Join(pack.Name, f.Path)
			want[rel] = f
			for d := path.Dir(rel); !dirs[d]; d = path.Dir(d) {
				dirs[d] = true
			}
		}
		if err != nil || p.Name != pack.Name || p.SHA256 != digest || p.Files != len(pack.Files) || p.Exec != exec {
			return errSkillsDigest
		}
	}
	instruction, err := read(in.Sources.InstructionFile, maxManagedBytes)
	if err != nil || managedprovision.Digest(instruction) != pins.InstructionSHA256 {
		return errSkillsDigest
	}
	root, err := managedprovision.OpenTrusted(rule, in.Sources.LeadSkills)
	if err != nil {
		return errSkillsDigest
	}
	defer root.Close()
	remaining := int64(managedprovision.MaxSkillTotalBytes)
	buffer := make([]byte, 32<<10)
	count := 0
	var walk func(*os.File, string, int) error
	walk = func(dir *os.File, prefix string, depth int) error {
		var st unix.Stat_t
		if unix.Fstat(int(dir.Fd()), &st) != nil || !skillFolderAllowed(st, rule.Owner, depth) {
			return errSkillsDigest
		}
		for {
			entries, err := dir.ReadDir(128)
			if err != nil && err != io.EOF {
				return errSkillsDigest
			}
			for _, entry := range entries {
				count++
				if count > managedprovision.MaxSkillFiles*2+managedprovision.MaxSkillPacks {
					return errSkillsDigest
				}
				name := entry.Name()
				if name == "." || name == ".." || strings.Contains(name, "/") {
					return errSkillsDigest
				}
				fd, e := unix.Openat(int(dir.Fd()), name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
				if e != nil {
					return errSkillsDigest
				}
				var s unix.Stat_t
				e = unix.Fstat(fd, &s)
				rel := path.Join(prefix, name)
				if e != nil || s.Uid != rule.Owner || s.Mode&022 != 0 || (s.Mode&unix.S_IFMT != unix.S_IFDIR && s.Mode&unix.S_IFMT != unix.S_IFREG) {
					unix.Close(fd)
					return errSkillsDigest
				}
				openFD, e := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
				var opened unix.Stat_t
				if e != nil || unix.Fstat(openFD, &opened) != nil || s.Dev != opened.Dev || s.Ino != opened.Ino {
					unix.Close(fd)
					if e == nil {
						unix.Close(openFD)
					}
					return errSkillsDigest
				}
				unix.Close(fd)
				f := os.NewFile(uintptr(openFD), name)
				s = opened
				switch s.Mode & unix.S_IFMT {
				case unix.S_IFDIR:
					if !dirs[rel] {
						e = errSkillsDigest
						break
					}
					delete(dirs, rel)
					e = walk(f, rel, depth+1)
				case unix.S_IFREG:
					row, ok := want[rel]
					if !ok || !checkSkillFile(f, s, rule.Owner, row, &remaining, buffer) {
						e = errSkillsDigest
						break
					}
					delete(want, rel)
				default:
					e = errSkillsDigest
				}
				f.Close()
				if e != nil {
					return errSkillsDigest
				}
			}
			if err == io.EOF {
				break
			}
		}
		return nil
	}
	if walk(root, "", 0) != nil || len(want) != 0 || len(dirs) != 0 {
		return errSkillsDigest
	}
	return nil
}

// skillFolderAllowed is the walk's rule for a folder it opened: a folder of the
// owner's, not writable by others, at most MaxSkillDepth below the packs folder
// (depth 0; a pack's folder is 1). The manifest refuses a file path of more
// than MaxSkillDepth segments in its pack first, and the walk enters no folder
// that the manifest does not declare, so the depth is a second guard.
func skillFolderAllowed(st unix.Stat_t, owner uint32, depth int) bool {
	return depth <= managedprovision.MaxSkillDepth && st.Mode&unix.S_IFMT == unix.S_IFDIR && st.Uid == owner && st.Mode&022 == 0
}

// checkSkillFile hashes at most the declared bytes through the opened descriptor.
// A file that grows during the read also fails its final size check.
func checkSkillFile(f *os.File, st unix.Stat_t, owner uint32, row managedprovision.SkillFile, remaining *int64, buffer []byte) bool {
	if st.Uid != owner || st.Mode&022 != 0 || st.Nlink != 1 || st.Size != row.Size ||
		st.Size < 0 || st.Size > managedprovision.MaxSkillFileBytes || st.Size > *remaining || (st.Mode&0111 != 0) != row.Exec {
		return false
	}
	*remaining -= st.Size
	if !skillContentMatches(f, row, buffer) {
		return false
	}
	var after unix.Stat_t
	return unix.Fstat(int(f.Fd()), &after) == nil && after.Size == st.Size
}

func skillContentMatches(r io.Reader, row managedprovision.SkillFile, buffer []byte) bool {
	h := sha256.New()
	n, err := io.CopyBuffer(h, io.LimitReader(r, row.Size), buffer)
	if err != nil || n != row.Size {
		return false
	}
	// Some regular files return data beyond the size they report to fstat.
	extra, err := r.Read(buffer[:1])
	return extra == 0 && err == io.EOF && hex.EncodeToString(h.Sum(nil)) == row.SHA256
}
