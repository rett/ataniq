// Package wireline holds the frame of the lines that the two ends of a small
// protocol on a Unix socket say to each other: the words, one space between
// them, one newline at the end, a first word that names the protocol and a
// second that is its number. exchangewire and mailboxwire each have a [Form]
// of their own and keep their own words, so a line of one is no line of the
// other.
//
// The package imports the standard library only.
package wireline

import (
	"bytes"
	"io"
	"strings"
)

// Form is the frame of one protocol's lines, and the errors that its package
// gives for a line outside it.
type Form struct {
	// Magic is the first word of every line, and Version the second.
	Magic, Version string
	// Max is the most bytes of one line, its newline included.
	Max int
	// ErrLine is the error for a line outside the frame, ErrVersion for a
	// line of the protocol with another number, and ErrTooLong the error of
	// Read for Max bytes without a newline.
	ErrLine, ErrVersion, ErrTooLong error
}

// Join makes the line of the words after the protocol number and checks its
// length. It does not check the words.
func (f *Form) Join(words ...string) ([]byte, error) {
	line := f.Magic + " " + f.Version + " " + strings.Join(words, " ") + "\n"
	if len(line) > f.Max {
		return nil, f.ErrLine
	}
	return []byte(line), nil
}

// Split checks the frame of a line (its length, its one newline at the end,
// the first word and the protocol number) and returns the words after the
// protocol number.
func (f *Form) Split(line []byte) ([]string, error) {
	if len(line) == 0 || len(line) > f.Max || line[len(line)-1] != '\n' || bytes.IndexByte(line, '\n') != len(line)-1 {
		return nil, f.ErrLine
	}
	w := strings.Split(string(line[:len(line)-1]), " ")
	if len(w) < 2 || w[0] != f.Magic {
		return nil, f.ErrLine
	}
	if w[1] != f.Version {
		if IsNumber(w[1], 9) {
			return nil, f.ErrVersion
		}
		return nil, f.ErrLine
	}
	return w[2:], nil
}

// Read reads one line from r, one byte per read, so that no byte after the
// newline is taken. It returns the line with its newline. Without a newline
// within Max bytes it returns the bytes read and ErrTooLong; when r fails
// first it returns the bytes read and r's error (io.EOF when r ended).
func (f *Form) Read(r io.Reader) ([]byte, error) {
	line := make([]byte, 0, f.Max)
	var b [1]byte
	empty := 0
	for len(line) < f.Max {
		n, err := r.Read(b[:])
		if n == 1 {
			line = append(line, b[0])
			if b[0] == '\n' {
				return line, nil
			}
			empty = 0
		} else if empty++; empty > 100 {
			return line, io.ErrNoProgress
		}
		if err != nil {
			return line, err
		}
	}
	return line, f.ErrTooLong
}

// IsNumber reports whether s is a decimal number of at most max digits, with
// no sign and no leading zero except for "0" itself.
func IsNumber(s string, max int) bool {
	if s == "" || len(s) > max || (s[0] == '0' && len(s) > 1) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
