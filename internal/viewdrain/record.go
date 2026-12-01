package viewdrain

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The bounds of a revocation.
const (
	// MaxTargets is the most holders one revocation names.
	MaxTargets = 64
	// MaxDeskConns is the most desk connections one target names, as the
	// holder's drain order allows.
	MaxDeskConns = 16
	// MaxCount is the largest viewer or ticket count of a receipt.
	MaxCount = 255

	idLen       = 32
	deskConnLen = 64
	maxNameLen  = 256
)

var (
	// ErrInvalid wraps a value outside the format or the bounds.
	ErrInvalid = errors.New("viewdrain: invalid")
	// ErrCorrupt wraps a record or an order of records that a log cannot hold.
	ErrCorrupt = errors.New("viewdrain: corrupt record")
	// ErrUsed is the refusal of a revocation ID the log already holds.
	ErrUsed = errors.New("viewdrain: revocation ID already used")
	// ErrRevision is the refusal of a revision that does not rise.
	ErrRevision = errors.New("viewdrain: revision does not rise")
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

// Revocation is what a revocation names: whom, at which revision, and the
// holders and desk connections to fence.
type Revocation struct {
	// ID is 32 lower-case hex, not all zero.
	ID string `json:"id"`
	// Revision is at least 1 and rises with every revocation of a log.
	Revision uint64 `json:"revision"`
	// Subject is the revoked device or principal as the caller names it:
	// 1 to 256 bytes of printable ASCII without a quote or a backslash. It is
	// never a desk connection hash.
	Subject string `json:"subject"`
	// Targets are the holders, 1 to MaxTargets, one per incarnation.
	Targets []Target `json:"targets"`
}

// Target is one holder incarnation and the desk connections to drain there.
type Target struct {
	// Incarnation is the holder's launch as the caller names it, in the grammar
	// of Subject.
	Incarnation string `json:"incarnation"`
	// DeskConns are 1 to MaxDeskConns distinct hashes of 64 lower-case hex,
	// not all zero.
	DeskConns []string `json:"desk_conns"`
}

// Receipt is a holder's answer to a drain.
type Receipt struct {
	RevokeID    string `json:"revoke_id"`
	Revision    uint64 `json:"revision"`
	Incarnation string `json:"incarnation"`
	// Viewers and Tickets count what the holder drained, 0 to MaxCount.
	Viewers int `json:"viewers"`
	Tickets int `json:"tickets"`
}

// Kind is the kind of a record.
type Kind string

// The kinds of record.
const (
	// KindBegun carries the revocation. It is written before anything is sent.
	KindBegun Kind = "begun"
	// KindLocalStopped says that the local senders have returned.
	KindLocalStopped Kind = "local-stopped"
	// KindReceipt carries one holder's receipt.
	KindReceipt Kind = "receipt"
	// KindComplete says that the local stop and every receipt are recorded.
	KindComplete Kind = "complete"
)

// Record is one entry of the sink. Which members it carries depends on Kind.
type Record struct {
	Kind Kind `json:"kind"`
	// Revocation is set on begun, and on no other kind.
	Revocation *Revocation `json:"revocation,omitempty"`
	// RevokeID and Revision are set on local-stopped and complete.
	RevokeID string `json:"revoke_id,omitempty"`
	Revision uint64 `json:"revision,omitempty"`
	// Receipt is set on receipt, and on no other kind.
	Receipt *Receipt `json:"receipt,omitempty"`
}

// Sink is where the caller makes a record durable.
type Sink interface {
	// Append returns nil only once the record is durable. Any error stops the
	// run before the next dispatch, and the run returns it.
	Append(Record) error
}

func lowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	zero := true
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '0':
		case c >= '1' && c <= '9', c >= 'a' && c <= 'f':
			zero = false
		default:
			return false
		}
	}
	return !zero
}

