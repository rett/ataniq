// Package command is the message admission rules and the durable command
// state machine of the lead injection protocol (design sections 4.1, 4.2 and
// 4.5).
//
// A message from the daemon, the supervisor or a project lead to a lead or the
// supervisor becomes a command. This package decides whether the message may be
// admitted (who may send to whom, the shape of the header, the characters of
// the text, the size and rate caps), keeps the commands of each target in a
// first-in first-out queue, and moves each command through the states
// accepted, queued, dispatching, delivered, refused, uncertain and resolved
// (and held, for a desk send; see "Desk sends" below).
// Every move is first appended to a Journal and only then applied, so the
// journal is the truth: Restore rebuilds the machine from its records.
//
// The package is pure. It does no I/O of its own, starts no goroutine and
// reads no clock: each method that needs the time takes it as a parameter. A
// Machine is not safe for concurrent use; the daemon owns one instance and
// serialises calls to it.
//
// The package is not the fence and not the holder. It never writes to a
// terminal, never reads a screen and never imports the fence: the daemon asks
// BeginDispatch for the text to send, runs the fence, and reports the fence
// result back as plain values with RecordFence. Delivery evidence (for example
// a position in the conversation file) is likewise a value the daemon passes
// to ConfirmDelivery. Nothing here retries: a command that is uncertain stays
// uncertain, and freezes its queue, until an operator records a decision with
// Resolve. A fence result or delivery evidence that arrives after a command
// became uncertain (for example after FenceTimeout) is kept as an annotation
// that the view shows to the operator; it never ends the uncertain state.
//
// A hold. Late information can also arrive about a command that an operator
// already decided was not delivered, or is deciding: a late fence result or
// late delivery evidence for a command resolved as "not delivered, send again"
// or as "not delivered, drop", or for an uncertain command whose resend is
// half written. Then the queue of its target is held. A hold is a property of
// the queue, journaled as its own record (RecordHold: the target, the command
// the information is about, a reason code, a rendering of the call and the
// time) before the note, and it changes no command. While a queue is held
// BeginDispatch refuses it as queue-held, naming that command, whatever state
// any replacement is in (queued, dispatching, ended) and whatever a running
// fence later reports. A replacement
// that is already dispatching is not interrupted; if its fence wrote nothing it
// returns to queued and the hold keeps it there. The hold is set even when the
// note itself cannot be stored, because the note list is full or the note
// repeats an earlier one; late information for a command the queue is already
// held for does not hold it again, it advances the counter below. Only an
// operator ends a hold, with ReleaseHold.
// The operator decides about an uncertain command with Resolve, as before, and
// withdraws a queued command that must not be sent with Withdraw (allowed only
// in a held queue). No timer, Tick or Restore ends a hold, and Restore rebuilds
// holds from the journal and refuses a hold, release or withdrawal that the
// live machine could not have written. The view shows, per target, whether it
// is held, for which command, since when and why; a queue can be both frozen
// and held. After a release, the same evidence arriving again holds the queue
// again. A note equal to one the command already has is skipped, and at most
// eight notes are kept (late-notes-full after that); the hold is decided before
// both, and before the bounds on the evidence, so evidence refused as bad
// (bad-evidence) holds the queue too. The daemon passes each piece of evidence
// once.
//
// A release covers what the operator has seen. Each piece of late information
// for a command the hold is about (a second piece about a command the queue is
// held for as well, and a piece whose note is skipped, refused as
// late-notes-full or not written because the evidence was bad) is journaled as
// a hold record that advances a counter of the target, shown as
// TargetView.HeldSeq. The hold record also carries a bounded, safe rendering of
// the call (the evidence text, or what the fence wrote, its outcome and its
// readings, cut to the detail bound), and the view shows the last eight pieces
// of the hold as TargetView.HeldPieces: the counter value, the command, the
// time and the rendering of each. So a piece whose note was refused is still
// shown, and a release covers what the operator has seen when the daemon shows
// HeldPieces up to HeldSeq. The one call that writes nothing is a repeat, byte
// for byte, of the last piece of a queue that is held. The counter is never
// reset, not by a release either (the pieces end with the hold). ReleaseHold
// takes the value the operator saw and is refused as hold-changed when
// information arrived since; the release record carries that value. Restore
// rebuilds the counter and the pieces, and refuses a hold record that does not
// advance the counter by one, repeats the last piece, has no valid digest or
// no bounded, safe rendering, and a release that does not carry the current
// counter. Late information for an uncertain command with no resend pending
// is a note only and is not counted: that command freezes the queue, and its
// notes are shown with it.
//
// A decision covers the notes the operator has seen. Resolve takes
// Resolution.SeenLate, the number of late notes the operator was shown
// (len(CommandView.Late)), and refuses with notes-changed when the command has
// another number now; it applies to every decision about an uncertain command,
// and to the repeat that finishes a half-written resend. Nothing about it is
// journaled: the refusal changes nothing, and a resolution record is valid
// whatever the operator had read, so Restore needs no new field.
//
// What the hold does not do. Tick does not refuse the head of a held queue by
// the queue time limit: the head was not tried, so "not idle" would be a false
// reason, and a held queue never drains by time. One release ends the hold for
// every command it is about. A hold stops every sender's messages to that
// target, not only the sender of the commands it is about, and the queue can
// fill to its cap (admission refuses queue-full) until an operator acts.
//
// What is promised. Ataniq never sends by itself what an operator has not
// decided, and it stops the queue when late information arrives about a command
// an operator decided was not delivered (dropped or sent again), or is
// deciding (an uncertain command with its resend half written). It cannot
// recall a replacement whose fence is already running: that replacement may
// still be written, and the hold only keeps the next dispatch back. It does not
// promise to stop the queue for late information that contradicts a decision of
// delivered; see below.
//
// Ended commands (delivered, refused, resolved) stay in memory, without their
// text, so that a command id is never used twice; trimming that history is the
// daemon's concern. Their late notes stay with them for the audit, up to the
// cap of eight notes, so an ended command can keep a few kilobytes. Refusals
// at admission are journaled too and keep no command.
//
// Desk sends. A desk send is a command admitted under a control window of a
// desk principal (internal/deskcontrol, N4 2.6 and 3.3). A machine made by
// NewDesk or RestoreDesk takes them with SubmitDesk, besides the other
// commands; New and Restore keep their behaviour, and every desk call on such a
// machine returns ErrNoDesk. A desk send is from the daemon (its header renders
// from=ataniq) and carries its desk binding: the principal, the window epoch,
// the target as the directory names it (target v2), the full launch ID, the
// home session bound at admission, the turn the lead was at, and the control
// admission's ID. The target v2, the launch and the session are opaque and
// compared whole; the queue of a desk send is still its rendered Target. Its
// rate window is the principal's own, six a minute, apart from the daemon's.
//
// Form 2. Every record about a desk send, and the refusal at admission of a
// desk message, carries v 2; the record that creates a desk send carries the
// binding with the digest and size of the text, and no text. Every other
// record has no v and is written byte for byte as before, so an old journal
// replays as it is (testdata/journal-form1.jsonl). Restore refuses a journal
// with a form-2 record; RestoreDesk takes both forms and refuses a record of
// the wrong form, a desk member anywhere but on the creation of a desk send, and
// text on a form-2 record.
//
// Side texts. The text of a desk send is never in the journal and never in the
// machine's memory: it is in a TextStore (the subpackage heldtext keeps one
// file per command id, mode 0600 and synced, in one folder the caller names),
// put before the accepted record, read and checked against its digest and size
// before every dispatch, and removed after the record that ends the send is
// durable: delivered, refused, or resolved for any reason. So the text of a
// desk send that has ended is deleted. A failed removal never undoes the
// record: the id is kept and retried by every Tick (View.TextsLeft), and what
// is left after a restart is swept by RestoreDesk. A text found missing or
// changed resolves the send as text-lost, and so does a text that does not
// start with the send's header or whose body the body rule (CheckBody) of
// admission refuses, whatever its digest says; nothing is sent. The queue byte cap
// counts a desk send by its size.
//
// No resend. An uncertain desk send is decided as delivered or dropped like
// any command, but never sent again through Resolve (desk-no-resend): the
// owner sends again through a new admission. Nothing is resent by itself.
//
// The turn rule (N4 3.3, F2.4, F2.5, F2.7). The machine keeps the turn
// sequence of each target's lead in memory, never in the journal: ObserveTurn
// takes the lead's turn starts and ends, NoteOtherInput an input the daemon
// wrote that is not a dispatch of this machine, and Turn gives the state the
// composition records as the expected turn at control admission. The Enter of
// a desk send attributes the next turn start to its principal and window epoch;
// the Enter of any other command, other input and a start with nothing pending
// make it foreign; a missed end or start fails closed (it counts a turn, and a
// missed start counts a foreign one). A desk send may be dispatched while no
// foreign turn has completed since its admission, apart from the turn in
// progress at admission, so sends of one principal queued behind a busy turn
// all go out and a lead idle at admission lets no unseen turn pass. The rule
// is a correctness guard, not a boundary: the turns come from the lead's own
// hook reports through a helper that fails silent, and a missed report can let
// a stale send pass.
//
// Held sends (N4 3.3, F2). A desk send can be held on its own, with one of
// nine reasons spelled as deskcontrol's: by the end of its control window
// (window-closed, window-renewed, connection-ended, daemon-restart), within a
// window (turn-moved, session-changed, witness-stale), or neither
// (launch-changed, target-changed). A held send leaves its queue: it no longer
// counts against the queue's caps, never blocks a head, and the commands
// behind it, of every sender, go on. It keeps its binding, its reason and the
// time it was held, and is listed with its target (TargetView.HeldSends,
// without its text). This is not the queue hold above, which stays as it is
// for its own uses: a held queue still refuses BeginDispatch before any desk
// send is looked at. HoldSends is the side of deskcontrol's Sends.Hold; a
// dispatching send is never held, it finishes under its control admission.
// DropHeld (held.drop) resolves a held send as operator-drop, even one past
// its HeldTTL (it delivers nothing), HeldText (held.show) reads its text for
// its own principal only and not once it has been held HeldTTL, and a Tick
// resolves a send held HeldTTL (8 hours) as held-expired. That is a timer that
// ends a held desk send; no timer ends a queue hold. The resolved reasons operator-drop
// and operator-resend keep their meaning for late information: a late fence
// result or late evidence about a desk send so resolved is noted and holds its
// queue, as for any operator decision.
//
// The dispatch gate. Before every paste of a desk send at the head,
// BeginDispatch computes the turn rule and asks the DispatchGate once with the
// binding. A verdict that names one of the nine reasons holds the send and the
// call is refused with head-held (the daemon calls again for the next head); a
// contradictory verdict writes nothing (bad-verdict); on a pass the text is
// read and checked, and only then is the dispatching record written. A head
// that is not a desk send never meets the gate. Lock order: the daemon
// serialises every Machine call under one lock, and BeginDispatch calls the
// gate, which takes deskcontrol's control mutex, inside it; deskcontrol calls
// Sends.Hold only after it released its mutex, and the composition calls
// HoldSends under the machine lock, never from inside GateDispatch. So a close
// comes either before the gate (the send is held) or after it (the dispatch
// that passed finishes under its control admission), and never deadlocks.
//
// Release (held.release, N4 2.6). Only the owner releases a held send, with
// ReleaseHeld, after the console showed its text again (the release names
// the text's digest) and under the current control window: a later window
// epoch for a send held by a window end, the same window or a later one for a
// send held within a window, another launch of the same target for
// launch-changed, another target of the same lead (same authority, project and
// role of target v2, another generation or binding) for target-changed, and the
// held target and launch for every other reason, so the replacement is queued,
// gated and delivered for the lead the held send was for; and the binding's
// expected turn must be the lead's turn now. A send held HeldTTL or more is
// not released, and its text is not shown (HeldText), even before a Tick
// resolves it as held-expired. A release is one record (held-release): the held send is resolved as operator-resend and a
// new command, with a new id, the held body under a new header and the new
// binding, is queued at the tail of its target's queue with "of" naming the
// held send. It spends no rate and meets the queue caps. Restore checks a
// release by the same rules, except the text shown and the turn.
//
// RestoreDesk replays as Restore does and makes the same completions. Then it
// holds every queued desk send as daemon-restart (the epochs of an earlier
// process are never asked about, and no turn from before is known), resolves
// every held desk send whose text is missing or changed as text-lost, and
// removes every stored text that no live desk send needs. Sends held before
// keep their reason and the time they were held.
//
// This package is provisional and unqualified: it is built from recorded
// sessions of one version per runtime and has no live qualification yet.
//
// Left to the daemon. These are known and not handled here:
//
//   - Before dispatching a resend, the daemon looks in the conversation file
//     for the ids of the whole resend chain (the command that was sent again,
//     and the commands that replaced it in turn) and does not dispatch when
//     one is found. The machine holds a queue only for evidence it is told
//     about; evidence the daemon has not read yet is not known to it.
//   - The daemon matches late evidence only by the header id of a user turn in
//     the conversation file. A resend carries the same body as its original
//     under a new header, so matching by body, or anywhere in the file, would
//     take the delivery of the resend for late evidence of the original and
//     hold the queue after every resend; and a lead can print a line that looks
//     like a header for a dropped id in its own output, which is not a user turn.
//   - The daemon passes each piece of late information once. Alternating
//     repeats (A, B, A, B) each advance the counter and so keep a release from
//     going through, because only a repeat of the last piece is suppressed. It
//     shows the operator HeldPieces and the late notes of the commands the hold
//     is about (Machine.Command, also for a command that has ended), and passes
//     back HeldSeq to ReleaseHold and the number of notes it showed to Resolve
//     (Resolution.SeenLate).
//   - Open: SeenLate counts stored notes only. For an uncertain command with
//     no resend pending, a piece refused as late-notes-full or bad-evidence is
//     stored nowhere, so a decision can cover it unseen; the daemon logs and
//     shows it itself. Storing such a piece as a hold record (as is done for a
//     decided command) would close it.
//   - The daemon repeats a late call (RecordFence or ConfirmDelivery for a
//     decided command) that returned a journal error. The hold is written
//     before the note: if the hold failed nothing changed, and if the note
//     failed the hold stands and the repeat writes the note only.
//   - Refused submissions are journaled without a bound: a sender that submits
//     refused messages in a loop writes a record for each, so the daemon must
//     rate-limit requests before Submit.
//   - Ended commands (delivered, refused, resolved) are kept in memory for the
//     life of the Machine and Restore replays the whole journal; there is no
//     compaction.
//   - A late result that contradicts an operator's decision of delivered, for
//     example a fence result "nothing written" for a command resolved as
//     operator-delivered, is refused as wrong-state and not journaled today. The
//     message may never have reached the lead, and the audit loses the result.
//     Whether it should be kept as a note and also hold the queue is an open
//     question for the owner.
//   - The turn source: the daemon feeds ObserveTurn from the hook port's
//     observation stream (g08-hookport-wire) and calls NoteOtherInput for an
//     interrupt it writes. Until then a desk send's turn rule sees no turn.
//   - The folder of the side texts of desk sends comes from internal/hostlayout;
//     the store (heldtext) takes it as an argument and names no path.
//   - The adapter from deskcontrol's dispatch gate to DispatchGate is a copy of
//     the fields at the composition root: internal/leaddaemon may not import
//     internal/inject (tests/pack_boundary_test.go), and this package imports
//     only the standard library.
//   - Whether the queue time limit should also end a command whose lead stays
//     blocked is an open question for the owner. Today it does: a head that
//     waits longer than QueueTimeLimit is refused as not idle, with the last
//     reason "blocked" in its detail.
//
// A message is data. Its text is a header line, a newline and the body; the
// header names the sender, which is never the owner (the owner speaks as the
// writer). The rules that keep a body from forging a header are written on
// CheckBody.
//
// Known limit. The check that keeps a body from carrying the header marker
// folds the body to ASCII letters and digits. It folds invisible fillers,
// fullwidth forms, and the mathematical alphanumerics of U+1D400 to U+1D6A3 and
// the mathematical digits (see CheckBody). It does not fold any other rune that
// merely looks like a Latin letter: letters of other scripts (Cyrillic, Greek),
// Latin letters that are not ASCII (the dotless i, IPA letters such as U+0251
// and U+0261, precomposed letters with a mark, so that the same visible letter
// written composed is admitted and written with a combining mark is refused),
// modifier letters, small capitals, the letters of the script, fraktur and
// double-struck alphabets that Unicode places in Letterlike Symbols (U+210A,
// U+2110 to U+2133, U+2139) and not in the mathematical block, and enclosed
// letters (circled, parenthesized), which are not letters and are dropped. A
// body that spells the marker with such runes is admitted, so a body can still
// show a line that looks like a header to a human or a model. Closing that
// needs a design decision, for example a fixed prefix on every body line so
// that only the header line has none. That is an open question for the owner.
package command
