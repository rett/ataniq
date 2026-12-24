package sessionpane

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

// refHarvest is harvest as it was before rows that share their cells were
// encoded once: every line is encoded, and the result is the reference of the
// tests below.
func refHarvest(p *Pane) {
	r := p.ring
	if r == nil {
		return
	}
	n := p.emu.ScrollbackLen()
	if n == 0 {
		return
	}
	lines := p.emu.Scrollback().Lines()
	if n >= r.window {
		r.approx = true
	}
	s := &p.sens
	omit := func() bool {
		if s.on {
			return true
		}
		if s.tail > 0 {
			s.tail--
			return true
		}
		return false
	}
	first := max(0, n-r.maxRows)
	if first > 0 {
		for range first {
			omit()
		}
		r.skip(first)
	}
	for _, line := range lines[first:] {
		if omit() {
			r.addOmitted(1)
		} else {
			r.addRow(EncodeRecentRow(line))
		}
	}
	p.emu.SetScrollbackSize(0)
	p.emu.SetScrollbackSize(r.window)
}

// refWrite feeds b as Write does, in the same slices, and takes the rows out
// of the emulator with refHarvest after each.
func refWrite(p *Pane, b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	step := min(writeSlice, max(1, p.ring.window-1))
	for len(b) > 0 {
		n := min(len(b), step)
		p.write(b[:n])
		refHarvest(p)
		b = b[n:]
	}
}

// ringDiff describes how two rings differ, or returns "" when they are the
// same in every number and every live entry.
func ringDiff(a, b *recentRing) string {
	var d []string
	num := func(name string, x, y any) {
		if x != y {
			d = append(d, fmt.Sprintf("%s %v != %v", name, x, y))
		}
	}
	num("rows", a.rows, b.rows)
	num("bytes", a.bytes, b.bytes)
	num("oldest", a.oldest, b.oldest)
	num("next", a.next, b.next)
	num("approx", a.approx, b.approx)
	la, lb := a.live(), b.live()
	num("entries", len(la), len(lb))
	if len(la) == len(lb) {
		for i := range la {
			x, y := la[i], lb[i]
			switch {
			case x.Omitted != y.Omitted:
				d = append(d, fmt.Sprintf("entry %d omitted %d != %d", i, x.Omitted, y.Omitted))
			case (x.Row == nil) != (y.Row == nil):
				d = append(d, fmt.Sprintf("entry %d: one has a row and one has none", i))
			case !bytes.Equal(x.Row, y.Row):
				d = append(d, fmt.Sprintf("entry %d: the bytes differ", i))
			}
			if len(d) > 5 {
				break
			}
		}
	}
	return strings.Join(d, "; ")
}

// distinctRows is the number of different byte slices among the live entries
// that have a row.
func distinctRows(r *recentRing) int {
	seen := map[*byte]bool{}
	for _, e := range r.live() {
		if len(e.Row) > 0 {
			seen[&e.Row[0]] = true
		}
	}
	return len(seen)
}

// TestRecentRowsAreWhatEncodingEachGives: whatever a session writes, a ring
// that encodes a row once for a run of lines that share their cells holds
// what a ring that encodes every line holds.
func TestRecentRowsAreWhatEncodingEachGives(t *testing.T) {
	pieces := []string{
		"\x1b[200S", "\x1b[3S", "\x1b[S",
		"\x1b[H\x1b[200M", "\x1b[H\x1b[2M", "\x1b[H\x1b[M",
		"\x1b[999;1H\n", "\x1b[999;1H\n\n\n", "\x1b[999;1H\x1bD",
		"\x1b[2J", "\x1b[J", "\x1b[1K\n", "\x1b[3J",
		"\x1b[2T", "\x1b[L",
		"\x1b[41m", "\x1b[42m", "\x1b[0m", "\x1b[7m",
		"\x1b[2;4r", "\x1b[r",
		"\x1b[?1049h", "\x1b[?1049l", "\x1bc",
		"\x1b]8;;http://x.test/\x07link\x1b]8;;\x07",
		"\x1b[31mred\x1b[0m",
		"\u6f22\u5b57",
		"word",
		"q\x1b[60b",
		"\x1b[41m\x1b[200S\x1b[42m\x1b[200S",
		"a\r\nb\r\nc\r\n",
		strings.Repeat("\x1b[8S", 1024),
	}
	var shared, omitted, evicted, approximate bool
	for seed := range uint64(40) {
		rng := rand.New(rand.NewPCG(seed, 17))
		o := Options{RecentRows: []int{1, 3, 50, 2000}[seed%4]}
		if seed/4%2 == 1 {
			o.RecentBytes = 1500
		}
		cols, rows := 2+rng.IntN(20), 1+rng.IntN(8)
		a, b := New(cols, rows, o), New(cols, rows, o)
		for step := range 300 {
			switch k := rng.IntN(12); {
			case k == 0:
				on := !a.Sensitive()
				a.SetSensitive(on)
				b.SetSensitive(on)
			case k == 1:
				cols, rows = 2+rng.IntN(20), 1+rng.IntN(8)
				a.Resize(cols, rows)
				b.Resize(cols, rows)
			default:
				var in strings.Builder
				for range 1 + rng.IntN(6) {
					in.WriteString(pieces[rng.IntN(len(pieces))])
				}
				a.Write([]byte(in.String()))
				refWrite(b, []byte(in.String()))
			}
			a.mu.Lock()
			b.mu.Lock()
			if d := ringDiff(a.ring, b.ring); d != "" {
				t.Errorf("seed %d step %d: %s", seed, step, d)
			}
			withRows := 0
			for _, e := range a.ring.live() {
				omitted = omitted || e.Row == nil
				if e.Row != nil {
					withRows++
				}
			}
			shared = shared || withRows > distinctRows(a.ring)
			evicted = evicted || a.ring.oldest > 0
			approximate = approximate || a.ring.approx
			b.mu.Unlock()
			a.mu.Unlock()
			if t.Failed() {
				break
			}
		}
		a.Close()
		b.Close()
		if t.Failed() {
			return
		}
	}
	if !shared || !omitted || !evicted || !approximate {
		t.Errorf("the streams did not reach every case: shared rows %v, omitted interval %v, eviction %v, approximate %v",
			shared, omitted, evicted, approximate)
	}
}

