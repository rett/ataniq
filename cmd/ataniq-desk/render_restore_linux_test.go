package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/sessionpane/snapshotcodec"
)

// frames is what the broker writes to a renderer, one operation after another.
type frames struct {
	t *testing.T
	bytes.Buffer
}

func (f *frames) add(kind deskgrid.Kind, payload []byte) {
	f.t.Helper()
	if err := deskgrid.WriteFrame(f, kind, payload); err != nil {
		f.t.Fatal(err)
	}
}

func (f *frames) output(s string) {
	f.t.Helper()
	f.add(deskgrid.KindBytes, []byte(s))
}

func (f *frames) resize(rows, cols int) {
	f.t.Helper()
	f.add(deskgrid.KindResize, frameData(f.t)(deskgrid.ResizePayload(rows, cols)))
}

func (f *frames) snapshot(b []byte) {
	f.t.Helper()
	if err := deskgrid.WriteSnapshot(f, b); err != nil {
		f.t.Fatal(err)
	}
}

// render runs the renderer's loop in this process over in, with a descriptor
// check and a confinement that do nothing.
func render(t *testing.T, in io.Reader) (grids []*deskgrid.Grid, log string, code int) {
	t.Helper()
	var out, logw bytes.Buffer
	nothing := func() error { return nil }
	code = runRenderer(in, &out, &logw, renderDeps{checkFDs: nothing, confine: nothing})
	for {
		g, err := deskgrid.DecodeGrid(&out)
		if errors.Is(err, io.EOF) {
			return grids, logw.String(), code
		}
		if err != nil {
			t.Fatal(err)
		}
		grids = append(grids, g)
	}
}

// renderAll is render for frames that are all accepted: one grid for each of
// the operations and nothing in the log.
func renderAll(t *testing.T, in io.Reader, operations int) []*deskgrid.Grid {
	t.Helper()
	grids, log, code := render(t, in)
	if code != renderOK || log != "" || len(grids) != operations {
		t.Fatalf("exit %d, log %q, %d grids, want %d", code, log, len(grids), operations)
	}
	return grids
}

// denseScreen is output that fills a screen so that no two neighbouring cells
// are alike: the snapshot of a large one takes several chunks.
func denseScreen(rows, cols int) string {
	var b strings.Builder
	for y := range rows {
		fmt.Fprintf(&b, "\x1b[%d;1H", y+1)
		for x := range cols {
			b.WriteByte('a' + byte((x+y)%26))
		}
	}
	return b.String()
}

func TestRendererRestoresSnapshot(t *testing.T) {
	const rows, cols = 100, 300
	// A state that the later output depends on: margins, a pen and a cursor.
	before := denseScreen(rows, cols) + "\x1b]2;TITLE-NEVER-DRAWN\a\x1b[2;5r\x1b[32m\x1b[5;4H"
	after := "NEXT\r\n\tREADY"
	control := newPicture(rows, cols)
	defer control.close()

	snap := snapshotOf(t, cols, rows, before)
	if chunks := (len(snap)-1)/(deskgrid.MaxPayload-8) + 1; chunks < 3 {
		t.Fatalf("a snapshot of %d bytes is %d chunks", len(snap), chunks)
	}
	in := &frames{t: t}
	in.resize(17, 60)
	in.output("OLD\x1b[3;") // the sequence it leaves open ends with the snapshot
	in.snapshot(snap)
	in.output(after)
	grids := renderAll(t, in, 4)

	control.write([]byte(before))
	if !reflect.DeepEqual(grids[2], control.grid()) {
		t.Errorf("the restored screen differs from the holder's:\n%.400s", gridText(grids[2]))
	}
	control.write([]byte(after))
	if !reflect.DeepEqual(grids[3], control.grid()) {
		t.Errorf("the screen after later output differs from the holder's:\n%.2000s", gridText(grids[3]))
	}
	text := gridText(grids[3])
	if !strings.Contains(text, "NEXT") || !strings.Contains(text, "READY") || strings.Contains(text, "TITLE") || strings.Contains(text, "OLD") {
		t.Errorf("the screen after later output:\n%.2000s", text)
	}
}

// A reset after a snapshot is empty at the pane's size, not the snapshot's.
func TestRendererResetAfterSnapshot(t *testing.T) {
	in := &frames{t: t}
	in.resize(5, 20)
	in.snapshot(snapshotOf(t, 40, 9, "SNAPPED"))
	in.add(deskgrid.KindReset, nil)
	in.output("LIVE")
	grids := renderAll(t, in, 4)
	size := func(g *deskgrid.Grid) [2]int { return [2]int{len(g.Rows), len(g.Rows[0])} }
	if got := size(grids[1]); got != [2]int{9, 40} || !strings.HasPrefix(gridText(grids[1]), "SNAPPED") {
		t.Errorf("restored %v:\n%s", got, gridText(grids[1]))
	}
	if got := size(grids[2]); got != [2]int{5, 20} || strings.Trim(gridText(grids[2]), "\n") != "" {
		t.Errorf("reset to %v:\n%s", got, gridText(grids[2]))
	}
	if got := strings.TrimRight(gridText(grids[3]), "\n"); got != "LIVE" {
		t.Errorf("after the reset: %q", got)
	}
}

