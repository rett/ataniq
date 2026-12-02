package deskgrid

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const (
	bandWords  = "acorn almond anchor anvil apple arrow aspen atlas"
	bandAmber  = "\x1b[0;1;38;2;0;0;0;48;2;240;180;41m"
	bandRed    = "\x1b[0;1;38;2;255;255;255;48;2;192;28;40m"
	bandFixed  = "DEV LAUNCH · waiver acorn almond anchor anvil apple arrow aspen atlas · expires 2026-01-08T00:00:00Z"
	bandExpiry = "2026-01-08T00:00:00Z"
	bandClock  = "2026-01-05T00:00:00Z"
)

func bandTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// bandRow splits what DevBand painted into its runes, with every escape
// sequence taken out, and the sequences themselves in order.
func bandRow(t *testing.T, b []byte) (text string, seqs []string) {
	t.Helper()
	var out strings.Builder
	for len(b) > 0 {
		if b[0] != 0x1b {
			r, n := utf8.DecodeRune(b)
			out.WriteRune(r)
			b = b[n:]
			continue
		}
		end := bytes.IndexAny(b, "Hm")
		if len(b) < 2 || b[1] != '[' || end < 0 {
			t.Fatalf("an escape that is not a cursor move or an SGR: %q", b)
		}
		seqs = append(seqs, string(b[:end+1]))
		b = b[end+1:]
	}
	return out.String(), seqs
}

// bandRowZero checks a band painted cols wide with the fixture: a move to
// row 1, the line (cut, or padded with spaces) in the amber style written
// once, and the reset at the end.
func bandRowZero(t *testing.T, cols int, out []byte) {
	t.Helper()
	if !bytes.HasPrefix(out, MoveTo(nil, 1, 1)) {
		t.Fatalf("the band does not start with a move to row 1: %q", out)
	}
	if !bytes.HasSuffix(out, sgrReset) {
		t.Fatalf("the band does not end with the reset: %q", out)
	}
	if n := bytes.Count(out, []byte(bandAmber)); n != 1 {
		t.Fatalf("the amber style is written %d times, want once: %q", n, out)
	}
	if bytes.Contains(out, []byte(bandRed)) {
		t.Fatalf("an amber band holds the red style: %q", out)
	}
	text, seqs := bandRow(t, out)
	want := bandFixed
	if n := len([]rune(want)); n < cols {
		want += strings.Repeat(" ", cols-n)
	} else {
		want = string([]rune(want)[:cols])
	}
	if text != want {
		t.Fatalf("band runes\n got %q\nwant %q", text, want)
	}
	// Between the style and the closing reset there is nothing but the runes:
	// every cell, the padding too, is in the band style.
	if got := seqs; len(got) != 4 || got[1] != "\x1b[0m" || got[2] != bandAmber || got[3] != "\x1b[0m" {
		t.Fatalf("sequences %q, want move, reset, the band style, reset", got)
	}
	i := bytes.Index(out, []byte(bandAmber)) + len(bandAmber)
	if body := string(out[i : len(out)-len(sgrReset)]); body != want {
		t.Fatalf("cells outside the band style: %q", body)
	}
}

