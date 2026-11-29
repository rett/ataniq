package vt

import (
	"errors"
	"io"
	"sync"
	"testing"
)

// A reader that drains the emulator's replies (Read) runs beside the owner
// that closes it: the closed flag must not be a data race (run with -race).
func TestCloseWhileReading(t *testing.T) {
	for range 50 {
		e := NewEmulator(10, 3)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 64)
			for {
				if _, err := e.Read(buf); err != nil {
					if !errors.Is(err, io.EOF) {
						t.Errorf("Read after Close: %v", err)
					}
					return
				}
			}
		}()
		e.Close()
		wg.Wait()
	}
}

func TestCloseIsFinalAndRepeatable(t *testing.T) {
	e := NewEmulator(10, 3)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := e.Read(make([]byte, 8)); !errors.Is(err, io.EOF) {
		t.Fatalf("Read: %v", err)
	}
	if _, err := e.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Write: %v", err)
	}
}
