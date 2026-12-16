---
title: Terminal console
description: A user-level guide to the provisional Ataniq terminal console: its three modes, the cockpit layout, keys, selecting text, approvals and limits.
doctype: how-to
---
The terminal-first Bubble Tea console is the planned primary operator client. A web console with the same information architecture comes later. Today the console is a provisional cockpit. No mode is a production backend, and nothing in it is qualified.

This page is the user-level view. The full manual is [the console guide](https://github.com/rett/ataniq/blob/master/docs/terminal-console.md).

## 1. Build and start

Run `make doctor`, then build with the selected offline toolchain and start the explicit fixture:

```sh
mkdir -p build
sh scripts/go-tool.sh build -o build/ataniq-console ./cmd/ataniq-console
./build/ataniq-console --demo
```

Dark appearance is the default. Use `--theme light` or `--theme dark` to choose one. The console draws on the alternate screen. Without `--demo`, `--attach` or `--daemon`, the command reports that the backend is unavailable and exits with status 1.

## 2. The three modes

- `--demo` shows sample cards and a recording. Everything it shows is fictional fixture data. The terminal pane replays a recording, it is not a live session, and nothing you type reaches a process.
- `--attach DIR --ticket-file FILE` shows a live scratch session that a holder keeps. It is for a scratch agent only. Do not attach a real lead.
- `--daemon DIR` shows the daemon's leads, read-only. DIR is the folder that holds the daemon's socket.

The usage forms are:

```text
ataniq-console --demo [--theme dark|light] [--return-key ctrl+KEY] [--recording NAME] [--linger DURATION] [--no-bell]
ataniq-console --attach DIR --ticket-file FILE [--viewer] [--shift-enter esc-cr|lf|csi-u|backslash-cr] [--theme dark|light] [--return-key ctrl+KEY]
ataniq-console --daemon DIR [--scratch-writer] [--theme dark|light] [--no-bell]
```

A bad flag value prints a diagnostic and the usage, and exits with status 2. `ataniq-console --help` lists the recording names.

Apart from the leads view of a scratch daemon, the console does not send instructions, steer or interrupt leads. It integrates no provider. It opens no network listener.

## 3. The cockpit

A window of at least 100 columns by 30 rows shows the three-pane cockpit:

- The left pane lists projects, leads and their delegates, with a Context block under it.
- The centre pane has a Session block, the session terminal and a focus bar. The focus bar always shows the current focus and the return key.
- The right pane, Evidence and approvals, shows the attachment contract, the pending gate and the binding of the lead and its delegates.
- The timeline runs along the bottom, and the key bar is under it.

In the demo, the header names the demo and carries the label "fixture recording, not a live session".

A smaller window shows single-column pages: projects, leads, a lead's conversation, project tasks, help and the action list. Use arrows or j and k to select, Enter to open, Esc to go back, `?` for help, Ctrl+K for the action list, and q or Ctrl+C to quit.

With `--attach`, a small window shows the live terminal below a compact header. PgUp and PgDn page through recent output, and `q` detaches.

The console draws at most 512 columns by 256 rows.

## 4. Keys

The cockpit has two focus states, console focus and session focus.

In console focus:

- Tab and Shift+Tab move between panes.
- Up, Down, j and k move in the tree or scroll.
- Enter selects, or focuses the session terminal, or opens the oldest waiting card from the pending gate.
- `?` shows help and Ctrl+K shows the action list.
- `g` opens the approvals view.
- `L` opens the leads view and `P` the pair-a-phone view, with `--daemon` only.
- F12 zooms the session terminal to the whole window, or leaves zoom.
- `r` replays the recording from its start.
- `q` and Ctrl+C quit.

In session focus every key goes to the session terminal, q and Ctrl+C included. Two keys are the console's: the return key and F12. The return key leaves session focus. The default is Ctrl+\. Choose another with `--return-key ctrl+KEY`. In the demo the session's input is discarded.

## 5. Selecting and copying

In the cockpit the console asks the outer terminal for mouse reporting, so a selection is confined to the session terminal. This takes the mouse from the outer terminal. Its middle-click paste, link clicking and wheel scrolling are unavailable unless you hold Shift, in terminals that allow that. Below 100 by 30 they work as usual.

Unless the session has the focus and has asked for the mouse, drag with the left button in the session terminal to select text. When you release the button, the console copies the text to the outer terminal's clipboard with OSC 52. A terminal that does not accept OSC 52 copies nothing, and the console cannot tell. A selection of more than 1 MiB is not copied, and the key bar says so. A wrapped line is copied as two lines.

## 6. Approvals

The [managed desk](https://github.com/rett/ataniq/blob/master/docs/desk-control.md) is a separate program. The dev launch daemon serves its control windows and start requests on the scratch machine. The console's approvals view cannot authorize those starts.

A card is one request that waits for the owner's approval or denial. Press `g` to open the approvals view. It lists the waiting cards, the recent decisions and the standing rules. Enter opens a card. Below 80 columns by 24 rows a card is not offered for a decision.

What a decision means depends on the mode:

- With `--demo`, the cards are samples and a decision changes nothing. The header says so.
- With a release daemon, no approval is possible. The view says "no owner channel in this build".
- With a daemon built with the `ataniq_ownerchannel` tag and started with `--owner-channel`, the view shows that daemon's cards. Its door is a stand-in, so an approval moves a ref in a scratch mirror and nothing real.

With the same tagged daemon, the cards can also be decided on a paired phone through the seat gate. That path is scratch only and unqualified: a decision from the phone reaches the same stand-in door and approves nothing real. See [safety](/safety/).

## 7. The daemon view and lead control

`--daemon DIR` shows the projects with their lead and coordinators and each one's state. It asks the daemon again every few seconds. The view is read-only, and every control is unavailable with its reason. With no daemon, a slow one or one that speaks another protocol, it says so and keeps asking.

When the daemon is a scratch daemon of a tagged build, `L` opens a leads view that drives scratch leads on throwaway repositories and nothing else. It is viewer-only unless the console was started with `--scratch-writer`. With any other daemon, `L` says "no lead control in this daemon".

## 8. Attaching to a holder

With `--attach`, the console shows the screen that a holder keeps and, as the writer, sends your keys to it. A holder has at most one writer and one read-only viewer. A third client is refused. There is no takeover.

- A writer ticket is issued only while there is no writer and no other writer ticket is waiting to be used.
- Start the console with `--viewer` to attach as the read-only viewer.
- The console reads a single-use ticket from the ticket file. A ticket is valid for 30 seconds.
- The holder holds some keys back, such as Ctrl+Z, and the console shows a notice when it does. While the session's terminal has signals on, the holder holds back Ctrl+C too.
- When a session ends, a banner says `SESSION ENDED` and gives three separate facts: whether the terminal stream ended, whether the TUI exited and whether the agent's process tree is gone.

Attach is provisional and unqualified. Its tests run a fake agent in process, and no real agent has been run through it.

## 9. What is not qualified

Nothing in the console is qualified. Use over SSH, restoring the terminal after a start-up error and any live control are not qualified. The automated tests check keys, layout, the replay and input handling. They do not qualify the console in a real terminal.

The guide records two attended checks with fixture recordings only. They are not qualifications. The console integrates no provider, and nothing in it has been qualified on a real lead.

## See also

- [Home](/)
- [Architecture](/architecture/)
- [Safety](/safety/)
- [Build and check](/build-and-check/)
- [Console guide in the repository](https://github.com/rett/ataniq/blob/master/docs/terminal-console.md)
