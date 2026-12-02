package launcher

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/buildtags"
	"ataniq/internal/buildtags/buildtagstest"
	"ataniq/internal/launcher/brokerwire"
)

func TestCheckExecutable(t *testing.T) {
	fx := buildtagstest.Fixtures(t)
	read := func(name string) []byte {
		b, err := os.ReadFile(fx[name])
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, name := range buildtagstest.Variants() {
		t.Run(name, func(t *testing.T) {
			tr := newTree(t)
			tr.install(tr.lay.HolderExe, read(name))
			trust, err := loadTrust(tr.root, tr.lay)
			if err != nil {
				t.Fatal(err)
			}
			cfg := &Config{Root: tr.root, Layout: tr.lay, Mode: modeRelease}
			_, r := checkExecutable(cfg, trust, tr.lay.HolderExe)
			if name == buildtagstest.Untagged {
				if r != nil {
					t.Fatalf("untagged: %v", r)
				}
				return
			}
			want := name
			if name == buildtagstest.Unreadable {
				want = buildtags.DetailUnreadable
			}
			if name == buildtagstest.DevLaunch {
				want = buildtags.TagDevLaunch
			}
			if r == nil || r.Code != brokerwire.CodeTaggedExecutable || !strings.Contains(r.Detail, want) {
				t.Fatalf("%s: %v", name, r)
			}
		})
	}

	t.Run("digest and rules", func(t *testing.T) {
		tr := newTree(t)
		trust, err := loadTrust(tr.root, tr.lay)
		if err != nil {
			t.Fatal(err)
		}
		cfg := &Config{Root: tr.root, Layout: tr.lay, Mode: modeRelease}
		if _, r := checkExecutable(cfg, trust, tr.lay.HolderExe); r != nil {
			t.Fatal(r)
		}
		// Bytes that differ from the pinned ones.
		tr.write(path.Join(tr.lay.LibDir, tr.lay.HolderExe), "changed", 0o755)
		if _, r := checkExecutable(cfg, trust, tr.lay.HolderExe); r == nil || r.Code != brokerwire.CodeDigestMismatch {
			t.Errorf("changed bytes: %v", r)
		}
		// A group-writable executable, a symlink in its place.
		tr.install(tr.lay.HolderExe, []byte("holder bytes"))
		os.Chmod(tr.abs(path.Join(tr.lay.LibDir, tr.lay.HolderExe)), 0o775)
		if _, r := checkExecutable(cfg, trust, tr.lay.HolderExe); r == nil || r.Code != brokerwire.CodeTrustRoot {
			t.Errorf("group-writable: %v", r)
		}
		full := tr.abs(path.Join(tr.lay.LibDir, tr.lay.HolderExe))
		os.Remove(full)
		os.Symlink(filepath.Join(tr.root, tr.lay.LibDir, tr.lay.ProbeExe), full)
		if _, r := checkExecutable(cfg, trust, tr.lay.HolderExe); r == nil || r.Code != brokerwire.CodeTrustRoot {
			t.Errorf("symlink: %v", r)
		}
	})
}

// eofAfterHead answers the first four bytes of b and then, for every read
// past them, an error that wraps io.EOF.
type eofAfterHead struct{ b []byte }

func (r eofAfterHead) ReadAt(p []byte, off int64) (int, error) {
	if off+int64(len(p)) <= 4 {
		return copy(p, r.b[off:]), nil
	}
	return 0, fmt.Errorf("test: %w", io.EOF)
}

// failingReaderAt fails every read with a plain error.
type failingReaderAt struct{}

func (failingReaderAt) ReadAt([]byte, int64) (int, error) {
	return 0, errors.New("test: read failed")
}

func TestBuildRefusalErrors(t *testing.T) {
	fx := buildtagstest.Fixtures(t)
	read := func(name string) []byte {
		b, err := os.ReadFile(fx[name])
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	modes := []string{modeRelease, modeDevLaunch}
	refusedUnreadable := func(t *testing.T, mode string, r io.ReaderAt, size int64) {
		t.Helper()
		ref := buildRefusalOf(mode, "holder", r, size)
		if ref == nil || ref.Code != brokerwire.CodeTaggedExecutable || !strings.Contains(ref.Detail, buildtags.DetailUnreadable) {
			t.Fatalf("mode %s: %v, want tagged-executable %s", mode, ref, buildtags.DetailUnreadable)
		}
	}

	t.Run("WrappedEOFRefused", func(t *testing.T) {
		// The base skipped every error that errors.Is io.EOF and judged the
		// zero Result, so this reader was accepted with nothing read.
		for _, name := range []string{buildtagstest.Untagged, buildtagstest.Canary} {
			b := read(name)
			for _, mode := range modes {
				refusedUnreadable(t, mode, eofAfterHead{b}, int64(len(b)))
			}
		}
	})
	t.Run("ShortFileRefused", func(t *testing.T) {
		b := read(buildtagstest.Untagged)
		for _, mode := range modes {
			refusedUnreadable(t, mode, bytes.NewReader(b), int64(len(b))+4096)
		}
	})
	t.Run("ReadErrorRefused", func(t *testing.T) {
		b := read(buildtagstest.Untagged)
		for _, mode := range modes {
			refusedUnreadable(t, mode, failingReaderAt{}, int64(len(b)))
		}
	})
	t.Run("CleanAccepted", func(t *testing.T) {
		clean := read(buildtagstest.Untagged)
		canary := read(buildtagstest.Canary)
		for _, mode := range modes {
			if ref := buildRefusalOf(mode, "holder", bytes.NewReader(clean), int64(len(clean))); ref != nil {
				t.Errorf("mode %s, untagged: %v", mode, ref)
			}
			ref := buildRefusalOf(mode, "holder", bytes.NewReader(canary), int64(len(canary)))
			if ref == nil || ref.Code != brokerwire.CodeTaggedExecutable || !strings.Contains(ref.Detail, buildtags.TagCanary) {
				t.Errorf("mode %s, canary: %v", mode, ref)
			}
		}
	})
}
