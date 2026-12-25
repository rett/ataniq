package intake

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"ataniq/internal/exchange/gitenv"
)

// Git file modes, as numbers.
const (
	modeSymlink   = 0o120000
	modeSubmodule = 0o160000
)

// errPathTooLong is returned for a path over maxPathBytes.
var errPathTooLong = fmt.Errorf("%w: a path is longer than %d bytes", ErrLimit, maxPathBytes)

// rawRecord is one entry of the raw output of diff-tree.
type rawRecord struct {
	oldMode, newMode uint32
	oldID, newID     string
	status           byte
	path             string
	// commit is the id of the commit the entry belongs to, from the header
	// that stands before it. It is set only when parseRaw reads headers.
	commit string
}

// changes lists the net change of tip's tree against base's tree. Rename
// detection is off, so every path is literal, and a submodule is listed
// whatever a .gitmodules or the configuration says of ignoring it. The guide
// and the usage of ataniq-intake classify give the same words.
func (r *runner) changes(ctx context.Context, base, tip string, lim Limits) ([]Change, error) {
	sink := newCapture(2*lim.MaxPaths, maxFieldBytes, "paths")
	_, err := r.git(ctx, []string{
		"diff-tree", "-r", "-z", "--raw", "--no-renames", "--no-ext-diff", "--no-textconv",
		"--ignore-submodules=none", "--full-index", "--end-of-options", base, tip,
	}, nil, capFor(int64(lim.MaxPaths)*bytesPerRecord), sink)
	if err != nil {
		return nil, err
	}
	recs, err := parseRaw(sink.buf, false)
	if err != nil {
		return nil, err
	}
	if len(recs) > lim.MaxPaths {
		return nil, fmt.Errorf("%w: %d paths, the limit is %d", ErrLimit, len(recs), lim.MaxPaths)
	}
	return netChange(recs)
}

// netChange makes the changes of the records of one listing, sorted by path
// bytes, and refuses a record or a listing that git diff-tree does not write
// with renames off: a status other than A, M, D or T, a mode that is 0 on a
// side that has an entry or not 0 on one that has none, and a path twice.
func netChange(recs []rawRecord) ([]Change, error) {
	changes := make([]Change, 0, len(recs))
	for _, rec := range recs {
		switch rec.status {
		case 'A', 'M', 'D', 'T':
		default:
			return nil, errors.New("intake: unexpected status in the output of git diff-tree")
		}
		if (rec.status == 'A') != (rec.oldMode == 0) || (rec.status == 'D') != (rec.newMode == 0) {
			return nil, errors.New("intake: unexpected modes in the output of git diff-tree")
		}
		changes = append(changes, Change{
			Path: rec.path, Status: rec.status,
			OldMode: rec.oldMode, NewMode: rec.newMode,
			OldID: rec.oldID, NewID: rec.newID,
		})
	}
	slices.SortFunc(changes, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	for i := 1; i < len(changes); i++ {
		if changes[i].Path == changes[i-1].Path {
			return nil, errors.New("intake: a path twice in the output of git diff-tree")
		}
	}
	return changes, nil
}

// RawEntries reads a listing of changed entries in the form that the review
// itself reads, and returns its entries for [JudgeEntry], sorted by path
// bytes. The form is the output of
//
//	git diff-tree -r -z --raw --no-renames --ignore-submodules=none --full-index BASE TIP
//
// and anything else is an error: a record of a rename or a copy, an
// abbreviated object id, a mode that does not fit the status, a path twice, a
// listing that does not end with a NUL byte. A path over the package's bound
// is [ErrLimit]. It is the parser and the checks of [Inspect], so that a
// listing outside a review cannot read a record differently. No bytes give no
// entries: whether an empty listing is one is the caller's to know.
func RawEntries(out []byte) ([]Entry, error) {
	recs, err := parseRaw(out, false)
	if err != nil {
		return nil, err
	}
	changes, err := netChange(recs)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(changes))
	for _, ch := range changes {
		entries = append(entries, ch.entry())
	}
	return entries, nil
}

// parseRaw parses the NUL-separated raw output of diff-tree: for each entry
// one field ":<old mode> <new mode> <old id> <new id> <status>" and one with
// the path. With headers set, the output comes from diff-tree --stdin, and a
// field that is a full object id (the commit the entries belong to) may stand
// before the entries of a commit; it is not an entry, and the entries after it
// carry it in their commit field.
func parseRaw(out []byte, headers bool) ([]rawRecord, error) {
	bad := errors.New("intake: unexpected output of git diff-tree")
	if len(out) == 0 {
		return nil, nil
	}
	if out[len(out)-1] != 0 {
		return nil, bad
	}
	fields := bytes.Split(out[:len(out)-1], []byte{0})
	var recs []rawRecord
	commit := ""
	for i := 0; i < len(fields); {
		f := string(fields[i])
		if headers && gitenv.IsObjectID(f) {
			commit = f
			i++
			continue
		}
		if i+1 >= len(fields) || !strings.HasPrefix(f, ":") {
			return nil, bad
		}
		parts := strings.Split(f[1:], " ")
		if len(parts) != 5 || len(parts[4]) != 1 {
			return nil, bad
		}
		var rec rawRecord
		var err error
		if rec.oldMode, err = parseMode(parts[0]); err != nil {
			return nil, bad
		}
		if rec.newMode, err = parseMode(parts[1]); err != nil {
			return nil, bad
		}
		rec.oldID, rec.newID, rec.status = parts[2], parts[3], parts[4][0]
		if !gitenv.IsObjectID(rec.oldID) || !gitenv.IsObjectID(rec.newID) {
			return nil, bad
		}
		rec.path = string(fields[i+1])
		rec.commit = commit
		if rec.path == "" {
			return nil, bad
		}
		if len(rec.path) > maxPathBytes {
			return nil, errPathTooLong
		}
		recs = append(recs, rec)
		i += 2
	}
	return recs, nil
}

// parseMode reads a git mode: six octal digits.
func parseMode(s string) (uint32, error) {
	if len(s) != 6 {
		return 0, errors.New("mode")
	}
	n, err := strconv.ParseUint(s, 8, 32)
	if err != nil {
		return 0, err
	}
	return uint32(n), nil
}
