package screen

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ataniq/internal/exchange/gitenv"
)

// Kind names one kind of finding.
type Kind string

// The kinds of finding, in the order a [Refusal] lists them.
const (
	KindLimit       Kind = "limit"
	KindMode        Kind = "mode"
	KindLink        Kind = "link"
	KindSubmodule   Kind = "submodule"
	KindName        Kind = "name"
	KindLargeFile   Kind = "large-file"
	KindLoginName   Kind = "login-name"
	KindLoginMarker Kind = "login-marker"
)

// kinds is the closed list of kinds, in order.
var kinds = []Kind{
	KindLimit, KindMode, KindLink, KindSubmodule, KindName, KindLargeFile,
	KindLoginName, KindLoginMarker,
}

const (
	// minMarker is the shortest marker accepted. A shorter one would match
	// by chance in ordinary content.
	minMarker = 8
	// maxListed is the most markers, and the most login names, accepted.
	maxListed = 64
	// maxElement is the longest element of a path accepted.
	maxElement = 255
	// maxPath is the longest path accepted.
	maxPath = 4096
	// maxCount is the ceiling of MaxCommits and MaxRecords, and maxBytes
	// that of MaxBlobBytes and MaxScanBytes. With them every output cap of
	// the screen stays far below the range of int64. The largest is that of
	// diff-tree: 1 KiB a record and 66 bytes a header, with a header for
	// each parent line, of which commits within MaxScanBytes hold fewer than
	// 1<<35, so under 1<<42. The sum of the file entries is kept from
	// overflowing by its own test (see readBlobs).
	maxCount = 1 << 24
	maxBytes = 1 << 40
)

// Config holds the limits of a [Screen] and what it searches for.
type Config struct {
	// MaxCommits is the most new commits a fetch may bring.
	MaxCommits int
	// MaxRecords is the most change records the new commits may have in
	// all, counted before the records of a merge that equal a parent are
	// dropped.
	MaxRecords int
	// MaxBlobBytes is the largest file object accepted, and the largest
	// commit object searched for the markers. A larger one is the kind
	// large-file, and its content is not searched.
	MaxBlobBytes int64
	// MaxScanBytes is the most content the screen reads: the commit objects
	// and, when there are markers, the file objects it searches. It also
	// bounds the sizes of all file entries of the judged records, each
	// record counted, which is what a checkout of the new commits writes.
	MaxScanBytes int64
	// LoginNames are the login names that no element of a path may be.
	LoginNames []string
	// Markers are the byte strings that no commit, file, path or ref name
	// may hold.
	Markers [][]byte
	// Timeout bounds one Check, all its git runs together: each run gets
	// the time that is left. The context of the call bounds it too. A check
	// that runs out of time is an error, not a refusal.
	Timeout time.Duration
}

// Defaults returns the default limits, with no login name and no marker.
func Defaults() Config {
	return Config{
		MaxCommits:   2000,
		MaxRecords:   80000,
		MaxBlobBytes: 4 << 20,
		MaxScanBytes: 1 << 30,
		Timeout:      120 * time.Second,
	}
}

// Screen judges the new commits of a fetch. Make one with [New].
type Screen struct {
	cfg   Config
	names map[string]bool
	// keep is how many bytes the marker search carries from one piece of
	// content to the next: the longest marker less one.
	keep int
}

// New checks c and returns a Screen for it. It refuses a limit below 1,
// MaxCommits or MaxRecords above 1<<24, MaxBlobBytes or MaxScanBytes above
// 1<<40, a Timeout that is not positive, more than 64 markers or login names, a
// marker shorter than 8 bytes, and a login name that is empty or holds a
// slash or a NUL byte. Its errors name no marker and no name.
func New(c Config) (*Screen, error) {
	if c.MaxCommits < 1 || c.MaxRecords < 1 || c.MaxBlobBytes < 1 || c.MaxScanBytes < 1 {
		return nil, errors.New("screen: a limit is below 1")
	}
	if c.MaxCommits > maxCount || c.MaxRecords > maxCount || c.MaxBlobBytes > maxBytes || c.MaxScanBytes > maxBytes {
		return nil, errors.New("screen: a limit is above its ceiling")
	}
	if c.Timeout <= 0 {
		return nil, errors.New("screen: the time limit is not positive")
	}
	if len(c.Markers) > maxListed {
		return nil, errors.New("screen: more than " + strconv.Itoa(maxListed) + " markers")
	}
	if len(c.LoginNames) > maxListed {
		return nil, errors.New("screen: more than " + strconv.Itoa(maxListed) + " login names")
	}
	s := &Screen{cfg: c, names: make(map[string]bool, len(c.LoginNames))}
	s.cfg.Markers = make([][]byte, len(c.Markers))
	for i, m := range c.Markers {
		if len(m) < minMarker {
			return nil, errors.New("screen: a marker is shorter than " + strconv.Itoa(minMarker) + " bytes")
		}
		s.cfg.Markers[i] = bytes.Clone(m)
		s.keep = max(s.keep, len(m)-1)
	}
	for _, n := range c.LoginNames {
		if n == "" || strings.ContainsAny(n, "/\x00") {
			return nil, errors.New("screen: a login name is empty or holds a slash or a NUL byte")
		}
		s.names[n] = true
	}
	s.cfg.LoginNames = append([]string(nil), c.LoginNames...)
	return s, nil
}

