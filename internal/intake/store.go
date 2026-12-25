package intake

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"ataniq/internal/exchange/safefs"
	"ataniq/internal/exchange/sandboxplan"
	"ataniq/internal/intake/verify"
)

const (
	// maxRecordBytes is the largest record file that is read, and written.
	maxRecordBytes = 1 << 20
	// maxStoreEntries is the most names read from the records folder, of
	// every kind (a record, its ".out" file, or any other). A verification
	// with output uses two names, an intake record one. When the folder has
	// more, every listing fails with [ErrStore], so every read and every
	// write fails, and [Integrate] fails before it moves a branch: it fails
	// closed. This package never deletes a record and never rotates the
	// folder, so the owner (the command that opens the Store) must move old
	// records to another folder, or open a new folder, before this happens,
	// after about 50000 verifications with output.
	maxStoreEntries = 100000
	// nameTimeFormat is the time in a file name: fixed width, UTC, so that
	// names sort by time.
	nameTimeFormat = "20060102T150405.000000000Z"

	// ownerFolderMode is the mode of a records folder for its owner alone,
	// and readersFolderMode that of one that a group may read. The setgid bit
	// gives a new file the folder's group.
	ownerFolderMode   = 0o700
	readersFolderMode = 0o2750
	// privateFileMode is the mode of every file but a record in a readers'
	// folder, which has readersRecordMode.
	privateFileMode   = 0o600
	readersRecordMode = 0o640
)

// recordName matches the name of a record file: time, kind, random part.
var recordName = regexp.MustCompile(`^(\d{8}T\d{6}\.\d{9}Z)-(verification|intake)-([0-9a-f]{16})\.json$`)

// ErrStore means that the records folder or a record in it cannot be used. A
// message names the file of a record and never a lead's text.
var ErrStore = errors.New("intake: records store")

// ErrNotSynced is matched by the error of a write that is complete except
// that the folder could not be synced afterwards. The record is written: it
// is in the folder under its name and it can be read. Only its durability
// across a crash of the machine is not certain. [Store.PutVerification] and
// [Integrate] return the record together with such an error, and a caller
// shows it as a warning; it is not a failure of the write, and the write must
// not be repeated.
var ErrNotSynced = errors.New("intake: the record was written but the folder could not be synced")

// Store is a records folder: one JSON file for each record.
//
// The folder belongs to one account, which alone writes it. [OpenStore] opens
// one that nobody else can read, [OpenStoreForReaders] one that a group may
// read, and [OpenStoreReadOnly] is how an account of that group reads it. The
// folder must not be inside the exchange mirror or inside a state folder that
// a lead can read or write, and a lead's sandbox must not have it mounted. This
// package cannot know the layout, so the command that opens a Store checks it.
//
// Records are never overwritten or deleted by this package. A record is
// written to a temporary name in the folder, synced, and then given its name
// without replacing a file that is there. Reading goes through safefs: only
// regular files are read, a symlink in the folder is not followed, a FIFO does
// not block, a record has at most 1 MiB, and a file whose name is not a
// record's name is ignored. A file with a record's name that cannot be read or
// decoded is an error that names it, and no later step goes on without it:
// a record that cannot be read could be the failure that withdraws a pass, or
// the one that is final.
//
// The order of the names is the order of the records, and the newest
// verification record for a tip decides, except that under a policy a failed
// check is final whatever comes after it ([Store.FailedCheck]). The order does
// not depend on a clock: a
// write takes an exclusive lock on the folder (shared by every Store on it,
// in any process), reads the newest record name in the folder, and gives the
// new record a time later than it when the writer's clock is not. Names can
// run ahead of the clock after a step of it. A record's own time field is the
// writer's clock and is not used for the order.
type Store struct {
	root *safefs.Root
	dir  folder

	recordMode uint32 // the mode of a new record file
	readOnly   bool   // no write is allowed, whoever owns the folder
	// owner is the user id of the account that owns the folder: the folder
	// was opened only because it belongs to exactly that account.
	owner uint32

	mu   sync.Mutex // held for the whole of a write, with the folder lock
	last time.Time  // the newest name time handed out
	// now is the clock of the names of verification records.
	now func() time.Time
}