// nameOK is the grammar of a name: 1 to 256 bytes of printable ASCII (0x21 to
// 0x7e) that are neither a quote nor a backslash, as the control journal's
// identifiers are.
func nameOK(s string) bool {
	if len(s) < 1 || len(s) > maxNameLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x21 || c > 0x7e || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

// Validate checks a target.
func (t Target) Validate() error {
	if !nameOK(t.Incarnation) {
		return invalid("incarnation")
	}
	if n := len(t.DeskConns); n < 1 || n > MaxDeskConns {
		return invalid("%d desk connections, want 1 to %d", n, MaxDeskConns)
	}
	seen := make(map[string]bool, len(t.DeskConns))
	for _, h := range t.DeskConns {
		if !lowerHex(h, deskConnLen) {
			return invalid("a desk connection is not %d lower-case hex, or is all zero", deskConnLen)
		}
		if seen[h] {
			return invalid("a desk connection is named twice")
		}
		seen[h] = true
	}
	return nil
}

// Validate checks a revocation.
func (r Revocation) Validate() error {
	if !lowerHex(r.ID, idLen) {
		return invalid("revocation ID is not %d lower-case hex, or is all zero", idLen)
	}
	if r.Revision < 1 {
		return invalid("revision is 0")
	}
	if !nameOK(r.Subject) {
		return invalid("subject")
	}
	if n := len(r.Targets); n < 1 || n > MaxTargets {
		return invalid("%d targets, want 1 to %d", n, MaxTargets)
	}
	seen := make(map[string]bool, len(r.Targets))
	for _, t := range r.Targets {
		if err := t.Validate(); err != nil {
			return err
		}
		if seen[t.Incarnation] {
			return invalid("an incarnation is named twice")
		}
		seen[t.Incarnation] = true
		for _, h := range t.DeskConns {
			if h == r.Subject {
				return invalid("subject is a desk connection hash")
			}
		}
	}
	return nil
}

// Validate checks a receipt.
func (r Receipt) Validate() error {
	if !lowerHex(r.RevokeID, idLen) {
		return invalid("receipt revocation ID")
	}
	if r.Revision < 1 {
		return invalid("receipt revision is 0")
	}
	if !nameOK(r.Incarnation) {
		return invalid("receipt incarnation")
	}
	if r.Viewers < 0 || r.Viewers > MaxCount || r.Tickets < 0 || r.Tickets > MaxCount {
		return invalid("receipt counts, want 0 to %d", MaxCount)
	}
	return nil
}

// Validate checks that a record carries the members of its kind and no other.
func (r Record) Validate() error {
	switch r.Kind {
	case KindBegun:
		if r.Revocation == nil || r.RevokeID != "" || r.Revision != 0 || r.Receipt != nil {
			return invalid("a begun record carries the revocation alone")
		}
		return r.Revocation.Validate()
	case KindLocalStopped, KindComplete:
		if r.Revocation != nil || r.Receipt != nil {
			return invalid("a %s record carries an ID and a revision alone", r.Kind)
		}
		if !lowerHex(r.RevokeID, idLen) || r.Revision < 1 {
			return invalid("a %s record needs an ID and a revision", r.Kind)
		}
		return nil
	case KindReceipt:
		if r.Receipt == nil || r.Revocation != nil || r.RevokeID != "" || r.Revision != 0 {
			return invalid("a receipt record carries the receipt alone")
		}
		return r.Receipt.Validate()
	}
	return invalid("record kind %q", string(r.Kind))
}

// String gives the number of desk connections, never their hashes.
func (t Target) String() string {
	return "target{" + strconv.Quote(t.Incarnation) + " conns=" + strconv.Itoa(len(t.DeskConns)) + "}"
}

// GoString is String, so that %#v leaves the hashes out too.
func (t Target) GoString() string { return t.String() }

// String leaves every desk connection hash out.
func (r Revocation) String() string {
	var b strings.Builder
	b.WriteString("revocation{id=" + r.ID + " rev=" + strconv.FormatUint(r.Revision, 10) + " subject=" + strconv.Quote(r.Subject) + " targets=[")
	for i, t := range r.Targets {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(t.String())
	}
	b.WriteString("]}")
	return b.String()
}

// GoString is String, so that %#v leaves the hashes out too.
func (r Revocation) GoString() string { return r.String() }

// String shows the receipt.
func (r Receipt) String() string {
	return "receipt{id=" + r.RevokeID + " rev=" + strconv.FormatUint(r.Revision, 10) + " incarnation=" + strconv.Quote(r.Incarnation) +
		" viewers=" + strconv.Itoa(r.Viewers) + " tickets=" + strconv.Itoa(r.Tickets) + "}"
}

// GoString is String.
func (r Receipt) GoString() string { return r.String() }

// String leaves every desk connection hash out.
func (r Record) String() string {
	s := "record{" + string(r.Kind)
	switch {
	case r.Revocation != nil:
		s += " " + r.Revocation.String()
	case r.Receipt != nil:
		s += " " + r.Receipt.String()
	default:
		s += " id=" + r.RevokeID + " rev=" + strconv.FormatUint(r.Revision, 10)
	}
	return s + "}"
}

// GoString is String, so that %#v leaves the hashes out too.
func (r Record) GoString() string { return r.String() }
