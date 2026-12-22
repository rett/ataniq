package snapshotcodec

import (
	"fmt"
	"strings"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
)

// DecodeRecentRow decodes one bounded history row without hyperlinks.
func DecodeRecentRow(b []byte) (uv.Line, error) {
	if len(b) > MaxRecentRowBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrBadRecentRow, len(b))
	}
	d := &decoder{b: b}
	nStyles := d.in("styles", 0, MaxCols)
	styles := make([]uv.Style, 0, nStyles)
	for i := 0; i < nStyles && d.err == nil; i++ {
		styles = append(styles, d.style())
	}
	nCells := d.in("cells", 0, MaxCols)
	if d.err == nil && (nCells == 0) != (nStyles == 0) {
		d.fail("%d styles for %d cells", nStyles, nCells)
	}
	line := make(uv.Line, 0, nCells)
	for len(line) < nCells && d.err == nil {
		style := d.in("segment style", 0, nStyles-1)
		n := d.in("segment cells", 1, nCells-len(line))
		for i := 0; i < n && d.err == nil; i++ {
			head := d.in("cell header", 0, vt.MaxClusterBytes<<2|maxCellWidth)
			width, size := head&3, head>>2
			if d.err == nil && (width > maxCellWidth || size > vt.MaxClusterBytes) {
				d.fail("cell header %d", head)
			}
			if d.err == nil && size > len(d.b)-d.off {
				d.fail("truncated")
			}
			if d.err != nil {
				break
			}
			content := string(d.b[d.off : d.off+size])
			d.off += size
			if !utf8.ValidString(content) {
				d.fail("cell content is not UTF-8")
				break
			}
			line = append(line, uv.Cell{Content: content, Width: width, Style: styles[style]})
		}
	}
	if d.err == nil && d.off != len(d.b) {
		d.fail("%d bytes left over", len(d.b)-d.off)
	}
	if d.err != nil {
		return nil, fmt.Errorf("%w: %s", ErrBadRecentRow, strings.TrimPrefix(d.err.Error(), ErrBadSnapshot.Error()+": "))
	}
	return line, nil
}
