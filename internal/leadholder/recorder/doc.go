// Package recorder records a lead's screen into segment files of package
// leadrecord, as the holder serves it to a console. The dev launch build's
// managed holder uses it (its record part).
//
// # The stream
//
// The caller gives an attach function: serve.Server.Record in the holder. For
// each segment the recorder makes a fresh net.Pipe, calls attach with one end
// and reads frames from the other with the wire reader (direction ToClient).
// Ending a segment is closing that connection and calling attach again, so
// each segment has its own connection and starts at that connection's first
// snapshot.
//
// The recorder drops each connection's Welcome and every frame that comes
// before its first Snapshot: a Notice that the snapshot is waiting, or a State
// and an Exit when the session ends first. Dropping them is no disk failure,
// does not turn the recording off and is no refused record; they are counted
// as early frames. A segment file is made at the first Snapshot, so a
// connection that ends before it leaves no file. The header takes the
// terminal's size from the Size frame that follows the snapshot, or 80x24
// when another frame comes first.
//
// The state is snapshot-wait from the attach until the connection's first
// snapshot record is written, and recording from then on; the connection
// after a rotation keeps recording while it waits. The hub gives the recorder
// a snapshot only at a quiet point of the lead's output, so the recorder
// bounds the wait: a connection that has written no snapshot record 30
// seconds after its attach is ended with no-snapshot, nothing of it is
// written, and the recorder tries again a minute later. After an Exit the
// session is over:
// the bound no longer applies, and the recorder waits for the connection's
// end.
//
// When the recorder falls behind, the hub drops the queued output, sends a
// Notice of reason resync and sends no output until a fresh snapshot at its
// next quiet point. The same bound applies to that wait: it starts when
// the recorder handles the notice, a second notice starts it anew, and the
// next snapshot record that is written ends it. At the bound the connection
// is ended with no-snapshot, the segment written so far stays, and the
// recorder tries again a minute later with a new segment. The state stays
// recording meanwhile and no state line is written. An Exit ends the bound,
// and after an Exit nothing starts it.
//
// # Folders
//
// The caller gives the recordings folder, the switch folder, the project key
// and the uids of root and of the holder and the gid of the desk group. The
// recorder checks every folder before each segment, without following a link:
//
//   - The recordings folder and the switch folder are folders owned by root
//     and writable by no group and no other user.
//   - The project's folder, named by the project key in the recordings
//     folder, is a folder owned by the holder, of the desk group, mode 2750.
//
// A wrong folder means "not recorded" with a state line; it never refuses a
// start. This package does not import the host layout: in the holder the
// folders are hostlayout RecordingsDir and RecordingSwitchDir.
//
// Exactly one recorder uses a project's folder at a time, and the caller must
// hold that. The recorder takes no lock of its own, and nothing here makes it
// so: a project's lead and its coordinators would share the folder, so the
// wiring of the recorders decides. A second recorder on the same folder has
// two consequences. It would see the first one's open segment as a closed one,
// so its size cap could remove it while it is written: the first recorder
// would write on into a file that no longer has a name, and that recording is
// lost. And two starts of period-start would unlink and link each other's
// period-start.tmp.
//
// # The switch
//
// Recording is off unless root switches it on for the project: a regular file
// in the switch folder named by the project key, owned by root and writable by
// no group and no other user, holding one line with a length: a whole number
// and the unit d (days) or h (hours), as "7d", from one hour to 366 days, with
// or without a newline at its end. It never holds an end date. A missing,
// malformed, wrongly owned or linked switch file means "not recorded".
//
// The recording runs while the time is before the start of the project's
// recording period plus that length. The recorder keeps the start of the
// period in the file period-start ([StartFileName]) in the project's folder:
// one line of the UTC time to the millisecond, as 2026-01-02T03:04:05.678Z,
// owned by the holder, mode 0640, never changed. The file is made before the
// first segment of the period, from the time of its first snapshot, so it is
// never later than that segment's header time. It is earlier in two cases.
// The period stays once the file is made, while the size cap, the creation of
// the segment or the write of its header or snapshot fails or hangs; the
// recorder tries again a minute later and reads the same period-start, so the
// file is earlier than the segment by the failed or hung tries before the one
// that makes it. A name collision that moves the header time on makes it
// earlier by some milliseconds. The period is therefore never longer than the
// switch grants. The size cap never removes the file, so deleting old
// segments never moves the start. When it is missing, the next segment starts
// a new period; when it is malformed, wrongly owned or a link, nothing is
// recorded.
//
// The file appears whole or not at all. The line is written to the temporary
// name period-start.tmp ([StartTempName]) in the project's folder, created
// exclusively and without following a link, mode 0640, synced and closed, and
// then hard-linked to period-start, which fails when period-start exists:
// then the existing one is read and judged as above, and never replaced. The
// temporary name is unlinked after the link. A file or a link left there, by a
// crash or otherwise and whoever owns it, is unlinked before the write; it is
// never a period-start, a segment or a failure. A folder there cannot be
// unlinked: the recording stops with start-file until the folder is removed.
// Any other failure of that unlink is a disk failure, as for every other file
// operation. An age rule that removes old files in the folder must leave
// period-start and period-start.tmp alone, or it starts a new period.
//
// The recorder reads the switch before each segment and once a minute while it
// records, so a removed switch or a used-up length ends the recording within a
// minute.
//
// # Segments and limits
//
// A segment file is named by its header time in UTC to the millisecond, as
// 20260102T030405.678Z.seg, so that the names sort as the starts; it is mode
// 0640, of the desk group by the folder's setgid bit, and created exclusively
// without following a link. A segment ends after 4 MiB or one hour. Before a
// segment is made, the oldest segments are removed until they and one more
// full segment fit in 1 GiB; the folder therefore exceeds the cap by at most
// the part of one record over the 4 MiB. Nothing is recorded while the file
// system has less free space than the larger of 5 GiB and 10 percent of its
// size. The limits are [Limits] and can be set.
//
// # Failures
//
// Recording never slows, blocks or ends the lead. The hub never waits for the
// recorder: a recorder that reads slowly is resynced or dropped by the hub as
// any slow client. Every file operation runs in one worker goroutine and the
// recorder waits for it at most [Limits].OpTimeout by the injected clock. A
// failed, full, hung or too full disk ends the segment and the connection and
// turns the recording off with one state line, and the recorder tries again
// once a minute. A connection ended for want of a snapshot (no-snapshot) is
// no disk failure and does not count in Failures. A segment file whose header or snapshot record could not be
// written is removed, but only as far as the worker gets to it: the removal
// is tried through the worker after any hung operation, but in a goroutine of
// its own, at once, when the worker's close queue is full; its error is not
// reported, and a holder that ends first leaves the file. Such a file is
// harmless because of the reader's rule that a segment's first record is a
// snapshot (package leadrecord): a segment without one plays nothing. While a
// hung operation has not returned, no other one starts, except the close and
// the removal of such a goroutine.
// [Recorder.Stop] closes the connection at once and waits at most the budget
// the caller passes.
//
// A state line ([Status]) is a code and counts only: no path and no recorded
// byte reaches it, nor any log. Its BytesPerHour is the bytes written in the
// last 60 minutes. A segment holds the raw screen of the lead and so every
// secret that the screen showed.
package recorder
