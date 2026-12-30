package main

import (
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"ataniq/internal/leadrecord"

	"golang.org/x/sys/unix"
)

// The file side of playing a lead's recording: the segments of one lead in
// its project's folder, and one of them opened, read and read again from its
// start. Everything is opened relative to the folder that openProject checked,
// without following a link, and nothing is written. The bytes in a record are
// passed on as they are. No error and no text of this file holds a file name,
// a path or a byte of a record.

const (
	// maxPlayEntries is the most entries of a project's folder that a
	// recording is listed from. The recorder tries again after one minute at
	// the soonest, so segments that end early are at most one a minute, 43200
	// in the 30 days of the age rule. At most 256 full segments of 4 MiB fit
	// the 1 GiB cap of one project folder, and 720 hourly ones fit 30 days.
	// The sum is below 65536 for one recorder per project folder. The
	// recorder's numbers are unexported, so no test compares this bound with
	// them.
	maxPlayEntries = 1 << 16
	// maxPlaySegment is the most bytes read of one segment in one pass. The
	// recorder looks at the size after each record, so an honest segment is
	// at most about 4 MiB plus one snapshot record of up to 19 MiB. No test
	// compares this bound with the recorder either.
	maxPlaySegment = 64 << 20
)

// Why a catalog is not whole, beside recordingUnknown.
const (
	playTooMany = "recordings folder holds too many entries" // shown
	playStopped = "stopped"                                  // never shown: the caller asked for it
)

var (
	// errPlayUnreadable is a segment that cannot be opened or read, or that
	// is not the one that was listed.
	errPlayUnreadable = errors.New("segment could not be read")
	// errPlayOversize is a segment with more bytes than one pass may read.
	errPlayOversize = errors.New("segment over the size limit")
)

// playKind is what a segment's name gave when the folder was listed.
type playKind uint8

const (
	// playSegment is a segment of the lead that starts when its name says.
	playSegment playKind = iota
	// playUnreadable is a name that gives no segment, a file the desk may
	// not open, or a segment of the lead whose start is not the name's.
	playUnreadable
	// playOtherVersion is a segment of another format version.
	playOtherVersion
)

// playEntry is one segment's name in a catalog. An entry that is no
// playSegment does not say whose recording it is. Of those, readCatalog knows
// only a segment whose start is not its name's to be the lead's, and that entry
// is a playUnreadable like the ones of unknown leads.
type playEntry struct {
	name  string    // as listed; never shown and never logged
	start time.Time // from the name
	kind  playKind
	h     leadrecord.Header // of a playSegment
	mtime time.Time         // last write of a playSegment, from fstat on the opened file; else zero
}

// playCatalog is what a project's folder holds for one lead.
type playCatalog struct {
	entries    []playEntry // in name order; segments of other leads are not in it
	otherLeads int         // valid segments whose header names another lead
	listed     time.Time   // the now that readCatalog was given
}

// openPlayFolder opens project's folder for a recording. A key that
// validRecordingProject refuses gives recordingUnknown, as the row does, and
// nothing is opened. A project without a folder gives recordingNone. state is
// "" when dir is open; the caller closes it.
func (r *recordings) openPlayFolder(project string) (dir int, state string) {
	if !validRecordingProject(project) {
		return -1, recordingUnknown
	}
	return r.openProject(project)
}

// readCatalog lists the segments of lead in the open project folder dir, once
// per open of dir. The string is "" when the catalog is whole, else
// recordingUnknown, playTooMany or playStopped with an empty catalog.
//
// It asks stop before each segment's name and then calls progress with the
// number of names dealt with and the number of all, and calls progress once
// more at the end. It has no deadline: it takes as long as the disk takes. It
// writes nothing and does not close dir.
func readCatalog(dir int, lead string, most int, now time.Time, progress func(done, total int), stop func() bool) (playCatalog, string) {
	names, err := readNames(dir, most)
	switch {
	case errors.Is(err, errTooManyNames):
		return playCatalog{}, playTooMany
	case err != nil:
		return playCatalog{}, recordingUnknown
	}
	names = slices.DeleteFunc(names, func(name string) bool { return !segmentName(name) })
	// The names sort as the segments' starts.
	slices.Sort(names)
	c := playCatalog{listed: now}
	for i, name := range names {
		if stop() {
			return playCatalog{}, playStopped
		}
		progress(i, len(names))
		h, mtime, found := readSegmentHeader(dir, name)
		e := playEntry{name: name, start: playNameStart(name)}
		switch {
		case found == segmentGone:
			continue
		case found == segmentVersion:
			e.kind = playOtherVersion
		case found != segmentFound:
			e.kind = playUnreadable
		case h.Lead != lead:
			c.otherLeads++
			continue
		case h.Start.UTC().Format(recordingSegmentLayout)+recordingSegmentSuffix != name:
			e.kind = playUnreadable
		default:
			e.kind, e.h, e.mtime = playSegment, h, mtime
		}
		c.entries = append(c.entries, e)
	}
	progress(len(names), len(names))
	return c, ""
}