// OpenStore opens the records folder at dir. dir must be an absolute, clean
// path of a real folder (not a symlink) that the caller owns, with mode 0700.
// Anything else is refused with an error that matches [ErrStore], also a folder
// in the form of [OpenStoreForReaders]: a caller of OpenStore never works in a
// folder that others may read. Every file it writes has mode 0600. It works on
// Linux only.
func OpenStore(dir string) (*Store, error) {
	return openStore(dir, uint32(os.Geteuid()), ownerFolderMode)
}

// OpenStoreForReaders opens for writing a records folder that a group may read.
// The rules are those of [OpenStore], but the mode must be exactly 02750: root
// prepares the folder so, with the group of the readers. Any other mode is
// refused, 0700 too.
//
// A new record has mode 0640 and, from the setgid bit, the folder's group. The
// ".out" file with the raw output of a run stays at 0600: it is lead text that
// no later step reads, and the record holds its hash. Files that are there
// already keep their modes.
//
// What the group can do:
//
//   - Everybody in it sees the records, and so the names of the lead refs and
//     the commands of the gates.
//   - It cannot change, add or remove a record.
//   - It can take the lock of the folder, which needs no more than reading, and
//     hold it. Every write then fails after a wait of 30 seconds and no record
//     is made, also not that of a failed check, which is then not remembered.
//     So an account in the group is trusted not to do that.
//   - Taken while [Integrate] is between its check of the folder and its write,
//     the lock leaves the branch moved and its intake record missing
//     ([RecordError], [ErrRecordMissing]). A folder for intake records should
//     therefore come from [OpenStore], unless its readers are trusted with that.
func OpenStoreForReaders(dir string) (*Store, error) {
	s, err := openStore(dir, uint32(os.Geteuid()), readersFolderMode)
	if err != nil {
		return nil, err
	}
	s.recordMode = readersRecordMode
	return s, nil
}

// OpenStoreReadOnly opens, for reading only, the records folder that the
// account with the user id owner writes through [OpenStoreForReaders]. The
// folder must belong to exactly that account and have mode exactly 02750; the
// rules for the path are those of [OpenStore]. Anything else is refused with an
// error that matches [ErrStore].
//
// Every write to the Store is refused with an error that matches [ErrStore],
// before the lock of the folder is taken, also when owner is the caller.
// Reading takes no lock.
//
// The reader trusts the owner of the folder: that account can write any record,
// so a pass read here is its word and no more. A record that the reader cannot
// open, for example one with mode 0600 from the time before the folder had
// readers, is an error and not a missing record.
func OpenStoreReadOnly(dir string, owner uint32) (*Store, error) {
	s, err := openStore(dir, owner, readersFolderMode)
	if err != nil {
		return nil, err
	}
	s.readOnly = true
	return s, nil
}

// openStore opens the folder at dir, which must belong to owner and have
// exactly this mode.
func openStore(dir string, owner, mode uint32) (*Store, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, fmt.Errorf("%w: the folder is not an absolute, clean path", ErrStore)
	}
	root, err := safefs.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	f, err := openFolder(dir, root, owner, mode)
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	return &Store{root: root, dir: f, owner: owner, recordMode: privateFileMode, now: time.Now}, nil
}

// Close releases the folder. It does not remove anything.
func (s *Store) Close() error {
	return errors.Join(s.root.Close(), s.dir.close())
}

// writable returns an error for a Store that was opened read-only.
func (s *Store) writable() error {
	if s.readOnly {
		return fmt.Errorf("%w: the folder is open read-only", ErrStore)
	}
	return nil
}

// lock takes the lock of the folder for one write: the mutex of this Store
// and an exclusive lock on the folder that other Stores, in this process or
// another, also take. The names of a write are chosen and written under it,
// so that no write can choose a name earlier than a record that is already
// there. The returned function releases both. Every write begins here, so a
// read-only Store is refused here, before anything is locked.
func (s *Store) lock() (unlock func(), err error) {
	if err := s.writable(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if err := s.dir.lock(); err != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: lock the folder: %w", ErrStore, err)
	}
	return func() {
		s.dir.unlock()
		s.mu.Unlock()
	}, nil
}

