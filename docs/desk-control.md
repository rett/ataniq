# The desk binary

`ataniq-desk` is the one program of the desk account on the AI host: its login
shell and forced command. Its provisional managed view lists the leads visible
to the authenticated desk and shows which controls the daemon can serve. The fixed header shows the
connection's tier and control window. The seat comparison code and action
confirmations have reserved rows outside the lead pane.
If the selected row disappears, also while a window request waits for the seat,
the header shows `window status unavailable`, the comparison code is not shown,
and the desk can still close its window through the directory, on every later
refresh too, even when other leads stay listed: the desk keeps the vanished
selection while it holds a request or window of its own. A request the desk has
read as ended, because a status read of its lead showed it neither pending nor
open (the seat denied it, or it ran out), is not held any more: the close is
then not offered for it, and the desk selects the only remaining row as
usual; while that status cannot be read the request is kept. A status the
desk cannot read does not end the session: the daemon can refuse the read (the
row can leave between the directory read and the status read), or stop offering
`window.status` on the row. If neither seat status nor a verified
[root Stop](#root-emergency-stop) is available, the desk stays
connected, the header shows `window status unavailable`, no comparison code and
no window controls are offered, `c` stays offered for the request it holds,
and the next refresh reads the status again when the daemon offers it. If the
connection drops during the read, the desk reconnects as a viewer with the
request, card and confirmation forgotten, as for any dropped parent (see "What
the broker does"). An answer that is not a status, or a refusal other than the
`forbidden` one, ends the session. So does such a failure in the reads the desk
makes after you confirm an action and before it sends it, the status read
included: the session ends before the action is sent, and the desk draws no
further screen, so the card of a request it can no longer confirm is not shown
again. While a pass of reads has not succeeded the desk treats the window
status as unreadable. When the row returns, also as the only row,
the desk selects that lead again and reads its window status, and while it
holds a request it cannot read and the directory shows no replacement launch
for that target, `c` stays offered even after the card
expires. So it does while the daemon still reports the request pending after
the card ran out: the desk keeps the request, offers `c` and no second window
request until a status read shows the request ended. With a readable row and
an unresolved request, the header says `request pending or unknown` after the
card expires. Before the desk has observed the window open, a read on the
requested launch can settle its absence. On a replacement launch the unopened
request stays pinned and withdrawable until its elapsed deadline. Before then,
its code returns if the original row again confirms it. If
the window rebinds, the desk remembers the new launch. A different opening
on the same row retires the superseded request.

The desk derives what it shows and offers from its whole state in one place:
the header, whether the comparison code is shown, which of `v`, `w`, `s`, `x`,
`b`, `c` and `L` are offered, and whether `j` and `k` move the selection. Without
either kind of status, the desk offers only what cannot open or start
anything, as far as the daemon offers it: `v`, `b` (with a recorded launch and
a known coordinator count), `c` (for a request or window it holds) and `L`.
The [receipt keys](#recovering-a-lost-reply) work independently of row status.
No window request, start request, start or stop is offered then, and no code is
shown. `c` is offered exactly while the desk holds a seat request or seat window. `j`
and `k` do not move the selection while the desk holds a card, or a request
that its window has not opened (also after the card ran out, and on whichever
lead is selected; once the window opened, a status the desk cannot read no
longer pins it), or while the status shows a card pending, so a second
request cannot withdraw the one the seat has not decided; `c` ends the request
and frees the selection. The footer shows `j/k select` when the keys can move
the selection. While the daemon shows a start card pending, also
after the desk's own card for it ran out, `s` offers no second start request.
A start card that waits for the seat survives the absence of its row, unseen:
when the row returns with the same window and launch, the desk checks the card
against that lead's status, shows its code again and still offers no second
start request. A window or launch that changed, a card that ran out, or an
approved card it no longer shows is forgotten.

Only the daemon from `make devlaunch-build` serves the managed desk, on the
scratch machine with its dev waiver and inherited sockets. The release daemon
refuses a valid `run --managed CONFIG` with `managed-not-ready` before reading
the configuration. The desk binary itself needs no build tag.

On this branch you can browse the directory and request a control window for a lead
with a recorded launch or one awaiting its first launch. You can stop a recorded
launch under that window. The dev launch build can show read-only output from
a holder this daemon has released. Only that build raises a seat start card.
After approval and desk confirmation, a passing dev preflight allows the
home bind. A successful bind can start the holder and the trial lead.

On Linux, `make desk-build` runs doctor and builds the static Linux/amd64
binary `build/desk/ataniq-desk`. Building starts nothing. `make doctor` lists
the binary among what it checks. The renderer's seccomp program is for the
x86-64 syscall table, so the binary refuses to run a renderer on any other
architecture.

## Two parts, one binary

The **broker** (no argument) holds the parent connection and its child view
streams on the daemon's desk socket, reads the keyboard and draws the screen. A **renderer** (the argument
`render`, given only by the broker to a copy of itself) turns the output of one
lead into a grid of cells. Lead output is hostile text, so the broker never
parses it: it hands the bytes to the lead's own renderer, one process per viewed
lead, and accepts only a grid back. A snapshot of the lead's screen is hostile
too, so only the renderer decodes it. A recording that the desk plays is lead
output too, and has a renderer of its own.

### What the broker does

1. Makes itself non-dumpable, first.
2. Clears its environment and keeps a `TERM` from a short list (any other value
   becomes `xterm-256color`). Its arguments and `SSH_ORIGINAL_COMMAND` are never
   read.
3. Requires terminals on both stdin and stdout.
4. Reads `/etc/ataniq/desk.conf`: lines `socket=ABSOLUTE_PATH` and `uid=NUMBER`,
   each once, `#` comments allowed. The file must be a regular file, opened
   without following a link, owned by root and writable by no one else. An
   optional line `recordings=ABSOLUTE_PATH`, at most once, names the folder
   of the holders' recordings, so that the selection row can say whether the
   selected lead is being recorded (see
   [using the managed view](#using-the-managed-view)). The path must be
   absolute and clean (no empty, `.` or `..` element and no trailing slash).
   A second optional line `playback=on`, at most once, lets `p` play that
   recording (see [playing a recording](#playing-a-recording)). `on` is its
   only value, and it needs the `recordings` line, before or after it. Without
   it playback is off, and the selection row shows the recording state all the
   same.
   Any other key, or a key given twice, stops the desk before it connects.
   Without the `recordings` line the desk reads no recording and every screen
   is as before. The AI-host desk kit's check judges both lines by the
   same rules as the desk.
5. Connects to the socket and reads the socket's own credentials from the kernel
   through `internal/peercred`. The socket must be root's: the system manager
   makes it and the daemon only inherits it, so the kernel names root, not the
   daemon. The daemon proves itself by its first frame, a fixed greeting line
   sent with its credentials (SCM_CREDENTIALS), which the kernel checks. The
   broker sends nothing until that greeting has come, with exactly those bytes,
   from the user `desk.conf` names. A socket that is not root's, a greeting
   without credentials, from another user, or after any other byte, or no
   greeting within five seconds, ends the run with nothing sent.
6. Runs the screen until the terminal hangs up or fails (SIGHUP, a read error),
   or it is told to end (SIGTERM, a lone `q`, Ctrl-C or Ctrl-D). If an open
   parent stream drops, the broker closes the pane and reconnects to the
   configured socket as a viewer. Every dial repeats both credential checks.
   If the daemon still holds the old parent, the broker retries the refused
   open with increasing delays of up to two seconds. A fourth refused open
   ends the session. A failed credential check ends it immediately.
   A new parent starts with an empty selection of controls, cards and
   confirmations. The broker keeps unresolved commands for receipt lookup
   in this login. It never replays them.

It starts no process but its own renderers (from `/proc/self/exe`, with an empty
environment) and imports no approval, owner-channel or scratch-writer package;
`tests/desk_binary_test.go` checks the whole import closure and that no file in
it has a build tag.

### What a renderer does

It is started with exactly three pipes: lead bytes in, grid out, log out
(stderr). It refuses to run with any other descriptor open, so the binary turns
off the Go runtime's cgroup-aware default for GOMAXPROCS
(`//go:debug containermaxprocs=0`): with it on, a runtime in a cgroup that
exposes the CPU-limit files would keep one open as descriptor 3 and every view
would fail. A `GODEBUG` setting in the environment overrides that line; the
broker starts the renderer with none. Before it reads a
byte it makes itself non-dumpable, applies Landlock (every file right the kernel
knows, none granted) and installs a seccomp allow list. If any of those cannot
be done it exits with code 3 and the selection row shows
`view unavailable: confinement missing`. There is no fallback to seccomp
alone. A compromised renderer can lie about its own lead's picture or die.
It has no socket, no file, no exec and no signal.

The grid (`internal/terminalconsole/deskgrid`) is rows of cells: one printable
rune, two colours and a set of attributes. It has no width and no escape
sequence. The broker checks every rune (no control, format, separator,
private-use or unassigned character), measures it with its own width table and
moves the cursor explicitly before every row; the fixed header and footer are
drawn last. The renderer's terminal takes the size of the snapshot, not of the
pane, and the broker clips the picture to its own pane at each repaint. Text
the daemon sends that a lead may have written passes through one printable-text
filter before it is drawn.

A lead's renderer that failed is restarted at most three times in ten minutes.
After that the desk shows `view failed: too many restarts` when you press `v`,
until the oldest failed start is ten minutes old. It asks the daemon for nothing
then, so no view token and no connection to the holder is used. On a screen
narrower than 30 columns the end of the text is cut.

What counts is a renderer that failed, stalled or could not be confined, also one
that died before it took its first size. A view that you detach, that got no
screen in time or that lost its connection does not count. Nor does a renderer
whose process could not be started at all: the desk shows `View unavailable`, and
you can try again at once. A renderer's log is kept to 4 KiB and never drawn.

## Using the managed view

Select a directory row with `j` or `k`. The footer lists actions for that
row. Check the broker's launch details just above the notes and confirmation
rows. Compare both the launch epoch and the full 32-digit hexadecimal intent.
The epoch in the top header belongs to the control window. The shorter
intent in a confirmation can match more than one launch.

Press `v` to view a recorded launch. Press `v` again to detach. Check the
details before reopening the view with `v`. Neither detaching nor reopening
stops or starts the lead. The details always describe the selected directory
record. If a refresh shows a different target, epoch or intent, the broker
closes the old pane. If the row disappears, its details disappear too.
Losing the view stream or its parent also clears the pane. Reconnecting
restores the directory. Press `v` to open a fresh stream after checking the
selection again.
`No launch recorded` means a fresh row has no launch. A stale row shows the
last recorded launch or `Stale launch unknown`.
A project that root removed with the remove kit shows `Removed project`. Such
rows come last in the selection. Every key works on them as on any row, and the
row stays because the project's registration at the home is kept.

The desk's own rows are told apart by weight, by a rule and by reverse video.
None of them has a colour, so a terminal without colours shows all of it. From the
top:

1. The status of the connection and of the control window, in bold.
2. The selected lead, plain.
3. A rule, or the code to compare with the phone. That row is bold and reversed
   over its whole width, and no other row is both. While the code waits, only a
   confirmation that you open is reversed too.
4. The lead's pane. A lead draws only there.
5. The launch details. Their first row stands in a rule and ends the pane.
6. The last result, in bold, or a plain hint. The row can be empty.
7. An open confirmation, reversed. Otherwise the row is empty or holds a second
   result.
8. The keys, plain.

The keys stand in four groups with a `│` between them: look (`r`, `n`, `j/k`, `v`,
`p`), lead (`s`, `x`, `m`, `b`, `i`), window (`w`, `c`) and desk (`q`, `L`). The
footer names only keys that the desk offers now. Where they do not all fit, it
drops whole keys and keeps the others in their groups. It keeps them in this
order: `r`, `n`, `j/k`, `q`, `v`, `c`, `L`, `x`, `b`, `w`, `s`, `m`, `i`, `p`. So `p`
goes first, and the keys that only take power away (`q`, `c`, `L`, `x`, `b`) stay
longer than those that ask for something or act on a lead's work. A key that the
footer has no room for works all the same.

```text
v view │ s request start  x stop  m message  b brake-stop │ c close window │ q quit  L lock desk
```

The rules stand on rows that the desk keeps anyway, so the pane has the size it
would have without them.

The selection row ends with the lead's instance, the name of its home. Where a
long hexadecimal instance does not fit, the row shows its first eight digits and
`…`, and row 6 shows the whole of it after `Instance`. While that row holds
something else, or the terminal has no room for the whole, the selection row shows
as many digits as fit.

The selection row shows `waiting for screen`, `live output` or a view error
before the lead role. See [the screen of a view](#the-screen-of-a-view).
The `stale` warning stays first even when the role is long.

With the `recordings` line of `desk.conf`, the selection row also shows the
selected lead's recording state after the view status and before the row's
number. It is one of four texts:

- `recording`: the newest segment of this launch was last written at most
  two minutes ago. The holder writes a check at least once a minute, also
  for a quiet lead.
- `last screen recorded TIME`: a segment of this launch exists and its last
  write is older. TIME is that write in UTC, as `2026-01-02T03:04:05Z`. The
  desk cannot read the switch or the holder's state, so it never says that
  a recording stopped.
- `not recorded`: the project's folder holds no segment of this launch, or
  a newer segment of another launch, or there is no folder for the project.
  A row without a launch, or with a launch that is not valid, is not
  recorded too, and the desk reads nothing for it.
- `recording state unknown`: the recordings folder is missing, or it or the
  project's folder is wrongly owned, of the wrong mode, a link or
  unreadable, the project's folder holds more than 4096 entries, a segment
  cannot be opened, more segment names remain after the eight newest gave
  no segment, the project's name is not a valid project key, or the listing
  takes longer than a second. While a
  listing is late, no other starts, and any lead you select shows this text
  until it answers.

The launch comes from each segment's header, never from its name alone. A
damaged header, a cut-off one, one of another format version, a link and
anything but a regular file count as no segment. A segment whose header was
written and whose snapshot was not counts as one. For this state the desk reads
the folders without following a link and only the headers of the newest
segments, writes nothing there and never shows a path or a name from them.
The listing runs off the screen and off the keyboard, once per refresh and
at most one at a time. Until its answer for the selected lead and launch
has come, after the start of the session and after `j` or `k`, the row
shows no recording text. The compose and confirmation screens replace the
row as before, and so does a recording that you [play](#playing-a-recording).
A refused open
or a view that failed leaves the command receipt and its ID in place. Opening
the view successfully or changing the selected lead or launch clears the
view error.

Upgrade the desk and daemon together. On the selected lead target, the
desk sends `view.open` with exactly `{"v":2,"launch":"launch/EPOCH/INTENT"}`.
The epoch is positive decimal without leading zeroes. The intent is all
32 lowercase hexadecimal digits. Missing, duplicate or extra fields and
version 1 requests are refused. There is no fallback to an unbound view.
The reply remains `{"v":1,"token":T}`.

The daemon checks the exact launch against the principal's directory when
issuing the single-use token on the live control connection. On redemption
it resolves the current holder and compares the epoch and full intent again
before making a viewer ticket or dialing the holder. A missing or changed
launch at that point consumes the token and ends the stream with `no-launch`
without sending holder output. The broker reports `View unavailable`.

`Provider unverified` applies even when a lead's name or the dev registration
suggests a provider. The broker checks the viewer role, lead and epoch in
the holder's greeting. The greeting supplies no intent, and its runtime
fields do not verify the provider. Treat text in the pane as lead output only.

On a narrow terminal the details can span several rows. Enlarge the
terminal if the epoch or intent is missing. The broker shows each value
in full or omits it from these details. The seat code, receipts,
confirmation and key hints keep their rows. On a short screen a wrapped
receipt can leave no space for the pane or launch details.

Once the daemon in the dev launch build has released the
lead's start, it relays a read-only view of the holder's screen. Before release,
after a stop, or after a daemon restart that stopped the lead, the view ends
`no-launch` and the broker reports `View unavailable`. A restart stops every
managed lead but those that
[run on over a planned one](#after-a-managed-restart). A release build reports
`View unavailable` for every view. Directory browsing and stop confirmations do
not depend on the pane.

### The screen of a view

When you open a view, the holder sends a snapshot of the lead's screen as it is
now. The renderer restores the text, the cursor and the rest of the terminal's
state from it, and later output goes on from there. A quiet lead needs no key
press and no redraw.

When the lead's output has stopped inside a control sequence, for example
because the lead hangs, the desk shows the screen as it stands after about five
seconds. The row says `live output` at first, and after 30 seconds
`live output   no update for 30s or more`. The view goes on by itself when the
output does.

The selection row shows `waiting for screen` until the first snapshot is drawn,
and then `live output`. If a view falls behind, the holder drops output and
sends a new snapshot. The desk clears the pane at once and shows
`waiting for screen` again until the new one is drawn.

After 30 seconds without a frame from the holder the row says
`live output   no update for 30s or more`. The view stays open, and the row goes
back to `live output` at the next frame. Any frame counts. A healthy holder sends
a check about every five seconds, also when its lead is quiet, at the next quiet
point of the terminal. So a quiet lead does not cause this text. It normally
means that the holder, the daemon's relay or the connection has stalled. If it
stays, detach and open the view again. It can also mean that the lead's output
has stopped inside a control sequence. Then opening the view again gives the
same picture.

Only the holder changes the size of the lead's terminal. The size of your window
only changes how much of it the pane shows. A screen that is too wide is cut at
the right. If it is too tall, the pane ends at the last row with content, and
the selection row says how many rows are missing, as in `12 rows hidden above`.

A snapshot has 30 seconds to arrive, counted from the start of the view or from
the notice that a new one follows. Other frames that arrive meanwhile do not
extend that. In a live view, a frame that has started has 30 seconds to finish.
Between frames there is no limit, so the view of a quiet lead stays open. The
renderer has five seconds for each picture it owes and 15 seconds for its first.

The desk may read nothing from the daemon while its renderer starts. So the
daemon waits up to 20 seconds for the desk to take a line of the view before it
drops the view. The limit is for each line, and a large snapshot has many. The
end line of a view and every reply on the control connection have five seconds.
The holder has its own limits: it disconnects a viewer that takes nothing for 30
seconds, or whose queue of 1 MiB overflows twice within ten seconds. A view that
starts slowly can therefore still be lost if the lead writes much meanwhile.

The broker takes a snapshot only when one is due, and never one from an earlier
position in the output. It takes output, size changes and the holder's checks
only once it has the snapshot, and output and checks only at the exact position.
It does not compare the digest in a check, because it does not have the holder's
full terminal state.

When a view cannot go on, the desk closes it, clears the pane and shows why:

| Selection row | What happened |
| --- | --- |
| `lead ended` | The holder reported that the lead has ended. The desk cannot tell whether the lead exited by itself or was stopped. |
| `screen not received` | A snapshot, or the rest of a frame that had started, did not arrive in time. |
| `view ended by the holder` | The holder closed the view without reporting that the lead had ended. A holder that was stopped before its lead had ended does this, and so does one that was killed or crashed. A desk that read nothing for more than about 2 seconds, or half a second when the lead ends, can show this too, although it was too slow or the lead has ended. |
| `view connection lost` | The connection dropped, the daemon or the holder broke the view protocol, or the desk read too slowly or not at all. In the last case either the daemon dropped the desk, or the holder did and the desk still received its notice. |
| `view failed` | The renderer failed or stalled, or could not restore a snapshot. |
| `view failed: too many restarts` | The desk did not open the view, because the lead's renderer failed too often in the last ten minutes. See [what a renderer does](#what-a-renderer-does). |
| `view unavailable: confinement missing` | The renderer could not be confined. |

These texts are fixed. The desk never shows a text that the daemon or the holder
sent as the reason, and it does not read what the holder's report of the end
contains. It gives no reason after you detach, or when the daemon says that it is
closing the view.

An ordinary stop ends the lead first and its holder second, and a managed holder
reports the end of its lead before it closes. So an ordinary stop of a viewed
lead shows `lead ended`, as when the lead exits by itself. The holder waits less
than a second, in all, to write its final record and for a desk to take the
report. The desk shows `view ended by the holder` if the final record takes
longer than that, if the desk has not taken the output still on its way within
half a second, or if the stop signal comes before the holder has read the end
of the lead's terminal.

`view ended by the holder` shows when the daemon says that the holder closed the
view, no report came, and the holder had not said that it dropped the desk. The
desk cannot tell why there was no report, and says only what it knows. If the
holder did say that it dropped the desk, because it read too slowly or not at
all, the view shows `view connection lost`. Any other end from the daemon shows
`view connection lost` too.

A desk that reads nothing can miss what the holder says. The holder waits about
2 seconds for a desk that it drops because it read too slowly (its queue
overflowed) to take the notice with the reason. A desk that has taken nothing
for 30 seconds is dropped with about a tenth of a second to take anything. The
holder waits half a second for a desk to take its last output and the report
that the lead has ended. Then it closes the connection. The daemon sees only that the holder
closed it, so the desk shows `view ended by the holder`, although it was too slow
or the lead has ended.

The text stays on the selection row until you press `v` to open the view
again, select another lead, or the lead starts a new launch.

### Playing a recording

Playback is off until `desk.conf` holds `playback=on` beside its `recordings`
line. The `recordings` line alone gives only the recording state on the selection
row. The desk reads the file once, when it starts. Opening a recording needs no
phone card and leaves no trace in any journal, so with playback on anyone at the
desk can play what the folder still holds of a lead's screens.

With playback on, press `p` to play the recording of the
selected lead. The footer shows `p recording` after the hint of `v`. A narrow
terminal drops this hint first, and `p` works all the same. An open view
is closed first and does not open again by itself. The recording starts at the
newest segment that the desk can read, whatever launch the row shows.

The desk offers `p` only when all of this holds:

- playback is on. While it is off there is no hint, and `p` does nothing and
  leaves no note;
- the row names a lead and a valid project key;
- the desk has read the row's window status, and the desk is not locked. A
  locked desk never offers `p`, and neither does a row whose status is missing or
  refused;
- nothing waits for the owner: no seat code, no start card, no window request
  that is not open yet and no other decision;
- no command waits for its receipt, and no confirmation and no compose screen is
  open.

A recorded screen can look like a live one, so it has a frame of its own. Two
reversed bars, the first row and the row above the footer, start with
`RECORDING   not live` at every size that the desk can draw, from 8 rows by 24
columns. A smaller terminal shows only `terminal too small`. A live view never
shows these bars. The recorded screen has only the rows between the third row and
the launch bar. The frame shows nothing of the row's launch, notes, receipts or
codes.

```text
 RECORDING   not live   2026-01-02T03:04:05Z   x1
playing   entry 7/9   launch 2/3   4 rows hidden above   tools/lead
another launch starts here   2026-01-02T03:00:00Z

Recording of launch epoch 12   intent 0123456789abcdef0123456789abcdef
 RECORDING   not live   no key here reaches a lead
p close   space pause   [ ] minute   { } entry   ( ) launch   + - speed   q quit
```

While a recording is shown, no key reaches a lead. The desk holds back every key
twice: in the part that reads the keyboard, and again in the part that talks to
the daemon. To act on the lead, press `p` to close the recording and then the keys
of the row.

| Key | Action |
| --- | --- |
| `p` | Close the recording. |
| space | Pause, or go on. |
| `[` `]` | Go a minute back or forward in recorded time, inside the segment. At the end of an entry `]` goes to the next one. |
| `{` `}` | Go to the entry before or after this one. |
| `(` `)` | `(` goes to the first segment of this launch, or from there to that of the launch before. `)` goes to the first segment of the next launch. |
| `+` `-` | Double or halve the speed, from `x1` to `x8`. |
| `q` | Leave the desk, as Ctrl-C and Ctrl-D do. |

A key that has nowhere to go does nothing. When several segment or launch keys
come quickly, the desk opens only the last segment they lead to. On a narrow
terminal the footer leaves out keys, but `p close` and `q quit` stay. The notes
`Key waits.` and `Key missed. Press again.` (see
[asking for control](#asking-for-control)) stand before the keys, or alone when
there is no room for both. While a `p` waits, the recording's other keys still act
and the `p` goes on waiting.

The first bar also shows a time and the speed, or `paused`. The time is that of
the last record given to the renderer, in UTC. Before the first record of an
entry it is the entry's start, and before an entry is loaded there is none. The
speed is the most, not the exact speed: reading and drawing take time too, so a
recording can play slower than the bar says. Idle time is shortened: no wait for
the next record is longer than a second.

The second row starts with the state:

| State | Meaning |
| --- | --- |
| `reading the recordings folder (N files)` | The desk reads the header of every segment in the project's folder, and has dealt with N. |
| `playing` | The recording plays. |
| `paused` | You paused it, or it is at its end. A key that goes from the end to another place plays on there, unless you had paused it. |
| `moving` | The desk goes to the place that `[` or `]` asked for. The pane is empty until it is there. |
| `quiet for H:MM:SS (shortened)` | Nothing was recorded for that time, and the desk waits a second for it. |
| `disk slow: nothing read for Ns` | One operation on the folder or on a file has run for N seconds, at least two. |
| `recording view failed` | The recording's renderer failed or could not be started. |
| `recording view failed: too many restarts` | It failed too often in the last ten minutes. |
| `no recording of this lead in the folder` | The project has no folder, or the desk found no segment of this lead in it. |
| `recordings folder holds too many entries` | The project's folder holds more than 65536 entries. |
| `recording state unknown` | The recordings folder is missing, or it or the project's folder is wrongly owned, of the wrong mode, a link or unreadable. |

Then come the parts that apply, as many as fit:

- `entry I/N`: the number of the entry, and how many there are. An entry is a
  segment of this lead, or a file with a segment's name that the desk cannot read
  or that has another format. The desk steps through those files too, so that you
  see where something is missing.
- `launch A/B`: the same for the launches.
- `N rows hidden above`, or `1 row hidden above`: the recorded screen is taller
  than the pane, which ends at the last row with content.
- `N of other leads`, `N unreadable` and `N other format`: how many segments in the
  project's folder are of another lead, cannot be read, or have another version of
  the format.
- the lead's role.

The third row says what is missing or special at a place of the recording, with
the recorded time of that place:

| Line | Meaning |
| --- | --- |
| `first segment listed` | No entry is before this one. Older segments can have been removed. |
| `another launch starts here` | The segment before is of another launch. |
| `nothing recorded for about H:MM:SS before this segment` | The time from the last write of the segment before to the start of this one. |
| `times overlap with the segment before` | This segment starts before the last write of the one before it. |
| `the entry before this one could not be read` | The desk does not know what is missing before this segment. |
| `segment could not be read` | The file cannot be opened or read, has no valid header, or is not the one that was listed. |
| `segment of another format version: not shown` | Another version of the recorder wrote it. |
| `resync: output is missing here` | The recorder fell behind and output was dropped. The recording goes on from a new snapshot. |
| `no record for H:MM:SS here` | More than two minutes without a record. A healthy holder writes a check once a minute. |
| `last record cut off` | The segment ends inside a record. |
| `segment damaged here: the rest is not shown` | A record is not valid. |
| `segment breaks the stream's rules here: the rest is not shown` | A record does not follow from the one before it. |
| `segment over the size limit: the rest is not shown` | The desk reads at most 64 MiB of a segment. |
| `the holder reported the lead's end here` | The lead ended. |
| `nothing to show in this segment` | The segment has no snapshot that a screen could start from. |
| `end of recording as listed at TIME` | The last entry is over. TIME is when the desk read the folder. |

Between two segments of a quiet lead, up to about a minute with nothing recorded is
normal: the last thing recorded in a quiet segment is the holder's check, which
comes once a minute. After a line that ends an entry the desk goes on to the next
entry after two seconds, unless the recording is paused. During those two seconds
space, `+` and `-` go on to the next entry at once, and so does `[` on an entry
that is no readable segment.

The launch bar names the launch of the segment shown, as
`Recording of launch epoch E   intent I`. It can be another launch than the row's.
On a narrow terminal the bar leaves out the intent, then it shows `Launch epoch E`
or `Enlarge for launch`. It never shows a part of an epoch or an intent.

The list of segments is read once, when the recording is opened. To see newer
segments, press `p` twice: once to close the recording and once to open it again.
If the desk still waits for the disk then, it shows
`The last recording is still closing. Try again later.` The only other note
that `p` can leave is `Recording unavailable.`: the desk refuses to open a recording while playback is
off, even if a fault made it offer `p`. Every other failure is shown as a state
inside the recording's frame.

The desk closes a recording by itself when a refresh shows that the row is gone or
that `p` would no longer be offered. The note is then
`Recording closed: the desk's state changed.` That happens when the desk is locked,
when something waits for the owner, and when the desk can no longer read the row's
status, for example while another connection holds the window. As long as that
lasts, `p` is not offered. A lost connection and the end of the session close a
recording too. A new launch of the same lead does not. Nor does a change of the
window's size: it only changes how much of the recorded screen is shown.

After `recording view failed`, a segment or launch key that has somewhere to go
starts a new renderer. Otherwise, as with one entry in the list, press `p` twice to
close the recording and open it again. A recording has a renderer of its own,
confined like that of a view. Its failures are counted apart from the live view's,
by the [same rule](#what-a-renderer-does). So after
`recording view failed: too many restarts` neither way helps until the oldest
failed start is ten minutes old.

A recorded screen can be false or incomplete. The lead controls what its own
screen shows, and the oldest segments are removed first when the size limit of the
recordings is reached.

The desk reads recordings through its own group and writes nothing. The checks of
the folders are those of the recording status: no link is followed, and the owner
and mode of both folders must be right. To play, the desk reads the header of every
segment in the project's folder and the whole of the segment shown, for as long as
the disk takes. The limits of the recording status stay as they are.

An agent never opens, copies or plays a recording of a lead's screen, except a
capture the owner exported from a disposable project. Only the owner names a
project disposable, singly or as a class.

### Asking for control

Press `w` to request stop and start for the selected target at its current launch,
including a fresh row awaiting its first launch. Compare the code in the fixed row with the code on the phone before
approving there. After raising either kind of card, the desk reads status again.
It shows the code only when the selected target and launch report the same
pending card ID and code within the card's lifetime.

The daemon reports the opening ID and epoch only on the exact launch the window holds.
The directory can advance before the window rebinds. During that interval
the desk keeps the close action and withholds window controls. If the desk
has yet to observe the opening and the row now shows a different launch, it
releases the selection when the original request or shorter confirmed card
lifetime has elapsed. The daemon includes the remaining duration in the
request and status replies. The desk measures it from receipt on its monotonic
clock and keeps the earliest deadline it observes, even if the wall clock
steps while a reply is in flight.
An observed opening follows its own window deadline. The desk shows
the open header and offers window controls only on the requested target and
launch, while the opening has a future deadline. When the deadline arrives,
`s` and `x` cease to act, even between status reads. A lock also withholds
`w`, both uses of `s`, and `x`. The view-tier brake keeps its own rules.
Status names the latest live start grant for the exact window and row in
`approved_card_id` and `grant_expires_at`. The desk retains a settled card only
when that ID matches its own. Start confirmation also needs the current
capability and a live grant deadline. An approved card pins selection until it
is used or forgotten.

| Key | Action |
| --- | --- |
| `x` | Review a seat or root window stop for the recorded launch and its reported coordinator count. |
| `b` | Review a brake-stop from the view tier, with the same launch and count checks. |
| `s` | Request a start card. After seat approval, press `s` again to review the start. |
| `m` | Write a message to the lead where the window holds send, and review it before sending; see [writing a message at the desk](#writing-a-message-at-the-desk-m). |
| `i` | Review an interrupt of what the lead is doing now, where the window holds interrupt. The lead keeps running; see [interrupt](#interrupt-dev-launch-build). |
| `r` | Read the receipt for the displayed unresolved command ID. |
| `n` | Cycle through unresolved IDs or show one after a settled result. |
| `c` | Close the seat-approved window or withdraw its pending request after confirmation. |
| `L` | Lock the desk after confirmation. Unlocking requires the seat’s unlock card or root. |
| `y` | Submit the displayed confirmation. Another key cancels it. |
| `q` | Leave the desk. |

The desk offers start, stop, brake-stop, message and interrupt confirmations only for roles it can
print in those prompts (up to 128 ASCII letters, digits, dots, slashes,
underscores or hyphens). A confirmation must fit completely and its operation must still be available.
Wait at least 600 ms after the prompt appears before typing. The broker starts
that interval on its monotonic clock after it finishes writing the prompt and
flushing input. While the prompt fits, the desk silently drops all keys during
this initial wait, including quit and keys read across a resize. Before arming
the prompt it also discards input still queued at the terminal.
Afterward, `y` confirms and any other key cancels. A cancelling key works at any
time, also while the desk refreshes its data. A `y` pressed during a refresh
waits, with the note `Key waits.`, and confirms if the refresh changed nothing. If
it changed anything, the `y` is dropped and nothing is sent. If the prompt is still
there, press `y` again (see the notes on a key below).
Over SSH the broker cannot observe when the client draws a frame.
The broker samples the output size before and after each key read. If either
sample differs from the painted size, it drops that `y`. If the full operation
fit at both samples and permission is still current, the broker repaints it,
flushes queued input and starts a fresh 600 ms wait. If a sample clips the
operation, the crossed key dismisses the prompt even if the size recovers.
A resize notice also flushes queued input and restarts the wait for a fitting
prompt, including when the terminal has already returned to the painted size.
A pending resize takes precedence over `y`. A resize observed during the
permission reread cancels the earlier `y` before the desk sends the command.
After the initial wait, a single `q`, Ctrl-C or Ctrl-D leaves the desk even
when a resize crosses the read or the arming flush. Other cancellation keys
also work during a refit or permission reread. Once the refreshed footer
shows only `q quit`, the desk checks the output size again. If the size is
unknown or differs from the size used to draw that footer, the desk cancels
the command before sending it. Otherwise it can send the command and wait
for its receipt.
When permission expires, either terminal dimension is unknown, or the terminal shrinks below eight rows or 24 columns,
the next paint dismisses the prompt. The first key
from the ordinary footer acts on the operation it shows.
The keyboard reader binds each key, including quit, to the screen the terminal had
finished writing. When a new screen or prompt is painted, the desk discards
queued input, checking for an empty queue twice in succession. A cancellation
in the flush still belongs to the preceding prompt. If continuous input prevents
the flush from finishing, the desk cancels the confirmation and retries the flush. Type the key after its
prompt appears. A key read before the desk is ready for it waits, for that
same screen only. A new screen discards it. A resize notice or the end of the
prompt also discards a key that was typed at a prompt. Only the same key again
or, at a prompt, a cancelling key takes the place of a key that waits and would do
something, unless a resize, a newer paint or a terminal that is too small stops it
first. Another key is dropped, an arrow key too: the first one acts, and an `x`
typed after a `j` cannot act on the row that the `j` leaves. A waiting key that
would do nothing on its screen gives its place to any key.
If the connection is lost while a confirmation is open and the desk has taken no key
at it, nothing of it was sent, and the desk says so in one line. A `y` that still
waited counts as not taken. The line starts with what was not sent, as in
`Stop not sent: the connection was lost before the confirmation.` It can also start
with `Start`, `Brake-stop`, `Message`, `Interrupt`, `Window close` or `Desk lock`. If
another lead is selected after the reconnect, the line names its own lead before the
reason, as in `Stop not sent for tools/lead`. A narrow terminal cuts the end of the
line and marks the cut with `…`. The line goes at the next key that does something.

An uncertain result or an unresolved command keeps its own row. The line then stands
below it and starts with `Later`, as in `Later message not sent`. It speaks only of
the confirmation that was open last and does not settle the result above it. Do not
repeat that command because of this line: read its receipt, or look at the lead's
view. Once the desk has taken the `y`, the outcome can be unknown, and the
[receipt](#recovering-a-lost-reply) tells it.
The desk re-reads the selection, count,
epoch and capabilities before submitting. It publishes the result of those
reads and clears the confirmation before waiting for the receipt. Every read,
including the one after a card request, closes a pane whose target, launch or
view permission changed. A changed selection cancels a lead
command. Close and lock apply to the connection and still require the daemon
to offer the operation.
If the daemon refuses a directory list because its target changed, the
desk clears the confirmation and refreshes on the same connection. It
tries up to two fresh listings before ending the login on another refusal.

A key typed while the desk reads the directory and status again, about every two
seconds, waits for the end of the read. If nothing changed on the screen, or in
what a key could act on, the key acts then. If anything changed, the desk shows
a new screen and drops the key. A key typed while the desk acts on an earlier
one is dropped too, because a new screen follows. A dropped key never acts
later: a key acts only on the screen it was typed at. A window request that
waits for the seat can count as a change at any read.

The footer starts with a note on a key that would do something: a `y` for the
prompt that is still shown, or a key that the desk offers.

- `Key waits.` means that the desk has the key and can still act on it. Do
  nothing: a read can take up to about five seconds, and when it ends the key
  acts or is dropped. At a prompt, any other key cancels a `y` that waits.
  Pressing the same key again is safe. The second takes the place of the first,
  and the desk acts once. A key typed while the desk still acts on an earlier one
  is dropped and never shows this note.
- `Key missed. Press again.` means that a key was dropped. The desk sent nothing
  for it, and it can no longer act. Press that key again.

`Key waits.` goes when the desk takes the key. If you typed another key while the
first one waited, the footer goes on saying `Key waits.` until the desk takes the
first. It then says `Key missed.` for the other key, as long as that key would do
something on the screen shown. If a new screen dropped both keys, the footer says
`Key missed.` when either would do something there. On the compose
screen, typing on drops a Ctrl-S or Ctrl-X that still waits, so that no review
opens while you type. The text stays in the draft and the footer says
`Key missed.`: press the key again when you are done.

At a prompt without room for the note and the keys, the footer is
`Waits. Other key cancels` below 46 columns and
`Missed. y again, other key cancels` below 60. On the compose screen, except while
a [paste](#writing-a-message-at-the-desk-m) is open, the note comes
before the longest help that fits beside it. Where none fits, the footer is
`Key waits. ^C quit` below 31 columns and `Key missed. ^C quit` below 45.
`Key missed.` goes when the desk takes
a key and no other was typed while that one waited, when the missed key would no
longer do anything, or when the prompt no longer fits. A key without a
meaning shows neither note, nor does a key that cancels a prompt, nor a repeat of a
key that the desk has taken, typed before the desk showed the result. The keys
dropped in the first 600 ms of a prompt or because of a resize show nothing
either. One case differs: a `y` that the desk had already read when the terminal
was resized shows the note if the prompt still fits, and the first 600 ms of the
prompt begin again.

A provider waiting on a dialog stays waiting. The daemon has no held-send
queue or release, permission card, or raw keyboard input to a lead. A
[managed send](#managed-sends-dev-launch-build) and an
[interrupt](#interrupt-dev-launch-build) exist only in the dev launch build
under a phase 2 waiver. A send to a lead that waits on a dialog ends `not-done`
with `blocked`. An interrupt can cancel the dialog and never approves it. The
owner can leave the lead waiting, interrupt it where that is offered, or stop
it.

### Recovering a lost reply

If a start, stop or brake-stop shows `unknown` or `uncertain`, **keep the
login open**. Record the operation and all 32 hexadecimal digits of the
command ID. At 24 columns, join the two ID lines without a space. Do not
submit the action again. A fresh command gets a new ID and can cause a
second effect.

For example, if the connection drops after you confirm a stop with `x`
and `y`, wait for the broker to reconnect as a viewer. Check the displayed
`lead.stop` ID and press `r` when you see `r receipt`. You need no new
window or seat approval. The broker looks up the receipt using the original target and launch
even if you selected another lead or the row disappeared. Only `r` requests
a receipt. Reconnect and refresh never do.

`done` and `not-done` settle the command. A start displayed as `refused`
is a `not-done` result. With `unknown`, `uncertain` or `Receipt unavailable.`,
keep the ID and try `r` again later. A missing record or failed lookup
cannot rule out an effect. If the outcome stays unresolved, have the
operator check the control journal and launch evidence before deciding
what to do.

A result line belongs to one lead. While another lead is selected, as can happen
after a reconnect, the line ends with the name of its own lead, for example
`lead.send: sent (ID)  for tools/lead`. At a newer launch of the same lead it ends
with the launch that the command was for, as in `for launch 12`. The result of a
start does not, because the start makes the new launch itself. Where the name does
not fit beside the ID, the ID and the name take the next row, and a very long name
is cut. `j` and `k` end the line of a settled command for good. A line that says
`uncertain`, or that an arrival is unknown, comes back after a reconnect.

While a start, stop or brake-stop ID remains unresolved, the broker
withholds both uses of `s`, ordinary stop (`x`), `m` and `i`. An unresolved send
or interrupt withholds no key by itself. `m` and `i` are withheld once six sends
and interrupts together are unresolved, so these two alone never take the last
two places. Those two places go to other
commands. After one unresolved stop or start no further stop or start is
offered, so the other place can go only to a brake-stop of another lead, and
two brake-stops can take both. An unresolved interrupt stays in the list until
`r` reads a final receipt or you leave the desk. An unresolved send stays in the list, and
counts toward the six, until a receipt or a later send to its launch settles it,
until you leave the desk, or until the directory shows a newer launch of its lead.
In that last case the launch of the send has ended. The desk drops the send and
says so once, with its ID: `lead.send: arrival unknown, launch ended (ID)`. For
several at once the note gives their number and names only the newest:
`lead.send: arrival of 3 unknown, launch ended (ID)`. The desk's exit names them
all, also when the note was never on the screen or did not fit on it. It stays
unknown whether the message arrived. A stale row proves nothing, and a stop, start
or brake-stop always stays. After the note `r` reads nothing until `n` shows one of
the remaining IDs.
While another note is on the screen, such as the result of a start, the desk does
not replace it, and the sends stay in the list until a key clears that note. Press
`n` at `n pending` for that. If the only command in the list is on the screen, `n`
does nothing. Then `j` or `k` clears the note if the desk shows several leads, and
so does `m` once a window for the new launch offers it. The drop follows at the
next read.
At eight unresolved commands the broker offers no `s`, `x`, `m`, `i` or `b` until one
settles. You can still view,
close or lock when offered.
For example, to brake a different lead, select it with `j` or `k`, press
`b` if offered, check the launch and coordinator count and confirm with
`y`. This brake gets its own ID. The broker blocks brakes on each unresolved
target even if its launch changes. At eight unresolved commands, settle
one before another brake. With several IDs, press `n` at `n next` to cycle
through them. The counter shows your position. Changing the selected lead
leaves the displayed ID alone. After a result settles, press `n` at
`n pending` to display another outstanding ID before pressing `r`.

On exit the broker discards the saved requests. After restoring the
terminal it prints each unresolved operation and full local command ID,
even after a failed reconnect. Before them it prints each dropped send as
`lead.send: arrival unknown, launch ended (ID)`, the oldest first. Of more than 32
it prints the newest 32. A dropped terminal can hide this diagnostic.
A new login cannot recover the saved requests. Keep the IDs for operator
reconciliation. See [Recover a lost desk reply](desk-receipts.md).

A malformed response to a submitted command ends the session with the
outcome unknown. A refusal needs an explicit string `request_id`, a
Boolean `ok` of false and a well-formed error body. An `unsupported-protocol`
reply must list the responding protocol and exclude the requested protocol.
The connection-level codes `unauthorized`, `busy` and `too-large` require
an empty request ID. A connection-level refusal carrying the submitted
request ID, or a reply with conflicting or misspelled members, requires
reconciliation.
A submitted start, stop or brake-stop
can receive `forbidden` or `internal` after admission. The desk reports its
outcome as unknown and names the local command ID. So does a send, except for
the one refusal that says it was never admitted, `send-refused` (see
[refused before admission](#refused-before-admission)). The desk reads
`send-refused` on any other command as an outcome unknown. The same holds for an
interrupt and its own refusal, `interrupt-refused`.

### Window requests and status

On the authenticated parent stream, `window.request` takes `targets`
(each with the directory's `target` and full `launch_id`), `ops` (stop,
start or both, and `send` and `interrupt` where the row's status offers them; see
[when send is offered](#when-send-is-offered)) and a hexadecimal `nonce`. The selected target must appear in
the list. For a lead awaiting its first launch, send an empty `launch_id`. Only
a row confirmed by a fresh home snapshot qualifies. If that first-launch row
becomes stale, hello and the desk withhold both start controls until it is fresh again. The seat card shows
“no launch yet”. The window can start that lead once with the start's own
seat card. That start rebinds the target to the recorded launch so the window
can stop it. A launch the registry records for that target drops it from every
other window that holds it at an older launch, whether another desk's start
bound it (also when that start could not prove its outcome) or the home's
launch check recorded it, and also when the directory no longer shows the
lead's row. The comparison is by role epoch, under the desk's lock that a
window opens under, so a late notice of an older launch never drops a target
that a window holds at a newer one, and a notice of a launch the window
already holds changes nothing. A notice of the same epoch with another intent
(a history the registry never makes) or a held launch that cannot be read
replaces the held launch, so the target is dropped. A window with a start admitted for the target
that has not ended keeps the target until it ends, so another start's notice,
including one from a start that bound nothing, cannot close the window of the
start that did bind; if that start does not rebind, the target is dropped
when it ends. If it
was the last target, window status shows the window closed. The seat
card also requires a binding ID of 1 to 128 printable ASCII bytes without
spaces. A binding outside that format can identify a brake target, but
the seat card cannot be issued for it. The reply
carries `request_id`, `short_code`, `expires_at` and `remaining_ns`. The daemon projects
the card's remaining lifetime onto the wall clock when it replies. Compare that code
with the seat card before approving. Only a verified decision can open the
requested window, and a start still needs its own card.

A new request on the same connection withdraws its predecessor. The desk
allows six requests per principal in a rolling hour. An unreachable seat
returns `seat-unreachable`. Closing the parent ends its window and
withdraws its pending request.

The daemon syncs the request to `control.v1.jsonl` before publishing its seat
card. The default journal line limit is 20 KiB for a format 2 request,
enough for all 16 targets, and 4096 bytes for other records. The record names the principal, connection hash, request ID, target and
launch pairs, operations, and the configured idle, absolute and request time
limits in nanoseconds. It stores SHA-256 digests of the nonce, short code and
canonical card bytes. If card preparation fails, the card digest is absent.
An opening request acquires its epoch on approval. A renewal names the epoch
it would replace.

The opening record binds that request and its new epoch to the seat key's
display ID, the verified control challenge (`decision_digest`) and the digest
of the signed assertion (`assertion_digest`). A failed append refuses the
opening. Close and lock records identify the actor and reason. New journals
use format 2. Managed startup requires the matching
[control pin](lead-daemon.md#managed-control-journal-recovery) and refuses
legacy files without upgrading them. Format 2 requires every `lead2/` directory
target, including a short printable one, to name a nonempty authority,
project, role and binding with a positive generation. Format 1 replay
treats printable journal identifiers up to 256 bytes as opaque. Longer
targets and base64-encoded targets must pass the current directory identity
checks. An older journal containing a malformed extended target fails to open.

Read `window.status` on the selected target with `v: 1` and the full
`launch` (empty for a first launch). Its version 1 reply echoes both row
identifiers. For a target in the window, `window_launch` names the launch the
window actually holds (empty for a first launch). A matching launch carries `window_epoch`, its
opening `window_request_id` and `expires_at`. A grant requires both its ID and
deadline, an open window with an expiry, and a different ID from any pending
card. A locked reply must omit `window_launch`. Upgrade the desk and daemon
together. Both status formats use version 1, so an older daemon's open epoch
without a held launch is indistinguishable from an incomplete reply. The desk
ends the connection on either. Closed replies can omit the held launch.
The daemon projects the
remaining idle and absolute times onto the current wall clock and reports
the earliest of those two times and the signed close. Approval and use must fall within both the elapsed
absolute limit and the closing time signed on the card. The daemon checks
the window again before recording a fresh admission and checks the old
window before committing a renewal. A clock step in
either direction cannot extend the window. A closed window has epoch zero and an empty opening
request ID. A locked desk reports `locked: true`. Only a readable status for the current
row shows the locked header or suppresses the directory’s `L` action. A pending card for the
row has a `pending_id`, `short_code` and `pending_expires_at`. Status projects
the remaining lifetime of a pending window or start card in the same way.
For window requests, `window.request` includes `remaining_ns`, and status
includes `pending_remaining_ns` alongside the pending expiry. Both are
nonnegative integer nanoseconds. The desk requires this elapsed evidence to
track an unanswered request across a launch change. A matching status on the
requested launch can shorten that lifetime even after the comparison code disappears. The comparison code
still uses the wall expiry and requires a matching status.
The desk refreshes the displayed card’s deadline when the pending ID and code
match. While the seat commits a start decision, status can temporarily return
`forbidden`. The desk hides the code and retains the card ID for the next
read, even if the card expires during that decision. A pending reply for the
same start card that arrives after expiry also preserves its ID for the next
read. The expired code stays hidden. Once approval is visible,
the approved ID replaces the pending evidence for that card. A different,
newer pending card can coexist with an older live grant.

The directory row and its status report `coordinator_count` when the
registry can identify the managed coordinators its stop would visit.
The count excludes never-launched coordinators and proven stops with no
open dispatch. When the daemon offers seat status, both stop confirmations
need its count and agreement with any count in the directory row.
The daemon omits `dialog_waiting` while it has no provider dialog evidence.
The directory row's `removed` is true for a role whose project was removed and
is at rest; such a row keeps its brake and window targets.

### Root emergency Stop

An existing root break-glass window can authorize `lead.stop` for up to
30 minutes. On a covered row, look for **ROOT stop-only** and the window
epoch in the header. Press `x`, check that the confirmation also says
**ROOT stop-only**, verify the role, launch and coordinator count, then
press `y`. The desk cannot open or renew a root window. It offers no seat
card, comparison code, start or window request under that window.

The daemon suppresses `window.status` during break-glass. On the same
authenticated control connection it advertises the read-only
`window.stop-status` alongside `lead.stop` only for a live, unlocked root
grant covering that target and its exact current launch. Read it with
`v: 1` and the full nonempty `launch` on that target. The reply contains
only `v: 1`, `target`, `launch`, a positive `window_epoch`, `expires_at`
and, when known, `coordinator_count`. The deadline is the earlier of the
idle and absolute deadlines. The daemon also enforces elapsed time.
No reason, connection identifier or seat request accompanies the reply.

Stop requires both offers, a live matching reply and an explicit count
that agrees with any directory count. Missing seat status alone grants
nothing. An older peer without the new read cannot enable root Stop.
Before submission the desk refreshes the offers, directory and status.
A change of authority, target, launch, role, count, epoch or root deadline
cancels the confirmation. Expiry, lock, refusal or a dropped parent also
withholds Stop. A new parent starts as a viewer. Use `r` for an unresolved
receipt as usual. The view-tier brake (`b`) keeps its separate permission
and uses the directory count when seat status is absent.

A root window excludes any seat window or pending seat request on this
parent. If a stale request pins selection, the desk can verify root status
on a different covered row to discard that request and its cards. This
frees `j` and `k`. Select the covered row to read its status for Stop.

### Closing and locking

Send `window.close` or `desk.lock` with empty parameters on a row or on
the directory target. The broker checks the directory offer and sends both
operations there. When you confirm a close, it reads again and cancels if the
request or window has ended. Close withdraws a pending request and returns the
connection to viewing. Lock ends the streams and prevents another window
request until the desk is unlocked. The receipt reports `effect` as `closed` or `locked` and
`journal` as `available` or `unavailable`, including when there was no
window or pending request to close. An unavailable journal can
leave the effect unrecorded. Even when storage fails, a lock or brake-off
takes effect immediately. The seat receives a failure and the admin
brake-off returns the `journal` refusal if recording fails. A repeat
brake-off still reports that failure. Keep the instance for owner review.
The daemon refuses to recover control from an unsealed run.
Lock revokes the parent before writing its
receipt and ends the stream after that write attempt. Press `c` to close this
desk's seat window or withdraw its pending request at confirmation time, and
`L` to lock. Confirm either action with `y`. The broker reconnects as a viewer
after a lock and shows the lock in the header when the row status reports it.
The phone also offers **Close window** and **Lock this desk**. Quitting the broker
also closes its window. There is no managed desk operation to request a
renewal.

## Locking a desk

A lock closes the window and invalidates its epoch before connection cleanup
begins. A desk start requires a journaled admission for that connection and
epoch. Without a matching admission the drive returns `start-not-built`
before requesting a home binding. With one, the drive rechecks the
admission before and after binding.

The lifecycle test exercises a lock during binding directly. When the binding
returns, the recheck sees the locked desk. The lifecycle records the launch as
abandoned with reason `desk-locked` and requests neither unit.

The daemon ends the locked connection's views together. Each live relay sends
a final `closing` line before EOF. A stream that cannot finish within the
server's write timeout is disconnected. The control connection closes after
its views.

### After a managed restart

A restart of the daemon ends the desk's connection and its views, and stops every
managed lead, with one exception in the dev launch build. After a deploy, or
after a renewal of the waiver and a restart, the daemon takes back each lead that
it can prove to run on as it did (see
[leads that run on over a planned restart](lead-daemon.md#leads-that-run-on-over-a-planned-restart)).
Such a lead shows as running, without a new start card. Press `v` again for its
view, and ask for a new window to control it. A start request for it is refused
with `lead-running`. The lead still ends with the waiver that it was started
under, also when the waiver was renewed since. To end all leads at a restart,
stop them here first: a lead that is stopped, or whose stop is ordered, is not
taken back.

Before taking the desk listener the daemon verifies the
[pinned control history](lead-daemon.md#managed-control-journal-recovery).
It orders desk events and admissions by run and `desk_seq`. A gap,
duplicate, ambiguous restriction or future restriction timestamp leaves
the desk, admin listener and seat gate off. The same applies if more than
1,024 records must wait for a missing sequence number.

Locks, their generations and the brake-off switch survive a restart.
The first lock and first brake-off retain their attribution. Only a synced
`unlocked` event from root or an approved unlock card clears them. A seat
request to unlock cannot clear either restriction. Connections, tokens,
windows, pending requests and grants all expire at restart. Request fresh
approval for control. Existing command IDs still identify their receipts.

An orderly shutdown saves elapsed-time evidence in the control pin.
Request and renewal counts, brake limits, stop counts and interrupt
spacing retain their remaining intervals. An admitted brake counts once
even if its notice is missing. Start requests spend spacing even before
admission. After restart the most recent such request can block starts
on every target for the remainder of two minutes. A start admission also
counts against spacing for its target. Opening a window alone adds no
cooldown. Unlocking replenishes none of these budgets.

The daemon measures elapsed time with the Linux monotonic clock. It
groups appends within a second at the latest time in that second.
This can extend a wait by less than a second. Across a reboot it credits
elapsed time through the last clean shutdown and the new boot's uptime.
Suspended time and time powered off receive no credit. Wall-clock jumps
cannot replenish quotas. A backwards monotonic reading in the same boot
prevents recovery.

Receipt lookup waits for the journal and pin checkpoint. If the journal
breaks, the daemon reports known command IDs as `uncertain` with reason
`journal-unavailable` and refuses new admissions. Preserve the admission
ID for reconciliation. A `lead.receipt` lookup never dispatches a command.

## Host requirements

The owner sets up the desk account, `/etc/ataniq/desk.conf` and the login
shell by hand. The [desk account kit](../deploy/ai-host/desk/README.md)
checks the setup. The renderer needs a kernel with Landlock enabled. The broker needs
Linux 6.5 or newer to read the socket's credentials (`SO_PEERPIDFD`). The desk
socket must be made by the system manager (root) and served by the daemon's
user. The daemon sends the greeting only to a desk it admits; a peer it does
not admit gets one version 2 `unauthorized`
line and the connection closes, with no greeting.

## Managed lead stops

On the managed desk's control connection, call `lead.stop` on the directory
target with `v: 1`, a stable `command_id`, the full directory `launch` ID
and the current `window_epoch`. The window must allow stop on that launch.
`lead.brake-stop` takes the same fields except for the epoch. It works from
the registry while the home is down and spends the desk's brake budget. The
default brake budget is six admissions per desk per hour, at least one
minute apart on the same target. Locking a desk leaves its brake available
on a fresh connection unless the seat or root switches it off. Both stop
operations need the exact recorded launch: if the registry has no record
of a running unit, the desk cannot stop it, and a stale launch ID cannot
redirect either operation to a replacement lead.
Pass the full directory target, including when it exceeds 256 bytes. The
control journal stores printable targets directly. For a binding that needs
escaping, its target field holds `base64 ` followed by the unpadded URL-base64
encoding of the complete target. Desk requests always use the directory ID.

An admitted reply carries the command and admission IDs and a receipt with
`result` (`done`, `not-done` or `uncertain`). If the receipt includes
`launch`, it must be a full directory launch ID. A malformed or null value
leaves the outcome unknown. For [receipt recovery](#recovering-a-lost-reply),
the broker sends `lead.receipt` on the authenticated control stream to the
original directory target. Its `op` names the original operation and its
`command` contains the original versioned payload. The daemon checks the
authenticated principal, command ID, operation, target, launch, epoch and
payload digest. A missing admission and a mismatch get the same refusal.
Reusing an ID with different parameters on an authorized submission returns
`command-conflict`.

## Interrupt (dev launch build)

An interrupt asks a running managed lead to stop what it is doing now, without
ending the lead. The lead's holder writes one key, Escape, to the lead's
terminal, once. Nothing else is sent, and the desk never sends an interrupt
again by itself. Like a [send](#managed-sends-dev-launch-build), it is served
only in the dev launch build under a verified waiver of phase 2 (see
[managed interrupt checks](lead-daemon.md#managed-interrupt-checks)).

`w` asks for interrupt where the row's status offers it. The desk offers `i`
only while its open window holds interrupt, the status offers it for the
selected lead at its current launch, and no start, stop or brake-stop is
unresolved. `i` shows the lead and its launch, and `y` sends, with the same
guard as a stop. Any other key cancels:

```text
Interrupt tools/lead (launch 12·aaaaaa)? It keeps running.
```

The daemon admits one interrupt to a lead in five seconds. A refusal for the
rate counts toward closing the window, so the desk withholds `i` for that lead
for five seconds after each interrupt, whatever its result.

The result shows as a receipt of `lead.interrupt` with its command ID:

- `key sent; look at the view`: the holder wrote the key.
- `not sent: the lead's terminal is busy; try again`: nothing was written.
- `not sent: this lead takes no interrupt`: its holder writes none.
- `not sent: the lead's launch changed`: the lead has another launch now.
- `not sent`: nothing was written, for another reason.
- `uncertain: look at the view`: the key may have reached the lead. When the
  daemon says that this will never be known, the command is settled. So it is
  when the daemon restarted before the interrupt had an outcome
  (`daemon-restart`). Otherwise its ID stays, and `r` reads its receipt again.

An interrupt that the daemon refused before its admission shows one line without
a command ID. Nothing was admitted or written, nothing stays unresolved, and the
session and the window stay. The words are the desk's own, never the daemon's
text:

- `waiver`: `not sent: the waiver does not permit interrupts now`
- `rate`: `not sent: one interrupt in five seconds for a lead`
- `not-offered`: `not sent: this lead takes no interrupt now`
- `no-session`: `not sent: the home has no session`
- `window`: `not sent: no open window allows interrupts for this lead`
- `admission`, or a word the desk does not know:
  `not sent: refused before it was admitted`

No result says what the lead did with the key. The holder knows only that it
wrote it, so look at the lead's view. Where the lead shows a dialog, the key
cancels it and never approves it. Cancelling some dialogs can end the client:
its trust question at the start offers `No, exit`.

The client can put the interrupted message back into its composer. A message is
then not sent
(`not sent: the composer holds other text; stop and start the lead`), because the
holder writes one only into an empty composer. No key of the desk clears a
composer. The way out is to stop the lead and start it again (see
[the runbook](runbooks.md#28-the-leads-composer-holds-text)).

One recorded screen shows this, of a turn that was interrupted before any
answer. What the composer holds in other cases, and how else the installed
client reacts to the key, is still to be shown at a sitting (see the
[S8 checklist](#s8-owner-checklist)).

An unresolved interrupt withholds no stop, start or brake-stop, of this lead or
another. To end a lead that goes on after an interrupt, use `x` or `b`.

## Managed sends (dev launch build)

A send puts one message from the desk into a running managed lead's composer.
The daemon serves `lead.send` only in the dev launch build, and only while the
installed, verified waiver is of phase 2. Every other build, and a phase 1
waiver, gives the desk no send operation: a window request that names `send`
is refused, and `lead.send` answers as an unknown operation does. The daemon
checks the waiver's phase again at each send. A message is an instruction to
the lead. It approves nothing and is never a decision.

### When send is offered

`window.status` carries `offered_ops` only when the row offers more than stop
and start. It lists `send` after them while the waiver permits send, the
row has a launch, the desk is not locked and the lead's holder says in its
status that it takes messages (`takes_messages`; absent means no, and an older
holder never sets it). It lists `interrupt` last while the waiver permits an
interrupt, the row has a launch, the desk is not locked and the holder says that
it takes an interrupt (`takes_interrupt`), whether or not it takes messages. Without the member the row offers stop and start only.
A window request may name `send` or `interrupt` only for targets that offer it.
With `send` the seat card says that the desk may send messages to the leads it
names. With `interrupt` it says that the desk may stop what such a lead is doing
now, that the lead keeps running, and that an interrupt approves nothing. A send
to a lead whose holder does not take messages is refused before admission and
spends nothing.

The daemon asks the holder whether it takes messages with one bound of
300 ms, which cuts off the connection and the holder's exchange (its greeting
and its status answer) together. The daemon's reads of its directory and
registry before them are short reads in memory under the registry's lock. The
bound does not cut them off, and a question whose reads ran past the bound is
answered "takes no messages". It connects once: a missing control socket
(the holder ended by itself and removed it), a refused or busy one, a holder
that accepts and does not answer, an answer it cannot read and the bound
passing all count as "takes no messages". The status read then answers at once
without `offered_ops`, with every other member as for a healthy holder that
takes no messages. It never fails, never ends the connection and writes
nothing because of the holder. A status read is of one row and asks only that
row's holder. A window request that names `send` asks each of its targets'
holders once, under one bound of 300 ms for all of them, and is refused as
`forbidden`, as for a holder that takes no messages, when one of them does not
say yes in time. The desk refreshes its status every 2 seconds with 5 seconds
for all the reads of a refresh, so a stuck or vanished holder no longer ends
the desk's session: the desk keeps the row, its stop, brake-stop and window
request, and shows no `m`. The request of an admitted interrupt connects once
too and has five seconds in all; when they end, the desk shows
`uncertain: look at the view`, and nothing is sent again. Every other holder
call keeps its own bounds: 20 seconds to connect and 30 seconds for the control
exchange, for a stop, the inject request of an admitted send and a view.

The question whether the holder takes an interrupt follows the same rules and
shares the one bound of 300 ms. So with a holder that does not answer in time the
desk also shows no `i`, and a window request that names `interrupt` is refused in
the same way.

### The request

On the authenticated control stream, call `lead.send` on the directory target
with `v: 1`, a `command_id`, the full directory `launch`, the current
`window_epoch` and the `text`. The command ID is also the message ID: 1 to 64
characters of lower-case letters, digits, `.`, `_` and `-`, starting with a
letter or digit. The text is 1 to 3840 bytes of valid UTF-8 with printable
characters and newlines only, and not only spaces and newlines. The window
must allow send on that launch. The daemon puts a fixed header line first:

```text
[ataniq-msg id=COMMAND_ID from=ataniq kind=desk]
```

One send makes one authenticated `inject` request to the lead's holder, after
a durable admitted record in the control journal. The daemon never sends a
message again by itself: there is no retry, queue or timer. The expected turn
of the admission is zero. A principal may have six sends admitted in any
minute; this count starts again at a daemon restart. A refused, malformed or
unoffered send writes nothing to the lead.

The daemon takes one send at a time for each lead. A holder that does not
answer delays the other sends to that lead: for up to the 300 ms of the
question before the admission, and after the admission for up to the holder's
30-second control timeout plus the connect. Sends to other leads do not wait
for it in the daemon. One desk connection still has its requests answered one
at a time.

A repeat of a command ID that arrives before that send's admission waits for
that send's answer. It then gets the same receipt, or the command conflict
when it names another lead or differs in another way. If the first send was
refused before its admission, the repeat is taken as a new send. A repeat that
arrives after the admission does not wait: while the send is in progress it is
answered at once, `uncertain` with the reason `in-progress`, or with the
command conflict.

### Refused before admission

A send that the daemon refuses before its admission is answered with an error
of its own, code `send-refused`, whose `message` is exactly one reason word.
Nothing was admitted, nothing reached the lead, and the control journal holds
nothing of it but what any refusal leaves. The rate is not spent. The reasons
are a closed list:

- `waiver`: the installed waiver no longer permits send.
- `rate`: the principal had six sends admitted in the last minute.
- `not-offered`: the lead does not take messages now: its holder said no, did
  not answer within the 300 ms, or has gone (the lead ended between the last
  status read and the send), or the send names a launch that is no longer the
  row's.
- `no-session`: the home has no session (the home service is down or
  restarting).
- `window`: no open window of this connection allows send on the launch: it
  was never opened with send, expired or closed, the desk is locked, or the
  window holds another launch or epoch.
- `admission`: the desk refused the request as malformed, or had no randomness
  for the admission ID. Either refusal comes before the admitted record.

A newer daemon may add a word; a desk that does not know it shows the plain
refusal. A request that does not decode, including a text or command ID that
the strict decode refuses, is still `forbidden`, and so is a send under root's
break-glass window. `forbidden` after admission stays ambiguous, as for a stop:
the daemon answers it when it cannot report an admitted send, when the
admission's record could not be written (the record may have reached the
journal, so the outcome is unknown), and for every refusal of the admission
that is not one of the named ones above, such as a command ID the desk already
holds. The desk reads that as an outcome unknown, as before.

The daemon never answers `send-refused` for a command ID that may have been
admitted. A request whose window no longer allows send is answered from the
journal first, as any retry is. When the journal holds the command ID in any
form (this send, or one with another epoch, launch or text), when a send with
that ID is in the daemon's hands on another connection, and when the journal
cannot be read, the answer stays `forbidden`. A journal that works again and
holds no record of the ID shows that the send was not admitted, and the
refusal is then true.

The answer is additive. A desk of this version gets `send-refused` from its
client as a refusal with its reason and never as an outcome unknown. An older
desk shows `clientapi: server answered "send-refused" (COMMAND_ID)`, keeps the
draft and the session, and gives the next try a new command ID. A desk of this
version against an older daemon gets `forbidden` for these sends, and ends the
session with the outcome unknown, as before.

The daemon keeps the text only for the length of the request. The control
journal, the receipt, the log and every error hold the command ID, the launch,
the SHA-256 of the text and the outcome, never the text. The lead's screen
shows the text, so a capture or a recording of that lead holds it for as long
as its files are kept (see
[the lead holder guide](lead-holder.md#in-a-dev-launch-build)).

### Results

The receipt's `result` is `done` only when the holder says the message was
submitted. A `done` can have one reason, `earlier-removed`: the holder first took
its own earlier text out of the lead's composer, and then this message was
submitted.

`not-done` means that nothing of this message was written, with one of these
reasons. Only with `earlier-removed` did the holder write anything at all:

- `not-ready`: the lead is working, or its screen does not take a message. The
  desk keeps the text, and the same text may be sent again later.
- `composer`: the lead's composer holds text that the holder does not remove: it is
  not the holder's own, or the agent's version has no removal key.
- `earlier-removed`: the holder wrote keys to take its own earlier text out of the
  composer, and then a check refused. The next send goes on from there.
- `blocked`: the lead waits for an answer to a dialog.
- `untested`: the lead's runtime and version are not in the table of tested
  ones that the check before the write uses. The holder's send table is another
  one: it decides whether sending is offered at all.
- `text`: the holder cannot deliver this text, for example because it holds a
  line that looks like the header.
- `disabled`: the lead's holder takes no messages.
- `unsettled`: an earlier send to this launch is uncertain, and this send does
  not name it.

The removal is switched off: no version of an agent has a removal key yet. So
`earlier-removed` does not occur today, and any text in the composer of a lead that
is otherwise idle gives `composer` (see
[Removing the caller's own text](lead-injection.md#removing-the-callers-own-text)).

Every other answer is `uncertain`: `not-submitted` or `died` from the holder,
`send-unproven` when the holder's answer is missing, unreadable or does not say
that nothing of the message was written, and the usual `journal-unavailable` or
`daemon-restart`. An uncertain send locks its launch. Every later send to that
launch ends `not-done` with `unsettled`, and writes nothing, until a send names
the uncertain command ID in `uncertain_id`, after the operator has checked
what the lead received. The owner names the latest uncertain command of the
launch. After a lost outcome record this may be a send that never reached
the holder: a send that the lock refused, and whose `not-done` was not
recorded, is uncertain and moves the lock to itself. A new launch has no
lock. The daemon rebuilds the same locks from the control journal at a
restart.

A send that names the uncertain one and reaches the holder opens the launch again,
whatever the holder answers, `composer` and `earlier-removed` included. Only when
the new send is uncertain itself does it take the lock. The named send is not
decided by this: its outcome stays `uncertain` in the journal, also when its text
was removed from the composer.

A `not-done` receipt with `unsettled` names, in its own `uncertain_id`, the
message that the daemon waits for. No other receipt has this member, and
neither has the same receipt read again: the journal does not keep it. The
member is left out when that message has the refused command's own ID, which
another desk can have used; the next refusal, of a send with a new ID, names
it. The refusal settles nothing, and the launch stays locked.

To recover a lost reply, send `lead.receipt` with `op` `lead.send` and the
send's record as `command`: the same fields with `text_sha256`, the SHA-256 of
the text in lower-case hexadecimal, in place of `text`. See
[recover a lost desk reply](desk-receipts.md).

### Writing a message at the desk (`m`)

When the status of the selected row offers send, `w` asks for stop, start
and send, so the seat card lists send. Press `m` to write a message to the
selected lead. The footer shows `m message` only while this desk's window is
open on that lead's launch, its status offers send and the window holds send.
At any other time `m` does nothing.

Sending needs a control window opened after the lead started. A lead that does
not run offers no send, so a window from before the start holds only stop and
start. Close it with `c`, ask again with `w` and approve the new one. If `m` is
still missing, see
[the runbook](runbooks.md#27-the-desk-does-not-offer-m).

The compose screen takes every key as text, except these:

| Key | Action |
| --- | --- |
| Enter | Start a new line. |
| Backspace, Delete, arrows, Home, End | Edit and move the cursor. |
| Ctrl-S | Review the message for sending. |
| Ctrl-X | Close the compose screen. The draft is kept for that lead and launch, and `m` opens it again. |
| Ctrl-C, Ctrl-D | Leave the desk. |

A paste (bracketed by the terminal) is taken whole or refused whole, also
when it holds a sequence. While a paste is open, every key goes into it, Ctrl-C
included. The footer then says `Pasting: every key goes into the paste`, or only
`Pasting` below 38 columns, in place of the keys and of the notes on a key. If
the terminal never ends the paste, close the terminal: that ends it. An open paste
goes on taking keys after the compose screen has closed, until its end arrives. The
line under the draft counts its bytes, up to 3840, or says why the last input was
refused. After `Character not allowed.` the screen lists the kinds the draft
refuses: characters that draw nothing, controls such as tab and escape, format
characters such as a bidirectional mark, line and paragraph separators, and spaces
other than the plain space.
The screen also says, above the draft, that nothing here can answer a prompt
of the lead or approve anything. On a narrow screen that sentence wraps. On a
low screen it takes only the rows that leave one for the draft's cursor, and
its last row shown is cut at the edge.

Ctrl-S shows the confirmation: the lead and the launch on the last line but
one, and above it the whole text as the lead receives it, the header line with
the send's new command ID first. A reversed cell starts each line of the text;
a row without one continues the line above. Spaces and other characters without a
visible shape at the end of a line are reversed cells too, so you see what the
line ends with. The editor does not mark them. East Asian characters of ambiguous
width count as one cell, so a terminal that draws them wider can cut a long row at
the edge. If the text holds combining marks, which this screen does not draw, a
line says how many. The whole text must fit on the screen. Otherwise the footer says `Enlarge terminal to confirm`.
A resize lays the text out again, and a key read across a resize cancels the
prompt. Then `y` sends, with the same guard
against an early, held or crossed key as a stop: the 600 ms wait, the input
flush and the size checks. Any other key cancels, and the draft is kept. The
request carries the draft as its text. Its command ID is the message ID.

The result shows as a receipt of `lead.send`:

- `sent`: the draft is cleared.
- `sent; an earlier message was still in the composer and was removed`: this
  message was sent too, and the draft is cleared.
- `not sent`, with a plain reason: nothing of this message was written. The draft
  is kept, and the next try gets a new command ID.
- One line `not sent: REASON WORDS`, without a command ID, for a send that the
  daemon [refused before admission](#refused-before-admission). Nothing was
  admitted, so there is nothing to look up. The draft, the session and the
  window stay; `m`, Ctrl-S and `y` send the same draft with a new command ID.
  The words are the desk's own, never the daemon's text:
  - `waiver`: `not sent: the waiver does not permit messages now`
  - `rate`: `not sent: six messages a minute at most; send it again later`
  - `not-offered`: `not sent: this lead does not take messages now`
  - `no-session`: `not sent: the home has no session`
  - `window`: `not sent: no open window allows messages to this lead`
  - `admission`, or a word the desk does not know:
    `not sent: refused before it was admitted`
- `uncertain: look at the view; it is not sent again`: the draft is cleared
  and the desk keeps the command ID for that launch, as an unresolved
  command. `r` reads its receipt. The desk never sends a message again by
  itself.

What you do on each line of a receipt:

| Line | What you do |
| --- | --- |
| `sent` | Nothing. The answer is in the lead's view. |
| `sent; an earlier message was still in the composer and was removed` | Check in the view whether the lead had the earlier message. If it had not and you still want it, write it again. |
| `not sent: the lead is working or not at its prompt` | Look at the view, and send the draft again when the lead rests. |
| `not sent: the lead waits on a dialog` | Leave the lead waiting, interrupt it where that is offered, or stop it. |
| `not sent: the composer holds other text; stop and start the lead` | Do that: see [the runbook](runbooks.md#28-the-leads-composer-holds-text). Sending again does not help while the text is there. |
| `not sent: removing an earlier message from the composer; send again` | Look at the view for a dialog or a turn, then send the draft again. The holder goes on with the removal. |
| `not sent: the lead's holder refused this text` | Change the draft. No line may look like the header. |
| `not sent: this lead's version takes no messages yet`, `not sent: this lead takes no messages` | Nothing helps for this launch. |
| `not sent: an earlier message's outcome is uncertain; look at it first` | Look for that message in the view, then confirm the draft again (see below). |
| `not sent` | Nothing of the message was written, for another reason. Look at the row and the view first. |
| `uncertain: look at the view; it is not sent again` | Check in the view whether the message arrived. The next send names it. |

The two lines on a removed message do not occur yet, since no version has a removal
key.

While a send to that launch is unresolved (its reply was lost, or it is
uncertain), the next confirmation for the launch names the command ID of the
latest such send, unless the daemon has named another message, and says that
sending this one says you have looked at it. Only when you press `y` does the
request name it in `uncertain_id`. After a send that reaches the holder the
desk drops only the message that its confirmation named, also when the new
message was not sent, as with text in the composer. That message is then settled
for the desk and the daemon, and nothing names it again. Whether it arrived is
still not known. Other unresolved sends stay, and later confirmations name them,
the latest first.
The result
`not sent: an earlier message's outcome is uncertain; look at it first`
means that the daemon holds a send of the launch uncertain that this one did
not name: look at the lead's view and the receipts first. An unresolved send
withholds no key by itself: `m` stays offered, and the next send names the
uncertain one once you confirm. `m` is withheld once six sends and interrupts
together are unresolved. The sends of an ended launch leave the list by themselves, with a note.
Sending also waits while a start, stop or brake-stop is
unresolved. At eight
unresolved commands, sends among them, the desk offers no stop, start, send,
interrupt or brake-stop until one settles (see
[recovering a lost reply](#recovering-a-lost-reply)).

After `not sent: an earlier message's outcome is uncertain; look at it first`
the next confirmation for the launch names the message that the daemon holds
uncertain. It does so after a new login too, and when the desk's own latest
unresolved send is another one. The message may be from another desk. The ID at
the end of that result line is the refused message's own, and it is not in the
lead's view. The uncertain message's ID is on the next confirmation, which
hides the view. Note that ID and cancel, for example with `n`: the draft is
kept. Do not use `q`, Ctrl-C or Ctrl-D, which leave the desk and drop the
draft. Look in the lead's view for the header line with that ID. Then open the
draft again with `m`, press Ctrl-S and confirm with `y`. The ID alone does not
say whether the message arrived. The desk keeps one such ID: a refusal for
another lead takes its place, and the next refusal for the first lead names its
message again.

Three limits:

- The desk keeps the uncertain message's command ID in its own process only.
  After a new login it learns the ID from a refusal, so the first message to a
  locked launch is refused once, and that send counts toward the six a minute.
- The daemon names one message, the latest that it holds uncertain. After a
  lost outcome record an earlier uncertain message can stand behind it, which
  nothing names. So check the view for every message whose arrival you did not
  see.
- Keys typed while the screen changes are dropped, as on every desk screen:
  right after `m`, after Ctrl-S or Ctrl-X, and when a refresh closes the
  compose screen.

The text of a message stays on the compose and confirmation screens. A
receipt, a note, an error and the exit diagnostic name the command ID only.
A reconnect drops the draft, as it drops every key.

### What the holder must hold

The daemon checks none of these itself and relies on the lead's holder for
each:

- It refuses a text with a forged header line before it writes anything.
- Its fence writes the header first, pastes the text once into an idle and
  empty composer, checks the screen again and presses Enter once. Before that it
  may take text out of the composer, but only the holder's own earlier text.
- A refused request, `not-now` and `refused` mean that nothing of the message was
  written. When keys were written to remove earlier text, the answer counts them.
- `submitted` means that the whole message was sent.
- It delivers at most one message for one message ID.
- Its status says it takes messages only when the lead's runtime, version,
  permission mode, settings digest and environment digest match a row of its
  send table. The table has one row, a candidate for the Claude lead of the dev
  agent kit (see [the send table](lead-injection.md#the-send-table)).

### Departures from the send design

This first version departs from the accepted desk-control design for sends,
for the dev launch build on the scratch machine only. Do not read it as the
whole design:

1. No queue and no held sends. A lead that is not idle gives `not-done` and
   the desk keeps the draft. Nothing is held, the daemon keeps no text on
   disk, and there is no show, release, drop or expiry. A capture or a
   recording of the lead's screen can hold the text.
2. No turn rule. The expected turn is recorded as zero.
3. Permission prompts are not routed to the seat. Send is offered only for a
   lead whose client denies instead of prompting and whose settings deny the
   three dialog tools, matched by runtime, version, permission mode, settings
   digest and environment digest in the holder's send table. The check that no permission
   request is outstanding has no source. The fence's own recognizer of a
   dialog is the only guard.
4. A candidate row in a dev build stands in for the full qualification of a
   provider version. The design's hook cases (P12 and P16 to P21) do not
   apply. Its other cases are checked at a sitting.
5. The freshness of the authority host's view is not checked for a send, as
   it is not for a stop.
6. The limit of six sends a minute is per principal, in the daemon's handler.
7. An interrupt is an operation of its own, `lead.interrupt` (see
   [interrupt](#interrupt-dev-launch-build)), and not a part of a send. A send
   never interrupts the lead.
8. The operation is named `lead.send`.

The rest of the design's send rules hold: the header first, one paste of
printable text into an idle empty composer, one Enter after a second check, a
durable admitted record before the effect, the results `done`, `not-done` and
`uncertain`, and nothing sent again by itself.

## Managed start requests

On a control connection with a start window, `lead.start-request` takes
`v: 1`, `window_epoch`, the directory row's full `launch` ID (empty for its first launch) and a
fresh hexadecimal `nonce`. The reply names the seat card,
its short code and expiry. Both the desk and the seat show the pending card's
remaining lifetime on the wall clock at reply time. One start card may wait per
home. If it expires during the final directory check, the daemon refuses the request and the
target remains eligible for a fresh request without a spacing delay.

After seat approval, `lead.start` takes the same version, launch and epoch,
the approved `card_id` and a stable `command_id`. The grant belongs to
that connection and target and is single use. It expires at the earlier of
five elapsed minutes after approval and the recorded decision time plus five
minutes. The daemon rechecks both limits during the start.
The daemon checks the full card against the current plan before binding.
A receipt still pending at 40 seconds reports `uncertain`. If that deadline
or either grant limit passes before the daemon writes the bind to the home,
the command settles as `not-done`, including when the final reconnect handshake fails after
the deadline. A blocked writer checks the grant again when the home socket
becomes writable. Once any part of the bind has been sent, the daemon looks up
the same request ID at the home to recover a lost bind reply. At the desk,
use `r` for the unresolved `lead.start` ID. The lookup includes the original
window epoch, launch (empty for a first launch) and approved card ID.
A recovered launch ID in a protocol receipt proves the binding alone.
The workload may never have been released.
The broker displays the result and command ID. Check the directory for
the current recorded launch before deciding on another action.

When the holder reports a preflight refusal on its launch socket and the
daemon proves the holder stopped and the workload was never sent, the desk
shows `lead.start: refused: skills-digest (COMMAND_ID)` for a skills digest
mismatch. When the receipt is wider than the desk, the command ID appears
below the result so all its digits are visible. If the daemon refuses the
submitted command with an error such as `command-conflict`, the live desk
also shows the submitted command ID with that refusal. The receipt for a
holder preflight refusal records `not-done`
with reason
`holder-preflight-refused-skills-digest`. An unrecognized refusal code displays as
`refused`. Request a new card to try again after correcting the cause.
The drive can use proof from the daemon's close retry for the same launch.
An unproven refusal leaves the start uncertain.
The dev launcher records the broker's final refusal code and detail, including
a refusal reported by the holder, when the signed start still verifies for
the current instance and boot after waiver expiry processing.

While its waiver lists `pk4-client`, the dev daemon raises the seat's
start card from root's words in the managed inputs file. The file's digest
binds those words to the card. They have not been verified against launch
policy. At define, at the start card and at each recheck the daemon holds a
provider lead's name, build and permission mode to the rest of the file and to
the lead's record. It takes only the classes `ask`, `plan` and `accept-edits`,
and `stand-in`, for which it checks the stand-in's fixed shape instead (see
[the card member](managed-provisioning.md#the-card-member)). The holder and
the starter refuse a start whose egress text or egress revision differs from the
network policy of managed starts. The rest stays root's statement: that a
provider's name and build are the executable's, that the class is that of the
mode, the three launch rules, the definition's revision, the sandbox profile
and its revision, and the budget. Before raising the card
and again at the bind, the daemon checks the waiver it booted with, the
host, the phase and the project's scope. Any other build answers an eligible
request with `policy-unavailable` and raises no card. Approving the window
gives no start grant.
At the boot waiver's deadline, a new request or start is refused with
`waiver-expired`, and a pending card's approval is void. The daemon requests
stops for running leads. A lead that ran on over a planned restart is stopped
earlier if the waiver that it was started under ends earlier. The launcher independently watches the deadline
while it is running with a trusted waiver-uses record.
The desk operations replace the former dev-only root request command.

## S8 owner checklist

S8 is the owner's attended check, performed by hand. It needs the desk
account and hardware keys, a paired phone with a working seat journal,
and recorded trial launches that the owner intends to stop. The release
daemon cannot host this sitting. On the scratch dev build, record any
unavailable step as pending.

Before a project's first live dev start, enroll the project at the home and
finish the agent kit through the provisioning stamp. As root on the scratch
machine, run `/usr/lib/ataniq-devlaunch/ataniqd-devlaunch admin define --project NAME`
once. A fresh verified home snapshot must list this daemon as the holder of
`managed/NAME`. The command prints `NAME/lead: defined`; repeating it over
the same row prints `unchanged`. Select that lead at the desk, then use
`w` for its window and `s` for its start card as below.

1. Log in with an enrolled hardware key from a fresh SSH connection.
   Check the `view tier` header and the selected directory row. Try `v`
   on a recorded launch. Check the live pane if this daemon has released
   the holder. Otherwise expect `View unavailable`.
2. Press `w`. On the phone, compare the code with the desk's fixed code
   row, check the launch and operations, and approve. Verify that the
   desk header changes to `control window open` with an epoch.
3. For a stopped trial lead with a recorded launch, or one awaiting its first launch,
   press `s`. Compare the
   start card's code on the phone with the desk's code row. Check the lead,
   the launch it supersedes or the first-launch wording, and the four groups on the card (definition,
   provider, sandbox and egress, and budget). On the dev build these are
   root's words. The daemon checks the provider's name, build and mode against
   the inputs file, and the holder and the starter check the egress text and its
   revision. Deny the card and check that a start at the desk is refused.
   Continue only for a trial lead you intend to start. Once the request spacing
   allows, press `s` again, compare the new code and approve that card on the
   phone. At the desk press `s` and confirm with `y`. A passing preflight
   allows the home bind and the holder and lead can start. Read the receipt.
   For a lost or uncertain start or stop reply, record the full ID and follow
   [receipt recovery](#recovering-a-lost-reply) in this login. Leave an
   unresolved outcome for operator reconciliation. To check ordinary stop
   on a running trial, use a seat-approved window covering that launch,
   press `x`, check the launch and coordinator count, confirm with `y`
   and read the receipt.
4. With the seat unreachable, brake-stop a recorded running trial from
   the view tier using `b` and `y`. Check the launch, coordinator count and
   receipt. Once settled, check the brake with the home down on a recorded
   running trial intended for that check. Use `r` for a lost or uncertain
   reply and keep any unresolved ID for the operator.
5. With the seat back and a window open, choose **Lock this desk** on
   the phone. Verify the old desk connection ends and a new one cannot
   request a window. Approve the unlock card before the next window test.
6. Drop SSH with a window open. Log in again and verify you return as a
   viewer. Open another window and try a second, independent login for
   the same desk. The daemon must refuse the second control connection
   and close the first connection's window. The first connection can
   still view the directory.
7. Verify that the third hardware key is refused on the owner's desk
   account and that sshd refuses a plain SSH key even with a key line
   for it. Recheck the effective settings and authorized keys with the
   desk account kit. See [The managed desk login](outward-keys.md#the-managed-desk-login).
8. Pending: this step has not been done yet. On the scratch dev build with a
   phase 2 waiver, open a window that lists interrupt on a trial lead that is
   working, press `i` and confirm with `y`. Read the receipt, and record from
   the view how the installed client reacts: at work, at its prompt, and where
   it shows a dialog. Record also what its composer holds after the interrupt
   and, where the desk offers `m`, whether a message is sent afterwards. Check
   that the lead keeps its launch.

## Checks

After `make doctor`, run the broker and build checks:

```sh
sh scripts/go-tool.sh test ./cmd/ataniq-desk/... ./internal/terminalconsole/deskgrid/ ./tests/ -run 'TestN4|DeskImport|DeskBuild'
```
