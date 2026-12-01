package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServeManaged(t *testing.T) {
	t.Run("GateFolderRules", func(t *testing.T) {
		base := t.TempDir()
		folder := func(name string, mode os.FileMode) string {
			p := filepath.Join(base, name)
			must(t, os.Mkdir(p, 0700))
			must(t, os.Chmod(p, mode))
			return filepath.Join(p, gateSocketName)
		}
		good := folder("good", 0750|os.ModeSetgid)
		must(t, prepareGate(good))
		for name, path := range map[string]string{
			"0750 without setgid": folder("plain", 0750),
			"2755":                folder("readable", 0755|os.ModeSetgid),
		} {
			if err := prepareGate(path); err == nil || !strings.Contains(err.Error(), "gate folder") {
				t.Errorf("%s: %v", name, err)
			}
		}
		link := filepath.Join(base, "link")
		must(t, os.Symlink(filepath.Dir(good), link))
		if err := prepareGate(filepath.Join(link, gateSocketName)); err == nil {
			t.Error("a symlink to a good folder was accepted")
		}
		must(t, os.WriteFile(good, nil, 0600))
		if err := prepareGate(good); err == nil || !strings.Contains(err.Error(), gateSocketName) {
			t.Errorf("a regular file at the socket's name: %v", err)
		}
		if _, err := os.Lstat(good); err != nil {
			t.Fatal("the regular file was removed")
		}
	})
}
