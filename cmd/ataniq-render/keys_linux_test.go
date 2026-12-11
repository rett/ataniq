package main

import (
	"io"
	"os"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/renderbroker/credstore"
)

func TestKeyEntryRefusesTerminal(t *testing.T) {
	master, terminal := openPTY(t)
	if _, err := master.WriteString("sample\n"); err != nil {
		t.Fatal(err)
	}
	key, err := keyFrom(terminal)
	if key != nil || err == nil || !strings.Contains(err.Error(), "systemd-ask-password 'Key:' | ataniq-render key enter") {
		t.Fatalf("terminal returned %d bytes, error %v", len(key), err)
	}
	var pending [7]byte
	if _, err := io.ReadFull(terminal, pending[:]); err != nil || string(pending[:]) != "sample\n" {
		t.Fatalf("terminal input was consumed: %v", err)
	}
}

func TestKeyRotationRecovery(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := credstore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, key := range []string{"old-fixture", "intended-fixture", "intended-fixture"} {
		if err := store.Enter("sample", []byte(key)); err != nil {
			t.Fatal(err)
		}
		var list strings.Builder
		if err := listKeys(&list, dir, uint32(os.Getuid())); err != nil {
			t.Fatal(err)
		}
		if list.String() != "sample\n" {
			t.Fatalf("rotation listing %q", list.String())
		}
	}
	// The listing cannot distinguish these writes. The recovery paragraph
	// must give the owner a command and its acknowledgement.
	guide, err := os.ReadFile("../../docs/render-broker.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, paragraph := range strings.Split(string(guide), "\n\n") {
		if strings.Contains(paragraph, "acknowledgement") && strings.Contains(paragraph, "key enter LABEL") &&
			strings.Contains(paragraph, "intended key") && strings.Contains(paragraph, "`ok`") {
			return
		}
	}
	t.Error("missing acknowledged key re-entry procedure")
}

func TestKeyEntryPipe(t *testing.T) {
	maxKey := strings.Repeat("a", credstore.MaxKeyBytes)
	for _, tc := range []struct{ input, want string }{
		{"sample", "sample"}, {maxKey + "\n", maxKey}, {maxKey + "\r\n", maxKey},
		{"", ""}, {"\n", ""}, {"sample\nmore", ""}, {"sample\n\n", ""},
		{maxKey + "a", ""}, {"sample\r", ""}, {"é", ""},
	} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		go func() { defer w.Close(); _, _ = w.WriteString(tc.input) }()
		got, err := keyFrom(r)
		r.Close()
		if string(got) != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("input length %d: got %d bytes, error %v", len(tc.input), len(got), err)
		}
	}
}

func TestKeyEntrySharedFile(t *testing.T) {
	for _, input := range []string{"sample\n", "first\nsecond\n"} {
		f, err := os.CreateTemp(t.TempDir(), "input")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(input); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		fd, err := syscall.Dup(int(f.Fd()))
		if err != nil {
			t.Fatal(err)
		}
		other := os.NewFile(uintptr(fd), "shared")
		defer other.Close()
		var keys []string
		start := make(chan struct{})
		results := make(chan []byte, 2)
		for _, file := range []*os.File{f, other} {
			go func() {
				<-start
				key, _ := keyFrom(file)
				results <- key
			}()
		}
		close(start)
		for range 2 {
			if key := <-results; key != nil {
				keys = append(keys, string(key))
			}
		}
		if (input == "sample\n" && (len(keys) != 1 || keys[0] != "sample")) || (input != "sample\n" && len(keys) != 0) {
			t.Fatalf("shared file yielded %q", keys)
		}
	}
}
