//go:build linux

package sandboxstart

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// digestFile hashes a file at its bound and refuses one byte more for its size,
// with the same words whatever the bound; the one-shot host check calls it with
// maxExecutableBytes for pasta, bwrap and the probe, the real bound being
// refused one byte over below, where no byte is read.
func TestDigestFileBoundEdges(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(p, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
	const bound = 2 << 20
	sparse(t, p, bound)
	sum, n, err := digestFile("executables.pasta", p, bound, true)
	if err != nil || n != bound || len(sum) != 64 {
		t.Errorf("a file at the bound: %q, %d, %v", sum, n, err)
	}
	sparse(t, p, bound+1)
	if _, _, err := digestFile("executables.pasta", p, bound, true); err == nil {
		t.Errorf("a file one byte over the bound was taken: %v", err)
	} else if want := sizeRefusal(bound); !strings.Contains(err.Error(), want) {
		t.Errorf("a file one byte over the bound: %v, want %q", err, want)
	}
	// The real bound of the tools, one byte over: refused before any read.
	sparse(t, p, maxExecutableBytes+1)
	if _, _, err := digestFile("executables.pasta", p, maxExecutableBytes, true); err == nil || !strings.Contains(err.Error(), "is larger than 268435456 bytes") {
		t.Errorf("a tool one byte over its real bound: %v", err)
	}
}
