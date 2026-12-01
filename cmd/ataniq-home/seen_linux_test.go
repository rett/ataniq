package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/activation"
)

func TestSeenFile(t *testing.T) {
	newSeen := func(t *testing.T) (*seenFile, string) {
		dir := t.TempDir()
		must(t, os.Chmod(dir, 0700))
		return &seenFile{dir: dir}, filepath.Join(dir, seenName)
	}
	digest := strings.Repeat("ab", 32)
	t.Run("AcceptRaisesOnly", func(t *testing.T) {
		s, path := newSeen(t)
		got, err := s.Seen()
		if err != nil || got != (activation.Seen{}) {
			t.Fatalf("absent: %+v %v", got, err)
		}
		must(t, s.Accept(activation.Seen{Epoch: 5, Digest: digest}))
		if b := string(read(t, path)); b != "5 "+digest+"\n" {
			t.Fatalf("file %q", b)
		}
		fi, err := os.Lstat(path)
		must(t, err)
		if fi.Mode() != 0600 {
			t.Fatalf("mode %v", fi.Mode())
		}
		if err := s.Accept(activation.Seen{Epoch: 4, Digest: digest}); err == nil {
			t.Fatal("a lower epoch was accepted")
		}
		must(t, s.Accept(activation.Seen{Epoch: 6, Digest: strings.Repeat("cd", 32)}))
		if got, err := s.Seen(); err != nil || got.Epoch != 6 || got.Digest != strings.Repeat("cd", 32) {
			t.Fatalf("after 6: %+v %v", got, err)
		}
		for _, bad := range []activation.Seen{{Epoch: 0, Digest: digest}, {Epoch: 7, Digest: "AB"}} {
			if s.Accept(bad) == nil {
				t.Errorf("accepted %+v", bad)
			}
		}
		if _, err := os.Lstat(path + ".tmp"); !os.IsNotExist(err) {
			t.Fatal("a temporary file is left")
		}
	})
	t.Run("DamagedRefused", func(t *testing.T) {
		for name, damage := range map[string]func(path string){
			"no LF":         func(p string) { must(t, os.WriteFile(p, []byte("5 "+digest), 0600)) },
			"leading zero":  func(p string) { must(t, os.WriteFile(p, []byte("05 "+digest+"\n"), 0600)) },
			"epoch zero":    func(p string) { must(t, os.WriteFile(p, []byte("0 "+digest+"\n"), 0600)) },
			"short digest":  func(p string) { must(t, os.WriteFile(p, []byte("5 "+digest[:63]+"\n"), 0600)) },
			"upper hex":     func(p string) { must(t, os.WriteFile(p, []byte("5 "+strings.ToUpper(digest)+"\n"), 0600)) },
			"trailing byte": func(p string) { must(t, os.WriteFile(p, []byte("5 "+digest+"\nx"), 0600)) },
			"mode 0640": func(p string) {
				must(t, os.WriteFile(p, []byte("5 "+digest+"\n"), 0600))
				must(t, os.Chmod(p, 0640))
			},
			"symlink": func(p string) {
				other := p + ".other"
				must(t, os.WriteFile(other, []byte("5 "+digest+"\n"), 0600))
				must(t, os.Symlink(other, p))
			},
			"two links": func(p string) {
				must(t, os.WriteFile(p, []byte("5 "+digest+"\n"), 0600))
				must(t, os.Link(p, p+".link"))
			},
		} {
			s, path := newSeen(t)
			damage(path)
			if got, err := s.Seen(); err == nil {
				t.Errorf("%s: read %+v", name, got)
			}
			if err := s.Accept(activation.Seen{Epoch: 9, Digest: digest}); err == nil {
				t.Errorf("%s: accepted over it", name)
			}
		}
	})
}
