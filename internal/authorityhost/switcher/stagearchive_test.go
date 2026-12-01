package switcher

import (
	"archive/tar"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// treeEntries lists the folder dir as archive entries, sorted by path.
func treeEntries(t *testing.T, dir string) []archiveEntry {
	t.Helper()
	var out []archiveEntry
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			out = append(out, folderEntry(rel))
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out = append(out, archiveEntry{path: rel, content: data})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out
}

// archiveOf writes the canonical archive of the folder dir to dir.tar and
// returns its path and bytes.
func (e *env) archiveOf(dir string) (string, []byte) {
	e.t.Helper()
	data, err := writeArchive(e.t, treeEntries(e.t, dir))
	if err != nil {
		e.t.Fatal(err)
	}
	p := dir + ArchiveSuffix
	if err := os.WriteFile(p, data, 0o644); err != nil {
		e.t.Fatal(err)
	}
	return p, data
}

// rawArchive writes entries in the order given, each with its canonical
// header, content and padding, and the two zero blocks, without the
// writer's rules.
func rawArchive(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	for _, e := range entries {
		h, err := archiveHeader(e.path, e.content == nil, int64(len(e.content)))
		if err != nil {
			t.Fatal(err)
		}
		b.Write(h[:])
		b.Write(e.content)
		if pad := (blockSize - len(e.content)%blockSize) % blockSize; pad > 0 {
			b.Write(make([]byte, pad))
		}
	}
	b.Write(make([]byte, 2*blockSize))
	return b.Bytes()
}

// headerOf is the offset of the header of path p in the archive data.
func headerOf(t *testing.T, data []byte, p string) int {
	t.Helper()
	for off := 0; off+blockSize <= len(data); {
		var blk [blockSize]byte
		copy(blk[:], data[off:])
		if zeroBlock(blk[:]) {
			break
		}
		name, _, size, err := parseHeader(&blk, 0)
		if err != nil {
			t.Fatal(err)
		}
		if name == p {
			return off
		}
		off += blockSize + int((size+blockSize-1)/blockSize)*blockSize
	}
	t.Fatalf("no header of %s", p)
	return 0
}

// setField writes v into the header of p at [start, end) and gives the
// header its right checksum again, so that only the field differs.
func setField(t *testing.T, data []byte, p string, start, end int, v string) []byte {
	t.Helper()
	out := bytes.Clone(data)
	h := out[headerOf(t, out, p):][:blockSize]
	field := h[start:end]
	for i := range field {
		field[i] = 0
	}
	copy(field, v)
	copy(h[148:156], "        ")
	sum := 0
	for _, c := range h {
		sum += int(c)
	}
	copy(h[148:156], strings.Repeat("0", 6-len(strconv.FormatInt(int64(sum), 8)))+strconv.FormatInt(int64(sum), 8)+"\x00 ")
	return out
}

// TestStageArchive: a stage from the release archive of a folder extracts
// it into a new folder of the stage folder, prints the archive's SHA-256
// as its digest and the SHA-256 of SHA256SUMS beside it, and makes the same
// copy, modes included, as a stage from the folder: the same SHA256SUMS
// digest and the same tree. A switch from that copy switches.
func TestStageArchive(t *testing.T) {
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	e.sameApp(in, rel2)
	archive, data := e.archiveOf(in)
	before := e.outside()
	if code := e.stage(rel3, in); code != ExitOK {
		t.Fatalf("stage from the folder: exit %d", code)
	}
	fromFolder := e.last
	folderStage := filepath.Join(e.stageParent(), e.stages()[0])
	if code := e.stage(rel3, archive); code != ExitOK {
		t.Fatalf("stage from the archive: exit %d", code)
	}
	if e.outside() != before {
		t.Errorf("stage changed something outside its stage folder")
	}
	if len(e.runner.calls) != 0 {
		t.Errorf("commands run: %v", e.runner.calls)
	}
	names := e.stages()
	if len(names) != 2 {
		t.Fatalf("stages %v", names)
	}
	archiveStage := filepath.Join(e.stageParent(), names[0])
	if archiveStage == folderStage {
		archiveStage = filepath.Join(e.stageParent(), names[1])
	}
	if digest(t, archiveStage) != digest(t, folderStage) {
		t.Errorf("the copy from the archive is not the copy from the folder")
	}
	sums, _ := os.ReadFile(filepath.Join(archiveStage, SumsFile))
	for _, want := range []string{
		"stage: 10 files of the archive " + archive + " extracted into " + archiveStage + "; the archive is canonical, " + strconv.Itoa(len(data)) + " bytes of sha256 " + sha256Hex(data) + "\n",
		"stage: 9 files match SHA256SUMS",
		"  digest:           sha256 " + sha256Hex(data) + " of the archive, " + strconv.Itoa(len(data)) + " bytes, the one a second build is compared with\n",
		"  sums digest:      sha256 " + sha256Hex(sums) + " of SHA256SUMS, the bytes a signature covers\n",
		"result: staged in " + archiveStage + "; nothing was run, signed or switched",
	} {
		if !strings.Contains(e.last, want) {
			t.Errorf("the output lacks %q:\n%s", want, e.last)
		}
	}
	if !strings.Contains(fromFolder, "  digest:           sha256 "+sha256Hex(sums)+" of SHA256SUMS, the bytes a signature covers\n") {
		t.Errorf("the folder's stage does not print the same SHA256SUMS digest:\n%s", fromFolder)
	}
	if n := strings.Count(e.last, "\n"); n > 24 {
		t.Errorf("the output is %d lines, more than one screen", n)
	}
	for path, want := range map[string]fs.FileMode{
		".": 0o555, "etc": 0o555, "bin/app": 0o555, ManifestFile: 0o444, HealthCmd: 0o444,
	} {
		if got := mode(t, filepath.Join(archiveStage, path)); got != want {
			t.Errorf("%s: mode %v, want %v", path, got, want)
		}
	}
	if code := e.switchTo(rel3, from(archiveStage)); code != ExitOK {
		t.Fatalf("switch from the archive's stage: exit %d", code)
	}
}

// TestStageArchiveOfGoTar: an archive Go's archive/tar writes in the USTAR
// format with the canonical fields is staged; the same tree written in
// Go's PAX or GNU format, or with Go's folder names ending in a slash, is
// refused.
func TestStageArchiveOfGoTar(t *testing.T) {
	write := func(e *env, in string, format tar.Format, slash bool) string {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		for _, ent := range treeEntries(e.t, in) {
			h := &tar.Header{Name: ent.path, ModTime: time.Unix(0, 0), Format: format, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(ent.content))}
			switch {
			case ent.content == nil:
				h.Typeflag, h.Mode, h.Size = tar.TypeDir, 0o755, 0
				if slash {
					h.Name += "/"
				}
			case strings.HasPrefix(ent.path, "bin/"):
				h.Mode = 0o755
			}
			if format == tar.FormatPAX {
				h.PAXRecords = map[string]string{"comment": "x"}
			}
			if err := tw.WriteHeader(h); err != nil {
				e.t.Fatal(err)
			}
			tw.Write(ent.content)
		}
		tw.Close()
		p := filepath.Join(e.t.TempDir(), rel3+ArchiveSuffix)
		os.WriteFile(p, b.Bytes(), 0o644)
		return p
	}
	for _, tc := range []struct {
		name   string
		format tar.Format
		slash  bool
		code   string
	}{
		{"ustar", tar.FormatUSTAR, false, ""},
		{"ustar with folder slashes", tar.FormatUSTAR, true, CodeBadName},
		{"pax", tar.FormatPAX, false, CodeBadEntry},
		{"gnu", tar.FormatGNU, false, CodeArchiveInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := active(t)
			in := e.incoming(rel3, "2026-11-01")
			e.sameApp(in, rel2)
			p := write(e, in, tc.format, tc.slash)
			code := e.stage(rel3, p)
			if tc.code == "" {
				if code != ExitOK {
					t.Fatalf("exit %d", code)
				}
				return
			}
			if code != ExitFailed || !strings.Contains(e.last, "stage: FAILED: "+tc.code+":") {
				t.Errorf("exit %d, want %s:\n%s", code, tc.code, e.last)
			}
			if got := e.stages(); len(got) != 0 {
				t.Errorf("stages %v", got)
			}
		})
	}
}

