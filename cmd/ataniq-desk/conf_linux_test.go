package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseConf(t *testing.T) {
	good := "# a comment\n\nsocket = /run/ataniq/x/desk/desk.sock\nuid=997\n"
	c, err := parseConf(good)
	if err != nil || c.socket != "/run/ataniq/x/desk/desk.sock" || c.uid != 997 {
		t.Fatalf("%+v %v", c, err)
	}
	for name, text := range map[string]string{
		"empty":           "",
		"no uid":          "socket=/a/b\n",
		"no socket":       "uid=5\n",
		"uid root":        "socket=/a/b\nuid=0\n",
		"uid negative":    "socket=/a/b\nuid=-1\n",
		"uid too large":   "socket=/a/b\nuid=4294967296\n",
		"uid text":        "socket=/a/b\nuid=daemon\n",
		"socket twice":    "socket=/a/b\nsocket=/a/c\nuid=5\n",
		"uid twice":       "socket=/a/b\nuid=5\nuid=6\n",
		"unknown key":     "socket=/a/b\nuid=5\nshell=/bin/sh\n",
		"not key=value":   "socket=/a/b\nuid=5\nwhat\n",
		"relative socket": "socket=a/b\nuid=5\n",
		"dot dot":         "socket=/a/../b\nuid=5\n",
		"double slash":    "socket=/a//b\nuid=5\n",
		"trailing slash":  "socket=/a/b/\nuid=5\n",
		"nul":             "socket=/a/b\x00c\nuid=5\n",
		"too long":        "socket=/" + strings.Repeat("a", 120) + "\nuid=5\n",
		"empty socket":    "socket=\nuid=5\n",
	} {
		if _, err := parseConf(text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReadConfChecksTheFile(t *testing.T) {
	dir := shortDir(t)
	me := uint32(os.Getuid())
	write := func(name, text string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
		os.Chmod(p, mode)
		return p
	}
	text := "socket=/a/b\nuid=5\n"
	if _, err := readConf(write("ok", text, 0o644), me); err != nil {
		t.Fatalf("a good file: %v", err)
	}
	if _, err := readConf(write("ok2", text, 0o600), me); err != nil {
		t.Fatalf("a private file: %v", err)
	}
	if _, err := readConf(write("other", text, 0o644), me+1); err == nil {
		t.Error("a file of another owner was accepted")
	}
	if _, err := readConf(write("group", text, 0o664), me); err == nil {
		t.Error("a group-writable file was accepted")
	}
	if _, err := readConf(write("world", text, 0o646), me); err == nil {
		t.Error("a world-writable file was accepted")
	}
	if _, err := readConf(write("big", text+strings.Repeat("#", maxConfBytes), 0o644), me); err == nil {
		t.Error("an oversize file was accepted")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "ok"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := readConf(link, me); err == nil {
		t.Error("a link was followed")
	}
	if _, err := readConf(dir, me); err == nil {
		t.Error("a folder was accepted")
	}
	if _, err := readConf(filepath.Join(dir, "missing"), me); err == nil {
		t.Error("a missing file was accepted")
	}
}
