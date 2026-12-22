package snapshotcodec

import (
	"strings"
	"unicode/utf8"
)

// CleanTitle makes a title safe to show: invalid UTF-8 becomes U+FFFD,
// control characters, line separators and bidirectional formatting
// characters are dropped, and the result is cut, at a character boundary, to
// MaxTitle bytes. Only the first 4*MaxTitle bytes are read. cut is true when
// the length cap lost something: the input was over 4*MaxTitle bytes, or a
// character did not fit in MaxTitle.
func CleanTitle(b []byte) (title string, cut bool) {
	if len(b) > 4*MaxTitle {
		b, cut = b[:4*MaxTitle], true
	}
	var s strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		b = b[n:]
		if dropFromTitle(r) {
			continue
		}
		if s.Len()+utf8.RuneLen(r) > MaxTitle {
			cut = true
			break
		}
		s.WriteRune(r)
	}
	return s.String(), cut
}

func dropFromTitle(r rune) bool {
	switch {
	case r < 0x20, r >= 0x7f && r <= 0x9f:
		return true
	case r == 0x061c, r == 0x200e, r == 0x200f, r == 0x2028, r == 0x2029:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}
