package release

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestBuildArchiveDeterministic: two builders of the same inputs write the
// same archive bytes, whatever the folders they build in, the time, and the
// modes, owners and times of their sources; BuildRelease returns its
// SHA-256 and size.
func TestBuildArchiveDeterministic(t *testing.T) {
	var archives [][]byte
	for i := 0; i < 2; i++ {
		src := staticSrc(t)
		bins := testBins(t)
		if i == 1 {
			// Other modes and times of the same content.
			os.Chmod(filepath.Join(src, "etc/caddy/Caddyfile"), 0o640)
			os.Chmod(bins[0], 0o755)
			old := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
			os.Chtimes(filepath.Join(src, "share/stop.list"), old, old)
			os.Chtimes(bins[1], old, old)
		}
		o := testOptions(t, src)
		o.Bins = bins
		b, err := BuildRelease(o)
		if err != nil {
			t.Fatal(err)
		}
		if b.Archive != filepath.Join(o.Out, "0007-0123456.tar") {
			t.Errorf("archive %q", b.Archive)
		}
		data, err := os.ReadFile(b.Archive)
		if err != nil {
			t.Fatal(err)
		}
		if b.ArchiveSum != sumOf(data) || b.ArchiveBytes != int64(len(data)) {
			t.Errorf("BuildRelease says sha256 %s, %d bytes; the file is %s, %d bytes", b.ArchiveSum, b.ArchiveBytes, sumOf(data), len(data))
		}
		if info, err := os.Lstat(b.Archive); err != nil || info.Mode().Perm() != 0o644 {
			t.Errorf("archive mode: %v %v", info, err)
		}
		if _, err := os.Lstat(filepath.Join(o.Out, ".0007-0123456.tar.partial")); err == nil {
			t.Error("the partial archive is left")
		}
		archives = append(archives, data)
		time.Sleep(10 * time.Millisecond)
	}
	if !bytes.Equal(archives[0], archives[1]) {
		t.Fatalf("two builds wrote different archives")
	}
}

// TestBuildArchiveIsTheFolder: the archive holds every folder and file of
// the release folder, and nothing else, in the canonical form: USTAR,
// sorted by path, folders first, the modes of the builder, no owner and
// no time; Go's own reader reads it as USTAR.
func TestBuildArchiveIsTheFolder(t *testing.T) {
	src := staticSrc(t)
	writeTestFile(t, filepath.Join(src, "etc/systemd/system/app.service.d/10-x.conf"), "[Service]\n", 0o644)
	writeTestFile(t, filepath.Join(src, longPath(100)), "long\n", 0o644)
	o := testOptions(t, src)
	b, err := BuildRelease(o)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(o.Out, b.ID)
	want := listing(t, dir)[1:] // without "."
	f, err := os.Open(b.Archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr := tar.NewReader(f)
	var got []string
	last := ""
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Format != tar.FormatUSTAR || h.Uid != 0 || h.Gid != 0 || h.Uname != "" || h.Gname != "" ||
			!h.ModTime.Equal(time.Unix(0, 0)) || h.Linkname != "" || h.Devmajor != 0 || h.Devminor != 0 ||
			len(h.PAXRecords) != 0 {
			t.Errorf("%s: header %+v", h.Name, h)
		}
		if h.Name <= last {
			t.Errorf("%s after %s", h.Name, last)
		}
		last = h.Name
		if strings.HasSuffix(h.Name, "/") || strings.HasPrefix(h.Name, "./") {
			t.Errorf("name %q", h.Name)
		}
		var line string
		switch h.Typeflag {
		case tar.TypeDir:
			if h.Mode != 0o755 || h.Size != 0 {
				t.Errorf("%s: folder mode %o size %d", h.Name, h.Mode, h.Size)
			}
			line = h.Name + " drwxr-xr-x"
		case tar.TypeReg:
			wantMode := int64(0o644)
			if strings.HasPrefix(h.Name, "bin/") {
				wantMode = 0o755
			}
			if h.Mode != wantMode {
				t.Errorf("%s: file mode %o", h.Name, h.Mode)
			}
			data, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			line = h.Name + " " + map[int64]string{0o644: "-rw-r--r--", 0o755: "-rwxr-xr-x"}[h.Mode] + " " + sumOf(data)
		default:
			t.Errorf("%s: type %q", h.Name, h.Typeflag)
		}
		got = append(got, line)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("archive\n got: %q\nwant: %q", got, want)
	}
}

// TestArchiveOfAFolderTheBuilderRefuses: writeArchive refuses, by the
// builder's codes, a folder the switch's archive rules refuse, and leaves
// the file it was writing for its caller to remove.
func TestArchiveOfAFolderTheBuilderRefuses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(dir string)
		code  string
	}{
		{"empty folder", func(dir string) { os.MkdirAll(filepath.Join(dir, "etc/empty"), 0o755) }, CodeEmptyFolder},
		{"bad name", func(dir string) { writeTestFile(t, filepath.Join(dir, "share/a b"), "x", 0o644) }, CodeBadName},
		{"link", func(dir string) { os.Symlink("x", filepath.Join(dir, "share/link")) }, CodeNotRegular},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := testOptions(t, staticSrc(t))
			id, _, err := Build(o)
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(o.Out, id)
			tc.setup(dir)
			p := filepath.Join(t.TempDir(), "x.tar")
			_, _, err = writeArchive(dir, p)
			var r *Refusal
			if !errors.As(err, &r) || r.Code != tc.code {
				t.Errorf("err %v, want %s", err, tc.code)
			}
		})
	}
}