// Refusal is the result of a Check that found something. Counts holds the
// number of findings of each kind found.
type Refusal struct {
	Counts map[Kind]int
}

// Error lists the kinds found, in the order of the kinds, each with its
// count: "refused by the screen: link 1, large-file 2". It holds nothing else.
func (r *Refusal) Error() string {
	var b strings.Builder
	b.WriteString("refused by the screen: ")
	first := true
	for _, k := range kinds {
		n := r.Counts[k]
		if n <= 0 {
			continue
		}
		if !first {
			b.WriteString(", ")
		}
		first = false
		b.WriteString(string(k))
		b.WriteByte(' ')
		b.WriteString(strconv.Itoa(n))
	}
	return b.String()
}

// findings counts the findings of one Check.
type findings map[Kind]int

func (f findings) result() error {
	if len(f) == 0 {
		return nil
	}
	return &Refusal{Counts: f}
}

// errStop ends a Check after a limit was counted. It never leaves Check.
var errStop = errors.New("screen: stopped at a limit")

// Check judges the commits reachable from tips and not from known, and the
// names of refNames, in the repository at gitDir, an absolute path. tips and
// known are full object ids, and every tip must be a commit of the
// repository: a tip that is a tree, a blob, a tag or missing is an error, not
// a refusal, as rev-list would skip it. It returns nil, a [*Refusal], or another error
// when the check could not be made; no error names a path, a name, an id or
// content. See the package comment for what is judged.
func (s *Screen) Check(ctx context.Context, git gitenv.Git, gitDir string, refNames, tips, known []string) error {
	if gitDir == "" || strings.ContainsRune(gitDir, 0) || !filepath.IsAbs(gitDir) {
		return errors.New("screen: the repository path is not absolute")
	}
	for _, id := range append(append([]string(nil), tips...), known...) {
		if !gitenv.IsObjectID(id) {
			return errors.New("screen: a tip or a known commit is not a full object id")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	r := &run{s: s, gitExe: git, gitDir: gitDir, found: findings{}}
	for _, name := range refNames {
		if s.hasMarker([]byte(name)) {
			r.found[KindLoginMarker]++
		}
	}
	if err := r.check(ctx, tips, known); err != nil && !errors.Is(err, errStop) {
		return err
	}
	return r.found.result()
}

// hasMarker reports whether p holds one of the markers.
func (s *Screen) hasMarker(p []byte) bool {
	for _, m := range s.cfg.Markers {
		if bytes.Contains(p, m) {
			return true
		}
	}
	return false
}

// run is the state of one Check.
type run struct {
	s      *Screen
	gitExe gitenv.Git
	gitDir string
	found  findings
	// scanned is the content read so far, against Config.MaxScanBytes.
	scanned int64
}

// check runs the steps in order. Each may count findings, and returns errStop
// once it has counted a limit.
func (r *run) check(ctx context.Context, tips, known []string) error {
	if len(tips) == 0 {
		return nil
	}
	commits, err := r.newCommits(ctx, tips, known)
	if err != nil || len(commits) == 0 {
		return err
	}
	parents, err := r.readCommits(ctx, commits)
	if err != nil {
		return err
	}
	files, err := r.changes(ctx, commits, parents)
	if err != nil {
		return err
	}
	return r.readBlobs(ctx, files)
}

// limit counts a limit and stops the check.
func (r *run) limit() error {
	r.found[KindLimit]++
	return errStop
}
