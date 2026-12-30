// Package clientapi implements the daemon's "ataniq.client/1" Unix socket
// protocol and "ataniq.client/2" on authenticated desk streams.
//
// This package is provisional and unqualified. It has not been tested against
// a hostile peer beyond its own tests, and nothing here is a claim of
// isolation.
//
// # What version 1 is
//
// Version 1 is read-only. It has two operations, "hello" and "status". It has
// no command, no command ID, no approval and no event stream, and it says so
// on the wire: without an extension, the hello result carries "mutations":
// false and lists the two operations. Every other operation is answered with
// the code "unsupported-operation". A server may register extension
// operations; hello then lists them and says whether one mutates. No release
// build registers one. A version that adds commands to every build is a
// different protocol name.
//
// # Extensions
//
// A caller of [Serve] may pass [Extension] values in [Options].Extra. Each
// names its operations, lower-case letters, digits and dashes around exactly
// one dot, such as "canary.start", and serves them in Handle. Serve refuses an
// extension that names no operation, a name that is not of that form, or one
// that repeats another extension's, before it accepts. With none the server
// answers as without the field. With one or more, hello lists the base
// operations and then each extension's, in order, and says "mutations": true
// only when a registered extension's Mutating is true. A request names an
// extension operation in "op" and may carry "params", one JSON object inside
// the request line cap that hello and status ignore; for an extension operation
// a params member that is not an object, or that repeats a top-level key, is
// "invalid-request". The request passes the same peer check, caps, timeouts and
// counters as the base operations. A panic in Handle, a result that cannot be
// marshalled or panics while it is, one over the response cap, and an error
// body that is not well-formed are answered "internal"; a well-formed error
// body is sent with its own code, which an extension may choose (lower-case
// letters, digits and dashes, starting with a letter) except the codes that end
// a connection.
// [Client.Call] is the client side.
//
// # Managed requests
//
// [Serve] exposes only version 1. Supply its [Handler] and extensions from
// the scratch inventory, including scratch-only status summaries. A desk
// transport gives its authenticated stream to [ManagedServer.ServeConn].
// Every frame on that stream must use version 2. ResolvePrincipal verifies
// the enrolled identity on the connection. A missing verifier, failed proof
// or top-level "principal" field gives "forbidden". The managed handler
// obtains the verified identity from [PrincipalFromContext].
//
// A version 2 "hello" returns [ManagedHelloResult]. Its capabilities object
// maps each visible target ID to an array of operation names. A managed call
// supplies "target", "op" and optionally a "params" object. The server reads
// the caller's current capabilities on every call and checks the principal
// and permissions again before delivering the response. A missing target
// permission gives "forbidden". The handler rechecks authorization when
// committing an effect.
//
// # Connection identity and receipts
//
// [ManagedServer.ServeConn] draws a [ConnID] of 128 random bits for each
// stream it admits. Every handler call sees it with [ConnFromContext], next
// to the principal, so that state can be held per connection. The ID is never
// written to the peer; the peer is told only [ConnID.Short]. A connection
// belongs to the principal that its first proof named: a later proof for
// another principal is "forbidden".
// [ManagedOptions].OnClose runs exactly once for each connection that proved a
// principal, with the principal, the ID and a [CloseReason], when the stream
// ends for any reason; it is how the caller closes what the connection held.
//
// The server checks the capabilities again after a handler returns, and turns
// a change into "forbidden". A handler whose effect is already admitted
// returns [Admitted] (a receipt naming the command and its admission) instead:
// the server then checks only the principal and the connection, and releases
// the receipt, so that an effect that happened is not reported as a refusal.
// Any other result keeps the full recheck.
//
// # Sending a message to a lead
//
// [OpLeadSend] carries a [LeadSend], the only request of this package with
// the text of a message. Its record, [LeadSend.Command], holds the text's
// SHA-256 instead: a receipt, a [ReceiptLookup], an error and a log line carry
// the digest, the length, the time and the outcome, never the text.
// [CheckSendText] applies the body rules except the one against a forged
// header, which this package cannot apply: the lead's holder applies it before
// it writes anything, and the daemon relies on the holder for it.
//
// The receipt of a send that the daemon refused as [SendUnsettled] names, in
// "uncertain_id", the message that the daemon holds the launch for. The
// journal does not keep the member, so a receipt read again lacks it. It is
// also left out when that message has the refused command's own ID; the next
// refusal, of a send with a new ID, names it. Naming that message in a later
// send is the operator's statement that they looked at it: a client names it
// only after the operator confirmed.
//
// The window status of a row names the operations a window request for it may
// name in "offered_ops". A daemon includes the member only when it offers an
// operation beyond stop and start, and such a daemon needs a desk of the same
// release or newer: an older desk refuses the whole status when the member is
// present. A status without it offers stop and start only.
//
// # Interrupting a lead
//
// [OpLeadInterrupt] asks for one key to be written to a lead: the lead's
// holder writes it, and nothing else is sent. It is a [LeadCommand] with the
// fields of a stop, and its word in a window request and in "offered_ops" is
// [WindowOpInterrupt]. An interrupt answers no dialog with yes and approves
// nothing. A receipt of "done" says that the key was written, and nothing
// about what the lead's turn did with it.
//
// The receipt of "not-done" has [InterruptDisabled] (the lead's holder writes
// no interrupt) or [InterruptBusy] (nothing was written; it may be tried
// again), and may have a reason that other commands have. The receipt of
// "uncertain" may also have a reason that other commands have, such as
// "in-progress"; only [InterruptUnproven] means that it is not known whether
// the key reached the lead and that no later lookup says more, so the
// operator decides.
//
// An interrupt refused before its admission is answered [CodeInterruptRefused]
// with a reason of the list of [CodeSendRefused], never a second list: nothing
// was admitted, and nothing reached the lead. [InterruptRefusalReason] reads
// it. The server tells it even when the capability of the interrupt ended
// while the handler ran. An interrupt whose capability is gone before the
// handler runs is answered "forbidden", as a stop is. The desk cannot tell
// that answer from one given after an admission, so every "forbidden" or
// "internal" and a malformed reply leave the outcome unknown to it. The daemon's spacing for one lead is [InterruptSpacing]; the
// desk withholds its key for that time, because the refusal for the rate is
// counted and a few counted refusals close the window.
//
// # Desk stream kinds
//
// A [ManagedServer] with a [ManagedOptions].Gate serves two kinds of stream.
// The first line of every stream must be a [FrameOpen] frame, with the
// "frame", "request_id" and "kind" members and the protocol name of version 2,
// and the kind is "control" or "view-stream"; anything else is "forbidden" and
// the stream is closed. The answer to an accepted frame is a response with an
// [OpenResult]. A control stream asks [ControlGate.OpenControl]: the gate
// decides whether it may open (a second one of a principal is the gate's to
// refuse) and what follows from it; the server only closes a refused stream.
// A control stream then serves the requests of version 2 as before. A view
// stream carries "token", asks [ControlGate.ResolveView] for the parent
// control stream, target and launch, and opens only with both IDs and a
// live parent of the same principal. It accepts no request (a line
// from the peer ends it with "forbidden"), carries only the frames that the
// [ManagedOptions].ServeView callback sends with [ViewStream.Send], and ends
// when its parent ends, with [CloseParent]. The callback reads the principal
// with [ViewStream.Principal] and ends a stream it is done with by
// [ViewStream.Close]. A stream that the gate refuses gets no OnClose call. A
// control stream that [ManagedServer.End] ended while the gate decided is
// refused after it, with an OnClose call when the gate had admitted it. A
// view stream that opened gets its own, with its own ID and [CloseParent]
// when its parent ended first, and OnClose is told the kind ([KindControl] or
// [KindViewStream]), so that a caller closes a control window only for a
// control stream. Without a gate no kind exists, the kind is empty and the
// stream is the plain one of version 2.
//
// # Liveness
//
// On a control stream the server sends a [FrameLiveness] frame every
// [ManagedOptions].LivenessInterval (10 seconds by default), numbered from 1,
// and the peer must echo it with the same "seq" within
// [ManagedOptions].LivenessTimeout (5 seconds by default). Otherwise the server
// closes the stream, and OnClose gets [CloseLiveness]. The echo is not a
// request: it is not answered, not counted and does not move the idle
// deadline, so a peer that only echoes still ends by the idle timeout. An echo
// of a frame the server did not send counts for nothing. A reader of its own
// takes every line off a control stream, so the echoes are handled while a
// request is: only a peer that stops echoing is closed, never one that waits
// for a slow handler. (A peer with more than sixteen requests in flight waits
// on the stream, and its echoes with them.) This covers a broker that is alive
// but stuck; view streams are not pinged.
//
// A handler offering [OpDirectoryList] advertises it on one directory target.
// Send that target with "directory.list" to read a [DirectoryListResult].
// Each row carries the assigned lead's target ID, also present in hello.
// Use its display name for presentation and compare the target ID in full.
// A changed directory can invalidate the list target and require a new hello.
// A lead's target (prefix "lead2/") names its authority, project, role and the
// generation and binding ID of the home's row: a relaunch keeps it and an
// ownership commit changes it. A row's Launch is the current launch, epoch and
// intent, whose [DirectoryLaunch.ID] is the opaque launch ID; it is null for a
// lead never launched. A row not confirmed by a fresh snapshot of the home has
// Stale set and a word in StaleReason.
//
// [ManagedClient] is the client side over a stream the caller opened: it
// sends version 2 only, with the limits and error mapping of [Client], and it
// reads a "unsupported-protocol" answer from a server without version 2 as
// that refusal, never retrying with version 1.
//
// # Attach tickets
//
// A handler wrapped by [Attach.Wrap] serves [OpAttachIssue] and [OpAttachOpen]
// for a target whose capabilities list them. A desk opens one stream per attach
// attempt, asks for a ticket with params {"v":1,"launch","mode"} and redeems
// it on that same stream with {"v":1,"redemption","token","launch","mode"}.
// The decoders are strict: exactly those members, spelled exactly, once each.
// Only the "viewer" mode is issued; "writer" is "forbidden" and never reaches
// the backend. The ticket is the issuer's private [Ticket]: principal,
// device, session, enrollment and policy revisions, target, the full launch
// ID, the mode, the [ConnHash] of the issuing stream and the expiry, with
// only the hash of the token. A ticket redeemed on another stream, by another
// principal, with a changed channel, or for another launch or mode is
// "forbidden" and spends nothing. An unredeemed ticket ends after 30 seconds
// ([DefaultTicketTTL], on the clock of [AttachOptions]) or with its stream
// ([Attach.ConnClosed]); a redeemed one keeps the launch's single slot until
// [Attach.Drain]. The first owner device to ask reserves the slot, another
// asker is "attach-busy", and a principal below the owner is "forbidden".
//
// The server's recheck after a handler returns does not turn what happened
// into a refusal. A redemption that started (the ticket is spent and
// [AttachOptions].Redeem accepted) is answered with its acknowledgement even
// if the capability for attach.open changed in the same call, as an
// [Admitted] result is. A reservation whose token cannot be delivered, because
// the principal, the capability or the stream changed while the call ran, is
// released at once: the peer never saw the token, so it holds no slot.
//
// The lost reply that remains is a redemption that started on a stream whose
// principal changed, or that ended, before the acknowledgement was written:
// the peer is answered "forbidden" or never answered, yet the holder side was
// told. The ticket stays spent and the slot held, as for any redemption in
// progress, until [Attach.Drain]. The holder side, not this package,
// reconciles it: it must drain on the end of the viewer it started, and a
// holder that is told of a stream's end ([Attach.ConnClosed], which keeps a
// spent ticket) or of a revocation ([Attach.Revoke], which returns the spent
// redemptions that match) must fence and drain those redemptions itself.
//
// # Wire
//
// One JSON object per line, UTF-8, each line ended by a single LF. A request
// line is at most [MaxRequestBytes] bytes (without the LF) and a response line
// at most [MaxResponseBytes] bytes (with the LF); both are advertised in the
// hello result. A request is
//
//	{"protocol":"ataniq.client/1","request_id":"<1..64 printable ASCII>","op":"hello"}
//
// and a response is either
//
//	{"protocol":"ataniq.client/1","request_id":"...","ok":true,"result":{...}}
//
// or
//
//	{"protocol":"ataniq.client/1","request_id":"...","ok":false,"error":{"code":"...","message":"..."}}
//
// Unknown fields in a request are ignored, "params" among them for the two base
// operations. A line that is not valid UTF-8 and JSON, is not an object, or
// lacks a field, is answered "invalid-request" (the connection stays open); a
// line over the cap is answered "too-large" and the connection is closed; a
// protocol name the server does not speak is answered "unsupported-protocol"
// with the list of supported ones. The codes are the [ErrorCode] constants.
// Messages are fixed texts: nothing the peer sent is echoed in them. The one
// peer-supplied value in a response is the request_id, echoed only when it is a
// valid one (otherwise it is empty). A connection may carry several requests in
// turn; responses come in request order.
//
// A response that would exceed the response cap is replaced by an "internal"
// error: the server never sends a line over the cap, and the client refuses to
// read one.
//
// # Status entries
//
// The status result lists entries of three kinds, told apart by "kind": a
// lead ("<project>/lead"), the supervisor ("supervisor") and a coordinator
// ("<project>/coord/<feature>"). The shown state is one of "desired",
// "starting", "ready", "degraded", "stalled", "stopping", "stopped", "ended"
// and "unknown"; "stalled" is shown for a coordinator only. A coordinator
// entry also carries "feature", "parent" (its parent lead's role string),
// "parent_epoch" (that lead's epoch at the coordinator's launch), "instance"
// (the coordinator's own epoch) and "identity". Those five members are omitted
// from the entry of a lead and of the supervisor; a client reads an absent
// one as unset. The identity is an identifier: compare it whole, never use it
// as a path or ref component, never match a prefix of it. A coordinator entry
// is a record: it grants no seat, approval or handoff. Adding these members
// and the kind is additive, so the protocol name stays "ataniq.client/1".
//
// # Peer check and its limit
//
// The server reads the peer credentials of every connection with SO_PEERCRED
// before it reads any byte, and answers "unauthorized" and closes when the UID
// differs from its own effective UID. That check does not tell the owner's
// console from any other unsandboxed process of the same OS user: any such
// process can dial the socket and is served. This is the limit that
// docs/design/security.md states, and version 1 accepts it by owner decision.
// Reading the two operations over this socket therefore discloses the registry
// summary to every process of the user that can reach the socket. A lead that
// runs in a sandbox must never see this socket; keeping it away is the
// sandbox's job and is not asserted or tested here.
//
// # Socket
//
// [Listen] creates the folder with mode 0700 and binds daemon.sock in it with
// mode 0600; see its documentation for why no wider window exists. A stale
// socket file is removed only by [RemoveStale], which the caller invokes after
// it holds the daemon lock.
//
// # Desk ingress
//
// [ListenDesk] serves the desk's local socket on the managed host. Unlike
// [Listen], it never makes the socket: the system manager makes it (a socket
// unit owned by root, in the desk group, mode 0660, in a folder owned by root,
// in the desk group, mode 0750) and passes the descriptor in under the name
// "ataniq-desk". ListenDesk binds, creates, changes the mode or owner of, and
// removes nothing, and closing the listener leaves the socket's path in place.
//
// The descriptor comes from the socket-activation environment: LISTEN_PID must
// be the process's own ID, LISTEN_FDS a canonical decimal from 1 to 16, and
// LISTEN_FDNAMES one colon-separated name per descriptor with "ataniq-desk"
// exactly once; the descriptor is 3 and the name's index. ListenDesk does not
// change the environment: the composition that also takes the admin socket
// unsets the variables after taking both. Before it accepts anything it checks
// that the descriptor is a listening Unix stream socket that root made (the
// owner of the socket's own inode) bound to exactly [DeskOptions].SocketPath,
// that the path's folder is a real folder owned by root, in the desk group,
// with mode exactly 0750, and that every folder above is a real folder owned
// by root that group and others cannot write. A desk group of 0 is refused.
// It never looks up the socket's path: the daemon is not in the desk group, so
// it cannot search that folder, and the descriptor is checked in its place.
// The path's owner, group and mode (root, the desk group, 0660) are set by the
// socket unit and checked as root by the host's account kits.
//
// The desk principal map, [ReadDeskMap], is the root-owned file that says
// which Unix account is which desk. It is a regular file, opened without
// following a symbolic link, owned by root, in the daemon's group, with mode
// exactly 0640, in folders that only root can change; it is read once. Each
// line is a comment, empty, or "<uid> <account> desk:<name> owner": four
// fields, single spaces, ASCII, LF-terminated, at most 64 entries and 16 KiB.
// Any other line, a duplicate UID, account or name, or an entry with UID 0
// refuses the whole file, and a file with no entry is [ErrNoDesks]. The map
// carries no issuer.
//
// Each accepted connection is admitted before a byte is read from it. The
// peer's credentials are read through the peercred package (SO_PEERCRED and a
// pidfd), and a kernel that gives no pidfd refuses every connection. The peer
// is refused when its credentials cannot be read, when its UID is 0, when it
// is the daemon's effective UID or a UID of [DeskOptions].ServiceUIDs (the
// daemon, home, holder, workload and lead accounts), and when it is not in the
// map. A map that names any of those UIDs refuses the listener itself. A
// refused peer gets one "unauthorized" line in version 2 with an empty request
// ID, then the bounded drain; the handler, the gate and the callbacks are
// never called for it. An admitted connection is first sent [DeskGreeting], one
// line written with the daemon's own credentials (SCM_CREDENTIALS, which the
// kernel checks), and is closed unserved, as a peer error, when that cannot
// be sent. The desk broker cannot learn the daemon's user from the connection
// itself, whose peer credentials are those of the system manager that called
// listen(2), so it waits for this line and checks its sender before it writes
// a byte. An admitted connection is then given to a [ManagedServer]
// with the principal {Issuer: the instance authority of [DeskOptions], ClientID:
// "desk:" and the name of its map entry}. The authority is the only source of
// an issuer, and a frame that names a principal is refused. The listener has no
// [Handler], no extension and no version 1 path: a version 1 line is refused as
// the managed server refuses it.
//
// # Admin socket
//
// [ListenAdminSocket] takes the daemon's root admin socket the same way: the
// system manager makes it (root, group 0, mode 0600, in a folder owned by
// root, group 0, that group and others cannot write) and passes the
// descriptor in under the name "ataniq-admin", read from the same
// socket-activation variables, which it leaves set. Before a listener is made
// the descriptor must be a listening Unix stream socket whose inode root owns,
// bound to exactly the path given, and the path must pass
// [CheckAdminSocketPath]: unlike the desk's, the admin socket's folder is
// searchable, so its path is looked up without following a link and its
// owner, group and mode are checked, then its folder's and every folder's
// above. The descriptor's own mode is never judged, since the kernel reports
// its own bits for a socket descriptor. Root's client runs the same path rule
// before it dials. Nothing here serves the socket: the daemon's admin service
// does, on the listener it is given.
//
// # Boundary
//
// The package defines its own wire structs and imports no other package of
// this repository except the peercred leaf, which holds itself to the
// standard library and golang.org/x/sys and through which the desk ingress
// reads peer credentials and sends its own. The caller supplies values through
// [Handler]. The server bounds connections, request size, idle time and write
// time; it does not bound what a handler does. Apart from the desk greeting,
// it does not authenticate the daemon to the client: a client trusts the path
// it dials.
package clientapi