// nameTime returns t in UTC, moved forward by a nanosecond when needed so that
// it is later than every name time that this Store handed out and later than
// the newest record name in the folder, whatever the clock says: the order of
// names is the order of records. A clock that stepped back, or a writer whose
// clock is behind, therefore gives names that run ahead of the clock. The
// caller holds the lock.
func (s *Store) nameTime(t time.Time) (time.Time, error) {
	t = t.UTC().Truncate(time.Nanosecond)
	if !t.After(s.last) {
		t = s.last.Add(time.Nanosecond)
	}
	newest, err := s.newestTime()
	if err != nil {
		return time.Time{}, err
	}
	if !t.After(newest) {
		t = newest.Add(time.Nanosecond)
	}
	s.last = t
	return t, nil
}

// newestTime returns the time in the newest record name of the folder, or the
// zero time when there is no record. The caller holds the lock.
func (s *Store) newestTime() (time.Time, error) {
	files, err := s.recordFiles()
	if err != nil || len(files) == 0 {
		return time.Time{}, err
	}
	name := files[len(files)-1].name
	newest, err := time.Parse(nameTimeFormat, recordName.FindStringSubmatch(name)[1])
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: record %s has no valid time in its name", ErrStore, name)
	}
	return newest, nil
}

// probe reports why a write could not choose a name now: it takes the lock,
// reads the newest name as a write does, and releases the lock. It writes
// nothing and promises nothing about a later write.
func (s *Store) probe() error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	_, err = s.newestTime()
	return err
}

// newBase returns the part of a file name that the record file and its
// output file share: time, kind and a random part. The caller holds the
// lock.
func (s *Store) newBase(t time.Time, kind string) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("%w: no random bytes: %w", ErrStore, err)
	}
	nt, err := s.nameTime(t)
	if err != nil {
		return "", err
	}
	return nt.Format(nameTimeFormat) + "-" + kind + "-" + hex.EncodeToString(b[:]), nil
}

// put writes a record file under a new name, as putMode does.
func (s *Store) put(name string, data []byte) error {
	return s.putMode(name, data, s.recordMode)
}

// putMode writes data under a new name with the mode, exclusively and synced.
// When only the sync of the folder fails, the file is there: the error then
// matches [ErrNotSynced] and does not match [ErrStore].
func (s *Store) putMode(name string, data []byte, mode uint32) error {
	if err := s.dir.create(name, data, mode); err != nil {
		if errors.Is(err, ErrNotSynced) {
			return err
		}
		return fmt.Errorf("%w: write %s: %w", ErrStore, name, err)
	}
	return nil
}

// encodeRecord returns the content of a record's file. A record that is longer
// than a read accepts is refused, so that none is written that would stop every
// later read of the folder.
func encodeRecord(rec any) ([]byte, error) {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	data = append(data, '\n')
	if len(data) > maxRecordBytes {
		return nil, fmt.Errorf("%w: the record would have %d bytes, more than %d", ErrStore, len(data), maxRecordBytes)
	}
	return data, nil
}

