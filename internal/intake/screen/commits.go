package screen

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"ataniq/internal/exchange/gitenv"
)

// idLine is the most bytes a line of ids takes: a SHA-256 id and a newline.
const idLine = 65

// errTipNotCommit is the error for a tip that is not a commit of the
// repository: rev-list would skip a tree or a blob, and its content would
// pass unjudged.
var errTipNotCommit = errors.New("screen: a tip is not a commit in the repository")

// checkTips makes sure, with one "cat-file --batch-check" run, that every
// tip is a commit of the repository.
func (r *run) checkTips(ctx context.Context, tips []string) error {
	var in strings.Builder
	for _, id := range tips {
		in.WriteString(id + "\n")
	}
	var out lines
	out.max = maxBatchHeader
	err := r.git(ctx, []string{"cat-file", "--batch-check"}, strings.NewReader(in.String()),
		int64(len(tips))*(maxBatchHeader+1), &out)
	if err != nil {
		return err
	}
	if err := out.finish(); err != nil || len(out.got) != len(tips) {
		return &gitError{sub: "cat-file", how: "wrote output the screen cannot read", cause: errBadOutput}
	}
	for i, line := range out.got {
		id, typ, _, ok := parseBatchLine([]byte(line))
		if !ok || id != tips[i] || typ != "commit" {
			// A missing object ("<id> missing") lands here too.
			return errTipNotCommit
		}
	}
	return nil
}

// newCommits lists the commits reachable from tips and not from known, with
// one rev-list run, after it has checked that every tip is a commit. It asks
// for one commit more than the limit, so that it can tell "over the limit"
// and its output stays bounded.
func (r *run) newCommits(ctx context.Context, tips, known []string) ([]string, error) {
	if err := r.checkTips(ctx, tips); err != nil {
		return nil, err
	}
	var in strings.Builder
	for _, id := range tips {
		in.WriteString(id + "\n")
	}
	for _, id := range known {
		in.WriteString("^" + id + "\n")
	}
	lim := r.s.cfg.MaxCommits
	var out lines
	out.max = idLine
	err := r.git(ctx, []string{"rev-list", "--stdin", "--max-count=" + strconv.Itoa(lim+1)},
		strings.NewReader(in.String()), int64(lim+1)*idLine, &out)
	if err != nil {
		return nil, err
	}
	if err := out.finish(); err != nil {
		return nil, &gitError{sub: "rev-list", how: "wrote output the screen cannot read", cause: err}
	}
	for _, id := range out.got {
		if !gitenv.IsObjectID(id) {
			return nil, &gitError{sub: "rev-list", how: "wrote output the screen cannot read", cause: errBadOutput}
		}
	}
	if len(out.got) > lim {
		return nil, r.limit()
	}
	return out.got, nil
}

// lines is a sink that keeps newline-terminated lines of at most max bytes.
type lines struct {
	max int
	cur []byte
	got []string
}

func (l *lines) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		j := bytes.IndexByte(p, '\n')
		if j < 0 {
			if len(l.cur)+len(p) > l.max {
				return 0, errBadOutput
			}
			l.cur = append(l.cur, p...)
			return n, nil
		}
		if len(l.cur)+j > l.max {
			return 0, errBadOutput
		}
		l.got = append(l.got, string(append(l.cur, p[:j]...)))
		l.cur = l.cur[:0]
		p = p[j+1:]
	}
	return n, nil
}

func (l *lines) finish() error {
	if len(l.cur) > 0 {
		return errBadOutput
	}
	return nil
}

// parents holds, for a commit, the number of parents it names and the
// number of distinct ones.
type parents struct{ all, distinct int }

// readCommits reads the raw objects of commits with one "cat-file --batch"
// run, searches each whole object for the markers and reads its parents from
// its header. The content is read by the size in the header of each object,
// as it arrives, and none is held but the header lines. A commit object over
// Config.MaxBlobBytes is the kind large-file and is not searched (its bytes
// pass through, for its parents). All bytes count against
// Config.MaxScanBytes; more is the kind limit, and the check stops.
func (r *run) readCommits(ctx context.Context, commits []string) (map[string]parents, error) {
	var in strings.Builder
	for _, id := range commits {
		in.WriteString(id + "\n")
	}
	heads := make([]commitHead, len(commits))
	scan := markerScan{s: r.s}
	large := false
	b := &batchReader{
		want: commits,
		typ:  "commit",
		object: func(_ int, size int64) error {
			large = size > r.s.cfg.MaxBlobBytes
			if large {
				r.found[KindLargeFile]++
			}
			return nil
		},
		content: func(i int, p []byte) error {
			r.scanned += int64(len(p))
			if r.scanned > r.s.cfg.MaxScanBytes {
				return r.limit()
			}
			if !large {
				scan.write(p)
			}
			return heads[i].write(p)
		},
		end: func(i int) error {
			if scan.found {
				r.found[KindLoginMarker]++
			}
			scan.reset()
			return heads[i].finish()
		},
	}
	maxOut := r.s.cfg.MaxScanBytes - r.scanned + int64(len(commits))*(maxBatchHeader+2)
	err := r.git(ctx, []string{"cat-file", "--batch"}, strings.NewReader(in.String()), maxOut, b)
	if err != nil {
		return nil, err
	}
	if err := b.finish(); err != nil {
		return nil, &gitError{sub: "cat-file", how: "wrote output the screen cannot read", cause: err}
	}
	out := make(map[string]parents, len(commits))
	for i, id := range commits {
		out[id] = parents{all: len(heads[i].parents), distinct: len(heads[i].distinct())}
	}
	return out, nil
}

// maxHeadLine is the longest line read of a commit's header. A "tree" or
// "parent" line is far shorter; a longer line ends the part that is read.
const maxHeadLine = 128

// commitHead reads the parents of a commit from the start of its raw
// object: a "tree" line, then the "parent" lines. It reads no further.
type commitHead struct {
	line    []byte
	lines   int
	done    bool
	parents []string
}

func (h *commitHead) write(p []byte) error {
	for len(p) > 0 && !h.done {
		j := bytes.IndexByte(p, '\n')
		if j < 0 {
			if len(h.line)+len(p) > maxHeadLine {
				h.done = true
				return h.check()
			}
			h.line = append(h.line, p...)
			return nil
		}
		h.line = append(h.line, p[:j]...)
		p = p[j+1:]
		if err := h.take(); err != nil {
			return err
		}
	}
	return nil
}

// take reads one whole header line.
func (h *commitHead) take() error {
	line := string(h.line)
	h.line = h.line[:0]
	h.lines++
	switch {
	case h.lines == 1:
		if !strings.HasPrefix(line, "tree ") || !gitenv.IsObjectID(line[len("tree "):]) {
			return errBadOutput
		}
	case strings.HasPrefix(line, "parent "):
		id := line[len("parent "):]
		if !gitenv.IsObjectID(id) {
			return errBadOutput
		}
		h.parents = append(h.parents, id)
	default:
		h.done = true
	}
	return nil
}

// check refuses a commit whose header ended before its "tree" line.
func (h *commitHead) check() error {
	if h.lines == 0 {
		return errBadOutput
	}
	return nil
}

// finish is called at the end of the object.
func (h *commitHead) finish() error {
	if h.done {
		return h.check()
	}
	// git writes no commit without a line after its parents (the author),
	// but a header that ends here is read as it stands.
	if len(h.line) > 0 {
		if err := h.take(); err != nil {
			return err
		}
	}
	return h.check()
}

func (h *commitHead) distinct() []string {
	var out []string
	for _, id := range h.parents {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