func TestDevLaunchBanner(t *testing.T) {
	notAfter := bandTime(t, bandExpiry)
	now := bandTime(t, bandClock)

	t.Run("DeskRowZero", func(t *testing.T) {
		// The fixture's line is 100 cells: at 80 columns it is cut from the right
		// and fills the row; at 120 it is followed by spaces in the band style.
		for _, cols := range []int{80, 120} {
			bandRowZero(t, cols, DevBand(nil, cols, bandWords, notAfter, now))
		}
		dst := []byte("keep")
		if got := DevBand(dst, 0, bandWords, notAfter, now); string(got) != "keep" {
			t.Fatalf("cols 0 changed dst: %q", got)
		}
		if got := DevBand(dst, -3, bandWords, notAfter, now); string(got) != "keep" {
			t.Fatalf("cols -3 changed dst: %q", got)
		}
	})

	t.Run("RedLastDay", func(t *testing.T) {
		day := notAfter.Add(-24 * time.Hour)
		for _, c := range []struct {
			name    string
			now     time.Time
			red     bool
			expired bool
		}{
			{"one second before the last day", day.Add(-time.Second), false, false},
			{"the last day begins", day, true, false},
			{"one second into the last day", day.Add(time.Second), true, false},
			{"at not_after", notAfter, true, true},
			{"one day after", notAfter.Add(24 * time.Hour), true, true},
		} {
			out := DevBand(nil, 120, bandWords, notAfter, c.now)
			text, urgent := DevBandText(bandWords, notAfter, c.now)
			if urgent != c.red {
				t.Errorf("%s: urgent %v, want %v", c.name, urgent, c.red)
			}
			style := bandAmber
			if c.red {
				style = bandRed
			}
			if !bytes.Contains(out, []byte(style)) {
				t.Errorf("%s: the band lacks %q: %q", c.name, style, out)
			}
			if got := strings.HasSuffix(text, " (expired)"); got != c.expired {
				t.Errorf("%s: text %q, expired %v, want %v", c.name, text, got, c.expired)
			}
			if c.expired && text != bandFixed+" (expired)" {
				t.Errorf("%s: text %q", c.name, text)
			}
		}
	})

	t.Run("TextRule", func(t *testing.T) {
		text, urgent := DevBandText(bandWords, notAfter, now)
		if text != bandFixed || urgent {
			t.Fatalf("fixture: %q urgent %v, want %q amber", text, urgent, bandFixed)
		}
		for _, c := range []struct{ name, words, bad string }{
			{"seven words", "acorn almond anchor anvil apple arrow aspen", ""},
			{"nine words", bandWords + " acorn", ""},
			{"a double space", "acorn  almond anchor anvil apple arrow aspen atlas", ""},
			{"a leading space", " " + bandWords, ""},
			{"a trailing space", bandWords + " ", ""},
			{"an upper-case letter", "Acorn almond anchor anvil apple arrow aspen atlas", "Acorn"},
			{"a digit", "acorn4 almond anchor anvil apple arrow aspen atlas", "acorn4"},
			{"a 17-letter word", "abcdefghijklmnopq almond anchor anvil apple arrow aspen atlas", "abcdefghijklmnopq"},
			{"an ESC", "acorn\x1b[31m almond anchor anvil apple arrow aspen atlas", "\x1b"},
			{"a NUL", "acorn\x00 almond anchor anvil apple arrow aspen atlas", "\x00"},
			{"a middle dot", "acorn·almond anchor anvil apple arrow aspen atlas aspen", "acorn·"},
			{"empty", "", ""},
		} {
			text, urgent := DevBandText(c.words, notAfter, now)
			want := "DEV LAUNCH · waiver words unreadable · expires " + bandExpiry
			if text != want || !urgent {
				t.Errorf("%s: %q urgent %v, want %q urgent", c.name, text, urgent, want)
			}
			if c.bad != "" && strings.Contains(text, c.bad) {
				t.Errorf("%s: %q reached the text", c.name, c.bad)
			}
			if strings.Contains(text, "almond") || strings.Contains(text, "atlas") {
				t.Errorf("%s: a word of an unreadable value reached the text: %q", c.name, text)
			}
		}
		text, urgent = DevBandText(bandWords, time.Time{}, now)
		if text != "DEV LAUNCH · waiver "+bandWords+" · expires unknown" || !urgent {
			t.Errorf("zero not_after: %q urgent %v", text, urgent)
		}
		zone := time.FixedZone("east", 9*3600)
		text, _ = DevBandText(bandWords, notAfter.In(zone), now)
		if text != bandFixed {
			t.Errorf("another zone: %q, want the UTC form %q", text, bandFixed)
		}
	})

	t.Run("OnlyBuiltSequences", func(t *testing.T) {
		for _, w := range []string{
			"acorn\x1b]52;c;aGk=\x07 almond anchor anvil apple arrow aspen atlas",
			"\x9b31m acorn almond anchor anvil apple arrow aspen",
			"acorn\r\nalmond\tanchor anvil apple arrow aspen atlas",
			"\xff\xfe acorn",
		} {
			for _, now := range []time.Time{now, notAfter.Add(time.Hour)} {
				out := DevBand(nil, 100, w, notAfter, now)
				for i := 0; i < len(out); i++ {
					c := out[i]
					if c == 0x1b {
						rest := out[i:]
						if !bytes.HasPrefix(rest, MoveTo(nil, 1, 1)) && !bytes.HasPrefix(rest, sgrReset) &&
							!bytes.HasPrefix(rest, []byte(bandAmber)) && !bytes.HasPrefix(rest, []byte(bandRed)) {
							t.Fatalf("%q: an escape this package does not build: %q", w, rest)
						}
						continue
					}
					if c < 0x20 || c == 0x7f {
						t.Fatalf("%q: control byte %#x in the band", w, c)
					}
				}
				if bytes.Contains(out, []byte("\xc2\x9b")) || bytes.Contains(out, []byte("\xc2\x9d")) {
					t.Fatalf("%q: a C1 control in the band", w)
				}
				text, _ := bandRow(t, out)
				if !strings.Contains(text, "words unreadable") {
					t.Fatalf("%q: hostile words drawn: %q", w, text)
				}
			}
		}
	})

	t.Run("NarrowKeepsDevLaunch", func(t *testing.T) {
		for _, c := range []struct {
			cols int
			want string
		}{{10, "DEV LAUNCH"}, {4, "DEV "}, {1, "D"}} {
			text, _ := bandRow(t, DevBand(nil, c.cols, bandWords, notAfter, now))
			if text != c.want {
				t.Errorf("at %d columns: %q, want %q", c.cols, text, c.want)
			}
		}
	})
}
