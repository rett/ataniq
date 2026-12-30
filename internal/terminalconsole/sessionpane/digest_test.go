package sessionpane

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"image/color"
	"strconv"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

// Construct the v2 bytes independently of the digest and snapshot encoders.
// The row repeats across several buffer flushes, including a run of the
// first link across the row boundary. Each row also adds a distinct link
// with the same URL, exercising first-use numbering as the table grows.
func TestDigestCompatibility(t *testing.T) {
	const cols, rows = 6, 80
	p := New(cols, rows, Options{})
	defer p.Close()
	p.Write([]byte("\x1b]0;β\x07"))
	st := EmulatorState(p)
	st.Alt = true
	st.Modes = []vt.ModeState{
		{Mode: ansi.ModeInsertReplace, Setting: ansi.ModeSet},
		{Mode: ansi.ModeLineFeedNewLine, Setting: ansi.ModeReset},
		{Mode: ansi.ModeAutoWrap, Setting: ansi.ModeSet},
	}
	sc := &st.Screens[1]
	sc.Cursor.X, sc.Cursor.Y, sc.Cursor.Style = 3, 42, 259
	sc.Cursor.Hidden, sc.Cursor.Steady = false, true
	url := strings.Repeat("u", 2048)
	a := uv.Link{URL: url, Params: "z"}
	sc.Links = []uv.Link{a}
	other := color.RGBA64{R: 0x1234, G: 0x5678, B: 0x9abc, A: 0xffff}
	row := []uv.Cell{
		{Width: 1, Content: "é", Link: a, Style: uv.Style{
			Attrs: 129, Underline: 3, Fg: ansi.BasicColor(7), Bg: ansi.IndexedColor(200),
			UnderlineColor: color.Alpha16{A: 0xabcd},
		}},
		{Width: 2, Content: "界", Link: a, Style: uv.Style{
			Fg: color.RGBA{R: 1, G: 2, B: 3, A: 4}, Bg: color.CMYK{C: 5, M: 6, Y: 7, K: 8},
		}},
		{},
		{Width: 1, Content: "x", Style: uv.Style{Fg: other, Bg: other, UnderlineColor: other}},
		{Width: 1, Content: " ", Link: uv.Link{Params: "ignored"}},
		{Width: 1, Content: "!", Link: a},
	}
	for y := range rows {
		row[3].Link = uv.Link{URL: url, Params: strconv.Itoa(y)}
		sc.Links = append(sc.Links, row[3].Link)
		copy(sc.Cells[y*cols:], row)
	}
	if err := SetEmulatorState(p, st); err != nil {
		t.Fatal(err)
	}

	var want bytes.Buffer
	word := func(n uint32) { binary.Write(&want, binary.BigEndian, n) }
	str := func(s string) {
		word(uint32(len(s)))
		want.WriteString(s)
	}
	cell := func(width uint32, content string, style []byte, link uint32) {
		word(width)
		str(content)
		want.Write(style)
		word(link)
	}
	want.WriteString("ataniq sessionpane digest v2\n")
	word(cols)
	word(rows)
	plain := []byte{0, 0, 0, 0, 0}
	fallback := []byte{255, 0x12, 0x34, 0x56, 0x78, 0x9a, 0xbc, 0xff, 0xff}
	allFallback := append([]byte{0, 0}, bytes.Repeat(fallback, 3)...)
	for y := range rows {
		cell(1, "é", []byte{129, 3, 1, 7, 2, 200, 5, 0xab, 0xcd}, 1)
		cell(2, "界", []byte{0, 0, 3, 1, 2, 3, 4, 4, 5, 6, 7, 8, 0}, 1)
		cell(0, "", plain, 0)
		cell(1, "x", allFallback, uint32(y+2))
		cell(1, " ", plain, 0)
		cell(1, "!", plain, 1)
	}
	word(rows + 1)
	str(url)
	str("z")
	for y := range rows {
		str(url)
		str(strconv.Itoa(y))
	}
	// Cursor, ANSI modes, DEC modes and title.
	word(3)
	word(42)
	want.WriteByte(1)
	word(259)
	want.WriteByte(0)
	word(1)
	word(4)
	word(1)
	word(7)
	str("β")

	var encoded bytes.Buffer
	p.writeDigest(&encoded)
	if encoded.Len() != want.Len() {
		t.Fatalf("got %d bytes, want %d", encoded.Len(), want.Len())
	}
	for i, got := range encoded.Bytes() {
		if expected := want.Bytes()[i]; got != expected {
			t.Fatalf("v2 byte %d = %02x, want %02x", i, got, expected)
		}
	}
	if got, expected := p.Digest(), sha256.Sum256(want.Bytes()); got != expected {
		t.Fatalf("Digest = %x, want %x", got, expected)
	}
}

// Match the screen size, cell lengths and link patterns of the timing test.
// Keep construction out of the measurements of the locked Digest call.
func BenchmarkDigest(b *testing.B) {
	const cells = MaxCols * MaxRows
	links := make([]uv.Link, vt.MaxLiveLinks)
	for i := range links {
		prefix := strconv.Itoa(i)
		links[i] = uv.Link{
			URL:    prefix + strings.Repeat("u", vt.MaxLinkURL-len(prefix)),
			Params: strings.Repeat("p", vt.MaxLinkParams),
		}
	}
	content := "a" + strings.Repeat("ั", 21)
	for _, pattern := range []string{"runs", "alternating"} {
		b.Run(pattern, func(b *testing.B) {
			p := New(MaxCols, MaxRows, Options{})
			defer p.Close()
			for i := range cells {
				n := i * len(links) / cells
				if pattern == "alternating" {
					n = i % len(links)
				}
				SetCell(p, i%MaxCols, i/MaxCols, &uv.Cell{
					Content: content, Width: 1, Link: links[n],
					Style: uv.Style{
						Fg:             color.RGBA{R: byte(i >> 16), G: byte(i >> 8), B: byte(i), A: 255},
						Bg:             color.CMYK{C: byte(i), M: byte(i >> 8), Y: byte(i >> 16), K: 1},
						UnderlineColor: color.RGBA{R: byte(i), G: byte(i >> 8), B: byte(i >> 16), A: 255},
						Attrs:          uv.AttrBold,
						Underline:      uv.UnderlineCurly,
					},
				})
			}
			b.ReportAllocs()
			for b.Loop() {
				p.Digest()
			}
		})
	}
}
