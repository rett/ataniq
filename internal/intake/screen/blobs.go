package screen

import (
	"context"
	"errors"
	"strings"
)

// readBlobs judges the file objects ids, each once: their sizes with one
// "cat-file --batch-check" run, and when there are markers the content of
// those within the limits with one "cat-file --batch" run, searched as it
// arrives. A file over Config.MaxBlobBytes is the kind large-file and its
// content is not read. When the next file would take the content read over
// Config.MaxScanBytes, that is the kind limit, and no further file is read.
func (r *run) readBlobs(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	var in strings.Builder
	for _, id := range ids {
		in.WriteString(id + "\n")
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
	var total int64
	over := false
	for i, line := range out.got {
		id, typ, size, ok := parseBatchLine([]byte(line))
		if !ok || id != ids[i] || typ != "blob" {
			return &gitError{sub: "cat-file", how: "wrote output the screen cannot read", cause: errBadOutput}
		}
		switch {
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
