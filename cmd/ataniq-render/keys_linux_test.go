package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"syscall"
	"testing"
)

func TestTerminalKeyEntryExclusive(t *testing.T) {
	master, terminal := openPTY(t)
	fd := int(terminal.Fd())
	saved, err := termios(fd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := master.WriteString("sample\n"); err != nil {
		t.Fatal(err)
	}
	for _, busy := range []bool{true, false} {
		want := "echo is already off"
		if busy {
			want = "terminal is locked"
			if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
				t.Fatal(err)
			}
		} else {
			quiet := saved
			quiet.Lflag &^= syscall.ECHO
			if err := setTermios(fd, &quiet); err != nil {
				t.Fatal(err)
			}
		}
		var prompt bytes.Buffer
		got, err := keyFrom(t.Context(), terminal, &prompt, "sample")
		if err == nil || !strings.Contains(err.Error(), want) || got != nil || prompt.Len() != 0 {
			t.Fatalf("entry with %s: returned %d bytes, prompt length %d, error %v", want, len(got), prompt.Len(), err)
		}
		if err := syscall.Flock(fd, syscall.LOCK_UN); err != nil {
			t.Fatal(err)
		}
	}
	if err := setTermios(fd, &saved); err != nil {
		t.Fatal(err)
	}
	// Check the separate description still conflicts during the restore.
	putTermios = func(input int, attrs *syscall.Termios) error {
		if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatalf("terminal lock during settings write: %v", err)
		}
		return setTermios(input, attrs)
	}
	t.Cleanup(func() { putTermios = setTermios })
	got, err := keyFrom(t.Context(), terminal, io.Discard, "sample")
	if err != nil || string(got) != "sample" {
		t.Fatalf("entry after release: %d bytes, %v", len(got), err)
	}
}
