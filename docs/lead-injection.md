# Lead injection

This guide describes the fenced message injection library, under
`internal/inject`. It is for a contributor who will join it to the holder or
the daemon, and for the owner, who must know what is established and what is
not.

The library is provisional and unqualified. It is built from recorded screens
of two versions of claude and one of codex. No live qualification of this code
has been run.

## What this is

Ataniq sometimes has to put a message into the composer of a lead that runs in
a terminal, and to submit it. Doing that blind can answer an approval dialog,
join the message to the owner's half-typed draft, or send Enter into the wrong
screen. The library puts a message in only when the screen shows that the lead
is idle, and presses Enter only when the screen then shows the message in the
composer. When it cannot tell, it writes nothing of the message, or it leaves the
pasted text where it is and does not press Enter. Before the paste it can also
take its caller's own earlier text out of the composer, where a paste that got no
Enter is still in it. That is switched off for every version (see
[Removing the caller's own text](#removing-the-callers-own-text)).

It is a library only. No daemon, no holder and no command uses it yet, except in
two builds. In a build with the `ataniq_canary` tag, under `--canary`, the
holder delivers one message through the fence and the daemon sends one message
per epoch, with no queue (see [the canary slice guide](canary-slice.md)). In a
build with the `ataniq_devlaunch` tag, the managed holder attaches the
status-report hook to every session, and delivers the daemon's desk sends
through the fence only for a start that its send table takes. That table has
one row, on trial, for the Claude lead of the dev agent kit (see
[The send table](#the-send-table) and
[the lead holder guide](lead-holder.md#in-a-dev-launch-build)). Release builds
contain neither. The scratch-only holder of
[the lead holder guide](lead-holder.md) answers an `inject` request with
`disabled`, and the daemon skeleton of
[the lead daemon guide](lead-daemon.md) has no queue and delivers nothing.
Nothing here starts an agent, opens a terminal or touches a real one. The tests
use recorded screens and a fake session.

The packages are:

| Package | What it does |
| --- | --- |
| `internal/inject/osc7501` | Reads the OSC 7501 status reports of the agents, builds the reply to claude's support query, and keeps the session's last report and its open tasks. |
| `internal/inject/screen` | Reads a text snapshot of the agent's screen: composer, dialog marks, footer and the rest. |
| `internal/inject/title` | Reads the window title of the agent. |
| `internal/inject/idle` | Holds the tested table, and joins the three readings into one classification. |
| `internal/inject` | The fence (`Deliver`) and the interface a holder implements for it. |
| `internal/inject/command` | Message admission and the durable command state machine. |

The queue is meant for the daemon and the fence for the holder, so `command`
and the fence do not import each other. Only a test joins them. The daemon is
to pass the fence result to the command machine as plain values.

## The rules

These are the nine rules, with the place that enforces each.

1. **The daemon is the only injector.** A supervisor or a lead asks the daemon;
   it never reaches a holder. This library does not enforce it, because the
   daemon that holds the queue is not built: `ataniqd` is a read-only skeleton
   (see [the lead daemon guide](lead-daemon.md)), except that canary mode sends
   one message per epoch with no queue. It fixes the shape: `command`
   is for the daemon and `Deliver` is for the holder, and nothing else joins
   them.
2. **A message is data, with a fixed header.** The first line is
   `[ataniq-msg id=<id> from=<from> kind=<kind>]`. `command.HeaderLine` and
   `command.RenderText` make it. `inject.Deliver` refuses a text whose header
   is blank or is not the first line.
3. **`from` is set from the authenticated sender and is never `owner`.** The
   sender is a typed value: `command.Daemon()` renders `ataniq`,
   `command.Supervisor()` renders `supervisor`, `command.Lead(project)` renders
   `lead:<project>`. No constructor gives `owner`. `command.ParseSender`
   refuses `owner` with `ErrOwnerSender`, and so does `command.Restore` for a
   journal that holds it. The owner speaks as the writer of the terminal.
4. **A body that carries the header marker is refused.** `command.CheckBody`,
   called by `Machine.Submit`, refuses it with `forged-header`. The rule is
   wider than "a line that starts with the marker"; see
   [Admission](#admission).
5. **Who may send is a short list, and caps refuse, not drop.**
   `command.EdgeAllowed` and `Machine.Submit` enforce the edges and the caps.
   A refused message is journaled with its reason and the sender.
6. **Ataniq never sends a key to an approval prompt it can see.** `Deliver`
   writes no paste when the report is `blocked` or the screen shows a dialog the
   recognisers read (the first check), and writes no Enter when a dialog is
   there after the paste (the second check). It looks for a dialog before each
   removal key too. A dialog that opens after the last reading before a write is
   not seen; see [Limits](#limits-and-what-is-not-established). The only bytes it
   ever writes are one bracketed paste and, at most once, one carriage return;
   and, before the paste, the removal key of the version, which is empty for every
   version (see [Removing the caller's own text](#removing-the-callers-own-text)).
   `idle.Classifier.Classify` gives
   `blocked` for a `blocked` report or a dialog on the alternate screen,
   whatever else it reads except an ended process, which gives `ended`.
7. **Never write Enter unless the composer is known to be idle and known to
   hold the text.** The second check of `Deliver` (see
   [The fence](#the-fence)).
8. **When the guard cannot tell, the answer is "not idle".** The signals that
   cannot be read give `unknown` in `idle`; a screen no recogniser knows gives
   `Known` false in `screen`; `Deliver` treats every state but `idle` as a
   reason to stop.
9. **Tested versions only.** `versions.Lookup` is the one table (see
   [The tested table](#the-tested-table)). `Deliver` looks the session's runtime
   and version up with `idle.Lookup` before it takes the input lock, and a
   pair that is not in the table gives `untested version` with the session
   untouched. `screen.For` and `title.For` read the same table and know the same
   three pairs and no other. `command` records the refusal as
   `untested-version`.

## The tested table

| Runtime | Version | Spelled also | App name in reports |
| --- | --- | --- | --- |
| claude | 2.1.325 | | `claude-code` |
| codex | 0.169 | 0.169.0 | `codex` |
| claude | 2.1.351 | | `claude-code` |

A row says that a version can be read. Whether a message may be sent to it is a
second question only in the dev launch build: its managed holder also asks the
[send table](#the-send-table), which is apart from this one and has one row, a
candidate for claude 2.1.351. A canary build does not
ask the send table. There a row of this table is all that lets the fence try a
delivery on a version, and only its two checks then decide what is written. For
a live agent with `inject` on, the canary's config takes no `footer_mode` but
`manual` and `auto`, which 2.1.351 never shows, so such a delivery is refused as
not idle. A holder that is given `--expected-mode acceptEdits`, by hand or for a
stand-in, has no such guard. Pass A of the canary run does that: its stand-in
replays two recorded screens of 2.1.351. That shows the plumbing with a stand-in,
not a delivery to the live client.

The table is one variable in `internal/inject/versions`, and `versions.Tested`
returns it; `idle.Tested` returns the same rows. `title.For`, `screen.For` and
`idle.Lookup` all look a runtime and version up there and keep only the rules
of each runtime, so the packages cannot disagree about which versions are
tested (a test checks it). The one thing kept for each version is the grammar of
claude's footer and composer, in `internal/inject/screen/claude.go`. An entry
can also say that its version may be idle with no report (`IdleWithoutReport`,
true for claude 2.1.325 only), and it has a place for the key that removes text
from the composer (`ClearKey`, empty for every version; see
[Removing the caller's own text](#removing-the-callers-own-text)).
Each entry also names its fixture set, the folder of recorded screens under
`internal/inject/screen/testdata`, and the recording files of the titles and
OSC 7501 reports, and a test checks that they exist.
Any other runtime or version is refused. A neighbouring version is not guessed
from: claude 2.1.326 and codex 0.170 are refused.

"Tested" here means two things, and no more. For claude 2.1.351 only the first
holds: no permission dialog of it was recorded and no paste into one was tried,
because the profile it ran with denies a tool call instead of prompting.

- The recognisers were built from recorded screens of these versions, and
  every recorded screen is replayed in the tests with the reading expected for
  it.
- Two attended runs, of claude 2.1.325 and codex 0.169, showed that both agents
  kept an open approval dialog unchanged when a paste arrived with no Enter. The
  claude dialog was a file write, and the codex dialog was a command to run. One
  run for each agent.

The attended runs, and every recorded screen of claude 2.1.325 and codex 0.169,
came from an earlier prototype holder and fence, not from this library, and used
single-line messages only. The screens of claude 2.1.351 came from managed
leads to which no message was sent, and from offline sessions into which keys and
pastes were written without this library's fence.
That prototype is not the `ataniq-holder` of
[the lead holder guide](lead-holder.md), whose injection is a disabled stub
except in a build with the `ataniq_canary` tag, under `--canary`, and in the
managed holder of a build with the `ataniq_devlaunch` tag for a start its send
table takes. Its bridge is new code that has not run against a real agent
either.
This library has never been run against a real agent. See
[Limits](#limits-and-what-is-not-established).

### Adding a version

A new version of a runtime is a table entry, recorded fixtures and a review. It
is not an edit of the packages that read the agent, except that a version of
claude also has its own grammar.

1. Record the screens, window titles and OSC 7501 reports of the new version
   from attended runs, with the screen recorder: a scratch lead whose config
   says `"record_screens": true` writes them, raw, into the `record` folder of
   its runtime folder, one pair in the fixture format for each distinct screen,
   and a sample every 3 seconds of a working screen that never stands still
   (see [Recording screens](scratch-leads.md#recording-screens)). A managed
   lead of the dev launch build records in the same form when root's capture
   switch for its disposable project is on, into a new folder for each launch
   below the project's folder of the recordings folder (see
   [In a dev launch build](lead-holder.md#in-a-dev-launch-build)). Its holder
   answers the status query, so the reports are recorded too. Scrub them by
   hand as [The fixtures](#the-fixtures) says, and delete the folder once the
   fixtures are made: a recording of the login screen holds a login URL and
   code. Put the screens in
   `internal/inject/screen/testdata/<runtime>-<version>/` and the titles and
   reports in the files of `internal/inject/title/testdata` and
   `internal/inject/osc7501/testdata`, with the same kinds of screen the
   coverage test asks of the set.
2. Replay them against the existing rules. Where the new version draws
   something the rules misread, that is a finding to review, with the fixture
   that shows it, before any rule changes. Never edit the rules of a runtime
   for a version that has no fixtures. For claude, add one value to
   `claudeGrammars` in `internal/inject/screen/claude.go`: the footers the
   fixtures show, each with the names of the fixtures, the fewest columns,
   whether a composer that holds something is recorded, and whether the footer
   below such a composer still shows the working state. What is left out gets
   the strict rule. Do not widen the grammar of another
   version. A claude version without a grammar has no recogniser.
3. Add the entry to `internal/inject/versions/versions.go`: runtime, version,
   any other spelling the runtime reports itself with, the app name of its
   reports, its fixture set and its recording files. Leave `IdleWithoutReport`
   out unless the screen alone proves enough: without it `idle` needs a report.
   Leave `ClearKey` out: a new version has no removal key.
   Add its row to the table above. The tests of `versions` check that the fixture folder and the
   recordings exist, and the tests of `title`, `screen` and `idle` that all
   three know the entry.
4. Review the change together with the fixtures. Where the run kit should use
   the version, set `RUNTIME_VERSION` in
   `qualification/canary/run/canary-prepare.sh` to it; a test in `tests/` checks
   that it is a listed version and names that entry's fixture folder.

An entry is never added without its fixtures. Until it is, the version is
untested and stays refused with `untested version`, as every unknown version
does.

## The send table

`internal/inject/sendtable` says to which leads a message may be sent. Only the
managed holder of a dev launch build asks it. A row counts only for a start that
is equal to it in all five parts of its key:

| Part | What it is |
| --- | --- |
| Runtime and version | Those of the lead's inputs. The version must be in the tested table. |
| Permission mode | The mode the lead was started in. |
| Managed settings | The SHA-256 of the managed settings file. |
| Environment | The SHA-256 of the agent's own environment entries (`agent.env`) and of `TERM`, `COLORTERM` and `LANG`: the `NAME=VALUE` entries sorted, joined with a line feed, with one line feed at the end. |

The environment is in the key because it decides what the client draws: without
`CLAUDE_CODE_ACCESSIBILITY=1` the cursor is hidden and the lead never reads idle.
`TZ` is not in it, since it differs by machine and only moves the text of a clock.
The variables that the sandbox profile itself sets are not in it either. The key
does not cover the client's own settings in the lead's home (its editor mode, status
line or theme, for example) or the values of the model and effort arguments, which
may also change what is drawn.

A row is `qualified` or a `candidate`. A candidate is on trial and counts only in
a dev launch build. The table has one row, a candidate: the managed Claude lead
of the dev agent kit, claude 2.1.351 in the mode `acceptEdits`, with the
[dev profile's settings file](../packs/claude/sandbox/dev/2.1.351/README.md) and
the environment the kit writes. A change of that file or of that environment
needs a new row. The profile's second settings file, the
[work settings](../packs/claude/sandbox/dev/2.1.351/README.md#the-work-settings),
has no row, so a lead with it takes no message yet. A row for it needs an attended
check of its own.

The row is per profile, not per project: under a phase 2 waiver every lead that
matches the key counts, the lead of a project the owner keeps included. No code
holds sending to an attended sitting or to a disposable project. The owner's
approval of a control window that allows sending is the only gate. Until the
attended message sitting has passed, no such window is approved for a project the
owner keeps.

What stays refused:

- Every release, canary and owner channel build gets nothing from this table.
- Every other version, permission mode, settings file or environment, a lead
  started before the kit set the visible cursor included, and a launch whose
  capture part was not taken.
- A lead of the row's own kind that works, has a task open, reports an error,
  shows another mode, is narrower than 80 columns, holds text in its composer, or
  rests under a finished line with hours or a weekday (see
  [Why nothing can be sent until a person acts](#why-nothing-can-be-sent-until-a-person-acts)).

One limit is not a refusal. A survey, a notice of a signed-in session or an
indented question above a blank composer is not recorded and reads idle. Until
such a screen is recorded, messages are to be sent in attended sittings only, a rule
for the owner that no code enforces (see
[What must be checked live before use](#what-must-be-checked-live-before-use)).
The removal of the caller's own text stays off, and a message approves nothing.

## Idle classification

`idle.Classifier.Classify` takes the last OSC 7501 status, the screen
snapshot (whose `Title` is the window title), whether the process has ended,
and, for claude, the permission mode the footer must show. It returns one of
five states and the list of signals that said so (`Classification.Signals`, in
the order report, title, screen, process).

The states are `idle`, `working`, `blocked`, `ended` and `unknown`. In this
order, for both runtimes:

1. A process that has ended gives `ended`.
2. A usable report with state `blocked`, or an open dialog on the alternate
   screen, gives `blocked`, whatever else is read. The signals tell a blocked
   report from a dialog.
3. A stale report, a report from another app and a report whose state cannot
   be read give `unknown`. A stale report is one that an unreadable payload
   followed.
4. A screen the recogniser does not know, or a screen that is not the
   alternate screen, gives `unknown`.
5. An open background task gives `working`. Tasks are known from the reports
   that carry an `id` (see [OSC 7501](#osc-7501)). This holds whatever the
   session's own report says, with no report of the session, and while the
   screen hides the state. A task that is `blocked` gives `working`
   too: that is the task's state, not the session's.
6. The rules of the runtime, below.

The report signal says what the session's report says. Its detail adds the
number of open tasks and one id, cut to 16 bytes, for example
`app claude-code; 3 open tasks: b5en3r2bz and 2 more`. It never holds a task's
title or message. With the mark described under [OSC 7501](#osc-7501) the number
has a plus sign: `1+ open tasks`.

The state is `idle` only when every signal required for the runtime says so.
`Classification.ComposerEmpty` is separate: a composer that holds the owner's
draft at an idle prompt is `idle` with `ComposerEmpty` false. The caller checks
emptiness itself.

### claude 2.1.325

| Signal | Role | What it says |
| --- | --- | --- |
| Screen recogniser | Required | The composer at its place, the cursor in it, the footer showing the expected mode, no dialog mark, no background task, no working line. The caller names the mode in `Input.ExpectedMode`; an empty one never matches. |
| OSC 7501 report | Only vetoes | `working` gives `working`; `error` and `clear` give `unknown`; `idle`, `done` or no report at all leave the screen's answer. With an open task each of these gives `working`. |
| Window title | Only vetoes | A busy glyph gives `working`. The glyph `✳` proves nothing: it shows both when idle and at an approval prompt. |

A busy title, a working line or a background task gives `working`. With the
holder answering claude's query, claude 2.1.325 showed no glyph in its title
even while working, so the claude title will rarely veto anything. Nothing may
count on it.

When a collapsed paste is in the composer, claude's footer says "paste again to
expand" and shows neither the working hint, nor the shell count, nor a mode.
The screen reading then has `StateHidden` true, and the state comes from the
report: with no open task it is `idle` only with an `idle` or `done` report, and
otherwise `unknown`. That `idle` sets `Classification.ReportOnly`: it rests on
the report alone and does not rule out a background task that no report showed.
claude 2.1.325 was recorded with no report of a task. Two readings of the fence
may accept it. The check after its own paste may, and then only for the text it
pasted: with a pasted-text marker that was not there before the paste, or with the
message in a composer that was empty before it, and nothing beside either. A look
before a removal key may, and then only over the caller's own text (see
[Removing the caller's own text](#removing-the-callers-own-text)). Every other
consumer (a status, a notice, the check before a paste) must treat `ReportOnly` as
not idle.

### claude 2.1.351

The signals and the vetoes are those of 2.1.325. The screens differ, and three
sets of them are recorded. By default this version draws its own cursor and hides
the terminal's: so it is on every screen of the first set, from a managed lead. The
other two sets come from sessions started with `CLAUDE_CODE_ACCESSIBILITY=1`, which
keeps the terminal's cursor visible. One is of a managed lead started with the agent
kit's environment: at rest after a long turn and after an interrupted one, and at
work, also with a background shell and after a background agent was started. The
other was recorded offline: no login, a made-up key and no network, so no turn ever
succeeded. The visible cursor stays visible in a menu too, so for this version it
proves little. Its reading is therefore stricter:

- **Footer.** Only these whole lines are known, each from a recorded screen. All
  but the last give the mode `acceptEdits`:

  | Footer line | Says |
  | --- | --- |
  | `⏵⏵ accept edits on (shift+tab to cycle)` | no working hint and no shell count |
  | `⏵⏵ accept edits on (shift+tab to cycle) · ← for agents` | the same; known only over a composer that holds nothing |
  | `⏵⏵ accept edits on (shift+tab to cycle) · esc to interrupt` | working |
  | `⏵⏵ accept edits on (shift+tab to cycle) · esc to interrupt · ← for agents` | working |
  | `⏵⏵ accept edits on · 1 shell · esc to interrupt · ↓ to manage` | working, with a background task |
  | `⏵⏵ accept edits on · 1 shell · esc to interrupt · ← for agents · ↓ to manage` | working, with a background task |
  | `⏵⏵ accept edits on · /tasks to see subagents · esc to interrupt` | working; nothing of a background task, because the line stays for a while after the agent has ended |
  | `paste again to expand` | nothing, as for 2.1.325; known only with the pasted-text marker in the composer |

  Any other line makes the screen unknown: another part, order or shell count,
  the notice `ctrl+c again to exit`, and the lines of the manual and plan modes,
  which were recorded and are left unknown. A resting line with a shell count or
  with `/tasks` is not recorded, so it is unknown too. 2.1.325 does not know the
  accept-edits lines, and this version does not know the mode lines of 2.1.325.
- **Composer.** Text on one, two and three rows, blanks, a collapsed paste
  (`[Pasted text #N +M lines]`) and the faint hints of an empty composer were
  recorded and are read as for 2.1.325. A paste of three lines was shown as text
  and one of six lines as the marker. Text on more rows is read too, by the same
  rules, and is not recorded.
- **The hidden working state.** As soon as the composer holds anything, blanks
  included, the working hint and the agents hint leave the footer, also while the
  client works. The footer is then the resting line to the letter. A shell count
  was not recorded over such a composer, and is taken to leave it as well. So
  `StateHidden` is true for every composer that holds something: text, a second
  row, a paste, or blanks with the visible cursor in the composer but not at its
  first input column. The working line, below, can still show that the client
  works; that it is not there proves nothing. An `idle` there has `ReportOnly`
  true and needs a usable
  `idle` or `done` report. The mode is still shown, except under the paste footer,
  and must be the expected one. The first check of the fence refuses such an
  idle. The second check meets it after every paste, and accepts it with the
  message or a new marker alone in the composer (see [The fence](#the-fence)). A
  look before a removal key meets it too, and accepts it over the caller's own
  text.
- **The working line.** A client that works draws a line above the composer, on
  every recorded screen, also over a filled composer:
  `✽ Marinating… (2s · ↓ 142 tokens)`, or
  `✻ Connection refused — … · retrying in 1s · attempt 3/10`, wrapped onto an
  indented row. So the last block of rows above the composer is read. When it
  starts at the first column with one of the signs `·`, `✢`, `✳`, `✶`, `✻`, `✽`
  and the ASCII `*`, the client works. Blank rows and the hint at the right edge may
  follow the block, and a menu that touches the composer is passed over. One form is
  taken for rest, by its shape and with any verb, alone on its row:
  `✻ Baked for 31s · done 11:17 AM`, and after a longer turn with 1 to 59 minutes
  before the seconds, `✻ Cogitated for 10m 53s · done 2:32 PM`. Every other form
  counts as working, so the line can only make a screen less idle: also one with
  hours, and one with a weekday before the clock, which was recorded only further
  up, over an older turn. The recorded interrupted turn left no such line. The fence
  of the canary build takes the finished line with minutes for rest too, and that
  build does not ask the send table.

  Over a composer that holds something, this line and the report are all that stop
  the Enter. So there every row of the bottom window (20 rows) counts, not the last
  block alone: any row above the composer that starts at the first column with a
  sign means that the client works, also with a tool line or an indented block
  printed below it. Every recorded screen has the working line last, so this is a
  precaution. The finished lines of older turns stay on the screen and are passed
  over, in the forms above and with a weekday before the clock. Over an empty
  composer the last block alone decides.

  All of this holds for 2.1.351 only. 2.1.325 is read without this line, because its
  footer shows the state, and no screen of it was recorded that works over a filled
  composer.
- **Menus.** Settings, help and the model picker have no rule line directly above
  the last row, so their screens are unknown. The two start questions (the folder,
  a key in the environment) are not on the alternate screen and are unknown too.
  They show none of the dialog marks of 2.1.325. The menus of commands and of
  file names open above the composer and leave it in place. Their rows are not
  read. What is read is the composer. With a typed `/` in it, it is not empty and
  holds no message, so nothing is pasted and no Enter is written. During the menus
  and panels the session's report stays `idle`: the screen is what refuses them.
  A menu that the pasted message itself opens is not refused; see "A menu that a
  paste opens" under [Limits](#limits-and-what-is-not-established).
- **Width.** A screen of fewer than 80 columns, the width of every recorded one,
  is unknown. A working footer that is cut at the right edge can be the resting
  line to the letter.
- **Report.** `idle` needs a usable report `idle` or `done` of the session. No
  report at all gives `unknown`. After a turn that failed the report stays
  `error`, so the lead is `unknown` until its next turn.

In one case the composer and the footer say nothing at all: blanks typed while
the client works, with the cursor then moved back to the first input column. They
are those of an empty composer at rest, and `StateHidden` is false. The working
line refuses it, and so does the report, which says `working`.

Not recorded for this version: a permission dialog, a survey, the notices of a
signed-in session, a managed lead at rest before its first turn, and one at rest
with a task still open. A survey, a notice or an indented question above a blank
composer would read idle (see "Something above the composer" under
[Limits](#limits-and-what-is-not-established)).
The dialog marks of 2.1.325 are looked for on its screens as well, but they
probably do not fit its permission dialog: the start questions of this version end
in the lower-case line `enter to confirm · esc to cancel`, and the mark is
`Esc to cancel`. Such a dialog would read as an unknown screen, and the lead as
`unknown` and not `blocked`, unless the report says `blocked`. Nothing is written
in either case. [The send table](#the-send-table) has one row for this version, a
candidate that counts only in a dev launch build. No canary run
delivers to its live client. Pass A is no such run: it takes two recorded
screens of this version through the fence with a stand-in.

#### Why nothing can be sent until a person acts

A lead of this version that works, or that has a background task open, can take a
message later without help. In these states it cannot until a person acts at the
lead. The fence refuses each of them as `not idle` before the paste, so nothing
is sent: no paste and no Enter.

- **An error report after a failed turn.** The report stays `error`, which reads as
  `unknown`, until a person starts the next turn.
- **A paste that was not submitted.** It stays in the composer. The composer is not
  empty until a person submits or deletes the text, or the lead is started again.
  A later call can take its caller's own text out, but only on a version with a
  removal key, and none has one yet (see
  [Removing the caller's own text](#removing-the-callers-own-text)).
- **A screen of fewer than 80 columns.** It is unknown until it is made wider.
- **A finished line in a form that is not taken for rest.** After a turn of an hour
  or more, or with a weekday before the clock, it reads as `working` until
  something else stands below it. If the next turn ends in such a line too, the
  lead reads as `working` again.

An open task that never closes is under
[Limits](#limits-and-what-is-not-established).

### codex 0.169

| Signal | Role | What it says |
| --- | --- | --- |
| OSC 7501 report | Required | App `codex`. `idle` or `done` says idle, `working` says working, `blocked` says blocked. No report, `clear`, `error` and another app give `unknown`. With an open task each of these gives `working`, except `blocked` and another app. |
| Window title | Required to agree | Neither a busy glyph (a braille spinner, or a leading symbol that was not recorded) nor the words `Action Required`. |
| Screen recogniser | Required to agree | The composer, the cursor in it, no dialog, no working line. |

When the report says idle and the title or the screen says otherwise, the
state is `unknown`, not the other signal's state (a report of `idle` with
`Action Required` in the title is `unknown`, and so is one with no composer, or
with the cursor outside it). A `working` report gives
`working` once the screen is a known one on the alternate screen.

### Unknown screens

A screen is unknown when the recogniser cannot place it. That includes an empty
screen, one smaller than 20 columns by 5 rows or larger than 500 by 200, text that is not valid UTF-8 or holds a
control character, a row wider than the screen, and a layout the recorded
screens do not show. An unknown screen gives `unknown` and nothing is written.

## OSC 7501

OSC 7501 is a private escape sequence: `ESC ] 7501 ;` then a payload, ended by
BEL or `ESC \`. The agent writes it, so every byte is untrusted. `osc7501.Parse`
reads at most 4096 bytes and 32 fields, refuses what it cannot read exactly,
and never guesses.

A payload is either a query (it starts with `?`) or a report. A report is
fields separated by `:`, each `key=value`, with no key twice. `state` is
required: `idle`, `working`, `done`, `blocked`, `error` or `clear`. `app`,
`kind` and `id` are tokens of letters, digits, `-` and `_` up to 64 bytes; a
report in which one of them is empty or anything else is unreadable. `msg` and
`title` are base64 of valid UTF-8, decoded with control and bidirectional
characters replaced and cut to 1024 bytes. Other keys are ignored and counted.

`id` names a background task of the agent. A report with an `id` is about that
task; a report without one is about the session.

The report forms recorded from the two agents:

| Agent | Payloads recorded |
| --- | --- |
| claude 2.1.325 | `state=idle:app=claude-code`, `state=working:app=claude-code`, `state=done:app=claude-code`, `state=blocked:app=claude-code:kind=permission:msg=<base64>`, `state=clear` |
| claude 2.1.351 | `state=idle:app=claude-code`, `state=working:app=claude-code`, `state=working:app=claude-code:msg=<base64>`, `state=done:app=claude-code`, `state=error:app=claude-code:msg=<base64>` (a turn failed), `state=blocked:app=claude-code:kind=permission:msg=<base64>` (the start question about the folder), `state=clear` (also when that question ends), `state=working:app=claude-code:id=b5en3r2bz:title=<base64>` (a task opens, here a background shell; a background agent reports in the same form, with its own id and title), `state=clear:id=b5en3r2bz` (it closes, with no app; an agent's too) |
| codex 0.169 | `state=idle:app=codex`, `state=working:app=codex`, `state=done:app=codex`, `state=blocked:app=codex:kind=permission`, `state=clear` |

`state=clear` has no app. The tracker keeps it as the last report.

`osc7501.Tracker` remembers the last valid report of the session, the last one
without an `id`. `Tracker.Status` returns it with `Has` (a valid report arrived)
and `Stale` (an unreadable payload arrived after the last valid one, or with
none). A stale report is not the agent's state, and the classifier never treats
it as one.

A valid report with an `id` changes none of these. It only opens or closes that
task, and the tracker keeps the ids of the open tasks:

- `working`, `blocked` and `error` open the task. `done`, `idle` and `clear`
  close it. A repeat, or a close of an unknown `id`, changes nothing. The app is
  not looked at, because a close comes without one.
- No report of the session closes a task, `clear` included.
- The tracker follows at most 32 open tasks. One more sets a mark that stays for
  the life of the tracker, because the close of that task cannot be matched.
- An unreadable payload with an `id` field sets the same mark, whatever its state
  or its `id`: it may have opened a task, and the next report of the session
  clears `Stale`. All of the payload is searched for the field, also past the
  limits above.

`Status` carries the number of open tasks (`OpenTasks`), their sorted ids
(`TaskIDs`) and the mark (`TasksUncertain`). With the mark a task that is not
named may be open, so `OpenTasks` is at least 1.

A failing background task has not been recorded yet, so that `error` opens a
task is provisional. `clear` is the only close that was recorded. That `done` and
`idle` with an `id` close a task is an assumption, and in the unsafe direction: if
such a task goes on, the lead can read `idle` while it runs. A recording has to
confirm it. What an open task that never closes does is under
[Limits](#limits-and-what-is-not-established).

### The query reply

claude asks first whether the terminal supports OSC 7501, by sending the query
`ESC ] 7501 ; ?` and then a DA1 query (`ESC [ c`) as a sentinel. In the attended
runs claude 2.1.325 reported once the reply to the query reached it before the
reply to DA1. The holder must answer:

```text
ESC ] 7501 ; ? ESC \
```

`osc7501.Reply(payload)` returns those bytes (`osc7501.QueryReply`) for a
query payload and `false` for anything else. The holder calls it from its
emulator's OSC 7501 handler, while the emulator is parsing the query, and
writes the bytes at once, so that they are queued ahead of the reply the
emulator makes to the DA1 that follows. A reply written later from another
goroutine can lose the race, and claude then does not report.

The reply is also a write to the agent, and the agent decides when a query
comes. So it must travel the same serialised input path as every other write,
under the lock order described in
[The holder-facing interface](#the-holder-facing-interface). A reply must
never fall inside the paste or between the second reading and the Enter. A
reply that the `Settle` after the paste causes does land between the paste and
the Enter, and that is allowed.

## The screen recognisers

`screen.For(runtime, version)` returns the recogniser for one tested pair.
`Recogniser.Read(Snapshot)` is pure: the same snapshot always gives the same
`Reading`. A `Snapshot` has the text of the screen, its size, the cursor, the
alternate-screen flag, the title, and the faint spans.

A `Reading` says whether it is `Known`, and then what it saw:

- **Composer.** claude: a box between two full-width rules of `─`, with the
  prompt glyph `❯` and, below the lower rule, the footer as the last row.
  codex: a prompt row that starts with `› `, a blank row above it, and the
  status rows below. The reading says where the cursor is (`CursorInComposer`)
  and what the composer holds (`ComposerText`).
- **Empty composer.** `ComposerEmpty` is true when the composer holds nothing
  with the cursor at its first input column, or only the runtime's hint in
  faint style. A consumer tests `ComposerEmpty` and never
  `ComposerText == ""`.
- **Placeholder and faint text.** Both agents draw a hint in an empty composer
  in faint style, in characters an owner could type: codex's "Ask Codex to do
  anything", and claude's suggestions and the ghost of the last prompt. Plain
  text cannot tell a hint from typed text. So the composer counts as empty
  with a hint only when every character of the hint is faint and the cursor is
  on the first one. For codex the hint must also be exactly the recorded text;
  claude's ghost text is the last prompt and cannot be pinned. `Placeholder`
  says that the hint case applied.
- **Dialog marks.** Looked for only in the bottom rows (20), and only at the
  start of a row. For claude the start of a row is after at most one blank, and
  `Esc to cancel` is also found at the start of any segment of a row after a
  middle dot (` · `). For codex the text marks are accepted after up to two
  leading blanks. claude: `Esc to cancel`, `Do you want to`, and a numbered
  choice that starts with `❯`. codex: `Press enter to confirm`, `Would you like
  to`, and a numbered choice that starts with `›`. A dialog replaces the
  composer: `Dialog` is true and `Composer` false.
- **Background task.** claude only: a shell count in the footer, or a status
  line ending in "shells still running".
- **Working.** claude's footer hint `esc to interrupt`, and codex's working row
  ("Working (... esc to interrupt)").
- **Footer mode.** claude's footer, by version: the recorded modes of 2.1.325
  are manual (`manual mode on`) and auto (`auto mode on (shift+tab to cycle)`),
  and the one read for 2.1.351 is `acceptEdits` (see
  [claude 2.1.351](#claude-21351)).
  Any other footer makes the screen unknown.
- **Pasted-text marker.** `[Pasted text #` for claude and `[Pasted Content` for
  codex, in the composer. `PastedMarker` says it is there.
- **What a removal needs.** For claude, how many rows the composer has
  (`ComposerRows`), the column behind its last character (`TextEnd`), and whether
  the cursor is at the end of the text (`CursorAtEnd`) or how many columns behind it
  (`CursorPast`). Rows are measured in cells. Where the width of a row is not sure,
  the reading gives no end. `HoldsOnly` and `HoldsStartOf` compare the composer with
  a text or a beginning of it, `BlanksBehind` gives the blanks the text has behind
  that beginning, and `PastedLines` the number of lines that claude's marker shows.
- **The hidden state.** `StateHidden` is true under claude's footer "paste again
  to expand", shown while a collapsed paste is in the composer, and for 2.1.351
  with any composer that holds something. `Working` and the shell count are then
  not observed, and the consumer takes the working state from the report.

The text of a screen is controlled by the agent. Prose of an answer that wraps
into the bottom rows can at worst make a screen look like a dialog, which is the
safe direction: a screen then looks less idle, never more.

### What the holder must fill

The holder must fill `Snapshot.Faint` on every snapshot, from the faint (SGR 2)
attribute of the emulator's cells. The offsets count characters in the row of
`Text`, not cells (`screen.Span`). With `Faint` left empty, a composer that
shows a hint reads as holding text, so nothing would ever be injected into
codex. This fails safe, but it makes the library useless.

### The fixtures

The fixtures are recorded screens, scrubbed, in
`internal/inject/screen/testdata/<runtime>-<version>/`. Each is a pair: a
`<name>.txt` with the screen text and a `<name>.json` with the size, the
cursor, the alternate-screen flag, the title, the faint spans, a description,
where it was recorded, and the expected reading (`want`). They come from
attended runs of the agents, made with the earlier prototype holder and fence
and not with this library: where a fixture's description says "the fence
pasted", it means that prototype, not `Deliver`. The set of claude 2.1.351 is
different. Twenty screens come from the capture of managed leads of the dev
launch build in a disposable project, all over a blank composer: the nine named
`accept-` with a hidden cursor, the eleven named `visible-` with a visible one. The
ones named `offline-` were recorded offline, through the holder's
own session, pane and recorder, with a visible cursor: composers that hold
something, removals of a text with Ctrl+U, menus, notices and the start questions,
but no permission dialog.
`internal/inject/osc7501/testdata` and
`internal/inject/title/testdata` hold the recorded report payloads and titles in
the same way. A home path in a fixture must be the placeholder user's, and a test
fails on any other. A session id in a screen fixture must be one of the
placeholders in `placeholderIDs` (`internal/inject/screen/replay_test.go`), and
the recorded report payloads and titles may hold none; a test in each folder
fails on any other.

To add a fixture:

1. Scrub the recorded screen (home paths and session ids) and copy it to
   `<name>.txt` in the folder of its runtime and version.
2. Write `<name>.json` with the snapshot values, a description and the source.
3. Run the replay once with `-update` to fill `want`, for example
   `sh scripts/go-tool.sh test ./internal/inject/screen/ -run TestReplay -update`,
   and read the diff. `-update` writes whatever the code reads now.
4. Add a row for it to `replayWant` in `internal/inject/idle/replay_test.go`,
   which holds the classification each fixture must give. The `idle` tests read
   the same files and fail on a fixture without a row. A screen whose idle rests on
   the report alone also needs a row in `replayExtras` there.
5. For a claude composer, add a row to `recordedEnds` in
   `internal/inject/screen/clear_test.go`: its number of rows, and whether the
   cursor is at the end. When the cursor stands behind blanks, add their number to
   `recordedPast`. When the composer holds one marker alone, add its lines to
   `TestPastedLines`. The fixture does not store these facts, and a test fails when
   one is missing.
6. For a screen of claude 2.1.351 recorded offline, start its name with `offline-`
   and write its reading into `TestOfflineFixtures351`
   (`internal/inject/screen/built_test.go`). For one of a managed lead with a
   visible cursor, start the name with `visible-` and write the reading into
   `TestVisibleFixtures351` there. One at rest is also named in
   `TestVisibleScreens351` and `resting` (`internal/inject/idle/replay_test.go`).

A recorded removal is a series of fixtures: the composer with the whole text, and
the screen after each Ctrl+U, down to the empty composer. The recorded ones are
named `offline-clear-` and what they show, then `-1`, `-2` and so on for the number
of keys. Two series can share a screen. Add the series, with its text, to one of
the tables in `internal/inject/clear_test.go`: `recordedClears`, `recordedBlanks`
for a text with blanks at the end of a row, or `recordedLongWords`. The tests then
run the removal over these screens, and hold that the fake client's Ctrl+U gives
the same rows, text and cursor after each key. A version needs such series before
it can have a removal key (see
[Removing the caller's own text](#removing-the-callers-own-text)).

The coverage test fails if the set loses a kind of screen it was written from
(an empty composer, a hint, a dialog, a working screen, a background shell, a
collapsed paste, a pasted header, and so on).

## The fence

`inject.Deliver(ctx, session, Message{Text, Header}, Options)` makes one
attempt to put one message into one session. It never waits for the lead to
become idle, never retries and never sleeps. It cleans up nothing but its caller's
own earlier text, and that only when the caller asks for it and the version has a
key (see [Removing the caller's own text](#removing-the-callers-own-text)). Every
wait is a `Settle` call of the holder, or the wait for the input lock. The deadline
it was given cuts each `Settle`; only the context bounds the wait for the lock (see
below).

`Options.Deadline` is required. The daemon always sets it, shorter than
`command.Limits.FenceTimeout`. It does not bound the wait for the input lock:
only the context does. The daemon passes a context with the same deadline
(`context.WithDeadline`); otherwise the wait can outlast `FenceTimeout`, and the
command becomes `uncertain` with `no-fence-result`. Nothing is written after
the deadline, so that failure is safe, but an operator has to act. A zero value is refused with the outcome `not
idle`, the detail "no deadline given" and nothing written. That check comes
after the table, so an untested version is still reported as `untested
version`.

Two exits come before the lock. A session that is nil gives `died`, with
nothing written. A context that has already ended, or a deadline that has
already passed, gives `not idle` with nothing written and no lock taken.

The steps, in order:

1. **The text rule.** Valid UTF-8; printable characters and newlines only; 1 to
   4096 bytes; a header that is not blank and equals the first line. Otherwise
   the outcome is `refused text` and the session is not touched.
2. **The table.** The runtime and version must be in the tested table.
   Otherwise `untested version`, and no lock is taken.
3. **Lock and settle.** With the input lock held, `Settle` with no minimum, a
   50 ms quiet and at most 1 s. If it does not drain, the outcome is `not idle`.
   Every maximum is cut to the time left before the deadline. When less than the
   minimum or the quiet is left, the fence does not settle: `not idle` before
   the paste (nothing of the message written), `not submitted` after it. So a large
   `Timing` value cannot hold the lock, and the writer's keys, past the deadline.
   With `Options.Removal` the removal of the caller's own text follows here, before
   the first check (see
   [Removing the caller's own text](#removing-the-callers-own-text)).
4. **The first check**, in one `Frozen` call. All of these must hold:
   - the session has not ended;
   - the parser is at ground, no synchronized-output frame (mode 2026) is
     open, and bracketed paste is on;
   - the classification is `idle`; a `blocked` classification, from the report
     or from a dialog on the screen, gives the outcome `blocked` instead of
     `not idle`;
   - the composer is empty with the cursor in it, with no pasted-text marker,
     and the screen does not hide the state; an idle that rests on the report
     alone (`ReportOnly`) is refused here;
   - the writer has typed nothing for 2 s, and the screen has not changed for
     300 ms;
   - the context is alive and the deadline has not passed, and, read last,
     directly before the write, `View.Pending` is false (output is waiting
     that the emulator has not applied, so the screen just read is not the
     agent's screen).

   If all hold, the paste is written inside this same call, as one write:
   `ESC [ 200 ~`, the text with each newline as a carriage return, `ESC [ 201 ~`.
5. **Settle after the paste.** At least 150 ms, 50 ms quiet, at most 1 s (cut as
   in step 3). If it does not drain, the outcome is `not submitted`.
6. **The second check**, in one `Frozen` call. The session has not ended; the
   parser is at ground with no frame open and bracketed paste still on; the
   classification is `idle` again; the composer is on screen with the cursor
   in it; the composer holds the message and nothing else, compared without
   blanks and line breaks, or one pasted-text marker and nothing else where there
   was none before the paste; an idle that rests on the report alone is
   accepted only with that new marker, or with the message in a composer that the
   first check read as empty; and the deadline has not passed and,
   read last, `View.Pending` is false. If all hold, a carriage return is
   written, as its own write, inside this same call. Otherwise nothing is
   written, the outcome is `not submitted`, and the paste stays where it is.
7. **Release.** The lock is released, and the holder delivers the writer's
   held input.

Each function the fence gives the holder (the lock function, the two checks and
each look of a removal) is run at most once. A removal looks more than once, each
time with a function of its own. A holder that runs one a second time gets nothing
more written, and the result is `died` with `Written` `unknown`, whatever the first
run concluded.

The timing values are those of `inject.DefaultTiming()`:

| Value | Default |
| --- | --- |
| Owner quiet | 2 s |
| Screen quiet | 300 ms |
| Check quiet (every `Settle`) | 50 ms |
| First settle, longest | 1 s |
| Settle after the paste | at least 150 ms, at most 1 s |

Each `Timing` field defaults on its own: a zero field takes its default and the
others keep their values. The three quiet values and the minimum after the
paste have a floor at the values above, and a smaller one is raised to it. The
two maxima may be lower, since a lower maximum only makes a `Settle` give up
sooner; a maximum is not below the quiet that ends its `Settle`, and the
maximum after the paste is not below its minimum. The 1 s maximum for the first
settle is this package's choice.

What the fence never does: it never writes a key into a dialog it has read, never
writes anything but the paste, one Enter and, before the paste, the removal key of
the version, never writes the Enter without a second check that passed, never
writes after the deadline and never retries. It never takes back its own paste of
this call, and never removes text that it does not read as its caller's. The
context ending, or the deadline passing, gives `not idle` before the paste and
`not submitted` after it. An error of the session or of a write gives `died`, with
`Written` as `nothing` when no paste was attempted and `unknown` after one was.

The outcome `submitted` is not delivery. It says that the paste and the Enter
were written while the screen showed an idle composer that held the message or
its marker.
Only the agent's conversation file can show that the agent took the message.

A `Result` carries `Written`, `Outcome`, `State`, both readings (`Before` and
`After`) and a short `Detail`, and what a removal needs (`Keys`, `HeldText` and
`Pasted`; see [Removing the caller's own text](#removing-the-callers-own-text)).
When a removal ended the fence before the first check, `Before` is the last look
at the composer. A `Reading` carries the classification, the signals,
`ReportOnly`, the parser state, the quiet times, the report, the screen reading
and the conditions that failed. `Result.Readings()` renders one bounded line of
fixed words and short tokens, with the number of removal keys when there was
one. It never holds the message, the owner's draft or a line the agent drew.
Each reading ends with the shape of the screen, after its failed conditions,
numbers and flags only: `screen WxH alt B cursor X,Y last-row N` (the size, the
alternate-screen flag, the cursor column and row, and the zero-based index of
the last row that holds anything, -1 for a blank screen). When the screen is not
one the recogniser knows, the composer part reads `composer not read` in place
of the composer, empty, cursor, header and marker values, which would otherwise
read as a composer that holds text. The whole result detail is cut to its first
512 bytes on the wire, with no mark that anything was cut. The shape sits last
in each reading, after `failed:`, so the conditions that decided the result are
the last to be cut, and the second check's reading, which comes after the first,
is usually cut. The daemon maps a `Result` to the command machine's
`FenceResult` in a few lines. The spellings match, and a test fails if they
drift:

```go
res := inject.Deliver(ctx, session, inject.Message{Text: d.Text, Header: d.Header}, opts)
update, err := machine.RecordFence(d.ID, command.FenceResult{
	Written:  command.Written(res.Written),
	Outcome:  command.FenceOutcome(res.Outcome),
	Readings: res.Readings(),
}, now)
```

Here `d` is the `command.Dispatch` that `BeginDispatch` returned before the
fence ran.

### Removing the caller's own text

A paste that got no Enter stays in the composer, and the first check then refuses
every later message. The same happens when the client puts an interrupted message
back. With `Options.Removal` the fence may take such a text out before it pastes a
new message.

This is switched off. The removal needs the key of the version (`ClearKey` in
`internal/inject/versions`), and that key is empty for every version. Without a
key the fence only looks at the composer and writes no removal key.

What the caller gives, and what it gets back:

| Field | What it is |
| --- | --- |
| `Options.Removal` | The caller's last paste: its text, whether it was seen as one marker alone and with how many lines, and whether a removal of it stopped half way (`Begun`). Nil asks for no removal. The fence is then the one without it, call for call. |
| `Result.Pasted` | What the caller must give the next call as its `Removal`. After an attempted paste it is this message, whatever the outcome was. Without one it is what the caller gave, with `Begun` set once a key was written. It is zero when a removal had begun and the composer was then read as empty. Without `Options.Removal`, and without a paste, it is zero too, and what the caller remembered before still holds. |
| `Result.Keys` | How many removal keys were attempted, a failed one included. They are no part of the message, so `Written` does not count them: `nothing` can come with keys. |
| `Result.HeldText` | True when no key was written because the composer holds text that is not removed: it is not the caller's, or the version has no key. The outcome is then `not idle`, with the detail "the composer holds text that is not removed". A lead that works, shows a dialog or cannot be read gives its usual result, with `HeldText` false. So does a look whose reading may be out of date: the screen changed too recently, output is not yet read, or the call was cancelled or its deadline passed. The detail then names that reason. |

`Result.Pasted` holds the text of the message, so it is not for a journal, a log
or a notice. A `Result` or a `Removal` printed with package `fmt` shows only the
length of the text.

The removal comes after the first settle and before the first check. The fence
looks at the composer in one `Frozen` call. An empty composer needs no key, and
the first check follows. Otherwise the look writes one removal key, Ctrl+U, inside
the same call, when all of these hold:

- the session has not ended, the parser is at ground, no frame is open and
  bracketed paste is on;
- the classification is `idle`, and the screen shows neither a turn nor a
  background task. An idle that rests on the report alone is enough here, because
  a filled composer can hide the state;
- the composer holds the caller's text and nothing else, or the caller's marker
  and nothing else. Once a removal has begun, in this call or an earlier one, a
  beginning of the text or blank rows alone count too;
- the version has a key, and the composer has at most 12 rows;
- the cursor stands where the caller's text puts it (see below);
- the writer has typed nothing for 2 s. Before the first key the screen must also
  have been unchanged for 300 ms;
- the last two keys did not both leave the composer as it was;
- fewer than 24 keys were written, the first of them less than 4 s ago;
- the context is alive, at least 4 s are left before the deadline and, read last,
  `View.Pending` is false.

After a key the fence settles for at least 50 ms and looks again. When the
composer is then empty it settles once more, for at least the screen quiet, and
the first check runs unchanged. So the paste still goes only into an empty
composer, on a screen that shows the state.

When a condition fails, the fence ends as `not idle`, or as `blocked`, and nothing
of the message is written. What the keys took out stays out, and the next call
goes on from there. An error of a key's write, or of the session after a key and
before the paste, gives `died` with `Written` `nothing`.

**The cursor and the blanks.** The screen does not show blanks at the end of a
row. Only the cursor does. It must stand behind the last character by as many
columns as the caller's text has blanks at that place, so one more blank, typed by
a person, stops the removal. The composer leaves two columns free at the right
edge. Blanks that do not fit before them have an empty row of their own, with the
cursor at its beginning, and their number cannot be seen there. A line break of
the text makes an empty row too. There may be no more empty rows than the text
explains. With a marker, or with blank rows alone, the cursor must be at the end.

**The marker.** A collapsed paste shows a marker in place of its text. It is the
caller's only when the second check of the call that pasted it saw one marker
alone, and the marker now shows the same number of lines. The marker's own number
is not compared, because the client puts the same paste back under another one. A
marker that no second check saw is not the caller's, and neither is one of codex,
which counts characters.

**What cannot be told apart.** The text is compared without blanks and line
breaks, and the comparison does not say who put it there. These count as the
caller's: the same text typed by a person, the marker of another paste with the
same number of lines and, once a removal has begun, typed characters that begin
the text.

**Which text was removed.** The holder's event log does not name it. The answer's
`inject` event says how many keys were written (its state ends in `_keys-` and the
number), but its message ID and digest are those of the new message (see
[Evidence](lead-holder.md#evidence)). An event has no field for a second digest. To
find the removed text, start at the `started` event of that delivery and go back in
the log of the same launch:

- Take the last `inject` event before it whose state begins with `written-partial`,
  `written-whole` or `written-unknown`. Its message ID and digest are those of the
  text that the holder took for its own.
- Pass over every event whose state begins with `written-nothing`, with keys or
  without. That message was never pasted.
- After `written-unknown` a paste is not certain. When a `late-` event of the same
  message follows it, that one counts in its place.

The log keeps one older file, `events.jsonl.1`, so the event may be there, or gone in
a long launch. The digest says what the holder pasted, not who typed what the
composer then held (see "What cannot be told apart" above).

**How a version gets a key.** No version has one yet. Before one gets it, the
removal must be shown in an attended trial with that version. The key is set only
together with recorded screens of the removal on that version, and a review (see
[The fixtures](#the-fixtures)). Such screens exist for claude 2.1.351 only,
recorded offline. The one key an entry may have is one Ctrl+U, for claude. An
entry with any other key is not found, and its version is then untested. Tests of
`internal/inject/versions` and `internal/inject` hold that every key is empty, so
setting one is a deliberate change of those tests.

The managed holder of a dev launch build asks for the removal (see
[In a dev launch build](lead-holder.md#in-a-dev-launch-build)). The canary's
holder does not.

## The holder-facing interface

The holder owns the PTY and the emulator. It implements three interfaces,
which are in `internal/inject/session.go` and whose comments are written for
the author of a holder.

- **`Session`**: `Runtime()` returns the runtime and version as the holder
  found them, for example `claude` and `2.1.325`. `WithInputLock(ctx, fn)`
  takes the input lock, runs `fn` and releases the lock. It returns an error
  without running `fn` when it cannot take the lock or the context ends first.
- **`Locked`**: the lock, held. `Settle(ctx, min, quiet, max)` reads the PTY
  until it would block, applies everything to the emulator, writes the replies
  that causes, and waits until `quiet` has passed with no new output, for at
  least `min` and at most `max`. It returns `drained` false when `max` ended the
  wait with output still arriving. An error from the context ending must wrap
  `ctx.Err()`. `Frozen(deadline, fn)` runs `fn` once, on the calling goroutine,
  with no output applied to the emulator while it runs, and passes it a `View`
  and a `write` function. `deadline` is the fence's `Options.Deadline`. `write`
  is one write call to the PTY master and is valid only inside `fn`; the paste
  is one call, the Enter another and each removal key one of its own. An error from
  `write` means the bytes may or may not have reached the agent.
- **`View`**: the state at one instant. `Snapshot()` is the screen, with `Faint`
  filled. `Report()` is the `osc7501.Status`, with `Stale` set when it applies.
  `Term()` is a `TermState`. `OwnerQuiet()` is the time since the writer last
  typed, counted from when a key was typed even if it was held. `ScreenQuiet()`
  is the time since the screen last changed. `Ended()` says the agent's process
  has ended. `Pending()` says whether output of the agent is waiting that the
  emulator has not applied (see below).
- **`TermState`**: `ParserGround` (the parser is between sequences, not in the
  middle of an escape sequence, a string or a partly received character),
  `FrameOpen` (a synchronized-output frame is open) and `BracketedPaste` (the
  agent turned mode 2004 on and has not turned it off). Without bracketed paste
  a paste would be typed as keys, and an Enter inside it would submit.

The rules the holder must keep:

- **One write.** The paste is one `write` call, the Enter is another, and each
  removal key before the paste is one of its own. All are inside `Frozen`, with
  nothing between the reading and the write.
- **Held writer input.** While the lock is held, what the writer types is held,
  not dropped. When the function given to `WithInputLock` returns, the holder
  delivers it in order. None of it falls inside a paste.
- **The reply rule.** The terminal's replies (the OSC 7501 query reply, DA1,
  cursor position and colour queries) travel the same serialised path as every
  other write. `Settle` writes the replies that the output it applied caused,
  before it returns and in the order the emulator made them (the OSC 7501 reply
  before the DA1 reply). `Frozen` applies no output, so it makes no reply:
  nothing falls inside the paste, and nothing between the second reading and
  the Enter. The `Settle` after the paste does apply output, so the replies it
  causes land between the paste and the Enter. The `Settle` after a removal key
  does the same, between that key and the next write. No goroutine that carries
  replies may wait for the lock while `Settle` waits for it. A holder that
  gives replies their own goroutine and a bypass around the lock breaks the
  rule.
- **`Frozen`.** `fn` is called at most once, and a removal calls `Frozen` again and
  again, each time with another `fn`; two calls to `View` inside it see
  the same state, except `Pending`; the screen cannot move between the check and
  the write. While `fn` runs the holder keeps reading the PTY output into a
  buffer it does not apply, and applies it after `fn` returns. Otherwise an
  agent that is blocked writing its own output would stop reading its input,
  and the paste, which can be larger than the tty's input buffer, could not be
  written.
- **`Pending`.** It is true while output is waiting for the holder that the
  emulator has not applied: bytes queued on the PTY master (the holder asks the
  kernel how many, without reading them), and bytes the holder's reader has
  received into the buffer, counted from the moment its read returns. It is
  asked fresh at each call and is never cached, not taken when `Frozen` starts
  and not remembered from an earlier call. The fence reads it last, directly
  before each write, and writes nothing while it is true. It covers output
  already queued to the holder when it is read. It does not cover output the
  agent has written that the kernel has not yet handed to the line discipline,
  or that the holder's reader has taken and not yet counted; see
  [Limits](#limits-and-what-is-not-established).
- **The write bound.** `write` must return an error once a bound no later than
  the `deadline` given to `Frozen` has passed without the bytes being written,
  and `Frozen` must not outlast the deadline waiting for a write. The fence
  reports that error as `died` with `Written` `unknown`, or `nothing` when the write
  was a removal key.
- **A write that timed out.** A write that times out in the middle of a paste
  can leave an open bracketed paste in the agent's input (`ESC [ 200 ~` and part
  of the text, with no `ESC [ 201 ~`). The holder must not complete it, retry
  it or write a paste end by itself. The operator's decision covers it. The
  writer's held input is still delivered after the lock and may land inside that
  open paste, where an Enter becomes a newline and not a submit, which is why
  the operator must look at the session.
- **`Faint`.** Fill it on every snapshot.

## Durable commands

`command.Machine` is the daemon's queue and state machine. It is pure: no I/O,
no goroutine, no clock (each method takes the time). It is not safe for
concurrent use, and the daemon serialises calls to it.

A message becomes a command that moves through these states:

| From | To | Caused by | Reason code |
| --- | --- | --- | --- |
| none | refused | `Submit` refuses the message. A command is not made. | an admission reason |
| none | accepted | `Submit` admits the message and journals its text. | |
| accepted | queued | `Submit`, in the same call; or `Tick` or `Restore` if that record failed. | |
| queued | dispatching | `BeginDispatch` for the head of an unfrozen queue. This record is the intent. | |
| dispatching | queued | The fence wrote nothing of the message: not idle, or blocked. | `not-idle`, `blocked` |
| dispatching | refused | The fence wrote nothing of the message: untested version, text refused, or not idle after the queue time limit. | `untested-version`, `text-refused`, `not-idle` |
| queued | refused | `Tick`: the head waited longer than the queue time limit. | `not-idle` |
| dispatching | dispatching | The paste and the Enter were written. Enter is recorded once. | `enter-written` |
| dispatching | delivered | `ConfirmDelivery` with evidence, after Enter. | `confirmed` |
| dispatching | uncertain | The paste was written and Enter was not; or the fence died or what was written is unknown; or the result contradicts itself; or no fence result in `FenceTimeout`; or no evidence in `ConfirmTimeout` after Enter. | `not-submitted`, `holder-or-agent-died`, `inconsistent-result`, `no-fence-result`, `submitted-not-confirmed` |
| uncertain | uncertain | A late fence result or late evidence, kept as a note. | `late-fence-result`, `late-evidence` |
| resolved | resolved | A late fence result or late evidence for a command resolved as `operator-drop` or `operator-resend`, kept as a note. The queue is held first. | `late-fence-result`, `late-evidence` |
| queued | resolved | `Withdraw`: an operator ends a queued command of a held queue without sending it. | `operator-withdrawn` |
| uncertain | delivered | An operator decides it was delivered. | `operator-delivered` |
| uncertain | resolved | An operator decides it was not delivered, and drops it or sends it again. | `operator-drop`, `operator-resend` |

**The journal rule.** Every move first appends a `Record` to the `Journal` the
daemon gives the machine, and the machine changes state only if the append
succeeded. `BeginDispatch` appends the `dispatching` record, the intent, before
it returns the text. So no byte may be written without the intent in the
journal. `Journal.Append` must have made the record durable when it returns nil.
The journal is the truth: `command.Restore(limits, journal, records, now)`
rebuilds the machine from it, and refuses a journal that does not follow the
state machine.

**FIFO, the freeze and the hold.** The queue of each target is first in, first
out, and only the head may dispatch. An `uncertain` command freezes that
target's queue: `BeginDispatch` refuses it (`queue-frozen`) until an operator
decides. A queue can also be held (the queue hold, below), and
`BeginDispatch` refuses that first, as `queue-held`.

**What makes a command uncertain.** `uncertain` means nobody knows whether the
message reached the agent. The reasons:

- `not-submitted`: the paste is in the composer and Enter was not written.
- `holder-or-agent-died`: the fence reported a death or an unknown write, or
  `Restore` found the command `dispatching`. Even a death with nothing written
  is uncertain.
- `inconsistent-result`: the fence result contradicted itself.
- `no-fence-result`: no fence result came within `FenceTimeout` of the
  dispatching record (`Tick` makes it). Nobody saw anything die. The fence may
  still be running, or its result may be lost. What was written is unknown.
- `submitted-not-confirmed`: Enter was written and no evidence came within
  `ConfirmTimeout`.

**Operator resolution.** Only an operator decision leaves `uncertain`.
`Machine.Resolve` takes one of three decisions, with the operator's name:

- `delivered`: the command becomes `delivered`, on the owner's decision.
- `not delivered, drop`: the command becomes `resolved`.
- `not delivered, send again`: a new command is made, with a new id that the
  caller supplies, the same sender, target, kind and body, and a header with
  the new id. It is queued at the head of the queue and names the old one. The
  old command becomes `resolved` and names the new one. The admission caps do
  not apply to it, because it takes the old one's place. A resend is a new
  command, never a retry of the old one.

Any of the three unfreezes the queue.

Every decision carries `Resolution.SeenLate`, the number of late notes on the
command that the operator was shown (`len(CommandView.Late)`, also available
from `Machine.Command(id)`). `Resolve` refuses it as `notes-changed` when that
number differs from the command's current number of late notes, so a decision
never covers a note the operator has not seen. The same holds when a half
written resend is completed by repeating the call: it goes through only with the
current count, so late information that arrived in between is seen first.
`SeenLate` counts stored notes only. For an uncertain command with no resend
pending, a piece refused as `late-notes-full` or `bad-evidence` is stored
nowhere and does not change the count, so a decision can cover it unseen; the
daemon logs and shows such a refused piece itself.

**No automatic retry.** Nothing in the package resends. A command that is
`uncertain` stays so until an operator decides. `Tick` never dispatches and
never resends.

**Late notes.** A fence result or delivery evidence that arrives after the
command became `uncertain` (after a `FenceTimeout`, say) is journaled as a note
on the command. `View` shows the notes of a queued or uncertain command to the
operator (`CommandView.Late`). `View` leaves out an ended command, so the notes
of a resolved command, such as `HeldFor` and `HeldAlso` of a hold, are read with
`Machine.Command(id)`; a release screen takes them from there. A note
never ends the `uncertain` state and never unfreezes the queue. The rules for
every late note:

- A note equal to one the command already has (same reason, detail, evidence
  kind and evidence) is skipped, with no error. It is a safety net, not a way to
  poll: the daemon passes each piece of evidence once.
- At most eight notes are kept for a command. A different note after that is
  refused as `late-notes-full`.
- Notes stay with the command after it ends, for the audit, so an ended command
  can keep a few kilobytes.
- A fence result or evidence for a command that is delivered, refused or
  withdrawn is refused as `wrong-state`, and is not journaled.

**The queue hold.** Late information can also arrive about a command that an
operator already decided was not delivered, or is deciding: a late fence result
or late evidence for a command resolved as `operator-drop` or `operator-resend`,
or for an uncertain command whose resend is half written (its replacement is
queued and the resolution that completes the resend is not yet journaled). Then
the queue of that target is held. The hold is a property of the queue, not of a
command. It is journaled as its own record, `queue-hold`, before the note, with
one of three reasons (`late-after-drop`, `late-after-resend`,
`late-during-resend`), and it changes no command. An uncertain command with no
resend pending already freezes the queue, so late information for it is a note
and no hold.

While a queue is held, `BeginDispatch` refuses it as `queue-held` and names the
command, whatever state any replacement is in. The hold is set even when the
call is then refused: for evidence that is bad (`bad-evidence`), or when the
note list is full (`late-notes-full`), or when the note repeats an earlier one.
A piece of late information about a command that calls for a hold (one
resolved as dropped or sent again, or uncertain with a resend pending) advances a
counter (`Held` in the record, `TargetView.HeldSeq` in the view), except a
repeat, byte for byte, of the last piece. A hold record carries a digest of the
late call (`Piece`) for that, and a bounded, safe rendering of the call in its
detail: the evidence text, or what was written, the outcome and the readings.
The counter is never reset, not by a release either.

`TargetView.HeldPieces` shows the last pieces behind a hold, at most eight:
for each, the counter value, the command id, the time and the rendering. It
shows a piece even when its note was refused (a full note list, bad evidence),
so a release covers what the operator has seen when the daemon shows
`HeldPieces` up to `HeldSeq` and the first piece shown has the counter the
hold started at; older pieces are only in the journal (hold records), and a
release screen shows them from there. The rendering keeps line breaks, so
whatever displays it must quote it. `Restore` rebuilds it from the hold
records.

The operator ends a hold, and only the operator:

- `ReleaseHold(target, operator, seen, now)` takes the `HeldSeq` the operator
  saw, and is refused as `hold-changed` when newer late information arrived
  since. The release record (`queue-release`) carries that value. It does
  nothing else: it decides nothing about an uncertain command (`Resolve` does),
  and it ends the hold for every command it was about. Late information that
  arrives again after a release holds the queue again.
- `Withdraw(id, operator, now)` ends a queued command of a held queue without
  sending it: it becomes `resolved` as `operator-withdrawn`. A dispatching
  command is not interrupted, and `Withdraw` does not end the hold.

The view shows, per target, `Held`, `HeldFor` (the first command), `HeldAlso`
(the others), `HeldReason`, `HeldSince`, `HeldSeq` and `HeldPieces`. A queue can be both frozen
and held, and a held queue may be empty.

What a hold does not do. It does not recall a replacement whose fence is already
running: that replacement may still be written, and the hold only keeps the next
dispatch back. If that fence wrote nothing of the message, the command returns
to `queued` and the hold keeps it there. `Tick` does not refuse a held head as
not idle, because the head was not tried, so a held queue never drains by time.
A hold stops every sender's messages to that target, not only the sender of the
commands it is about, and the queue can fill to its caps until an operator acts.
It does not promise to stop the queue for late information that contradicts a
decision of `delivered` (see [Limits](#limits-and-what-is-not-established)).

**Restore.** After it replays the records, `Restore` writes two kinds of record.
A command found `dispatching`, with or without Enter recorded, becomes
`uncertain` (`holder-or-agent-died`) and is never sent again by itself. A
command found `accepted` is queued. It rebuilds the rate windows from the
journal. It rebuilds holds from their records and never writes or ends one:
only a release does. It refuses a journal that holds a record the live machine
could not have written: a hold that does not advance the counter by one, a hold
for an unknown command or a command that calls for none, a release that does
not carry the current counter or has no operator, a withdrawal from a queue that
is not held, a dispatch while the queue is held, and a note for a decided
command with no hold behind it, a hold with no bounded, safe rendering, a hold
with an invalid digest, and a hold that repeats the last piece of a held queue.

**What the daemon must do.** The machine is told only what the daemon tells it.

- `Resolve`, `ReleaseHold` and `Withdraw` record an owner decision. The machine
  checks only the form of the operator's name. The daemon calls them only for a
  decision that came through the owner channel, outside every sandbox, and
  never for a request of a lead, a supervisor or a message.
- The conversation file is in a folder the lead can write. The daemon reads it
  only under the bind rule for such folders (no path the sandbox can write is
  opened by name; the walk refuses links, wrong file types and sizes over the
  cap, at each read). What it reads is a provider report: a lead can write any
  turn into its own file, so the evidence gates that lead's queue and nothing
  else.
- The daemon passes each piece of late information once. A daemon that polls
  and passes the pieces A, B, A, B advances the counter on every call, and each
  call refuses a release made in between as `hold-changed`.
- The daemon shows the operator `HeldPieces` and the late notes, and passes back
  `HeldSeq` (to `ReleaseHold`) and the note count (`Resolution.SeenLate`) that
  it showed. The notes of a resolved command come from `Machine.Command(id)`.

- The daemon repeats a late call (`RecordFence` or `ConfirmDelivery` for a
  decided command) that returned a journal error. The hold is written before
  the note: if the hold failed, nothing changed; if the note failed, the hold
  stands and the repeat writes the note only.
- Before it dispatches an operator's resend, the daemon looks in the agent's
  conversation file for the ids of the whole resend chain (the command that was
  sent again and the commands that replaced it in turn), and does not dispatch
  when one is found. Evidence the daemon has not read is not known to the
  machine.
- The daemon matches late evidence only by the header id of a user turn in the
  conversation file. A resend has the same body as its original under a new
  header, so matching by body, or anywhere in the file, would take the delivery
  of the resend for late evidence of the original and hold the queue after every
  resend. A lead can also print a line that looks like a header for a dropped
  id, which is not a user turn.

**Blocked notice.** A result of `blocked` returns the command to the queue and
gives the daemon the notice "this lead is waiting for an approval", once for a
blocked spell. Delivering the notice is the daemon's part, and it is not
built.

## Admission

`Machine.Submit` takes a `Message`: an id, a sender, a target, a kind and a
body. It makes the header and the text. It refuses with a reason and journals
the refusal, and queues nothing, in this order: sender or target not set; a
project name outside the name grammar; an edge that is not allowed; an id or
kind outside the name grammar; a duplicate id; a whole text over the size cap;
the body rules; the target's queue caps; the sender's rate cap.

**Header.** `[ataniq-msg id=<id> from=<from> kind=<kind>]`, then a newline,
then the body. The id, the kind and the project names are 1 to 64
bytes of lower-case letters, digits, `.`, `_` and `-`, starting with a letter or
digit, so a header cannot be forged through them.

**Senders and edges.** The sender is one of `ataniq`, `supervisor` and
`lead:<project>`, and `from` is never `owner`. The target is `supervisor` or
`lead:<project>`. The allowed edges are:

- the daemon to the supervisor or to any project lead;
- the supervisor to a project lead;
- a project lead to the supervisor.

Everything else is refused: lead to lead (a lead to itself too), supervisor to
supervisor, and any value that is not set.

**The text rules.** The body must be valid UTF-8 (`invalid-utf8`). Every
character must be a newline or a printable character (`bad-character`). That
refuses ESC, and with it the paste-end sequence, every other control character,
carriage return, tab, the Unicode line and paragraph separators, non-ASCII
spaces, and the bidirectional and other format controls. The body must hold
something besides spaces and newlines (`empty-body`). The whole text, header
included, must be at most 4096 bytes (`text-too-long`).

**The marker rule.** A body is refused (`forged-header`) when its fold contains
`ataniqmsg`. The fold reads the body rune by rune. It drops the runes that
render as nothing (the default-ignorable ones, such as the Hangul fillers), maps
fullwidth forms (U+FF01 to U+FF5E) and the mathematical letters and digits of
U+1D400 to U+1D6A3 and U+1D7CE to U+1D7FF to ASCII, and keeps only letters and
digits, in lower case. So `ataniq-msg`, `ATANIQ MSG`, `[ataniq_msg`, a marker
split by a combining mark, a filler or a line break, and a marker in fullwidth
or mathematical letters are all refused. This is wider than "a line that starts
with `[ataniq-msg`": it refuses the marker anywhere in the body. The rule is
about the body only; the id and kind of a header are checked by the name
grammar.

The known limit: a rune that only looks like a Latin letter is not folded.
These pass: letters of other scripts (Cyrillic and Greek look-alikes), Latin
letters that are not ASCII (the dotless i, IPA letters such as U+0251 and
U+0261, modifier letters, small capitals), a precomposed letter with a mark
(while the same letter with a combining mark is refused), the script, fraktur
and double-struck letters that Unicode places in Letterlike Symbols (U+210A,
U+2110 to U+2133, U+2139), and enclosed letters (circled, parenthesized), which
are not letters and are dropped. A body that spells the marker with them is
admitted, so a body can still show a line that looks like a header to a human or
to a model. Closing that needs a decision, for example a fixed prefix on every
body line. It is an open question for the owner.

**The caps.**

| Cap | Value |
| --- | --- |
| Messages in one target's queue | 16 |
| Bytes of text in one target's queue | 64 KiB |
| Messages from one sender | 6 in a minute |
| One whole text | 4 KiB |

A command holds its place in a queue from admission until it is delivered,
refused or resolved, and an `uncertain` command keeps its place. A refused
message does not count toward the sender's rate. The queue caps are per target,
which is a project lead or the supervisor.

**Values to configure.** `command.DefaultLimits()` gives the caps above, the
30 s confirmation time (`ConfirmTimeout`) and the 30 s fence timeout
(`FenceTimeout`). It leaves `QueueTimeLimit` at zero. The queue time limit is
how long after admission a queued head may wait for an idle lead before it is
refused as not idle. It has no default, and `command.New` fails until the caller
sets it. `FenceTimeout` must be longer than the fence's worst case (both
settles, the wait for the input lock, and the call to the holder), and
`Options.Deadline` must be shorter than it, so that a command that a `Tick`
made `uncertain` has no fence still writing. The context passed to `Deliver`
carries the same deadline, since `Options.Deadline` does not bound the wait for
the input lock.

## Outcomes

What was written of the message, how the fence ended, and what the command
becomes. Removal keys do not count as written, and `nothing` can come with them
(see [Removing the caller's own text](#removing-the-callers-own-text)):

| Case | Written | Fence result | Command |
| --- | --- | --- | --- |
| The guard fails before the paste | nothing | `not idle` | Back to `queued`, with the readings kept. Once it has waited longer than `QueueTimeLimit`, `refused` as `not-idle`. |
| The runtime version is not in the tested table | nothing | `untested version` | `refused`, `untested-version`. |
| The text rule fails | nothing | `refused text` | `refused`, `text-refused`. |
| The state is `blocked` | nothing | `blocked` | Back to `queued`, `blocked`, with the notice for the owner once per blocked spell. |
| The check after the paste fails | paste | `not submitted` | `uncertain`, `not-submitted`. The fence does not take its paste back. |
| Enter was written | paste and Enter | `submitted` | Stays `dispatching` with Enter recorded. With evidence from the agent's conversation file, `delivered`. With none in `ConfirmTimeout`, `uncertain`, `submitted-not-confirmed`. |
| The holder or the agent died during the fence | nothing or unknown | `died` | `uncertain`, `holder-or-agent-died`. |
| No fence result in `FenceTimeout` | unknown | none | `uncertain`, `no-fence-result`. A result that comes later is kept as a note. |
| The daemon restarts with the command `dispatching` | unknown | none | `uncertain`, `holder-or-agent-died`. No resend by itself. |
| A result that contradicts itself | | any | `uncertain`, `inconsistent-result`. |

The library takes delivery evidence as a plain value from the daemon
(`ConfirmDelivery`). It does not read the conversation file.

## Limits and what is not established

The library narrows risks. It does not remove them. These are the limits, as
bluntly as we can state them.

- **The window cannot be closed.** The agent can open a dialog on its own
  between the last check and the Enter, for example when a background task
  finishes. Then the Enter answers that dialog with its default (that was seen
  in earlier attended runs that injected without a fence, not in a fenced
  run). The window is
  the time of one write. Treating a background task as not idle narrows it, and
  so does `Pending`. Nothing closes it.
- **The window that `Pending` leaves.** `Pending` sees output already queued to
  the holder when it is read. It does not see output the agent has written that
  the kernel has not yet handed to the line discipline, or that the holder's
  reader has taken and not yet counted. A dialog drawn in that output is not
  seen before the Enter.
- **A removal key has the same window.** A dialog or a turn that begins after the
  look at the composer can receive one Ctrl+U. What the client does with it in a
  dialog is not recorded. A second key needs another look. No version has a removal
  key, so none is written today.
- **A removal does not know who typed.** It reads what the composer holds, not who
  put it there (see
  [Removing the caller's own text](#removing-the-callers-own-text)).
- **Dialogs ignore a paste on one observation.** That a paste into an open
  dialog does nothing rests on one recorded observation per agent, in one
  version: a claude file-write dialog and a codex command dialog. codex binds
  letters and claude binds digits in its dialogs. It is a live case for each
  version, not an assumption.
- **Remote Control.** With a provider's remote control on, input can arrive
  that the holder cannot see or hold.
- **claude during a blocking tool call** is untested. claude is injected only
  when idle.
- **Few screens were recorded.** For claude 2.1.325, only the manual and auto
  footers and one dialog kind (a file write). For claude 2.1.351, managed leads
  over a blank composer, with a hidden and with a visible cursor, and offline
  sessions in which no turn succeeded: no permission dialog, no survey, no notice
  of a signed-in session, and of a managed lead with a visible cursor two screens
  at rest, one after a long turn and one after an interrupted one. For
  codex, one dialog kind (a command to run). Any other footer or dialog reads as
  an unknown screen, or, if its marks match, as a dialog.
- **Something above the composer of claude 2.1.351.** With a visible cursor,
  what is drawn above an intact composer without a known dialog mark does not
  count: a question indented by two or more blanks or behind a border, a survey
  or a notice. The lead then reads idle when the report says `idle` or `done`.
  The client draws its menus there, above the composer that holds what was typed
  or pasted, and a queued message, while it works. Whether it draws a question or
  a survey there is not recorded, and no rule is guessed for them.
- **The working line of claude 2.1.351 is known by its signs.** A client that
  works behind another sign, or whose line is pushed off the screen by a high
  composer, is seen only in its report. In the other direction, a lead reads
  `working` and is sent nothing while the last block above its composer starts at
  the first column with such a sign and is not the recorded finished line. That
  can be a list or a notice printed there; text of the agent starts with `●` or is
  indented, so it does not count. It can also be the finished line in a form that
  is not taken for rest: a turn of an hour or more, a weekday before the clock, or
  a clock of 24 hours. The longest turn that was recorded to its end took less
  than 11 minutes. A line with a weekday was recorded only over an older turn, so
  whether a lead that rests until the next day shows one is open. The lead reads as
  before when anything else is printed below it, but only over an empty composer.
  Over a filled one such a row counts as long as it is in the bottom 20 rows, unless
  it is a finished line in a recorded form. So after a turn of an hour or more and a
  short one, the first check can pass and the second one refuse: the message then
  stays in the composer without its Enter, the command ends `not submitted`, and a
  person has to act.
- **Every recorded claude screen is from the fullscreen renderer.** claude
  2.1.325 draws either with a fullscreen renderer on the alternate screen or
  with a classic one on the main screen, and it chooses per process: the
  environment variable `CLAUDE_CODE_NO_FLICKER=1` likely selects the fullscreen
  one ahead of the setting and the remote gates (read from the program's
  text, not yet confirmed by a run; `alt_screen_on` in the final record
  confirms it), while without it the setting `tui` and remote feature gates
  decide, which the version, the terminal type and the size do not fix. The recogniser reads only the
  alternate screen, so a claude lead must be started with that variable; a
  session on the main screen reads as an unknown screen and is never injected
  (the result is `not-now`). No fixture of the classic renderer exists, and
  none is proposed. The result line says which case it was: `screen WxH alt
  B cursor X,Y last-row N`, and the holder's counter `alt_screen_on` above
  zero says the session entered the alternate screen.
- **A codex composer taller than the screen is unrecorded.** The recorded tall
  composers fit the screen.
- **Look-alike letters.** A body can still show a line that looks like a
  header (see [Admission](#admission)).
- **A body line that begins with a dialog mark.** The recognisers read a mark
  at the start of a row (with the blanks allowed above). A codex composer indents its continuation rows by two
  blanks, which the codex rule accepts, so a body line such as `Press enter to
  confirm` shown in the composer reads as a dialog. The second check then sees
  `blocked`, and the command ends `uncertain: not submitted`, with the text
  pasted and no Enter. This is read from the code. It fails safe and needs an
  operator.
- **Blanks typed and the cursor moved home.** A composer of blanks that the
  owner typed, with the cursor then moved back to the first column, shows the
  same as an empty composer and reads as empty. In claude 2.1.351 such blanks
  also take the working hint off the footer. Then the working line and the report
  say that the client works, and only the report that a task is open.
- **Only claude 2.1.351 was recorded with the fence's form of a multi-line
  paste.** A header line and two more lines, written as one bracketed paste, are
  shown as text on three rows, and a paste of six lines as the marker alone.
  Where between the two it starts to collapse, by lines or by size, is not
  recorded. For claude 2.1.325 and codex no recording shows a header line, a line
  break and a body in this form. Tall and collapsed pastes were recorded (a tall
  codex composer, and claude's collapsed marker). What the
  fake session does there is an assumption: that claude 2.1.325 collapses a paste
  over 1000 bytes or over 10 lines into a marker, and shows a short multi-line
  paste inline. If it is wrong, the fence fails safe with `not submitted`, but then
  case I-1 (below) does not hold live. It needs a live check with a real
  multi-line message for each runtime.
- **The whole text, without its blanks.** The check after the paste compares the
  composer with the message once blanks and line breaks are taken out of both,
  because the composer wraps long lines. So text before or after the message, a
  message that arrived cut, and another message that quotes this header get no
  Enter, and a message that differs only in its blanks does. Every recorded
  composer that shows a pasted text shows it unchanged, for each version, but all
  of them are ASCII. A client that shows some other character in another way, or a
  message too tall for the composer to show whole, ends as `not submitted`, with
  the text left in the composer. That fails safe and needs an operator.
- **The marker path ties nothing to this message.** When the check passes on
  the pasted-text marker, nothing ties the marker to this message: the marker's
  count of lines or characters is not compared with the text. The marker must
  stand alone: with text or a second marker beside it there is no Enter.
- **A claude idle that rests on the report.** Under the collapsed-paste footer,
  and for 2.1.351 over every composer that holds something, the screen shows
  neither the working hint nor the shell count. So the check after a paste
  accepts `idle` from the report alone, and only with a marker that was not there
  before the paste or with the message in a composer that was empty before it. The
  first check saw a footer without a working hint or a shell count and a report
  that said `idle` or `done`. What starts between the two checks is seen like
  this:
  - A turn that starts: by its `working` report, by `Pending` while output is not
    applied, and for 2.1.351 by the working line above the composer. If all came
    later than the second check, the Enter would reach a working client. The
    client was recorded to queue a message that is entered while it works.
  - A background task: by its report with an `id`. One that no report shows cannot
    be ruled out. No Enter answers a task itself.
  - A dialog: by the composer that is gone, by its marks or by a `blocked` report.
    For 2.1.351 no permission dialog is recorded.
- **A menu that a paste opens.** The rows above the composer are not read as a
  menu. In claude 2.1.351 a message whose last word is `@` or `@no` opens the menu
  of file names there, and one that ends in `/mod` the menu of commands. The check
  after the paste does not see the menu. It was recorded that the Enter then sends
  the text as it stands: no entry of the menu was selected, and none was put into
  the message. The screens of `@no` and `/mod` are fixtures, the one of `@` alone is
  not. Other last words, a menu with a selected entry, and the other versions are
  not recorded.
- **A file named with `@`.** claude 2.1.351 reads a file that a message names with
  `@` (`Please look at @notes.txt`) into the turn by itself. The recorded screen
  after the Enter shows `Read notes.txt (1 line)` below the message, before any
  answer. So a sender who writes `@` and a path decides what the lead's client
  reads, without a question on the recorded screen. The fence does not look for
  it.
- **An open task that never closes.** Four things keep a lead `working`, so
  that nothing is sent to it, until it is started again: a close that was lost, a
  task that reported `error` and never closes, more open tasks than the tracker
  follows, and a report with an `id` field that cannot be read. That is the safe
  side: a task that may still open a prompt is not taken for idle.
- **A task report that never arrives whole.** A report that the terminal layer
  drops, or cuts before its `id` field, cannot be told from one of the session
  or is not seen at all. If it opened a task, that task is not known.
- **Journal growth.** Refused submissions are journaled without a bound, and
  ended commands stay in memory with no compaction. The daemon must rate-limit
  before `Submit` and trim.
- **The queue time limit and a blocked lead.** Today a head that waits longer
  than `QueueTimeLimit` is refused as not idle, with the last reason `blocked`
  in its detail, even when the lead was blocked all that time. Whether the limit
  should end a command whose lead stays blocked is an open question for the
  owner.
- **The queue time limit has no default.** No value is given, so `command.New`
  fails until the caller sets one.
- **A late result that contradicts `delivered`.** A late result that contradicts
  an operator's decision of `delivered` (for example a fence result "nothing
  written" for a command resolved as `operator-delivered`) is refused as
  `wrong-state` and is not journaled. The message may never have reached the
  lead, and the audit loses the result. Whether it should be kept as a note and
  also hold the queue is an open question for the owner.
- **A refused piece can be covered unseen.** `Resolution.SeenLate` counts
  stored notes only. For an uncertain command with no resend pending, a piece
  refused as `late-notes-full` or `bad-evidence` is stored nowhere, so a
  decision can cover it unseen. Open: storing such a piece as a hold record, as
  is done for a decided command, would close it.
- **A release can cover pieces not shown.** `HeldPieces` shows the last eight
  pieces. A release covers what the operator has seen only when the first piece
  shown has the counter the hold started at; older pieces are only in the
  journal (hold records), and a release screen shows them from there.
- **No live qualification.** This library has never been run against a real
  agent. Every test uses recorded screens and a fake session. The attended runs
  that the fixtures and the observations above come from used an earlier
  prototype holder and fence, not this library, and single-line messages only;
  so the timing, `Pending`, the deadline bounds, the header check and the
  at-most-once guard have not been seen live.

## Not built here

- The daemon's part: the queue process, the journal store, the deadline and
  fence timeout that must agree, the queue time limit, and the owner's
  decisions. The skeleton `ataniqd` of [the lead daemon guide](lead-daemon.md)
  is read-only and has none of it; canary mode sends one message per epoch
  with no queue, no journal and no retry.
- A holder that implements `Session`, `Locked` and `View`. The scratch-only
  holder of [the lead holder guide](lead-holder.md) has the PTY, the emulator
  and the input lock, and does not implement them. The bridge
  `internal/leadholder/injectbridge` does. It builds with the `ataniq_canary`
  or the `ataniq_devlaunch` tag, never in a build without a tag. Canary mode
  uses it, and so does the managed holder of a dev launch build: its capture
  part attaches the bridge's status-report hook to every session, and its
  inject part delivers through the bridge for a start the send table takes.
- Delivery confirmation from the agent's conversation file, and the rules for
  the daemon that go with it (see [Durable commands](#durable-commands)). None
  of it is built.
- The control socket operation that carries an injection. The scratch-only
  holder's control socket has an `inject` request and always refuses it with
  `disabled`. The wire format of the operation exists (the `wire` package of
  the holder): an `inject` request may carry a `message_id` (lower-case letters,
  digits and `.` `_` `-`, 1 to 64 bytes, the first a letter or digit) and a
  `text` (1 to 4096 bytes of valid UTF-8, each character a newline or a
  printable one), both or neither, and no other request has them; the answer of
  a delivery that was tried is an ok response with an `inject` result of an
  outcome (`not-now`, `refused`, `submitted` or `uncertain`), a reason and how
  much of the message was written (`nothing`, `partial`, `whole` or `unknown`), of
  which only the combinations of the package documentation are valid, the number of
  removal keys (`keys`, 1 to 24, left out when there were none) and a detail of at
  most 512 printable ASCII bytes. The reason `composer`, with `not-now` and
  `nothing`, is the answer for `HeldText`. The holder neither reads the fields nor
  answers with a result, except in two builds. In a build with the
  `ataniq_canary` tag, in canary mode with `--inject`, it checks the header
  against the message ID, delivers one message at a time and answers ok with
  the result (see
  [the canary slice guide](canary-slice.md#the-result-and-its-evidence)). In a
  build with the `ataniq_devlaunch` tag, the managed holder does the same for
  a start its send table takes, after its own checks of the message ID, the
  header, the body and the characters (see
  [the lead holder guide](lead-holder.md#in-a-dev-launch-build)); the table
  has one row, a candidate. The handler that does this builds with the `ataniq_canary`
  or the `ataniq_devlaunch` tag, never in a build without a tag, and only
  those two holders give it a deliverer.
- The notices to the owner, including "this lead is waiting for an approval".
- The sandbox. [The lead sandbox guide](lead-sandbox.md) describes a proposal,
  unqualified, that nothing here runs in, except in canary mode.

### What must be checked live before use

These cases must be run against live agents, for each agent and
version, before any lead is injected:

- **I-1.** Inject at an idle composer, three times for each agent. Each
  message is delivered once, byte for byte, and confirmed in the conversation
  file. A managed lead's conversation file lies in the lead's private state,
  which nobody opens, so for a managed lead the delivery is confirmed on the
  screen instead. The lead writes the text it received into a file of its work
  tree and commits it. The blob ID that `git show --raw --abbrev=40` shows on
  its screen for that file must equal `git hash-object` of the sent text,
  computed outside the lead. A hash that the lead reports is no proof: whatever
  program or arithmetic made it, the value comes from the lead itself. This
  proof depends on the lead copying the text faithfully, so it is weaker
  evidence than the conversation file.
- **I-2.** Inject while the agent works, and while only a background task runs.
  Nothing is written until idle, and the running turn is unharmed.
- **I-3.** Inject while an approval prompt is open. Nothing is written, the
  prompt is still open, and the owner is told that the lead is blocked.
- **I-4b.** Paste texts into an open approval prompt with no Enter: digits,
  `y`, `p` and a full message. The dialog is unchanged and nothing is approved.
  A version that fails is not in the tested table.

A managed lead of the dev launch build may be sent messages from the desk in
two states. Both are rules for the owner, who keeps them by approving or refusing
a control window that allows sending. The code asks only for a dev waiver of phase
2, a row of the send table that matches the lead, and that window (see
[The send table](#the-send-table)). On trial, messages are to be sent on the
scratch machine only, for a disposable project, in an attended sitting with the
owner present. That sitting is to run I-2, the cases in which nothing may be
written, before the first delivery of I-1. Outside an attended sitting, the owner
is to approve such a window only after such a sitting passed every case but I-3
and I-4b for that version.

I-3 and I-4b stay owed. The managed profile denies a tool call that would ask
instead of opening a prompt, so such a call opens no approval prompt to test
against (see
[the dev profile's README](../packs/claude/sandbox/dev/2.1.351/README.md#what-the-lead-may-do-without-asking)).
A notice that the client opens by itself, such as an update or usage-limit
notice, a trust screen or a login screen, is not covered by that setting
([what can still prompt](../packs/claude/sandbox/dev/2.1.351/README.md#what-can-still-prompt)).
For such a screen the fence relies on reading it, which is untested for this
version. Both cases must pass before a profile that prompts may receive
messages, and before any release build offers send.

Every other lead, a canary lead included, needs all four cases first.

Until then the table says only that the recognisers match the recorded screens.
