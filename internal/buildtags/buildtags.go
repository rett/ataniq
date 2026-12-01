package buildtags

import (
	"bytes"
	"debug/buildinfo"
	"errors"
	"io"
	"runtime/debug"
	"slices"
	"strings"
)

// The build tags a release refuses, in the order [Refused] lists them.
const (
	TagCanary       = "ataniq_canary"
	TagOwnerChannel = "ataniq_ownerchannel"
	TagDevLaunch    = "ataniq_devlaunch"
)

// Refused returns the build tags a release refuses: the canary, owner-channel
// and dev launch tags, in that order. Each call returns a new slice.
func Refused() []string {
	return []string{TagCanary, TagOwnerChannel, TagDevLaunch}
}

// TagsOf returns the refused tags that the "-tags" build setting of bi names,
// in the order of [Refused]. Each comma-separated element of the setting is
// compared exactly: a longer name, another case or any other tag matches
// nothing. A nil bi names none.
func TagsOf(bi *debug.BuildInfo) []string {
	if bi == nil {
		return nil
	}
	named := map[string]bool{}
	for _, s := range bi.Settings {
		if s.Key != "-tags" {
			continue
		}
		for _, tag := range strings.Split(s.Value, ",") {
			named[tag] = true
		}
	}
	var out []string
	for _, tag := range Refused() {
		if named[tag] {
			out = append(out, tag)
		}
	}
	return out
}

// reversedMark is the mark read backwards; see the package documentation.
const reversedMark = "1v-DLIUB-HCNUALVED-QINATA"

// Mark returns the dev build's mark, the constant text a dev launch build
// holds in its own bytes. It is assembled here at run time and is written
// whole nowhere in this package (see the package documentation).
func Mark() string {
	b := []byte(reversedMark)
	slices.Reverse(b)
	return string(b)
}

// Format is what kind of file [Inspect] took a file for, from its first
// bytes.
type Format string

// The formats.
const (
	// Script: the file starts with "#!".
	Script Format = "script"
	// ELF: the file starts with "\x7fELF". Only an ELF file has its Go build
	// information read.
	ELF Format = "elf"
	// Other: any other file, which is not read for build information.
	Other Format = "other"
)

// The words of [Result.Detail], besides a refused tag's own name.
const (
	DetailMark       = "mark"
	DetailUnreadable = "unreadable"
)

const (
	// MaxSize is the largest file [Inspect] takes, the release's own limit
	// for one file.
	MaxSize = 512 << 20
	// ChunkSize is how many bytes of a file [Inspect] reads at a time.
	ChunkSize = 64 << 10
)

// ErrTooLarge is the error of [Inspect] for a file over [MaxSize].
var ErrTooLarge = errors.New("file too large")

// Result is what [Inspect] found in a file.
type Result struct {
	Format Format
	// Tags are the refused tags the build information names, in the order of
	// [Refused]; empty for a file whose format is not ELF and for an
	// unreadable one.
	Tags []string
	// Mark is true when the file's bytes hold [Mark].
	Mark bool
	// Unreadable is true for an ELF file whose Go build information cannot
	// be read.
	Unreadable bool
}

// Detail is the one word that says why a release refuses the file: "" for a
// clean file, else the first refused tag, else [DetailMark], else
// [DetailUnreadable].
func (r Result) Detail() string {
	switch {
	case len(r.Tags) > 0:
		return r.Tags[0]
	case r.Mark:
		return DetailMark
	case r.Unreadable:
		return DetailUnreadable
	}
	return ""
}

// Inspect reads the size bytes of r. It tells the file's format from its
// first bytes and, for an ELF file only, reads the Go build information and
// takes the refused tags from it; when that cannot be read, Unreadable is true
// and Tags is empty. For every format it scans all the bytes for [Mark], in
// chunks of [ChunkSize] that overlap by one byte less than the mark's length,
// so it holds one chunk at a time and finds a mark across a chunk boundary.
//
// A read error of r other than the end of the file, and a file shorter than
// size, are returned as the error: a parse failure is never taken for one,
// and an error is never a clean Result. A size over [MaxSize] is [ErrTooLarge].
func Inspect(r io.ReaderAt, size int64) (Result, error) {
	if size < 0 {
		return Result{}, errors.New("negative size")
	}
	if size > MaxSize {
		return Result{}, ErrTooLarge
	}
	res := Result{Format: Other}
	head := make([]byte, min(size, 4))
	if err := readFull(r, head, 0); err != nil {
		return Result{}, err
	}
	switch {
	case bytes.HasPrefix(head, []byte("#!")):
		res.Format = Script
	case bytes.HasPrefix(head, []byte("\x7fELF")):
		res.Format = ELF
	}
	if res.Format == ELF {
		t := &tracker{r: r}
		bi, err := buildinfo.Read(io.NewSectionReader(t, 0, size))
		switch {
		case t.err != nil:
			return Result{}, t.err
		case err != nil:
			res.Unreadable = true
		default:
			res.Tags = TagsOf(bi)
		}
	}
	found, err := scan(r, size)
	if err != nil {
		return Result{}, err
	}
	res.Mark = found
	return res, nil
}

// tracker remembers the first error of a read other than the end of the file,
// which the build information reader would otherwise report as a failure to
// parse.
type tracker struct {
	r   io.ReaderAt
	err error
}

func (t *tracker) ReadAt(p []byte, off int64) (int, error) {
	n, err := t.r.ReadAt(p, off)
	if err != nil && err != io.EOF && t.err == nil {
		t.err = err
	}
	return n, err
}

// readFull fills p from r at off; a file that ends before p is full is
// io.ErrUnexpectedEOF.
func readFull(r io.ReaderAt, p []byte, off int64) error {
	n, err := r.ReadAt(p, off)
	if n == len(p) {
		return nil
	}
	if err == nil || err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// scan reports whether the size bytes of r hold the mark.
func scan(r io.ReaderAt, size int64) (bool, error) {
	mark := []byte(Mark())
	overlap := len(mark) - 1
	buf := make([]byte, overlap+ChunkSize)
	have := 0
	for off := int64(0); off < size; {
		n := int(min(ChunkSize, size-off))
		if err := readFull(r, buf[have:have+n], off); err != nil {
			return false, err
		}
		if bytes.Contains(buf[:have+n], mark) {
			return true, nil
		}
		off += int64(n)
		keep := min(overlap, have+n)
		copy(buf, buf[have+n-keep:have+n])
		have = keep
	}
	return false, nil
}
