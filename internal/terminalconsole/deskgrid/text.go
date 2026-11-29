package deskgrid

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Replacement is what stands for a rune that may not be shown.
const Replacement = '�'

// Printable reports whether r may appear on the screen: a letter, mark,
// number, punctuation or symbol, or a space character. It refuses the C0 and C1
// controls and DEL, format characters (zero-width joiners, bidirectional
// controls, tags), line and paragraph separators, private-use and unassigned
// code points, surrogates and anything above U+10FFFF.
func Printable(r rune) bool {
	if r == Replacement {
		return true
	}
	return unicode.IsPrint(r) || unicode.Is(unicode.Zs, r)
}

// FilterRune is r when it is printable and Replacement otherwise.
func FilterRune(r rune) rune {
	if Printable(r) {
		return r
	}
	return Replacement
}

// FilterText returns s with every rune that is not printable replaced by
// Replacement, and every byte that is not valid UTF-8 as well (one
// replacement for each such byte). The result has no control character, so
// it holds no escape sequence, no newline and no tab. Every string that comes
// from the daemon passes through it before it is drawn: it can carry text a
// lead wrote.
func FilterText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 {
			b.WriteRune(Replacement)
		} else {
			b.WriteRune(FilterRune(r))
		}
		i += n
	}
	return b.String()
}
