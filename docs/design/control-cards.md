# Control cards

The [managed desk guide](../seat-gate.md#managed-desk-control) lists the
available cards. Nothing here is qualified.

A desk asks for a control card to open or renew a control window or to
start a lead. The owner also sees a card on the seat when unlocking a
desk or deciding whether to add or remove an owner passkey. The daemon
writes these cards under schema `ataniq.control-card/1`. The separate
[Qargi approval records](approvals.md) know only the ref-move verbs.
The owner approves or denies a control card on the phone with a fresh
passkey assertion, the way a decision is made on [the seat gate](seat-gate.md).

## The kinds and what a card holds

| Kind | Blocks beyond the common fields | Raised by |
|---|---|---|
| `window` | `window`: the leads and their launches, the operations, the two limits, when it closes at the latest, whether another window is open, the last one closed, the held sends | a desk's window request |
| `renew` | `window` and `renew`: the current window's epoch, opening time, operation count and the queued sends that become held | a renewal request |
| `start` | `start`: the window it is under and the request values and displayed values of one start | a start request under an open window |
| `unlock` | `unlock`: when and by what the desk was locked, the held sends, and that the brake comes back | the owner, from the seat |
| `key-remove` | `remove_key_id` names the credential to remove | a removal request from the seat |
| `key-add` | `add_key` binds the proposed credential to its seat principal | root confirms the eight words in `ataniqd admin pair --add` |

Both key changes have an empty desk account and desk principal and no
connection. On `key-add`, `seat_keys` counts the principal's live owner
credentials before the addition. The daemon takes the principal from the
seat that presented the credential. A named `add_key.principal` must pass
`record.ValidPrincipalID`. For the managed gate's unbound owner the
canonical block omits `principal`. An explicit `"principal":""` fails a
canonical byte check. The seat shows *this gate's owner* in place of a name.

The signed `add_key` block holds the full credential ID digest
(`credential_sha256`), its first 16 hex digits (`id`), the digest of
the DER public key (`key_sha256`) and the eight fingerprint `words` in
order. Both digests use SHA-256. The signed `expires` is exactly five
minutes after `requested`. The required `kind`, `aaguid`,
`backup_eligible` and `backup_state` are claims. The AAGUID uses the pairing
wire's lower-case UUID spelling, with an empty string for all zeroes.
The seat derives the model label from that AAGUID and withholds Approve
if the AAGUID is empty.

The daemon reserves a slot, syncs the `raised` record, then publishes
the card. One of the 16 slots is kept for root. The owner must approve
with a live key of the same principal that is off probation. The daemon
syncs `approved`, checks the signer, count, principal and both digests
under the key list lock, appends the key and records `applied`. See
[interrupted additions](../seat-gate.md#interrupted-additions).

The common fields are the card's id (`cc-` and a name), its short code, the home
and its gate fingerprint, the desk's account and principal, the time it was
raised and the number of paired credentials. A card that comes from a desk
connection also carries that connection: its connection hash (the SHA-256 of
the domain string `ataniq-desk-conn/1`, a zero byte and the 16 bytes of the
connection id, the value an attach ticket binds, so the card and the ticket
name a connection alike; the id itself never goes on the wire in clear), the
request's nonce, when the desk session opened and the number of control
connections. An unlock has no connection. A card with a block of another kind,
two kinds' blocks, or a block missing is refused. The times keep their order: a
session opens, a window opens and a lock or a close happens at or before the
request, and a window closes after it.

Every field is in the card's canonical bytes. The surface draws every field and
withholds Approve when one does not fit whole. Counts and times that the AI host
reports are labelled as the AI host's claim where they are drawn.

The seat draws a card in this order: what is asked, the short code with its
instruction and the time the request ends, the facts in named groups, then the
decision. A `window`, `renew`, `start` or `unlock` card is approved by one press
and hold, or by a tap and a confirmation, so what is asked, its target and the
code are said again right above that button; `key-add` and `key-remove` have only
a tap and a confirmation, and so has every Deny. Each fact is in one group. The time a window would close is in a
group of its own, so that it is not taken for the time the request ends. A
start card has one row for each of the provider and its build, the permission
mode with its class, remote control, workspace hooks, hook settings, the
network and the sandbox profile.

A card that ended says at the top what ended. The seat knows the time only
for `expired`, from the card's expiry, and says for the other states that the
card does not say when. It says that nothing was approved for `expired` and
`denied` only: the other states do not prove it to the seat. The code stays on
the page. The instruction that goes with it does not, since there is nothing
left to approve.

## Canonical bytes, digest and challenge

The canonical bytes are the form of the approval records (package
`internal/approval/record`): canonical JSON with the keys sorted and one
spelling of every value. `controlcard.Decode` reads any spelling and checks the
content; `controlcard.Encode` writes the one form and refuses a card the decoder
would. A card is at most 16 KiB. The card's digest is the SHA-256 of its
canonical bytes.

The challenge the phone signs is

    SHA-256( "ataniq.seat.control/1" || F(instance) || F(card_id)
             || F(card_sha256) || F(decision) || nonce )

with `F(x)` the length of `x` in four bytes, big-endian, and then `x`. It is
`ownerwire.ControlChallenge`; `controlcard.Card.Challenge` makes it from a card,
with the gate's fingerprint the card names as the instance: an instance that is
not that gate is refused, so a card is never signed for another gate.
The domain differs from the login's and the Qargi decision's and is a prefix of
neither, and a control card's id cannot be a pending id, so a login assertion, a
Qargi decision's assertion and a control decision are never taken for one
another. The kind, the short code, the connection's hash and every other value
are under `card_sha256`, so a challenge for one card is none for another, and an
approve is none for a deny. Key changes use the same framing with separate
domains, `ataniq.seat.key-add/1` for addition and `ataniq.seat.key-remove/1`
for removal.

## The short code

Every card gets its own code, drawn by a `controlcard.Coder`: 30 random bits as
two groups of three Crockford base32 characters, such as `K7Q-4MZ`, and never one
of the last 4096 it gave. The code is not a secret and not an authenticator. It
ties the card the owner approves to the console the owner is looking at, so a
competing request shows another code. It is in the digest.

The daemon lists the code with each waiting card: a row of `pending` in the
result of `seat.control`, verb `state`, has the members `id`, `kind`, `code`,
`principal`, `asked` and `expires_at`. The code is the held card's own `code`,
and the daemon writes no state with a code of another form. The seat never
derives one. It shows the listed code in the rows of the Now and Desk pages, to
find a request by. The decision and the instruction to compare the code stay on
the card's page, which takes the code from the card's canonical bytes.

The daemon and the seat are installed together. If they differ, no wrong code
shows:

- A seat that does not know `code` refuses the whole state, since it takes no
  unknown member. Now says that the desk requests are unavailable, Desk says
  that it could not be read, and the strip of an open window does not show. A
  card still opens by its address.
- A seat that knows `code` lists a card of a daemon that does not send it
  without a code. So it does with a code that is not of the form above. The row
  still opens the card.

The listed code goes over the pinned link to the seat's memory of the state,
which answers a page for at most about 25 seconds and is never on disk, and
from there to the two pages behind the login, which are sent `no-store`.
Listing a card writes its code to no log and no journal, and no notice to a
phone has one. The seat journal holds the bytes of a card that was decided, and
with them its code; the list changes nothing there.

## The start card and the launch record

A start card carries, under the names of the home's `bind-launch` request, `key`,
`head.generation`, `head.binding_id`, `role`, `supersedes` (the launch the start
follows, with its outcome; absent for the role's first launch) and
`profile_digest`, and beside them the definition, provider, sandbox, egress,
workspace and budget values that the profile digest and the launch-policy
verdict cover. A card is not made for a start that would break a launch rule:
remote control, workspace hooks and writable hook settings must be off.

`Card.StartValues` returns the six request values. The daemon builds the request
from the approved card's values and, at the start, computes the card again from
the current values and compares digests: a difference is a void grant, never a
silent rebind. `RequestValues.Bytes` writes the six as the request's members
exactly, with `supersedes` present and `null` for a first launch, though the
card leaves it out. `Card.SeatStartDecision` is the `decision` member of the launch
record, kind `seat-start`, with the card's id, its digest and the time of the
decision. The home copies it and does not check the assertion behind it; it is
covered by the request's digest, so a second card for the same request is a
request conflict. The seat's own journal keeps the displayed bytes under the same
digest.

## The permission card's label

A permission card, which is phase 2 and not built, shows a lead's tool input in
a bounded, escaped block labelled `card.ToolInputLabel`, "lead-supplied, not
checked", beside the existing `card.NoteLabel`. The label is in the card package
with the others; no card model uses it yet.
