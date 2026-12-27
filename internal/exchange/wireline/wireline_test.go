package wireline

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

var (
	errLine, errVersion, errLong = errors.New("line"), errors.New("version"), errors.New("long")
	form                         = Form{Magic: "word", Version: "1", Max: 16, ErrLine: errLine, ErrVersion: errVersion, ErrTooLong: errLong}
)

func TestJoinAndSplit(t *testing.T) {
	line, err := form.Join("a", "b")
	if err != nil || string(line) != "word 1 a b\n" {
		t.Fatalf("Join = %q, %v", line, err)
	}
	if w, err := form.Split(line); err != nil || !slices.Equal(w, []string{"a", "b"}) {
		t.Errorf("Split = %q, %v", w, err)
	}
	if line, err := form.Join("12345678"); err != nil || len(line) != form.Max {
		t.Errorf("a line of exactly the limit: %q, %v", line, err)
	}
	if _, err := form.Join("123456789"); err != errLine {
		t.Errorf("a line over the limit: %v", err)
	}
	for text, want := range map[string]error{
		"":                    errLine,
		"\n":                  errLine,
		"word 1 a":            errLine,
		"word 1 a\nb\n":       errLine,
		"other 1 a\n":         errLine,
		"word 2 a\n":          errVersion,
		"word 01 a\n":         errLine,
		"word x a\n":          errLine,
		"word\n":              errLine,
		"word 1 a b c d ef\n": errLine,
	} {
		if _, err := form.Split([]byte(text)); err != want {
			t.Errorf("Split(%q): %v, want %v", text, err, want)
		}
	}
}

func TestReadTakesNoByteAfterTheLine(t *testing.T) {
	r := strings.NewReader("word 1 a\nrest")
	if line, err := form.Read(iotest.OneByteReader(r)); err != nil || string(line) != "word 1 a\n" {
		t.Fatalf("Read = %q, %v", line, err)
	}
	if rest, _ := io.ReadAll(r); string(rest) != "rest" {
		t.Errorf("after the line: %q", rest)
	}
	r = strings.NewReader(strings.Repeat("x", 17))
	if line, err := form.Read(r); err != errLong || len(line) != 16 || r.Len() != 1 {
		t.Errorf("no newline: %d bytes, %v, %d left", len(line), err, r.Len())
	}
	if line, err := form.Read(strings.NewReader("part")); err != io.EOF || string(line) != "part" {
		t.Errorf("a cut line: %q, %v", line, err)
	}
}

func TestIsNumber(t *testing.T) {
	for s, want := range map[string]bool{"0": true, "10": true, "999": true, "": false, "01": false, "1000": false, "-1": false, "+1": false, "1x": false} {
		if IsNumber(s, 3) != want {
			t.Errorf("IsNumber(%q) is not %v", s, want)
		}
	}
}