func TestRendererRefusals(t *testing.T) {
	const secret = "SECRET-ON-SCREEN"
	good := snapshotOf(t, 300, 100, denseScreen(100, 300)+"\x1b[H"+secret)
	// One byte past the end: the decoder reads every cell before it refuses.
	corrupt := append(bytes.Clone(good), 0)
	first := func(f *frames) []byte { // the frame of the first chunk alone
		whole := &frames{t: f.t}
		whole.snapshot(good)
		return whole.Next(5 + deskgrid.MaxPayload)
	}
	for _, tc := range []struct {
		name string
		in   func(*frames)
		log  string
	}{
		{"corrupt snapshot", func(f *frames) { f.snapshot(corrupt) }, "render: snapshot not decoded\n"},
		{"not a snapshot", func(f *frames) { f.snapshot([]byte(secret)) }, "render: snapshot not decoded\n"},
		{"frame inside a snapshot", func(f *frames) { f.Write(first(f)); f.output(secret) }, "render: snapshot frames refused\n"},
		{"snapshot cut short", func(f *frames) { f.Write(first(f)) }, "render: snapshot frames refused\n"},
		// The frame reader knows the kinds too, and refuses this one first.
		{"unknown kind", func(f *frames) {
			f.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(secret))), 99))
			f.WriteString(secret)
		}, "render: frame: deskgrid: invalid frame: kind 99\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := &frames{t: t}
			tc.in(in)
			grids, log, code := render(t, in)
			if code != renderFailed || log != tc.log || len(grids) != 0 {
				t.Errorf("exit %d, log %q, %d grids, want log %q", code, log, len(grids), tc.log)
			}
		})
	}

	// What the frame reader or the decoder refuses first is refused by the
	// renderer itself as well, and the picture stays as it was.
	p := newPicture(5, 20)
	defer p.close()
	p.write([]byte("KEPT"))
	was := p.grid()
	st, _, err := snapshotcodec.Decode(good)
	if err != nil {
		t.Fatal(err)
	}
	st.Screens[1].Cells = st.Screens[1].Cells[1:]
	for _, tc := range []struct {
		name string
		got  error
		want error
	}{
		{"unknown kind", p.apply(nil, deskgrid.Frame{Kind: 99, Payload: []byte(secret)}), errKind},
		{"no kind", p.apply(nil, deskgrid.Frame{}), errKind},
		{"bad resize", p.apply(nil, deskgrid.Frame{Kind: deskgrid.KindResize, Payload: []byte(secret)}), errResize},
		{"refused state", p.restore(st), errSnapshotState},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, tc.got, tc.want)
		}
	}
	if !reflect.DeepEqual(p.grid(), was) {
		t.Errorf("a refused frame changed the picture:\n%s", gridText(p.grid()))
	}
}

func TestRendererSameSizeResize(t *testing.T) {
	const rows, cols = 6, 30
	// Margins on rows 2 to 4 and one tab stop, at column 6, with a row above
	// and a row below the margins that scrolling must not move.
	before := "\x1b[1;1Htop\x1b[2;1Hgone\x1b[5;1Hbelow\x1b[3g\x1b[1;6H\x1bH\x1b[2;4r\x1b[4;1H"
	after := "\r\n\tX"
	want := "top\n\n\n     X\nbelow\n"
	for _, tc := range []struct {
		name  string
		start func(*frames)
	}{
		{"after output", func(f *frames) { f.resize(rows, cols); f.output(before) }},
		{"after a snapshot", func(f *frames) { f.resize(4, 10); f.snapshot(snapshotOf(t, cols, rows, before)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := &frames{t: t}
			tc.start(in)
			in.resize(rows, cols)
			in.output(after)
			grids := renderAll(t, in, 4)
			if !reflect.DeepEqual(grids[1], grids[2]) {
				t.Errorf("a resize to the same size changed the screen:\n%s", gridText(grids[2]))
			}
			if got := gridText(grids[3]); got != want {
				t.Errorf("margins or tab stops were lost: got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestRendererHasNoScrollback(t *testing.T) {
	p := newPicture(3, 500)
	defer p.close()
	st, _, err := snapshotcodec.Decode(fixtureSnapshot(t, 500, 3))
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"start", "restore", "replace", "reset"} {
		switch step {
		case "restore", "replace":
			if err := p.restore(st); err != nil {
				t.Fatal(err)
			}
		case "reset":
			p.reset()
		}
		p.write(bytes.Repeat(append(bytes.Repeat([]byte("x"), 499), '\r', '\n'), 8))
		if n := p.emu.ScrollbackLen(); n != 0 {
			t.Errorf("%s retained %d rows", step, n)
		}
	}
}

// The decoder and the restore need nothing that the confinement takes away: a
// real confined child restores the largest screen.
func TestRendererRestoresConfined(t *testing.T) {
	const rows, cols = snapshotcodec.MaxRows, snapshotcodec.MaxCols
	v, err := startView(staticTestRenderer(t), []string{renderArg}, 24, 80, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if err := v.restore(snapshotOf(t, cols, rows, denseScreen(rows, cols)+"\x1b[200;1H")); err != nil {
		t.Fatalf("%v (log %q)", err, v.Log())
	}
	if err := v.Feed([]byte("READY")); err != nil {
		t.Fatalf("%v (log %q)", err, v.Log())
	}
	waitGrid(t, v, "READY")
	if g := v.Grid(); len(g.Rows) != rows || len(g.Rows[0]) != cols {
		t.Errorf("a grid of %dx%d", len(g.Rows), len(g.Rows[0]))
	}
}
