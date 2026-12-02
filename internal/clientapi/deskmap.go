package clientapi

import (
	"errors"
	"fmt"
	"strings"
)

// The desk principal map is the root-owned file that says which Unix account
// is which desk. Its grammar is closed and strict: any line outside it refuses
// the whole file, so that a typo never leaves a half-read map in service.
//
//	# comment
//	<uid> <account> desk:<name> owner
//
// The file is ASCII. Every line ends in LF, the last one too. A line is empty,
// starts with "#", or is an entry of exactly four fields separated by single
// spaces. The map never carries an issuer: the issuer of every desk principal
// is the instance authority that the caller of [ListenDesk] passes.

const (
	// maxDeskMapBytes is the longest desk map file.
	maxDeskMapBytes = 16 << 10
	// maxDeskEntries is the most entries a desk map holds.
	maxDeskEntries = 64
	// deskClientPrefix starts the client ID of every desk principal.
	deskClientPrefix = "desk:"
	// DeskRoleOwner is the only role a desk map line may name.
	DeskRoleOwner = "owner"
)

var (
	// ErrNoDesks means the desk map is well-formed but holds no entry. The
	// daemon logs the desk as off instead of serving a listener that admits no
	// one.
	ErrNoDesks = errors.New("clientapi: the desk map has no entry")
	// ErrDeskMap means the desk map file or its text is not acceptable. The
	// error's text says which rule it broke.
	ErrDeskMap = errors.New("clientapi: the desk map is not acceptable")
)

func deskMapErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrDeskMap, fmt.Sprintf(format, args...))
}

// DeskEntry is one line of the desk map.
type DeskEntry struct {
	// UID is the Unix user ID of the desk's account.
	UID uint32
	// Account is the Unix account name. The reader does not look it up; the
	// kit that makes the account checks it against the host.
	Account string
	// Name is the desk's name, the part of its client ID after "desk:".
	Name string
	// Role is [DeskRoleOwner].
	Role string
}

// ClientID is the client ID of the desk's principal, "desk:" and the name.
func (e DeskEntry) ClientID() string { return deskClientPrefix + e.Name }

// DeskMap is a parsed desk map. The zero value is an empty map.
type DeskMap struct {
	entries  []DeskEntry
	byUID    map[uint32]int
	byClient map[string]int
}

// Lookup returns the entry of a Unix user ID.
func (m DeskMap) Lookup(uid uint32) (DeskEntry, bool) {
	i, ok := m.byUID[uid]
	if !ok {
		return DeskEntry{}, false
	}
	return m.entries[i], true
}

// ByClientID returns the entry of a client ID such as "desk:owner", for a
// caller that fills the account of a control card.
func (m DeskMap) ByClientID(id string) (DeskEntry, bool) {
	i, ok := m.byClient[id]
	if !ok {
		return DeskEntry{}, false
	}
	return m.entries[i], true
}

// Entries returns the entries in the file's order. The slice is a copy.
func (m DeskMap) Entries() []DeskEntry { return append([]DeskEntry(nil), m.entries...) }

// Len is the number of entries.
func (m DeskMap) Len() int { return len(m.entries) }

// ParseDeskMap parses the text of a desk map. It returns [ErrNoDesks] for a
// file with no entry and an error that matches [ErrDeskMap] for every other
// refusal.
func ParseDeskMap(data []byte) (DeskMap, error) {
	if len(data) > maxDeskMapBytes {
		return DeskMap{}, deskMapErr("the file is over %d bytes", maxDeskMapBytes)
	}
	for _, b := range data {
		if b != '\n' && (b < 0x20 || b > 0x7e) {
			return DeskMap{}, deskMapErr("the file holds a byte that is not printable ASCII or LF")
		}
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		return DeskMap{}, deskMapErr("the last line does not end in LF")
	}
	lines := strings.Split(string(data), "\n")
	lines = lines[:len(lines)-1] // the text after the final LF is empty
	m := DeskMap{byUID: map[uint32]int{}, byClient: map[string]int{}}
	accounts := map[string]bool{}
	for i, line := range lines {
		if line == "" || line[0] == '#' {
			continue
		}
		e, err := parseDeskLine(line)
		if err != nil {
			return DeskMap{}, deskMapErr("line %d: %v", i+1, err)
		}
		switch {
		case len(m.entries) >= maxDeskEntries:
			return DeskMap{}, deskMapErr("line %d: more than %d entries", i+1, maxDeskEntries)
		case hasKey(m.byUID, e.UID):
			return DeskMap{}, deskMapErr("line %d: the user ID repeats", i+1)
		case accounts[e.Account]:
			return DeskMap{}, deskMapErr("line %d: the account repeats", i+1)
		case hasKey(m.byClient, e.ClientID()):
			return DeskMap{}, deskMapErr("line %d: the desk name repeats", i+1)
		}
		accounts[e.Account] = true
		m.byUID[e.UID] = len(m.entries)
		m.byClient[e.ClientID()] = len(m.entries)
		m.entries = append(m.entries, e)
	}
	if len(m.entries) == 0 {
		return DeskMap{}, ErrNoDesks
	}
	return m, nil
}

func hasKey[K comparable](m map[K]int, k K) bool {
	_, ok := m[k]
	return ok
}

// parseDeskLine parses one entry line. The caller has checked the bytes.
func parseDeskLine(line string) (DeskEntry, error) {
	fields := strings.Split(line, " ")
	if len(fields) != 4 {
		return DeskEntry{}, errors.New("an entry has exactly four fields separated by single spaces")
	}
	uid, ok := parseCanonicalUint(fields[0], 1, 1<<32-2)
	if !ok {
		return DeskEntry{}, errors.New("the user ID is not a canonical decimal from 1 to 4294967294")
	}
	if !validDeskAccount(fields[1]) {
		return DeskEntry{}, errors.New("the account is not 1 to 32 bytes of a Unix account name")
	}
	name, ok := strings.CutPrefix(fields[2], deskClientPrefix)
	if !ok || !validDeskName(name) {
		return DeskEntry{}, errors.New("the principal is not desk: and 1 to 32 lower-case letters, digits and inner dashes")
	}
	if fields[3] != DeskRoleOwner {
		return DeskEntry{}, errors.New("the role is not owner")
	}
	return DeskEntry{UID: uint32(uid), Account: fields[1], Name: name, Role: fields[3]}, nil
}

// parseCanonicalUint reads a decimal number with no sign and no leading zero
// (a lone "0" is canonical) within [lo, hi].
func parseCanonicalUint(s string, lo, hi uint64) (uint64, bool) {
	if s == "" || len(s) > 10 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	var n uint64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + uint64(s[i]-'0')
	}
	return n, n >= lo && n <= hi
}

// validDeskAccount holds the account grammar of the control card's
// desk.account: 1 to 32 bytes, the first a-z or "_", the rest a-z, 0-9, "-"
// or "_".
func validDeskAccount(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c == '_':
		case i > 0 && (c >= '0' && c <= '9' || c == '-'):
		default:
			return false
		}
	}
	return true
}

// validDeskName holds the desk name grammar: 1 to 32 bytes of a-z, 0-9 and
// "-", not starting or ending with "-".
func validDeskName(s string) bool {
	if s == "" || len(s) > 32 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
