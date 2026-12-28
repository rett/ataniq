//go:build linux

package tests

import (
	"archive/tar"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func dlakTar(t *testing.T, entries ...tar.Header) string {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, h := range entries {
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestDevLaunchAgentKitQargiArchive(t *testing.T) {
	dlakUnprivileged(t)
	program := tar.Header{Name: "bin/qargi", Mode: 0100}
	file := func(name string) tar.Header { return tar.Header{Name: name, Typeflag: tar.TypeReg} }
	link := func(name, target string) tar.Header {
		return tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: target}
	}
	const (
		nameRule   = "each name must be relative printable ASCII without backslashes or empty, . or .. parts"
		kindRule   = "only regular files, folders and symbolic links are allowed"
		modeRule   = "setuid, setgid and sticky bits are refused"
		binRule    = "bin/qargi must be a regular file with an execute bit"
		linkRule   = "a symbolic link leads outside the tree"
		parentRule = "an entry lies below a link or file"
	)
	for _, c := range []struct {
		name, rule string
		entries    []tar.Header
	}{
		{"absolute", nameRule, []tar.Header{file("/outside")}},
		{"dotdot", nameRule, []tar.Header{file("hidden/../file")}},
		{"dot", nameRule, []tar.Header{file("./file")}},
		{"empty", nameRule, []tar.Header{file("hidden//file")}},
		{"backslash", nameRule, []tar.Header{file("bad\\file")}},
		{"newline", nameRule, []tar.Header{file("hidden\n-rwxr-xr-x 0/0 0 bin/qargi")}},
		{"pax", nameRule, []tar.Header{file(strings.Repeat("z", 120) + "\n")}},
		{"nonascii", nameRule, []tar.Header{file("caf\u00e9")}},
		{"escape", linkRule, []tar.Header{link("lib/file", "../../outside")}},
		{"absolute-link", "a symbolic link needs a relative printable target", []tar.Header{link("file", "/elsewhere")}},
		{"chain", linkRule, []tar.Header{link("up", "."), link("out", "up/../outside")}},
		{"below", parentRule, []tar.Header{link("dir", "lib"), file("dir/file")}},
		{"below-first", parentRule, []tar.Header{file("dir/file"), link("dir", "lib")}},
		{"hard", kindRule, []tar.Header{{Name: "hard", Typeflag: tar.TypeLink, Linkname: "bin/qargi"}}},
		{"fifo", kindRule, []tar.Header{{Name: "pipe", Typeflag: tar.TypeFifo}}},
		{"device", kindRule, []tar.Header{{Name: "device", Typeflag: tar.TypeChar}}},
		{"duplicate", "a name occurs twice", []tar.Header{program}},
		{"setuid", modeRule, []tar.Header{{Name: "exec", Mode: 04755}}},
		{"setgid", modeRule, []tar.Header{{Name: "exec", Mode: 02755}}},
		{"sticky", modeRule, []tar.Header{{Name: "exec", Mode: 01755}}},
		{"missing", binRule, nil},
		{"not-executable", binRule, []tar.Header{file("bin/qargi")}},
		{"program-link", binRule, []tar.Header{link("bin/qargi", "other")}},
		{"hook", "the top name guard-hook is reserved", []tar.Header{file("guard-hook")}},
		{"implicit-hook", "the top name guard-hook is reserved", []tar.Header{file("guard-hook/file")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.rule != binRule {
				c.entries = append([]tar.Header{program}, c.entries...)
			}
			dlakBadTar(t, dlakTar(t, c.entries...), c.rule)
		})
	}
	t.Run("count", func(t *testing.T) {
		entries := []tar.Header{program}
		for i := 0; i < 20000; i++ {
			entries = append(entries, file(fmt.Sprint(i)))
		}
		dlakBadTar(t, dlakTar(t, entries...), "more than 20000 entries")
	})
	t.Run("truncated", func(t *testing.T) {
		dlakBadTar(t, dlakTar(t, program)[:512], "the tar is cut short or has data after its last member")
	})
}

func dlakBadTar(t *testing.T, data, rule string) {
	t.Helper()
	dir := t.TempDir()
	dlakWrite(t, filepath.Join(dir, "args"), string(dlakRead(t, dlakSamples+"/sample-claude/args")))
	dlakWrite(t, filepath.Join(dir, "expected.txt"), "refused: qargi-tree "+rule+"\n")
	if err := os.WriteFile(filepath.Join(dir, "qargi.tar"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	out, code := dlakRun(t, dlakRunOpts{plain: dlakQuiet(t)}, "--self-test", "case", dir)
	if code != 0 || out != "self-test: ok bad "+filepath.Base(dir)+"\n" {
		t.Errorf("archive case exited %d: %s", code, out)
	}
}
