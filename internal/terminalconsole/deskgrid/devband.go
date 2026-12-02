package deskgrid

import "time"

// The dev launch band: one row at the top of every screen while the daemon
// runs in the dev launch mode. This file holds its one text rule, which the
// desk and the console share, and its painter for the desk's screen.

// The band's colours: bold black on amber, and bold white on red in the last
// day of the waiver, after it, and when a part of it cannot be read.
var (
	devBandFG       = RGB(0x00, 0x00, 0x00)
	devBandBG       = RGB(0xf0, 0xb4, 0x29)
	devBandUrgentFG = RGB(0xff, 0xff, 0xff)
	devBandUrgentBG = RGB(0xc0, 0x1c, 0x28)
)

// DevBandColors returns the band's foreground and background as red, green
// and blue: amber, or red when urgent. The console paints with the same pairs.
func DevBandColors(urgent bool) (fg, bg [3]uint8) {
	f, b := devBandFG, devBandBG
	if urgent {
		f, b = devBandUrgentFG, devBandUrgentBG
	}
	return rgbOf(f), rgbOf(b)
}

func rgbOf(c Color) [3]uint8 {
	return [3]uint8{uint8(c >> 16), uint8(c >> 8), uint8(c)}
}

// devBandWordsOK reports whether s is the waiver's words as the wire carries
// them: exactly eight words of 1 to 16 bytes of a-z, one space apart.
func devBandWordsOK(s string) bool {
	words, n := 0, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= 'a' && c <= 'z':
			n++
			if n > 16 {
				return false
			}
		case c == ' ':
			if n == 0 {
				return false
			}
			words++
			n = 0
		default:
			return false
		}
	}
	if n == 0 {
		return false
	}
	return words+1 == 8
}

// DevBandText is the band's line, DEV LAUNCH · waiver WORDS · expires T, and
// whether it is urgent (drawn red). WORDS is words when it is the waiver's
// eight words and the fixed text "words unreadable" otherwise, so no other
// byte of words reaches the line. T is notAfter in UTC, in the waiver's own
// form (2006-01-02T15:04:05Z), or "unknown" when notAfter is zero; at or after
// notAfter the line ends " (expired)". The line is urgent from 24 hours before
// notAfter on, and whenever the words or the time cannot be read.
func DevBandText(words string, notAfter, now time.Time) (text string, urgent bool) {
	w := words
	if !devBandWordsOK(words) {
		w, urgent = "words unreadable", true
	}
	t := "unknown"
	if notAfter.IsZero() {
		urgent = true
	} else {
		t = notAfter.UTC().Format("2006-01-02T15:04:05Z")
		if !now.Before(notAfter.Add(-24 * time.Hour)) {
			urgent = true
		}
	}
	text = "DEV LAUNCH · waiver " + w + " · expires " + t
	if !notAfter.IsZero() && !now.Before(notAfter) {
		text += " (expired)"
	}
	return text, urgent
}

// DevBand appends the bytes that paint the band across screen row 1, cols
// wide: the line of DevBandText and spaces up to cols, every cell bold in the
// band's colours. A row too narrow for the line cuts it from the right, so
// DEV LAUNCH is what is left last. It returns dst unchanged when cols is
// below 1. The broker draws it last, so that nothing it draws covers it.
func DevBand(dst []byte, cols int, words string, notAfter, now time.Time) []byte {
	pane := Rect{Row: 1, Col: 1, Rows: 1, Cols: cols}
	if !pane.Valid() {
		return dst
	}
	text, urgent := DevBandText(words, notAfter, now)
	fg, bg := devBandFG, devBandBG
	if urgent {
		fg, bg = devBandUrgentFG, devBandUrgentBG
	}
	row := make([]Cell, 0, cols)
	used := 0
	for _, r := range text {
		w := RuneWidth(r)
		if used+w > cols {
			break
		}
		row = append(row, Cell{Rune: r, FG: fg, BG: bg, Attrs: Bold})
		used += w
	}
	for ; used < cols; used++ {
		row = append(row, Cell{Rune: ' ', FG: fg, BG: bg, Attrs: Bold})
	}
	return Draw(dst, pane, &Grid{Rows: [][]Cell{row}})
}
