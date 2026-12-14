// Package controlcard defines the control cards the daemon shows the owner
// on the seat. A desk requests a window, a renewal or a start. The owner
// also decides whether to unlock a desk or add or remove an owner passkey.
// The daemon writes the design's N4 card family (schema "ataniq.control-card/1").
// Qargi approval requests in the record package cover only the ref-move verbs.
//
// # The six kinds
//
// [KindWindow] and [KindRenew] carry Window. A renewal adds Renew.
// [KindStart] carries Start and [KindUnlock] carries Unlock. [KindKeyRemove]
// names the credential in RemoveKeyID. [KindKeyAdd] carries [AddKey].
// Every card names the home and its gate, when the card was raised, the
// number of paired credentials, the card's id and its short code. A desk
// card names the account and principal. A card from a desk connection
// also carries the hash of its id, the request's nonce, when the desk
// session opened and the number of control connections. An unlock has
// no connection. Both key changes have an empty Desk and no connection.
//
// Root's confirmation in admin pair --add raises a key-add card. SeatKeys
// counts the live owner keys of the presenting principal before the add.
// The signed add_key block omits principal for the gate's unbound owner,
// shown as “this gate's owner”. A named principal must be a valid seat id.
// The block binds the credential id and DER public key by their full
// SHA-256 digests (credential_sha256 and key_sha256), the display id, the
// eight words in order and the claims kind, aaguid, backup_eligible and
// backup_state. The expires field is five minutes after requested.
//
// A permission card (the tool input of a provider's permission request, drawn
// with card.ToolInputLabel) is the phase 2 kind and is not here.
//
// # What a card holds
//
// Every field is in the card's canonical bytes, and the card's digest is the
// SHA-256 of them. The phone draws the fields and withholds Approve if one
// does not fit whole. The owner signs [Card.Challenge], which binds the
// digest. A change of the code, the connection or any other value makes
// another card. The kind is in the bytes too, so an assertion
// for a window is none for a start. A login or a Qargi decision signs a
// challenge in another domain and is no control decision. Key changes use
// ownerwire.KeyAddChallenge and ownerwire.KeyRemoveChallenge, each in its
// own domain. The other four kinds use ownerwire.ControlChallenge.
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
