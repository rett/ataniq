// Package wire is the vocabulary of the lead holder's two sockets: the attach
// protocol that the holder's service and the console's attach client share,
// and the control protocol the daemon speaks to the holder (the lead-hosting
// design, section 2.2).
//
// # Boundary
//
// The package is pure. It works on [io.Reader] and [io.Writer], opens no
// file and no socket, starts nothing and imports only the standard library
// (an import guard test keeps it that way). Who is connected, which ticket
// was issued and when a Hello may come are decisions of the holder, not of
// this package.
//
// # Frames
//
// A frame is one type byte, a four-byte big-endian payload length and the
// payload. A [Reader] is made for one [Direction] and checks the header
// before it reads or allocates any payload: an unknown type for that
// direction, or a length over the cap of the type, is an error and the reader
// reads nothing more. A payload that is declared large but never arrives is
// not allocated up front: the reader doubles its buffer as bytes come in, up
// to the declared length.
// [Write] and [Writer] write one frame, for one direction as well: they refuse
// a type that the direction does not have, exactly as the reader on the other
// end would, so a holder cannot send a client a Hello.
//
// # Payloads
//
// Structured payloads are JSON objects, decoded strictly: a field that the
// struct does not have (also one that differs only in case), a repeated
// key, trailing data, a value over its length cap, text with a control
// character, a Unicode format character (category Cf: the bidirectional
// controls, zero-width characters, the byte order mark) or a line or
// paragraph separator (U+2028, U+2029), and text that is not valid UTF-8 are
// all refused. [Sanitize] replaces the same characters. Invalid UTF-8 is
// refused as it comes: a raw invalid byte, and a \uD800 to \uDFFF escape that
// is not half of a pair, are errors and are never replaced by U+FFFD (an
// escaped U+FFFD itself is fine). The Encode functions apply the same checks,
// so a well-behaved sender cannot produce what the decoder refuses. Input, Paste,
// Output and Snapshot are binary and have helpers to build and split them.
//
// A field whose zero value could be read as a real answer (an epoch, an
// output position, a presence flag, the writer's name and pid, the op of a
// request, the version of a Hello and of a Welcome, the ticket of a Hello,
// the digest of a Check) is required: a payload that lacks it, or has it
// null, is refused, not decoded as zero.
//
// # History
//
// A History frame ([TypeHistory], holder to client) carries the rows that
// scrolled off the holder's main screen, for a console that attaches after a
// drop: a version byte, the output position at which the ring was read, the
// number of the oldest row, and entries that are encoded rows (opaque here)
// or omitted intervals with no content ([History], [EncodeHistory],
// [DecodeHistory]). Its decoder is strict and bounded ([MaxHistoryPayload],
// [MaxHistoryRows], [MaxHistoryRowBytes]) and another version is
// [ErrHistoryVersion]; [History.Fit] cuts a ring that is over the caps from
// its oldest end and says so in the oldest number. The holder does not send
// the frame yet, and a client treats one as out of order.
//
// # Protocol errors
//
// A frame that breaks the protocol (a type its direction lacks, a length over
// its cap, a payload the strict decoder refuses, a frame out of order) is
// answered by closing the connection, as the lead-hosting design says. There
// is no protocol-error notice: a Notice reason exists for a Hello that is
// refused for a known cause ([ReasonRefusedTicket], [ReasonRefusedBusy],
// [ReasonRefusedVersion]) and for events on a healthy connection, never for a
// broken one. The errors of this package ([ErrInvalid], [ErrUnknownType],
// [ErrTooLarge], [ErrTooSmall]) say what to log before the close.
//
// # Control requests
//
// On the control socket the daemon sends requests and the holder answers
// with responses. The daemon mints the attach ticket ([NewTicket]) and gives
// it to the holder in an [OpTicket] request and to the console out of band;
// the holder never returns a ticket. An [OpTicket] request names the attach role the ticket is
// for, and the holder answers ok, or [CodeBusy] when that role is taken (a
// writer ticket is accepted only while there is no writer). Any request may
// carry a command id, which the holder records in its event log.
//
// A managed holder takes only bound viewer tickets: an [OpTicket] request for
// [RoleViewer] with an [AttachBinding] (the desk connection hash the daemon
// asserts for the desk stream, and the [LaunchID]), and the Hello that
// presents the ticket carries the same binding. The holder compares the two,
// and the launch with its own, before it claims a slot or sends anything; it
// cannot see the desk's TLS, so the binding is the daemon's assertion, which it
// compares but cannot verify. A managed holder answers a writer ticket
// [CodeWriterRefused] and a binding for another launch [CodeWrongLaunch]. A
// binding refuses a writer on encode and on decode, a present "bind": null is
// refused, and a scratch holder refuses a binding in a ticket request or a
// Hello. The member is additive: a request or a Hello without it is the bytes
// it was, and the control version and [ProtocolVersion] are unchanged. The desk
// connection hash never goes into a log.
//
// A managed holder can also be drained by desk connection: an [OpDrain]
// request carries a [DrainOrder] (a revocation id and revision, the holder's
// own [LaunchID] and up to [MaxDrainConns] desk connection hashes), and
// the holder fences those hashes, voids their tickets, takes out their
// viewers and answers with a [DrainReceipt] only after every drained viewer's
// sender has returned. A fenced connection is refused at registration
// ([CodeFenced]) and at attach, before a slot, a Welcome or a snapshot. The
// operation and member are additive, a present "drain": null is refused, and
// no desk connection hash goes into a log.
//
// An [OpInject] request carries a message id and a text ([CheckMessageID],
// [CheckInjectText]), both or neither, and no other operation has them. The
// answer of a delivery that was tried is an ok [Response] with an
// [InjectResult]: three words from closed sets ([InjectOutcome],
// [InjectReason], [InjectWritten]), of which only the combinations listed on
// [InjectResult] are valid, on encode and on decode, and a detail of printable
// ASCII. A result may also say in "keys" how many keys were written to remove
// the holder's own earlier, unsent text before the message (see
// [InjectResult]); the member is additive and left out when there were none. A
// refusal ([CodeDisabled], [CodeWrongEpoch], [CodeBusy], [CodeBadRequest])
// always means that nothing was written. The package judges the form only:
// whether a delivery may happen, and what the text says, are the holder's
// affair. A holder that delivers messages says so in its [Status]
// (TakesMessages, the member "takes_messages", written only when true and
// refused when present with another value): a status without it, as every
// earlier build wrote, takes none.
//
// An [OpInterrupt] request asks the holder to write its one interrupt key to
// the lead. It carries the epoch and, optionally, a command id, and any other
// member is refused. The answer is a bare ok [Response] when the key was
// written whole, or a refusal. [CodeInterruptUnproven] says that the holder
// cannot tell whether the key was written; every other refusal means that
// nothing was written. A holder that writes the key says so in its [Status]
// (TakesInterrupt, the member "takes_interrupt", with the rule of
// "takes_messages").
//
// # Versions
//
// Both sides send [ProtocolVersion] in Hello and Welcome. Any change to an
// attach payload that an older decoder would refuse (a new field, a new
// required field) is a new protocol version. The control frames are versioned
// from 1 ([ControlVersion]): a request or a response carries its version in
// the member "version", and one without it is version 1. A version 1 frame is
// written without the member, so it is the bytes every earlier build wrote
// and reads. A holder and the daemon that launches it are expected to come from
// one build, which the daemon and ataniq-scratch check
// against the holder's build identity before they launch or attach
// (internal/leadholder/buildid, the refusal holder-version-skew); a frame of a
// later version is refused by the v1 codec. A holder that cannot
// decode a request answers [CodeBadRequest], so a request with fields or a
// version it does not know writes nothing. Because the decoders are strict, a peer of
// another version may fail to decode; [HelloVersion] and [WelcomeVersion]
// read only the version from a payload that may have unknown fields, so that a
// holder can answer a newer client with a refused-version notice and a client
// can report a newer holder.
//
// A holder can be older than its daemon all the same. A managed lead can run on
// over a planned restart, and the daemon that starts next, which may be of a
// newer build, goes on with the holder that it finds. That holder refuses a
// member or an operation that it does not know, and it never writes one that
// came later. So a change of the control frames keeps to these rules:
//
//   - A new optional member of a request needs a sign in the [Status] first, as
//     "takes_messages" is the sign for a message: the holder says there that it
//     reads the member, and the daemon sends it only to a holder that says so.
//     A new operation needs such a sign too.
//   - A new member of a response or a status is optional, and what its absence
//     means is written down with it.
//   - A new version of the launch authentication does not replace the one
//     before while the daemon still takes back holders that speak that one.
//
// The other way round there is no such promise: a daemon that is older than the
// holder may fail to read its answers, and then closes the lead. The exchange
// of a holder of version 3 is stored in testdata/holder-auth3, and a test plays
// the daemon against it.
//
// The pre-start exchange has separate payload codecs on the same control
// frame types. [ControlOffer] and [ControlHello] exchange protocol ranges
// and select the highest common version. For a known v1 peer, display uses
// the legacy Status request and response. [NegotiateLaunch] requires a v2
// agreement and compares the build, pack, required capabilities and exact
// [LaunchSpec] digest. The holder accepts an optional spec as the second
// request on the same connection as the hello. It answers with a [Response],
// carrying the [NegotiationRefusal] code on a negotiation failure. An OK
// acknowledges agreement on the spec bytes. Starting the agent is separate.
//
// A holder started with a per-launch secret speaks [LaunchAuthVersion] on the
// same frames and refuses everything else on its control socket. The daemon
// opens with a [LaunchAuthOffer] (the lead role, home, binding, holder, role
// epoch and launch intent it means, and a daemon nonce), the holder answers
// with a [LaunchAuthHello] (the v2 hello members, the [LaunchID] it is for, its
// own nonce and an HMAC-SHA256 over both nonces and the binding, intent
// included), and the daemon ends with a [LaunchAuthProof] (the same
// construction under the other endpoint label). Only then does the holder
// accept one more frame, the spec or one legacy request. The secret is exactly
// [LaunchAuthSecretSize] bytes. The role epoch alone does not name a launch (a
// re-enrolled home restarts role epochs at 1), so the launch intent is in the
// binding, in the MAC (label "ataniq.holder.launch-auth.v2") and in the hello,
// and a hello that names another launch than the offer's is refused before any
// MAC is computed. [LaunchAuthMAC] says what a MAC covers, and the
// four halves ([SealLaunchAuthHello], [VerifyLaunchAuthProof],
// [VerifyLaunchAuthHello], [SealLaunchAuthProof]) are the code both ends share.
// The v2 payloads, decoders and fixtures are unchanged, so a scratch holder or
// daemon never sees the new forms. Nothing in this package holds a secret, a
// nonce or a MAC in an error.
//
// A managed holder also says how its start goes: [Status] has one optional
// member, "start", a [StartStatus] with a phase and, with the phase refused
// only, a reason. Both lists ([StartPhases], [StartReasons]) are closed, and
// the decoder refuses a phase or a reason outside them, a reason with any
// other phase, and a present null. The phase judged is not released
// ([StartStatus.Released]): the judgement passed and nothing was released yet.
// [StartStepAllowed] is the order of the phases. A scratch holder has no start
// and its answer is as it was. The member adds no operation and no version: a
// holder and the daemon that launches it come from one build.
//
// # Peer file
//
// A managed holder's one control peer is the enrolled daemon, and the file that
// names it is [EnrolledPeer]: the daemon's UID and GID and the exact cgroup of
// its unit, in one canonical JSON line ([EncodeEnrolledPeer],
// [DecodeEnrolledPeer], [PeerFileName], [MaxPeerFile]). The launcher writes it
// as root into the launch folder, mode 0440 for root and the holder's group,
// before the holder starts; the managed holder reads it once, at start. A
// decoded peer file proves nothing about who wrote it: that is the reader's
// checks of the folder, the file's owner, group and mode, not this package's.
//
// # Epochs
//
// Epochs are numbered from 1. Epoch 0 is invalid wherever an epoch is
// carried (a control request, a Welcome, a Status), on encode and on decode,
// so a payload that lacks an epoch can never match a holder's.
package wire