// TestRecentRowsOfOneMarkAreEncodedOnce: lines that scroll off with one
// background are one row of the emulator, and the ring encodes it once for
// them, which is a small part of the work of encoding each. The work is
// counted against the old way and not against a number, so that the race
// detector, which may count allocations differently, cannot refuse it.
func TestRecentRowsOfOneMarkAreEncodedOnce(t *testing.T) {
	flood := func(prefix, unit string, times int) (setup, stream []byte) {
		return []byte(prefix + "\x1b[200S"), []byte(strings.Repeat(unit, times))
	}
	cases := []struct {
		name          string
		setup, stream []byte
		own           int // rows with bytes of their own in the full ring
	}{
		{name: "BackgroundOneMark", own: 1},
		{name: "NoBackground", own: 1},
		{name: "TwoBackgrounds", own: 10},
	}
	cases[0].setup, cases[0].stream = flood("\x1b[41m", "\x1b[200S", 333)
	cases[1].setup, cases[1].stream = flood("", "\x1b[200S", 333)
	cases[2].setup, cases[2].stream = flood("", "\x1b[41m\x1b[200S\x1b[42m\x1b[200S", 90)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			const cols, rows, ring = 500, 200, 2000
			if len(c.stream) > ring {
				t.Fatalf("the stream is %d bytes: it is more than one slice", len(c.stream))
			}
			a, b := New(cols, rows, Options{RecentRows: ring}), New(cols, rows, Options{RecentRows: ring})
			defer a.Close()
			defer b.Close()
			a.Write(c.setup)
			refWrite(b, c.setup)
			n := testing.AllocsPerRun(5, func() { a.Write(c.stream) })
			m := testing.AllocsPerRun(5, func() { refWrite(b, c.stream) })
			t.Logf("allocations for a stream: %v, and %v with each row encoded", n, m)
			if n*10 > m {
				t.Errorf("allocations %v are not a tenth of %v: rows are encoded again", n, m)
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			r := a.ring
			if r.rows != ring {
				t.Errorf("the ring has %d rows, want %d", r.rows, ring)
			}
			if got := distinctRows(r); got != c.own {
				t.Errorf("%d rows have bytes of their own, want %d", got, c.own)
			}
			var sum int
			for _, e := range r.live() {
				sum += len(e.Row) + entryCharge
			}
			if sum != r.bytes {
				t.Errorf("the ring is charged %d bytes, its entries are %d", r.bytes, sum)
			}
		})
	}
	t.Run("SameCells", func(t *testing.T) {
		line := make(uv.Line, 4)
		clone := append(uv.Line(nil), line...)
		for _, c := range []struct {
			name string
			a, b uv.Line
			want bool
		}{
			{"a line and itself", line, line, true},
			{"empty and nil", uv.Line{}, nil, true},
			{"a line and its clone", line, clone, false},
			{"a shorter part of it", line, line[:3], false},
			{"a line and nil", line, nil, false},
		} {
			if got := sameCells(c.a, c.b); got != c.want {
				t.Errorf("%s: %v, want %v", c.name, got, c.want)
			}
		}
	})
}
