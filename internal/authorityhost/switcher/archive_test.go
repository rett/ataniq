package switcher

import (
	"archive/tar"
	"bytes"
	"strings"
	"testing"
	"time"
)

// archiveEntry is one entry of a test archive: a folder when content is
// nil.
type archiveEntry struct {
	path    string
	content []byte
}

func folderEntry(p string) archiveEntry { return archiveEntry{path: p} }
func fileEntry(p, content string) archiveEntry {
	return archiveEntry{path: p, content: []byte(content)}
}

// writeArchive writes entries with ArchiveWriter.
func writeArchive(t *testing.T, entries []archiveEntry) ([]byte, error) {
	t.Helper()
	var b bytes.Buffer
	aw := NewArchiveWriter(&b)
	for _, e := range entries {
		var err error
		if e.content == nil {
			err = aw.Folder(e.path)
		} else if err = aw.File(e.path, int64(len(e.content))); err == nil {
			_, err = aw.Write(e.content)
		}
		if err != nil {
			return nil, err
		}
	}
	err := aw.Close()
	return b.Bytes(), err
}

// sampleEntries is a small release in canonical order, with a path that
// needs the prefix field and a file of a whole block.
func sampleEntries() []archiveEntry {
	long := strings.Repeat("a", 100) + "/" + strings.Repeat("b", 53)
	return []archiveEntry{
		fileEntry(ManifestFile, "id: 0003-ccccccc\n"),
		fileEntry(SumsFile, ""),
		folderEntry("bin"),
		fileEntry("bin/ah-switch", "#!/bin/sh\nexit 0\n"),
		folderEntry("etc"),
		folderEntry("share"),
		folderEntry("share/" + strings.Repeat("a", 100)),
		folderEntry("share/" + long[:len(long)-6]),
		fileEntry("share/"+long[:len(long)-6]+"/"+strings.Repeat("c", 100), strings.Repeat("x", blockSize)),
		fileEntry("share/z", "z"),
	}
}

// TestArchiveWriterIsGoUSTAR: the canonical archive is, byte for byte,
// what Go's archive/tar writes in its USTAR format for the same entries
// with uid and gid 0, no names, mtime 0 and the builder's modes; Go's
// reader reads it back as USTAR.
func TestArchiveWriterIsGoUSTAR(t *testing.T) {
	entries := sampleEntries()
	got, err := writeArchive(t, entries)
	if err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	tw := tar.NewWriter(&want)
	for _, e := range entries {
		h := &tar.Header{Name: e.path, ModTime: time.Unix(0, 0), Format: tar.FormatUSTAR}
		switch {
		case e.content == nil:
			h.Typeflag, h.Mode = tar.TypeDir, 0o755
		case strings.HasPrefix(e.path, "bin/"):
			h.Typeflag, h.Mode, h.Size = tar.TypeReg, 0o755, int64(len(e.content))
		default:
			h.Typeflag, h.Mode, h.Size = tar.TypeReg, 0o644, int64(len(e.content))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want.Bytes()) {
		for i := 0; i < len(got) && i < want.Len(); i++ {
			if got[i] != want.Bytes()[i] {
				t.Fatalf("differs from Go's USTAR at byte %d (block %d, offset %d): %d and %d bytes", i, i/blockSize, i%blockSize, len(got), want.Len())
			}
		}
		t.Fatalf("differs from Go's USTAR in length: %d and %d bytes", len(got), want.Len())
	}
	if len(got)%blockSize != 0 || !bytes.Equal(got[len(got)-2*blockSize:], make([]byte, 2*blockSize)) {
		t.Errorf("the archive does not end with two zero blocks")
	}
	tr := tar.NewReader(bytes.NewReader(got))
	for _, e := range entries {
		h, err := tr.Next()
		if err != nil {
			t.Fatal(err)
		}
		if h.Name != e.path || h.Format != tar.FormatUSTAR {
			t.Errorf("read %q (%v), want %q", h.Name, h.Format, e.path)
		}
	}
}

// TestArchiveWriterRefuses: the writer refuses what the canonical form
// does not allow.
func TestArchiveWriterRefuses(t *testing.T) {
	deep := strings.TrimSuffix(strings.Repeat("d/", MaxDepth+1), "/")
	var chain []archiveEntry
	for p := "share"; p != "share/"+deep; {
		p += "/d"
		chain = append(chain, folderEntry(p))
		if len(chain) > MaxDepth+2 {
			break
		}
	}
	for _, tc := range []struct {
		name    string
		entries []archiveEntry
		code    string
	}{
		{"out of order", []archiveEntry{folderEntry("share"), folderEntry("etc")}, CodeArchiveInvalid},
		{"twice", []archiveEntry{folderEntry("etc"), folderEntry("etc")}, CodeArchiveInvalid},
		{"a file twice", []archiveEntry{fileEntry("MANIFEST", "a"), fileEntry("MANIFEST", "b")}, CodeArchiveInvalid},
		{"no folder entry", []archiveEntry{fileEntry("etc/x", "x")}, CodeArchiveInvalid},
		{"bad name", []archiveEntry{fileEntry("a b", "x")}, CodeBadName},
		{"a dot", []archiveEntry{folderEntry("etc"), fileEntry("etc/../x", "x")}, CodeBadName},
		{"name over 100 bytes", []archiveEntry{fileEntry(strings.Repeat("n", 101), "x")}, CodeBadName},
		{"too deep", append([]archiveEntry{folderEntry("share")}, chain...), CodeBadName},
		{"empty folder", []archiveEntry{folderEntry("etc"), folderEntry("etc/x")}, CodeEmptyFolder},
		{"empty folder at the top", []archiveEntry{folderEntry("lib")}, CodeEmptyFolder},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := writeArchive(t, tc.entries)
			if code, _ := codeOf(err); err == nil || code != tc.code {
				t.Errorf("err %v, want %s", err, tc.code)
			}
		})
	}
	// Empty bin, etc and share are allowed.
	if _, err := writeArchive(t, []archiveEntry{folderEntry("bin"), folderEntry("etc"), folderEntry("share")}); err != nil {
		t.Errorf("empty bin, etc and share: %v", err)
	}
	// A file's content must be its size, no more and no less.
	var b bytes.Buffer
	aw := NewArchiveWriter(&b)
	if err := aw.File("MANIFEST", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := aw.Write([]byte("abc")); err == nil {
		t.Errorf("more content than the size was written")
	}
	aw = NewArchiveWriter(&b)
	aw.File("MANIFEST", 2)
	aw.Write([]byte("a"))
	if err := aw.Close(); err == nil {
		t.Errorf("less content than the size was accepted")
	}
}