// encodeIntake checks an intake record and returns the content of its file.
func encodeIntake(rec IntakeRecord) ([]byte, error) {
	if err := rec.check(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	return encodeRecord(rec)
}

// PutVerification stores the result of a verification run as a record in the
// folder and returns it. gates are the gates that were run; res.PlanDigest
// must be the digest of them. The record holds the SHA-256 and the length of
// the output, not the output.
//
// The raw output is also written next to the record as a separate file with
// the same name and the suffix ".out", with the same rules (a new file,
// synced, never replaced), and always with mode 0600. It is text that a lead
// influenced. This package never reads it back and never parses it; a person
// who looks at it shows it only through leadtext. It is written first, so that
// a record never names an output that is missing. A run with no output has no
// such file.
//
// When the files are written but the folder could not be synced, the record
// is returned together with an error that matches [ErrNotSynced]: a warning,
// the record is there.
//
// A lead-mode result (Merge false) must name a ref under refs/leads/ and have
// no Base; a merge-mode result must name a pin under [PendingPrefix] and have
// the Base the merge was built against. The other combinations are refused,
// so that a record never names a ref of the other mode. The record keeps
// Merge and Base, and the digest of the policy that the result names, if any.
// Only with such a digest does it also keep the result's Tree and NoGateRan.
//
// A record that would be larger than 1 MiB, the most that is read, is refused
// and nothing is written.
//
// PutVerification records what it is given, also a failure. Whether a record
// allows an integration is decided by [Integrate]. A failed check of a policy
// is final only if its record was written: when PutVerification fails, nothing
// remembers the failure, so the caller must say that it was not stored.
func (s *Store) PutVerification(project string, res verify.Result, gates []verify.Gate) (VerificationRecord, error) {
	if !sandboxplan.ValidName(project) {
		return VerificationRecord{}, fmt.Errorf("%w: the project name is not valid", ErrStore)
	}
	if err := checkRefName(res.TipRef, tipPrefix(res.Merge)); err != nil {
		return VerificationRecord{}, err
	}
	sum := sha256.Sum256(res.Output)
	rec := VerificationRecord{
		Version: recordVersion, Project: project, TipRef: res.TipRef, Tip: res.Tip,
		Merge: res.Merge, Base: res.Base, PlanDigest: res.PlanDigest, PolicyDigest: res.PolicyDigest, Gates: slices.Clone(gates),
		Passed: res.Passed, Exit: res.Exit, Stopped: res.Stopped,
		OutputSHA256: hex.EncodeToString(sum[:]), OutputBytes: int64(len(res.Output)), OutputCut: res.OutputCut,
		Started: res.Started, DurationMS: res.Duration.Milliseconds(),
	}
	if res.PolicyDigest != "" {
		rec.Tree, rec.NoGateRan = res.Tree, res.NoGateRan
	}
	if err := rec.check(); err != nil {
		return VerificationRecord{}, fmt.Errorf("%w: %w", ErrStore, err)
	}
	if verify.PlanDigest(gates) != res.PlanDigest {
		return VerificationRecord{}, fmt.Errorf("%w: the plan digest of the result is not the digest of the gates", ErrStore)
	}
	data, err := encodeRecord(rec)
	if err != nil {
		return VerificationRecord{}, err
	}
	unlock, err := s.lock()
	if err != nil {
		return VerificationRecord{}, err
	}
	defer unlock()
	base, err := s.newBase(s.now(), "verification")
	if err != nil {
		return VerificationRecord{}, err
	}
	var warn error
	if len(res.Output) > 0 {
		if err := s.putMode(base+".out", res.Output, privateFileMode); err != nil {
			if !errors.Is(err, ErrNotSynced) {
				return VerificationRecord{}, err
			}
			warn = err
		}
	}
	if err := s.put(base+".json", data); err != nil {
		if !errors.Is(err, ErrNotSynced) {
			return VerificationRecord{}, err
		}
		warn = errors.Join(warn, err)
	}
	return rec, warn
}

// putIntake stores an intake record. The name takes its time from the record.
func (s *Store) putIntake(rec IntakeRecord) error {
	data, err := encodeIntake(rec)
	if err != nil {
		return err
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	base, err := s.newBase(rec.Time, "intake")
	if err != nil {
		return err
	}
	return s.put(base+".json", data)
}

// recordFile is one record file of the folder.
type recordFile struct {
	name string
	kind string
}

// recordFiles lists the files whose names are record names, oldest first.
// Other names are ignored without being opened.
func (s *Store) recordFiles() ([]recordFile, error) {
	names, err := s.dir.names(maxStoreEntries)
	if err != nil {
		return nil, fmt.Errorf("%w: list: %w", ErrStore, err)
	}
	var files []recordFile
	for _, n := range names {
		if m := recordName.FindStringSubmatch(n); m != nil {
			files = append(files, recordFile{name: n, kind: m[2]})
		}
	}
	slices.SortFunc(files, func(a, b recordFile) int {
		switch {
		case a.name < b.name:
			return -1
		case a.name > b.name:
			return 1
		}
		return 0
	})
	return files, nil
}

// read reads and decodes one record file into v. The name is one that
// matched recordName, so it is safe to show.
func (s *Store) read(f recordFile, v any) error {
	data, err := s.root.ReadFile(f.name, maxRecordBytes)
	if err != nil {
		return fmt.Errorf("%w: record %s: %w", ErrStore, f.name, err)
	}
	if err := strictDecode(data, v); err != nil {
		return fmt.Errorf("%w: record %s is malformed: %w", ErrStore, f.name, err)
	}
	return nil
}

// Verifications returns every verification record for the tip, oldest first.
// The tip is a full commit id. Every record file in the folder is read, also
// those of other tips: one that cannot be read or decoded is an error that
// names it. All the records of the tip are held in memory at once, as many as
// the folder has, so a caller that reads the folder of another account, where
// the number is not its own to bound, uses [Store.LastVerifications].
func (s *Store) Verifications(tip string) ([]VerificationRecord, error) {
	var out []VerificationRecord
	err := s.eachVerification(func(v VerificationRecord) {
		if v.Tip == tip {
			out = append(out, v)
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// LastVerifications returns the newest max verification records of the project
// for the tip, oldest first, and the number of all the records of the project
// for the tip. max is not negative. Every record file in the folder is read and
// decoded, as in [Store.Verifications], and one that cannot be read is an error
// that names it and gives no record. At most max records are held in memory,
// whatever the folder holds.
func (s *Store) LastVerifications(project, tip string, max int) ([]VerificationRecord, int, error) {
	return s.lastVerifications(max, func(v VerificationRecord) bool {
		return v.Project == project && v.Tip == tip
	})
}

// FailedCheck returns the oldest verification record that is a final failure
// ([VerificationRecord.FinalFailure]) of the project under the policy with this
// digest, on these files: a record with the tree, or, for a record written
// before the tree was, with the tip. It reports whether there is one. The mode
// of the record and what came after it do not matter. tip and tree are full
// object ids ([TreeOf]). Every record file is read, also after the failure is
// found, and one that cannot be read is an error.
func (s *Store) FailedCheck(project, policyDigest, tip, tree string) (VerificationRecord, bool, error) {
	return s.firstVerification(func(v VerificationRecord) bool {
		return v.FinalFailure() && v.Project == project && v.PolicyDigest == policyDigest &&
			(v.Tip == tip || v.Tree != "" && v.Tree == tree)
	})
}

// eachVerification reads and decodes every verification record, oldest first,
// and gives each to visit, which may keep it or not. The walk keeps none, so
// what it holds does not depend on the number of records. A record that cannot
// be read or decoded ends it with an error that names it.
func (s *Store) eachVerification(visit func(VerificationRecord)) error {
	files, err := s.recordFiles()
	if err != nil {
		return err
	}
	for _, f := range files {
		if f.kind != "verification" {
			continue
		}
		var rec VerificationRecord
		if err := s.read(f, &rec); err != nil {
			return err
		}
		visit(rec)
	}
	return nil
}

// firstVerification returns the oldest record that keep wants and reports
// whether there is one. keep is called for every record, also after the first
// match: a record that cannot be read could be one that changes the answer, so
// the walk goes on to the end. After an error it returns no record.
func (s *Store) firstVerification(keep func(VerificationRecord) bool) (VerificationRecord, bool, error) {
	var first VerificationRecord
	found := false
	err := s.eachVerification(func(v VerificationRecord) {
		if keep(v) && !found {
			first, found = v, true
		}
	})
	if err != nil {
		return VerificationRecord{}, false, err
	}
	return first, found, nil
}

// lastVerifications returns the newest max records that keep wants, oldest
// first, and the number of all the records that keep wants. keep is called for
// every record. At most max records are held, and one that falls out of the
// window is dropped with its slot cleared, so that it can be freed. After an
// error it returns no record.
func (s *Store) lastVerifications(max int, keep func(VerificationRecord) bool) ([]VerificationRecord, int, error) {
	if max < 0 {
		return nil, 0, errors.New("intake: the number of records to keep is negative")
	}
	var last []VerificationRecord
	n := 0
	err := s.eachVerification(func(v VerificationRecord) {
		if !keep(v) {
			return
		}
		n++
		if max == 0 {
			return
		}
		if len(last) == max {
			// Not last[1:]: that would keep the dropped record alive.
			last = slices.Delete(last, 0, 1)
		}
		last = append(last, v)
	})
	if err != nil {
		return nil, 0, err
	}
	return last, n, nil
}

// Intakes returns every intake record, oldest first. A record file that
// cannot be read or decoded is an error that names it.
func (s *Store) Intakes() ([]IntakeRecord, error) {
	files, err := s.recordFiles()
	if err != nil {
		return nil, err
	}
	var out []IntakeRecord
	for _, f := range files {
		if f.kind != "intake" {
			continue
		}
		var rec IntakeRecord
		if err := s.read(f, &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, nil
}