// TestStageArchiveRefusals: an archive that is not the canonical one, or
// that holds what a release may not, is refused before a summary, with
// nothing left in the stage folder, nothing changed outside it and nothing
// run; no raw control byte reaches the output.
func TestStageArchiveRefusals(t *testing.T) {
	// mutate turns the canonical archive of the incoming folder into the
	// bytes to stage; it may also change the env (and return a path to
	// stage from instead, when not "").
	type mutate func(e *env, in string, data []byte) ([]byte, string)
	bytesOnly := func(f func(t *testing.T, in string, data []byte) []byte) mutate {
		return func(e *env, in string, data []byte) ([]byte, string) { return f(e.t, in, data), "" }
	}
	// entries is a raw archive of the incoming folder's entries, changed
	// by f before they are written.
	entries := func(f func(ents []archiveEntry) []archiveEntry) mutate {
		return func(e *env, in string, data []byte) ([]byte, string) {
			return rawArchive(e.t, f(treeEntries(e.t, in))), ""
		}
	}
	field := func(p string, start, end int, v string) mutate {
		return bytesOnly(func(t *testing.T, in string, data []byte) []byte { return setField(t, data, p, start, end, v) })
	}
	for _, tc := range []struct {
		name string
		code string
		mod  mutate
	}{
		{"a byte of a file", CodeSumsMismatch, bytesOnly(func(t *testing.T, in string, data []byte) []byte {
			out := bytes.Clone(data)
			out[headerOf(t, out, "bin/app")+blockSize] ^= 1
			return out
		})},
		{"a byte of a header", CodeArchiveInvalid, bytesOnly(func(t *testing.T, in string, data []byte) []byte {
			out := bytes.Clone(data)
			out[headerOf(t, out, "bin/app")+140] = '1' // mtime, checksum not fixed
			return out
		})},
		{"the checksum", CodeArchiveInvalid, bytesOnly(func(t *testing.T, in string, data []byte) []byte {
			out := bytes.Clone(data)
			h := out[headerOf(t, out, "bin/app"):]
			h[153]++ // the last of its six digits, the NUL and space kept
			return out
		})},
		{"the checksum without its space", CodeArchiveInvalid, bytesOnly(func(t *testing.T, in string, data []byte) []byte {
			out := bytes.Clone(data)
			out[headerOf(t, out, "bin/app")+155] = 0
			return out
		})},
		{"a file of bin/ 0644", CodeArchiveInvalid, field("bin/app", 100, 108, "0000644")},
		{"a file of etc/ 0755", CodeArchiveInvalid, field("etc/systemd/app.service", 100, 108, "0000755")},
		{"a folder 0700", CodeArchiveInvalid, field("etc", 100, 108, "0000700")},
		{"a set-id bit", CodeArchiveInvalid, field("bin/app", 100, 108, "0004755")},
		{"uid 1000", CodeArchiveInvalid, field("bin/app", 108, 116, "0001750")},
		{"gid 1000", CodeArchiveInvalid, field("bin/app", 116, 124, "0001750")},
		{"an mtime", CodeArchiveInvalid, field(ManifestFile, 136, 148, "15123456123")},
		{"a user name", CodeArchiveInvalid, field(ManifestFile, 265, 297, "root")},
		{"a group name", CodeArchiveInvalid, field(ManifestFile, 297, 329, "root")},
		{"a link name", CodeArchiveInvalid, field(ManifestFile, 157, 257, "x")},
		{"device numbers", CodeArchiveInvalid, field(ManifestFile, 329, 337, "0000001")},
		{"GNU magic", CodeArchiveInvalid, field(ManifestFile, 257, 265, "ustar  ")},
		{"old magic", CodeArchiveInvalid, field(ManifestFile, 257, 265, "")},
		{"a size with spaces", CodeArchiveInvalid, field(ManifestFile, 124, 136, " 0000000130")},
		{"a folder with a size", CodeArchiveInvalid, field("etc", 124, 136, "00000000001")},
		{"bytes after a name", CodeArchiveInvalid, field(ManifestFile, 9, 12, "\x1b[2J")},
		{"a name split otherwise", CodeArchiveInvalid, func(e *env, in string, data []byte) ([]byte, string) {
			// share/<90 bytes>/x fits the name field; split, it is the
			// same path in another header.
			long := "share/" + strings.Repeat("n", 90)
			ents := append(treeEntries(e.t, in), folderEntry(long), fileEntry(long+"/x", "x"))
			sort.Slice(ents, func(i, j int) bool { return ents[i].path < ents[j].path })
			out := setField(e.t, rawArchive(e.t, ents), long+"/x", 0, 100, strings.Repeat("n", 90)+"/x")
			return setField(e.t, out, strings.Repeat("n", 90)+"/x", 345, 500, "share"), ""
		}},
		{"a symbolic link", CodeBadEntry, field(ManifestFile, 156, 157, "2")},
		{"a hard link", CodeBadEntry, field(ManifestFile, 156, 157, "1")},
		{"a device", CodeBadEntry, field(ManifestFile, 156, 157, "3")},
		{"a FIFO", CodeBadEntry, field(ManifestFile, 156, 157, "6")},
		{"a PAX record", CodeBadEntry, field(ManifestFile, 156, 157, "x")},
		{"a GNU long name", CodeBadEntry, field(ManifestFile, 156, 157, "L")},
		{"an old regular file", CodeBadEntry, field(ManifestFile, 156, 157, "\x00")},
		{"a name with control bytes", CodeBadName, entries(func(ents []archiveEntry) []archiveEntry {
			return append(ents, fileEntry("x\x1b[2J", "x"))
		})},
		{"out of order", CodeArchiveInvalid, entries(func(ents []archiveEntry) []archiveEntry {
			ents[0], ents[1] = ents[1], ents[0]
			return ents
		})},
		{"a path twice", CodeArchiveInvalid, entries(func(ents []archiveEntry) []archiveEntry {
			return append(ents[:1], ents...)
		})},
		{"a folder twice", CodeArchiveInvalid, entries(func(ents []archiveEntry) []archiveEntry {
			var out []archiveEntry
			for _, ent := range ents {
				out = append(out, ent)
				if ent.path == "etc" {
					out = append(out, ent)
				}
			}
			return out
		})},
		{"a file before its folder", CodeArchiveInvalid, entries(func(ents []archiveEntry) []archiveEntry {
			var out []archiveEntry
			for _, ent := range ents {
				if ent.path != "etc/systemd" {
					out = append(out, ent)
				}
			}
			return out
		})},
		{"an empty folder", CodeEmptyFolder, entries(func(ents []archiveEntry) []archiveEntry {
			out := append([]archiveEntry{}, ents...)
			out = append(out, folderEntry("share/empty"))
			sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
			return out
		})},
		{"a folder too deep", CodeBadName, entries(func(ents []archiveEntry) []archiveEntry {
			p := "share"
			for i := 0; i < MaxDepth; i++ {
				p += "/d"
				ents = append(ents, folderEntry(p))
			}
			ents = append(ents, fileEntry(p+"/x", "x"))
			sort.Slice(ents, func(i, j int) bool { return ents[i].path < ents[j].path })
			return ents
		})},
		{"padding not zero", CodeArchiveInvalid, bytesOnly(func(t *testing.T, in string, data []byte) []byte {
			out := bytes.Clone(data)
			out[headerOf(t, out, ManifestFile)+2*blockSize-1] = 'x'
			return out
		})},
		{"a block after the end", CodeArchiveInvalid, bytesOnly(func(t *testing.T, in string, data []byte) []byte {
			return append(bytes.Clone(data), make([]byte, blockSize)...)
		})},
		{"a byte after the end", CodeArchiveInvalid, bytesOnly(func(t *testing.T, in string, data []byte) []byte {
			return append(bytes.Clone(data), 0)
		})},
		{"one end block", CodeArchiveInvalid, bytesOnly(func(t *testing.T, in string, data []byte) []byte {
			return data[:len(data)-blockSize]
		})},
		{"no end blocks", CodeArchiveInvalid, bytesOnly(func(t *testing.T, in string, data []byte) []byte {
			return data[:len(data)-2*blockSize]
		})},
		{"a zero block, then a header", CodeArchiveInvalid, bytesOnly(func(t *testing.T, in string, data []byte) []byte {
			end := len(data) - 2*blockSize
			out := append(bytes.Clone(data[:end]), make([]byte, blockSize)...)
			return append(out, data[headerOf(t, data, ManifestFile):][:blockSize]...)
		})},
		{"cut inside a file", CodeArchiveInvalid, bytesOnly(func(t *testing.T, in string, data []byte) []byte {
			return data[:headerOf(t, data, "bin/app")+blockSize+3]
		})},
		{"cut inside a header", CodeArchiveInvalid, bytesOnly(func(t *testing.T, in string, data []byte) []byte {
			return data[:headerOf(t, data, "bin/app")+100]
		})},
		{"empty", CodeArchiveInvalid, bytesOnly(func(t *testing.T, in string, data []byte) []byte { return nil })},
		{"a file with an execute bit outside bin/", CodeArchiveInvalid, field(HealthCmd, 100, 108, "0000755")},
		{"a link to the archive", CodeReleaseNotFolder, func(e *env, in string, data []byte) ([]byte, string) {
			l := filepath.Join(e.t.TempDir(), "link.tar")
			os.Symlink(in+ArchiveSuffix, l)
			return data, l
		}},
		{"the archive in releases/", CodeIncomingOverlaps, func(e *env, in string, data []byte) ([]byte, string) {
			p := filepath.Join(e.root, BaseDir, "releases", "x.tar")
			os.WriteFile(p, data, 0o644)
			return data, p
		}},
		{"the archive in the stage folder", CodeIncomingOverlaps, func(e *env, in string, data []byte) ([]byte, string) {
			if err := os.Mkdir(e.stageParent(), 0o700); err != nil {
				e.t.Fatal(err)
			}
			p := filepath.Join(e.stageParent(), "x.tar")
			os.WriteFile(p, data, 0o644)
			return data, p
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := active(t)
			in := e.incoming(rel3, "2026-11-01")
			p, data := e.archiveOf(in)
			changed, other := tc.mod(e, in, data)
			if other != "" {
				p = other
			} else if err := os.WriteFile(p, changed, 0o644); err != nil {
				t.Fatal(err)
			}
			planted := e.stages()
			before := e.outside()
			if code := e.stage(rel3, p); code != ExitFailed {
				t.Fatalf("exit %d", code)
			}
			if !strings.Contains(e.last, "stage: FAILED: "+tc.code+":") {
				t.Errorf("the output does not fail with %s:\n%s", tc.code, e.last)
			}
			if strings.Contains(e.last, "summary") || !strings.Contains(e.last, "result: not staged; nothing is kept") {
				t.Errorf("output:\n%s", e.last)
			}
			if strings.ContainsAny(e.last, "\x1b\r\x07") || strings.IndexByte(e.last, 0x9b) >= 0 {
				t.Errorf("a raw control byte reached the output: %q", e.last)
			}
			if got := e.stages(); strings.Join(got, " ") != strings.Join(planted, " ") {
				t.Errorf("stages %v, before %v", got, planted)
			}
			if e.outside() != before {
				t.Errorf("a refused stage changed something outside its stage folder")
			}
			if len(e.runner.calls) != 0 {
				t.Errorf("commands run: %v", e.runner.calls)
			}
		})
	}
}

