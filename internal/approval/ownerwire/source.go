package ownerwire

import (
	"context"
	"strings"

	"ataniq/internal/approval/record"
)

// This file holds the values the owner channel's service and the seat gate's
// handler hand to each other: where a call came from, what the gate tells the
// service of itself, the chat cursor the extended wait reads and the seat's
// surface name. They are here, with the wire's other words, so that the gate's
// handler names them without importing the service; the service keeps aliases
// of each under its own names.

// SurfaceSeat is the surface name of the seat app's connection, the only
// surface the service takes a pairing, a login or a decision from.
const SurfaceSeat = "seat"

// Source says where a frame of the owner connection came from, as the
// caller knows it. The service inspects no peer: the caller decides whether
// the connection may decide, and passes the answer in Decider.
type Source struct {
	// Surface is the kind of surface (1 to 32 lower-case letters, digits
	// and dashes), "console" today, and Session the id of its run: 16
	// lower-case hexadecimal digits.
	Surface string
	Session string
	// Decider says that this connection is the one that may decide. It is
	// the caller's judgement and the service takes it as given.
	Decider bool
	// PID, TTY and Client are what the caller saw of the peer. They are
	// written into the decision record's console block and nowhere else.
	PID    int64
	TTY    string
	Client string
	// Principal is the enrolled control principal the connection belongs to
	// ([record.ValidPrincipalID]), as the caller proved it, or empty for the
	// scratch owner channel. The service inspects no peer and takes it as
	// given. A connection sees, decides and is told of the cards and the
	// seat credentials of its own principal only: a card or a credential of
	// another is answered as one that is not there, and a connection with no
	// principal meets the legacy cards and credentials that are bound to
	// none.
	Principal string
}

// Gate is what the seat gate tells the service of itself: what a seat's
// challenges are bound to and its assertions are checked against. Every value
// is the daemon's own, never a seat's: the gate's key fingerprint from its
// identity, and the seat origin and relying party id the gate read once, from
// the owner-local file, when it started.
type Gate struct {
	// Instance is the gate's own key fingerprint, 64 lower-case hexadecimal
	// digits: the pin the seat holds. Every challenge is bound to it.
	Instance string
	// Origin is the seat origin in its canonical form, "https://" and a
	// lower-case host name with no port, and RPID its host, the relying
	// party id.
	Origin string
	RPID   string
}

// Valid holds the gate's values to their form: the instance's, and an origin
// the journal's evidence can hold (https:// and 1 to 253 lower-case letters,
// digits, dots and dashes) whose host is the relying party id.
func (g Gate) Valid() bool {
	host, ok := strings.CutPrefix(g.Origin, "https://")
	if !ok || !record.IsLowerHex(g.Instance, InstanceLength) || host == "" || len(host) > 253 || host != g.RPID {
		return false
	}
	for i := 0; i < len(host); i++ {
		switch c := host[i]; {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '-':
		default:
			return false
		}
	}
	return true
}

// ChatCursorSource is the chat port's cursor, as the extended wait reads it.
// The daemon's chat ports (the trial's stand-in and the scratch leads'
// LeadChat) are the real ones; a test gives a fake.
//
// ChatCursor answers the cursor of the leads the seat may read now
// ([ChatCursor] over the desk-enabled leads alone), 1 to [MaxChatSeq].
// ChatCursorChanged answers a channel that is closed when the cursor may next
// have changed, and replaced then; nil is a source that never says so, which
// is then read on the wait's other wakes only. A source must not wake for a
// lead whose chat is off; a wake that finds the cursor unchanged answers
// nothing in any case.
type ChatCursorSource interface {
	ChatCursor(ctx context.Context) (int64, error)
	ChatCursorChanged() <-chan struct{}
}
