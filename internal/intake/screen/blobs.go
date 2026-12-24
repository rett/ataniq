package screen

import (
	"context"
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
		if !entriesOver {
			var fits bool
			entries, fits = addEntries(entries, size, int64(files[i].uses), r.s.cfg.MaxScanBytes)
			entriesOver = !fits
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
	// The reader checks each size against the one read before, so output
	// over the cap cannot come from objects of the sizes given.
	err = r.git(ctx, []string{"cat-file", "--batch"}, strings.NewReader(in.String()), maxOut, b)
	if err != nil {
		return err
	}
	if err := b.finish(); err != nil {
		return &gitError{sub: "cat-file", how: "wrote output the screen cannot read", cause: err}
	}
	return nil
}

// addEntries adds size times uses (uses at least 1) to sum, when the result
// stays within limit, and reports whether it did; otherwise it returns sum
// as it was. It compares size with what is left of the limit divided by the
// uses, so neither the product nor the sum is formed above limit, and
// nothing can overflow for a sum and a size from 0 to limit.
func addEntries(sum, size, uses, limit int64) (int64, bool) {
	if uses < 1 || size < 0 || size > (limit-sum)/uses {
		return sum, false
	}
	return sum + size*uses, true
}
