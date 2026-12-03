// Package controlcard is the record of a control card: what the owner is shown
// on the seat when a desk asks the daemon to open a control window, to renew
// it, to start a lead, or when the owner unlocks a locked desk. It is the
// design's N4 card family (schema "ataniq.control-card/1"), written by the
// daemon, and not a Qargi approval request: the existing record package knows
// only the ref-move verbs.
//
// # The four kinds
//
// A card has a kind, [KindWindow], [KindRenew], [KindStart] or [KindUnlock],
// and the block of its kind: Window for a window and a renewal (a renewal adds
// Renew), Start for a start, Unlock for an unlock. The common fields are on
// every kind: the home and its gate, the desk's account and principal, when the
// card was raised, the number of paired credentials, the card's id and its
// short code. A card from a desk connection also carries that connection: the
// hash of its id, the request's nonce, when the desk session opened and the
// number of control connections. An unlock has none.
//
// A permission card (the tool input of a provider's permission request, drawn
// with card.ToolInputLabel) is the phase 2 kind and is not here.
//
// # What a card holds
//
// Every field is in the card's canonical bytes, and the card's digest is the
// SHA-256 of them. The phone draws the fields and withholds Approve if one does
// not fit whole; the assertion it makes is over a challenge that holds the
// digest ([Card.Challenge], ownerwire.ControlChallenge), so the owner approves
// what the card shows, and a change of the code, of the connection or of any
// other value is another card. The kind is in the bytes too, so an assertion
// for a window is none for a start. A login or a Qargi decision signs a
// challenge in another domain and is no control decision.
//
// The canonical bytes are the form of the record package: canonical JSON with
// the keys sorted, which [Decode] reads in any spelling and [Encode] writes in
// one. They are plain JSON, not a binary frame, so a field has a name and a
// place; the challenge frames the card's id and digest with their lengths.
//
// A window or renewal target awaiting its first launch omits launch. The
// phone shows "no launch yet". The window holds that target at no launch
// until its separately approved start rebinds it. Only then can it stop it.
//
// # The start card and the request
//
// A start card carries, under the names the bind-launch request gives them,
// key, head.generation, head.binding_id, role, supersedes (the full launch the
// start follows, with its outcome, or absent for the role's first launch) and
// profile_digest, and beside them the displayed definition, provider, sandbox,
// egress, workspace and budget values that the profile digest and the
// launch-policy verdict cover. [Card.StartValues] returns the six request
// values; the daemon builds the request from them and, at the start, computes
// the card again from the current values and compares the digests, so a
// difference is a void grant and never a silent rebind. [Card.SeatStartDecision]
// is the decision member of the launch record: kind seat-start, the card's id,
// the digest of the card as shown and the time of the decision. The home copies
// it into the signed record and into the request's digest, so another card for
// the same request is a request conflict.
//
// # The short code
//
// A [Coder] draws a short code of 30 random bits as two groups of three
// Crockford base32 characters, such as "K7Q-4MZ", and never gives one twice
// within the 4096 it remembers. The code is not a secret: it ties the card to
// the console the owner is looking at. It is in the digest.
//
// The package imports the record package and the owner wire's challenge only.
// Nothing here holds a clock, a socket or a journal: the times are values the
// daemon gives.
package controlcard
