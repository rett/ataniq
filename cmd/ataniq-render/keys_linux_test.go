package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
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

type sharedOffsetContext struct {
	context.Context
	once    sync.Once
	consume func()
}

func (c *sharedOffsetContext) Err() error {
	c.once.Do(c.consume)
	return c.Context.Err()
}

func TestKeyReadsSharedFileOffset(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "input")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("first\nsecond\nthird\n"); err != nil {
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
	ctx := &sharedOffsetContext{Context: t.Context(), consume: func() {
		var first [6]byte
		if _, err := io.ReadFull(other, first[:]); err != nil || string(first[:]) != "first\n" {
			t.Fatal("other reader missed the first line", err)
		}
	}}
	got, err := keyFrom(ctx, f, io.Discard, "sample")
	if err != nil || string(got) != "second" {
		t.Fatalf("key reader missed the second line: %v", err)
	}
	if tail, err := io.ReadAll(other); err != nil || string(tail) != "third\n" {
		t.Fatal("shared offset missed the third line", err)
	}
}

func TestPrivateInputRefusesPTYMaster(t *testing.T) {
	master, _ := openPTY(t)
	fd, err := privateInput(int(master.Fd()))
	if err == nil {
		syscall.Close(fd)
		t.Fatal("reopened the PTY master")
	}
	if !strings.Contains(err.Error(), "PTY master") {
		t.Fatalf("master refusal: %v", err)
	}
}

func TestKeyEntryRestoreWrite(t *testing.T) {
	for _, failure := range []syscall.Errno{syscall.EINTR, syscall.EIO} {
		t.Run(failure.Error(), func(t *testing.T) {
			master, terminal := openPTY(t)
			if _, err := master.WriteString("sample\n"); err != nil {
				t.Fatal(err)
			}
			writes := 0
			putTermios = func(fd int, attrs *syscall.Termios) error {
				if attrs.Lflag&syscall.ECHO != 0 {
					writes++
					if writes == 1 || failure != syscall.EINTR {
						return failure
					}
				}
				return setTermios(fd, attrs)
			}
			t.Cleanup(func() { putTermios = setTermios })
			got, err := keyFrom(t.Context(), terminal, io.Discard, "sample")
			if failure == syscall.EIO {
				if got != nil || !errors.Is(err, failure) || !strings.Contains(err.Error(), "restore terminal echo") {
					t.Fatalf("restore failure returned %d bytes, %v", len(got), err)
				}
				return
			}
			after, queryErr := termios(int(terminal.Fd()))
			if err != nil || queryErr != nil || after.Lflag&syscall.ECHO == 0 || string(got) != "sample" || writes != 2 {
				t.Fatalf("restore after interruption: %d writes, echo flags %#x, %v / %v", writes, after.Lflag, err, queryErr)
			}
		})
	}
}
