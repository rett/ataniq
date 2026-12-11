// Package witnessd keeps the render broker's witness domain (formats.md
// section 1) out of the broker's reach: a separate process, under its own
// account and in its own state folder, owns the witness and serves it to the
// broker over a local Unix socket (owner decision D4). The package holds the server, the broker's client and the
// socket helpers; cmd/ataniq-render-witness runs the server.
//
// # The witness on disk
//
// The state folder (private, mode 0700) holds two things:
//
//   - the subfolder "witness": the witness document, kept by diskstore's
//     Witness (a root-rename commit, a domain flock and a broken latch);
//   - the file "journal": the witness's append-only history, one canonical
//     JSON mark per line, mode 0600.
//
// The checkpoint store of internal/checkpoint/durable was considered and
// not used: it is a signed checkpoint journal of slots, homes and owner
// grants, provisioned with a signed genesis and served to one home key, and
// none of its records can hold a witness document. The witness document
// keeps diskstore's layout, and the journal beside it carries the history.
//
// Each mark names its sequence number, its kind, the instance generation,
// the sha256 of the witness document after it (null for none) and the
// sha256 of the mark before it (null for the first), so the journal is a
// hash chain. A change appends its mark and syncs the journal, and only then
// commits the document. Opening the folder checks the whole chain and the
// document against the last mark: a document that matches it is the
// current one; a document that matches the mark before it means the last
// change never committed, and an abandon mark naming the document is
// appended; anything else is ErrDamaged and nothing is served. A last line
// cut short by a crash during its write is dropped: its change was never
// synced, so it never reached the document. Nothing is ever removed from or
// rewritten in the journal otherwise.
//
// # Changes and their rules
//
// The broker's three-step write (rbstate write.go) maps onto the marks: the
// witness records a prepare mark with the prepared summary, the broker
// commits its store, and the witness records a commit mark that only marks
// the prepared summaries committed. A change that names no envelope (a
// policy step, a startup's decisions) is a prepare mark that prepares no
// summary, and needs no commit.
//
// The witness holds the instance generation: only a generation request
// raises it, by one, and the server writes the new generation itself. Since
// the witness is in the witness's folder, restoring the broker's store
// cannot roll it back.
//
// A change that would rewrite history is refused with nothing written. The
// rules follow what rbstate's writes do, and nothing more; the broker's
// account is the witness's only peer, so a change rbstate never makes is
// refused even when it would do no harm:
//   - a generation other than the witnessed one, outside a generation
//     request;
//   - a clock floor (last_time) behind the witnessed one, or none where one
//     is witnessed;
//   - an audit sequence behind the witnessed one;
//   - a witnessed envelope removed;
//   - an envelope's last committed summary (the current one when committed,
//     else the previous one when committed) dropped, or replaced by any other
//     than its prepared current summary marked committed (the commit of the
//     three-step write, or a startup's step 4) or its pending release's final
//     summary, committed (the release's phase 3, or a startup that finds the
//     release completed). A summary marked committed in any other way is
//     refused: a prepare that is itself committed, a new envelope's summary
//     committed outright (only a successor the change binds is), or a
//     replacement at the same receipt;
//   - a prepared current summary whose previous one is not the last
//     committed one, and a committed current one whose previous one is not
//     the one it had, the current one before it or none;
//   - a summary that does not follow the committed one before it: the
//     envelope record it binds changed, the receipt head gone back, dropped
//     or another receipt at the same sequence, calls or settled units fewer,
//     and, with no new receipt, settled units changed, the open reservation
//     smaller or a stop lifted; a stop notice or a release plan dropped or
//     changed. Only an admission changes counters with no receipt, and only
//     upward; a settlement, a refusal, a release and a reconciliation each
//     append one;
//   - a rising receipt head, including a pending release's final head,
//     without the exact suffix of canonical receipts linked to the base
//     head, bound to the envelope and signed by the genesis broker key;
//     counters that differ from the last cumulative counters, or stops that
//     differ from walking the receipts from the base stops; a missing or
//     mismatched owner record named by a receipt, or unused evidence;
//   - a quarantine lifted or changed, except by the change that completes
//     the pending release;
//   - a pending release recorded on an envelope the witness does not
//     quarantine, with other summaries than the witnessed ones, or with a
//     final summary that does not follow the current one, has no new
//     receipt (a release appends its OWNER_RELEASED) or does not record the
//     release's plan under its owner record, or under an owner record a
//     witnessed summary has planned already; a pending release replaced by
//     another;
//   - a retirement lifted; a new one that names an envelope the witness
//     already holds or one the change does not witness with a committed
//     summary; a retirement moved, except when the successor it named is
//     stranded (witnessed, neither retired nor pending a release, with no
//     receipt and zero counters committed) and the change retires it by the
//     new successor too, as a successor that replaces a stranded one does
//     (rbstate successor.go, vector 66i);
//   - a new successor that retires anything but exactly one predecessor
//     and, besides it, at most the stranded successor that predecessor was
//     bound to; a predecessor retired that the witness does not hold with a
//     summary, does not quarantine, or holds a pending release for
//     (rbstate successor.go checkSuccessor);
//   - a commit that changes anything but committed marks of prepared
//     summaries, or that follows another mark than a prepare (the store's
//     commit is the only step between them) or a generation (a startup's
//     first write);
//   - any change made on a state the broker did not last read: every write
//     names the journal sequence it follows, and another is refused.
//
// The first document (genesis) is accepted only by an empty witness, and
// only as a new broker's: generation 1, no clock floor, audit 0 and no
// envelope. Its journal mark stores the broker instance's Ed25519 public
// key. A legacy journal without a genesis key is refused (ErrBrokerKey).
// A prepared summary may be rolled back to the committed one
// before it (a startup does) and a pending release dropped (a startup that
// finds it never reached the store does): neither changes the last
// committed summary.
//
// A broker holding the instance key can sign a false receipt. The witness
// checks the digest of each cited owner record and reads the stop a
// reconciliation lifts. Owner signature verification remains the broker's
// responsibility. The broker also checks that its store committed before a
// commit mark and that a stranded successor has no store entry.
//
// # The socket
//
// The server takes the socket the system manager made (FDName, inherited)
// and checks it and its folders; Listen of internal/renderbroker/ipc binds
// one on a path for tests. A connection carries one exchange, in
// length-prefixed canonical frames (ipc.ReadFrame and ipc.WriteFrame): the
// server reads the peer's credentials before it reads or writes a byte and
// closes, with nothing written, unless the peer is the broker's account; it
// then sends a hello with its own credentials (SCM_CREDENTIALS), reads one
// request (read, genesis, prepare, commit or generation), answers it and
// closes. The client refuses a server whose hello does not carry the
// witness account's user. Both directions check the render-witness/2
// format and report ErrVersion for a different protocol version.
//
// # The broker's side
//
// Client is rbstate's Witness over the socket: LoadWitness reads, and
// SaveWitness sends the change as the request it is (genesis on an empty
// witness, generation when only the generation rose by one, commit when it
// only marks prepared summaries committed, prepare otherwise). The first read
// pins the sequence, head and document digest in memory. Each later read must
// match the pin. A successful save advances it to the expected next mark.
// A mismatch or a failed save latches the client. Subsequent loads and saves
// return ErrForeign until the broker process restarts.
//
// Before sending a save, the client records the pending document digest
// alongside the current sequence and head in the broker's witness-anchor.
// This costs one additional synced file write per save. Once the witness
// acknowledges the write, the client advances the anchor and clears pending.
// A version 1 anchor has no pending write and upgrades on the next save.
//
// At restart the journal must contain the anchored mark (ErrBehind). The
// client accepts that mark, the next mark with the pending document, or the
// abandon of that write back to the anchored document. For the abandon case
// the witness checks both marks after the requested sequence and returns the
// abandoned document digest in its read reply. Any other extension returns
// ErrAhead and leaves the anchor in place.
//
// # Restores
//
// A restore of the broker's store alone leaves the witness ahead of the
// store: the startup checks find the store stale or a witnessed envelope
// fenced and quarantine it. A restore of the witness's folder alone leaves
// the witness behind the anchor: the broker stays down. Neither is ever
// repaired in silence.
//
// Broker startup refuses a missing anchor when the store holds state. An
// interrupted first start with an empty store can still finish. After a
// rollback or missing-anchor refusal the owner starts over with a new broker
// key, enrollment and envelopes.
//
// Until an anchor outside both folders is checked, restoring matching copies
// of both folders goes undetected. Wiping both folders and restoring only
// broker.key lets every unexpired envelope be registered again at full budget.
package witnessd
