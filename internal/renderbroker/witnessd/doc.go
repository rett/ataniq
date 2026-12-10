// Package witnessd keeps the render broker's witness domain (formats.md
// section 1) out of the broker's reach: a separate process, under its own
// account and in its own state folder, owns the witness and serves it to the
// broker over a local Unix socket. It is phase 1 of the witness (owner
// decision D4). The package holds the server, the broker's client and the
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
// A change that would rewrite history is refused with nothing written:
//   - a generation other than the witnessed one, outside a generation
//     request;
//   - a clock floor (last_time) behind the witnessed one, or none where one
//     is witnessed;
//   - an audit sequence behind the witnessed one;
//   - a witnessed envelope removed, or its retirement lifted or moved to
//     another envelope than one the change witnesses for the first time
//     (a successor that replaces a stranded one retires anew);
//   - an envelope's committed head (the current summary when committed, else
//     the previous one) behind the witnessed one;
//   - a commit that changes anything but committed marks of prepared
//     summaries;
//   - any change made on a state the broker did not last read: every write
//     names the journal sequence it follows, and another is refused.
//
// The first document (genesis) is accepted only by an empty witness, and
// only as a new broker's: generation 1, no clock floor, audit 0 and no
// envelope. A quarantine may be lifted (an owner release does), a prepared
// summary rolled back to the committed one before it (a startup does) and
// a pending release resolved: none of those moves a committed head back.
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
// witness account's user.
//
// # The broker's side
//
// Client is rbstate's Witness over the socket: LoadWitness reads, and
// SaveWitness sends the change as the request it is (genesis on an empty
// witness, generation when only the generation rose by one, commit when it
// only marks prepared summaries committed, prepare otherwise). The client
// keeps an anchor in the broker's own state folder: the sequence and hash of
// the last mark it saw. A witness whose journal is shorter than the anchor,
// or holds another mark at the anchor's sequence, has been restored or
// replaced: every load answers ErrBehind and the broker serves nothing.
//
// # Restores, and the phase 1 limit
//
// A restore of the broker's store alone leaves the witness ahead of the
// store: the startup checks find the store stale or a witnessed envelope
// fenced and quarantine it. A restore of the witness's folder alone leaves
// the witness behind the anchor: the broker stays down. Neither is ever
// repaired in silence.
//
// Restoring both folders together, the broker's state folder with its anchor
// and the witness's folder, to copies taken at the same time goes
// undetected in phase 1: nothing outside the two folders remembers a later
// state, so the generation counter and the witnessed heads go back with
// them. Phase 2 adds evidence held outside both folders.
package witnessd