// TestStageArchiveLimits: an archive over the switch's entry, size or
// per-file bounds is refused, with nothing left in the stage folder.
func TestStageArchiveLimits(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		mod        func(*Config)
	}{
		{"entries", CodeTooManyEntries, func(c *Config) { c.Limits.Entries = 5 }},
		{"bytes", CodeTooLarge, func(c *Config) { c.Limits.Bytes = 200 }},
		{"file bytes", CodeFileTooLarge, func(c *Config) { c.Limits.FileBytes = 64 }},
		{"time", CodeTimeBudget, func(c *Config) {
			start := time.Now()
			calls := 0
			c.Limits.Time = time.Minute
			c.Now = func() time.Time {
				calls++
				return start.Add(time.Duration(calls) * 10 * time.Second)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := active(t)
			p, _ := e.archiveOf(e.incoming(rel3, "2026-11-01"))
			if code := e.stage(rel3, p, tc.mod); code != ExitFailed || !strings.Contains(e.last, "stage: FAILED: "+tc.code+":") {
				t.Errorf("exit %d, want %s:\n%s", code, tc.code, e.last)
			}
			if got := e.stages(); len(got) != 0 {
				t.Errorf("stages %v", got)
			}
		})
	}
}

// TestStageModeRules: a folder input, and the switch's own import, hold
// the builder's mode rules too: no file outside bin/ with an execute bit,
// no empty folder but bin, etc and share.
func TestStageModeRules(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		setup      func(e *env, in string)
	}{
		{"an execute bit outside bin/", CodeBadMode, func(e *env, in string) {
			os.Chmod(filepath.Join(in, HealthCmd), 0o744)
		}},
		{"an empty folder", CodeEmptyFolder, func(e *env, in string) {
			os.Mkdir(filepath.Join(in, "etc/empty"), 0o755)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := active(t)
			in := e.incoming(rel3, "2026-11-01")
			tc.setup(e, in)
			if code := e.stage(rel3, in); code != ExitFailed || !strings.Contains(e.last, "stage: FAILED: "+tc.code+":") {
				t.Errorf("stage: exit %d, want %s:\n%s", code, tc.code, e.last)
			}
			if got := e.stages(); len(got) != 0 {
				t.Errorf("stages %v", got)
			}
			if code := e.switchTo(rel3, from(in)); code != ExitFailed || !strings.Contains(e.last, tc.code) {
				t.Errorf("switch: exit %d, want %s:\n%s", code, tc.code, e.last)
			}
			if e.link("current") != "releases/"+rel2 {
				t.Errorf("current -> %q", e.link("current"))
			}
		})
	}
	// Empty bin, etc and share are allowed.
	e := active(t)
	in := e.incoming(rel3, "2026-11-01")
	e.sameApp(in, rel2)
	os.Mkdir(filepath.Join(in, "share"), 0o755) // there already
	if code := e.stage(rel3, in); code != ExitOK {
		t.Errorf("exit %d", code)
	}
}
