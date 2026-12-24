package screen

import (
	"context"
	"errors"
	"strings"
)

// readBlobs judges the file objects of the judged records: their sizes with
// one "cat-file --batch-check" run, and when there are markers the content
// of those within the limits with one "cat-file --batch" run, searched as it
// arrives. The sizes of all entries, each record counted (one object at many
// paths counts at each), over Config.MaxScanBytes is the kind limit: that is
// what a checkout of the new commits would write. Of an object whose content
// is to be judged, a size over Config.MaxBlobBytes is the kind large-file and
// its content is not read. When the next file would take the content read
// over Config.MaxScanBytes, that is the kind limit, and no further file is
// read.
func (r *run) readBlobs(ctx context.Context, files []fileUse) error {
	if len(files) == 0 {
		return nil
	}
	var in strings.Builder
	ids := make([]string, len(files))
	for i, f := range files {
		ids[i] = f.id
		in.WriteString(f.id + "\n")
	}
	var out lines
	out.max = maxBatchHeader
	err := r.git(ctx, []string{"cat-file", "--batch-check"}, strings.NewReader(in.String()),
		int64(len(ids))*(maxBatchHeader+1), &out)
	if err != nil {
		return err
	}
	if err := out.finish(); err != nil || len(out.got) != len(ids) {
		return &gitError{sub: "cat-file", how: "wrote output the screen cannot read", cause: errBadOutput}
	}
	var scan []string
	var sizes []int64
	var total, entries int64
	over, entriesOver := false, false
	for i, line := range out.got {
		id, typ, size, ok := parseBatchLine([]byte(line))
		if !ok || id != ids[i] || typ != "blob" {
			return &gitError{sub: "cat-file", how: "wrote output the screen cannot read", cause: errBadOutput}
		}
		// Each step stays within MaxScanBytes times MaxRecords before the
		// sum stops, so nothing overflows.
		if !entriesOver {
			if size > r.s.cfg.MaxScanBytes {
				entriesOver = true
			} else {
				entries += size * int64(files[i].uses)
				entriesOver = entries > r.s.cfg.MaxScanBytes
			}
		}
		switch {
		case !files[i].content:
		case size > r.s.cfg.MaxBlobBytes:
			r.found[KindLargeFile]++
		case len(r.s.cfg.Markers) == 0 || over:
		case size > r.s.cfg.MaxScanBytes-r.scanned:
			over = true
		default:
			r.scanned += size
			total += size
			scan = append(scan, id)
			sizes = append(sizes, size)
		}
	}
	if over {
		r.found[KindLimit]++
	}
	if entriesOver {
		r.found[KindLimit]++
	}
	if len(scan) == 0 {
		return nil
	}
	in.Reset()
	for _, id := range scan {
		in.WriteString(id + "\n")
	}
	ms := markerScan{s: r.s}
	b := &batchReader{
		want:  scan,
		sizes: sizes,
		typ:   "blob",
		content: func(_ int, p []byte) error {
			ms.write(p)
			return nil
		},
		end: func(int) error {
			if ms.found {
				r.found[KindLoginMarker]++
			}
			ms.reset()
			return nil
		},
	}
	maxOut := total + int64(len(scan))*(maxBatchHeader+2)
	err = r.git(ctx, []string{"cat-file", "--batch"}, strings.NewReader(in.String()), maxOut, b)
	if errors.Is(err, errOutput) {
		// The sizes were read before; more output means the objects
		// changed under the check.
		return &gitError{sub: "cat-file", how: "wrote more than the sizes it gave", cause: errOutput}
	}
	if err != nil {
		return err
	}
	if err := b.finish(); err != nil {
		return &gitError{sub: "cat-file", how: "wrote output the screen cannot read", cause: err}
	}
	return nil
}
