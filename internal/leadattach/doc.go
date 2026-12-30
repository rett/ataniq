// Package leadattach is the console's attach client: a
// [terminalconsole.LiveSource] that shows a lead's session, which a holder
// keeps, by speaking the attach protocol of [wire] over the holder's attach
// socket (the lead-hosting design, sections 2.2 to 2.5). The cockpit package
// may not import net or os; this package does, and gives the cockpit only the
// types it names.
//
// # Use
//
//	tickets, ready := leadattach.FileTicketSource(file)
//	c := leadattach.New(leadattach.Config{
//		Socket:      path,                      // the holder's attach.sock
//		Mode:        leadattach.ModeWriter,     // or ModeViewer
//		Name:        "console",                 // shown when the writer changes
//		Tickets:     tickets,                   // a fresh single-use ticket, or ErrNoTicket
//		TicketReady: ready,                     // is there one? takes nothing; nil: always dial
//	})
//	// hand c to the cockpit as its Options.Live; the cockpit calls Start.
//
// # States
//
// Start never blocks. For a scratch ticket, a goroutine asks Config.TicketReady
// whether there is a ticket, at once and then every [TicketPoll] (500 ms), and makes no
// connection while it does not say yes (nil): the status shows "waiting for a
// ticket" and the holder sees nothing (a connection that closes with no Hello
// would be counted and logged there as a refused handshake). When the check
// says no with a reason (an error that is not [ErrNoTicket]), the status shows
// the reason after "waiting for a ticket". Only when it says yes, or when
// there is no check (it is nil), the goroutine dials the holder's socket and
// then asks Config.Tickets for the ticket: the ticket is read after the dial,
// because the source empties a ticket when it gives it and a ticket taken
// before a dial that fails would be lost. With no ticket after all (another
// reader took it) the connection is closed again and the status shows
// "waiting for a ticket"; a dial that fails shows "cannot connect" and is
// tried again after the same wait. [FileTicketSource] gives the pair for a
// ticket file; its check is one lstat and takes nothing, and a file that it
// refuses (a wrong mode, say) shows the reason that a read of it would give,
// with no connection. With a ticket the client sends the Hello (the handshake
// deadline starts then) and reads the Welcome. The state is attached only once
// the first snapshot of the connection is applied: until then it is
// connecting, and input is dropped and counted, because the pane still shows
// another screen and the modes are not the holder's yet. A refusal before the
// Welcome becomes the reason of the disconnect: refused-ticket and refused-busy
// send the client back to waiting for a ticket, refused-version (and a Welcome
// of another protocol version) stops it. A lost connection goes back to
// waiting for a ticket, and so does one the holder broke the protocol on, after
// a wait that doubles with each such connection (up to 30 s). The Exit frame
// ends the pane and the client: disconnected, "session ended", no reattach.
// So does a State frame whose stream-ended fact is yes when the connection is
// lost before the Exit.
//
// [NewViewer] asks its ticket service before dialing. While the service has
// no ticket the client waits without opening a connection. Every new dial,
// including a retry after a failed dial, asks for a fresh viewer ticket.
// The viewer pins the lead and epoch for its lifetime. [Config.ExpectLead]
// and [Config.ExpectEpoch] can supply either part of the pin in advance.
// The first Welcome that passes the role check supplies each missing part,
// whatever its value (epoch 0 and an empty lead are pinned like any other; a
// Welcome that fails the role check pins nothing). A Welcome that disagrees
// with the pin gets a Detach before any snapshot or input. The client keeps
// its last screen and stops with an epoch-changed notice asking the operator
// to select the lead again. A ticket source returning [ErrReselect] also
// stops the client this way, on every path that asks it: the viewer service
// before a dial, and the presence check and the ticket read of [New]. The
// scratch --attach path uses [New], which enables pinning only when its
// caller supplies an expected lead or epoch.
//
// [NewViewStreamViewer] is the viewer of a managed lead: it never reaches the
// holder, only the daemon's desk socket, where each connection is one view
// stream that the daemon relays from the holder. Its source gives view tokens
// in place of tickets. Each connection writes exactly one line, the open
// frame with the token, and then refuses every write: no Hello, input, resize
// or Detach. A refusal of the open is a lost connection and the client asks a
// new token after [TicketPoll]; the stream's lines are read with the viewwire
// reader, a malformed line is a protocol error with the backoff below, and
// the daemon's end line names its code in the reason before a new token is
// asked. From the Welcome on, everything is as for [NewViewer], and a resync
// is a new stream, a new token and a fresh snapshot.
//
// A check mismatch or a gap in the output positions makes the client close the
// connection, with a Detach, and attach again with a new ticket: the state is
// resyncing until the new snapshot is applied. The mismatch and the resync are
// counted. The first resync is followed at once; from the second the wait
// doubles (up to 30 s) and the reason says so, so that a holder whose replica
// goes wrong again and again before a Check past the snapshot has matched is
// not asked for a snapshot in a tight loop. The counts of resyncs and of
// protocol errors go back to zero only when a Check past the snapshot's
// position matched on a connection: the Check the holder sends right after
// each snapshot matches the screen just restored and shows nothing about
// following its output. A replica that follows the output for at least one
// Check each time is attached again at once, however often it diverges later;
// the wait is for one that does not get that far. A resync Notice from the
// holder, which drops output this client could not take and sends a new
// snapshot on the same connection, also makes the state resyncing until that
// snapshot is applied.
//
// # What the client feeds
//
// The frames are applied in order, on one goroutine, to the pane that the
// cockpit made and gave to Start: Snapshot to Restore, Output to Write (its
// start position must be the position the client has reached), Size to
// Resize, Exit to End. The mode set of the holder's Modes frame is kept in
// full for the mouse encoding, and the mouse, paste and focus part of it is
// LiveStatus.Modes: the cockpit decides what to ask of the outer terminal from
// that and not from the pane. Until a Modes frame comes on a connection, the
// modes of its first snapshot stand in. State fills the end facts, the idle
// word and the title, and ends the pane only when it says the stream ended.
// The Role frame updates the role, and the holder's Notice is the one notice
// of a writer change; a Role frame that takes the writer role away from the
// client, and a writer-released Notice that comes while the client is the
// writer (a release that closes the connection sends no Role frame), also
// fence the input (see Input). The Notice with the reason input-broken (the agent's
// input is broken for good) is shown once, in a text of this client's own.
//
// The pane's Options.Replies must stay nil in live mode: the holder alone
// answers the session's queries, and a replica's answers would reach the
// session as typed input. The cockpit's startLive makes the pane without a
// Replies function (a test here keeps it so), and nothing in this package
// takes anything out of the pane to send.
//
// The status counters are LiveStatus.CheckMismatches (digest mismatches and
// position gaps), Resyncs (this client's reattachments and snapshots the
// holder pushed on its own) and RefusedInput (input dropped because the client
// is not attached as the writer, and viewer-input-refused notices from the
// holder). LiveStatus.Counters lists the client's own, all named client-*
// (snapshots, position-gaps, checks-skipped for a Check at another position,
// input-dropped for a full queue, input-fenced (also LiveStatus.InputFenced)
// for what was queued when the writer role was lost or the connection was
// given up, keys-unencodable, pastes-refused, notices-dropped), then the
// holder's from its Exit in name order. The holder's State frame carries no
// counters.
//
// # Input
//
// The sink that Start returns sends input only while the state is attached and
// the client both wants to write (Config.Mode) and was granted the writer
// role; otherwise the input is dropped and counted. A key is encoded for the
// modes of the client's own pane when it is encoded ([EncodeKey]): the pane is
// restored from the snapshot and fed the same bytes as the holder's, so it is
// the screen the user sees, and the holder's Modes frame for the same output
// can still be on its way. A mouse event is encoded for the modes of the last
// Modes frame ([EncodeMouse]), as is LiveStatus.Modes (the lead-hosting design,
// section 2.4). Both go in Input frames; a paste goes in a Paste frame
// whole (the holder wraps it for the session's paste mode), or is refused with
// a notice when it is over the 64 KiB a frame holds, because several frames
// would be several pastes. Resize sends the newest size only, as a Resize
// frame, and not the size the holder already has. A size asked for while
// connecting or resyncing is sent as the writer whenever a snapshot moves the
// state to attached (the first of a connection, and the one after the holder's
// own resync Notice), if it differs from the holder's.
//
// The input is fenced when the client loses the writer role (a Role frame that
// demotes it, or a writer-released Notice) and when a connection ends with
// input still queued (a replacement: the holder dropped it, or the client gave
// it up to resync): every Input and Paste frame and the Resize still waiting is
// dropped, counted in client-input-fenced (a size counts as one) and said once
// in an input-fenced notice. On a fenced connection the queue takes nothing,
// and the sink counts what is typed as refused, until a Role frame makes the
// client the writer again. That frame lifts the fence before the status says
// writer, so input typed as soon as the status says writer is sent; a frame
// that demotes the client changes the status first and fences after. Nothing
// queued for one connection is ever sent on another. A frame the sender had
// already taken from the queue is written whole, for the holder to refuse. With
// [Config.ReconnectAsViewer] the client is also a viewer from then on, and also
// after a writer connection ends: its next connections ask for
// [Config.ViewerTickets] (before the dial, like the service of [NewViewer]),
// accept only the viewer role, and the user asks for the writer again with a
// new client. The default, the scratch --attach path, keeps asking for the role
// of its Mode.
//
// Sending never blocks the cockpit: frames wait in a queue of at most 256, a
// run of keys shares frames of up to 64 KiB, and what does not fit is dropped,
// counted and, once for each overflow, shown in a notice. A holder that does
// not take a frame within Config.WriteTimeout is given up.
//
// # Key encoding
//
// The encoding is the legacy terminal one, never an enhanced one: the holder
// reports no keyboard enhancement mode, a session that did not ask for one
// reads the legacy bytes, and the holder holds back Ctrl+Z and the signal
// bytes by their value, so every Ctrl+letter is its C0 byte. The modes that
// change the bytes are DEC 1 (application cursor keys: arrows, Home and End as
// SS3 forms), DEC 66 (application keypad), DEC 67 (Backspace sends BS) and ANSI
// 20 (Enter sends CR LF). Alt puts ESC before a key, or is part of the
// modifier parameter of the keys that have one (CSI 1;m final, CSI n;m ~).
//
// Keys that differ between the legacy encoding and the enhanced ones, and so
// need an attended check against each agent: Shift+Enter (see
// [Config.ShiftEnter]: ESC CR by default, or LF, CSI 13;2u or backslash CR),
// Ctrl+Enter (CR here), Ctrl+Tab and Ctrl+Shift+Tab (HT and CSI Z), Ctrl+
// Backspace (BS), Ctrl+digit and Ctrl+punctuation (dropped, except the
// classic ones), Ctrl+Shift+letter (the same byte as Ctrl+letter), Alt+letter
// (ESC letter), and the lone Escape key.
//
// # Untrusted input
//
// Every frame comes from the holder, which parses hostile terminal bytes. The
// reader of [wire] refuses a frame of an unknown type or over its cap from its
// header, the payloads decode strictly, the snapshot is restored by the pane's
// own bounded decoder, notices and counters are bounded and cleaned, and a
// protocol error ends the connection with a reason in the status.
package leadattach