// playNameStart is the start in name, for which segmentName holds.
func playNameStart(name string) time.Time {
	t, _ := time.Parse(recordingSegmentLayout, strings.TrimSuffix(name, recordingSegmentSuffix))
	return t
}

// playReader reads the records of one segment, from its start as often as the
// caller rewinds it. It keeps the descriptor and never opens the name again.
// It is not safe for concurrent use.
type playReader struct {
	fd   int               // -1 once closed
	h    leadrecord.Header // of the listing, which the file must still have
	most int64
	r    *leadrecord.Reader // of this pass; nil after a failed rewind and once closed
}

// openPlaySegment opens the segment e of the folder dir, of which it reads at
// most most bytes in a pass. The file must be a regular one with the header of
// the listing. Every failure is errPlayUnreadable.
func openPlaySegment(dir int, e playEntry, most int64) (*playReader, error) {
	if e.kind != playSegment {
		return nil, errPlayUnreadable
	}
	fd, err := unix.Openat(dir, e.name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errPlayUnreadable
	}
	p := &playReader{fd: fd, h: e.h, most: most}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || p.begin() != nil {
		p.close()
		return nil, errPlayUnreadable
	}
	return p, nil
}

// begin starts a pass where the descriptor stands, at the file's start.
func (p *playReader) begin() error {
	r, err := leadrecord.NewReader(&playCounter{r: fdReader(p.fd), left: p.most})
	if err != nil {
		return errPlayUnreadable
	}
	h := r.Header()
	if h.Lead != p.h.Lead || h.Launch != p.h.Launch || h.Size != p.h.Size || !h.Start.Equal(p.h.Start) {
		return errPlayUnreadable
	}
	p.r = r
	return nil
}

// next returns the next record. Its errors are final for the pass: io.EOF at
// the end (see cutOff), leadrecord.ErrDamaged, errPlayOversize after the
// records that end within the bound, and errPlayUnreadable for any other
// failure to read.
func (p *playReader) next() (leadrecord.Record, error) {
	if p.r == nil {
		return leadrecord.Record{}, errPlayUnreadable
	}
	rec, err := p.r.Next()
	switch {
	case err == nil:
		return rec, nil
	case err == io.EOF:
		return leadrecord.Record{}, io.EOF
	case errors.Is(err, leadrecord.ErrDamaged):
		// Without the reader's detail, which can hold a byte of the record.
		return leadrecord.Record{}, leadrecord.ErrDamaged
	case errors.Is(err, errPlayOversize):
		return leadrecord.Record{}, errPlayOversize
	}
	return leadrecord.Record{}, errPlayUnreadable
}

// cutOff reports, after io.EOF from next, whether the segment ended inside a
// record.
func (p *playReader) cutOff() bool { return p.r != nil && p.r.CutOff() }

// rewind starts a new pass at the start of the same file, after any error of
// next too. The file must still have the header of the listing. After a
// failure, which is errPlayUnreadable, next gives that error until a rewind
// succeeds.
func (p *playReader) rewind() error {
	p.r = nil
	if p.fd < 0 {
		return errPlayUnreadable
	}
	if _, err := unix.Seek(p.fd, 0, io.SeekStart); err != nil {
		return errPlayUnreadable
	}
	return p.begin()
}

// close closes the segment. A second close does nothing.
func (p *playReader) close() {
	if p.fd < 0 {
		return
	}
	unix.Close(p.fd)
	p.fd, p.r = -1, nil
}

// playCounter passes on at most left bytes of r. At the bound it reads one
// byte more, which tells the end of the file (io.EOF) from a file over the
// bound (errPlayOversize). Its first error is final.
type playCounter struct {
	r    io.Reader
	left int64
	err  error
}

func (c *playCounter) Read(b []byte) (int, error) {
	if c.err != nil || len(b) == 0 {
		return 0, c.err
	}
	over := c.left <= 0
	if over {
		b = b[:1]
	} else if int64(len(b)) > c.left {
		b = b[:c.left]
	}
	n, err := c.r.Read(b)
	if over && n > 0 {
		n, err = 0, errPlayOversize
	}
	c.left -= int64(n)
	c.err = err
	return n, err
}
