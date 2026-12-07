//go:build linux

package sandboxstart

import (
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"ataniq/internal/hostlayout"
	"ataniq/internal/managedprovision"
	"golang.org/x/sys/unix"
)

const maxSkillBytes = 16 << 20
const maxSkillDepth = 32

// VerifySkills runs in the holder's pre-filter inputs check, before the release
// frame. Directory enumeration needs getdents; placing it before the filter
// avoids depending on the filter's syscall allowance. The trusted owner alone
// can change the tree after this check.
func VerifySkills(rule managedprovision.Rule, in Inputs, pins *managedprovision.Skills) error {
	bad := func() error { return fmt.Errorf("skills digest refused") }
	if pins == nil {
		if hostlayout.Mode == "devlaunch" {
			return nil
		}
		return bad()
	}
	read := func(p string, limit int64) ([]byte, error) {
		f, err := managedprovision.OpenTrusted(rule, p)
		if err != nil {
			return nil, bad()
		}
		defer f.Close()
		var st unix.Stat_t
		if unix.Fstat(int(f.Fd()), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != rule.Owner || st.Mode&022 != 0 || st.Nlink != 1 || st.Size > limit {
			return nil, bad()
		}
		b, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil || int64(len(b)) > limit {
			return nil, bad()
		}
		return b, nil
	}
	raw, err := read(pins.ManifestPath, managedprovision.MaxManifestBytes)
	if err != nil || managedprovision.Digest(raw) != pins.ManifestSHA256 {
		return bad()
	}
	m, err := managedprovision.DecodeManifest(raw)
	if err != nil || len(m.Packs) != len(pins.Packs) {
		return bad()
	}
	want := make(map[string]managedprovision.SkillFile)
	for i, pack := range m.Packs {
		p := pins.Packs[i]
		digest, err := managedprovision.PackDigest(pack.Files)
		exec := 0
		for _, f := range pack.Files {
			if f.Exec {
				exec++
			}
			want[path.Join(pack.Name, f.Path)] = f
		}
		if err != nil || p.Name != pack.Name || p.SHA256 != digest || p.Files != len(pack.Files) || p.Exec != exec {
			return bad()
		}
	}
	instruction, err := read(in.Sources.InstructionFile, maxManagedBytes)
	if err != nil || managedprovision.Digest(instruction) != pins.InstructionSHA256 {
		return bad()
	}
	root, err := managedprovision.OpenTrusted(rule, in.Sources.LeadSkills)
	if err != nil {
		return bad()
	}
	defer root.Close()
	count := 0
	var walk func(*os.File, string, int) error
	walk = func(dir *os.File, prefix string, depth int) error {
		var st unix.Stat_t
		if depth > maxSkillDepth || unix.Fstat(int(dir.Fd()), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != rule.Owner || st.Mode&022 != 0 {
			return bad()
		}
		for {
			entries, err := dir.ReadDir(128)
			if err != nil && err != io.EOF {
				return bad()
			}
			for _, entry := range entries {
				count++
				if count > managedprovision.MaxSkillFiles*2+managedprovision.MaxSkillPacks {
					return bad()
				}
				name := entry.Name()
				if name == "." || name == ".." || strings.Contains(name, "/") {
					return bad()
				}
				fd, e := unix.Openat(int(dir.Fd()), name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
				if e != nil {
					return bad()
				}
				var s unix.Stat_t
				e = unix.Fstat(fd, &s)
				rel := path.Join(prefix, name)
				if e != nil || s.Uid != rule.Owner || s.Mode&022 != 0 || (s.Mode&unix.S_IFMT != unix.S_IFDIR && s.Mode&unix.S_IFMT != unix.S_IFREG) {
					unix.Close(fd)
					return bad()
				}
				openFD, e := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
				var opened unix.Stat_t
				if e != nil || unix.Fstat(openFD, &opened) != nil || s.Dev != opened.Dev || s.Ino != opened.Ino {
					unix.Close(fd)
					if e == nil {
						unix.Close(openFD)
					}
					return bad()
				}
				unix.Close(fd)
				f := os.NewFile(uintptr(openFD), name)
				s = opened
				if s.Uid != rule.Owner || s.Mode&022 != 0 {
					f.Close()
					return bad()
				}
				switch s.Mode & unix.S_IFMT {
				case unix.S_IFDIR:
					e = walk(f, rel, depth+1)
				case unix.S_IFREG:
					row, ok := want[rel]
					if !ok || s.Nlink != 1 || s.Size > maxSkillBytes || (s.Mode&0111 != 0) != row.Exec {
						e = bad()
						break
					}
					b, re := io.ReadAll(io.LimitReader(f, maxSkillBytes+1))
					if re != nil || len(b) > maxSkillBytes || managedprovision.Digest(b) != row.SHA256 {
						e = bad()
						break
					}
					delete(want, rel)
				default:
					e = bad()
				}
				f.Close()
				if e != nil {
					return bad()
				}
			}
			if err == io.EOF {
				break
			}
		}
		return nil
	}
	if walk(root, "", 0) != nil || len(want) != 0 {
		return bad()
	}
	return nil
}
