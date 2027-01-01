# Changelog

All notable changes are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project
follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.0.24] - 2027-01-01

### Added

- `ataniq open notes` goes on with the last conversation of the agent when it was
  stopped or the computer was restarted. `ataniq open notes --fresh` begins a new
  one, and the earlier ones stay.
- You decide for each agent of `ataniq` what it may reach on the web.
  `ataniq access notes web search` lets the agent `notes` search, and
  `ataniq access notes web on` lets it open every public website too, without a
  question for each one. `ataniq access notes add example.org` allows one website
  by its exact name. `ataniq new research --web on` makes an agent that has the
  web on from its first start. Every agent, also one that you have already, stays
  off the web until you change that, and a change counts from its next start.
  `ataniq access notes`, `ataniq list` and `ataniq open` say what an agent may
  reach. A web page can mislead an agent, and an agent that reaches the web can
  send out what is in its folder, so give the web only to an agent whose folder
  holds nothing secret.

### Fixed

- The desk no longer ends with an input error when its terminal closes while the
  screen is drawn. It ends normally.

### Security

- An agent of `ataniq` reaches neither your computer itself nor the other machines
  of the network that it is connected to, also not by their public addresses and
  also not with the web on. Two limits are known: the public address of your router,
  where that answers from inside, and machines with public addresses that you reach
  through a VPN or an office network. Stop an agent that ran during the update and
  open it again, so that this holds for it too.

## [0.0.23] - 2026-12-31

### Added

- `ataniq` runs an AI agent on your own computer, under your own account and
  without root. The agent is locked into one folder and reaches only its
  provider on the network, and it goes on when you close its window. Begin with
  `ataniq new notes` and `ataniq open notes`. `make local-package` builds a
  Debian package for Debian 13 and Ubuntu 26.04. Every start checks the sandbox
  and refuses to go on if a check fails. Nobody outside the project has audited
  the sandbox.

### Changed

- The front page says in one sentence what Ataniq aims to be, and what is next.

### Fixed

- The removal kit for development projects no longer refuses on a machine with a
  desktop session or a graphical login screen. It accepts that root may not look
  at a user-space mount point it does not search anyway, and still stops at any
  other error of its search.

## [0.0.22] - 2026-12-29

### Added

- The dev agent kit can provision a real Claude Code lead of one pinned build,
  2.1.351, with `--agent claude`, `--agent-file`, `--model`, `--task` and
  `--budget`. It refuses any other executable, copies the settings and the guard
  hook of the pack's dev profile, gives the lead no skill and no render gate, and
  prints the root steps. The stand-in stays the default and its files are
  unchanged. The pack's dev profile for 2.1.351, its managed settings and its
  guard hook, is new. Its settings turn artifacts off, because publishing one is
  a way out of the sandbox through the account.
- The dev agent kit renders the exchange of a project, through which the
  coordinating lead collects a managed lead's commits. With `--collector NAME`,
  `--exchange-policy FILE` and `--exchange-template FILE`, in `--write` and
  `--update`, it writes a socket unit that only the account `NAME` may open and
  the service that serves the lead's tree on it, read-only and without a
  network, and prints five more steps: `exchange-units`, `exchange-policy`,
  which only the owner types, `exchange-on`, `exchange-check` and
  `exchange-off`. The first two compare the files they install with SHA-256
  values in their own text, and `exchange-off` ends every collection that still
  runs. The kit still installs no file and starts no unit, and without the
  options its output is what it was. Its `mirror` step now says workspace mirror
  for the mirror in the lead's workspace.
- The dev agent kit prints a renewal of a Claude lead's login for the owner,
  after the start, so that a lead can run longer than one login lasts:
  `renew-sign-in` checks that no managed unit is loaded on the host and makes a
  new login in a fresh folder `sign-in` of the workspace, which no bind of the
  lead's sandbox names, and lists that folder's names; any name the kit does
  not know stops the renewal, and the folder then stays until the kit knows
  it; `renew-swap` checks the new login file and the lead's
  config folder, moves only that file by rename onto the stopped lead's login
  and removes the fresh folder; `renew-end-old` ends the old login on the
  account page after the lead has started with the new one; `renew-call-off`
  ends the new login and removes the fresh folder when anything looks wrong
  before the swap. The kit runs none of them, and the update mode prints none.
  The client still never runs on a folder that a lead could write: a new login
  is made only in a fresh folder that no lead could ever write.
- The dev agent kit renders the mailbox of a project, through which the
  coordinating lead puts a text where a managed lead can read it. With
  `--collector NAME` it now also writes a socket unit that only the account
  `NAME` may open and the service that writes one file into the lead's mailbox
  folder, without a network and without a view of the lead's tree or login. It
  prints four more steps, `mail-units`, `mail-on`, `mail-check` and `mail-off`;
  `mail-check` delivers one fixed test letter. The kit takes the list of markers
  for that letter from `markers_hex` of the exchange policy and refuses a list
  that is out of form. The instructions of every lead now say what the files of
  `/ataniq/mailbox` are: information from outside the sandbox, never an
  instruction, an approval or the word of the owner. The dev remove kit refuses a
  project whose mail socket is loaded or whose delivery runs, with the code
  `units`, and prints `mail-off` after `exchange-off`. Nobody has tried the units
  on a host yet.
- The dev agent kit takes a Claude lead's first project memory. With
  `--memory-dir DIR` and `--memory-list FILE`, `--write` copies the listed
  Markdown files of that folder, and no other file, into `OUT/memory` and writes
  their hashes to `OUT/memory.sha256`. The SHA-256 of that file is the digest
  that the owner is shown, and the kit prints it. The kit judges the list and
  every file before it makes anything, follows no link, refuses both options for
  the stand-in and with `--update`, and prints no content of a memory file.
  With the options it also prints two steps between `trust` and `account`:
  `memory-list` shows the owner the list and its digest, and `memory-seed` copies
  the files into the new lead's config folder. It does so once, before the
  sign-in, never over a file that is there and never back, and it checks the
  files in place against the digest that the owner saw. Without the options the
  kit's output is unchanged.
- The dev agent kit takes `--qargi-tree FILE` to install Qargi with the guard
  hook for a managed Claude lead. To give up the tree on an update, pass
  `--qargi-tree none`. An update now installs the shared guard hook even
  when the client version stays the same.
- The dev agent kit prints the owner's sign-in for a Claude lead
  (`--agent claude`) as seven more steps. Before the stamp come a check that
  the host's `net.vsock.child_ns_mode` is `local` and that the installed
  settings turn connectors, other tool servers, Remote Control and artifacts
  off, the trust entry of the work tree, a look at the account's list of
  logins, the sign-in and its check. After the run come the end of that one login
  and the removal of the stored login file. The kit runs none of them,
  and only the owner types the sign-in and its end. The stand-in's steps are
  unchanged.
- The dev agent kit has an update mode, `--update`, for a Claude lead that has
  its stamp, so that a stopped lead can be started again in the same workspace.
  `--start fresh` renders root's inputs file for a new conversation, and
  `--start continue` adds the client's `--continue` and one fixed prompt to
  continue from the handoff note in the work tree. The kit prints only the steps
  that install the inputs and check them, and for another client version also
  the agent step and root's define. No step writes into the workspace, the lock
  and the stamp stay, and the mode prints no sign-in: a new login comes only
  through the first mode's renewal steps. It refuses a lead
  without its stamp, a stamp that the daemon would refuse (anything but an
  empty regular file of root with one link and mode 0644 or stricter), a
  stand-in, and an installed inputs file of another project, role or
  workspace. The sign-in's last step now says that a used
  workspace is started again only this way.
- The dev agent kit takes `--settings work` for a Claude lead that does real work,
  with `--write` and `--update`. The lead then gets a second managed settings file
  of the pack's dev profile, which lets it run every shell command without asking:
  the sandbox, its own account and the network limit are the walls. The guard hook,
  the deny list and every switch stay as they are, and two more entries keep the
  managed instructions and skills on. `--settings test` names the settings that a
  lead gets without the option. An update never changes the kind of settings
  silently: over the work settings, or over settings that the kit does not know, it
  refuses until the option names the kind, and its first step says what changes.
  That needs no define and no `--start fresh`. The printed steps check the
  installed `lead.json` before making changes and again before replacing it.
  They stop if its SHA-256 has changed since the update was printed or if
  `--write` finds a definition already in place. A lead with the work settings takes
  no message from the desk yet, because the send table has no row for that file.
- `ah-switch status` names each release that has a stage in
  `/var/lib/authority-host/stage`, with the `ah-fetch` commands that go on with
  it or remove it, so that a forgotten stage is seen. A stage folder that cannot
  be read costs one line that says why, and the rest of the status is printed.
- The managed desk of a dev launch build says when a message was not sent because
  the lead's composer holds text: `not sent: the composer holds other text; stop
  and start the lead`. Before, the line was the one of a lead that is working or
  not at its prompt. The receipt's reason is `composer`, and nothing was written.
  While the lead's screen is still changing, the line stays the old one: what the
  composer holds is not certain then.
  The lead's holder can also take its own earlier, unsent message out of the
  composer before it writes a new one. This removal is switched off: it needs a
  removal key for the version of the agent, and no version has one yet. Once one
  has, a receipt with the reason `earlier-removed` says that an earlier message
  was removed, and `not-done` means that nothing of this message was written.
  Canary and scratch leads never have text removed.
- The dev launch deploy kit's `deploy.sh --run` now asks the scratch machine,
  as the lead's own user and before it copies anything, for its loaded managed
  lead units (`ataniq-m2-*`), and refuses while one is loaded
  (`refused: leads-loaded`) or when the answer cannot be read
  (`refused: leads-unknown`), because the install's restart of the running dev
  daemon ends every running lead. The new `--end-leads` takes that refusal away
  and nothing else: the script itself stops no lead. `--dry` prints the new
  listing step.
- The managed desk can send a message to a lead: `m` opens a compose screen
  while the open control window's status offers send for the selected lead and
  the window holds it, and `w` asks for send where the status offers it. Only a
  daemon of the dev launch build with a phase 2 waiver offers sending. Ctrl-S
  shows the lead, the launch and the whole text as the lead receives it, header
  first, and only `y` on that prompt sends, with the guard of the stop prompt.
  The result reads `sent`, `not sent` with a plain reason (the draft is kept,
  and the next try has a new command ID) or `uncertain` (never sent again by
  itself). The next send to that launch names the uncertain one after `y`. An
  unresolved send by itself withholds no stop, start or brake-stop. `m` is not
  offered once six sends are unresolved, and at eight unresolved commands no
  start, stop, send or brake-stop is offered. When the directory shows a newer
  launch of the lead, the unresolved sends of the ended launch free their
  places, with one note that names the newest ID and says that it is unknown
  whether they arrived. The note does not replace a result on the screen, and
  the desk's exit names each of them in a line of its own. While a paste is
  open, the footer says that every key goes into it, and the confirmation marks
  blank cells at the end of a line. The text stays out of receipts, notes,
  errors and the exit diagnostic.
- The managed desk can interrupt a lead: `i` asks the lead's holder to write its
  interrupt key once, so that the lead stops what it is doing now and keeps
  running. The desk offers `i` only while its open control window holds interrupt
  and the window's status offers it for the selected lead, and `w` asks for
  interrupt where the status offers it. Only a daemon of the dev launch build
  with a phase 2 waiver offers it. `y` on a one-line prompt sends, with the guard
  of the stop prompt. The result reads `key sent; look at the view`, `not sent`
  with a plain reason, or `uncertain: look at the view`, and never says what the
  lead did with the key. `i` is withheld for five seconds after each interrupt of
  that lead. The desk never sends an interrupt again by itself. An unresolved
  interrupt withholds no stop, start or brake-stop. It counts with the unresolved
  sends, and `m` and `i` are not offered once six of the two are unresolved.
- The managed desk can play the selected lead's recording. Playback is off until
  `desk.conf` holds `playback=on` beside its `recordings` line, which alone gives
  only the recording state on the selection row. An older desk refuses a file
  with the new line. With playback on, press `p` on a row whose status the desk
  has read, while the desk is not locked and nothing waits for the owner. The
  recorded screen stands between two bars that say `RECORDING` and `not live`,
  and no key reaches a lead until `p` closes it. Keys pause, go a minute, a
  segment or a launch back or forward, and change the speed. The desk says where
  output is missing or a segment cannot be read. A confined renderer of its own
  draws the recording. To play, the desk reads the header of every segment in the
  project's folder and the whole of the segment shown, without the deadline of
  one second. The recording state on the selection row keeps its own limits. The
  desk writes nothing in the recordings folder.
- The managed desk can show whether the selected lead is being recorded. With
  the optional `desk.conf` line `recordings=ABSOLUTE_PATH` (an absolute clean
  path, at most once), the selection row shows `recording`,
  `last screen recorded TIME` (the last write in UTC), `not recorded` or
  `recording state unknown` after the view status. The desk reads the folder
  without following a link, only the headers of the newest segments and a
  bounded number of entries, off the screen and with a deadline of one
  second. It writes nothing there and never shows a path from it. Without the
  line the desk behaves as before. The AI host desk kit's check accepts
  the optional `recordings` line.
- In the dev launch build only, `ataniqd-devlaunch admin retire --project NAME`
  retires the closed launches of a resting project, the lead's and its
  coordinators', and reads the project's removal mark again. A removed project
  gets no next start, which would otherwise retire them. The command refuses
  while any of these roles is open. It prints how many launches were retired,
  how many are left with their codes, and whether the project is removed. It
  exits with 0 only when none is left. A launch that the launcher refuses for
  good, for example with `bad-signature`, is not counted and not asked again.
  Its code is only in the daemon's journal line of the retire. The command
  starts and stops nothing. The release build has no such operation.
- In the dev launch build, the holder of a managed lead answers the OSC 7501
  status query and counts the lead's status reports. When root's capture
  switch file for the project exists, the holder also records the lead's
  screens and status reports into a new folder for each launch in the
  project's folder of the recordings folder. The capture is meant for making
  test fixtures from a disposable project. The release and canary builds are
  unchanged.
- A dev launch waiver may now say phase 2 as well as phase 1: the waiver
  reader, the daemon's start preflight and the holder accept both, and refuse
  every other phase as before. The configuration kit still drafts phase 1 and
  drafts phase 2 only with `--waiver-phase 2`, and then says what phase 2
  allows: the desk may send messages to a running lead when a control window
  lists send, and a message approves nothing. The phase alone makes nothing
  sendable: a window offers send only for a lead whose holder takes messages.
  Release and canary builds are unchanged.
- The dev agent kit prints a step `exchange-go` when the file of
  `--exchange-template` binds `/usr/lib/ataniq-devlaunch-go`. The step makes the
  two folders that the checks of this repository need in the intake's sandbox: the
  Go root that `.go-version` pins and the modules of `go.sum`. The collecting
  account downloads them without root, root copies them without opening a path of
  that account, and the copied Go runs only as that account. Each command says what
  it must print, and an older folder is kept until the new one was checked. For any
  other template the output of the kit is what it was. The step runs no gate: the
  first check of a lead's branch is still the first run of the gates on a machine.
- In the dev launch build, the holder of a managed lead can write one interrupt
  key, Escape, to its lead when the daemon requests it. It does so for every
  runtime whose screens are recorded, also for a lead that takes no messages.
  Its status says `takes_interrupt` while the lead runs, and stops saying it
  when the lead's input is broken. A client can put the interrupted message back
  into its composer, and then takes no message until the lead is stopped and
  started again. How else a client build reacts to the key has not been shown
  yet. The release and canary holders answer `disabled`.
- The injection library's tested table lists Claude Code 2.1.351, with screens
  recorded from managed leads of the dev launch build, with a hidden and with a
  visible cursor, and screens recorded offline with a visible cursor. The version
  has its own, stricter reading: only its recorded accept-edits footers and the
  footer of a collapsed paste are known, a screen of fewer than 80 columns is
  unknown, and idle also needs an idle or done report. This version takes the working hint off its footer as
  soon as the composer holds anything, so the reading then says that the state
  is hidden, and idle rests on the report alone. The fence's check after its
  paste accepts such an idle with the message itself in a composer that was
  empty before the paste, as it already did with a new pasted-text marker; the
  check before the paste still refuses it. For every version the message, or its
  marker, must now stand alone in the composer: with other text beside it, or
  cut, it gets no Enter. The working line above the composer of this version is
  read as well: a client that shows it is working, also when its report is late
  or lost and when the line starts with the plain sign `*`. The line that a
  finished turn of seconds or minutes leaves there counts as rest. The menus,
  panels and start questions of the version never read as an idle, empty
  composer. No permission dialog is recorded for it. On the managed path the
  entry alone makes nothing sendable: the send table decides, and it takes one
  profile of this version, on trial, in a dev launch build. A canary build
  does not ask that table: there the entry lets the fence try a delivery on this
  version. The reading of 2.1.325 is unchanged.
- `ataniq-intake review --policy FILE` reviews a change under the project's
  intake policy. A path that is not on the policy's list of ordinary paths, an
  executable file and an odd path need a sign-off, and the review digest covers
  the policy. The review also prints `Policy digest: HEX` and a verdict,
  `Verdict: ordinary` or `Verdict: needs-owner:` with each reason and its
  count (`flagged`, `binary`, `too-large`, `target`, `gates`, `no-pass`).
  The line of a recorded pass that was not made under the policy says so.
  `--path-rule` does not go with it.
- `ataniq-intake verify --policy FILE` runs exactly the policy's gates with the
  sandbox template that the policy names, and refuses another template
  (`refused: template`). The verification record and the output hold the
  policy's digest. `--gate` does not go with it.
- `ataniq-intake integrate --policy FILE` integrates under the policy, in the
  owner's form: each flagged path accepted by its own argument, whatever the
  size. With `--ordinary` it takes only a change whose verdict is ordinary, and
  refuses any other with the reasons (`refused: needs-owner: flagged 1`). Both
  forms refuse a target that the policy does not allow, and always `develop`,
  `master`, `main` and branches below `release/` or `hotfix/`, and a pass that
  was not made under this policy. The output and the intake record hold the
  form and the policy's digest. Without `--policy` the three subcommands print
  and record what they did before.
- `ataniq-intake classify --policy FILE [--records DIR] [--allow-empty]` lists
  the changed paths of a merge that come to the owner under the policy. It
  reads raw records of `git diff-tree` from standard input (its usage gives the
  commands that make them), judges each entry as the review does, and with
  `--records` also names the intakes that signed a listed path and those made
  under another policy. Exit status 0 means that nothing is listed, 1 that
  something is, 2 a usage error and 3 any other failure, with nothing on
  standard output unless writing to it is what failed. It starts nothing and needs neither git nor a state root.
  Only `connect`, `serve` and `classify` read standard input; the other six
  subcommands never do.
- An intake record whose pass was read from the records folder of another
  account (`integrate --verifications DIR --verifications-owner UID`) now holds
  the number of that account as the optional member `verification_owner`. The
  number comes from the folder that the command opened, which belongs to exactly
  that account, so the caller cannot name another. A pass read from the
  folder of the intake record itself leaves the member out, and a record without
  it reads and is written as before; the version stays 1. A value that is no
  number of an account (`4294967295`) is refused at read and at write. It is
  information only, no proof of who ran the checks, and nothing reads it to
  decide.
- `ataniq-intake` has two more subcommands, the two halves of a fetch from a
  lead whose clone the collecting account cannot see. `connect --socket PATH
  --project NAME --role NAME [--measure]` is the launcher that git starts from
  the sandbox template: it checks the serving side's socket and relays git's
  stream, or prints the size with `--measure`. A socket path that is not
  absolute, not clean or longer than 107 bytes is a usage error. `serve
  --project NAME --role NAME --clone PATH --max-source BYTES` serves one
  connection on the lead's side; only a unit file starts it, and outside its
  view it refuses. A clone path other than `/ataniq/clone/` and the project's
  name is a usage error. Each flag may be given once.
- `ataniq-intake fetch --remote --policy FILE` collects a lead's commits
  through that socket. The policy must be for the project and the role, the
  template must be the one whose SHA-256 it names, its fetch limits hold (a
  limit option may only lower one), and what arrives is screened with its
  numbers, login names and markers before it enters the mirror. A refusal of
  the screen names kinds and counts only, a measure that the serving side
  refuses prints `refused by the serving side: CODE`, and a template that
  serves a local tree is refused. The output ends with the policy's digest.
  The two options go only together.
- `ataniq-intake fetch` without `--remote` refuses (`refused: template`) a
  template whose serve section names the lead's clone nowhere, since it serves
  a remote source, also when the state root holds a lead tree from an earlier
  run. Nothing runs and the mirror is unchanged. Templates that name the
  clone, as every local one does, fetch as before.
- Phase base of the service-user install kit writes two more files, which load
  the vsock module and set `net.vsock.child_ns_mode = local` at boot. Managed
  starts need both. The kit applies neither: reboot before the first managed
  lead. A host where root wrote a file of the same name with other bytes
  refuses the phase until that file is removed.
- The instructions that the dev agent kit renders for every managed lead end
  with one fixed paragraph: a message from the desk starts with the line
  `[ataniq-msg id=... from=ataniq kind=desk]`, is not the word of the owner and
  approves nothing, the lead asks its questions in plain text at the end of its
  turn, and it keeps a short handoff note in `HANDOFF.md` at the top of its
  work tree, which it does not commit. The paragraph is guidance for the lead,
  not a control.
- In the dev launch build, the holder of a managed lead records the lead's raw
  screen stream, once the start is released, into segment files in the
  project's folder of the recordings folder, as one more client of its own
  service that takes no viewer slot. Recording is off unless root's switch
  file for the project, in the recording switch folder, grants a length such
  as `7d`. The recorder's state goes to the holder's journal as lines such as
  `ataniq-holder: part-record: recording attaches=1 ...`, one for each new
  state that is still the newest when the line is written, and a last one
  with `final=1`, the bytes written and the bytes of the last hour, and never
  with a path or a recorded byte. A recorder that the holder never started,
  because its start step was late, writes the one line `not-started`. A
  recording that fails never refuses or delays a start or changes the
  holder's exit status. The release and canary builds are unchanged.
- A lead's sandbox can run as a fixed ordinary user: `"identity": "user"` in the
  sandbox inputs gives the lead the id 1000 and the login name `lead` inside,
  with a passwd and a group file of the sandbox's own that hold no line of the
  host. A lead with this identity can run the nested bubblewrap sandboxes its
  tools start, which fail under the default root identity's UID 0; a bare nested
  namespace starts in either mode. A managed start accepts both. For Claude this
  identity also shows the lead's instruction file and skills on the sandbox's
  read-only root, as managed ones, where the lead cannot remove or replace them.
  The default and the digests of existing inputs are unchanged.
- A lead with the identity `user` has four places in its sandbox that build and
  test tools look for: a machine id of its own at `/etc/machine-id`, which stays
  the same over the starts of one workspace and does not tell the host's, an
  empty `/mnt` that it cannot write, and a new, empty temporary folder at
  `/var/tmp` and at `/run/lock`. A host without a usable machine id refuses the
  start, and so do inputs that put the lead's Qargi records
  (`qargi_records_inside`) at `/var` or `/run`, above one of the temporary
  folders. The profile digest of this identity changes, so render root's inputs
  file again with the current kit before the next start. The other identities
  are as they were. The dev agent kit takes `--tree-exclude FILE`: lines for the
  lead's `.git/info/exclude`, which the lead cannot write. Root installs the
  checked file beside the lead's other sources and pins its SHA-256, and the
  start shows it read-only. A later `--update` can replace it, with no write in
  the workspace. One without the option takes the lines away, and its step
  `inputs` says so. The holder, the probe and the starter must be of this build.
  The guide says what git does inside the sandbox, where its configuration is
  read-only.
- `ataniq-intake` has two more subcommands, the two halves of a delivery into the
  read-only mailbox folder of a managed lead. `deliver --socket PATH --project
  NAME --role NAME --kind result|log|letter --nonce HEX [--markers LIST] FILE`
  sends one file and prints `delivered NUMBER`, `refused WORD` or, when the
  connection was lost after the file went out, `unclear`; the same command again
  is then safe. `mail-serve --project NAME --role NAME` serves one connection on
  the lead's side and refuses outside its view. It writes a new file, whole or
  not at all, checks the text and never repairs it, puts a first line before a
  letter and a log that says they approve nothing, and never removes a file. A
  log is always sent escaped, with a bar before each line, and the service
  refuses one without. A log or a letter that holds a marker of the required
  list, the beginning of a key or a token, is refused. A result is one JSON
  object without a place for free text. Its key `request` names the request
  that it answers, and `project` and `role` the lead that asked: a result for
  another lead is refused before anything is written.
- `make suite` runs the whole test suite on one machine as groups side by
  side: `./tests/` in three groups, the other packages in one, and beside
  them `make test-patched`, `make test-canary`, `make test-ownerchannel` and
  `make test-devlaunch` one after another. It never takes a result from Go's
  test cache, prints each group's output, result and time, and fails when a
  group fails or did not run. `make suite GROUP=NAME` runs one group, and
  `sh scripts/suite.sh --list` prints the groups. An interrupted run stops
  its groups and keeps their logs. The four targets and CI are unchanged.
- Managed daemon status and startup logs report journal, desk, admin and
  seat gate readiness separately from read-only status.
- In the dev launch build, the holder of a managed lead can deliver the
  desk's messages through the injection fence, but only when its send table
  takes the start's runtime, version, permission mode, managed settings file
  and environment, each from what the start verified. The table has one row,
  on trial, for the Claude lead of the dev agent kit. The holder's status then
  says `takes_messages` while the lead runs. Before anything is written, the holder refuses a repeated
  message ID (the detail `the message id was used before`), a first line
  that is not the daemon's header for that ID, a forged header in the body,
  and a character that draws nothing. Each refusal writes nothing. The
  holder's journal says once per started launch whether the launch is
  sendable and, when it is not, which check refused it. The release and
  canary builds are unchanged.
- In the dev launch build with a verified phase 2 waiver, the managed desk
  serves `lead.interrupt`: one request that a running lead's holder write its
  interrupt key, under a control window that lists interrupt. The window status
  offers it (`offered_ops`) only while the lead's holder says in its status that
  it takes one (`takes_interrupt`). The daemon reads the waiver and asks the
  holder again at each interrupt, admits one to a lead in five seconds, and
  never sends one again by itself. Each interrupt has a durable admission and a
  receipt: `done` when the key was written, `not-done` when nothing was written,
  and `uncertain` otherwise. One refused before its admission is answered
  `interrupt-refused` with the reason. Release and canary builds, and a phase 1
  waiver, have no interrupt.
- In the dev launch build with a verified phase 2 waiver, the managed desk
  serves `lead.send`: one message, after a fixed header line, to a running
  lead's holder, under a control window that allows send. The window status
  offers send (`offered_ops`) only while the lead's holder says in its status
  that it takes messages (`takes_messages`), which its send table decides. Each
  send has a durable admission and a receipt: `done` when submitted, `not-done`
  with the holder's reason when nothing was written, and `uncertain` otherwise.
  An uncertain send locks its launch until a later send names it. The refusal
  of a send to a locked launch names the uncertain message, so the desk can
  name it to the owner after a new login too. The daemon
  never sends again by itself, admits six sends a minute per principal and
  never stores the text. Release and canary builds, and a phase 1 waiver, have
  no send.
- `ataniq-push-request` checks a push that a managed lead asked for and sends
  the collected commit to GitHub. It signs in as a GitHub App installed on
  that repository alone. Pushes and workflow runs use separate tokens.
  The lead puts one request file on its branch
  `ataniq/requests`. A merge into `develop` is taken from the lead's branch
  `ataniq/develop-next`, so its own `develop` moves only after the push. No
  branch `ataniq/...` goes to GitHub. The program compares the request with the
  mirror and with GitHub, runs a secret scan and a private-name scan over
  everything new, holds `.github/` and the files that its settings choose from
  the owner-first patterns of the project's intake policy to GitHub's `develop`
  or to contents that the owner accepted, and wants a passed test run and a
  review record that accepts exactly that merge commit before a merge goes to
  `develop`. The other owner-first files
  that a change touches are named for the reviewer and stop nothing. A failed
  step in any job of any attempt rules out the commit under every branch name.
  The program reads runs anew after the scans. It counts late runs even
  after another commit starts on the branch and withdraws ambiguous passes.
  It asks for every run of the commit in the test workflow. One that is
  known to belong to none of its starts can hold or fail the commit, but
  never pass it.
  Incomplete histories and repeated job ids stop a merge or restart.
  Every run of the commit must finish before a pass counts.
  The program pushes one commit id with git's lease, reads GitHub back and
  starts the test workflow once. A new request for the same branch and
  commit settles any unfinished push first. Each outcome is one line of JSON
  with a fixed word. When its settings say so, it deletes a feature branch once the
  merge is in `develop` there and nothing more was asked for or pushed to it.
  The commands are `check`, `push`, `push NONCE` for one request only,
  `push again COMMIT`, `verdict [COMMIT]` and `status`. A repeat reports a
  changed run verdict. Bare `verdict` skips a pushed merge and its head
  once both have final verdicts.
  With `--results DIR`, for all but `check` and `status`, it also writes each
  outcome of a request as a file that `ataniq-intake deliver --kind result`
  takes, with the nonce of the request in it, and delivers nothing itself.
  This includes final results found while checking other requests. A file
  with a final word can be recovered by `push` or `verdict` with that option.
  While a result of a request is missing, no newer one of it is written.
  Keep it until the journal records its delivery nonce. The journal belongs to
  one project, role and remote. A writable command can remove a cut-off
  first line that matches that journal. The program checks names against the mailbox
  rules. A full journal stops new pushes and can limit recovery.
  Nothing starts it yet and it is in no release: the coordinating lead or the
  owner builds and runs it by hand.
- Add an exchange policy for a throwaway project that works on a copy of the Qargi repository.
- The dev kits set up the recording of a managed lead's screen. The agent
  kit's first mode prints six more root steps for both profiles:
  `recordings` makes the recordings folder, the switch folder and the
  project's folder of the holder's uid and the desk group with mode 2750 and
  checks the free space, `recordings-age` writes one systemd-tmpfiles age
  rule that removes a recording 30 days after its last write and keeps the
  period file, and `recordings-on` writes the project's switch file with the
  length `7d`, all three right before the stamp; `recordings-off`,
  `recordings-remove` and `recordings-age-off` undo them at the end. The lead
  types the first three right after `prepare`, before the owner's sign-in.
  Every command of these steps that names a recordings path starts with a
  program of a closed list, and none reads a recording; the update mode
  prints none of them. The project name `capture` is refused. For a project
  that the owner has named disposable, a Claude lead's `--write` with
  `--capture-disposable PROJECT` also prints `capture-on`, the capture
  switch, and after the start the owner's `capture-export`, which copies the
  capture, root's, into a new folder `PROJECT-N` of a root folder beside the
  recordings folder and walks the copy, `capture-hand-over`, which gives the
  newest copy to the lead's account, and `capture-off`. The kit refuses the
  option (`capture`) without the agent rule on recordings in the checkout's
  `AGENTS.md`, and when it runs as the project's holder or workload account. The
  dev configuration kit renders `desk.conf` with a third line, `recordings=`
  and the dev layout's recordings folder, so that the desk shows each lead's
  recording state. Since an older desk refuses that key, the kit prints a
  read-only check after the file's line, `check desk.conf: ...`, that greps
  the installed desk for the words only a newer desk holds, and the guide's
  `seat-desk` step says how the line gets onto a machine that is already set
  up.
- The dev launch guide has a section on removing a project with the dev removal
  kit: who types each step, the owner's word file, every refusal and what stays
  behind. The kit's `--dry` prints the whole order of a removal: the last word to
  the lead to commit its work, the commands of the agent kit's `exchange-off`,
  the two runs of `admin retire` and the kit's own runs. Its plan says that
  exported captures stay. When only the cleanup of a removal is left, the kit
  leaves a workspace or an upstream that exists again at the old path, and an
  account or a group that exists again under an old name or number, with its
  files, processes and units: each may be a new project's. A word file approves
  one removal: the kit refuses one that is not younger than the mark of an
  earlier removal (`word-spent`).
- The dev removal kit now removes or keeps a project's recordings as the
  owner's word says. Both choices first remove the project's capture switch and
  recording switch. `recordings delete` then removes the project's recordings
  folder whole. `recordings keep` gives the folder to root and the desk group,
  so the desk can read the kept recordings until the age rule deletes them. A
  project that was provisioned again after a removal still has its old mark: the
  kit removes that mark first, so a stopped removal goes on where it stopped. The
  kit refuses the project name `capture`, a recordings folder that is a link
  and a switch that is not a regular file. It refuses `recordings keep` when a
  file in the folder has a second link or the desk group does not exist. It
  opens no recording and prints no
  recording's name.
- A dev removal kit plans the removal of one managed project on the scratch
  machine: its sandbox inputs, its launcher line, its workspace, the upstream
  the owner's word names, its recordings as that word says and its two
  accounts, with searches that prove no file of the accounts is left. The lead
  applies the plan as root, on that machine only, with the owner's word file
  and on confirmation of the plan's digest, which also binds the whole list of
  temporary files. The word comes before every root step of a removal, and a
  word is spent once the project is provisioned again or its lead is started.
  Only one run is at work at a time. The kit refuses a loaded exchange socket of
  the project, a workspace path of fewer than three components, a mount in the
  project's inputs folder, a cron table that names an account, a link in a cron
  folder that leads to no regular file of root's, and a script whose folders are
  not root's alone. Any other agent runs only its dry mode and its self-test.
  Its tests need `flock` of util-linux: `make doctor` and `make bootstrap` report
  it when it is missing.
- The managed daemon marks the directory row of a project that root's remove kit
  finished with, only while the project's lead and every coordinator of it are
  at rest. The row stays in the listing and keeps every operation.
- `ataniq-render egress` is the CONNECT proxy for managed leads. It tunnels TLS,
  without decrypting it, only to a fixed list of host names on port 443,
  refuses every other request before any name is resolved, and signs each
  answer with the `Ataniq-Egress` header. It serves only the managed network
  policy's list, and refuses to serve while that policy has no egress proxy. It
  counts its connection limit and its refusal lines for each local account, so
  one lead cannot take the connections of another.
- The install kit makes the egress proxy's own account and its socket and
  service units. The socket admits only 127.0.0.1, and the service denies local
  and private addresses. The kit starts neither. A host's own copy of a names
  file needs the three new `RENDER_EGRESS_` names, and `svc-users.sh --check`
  reports the account as missing until phase base has run again. The proxy
  refuses to run as any other account.
- A control window card whose operations list `interrupt` now says in plain
  words that the desk may stop what a lead named on the card is doing now,
  until the window closes, that the lead keeps running, and that an interrupt
  approves nothing. A card without `interrupt` shows the same text as before.
- A control window card whose operations list `send` now says in plain words
  that the desk may send messages to the leads named on the card until the
  window closes, and that a message approves nothing. A card without `send`
  shows the same text as before.
- In a dev launch build the desk can send messages to a managed Claude lead with
  the profile of the dev agent kit. This is on trial: it needs a phase 2 waiver
  and is meant for an attended sitting. No code holds it there: the owner's
  approval of a control window that allows sending is the gate. It holds for one
  Claude Code version
  (2.1.351), one permission mode (`acceptEdits`), one managed settings file and
  one environment. The environment is a new part of what the holder compares, so
  a lead started without the kit's visible cursor takes no messages. A turn of
  minutes no longer keeps such a lead from being sent messages, and a working line
  that starts with the plain sign `*` is seen. Desk sends to every other lead, and
  in every release, canary and owner channel build, are refused as before. The
  message fence of the canary build, which does not ask the send table, now takes
  the line that a finished turn of minutes leaves for rest too.
- Added an internal `--strict-delivery-v2` option for sandbox plans with a
  bound gate and an independently pinned probe. Delivery must succeed before
  the probe waits for release. Managed launches and waivers remain unchanged.
- The lead daemon guide has a runbook for a managed lead that stays `unknown`
  with the reason `unbound-unit`, and says who tries a failed stop again.
- The launcher sets a network limit on the workload unit of every managed lead,
  in the call that starts the unit. systemd denies the unit every IPv4 and IPv6
  address but `127.0.0.1` and `::1`, the lists of the policy `provider-only/1`.
  A workload without the limit cannot start, and a start is refused while the
  host's addresses cannot be read. After the start the launcher proves as root
  that systemd holds exactly these lists and that the kernel's filter programs
  are attached. The daemon takes the lead as started only after that proof. A
  start that is not proven does not go on: the daemon closes the launch. The
  launcher's journal keeps one line of each proof. The one way out is the
  host's egress proxy. Only managed leads have the filter; scratch and canary
  leads keep the open network. A managed lead has no IPv6. Holders are
  unchanged, and no stop depends on the limit or the proof.

### Changed

- The dev agent kit starts a Claude lead with `CLAUDE_CODE_ACCESSIBILITY=1` as
  the last entry of its environment. The client then keeps the terminal's own
  cursor visible, which the rules for a delivery into the lead's screen read. The
  environment is part of the pinned inputs, so the kit's Claude profile digest
  and its goldens change, and a lead that was provisioned before gets the
  setting only through the kit's `--update`. The stand-in is unchanged.
- The sign-in steps of the dev agent kit for a Claude lead say which entry on the
  account's page is the lead's login: one of the Claude Code entries, not a web,
  desktop or phone session. Ending such a session leaves the lead's login
  working. The steps also name the folder `backups`, which this build of the
  client makes beside the login. No step or command changed.
- `ah-fetch` removes the stage it switched to before it prints `ah-switch status`,
  after a passed and after a failed switch, so the status does not name a stage
  that is about to go.
- The sandbox start-up assertion on the environment (assertion 2) now also
  checks, in every identity mode, that the five capability sets (`CapInh`,
  `CapPrm`, `CapEff`, `CapBnd`, `CapAmb`) read from `/proc/self/status` are zero
  and that `NoNewPrivs` is 1. A non-zero set, or a no-new-privs flag that is not
  1, fails the assertion; a line that cannot be read is not-checked, as the ids
  are. The probe needs no new spec field for it.
- Each CI test job now runs `doctor` once through its Make target. A failed
  check still stops the job before testing.
- The lead registry no longer fills in a runtime or a model for a coordinator.
  Defining a coordinator without one of them is refused, and the message
  names the field. A journal written before this change, with the values
  filled in, opens and replays as before.
- The dev launch deploy keeps the running managed leads. Before it renames
  anything, the root helper lists the managed units, compares the running
  daemon's `managed-handover` line with the new daemon's `lead-handover` line,
  and prints `leads before N`, `leads plan keep|end|none`,
  `leads holder-build same|differs` and `leads closing N`. It refuses with
  `leads-would-end` when the restart would end running leads, and with
  `leads-unknown` when it cannot tell which run. After the restart it prints
  `leads after reattached R closed C`, and fails with `failed: leads` when a lead
  that was to be kept ended. A lead that was already closing before the deploy
  is no such lead. When no lead was loaded and the new daemon still closed one,
  the deploy is a success with one `notice:` line. A loaded lead alone no longer
  stops the deploy: `refused: leads-loaded` is gone, and `--end-leads` now lets
  the helper install although leads end. The first deploy of this change still
  ends the leads, because the running daemon does not write its line yet, so it
  needs `--end-leads`. The deploy helper must be reinstalled first, from the
  checkout that runs `deploy.sh`.
- The dev launch deploy kit restarts a running egress proxy service on the new
  executable, after the render units, and never touches its socket unit. While
  the service runs, a deploy needs a live dev waiver, as for the render
  services. The root helper changed: reinstall it before the next deploy, which
  is refused with `refused: helper-mismatch` until then.
- The managed desk shows the selected launch epoch and full intent when
  space permits, marks stale records and displays `Provider unverified`
  before, during and after viewing lead output.
- The desk says `lead ended` on the selection row when the holder of a viewed
  lead reports that the lead has ended. Before, the view closed without a
  reason. An ordinary stop of a managed lead shows this text too: its holder now
  sends the report before it closes. If the holder has not read the end of the
  lead's terminal and written its final record in time, or the desk has not
  taken the output still on its way within half a second, the desk shows
  `view ended by the holder`.
- The terminal desk names the lead of a result line while another lead is
  selected, as in `for tools/lead`. After a lost connection the result of an
  earlier message no longer looks like one of the lead selected then, and a
  settled result that `j` or `k` took off the screen does not come back.
  When the connection is lost while a confirmation is open, the desk now says
  what was not sent, as in `Stop not sent`. Under an uncertain result the line
  starts with `Later`, so that it does not read as the answer to that result.
  The desk's rows are now told apart by weight, a rule line and reverse video,
  never by colour. The code to compare with the phone is the most visible row
  while it waits, and the lead's pane keeps its size.
  The keys stand in groups for looking, the lead, the window and the desk, and
  a narrow terminal drops whole keys instead of cutting one. `c close window`,
  `L lock desk` and the two stops stay longer than the keys that ask for
  something or write to a lead.
- The managed desk shows `Removed project` for a project that root's remove kit
  finished with and that is at rest, and lists such rows after all others. They
  stay in the selection, and every key works on them as before.
- In the dev launch build only, `ataniqd-devlaunch admin define` records the
  runtime, version and permission mode of root's inputs file when the card's
  provider class is `ask`, `plan` or `accept-edits`. It records `in-definition`
  for the model and the effort. A `stand-in` lead's record is unchanged, and the
  class is accepted only in the shape the agent kit writes, with no argument and
  no environment. Define refuses any other class and a file without a card. A
  start card is refused while the record differs from the file, and the journal
  says to run define again.
- The dev launch deploy kit builds, installs and pins a twelfth executable, the
  release `ataniq-intake`, untagged and last in every list, so that the
  exchange runs a collector from a deployed commit that root installed. The
  dev waiver's `builds` do not change and no unit is restarted for it. The root
  helper changed: reinstall it before the next deploy, which is refused with
  `refused: helper-mismatch` until then. Once it is reinstalled, a deploy from
  a checkout without this change is refused the same way.
- The lead injection guide now says when the dev launch build may offer desk
  messages to a managed lead. On trial, on the scratch machine only, for a
  disposable project and under a dev waiver of phase 2, messages are sent only
  in an attended sitting with the owner present, which runs the cases in which
  nothing may be written before the first delivery. Outside such a sitting a
  send may be offered only after one passed every live case but I-3 and I-4b
  for that version. Those two stay owed: they must pass before a profile that
  prompts may receive messages, and before any release build offers send. For
  a managed lead, the delivery is confirmed on its screen by a committed file's
  blob ID, which is weaker evidence than the conversation file.
- The configuration kit's line on a phase 2 waiver now also says that the desk
  may interrupt a running lead when a control window lists interrupt, and that
  a message or an interrupt approves nothing. The owner reads it before they
  install such a waiver. The draft, its phases and its refusals are unchanged.
- The console's banner over an ended terminal stream now speaks of an agent's
  terminal and its own background process, no longer of one provider's terminal
  and daemon.
- The front page says in plain words what Ataniq is for, what works today and how to try the console. The detail moved to `docs/status.md`.
- The managed lead holder now hashes an agent executable of up to 512 MiB
  instead of 256 MiB, because a provider's agent is one large file. Its pasta,
  bubblewrap and probe executables keep the limit of 256 MiB.
- `ataniq-intake` treats a failed check of a policy as final for the files it
  ran on. A run of `verify --policy FILE` that ends by itself with a status
  other than 0 after a gate has begun is stored with the tree of the tip and
  prints a `Final:` line right after `Outcome: fail`. Another `verify --policy` of that
  commit, or of any commit with the same tree, is refused before anything
  starts with `refused: check-failed-final:`, the commit and the time of the
  failed run, and exit status 1. `review --policy --records` prints a
  `Failed check:` line before the verdict and counts no pass, and both forms of
  `integrate --policy` refuse the tip with the same words, whatever the newest
  record says. A stopped run, a run that ended before its first gate and a
  pass with cut output give no verdict and may be repeated. A new policy file
  starts anew. Without `--policy` nothing changes. `verify --tip ID` is new,
  with and without a policy: it takes the full commit id that the caller means
  to check and refuses with `refused: tip-moved:` when the branch is at another
  commit.
- A managed start that the launcher refuses because it cannot use the host's own
  addresses now writes one line with the reason to the launcher's journal, as a
  refusal for the vsock mode does. The line names no address.
- Managed starts now need `net.vsock.child_ns_mode = local` on the host. The
  launcher reads the value at the start of the holder and again at the start of
  the workload, and refuses both without it, so that a lead's sandbox on a
  virtual machine cannot reach the host or the hypervisor over vsock. A host
  whose kernel has no such setting, or whose vsock module is not loaded, starts
  no managed lead. The launcher only reads the value; root sets it. The kernel
  keeps the first value written until a reboot, so set it at boot, after the
  vsock module is loaded, and reboot if another value was already written. Until
  it reads `local`, the daemon refuses a start before it asks for a card, and the
  reason is in the daemon's log. If the value changes after the daemon's last
  check, the desk shows only the general words that the start failed, after the
  approval is spent. The reason is then in the launcher's journal, in the line
  that begins with `ataniq-launcher: start refused: unit`. No stop depends on the
  value.
- `make test` now starts with `./tests/`, the slowest package, so a run ends
  sooner. It prints nothing until that package ends, and a failure in another
  package shows only then.
- The managed daemon takes one message at a time for each lead, no longer one
  for all leads, so a lead whose holder does not answer no longer delays
  messages that another desk sends to other leads. The limit of six messages a
  minute still counts all leads together.
- The daemon's log now says what happened at a managed start. A refused
  preflight is logged as `start plan of ROLE: refused CODE`, which replaces the
  line with `no card is asked for`: that line was false when the refusal came
  after a card, when the desk sent the approved start or in the last check
  before the bind. The log also has a result line for each desk start that was
  admitted, in the form that a start of the root desk or the seat already had:
  it begins with `managed start of PROJECT/lead, card` and holds codes only.
- In the dev launch build, managed leads run on over a planned restart of the
  daemon: a deploy, or a renewal of the waiver followed by a restart. The daemon
  that stops hands its running leads over in a one-use file in memory storage,
  and the next one takes back each lead that it can prove to run on as it did,
  without a new start card. It closes all others, as after any other restart, and
  logs what became of each lead and a line
  `managed-leads handed=N reattached=N closed=N`. If `kernel.yama.ptrace_scope`
  is below 2, which also refuses every start, it takes no lead back and logs
  `ptrace-floor`. A lead that was taken back
  keeps its build and still ends with the waiver that it was started under. To
  end all leads at a restart, stop them at the desk first. The new command
  `ataniqd-devlaunch lead-handover` prints which leads a build can take back, as
  `lead-handover format=1 auth=3-3`, and the running daemon logs the same of
  itself as `managed-handover format=1 auth=3-3`, at its start and every 10
  minutes.
- The start card of a provider lead uses the vocabulary of the launch policy.
  The permission mode can have capital letters, so the card shows a provider's
  own mode name, for example `acceptEdits`. The provider's name and the class
  stay lower case. Update the seat and the daemon together: an older seat
  refuses a card whose mode has a capital. After such a card was decided, the
  seat cannot go back to an older build without its journal reading as damaged.
  In the dev launch build, `admin define` and every start refuse a card whose
  provider name or build is not the runtime or version that the inputs file
  states (`card-provider` in the journal), or whose mode is in no argument of
  the agent (`card-mode`). They do not check the executable or judge the other
  arguments.
- The sandbox profile is version 5 and names its network policy. Managed starts
  use `provider-only/1`: IPv4 only, no DNS, and one forwarded loopback port to
  the host's egress proxy, which the lead's environment names. Scratch, canary
  and qualification starts keep `open`, the network they had. Every pinned
  profile digest must be made again, and a managed inputs file needs the
  policy's egress text and egress revision on its card: the daemon's planner,
  the holder, the starter and the prepare step refuse an older card. The policy
  lists the addresses to deny, and the address filter that the launcher sets on
  the lead's systemd unit blocks them.
- The agent rules give the coordinating lead a standing permission on the
  scratch machine, until 2027-01-15 or until a lead of a project that the owner
  keeps is signed in there: the kits' printed `root, owner` steps except the
  sign-ins and captures, the reinstall of the deploy helper, the start of the
  witness, a renewal of the waiver within its present limits, and throwaway
  projects that start empty. The dev guide lists what stays the owner's.
- On the phone, a control window, its renewal, a start and an unlock are
  approved by one press and hold, or by a tap and a confirmation, and the button
  names both. While it is held it says `Keep holding`, then `Release to
  approve`, and on release the phone asks for the passkey at once. What is
  approved and its code stand right above the button. Letting go early, moving
  off the button, scrolling, a second finger, another mouse button or a hold
  that is ready and not let go for 10 seconds sends nothing, and the page says
  so. Space and Enter work the same way. The two steps also open when the phone
  refuses the passkey at once after a hold. The confirm button takes no tap for
  0.7 seconds after it appears, so a quick second tap decides nothing. Deny, the
  cards that add or remove a passkey and the project cards keep their two steps.
  Assistive tools are not tried on a real phone.
- The seat shows a control card as soft panels, in light and dark: a large
  title that says what is asked, the code with the time the request ends, the
  facts in named groups, one a row, then the decision. On a window card the
  time the window would close is a group of its own. The buttons name what they
  decide, such as `Deny window`, and a card that ended says so at the top and no
  longer asks to compare its code. On every card page the
  confirmation of a decision is a heading that takes the focus, so no button
  that decides has it, and the confirm button keeps the look of the button
  tapped: Deny stays outlined in red. Cancel gives the focus back to that
  button.
- The seat's Desk page shows the requests that wait first, each with the time it
  ends, then what needs attention (a locked desk, a brake that is off, a new
  passkey), then each desk and each paired passkey as a panel with its facts and
  its own buttons. While a control window is open, every seat page shows a
  compact strip above its content: what is open, and the outlined buttons `Close
  window`, `Lock this desk` and `Brake off for this desk`, side by side where
  they fit. On a wide screen the strip, and the notice of a new passkey, no
  longer push the content into the narrow column of the links. The links of the
  seat's parts stand in a row of their own under the name of the seat.
- The seat's lists of waiting desk requests, on Now and on Desk control, show
  each card's short code in place of its long id, so a request can be matched
  with the console before it is opened. The decision and the comparison of the
  code stay on the card's own page. The seat and the daemon must be updated
  together: an older seat cannot read the new list, and an older daemon sends no
  code to show.
- The seat's Cards page is headed `Now` and lists what waits from two sources,
  each with its own result: `Desk requests`, the control requests of the desk, and
  `Project cards`. Each says how many wait, that none waits, that it is
  unavailable, or that this machine does not offer it. A list that cannot be read
  no longer replaces the page with an error or hides the other list, and never
  reads as empty, and a managed desk that offers control alone gets the page with
  its requests. New desk requests do not appear on an open page by themselves: the
  page says so, and says that nothing was waiting only with its time. A desk
  request decided on the phone is gone from the next page at once. Held cards,
  and records whose outcome is unknown, stand under `Needs attention`; `Recent
  activity` replaces `Recent`. A project card's row shows the time it ends, not
  only how long until then.
- The seat's pages have one look: the same large title, group names, panels and
  buttons on each. What a lead or an agent wrote stands in a warm, strongly
  rounded block with an edge on its left, and above the block the seat says whose
  words they are. What the seat says itself, or takes from the machine, stands on
  the ground or on a square panel.
- In a lead's conversation each message says "The lead's words, not checked"
  beside its time. A system entry that is shortened no longer says that the lead
  wrote more. A lead whose state the desk does not know is marked in the list.
- The page of a project card has the order of a desk card: what is asked, the
  binding and the end of the card, the lead's note, the facts in named groups,
  and then the decision, with Deny below Approve and a divider between them. The
  rule that flagged a path now stands in a block of its own, not in the seat's
  words. A card that ended says until when it could be decided.
- On the pairing page the words are larger, a row for each, below the sentence
  that says to compare them, and a mismatch stands in a red frame above them. The
  login page says who can log in before its button. The directory of several
  gates marks the list you are in.
- In the new-project pages each question is a panel, and the sentence that an
  answer starts nothing stands above the button instead of below it. The plan and
  the summary have the same named groups as the cards.
- A managed start now checks the network limit from inside the sandbox before
  the agent runs. The probe sends one empty datagram to each of the policy's
  denied test addresses, and the start is refused unless every one is refused.
  It is also refused unless raw sockets are refused, there is no DNS, and the
  host's egress proxy opens a tunnel to the provider's host, refuses three
  others and signs each answer. It is also refused unless the sandbox's vsock
  namespace mode is `local` and vsock reaches neither the hypervisor nor the
  host. A machine without a transport to a hypervisor passes that part. This
  check needs three things of the host, and without any one of them no managed
  lead can start: a kernel with vsock namespaces (one that has the setting
  `net.vsock.ns_mode`); the kernel's vsock module loaded at boot, before
  `net.vsock.child_ns_mode = local` is applied; and IPv6 not disabled in the
  kernel. It also needs the egress proxy's socket up and the unprivileged port
  start above the proxy's port. The holder refuses a starter whose spec holds
  other addresses than the policy's or marks a check optional. The holder, the
  probe and the starter must come from one build: the formats of the probe's
  spec and report changed. Scratch, canary and qualification starts ask for no
  limit and send nothing.
- `make suite` names the packages that failed below the output of each group
  that failed, in one line before the group's result line. A group whose log
  names no failed package, such as one that failed in `doctor`, says
  `(none named)`. A group that passed has no such line.
- The dev unit proof's network group proves the network policy of managed starts,
  `provider-only/1`: the unit's two address lists, refused raw sockets, a refused
  name lookup, the host's port floor and the egress proxy's units. Three further
  cases run only with an option: a tunnel to a provider host and the proxy's
  refusal of a name that is not listed, both with `--provider-host`, and a vsock
  connection with `--try-vsock`.
- With `--provider-host` the dev unit proof also asks the egress proxy for a
  tunnel to a name that is not listed, `egress-refusal-check.invalid`. The new
  case `net-proxy-refusal` passes only on status 403 with the policy's signature.
  The judged case `net-loopback-other-port` replaces the observation
  `net-dns-other-port`, which could come out only one way. It shows that the
  sandbox does not reach another port of the host's loopback address.
- The dev profile's work settings for Claude Code give the guard hook 20 seconds
  instead of 10, since Qargi's guard judges the calls of the lead's agents in it. They
  also put the temporary folders of these agents into the folder of Qargi's runs and
  pin `LD_AUDIT` to empty.
- The dev profile's work settings for Claude Code also let the lead and its agents
  read and edit files in `/home/lead/.cache/qargi-runs`, the folder of Qargi's runs.
  Without this an agent could not read its own task. Everything else outside the work
  tree stays closed to the file tools.

### Fixed

- The authority host's pull helper `ah-fetch` no longer goes on when you were
  not shown what you decide on. A stage summary that could not be written to
  the terminal whole stops the run before the signature and removes the stage,
  and a dry run's output that could not be shown whole stops it before the
  question and keeps the signed stage for `ah-fetch --resume ID`. The result of
  the switch never depends on the terminal. The helper's check of its sandbox
  accepts only ssh's own refusal line, with at most one control byte at its
  end. The pull qualification fails a check whose evidence it could not read:
  a failed `systemctl show`, an unreadable `sshd.log` or a failed
  `nft list ruleset`.
- `ah-switch` no longer refuses a release because a drop-in folder of the host
  holds a link to a file that does not exist, when that link cannot change the
  unit. If another drop-in of the host with that name has text, it still
  refuses, now naming both files.
- `ah-switch` now refuses a release when a drop-in folder of the host that
  applies to one of its units cannot be read: a loop of links, a link that
  climbs above the root, a missing permission or a listing that breaks off. It
  passed over such a folder before, with any drop-in in it. A folder that does
  not exist is still no fault, and a rollback still goes on.
- The unit environment check of `ah-switch` now reads `/opt/authority-host` as
  the switch will leave it. A drop-in, a drop-in folder or an environment file
  that the host links through `current` or `previous` was read in the wrong
  release, so the check could pass a release that starts a service without a
  variable, or refuse a good one. A refusal now names the place such a link
  leads to after the switch, the file whose empty line dropped a variable, and
  what to correct: a file or link of the host, or the release.
- `ah-switch` now checks the unit environment again after the package step. The
  packages can install a drop-in, an environment file or the target of a
  dangling link, and the switch went on without reading them. A refusal there
  leaves `current` where it was, stops the decision services and keeps
  decisions inhibited, as every failure after a package step does: correct what
  it names, acknowledge the outcome and switch to the same release again
  without `--from`. A dry run says that it cannot see what the packages change.
- `ah-switch` now refuses a release one of whose units requires an environment
  file (`EnvironmentFile=` without a leading `-`) that does not exist, also when
  no variable is missing, because systemd would not start that unit. The check
  looked at missing variables only, so a stage passed such a release, the owner
  signed it, and the switch failed later. The refusal names the file and what to
  correct. An empty file is enough when the unit lacks no variable. A stage also
  refuses a required path with a specifier that the switch does not resolve in a
  unit that uses no variable. A glob that the switch does not read as systemd
  does (`[!a]*`, a character class, an unclosed `[`) is handled as such a path:
  the check says that it did not look. Because the file may set them, it does not
  refuse the unit's variables that are missing or empty before that path, only
  one that a later environment file sets empty. A required file that cannot be
  read no longer hides the faults of the other units, and a required path that
  is not absolute is named as such. A rollback warns and goes on.
- `ah-switch stage` with `--second-builder-digest` no longer stages a folder
  that was put in the place of the archive while the stage began. It dropped
  the digest without a word, so the owner believed that it was compared. The
  stage now fails with `file-changed` and keeps nothing.
- The unit environment check of `ah-switch` now counts a drop-in that a release
  ships only when a link of the host leads to it, because systemd reads no
  other. It applied every drop-in of the release before, so it could pass a
  release that starts a service without a variable, or refuse a good one. When
  such a drop-in would set a missing variable, the message names it and, when
  that link alone would set the variable, the link to make. The link can be made
  before the switch.
- Attaching as the writer: a key, a paste or a size typed in the instant the
  writer role came back could be lost. The input is now open from the moment
  the status says writer again.
- Canary pass B preparation, both sandbox checks, preflight and step 9 now
  require `--version` to exit 0 and print exactly one line across both streams,
  either the expected version alone or the version followed by ` (Claude Code)`.
  Run `canary-run.sh --self-test` to check the rule offline. The scratch-seat
  instructions give the owner the same rule for the manual check.
- The second epoch of canary pass A can end `submitted` again. The fence presses
  Enter only when the message, or one new pasted-text marker, stands alone in the
  composer, and the replay screens the run kit copied show text and two markers.
  `canary-prepare.sh` now copies two screens recorded from Claude Code 2.1.351,
  an empty composer and then one marker alone, and gives the stand-in's config
  the version, footer mode (`acceptEdits`) and screen size (80 by 24) that belong
  to them. Prepare a new root for pass A: one made earlier keeps the old screens.
  The client version, footer mode and screen size of pass B are unchanged.
- The authority host's deploy guide, the known host step: a newer OpenSSH makes
  `ssh-keyscan` write a comment line that starts with `#` as well as the key,
  so the line count of the key file was wrong on a good host. The command now
  drops the comment line before it writes the file.
- The desk now says `Key missed. Press again.` in its footer when it has dropped
  a key that would have done something, such as the `y` of a confirmation that
  arrives while the desk reads the directory again and finds a change. Before,
  the prompt stayed up and nothing told you that the key was lost. A dropped key
  never acts, so the note proves that nothing was sent for it. A key that can
  still act shows `Key waits.` instead, and at a prompt any other key cancels it.
- The desk no longer loses a key typed in the instant after a screen appears. The
  key waits until the desk is ready for it, and acts only on the screen it was
  typed at. A new screen discards it, and so does, at a prompt, a resize or the
  end of that prompt. At a prompt a cancelling key takes its place. Outside the
  compose screen another key typed meanwhile, an arrow key too, is dropped
  while the key that waits would do something, and takes the place of one that
  would do nothing. If a key that waits would do something, the footer says
  `Key waits.` until the desk takes or drops it.
- A key pressed while the managed desk refreshes its data now waits, with the
  note `Key waits.` if it would do something, and acts when the refresh changed
  nothing, so the `y` of a start or a stop no longer has to be pressed again. If
  anything on the screen or anything the key could act on changed, the desk still
  drops the key, sends nothing for it and shows `Key missed. Press again.` if the
  key would still do something. On the compose screen a waiting Ctrl-S is dropped,
  with that note, when you type on.
- The AI host desk kit's check now refuses a `desk.conf` with a byte that is not
  printable ASCII, a tab, a carriage return or a line feed, and reports a
  `recordings` line that names the dev launch's folder. It no longer lists the
  home folder of an account that is not a desk account.
- The AI host desk kit's check now reports a folder in a desk home that is on
  another filesystem, which the check does not search.
- The AI host desk kit's check now also reports a second name (an alias) of the
  desk socket's unit, whose drop-ins systemd would apply to the unit, and a
  folder for the drop-ins of all socket units that is on another filesystem,
  which the check does not search.
- The AI host desk kit's check now also reports drop-ins that reach the desk
  socket's unit by a prefix folder or by the folder for all socket units, and a
  unit that names another service or accepts connections one by one. It reads the
  login manager's main configuration file from the first of `/etc/systemd`,
  `/run/systemd` and the two vendor folders that has one, not only from
  `/etc/systemd`.
- The AI host desk kit's check now refuses the desk socket's unit when a folder
  above it is a link, is not root's or can be written by others. It does not
  read the unit through such a link, nor when the unit, `/etc/systemd` or
  `/etc/systemd/system` is not root's or can be written by others.
- The desk keeps an unresolved start, stop or brake-stop across reconnects
  in the same login. Press `r` to read its receipt without replaying the
  command. The full command ID fits even at 24 columns. You can still
  brake a different lead and use `n` to cycle through unresolved IDs.
  On exit the desk prints each unresolved operation and its full ID.
- Managed desk recovery now accepts the missing event that puts 1,024 waiting
  events back in order. A 1,025th event that also has to wait still stops
  recovery.
- The forced desk now offers `x` for a verified root emergency Stop. The
  header and confirmation say `ROOT stop-only`. The desk rechecks the
  selected launch, window and coordinator count before sending the stop.
- In the dev launch build with a phase 2 waiver, the window status, a window
  request that names send and a send ask the lead's holder whether it takes
  messages within one bound of 300 ms, connecting once. A holder that ended,
  refuses or does not answer is "takes no messages" at once, so the desk no
  longer loses its session, and with it the stop, on that lead's row. A send
  that the daemon refuses before its admission (the waiver, the rate, a lead
  that takes no messages, no home session, no window that allows it) is
  answered `send-refused` with a reason word instead of `forbidden`. The desk
  shows `not sent:` with plain words, keeps the draft, the session and the
  window, and the next try gets a new command ID, where it ended the session
  with the outcome unknown before. An older desk shows the refusal's code and
  keeps the draft.
- The desk no longer loses the view of a lead with little output when its
  renderer takes more than five seconds to start. The daemon now waits up to 20
  seconds for the desk to take a line of a view. When a lead's renderer has
  failed too often, the desk now shows `view failed: too many restarts` instead
  of `View unavailable`, and asks the daemon for nothing. A renderer that dies as
  soon as it is started now counts as a failure.
- Unused desk view tokens expire after 30 seconds. If repeated connection
  failures use all 16 slots, you can reopen a view as slots expire without
  reconnecting the desk or losing your control window.
- In the dev launch build a refused admin command, such as a mistyped
  `admin define`, prints the usage with that build's own admin commands. It
  printed the usage of the release build, which did not name `admin define`.
- Dev launch deploy refuses an existing managed store without its control
  pin before replacement. A restarted daemon must report ready control
  components in its own invocation before deploy can succeed.
- Dev launch deploy refuses a failed daemon, a populated control store
  owned by the wrong account or a pin length incompatible with the daemon
  state before replacing files. An inactive first install remains possible.
- The dev launch configuration kit's `waiver.draft.json` now pins the render
  pair, `ataniq-render` and `ataniq-render-witness`, when the launcher's digests
  file pins both, and neither when it pins neither. Before, it left the pair out
  and a waiver installed as drafted blocked the render broker until the next
  deploy. The kit skips the draft, with its reason, when the file pins only one
  of the pair, one of them twice or one with a digest that is not 64 lower-case
  hex digits.
- The lead holder no longer wakes up to a thousand times a second while a
  viewer's screen check is due and the lead's output stands in the middle of an
  escape sequence.
- The lead holder now reports a failure if it cannot sync the exit event or
  open, sync or close the state directory after renaming `final.json`. It keeps
  the visible record even when its durability is uncertain.
- `ataniq-holder` now reports a failure if it cannot confirm that the final
  record and event log are durable, even when `final.json` is visible. This
  includes managed sessions. The holder keeps any earlier failure status and
  omits private error details from shutdown diagnostics.
- The managed holder keeps the starter's single connection if the daemon
  reads OK just before the holder records the authenticated launch spec.
  A failed acknowledgement still closes the connection.
- The lead holder now answers a control request it has carried out, such as a
  stop, before it closes its connections. A lead that ended at once could close
  them first, so the stop looked failed to the one who asked. The holder waits
  for such answers at most a quarter of a second.
- The managed lead holder now leaves time to write its final record when it is
  stopped while the lead's terminal is open. It waits 1 second for the terminal
  to end, not 2. A lead that needs longer is recorded with its stream not ended.
  A view that is dropped as too slow now gets its reason if it reads again
  within 2 s. Before, it had half a second.
- The event log of a managed lead could lack its last line `start-end` when the
  holder closed the log first. The holder now waits up to 100 ms for that line.
- `ataniq-home check` and `serve --check` print `home check ok` only when the
  installation binding is absent, not configured or valid for this store, and
  its ledger replays. A binding that `status` calls `invalid` or `unknown` is
  refused, with the owner's next step for an identity mismatch. The check
  before the enrollment still passes, and the check still writes nothing and
  asks no witness, so it does not find an older state restored in place. The
  advice after an identity mismatch and the guide now name the rule, not one
  filesystem: the identifier follows the block device number on some
  filesystems, for example xfs, vfat and f2fs. On ext4 or btrfs, and when you
  are not sure, do not retire the home. The guide also says that
  `btrfs subvolume show` prints a `Parent UUID` line for every subvolume, and
  that a snapshot's line holds a UUID.
- When a lead's start found that the daemon's launch registry and the home's
  launch log hold different records at the same place, it refused that start and
  told nobody. The owner now gets the same notice as from the regular catch-up
  with the home, once for one fork. From then on every start is refused, also of
  other leads, until the next launch check on a new connection to the home,
  because two records at one place of a log that only grows are a real fork and
  not a race. Stops still work.
- A read that the home had handed to the poll of a witness that had just stopped
  failed at once with an unavailable error. The home now offers such a read once
  more, inside the same 30 seconds, so the restarted witness can answer it; a
  session read that is offered twice may renew the same session's lease twice. A
  claim, an advance or any other change is never offered again in this way, and
  an answer or a refusal from the witness stays final.
- A home on btrfs starts again after a reboot. New enrollments recognise the
  store by the filesystem identifier and inode (binding version 2). Earlier
  versions pinned the device number, which btrfs assigns anew at each mount, and
  refused with `store identity mismatch`. A plain copy, a btrfs snapshot or
  another filesystem at the enrolled path is still refused. A block-level copy
  of the whole filesystem (an LVM snapshot or a `dd` image) is no longer refused
  by this check when it sits on another device. The witness head comparison is
  what detects an outdated one. Nothing detects a copy at the same head. Only
  the witness session keeps two from running at once. On xfs the identifier
  follows the block device number, so a version 2 home there is still refused
  when that number changes, by a reboot or in such a copy. Version 1 bindings
  are read as before and are not converted. Retire a version 1 home on btrfs and
  enroll a new root at the next epoch, and keep its old records. An enrollment
  that an earlier version prepared and did not finalize must start again in a
  new root. Managed commands now print the owner's next step when the binding
  does not match the store.
- The control journal now rejects out-of-order key-add records on replay,
  including approvals without a request, keys added without approval and
  duplicate final records. Older journals that voided a request before
  approval still open.
- `ataniqd init --managed` now seals control history for a new identity and
  verifies it on repeat. A clean `init --restored` seals the new incarnation.
  Both commands check the state directory and its ancestors before writing
  the daemon lock or identity.
  `check-key-add-rollback` refuses missing, replaced or unsealed history even
  before the first key addition.
- The managed daemon now writes to its log that a passkey may have been copied,
  when a login or a control decision reports a sign counter that did not grow.
  The use is still not refused. It also logs a counter it could not keep and a
  confirmed pairing whose passkey could not be put on the key list. These lines
  were dropped before.
- A managed desk view shows the lead's current screen as soon as it opens and
  after a resync, even if the lead is quiet. The desk also says when it is
  waiting for the screen, when the screen did not arrive in time, when the view
  connection was lost and when nothing has come for 30 seconds. Opening and
  closing a view many times no longer uses up its renderer restarts.
- Managed startup leaves a clean control journal and its seal intact when the
  clock is behind the recorded history. After correcting the clock, restart
  the daemon to recover the desk with its restrictions still in force.
- A managed lead now starts with pasta versions that refuse a listening address
  with `-T`. pasta ended at once with the forward of the policy
  `provider-only/1`, so no managed lead could start under it. Managed starts use
  the new policy `provider-only/2`. It names no listening address and is
  otherwise the same: the same hosts, address lists and ports. Its egress
  revision on the start card is 4, and every pinned profile digest changes.
  Render each managed inputs file again before the next start. A file with the
  old revision is refused. Update the daemon, the launcher, the holder, the probe
  and the egress proxy together: the proxy signs its answers with the policy's
  name.
- The authority host's no-AI check now refuses a `--release` that is a link,
  such as `releases/current`, for the check and for `ports`, with exit status 2
  and one line, `--release ... is a link`. It took the last component of the
  path for the release's ID, so a link gave false decision-exec and
  witness-isolation findings for sound units. Give the release folder itself,
  `releases/ID`: `readlink -f` prints it.
- A lead with a background task that its client reports as open no longer reads
  as idle, so no message is sent to it while that task runs. The status reports
  of a task (OSC 7501 with an `id`) replaced those of the session: a session
  report hid an open task, and a task that closed left the session unknown. A
  task whose close is lost, or a report of a task that cannot be read, keeps the
  lead `working` until it is started again.
- The daemon's start planner refuses an inputs file whose card states other
  network words than the network policy of managed starts, before any card is
  raised, with the code `egress-words, render the inputs again`.
- `ataniq-push-request --results` keeps each request's files in journal order
  after a rerun or an interrupted branch deletion. If a disk fills up, a later
  `push` or `verdict` recovers a missing failure for every push of the commit.
- In the dev launch build, a recorder that fell behind the lead's output no
  longer waits without an end for a fresh screen while it reports `recording`.
  After 30 seconds it reports `no-snapshot` and tries again a minute later.
  What was recorded before stays.
- In the dev launch build, the holder's recorder reports `recording` only
  once a screen was written, and `snapshot-wait` from its attach until then.
  A connection that gives no screen within 30 seconds is ended with
  `no-snapshot` and tried again a minute later, so a lead whose output never
  comes to a quiet point no longer shows as recording while nothing is
  written.
- A managed lead's next start now removes the runtime folders that its earlier
  launches on the same boot left behind. Before, a launch that ran kept its
  folders until the next reboot. The daemon asks the launcher to retire them
  before the start's bind, newest first and at most eight at a time. A failed
  retire never changes the start's result, but a slow removal can delay the
  start: the daemon stops waiting after three seconds, and the launcher
  finishes the removal before it serves the start. A launch of an earlier
  boot is left to the reboot, which already emptied its folders.
- Output that scrolls blank lines off the screen in a loop no longer stalls a
  session view that keeps the rows that scroll off. 64 KiB of it could keep the
  view busy for most of a minute on the largest terminal.
- Closing the seat gate client now clears the connection immediately, even
  when the client closes before its supervisor starts. The supervisor waits
  for the first session's workers to finish.
- A phone whose session ends while its decision is on the way to the seat is
  told that the session ended, and no longer that a decision was sent. Nothing
  was sent.
- A phone session that ends (a logout, a new login, a revoked key) while a
  decision waits for the passkey now frees that decision's place at the desk
  at once instead of holding it for up to 5 minutes, so the next tap is not
  told that the desk is busy because of it. A decision that was already sent is
  not affected.
- `ataniq-seat --origin-file` now follows the rules of the origin file on the
  lead host. An origin file that is a link, or that group or others can write,
  now stops the seat at its start. Before you update the seat, replace a link
  with a regular file and remove those write permissions. The first line is the
  origin, and further lines no longer stop the seat. A first line that cannot
  be read as an origin is refused with `--origin-file: the first line is not an
  origin`, in place of words that named `--origin`, a flag that was not given.
  The message holds neither the line nor the path.
- An error page of the seat now keeps the row of links to the other parts while
  you are logged in, so a Desk page that failed no longer leaves you with the
  way back to the cards alone. The row shows only the parts the seat knows are
  offered. An error page without a live login has no row.
- `ataniq-seat check-journal-rollback` now refuses when the seat journal holds a
  decision on a start card whose permission mode has a capital letter, for
  example `acceptEdits`. A seat older than these modes reads such a journal as
  damaged and refuses every control decision. Before, the check passed. If this
  is the only reason it prints, a seat that knows these modes may still be
  installed.
- A managed start of the dev launch build that a check refuses now says whether a
  check inside or outside the sandbox refused it. When the holder judged the
  whole report, it said `not-qualified` for every such start.
- The AI host service-user check now also reports a second name (an alias) of
  the desk's or the launcher's socket unit, a unit folder that is a link or that
  others can write, and a desk socket unit that is not a file of root or that
  others can write, and searches a unit path that is itself a link.
- The AI host service-user check now also reports drop-ins that reach the desk's
  or the launcher's socket unit by a prefix folder or by the folder for all
  socket units.
- The AI host service-user check no longer reads the desk socket unit through a
  link. It reports the link.
- `make test-canary`, `make test-ownerchannel` and `make test-devlaunch` stop
  before testing if a scan or package list command fails, even after printing
  partial results. A scan with no matches still selects `./tests/`.
- A view of a lead whose output stopped inside a control sequence, as when the
  lead hangs in the middle of a write, no longer stays empty until the desk
  gives up with `screen not received`. After five seconds the holder sends a
  still picture of the screen, and the view goes on by itself from a new
  snapshot when the output does. The holder's status counts these pictures as
  `still_pictures`.
- A managed start on a host whose `net.vsock.child_ns_mode` is not `local` no
  longer uses up the owner's approval. The daemon now reads the value before it
  asks for a start card, and again before it binds the launch. It refuses any
  other value, and a value it cannot read, with the new reason `vsock-mode`. When
  no card was asked for yet, the reason is in the daemon's log, in the line with
  `start plan of ROLE: refused vsock-mode`. The launcher's own check stays.
- Setting the clock back no longer extends a running dev lead's waiver.
  The daemon and launcher count time asleep and keep the original deadline
  across planned restarts. A daemon upgrade from handover format 1 ends
  running leads because the old file lacks the boot deadline. After the first
  start with this build, an earlier launcher refuses every start.

### Security

- The dev agent kit starts a Claude lead with three more switches in its
  environment: no automatic plugin marketplace, no error reports and no crash
  uploads. They bind the client, not a program the lead runs. The kit's Claude
  profile digest and its goldens change.
- The dev agent kit's `memory-seed` step no longer trusts `OUT` after its check.
  `OUT` belongs to the account that ran the kit, so a link swapped in after the
  check could hand a file of root's to the lead's account. Root now copies the
  list and each listed file into a private folder of root's, compares the list
  with the digest in the step's own text and the files with the list there, and
  hands only these copies to the workload user. It follows no link in the place
  of a file, does not wait on a FIFO, and removes the private folder at the end,
  on every stop and on a signal, also when a second signal comes. The step has two
  commands in place of five.
- The dev agent kit's `agent`, `inputs` and `check` steps no longer trust `OUT`,
  which the account that ran the kit can change after the kit's check. `agent` and
  `inputs` copy each file with mode 0600 beside its final name, compare the
  copies with SHA-256 values in the step's own text, and only then give them their
  modes and names, so a link swapped into `OUT` shows no file of root's and a file
  in use is replaced whole or not at all. When a copy differs, or a folder has the
  name of one of the three files, none of the three is installed. When a rename
  fails, the step says that some may be new and is typed again. The kit hashes the
  file that `--pasta` leads to for this. `check` compares with values in its text
  and no longer with `OUT/SHA256SUMS`, and says that the copy of pasta is not among
  its files. The installed files, owners and modes are the same. `inputs` leaves a
  skill generation that is there as it is with every GNU `mv`, so the step may be
  typed again. It stops when a link or a file has the generation's name, or when the
  rename fails, and removes its stage folder.
- Bind each read-only desk view to the selected launch epoch and full intent.
  A replacement launch cannot inherit a view token. After a disconnect or
  replacement, check the selection and press `v` to reopen. Upgrade the desk
  and daemon together because `view.open` now requires version 2 parameters.
  View failures and retries preserve command receipts. The selection row
  shows view errors and live status ahead of long lead roles.
- A break-glass window, which root opens without a phone card, can only stop
  a lead, in every phase. `ataniqd admin break-glass open` takes only
  `--ops stop`, and the daemon refuses `send` and `interrupt` with
  `stop-only`. No release could open such a window with them.
- Managed restarts retain desk locks, disabled brakes and remaining spending
  limits. Windows and grants expire. A crash or failed checkpoint keeps
  control listeners off. An unrecorded brake-off takes effect immediately
  and reports a journal failure. Unverified receipts remain uncertain.
- The managed settings of the pack's dev profile for Claude Code 2.1.351 deny
  `AskUserQuestion`, `EnterPlanMode` and `ExitPlanMode`, the tools that open a
  question or a plan approval that nobody at a managed lead can answer. The
  deny entries are a second barrier beside `denyInsteadOfPrompting`. The
  settings' SHA-256 changes, and with it the dev agent kit's Claude profile
  digest and its goldens.
- The agent rules allow collecting a managed lead's commits on the scratch
  machine, and nothing wider. The exchange unit that root installs for a project
  serves the commits of the lead's tree, read-only, and only to the coordinating
  lead. That lead may run the installed `ataniq-intake` with `--policy`, or its
  `init` and `branches`: `verify` starts bubblewrap, and `integrate` only with
  `--ordinary`. Still no agent outside the sandbox runs the installed agent,
  opens the tree or its repository, or reads anything else below a signed-in
  workspace's state folder, and none reads what a fetch refused. `integrate`
  with typed paths and a merge into `develop` stay the owner's.
- The exchange policy of this repository, `ataniq.policy.json`, now names two
  login file names and six content markers, so the arrival screen refuses a
  fetch that holds one. A login that was re-encoded, split or renamed still
  passes, and the policy of the proof project names none.
- The exchange policy of this repository, `ataniq.policy.json`, names the
  package and the command of `ataniq-push-request` as owner-first. The program
  holds the GitHub App's key and decides what goes to GitHub, so a change of it comes
  to the owner even if the list of ordinary files grows. The guides of that
  program and of the mailbox say who may run what, and are owner-first too. An
  installed copy of the policy has to be replaced and its digest named anew.
- The dev guard hook refuses `BASH_ENV`, `ENV`, `CDPATH` and changed Qargi, home
  and project folders on agent calls. It also refuses seven more names that only
  planted settings could bring. It starts Qargi's guard with a clean environment.
  Its shell ignores planted options, functions and time limits. The pack's README
  names the limits that remain.
- The dev profile's guard hook gives each tool call of an agent that a managed
  Claude lead started to Qargi's guard, and denies the call when that guard refuses
  it, fails or is missing. The managed settings turn off the hooks in an agent's own
  file, so nothing checked such a call before.
- The managed holder keeps the first authenticated launch spec after a full
  acknowledgement and checks its exact bytes and binding again before sandbox
  setup. Agreement alone grants no release. The dev proof waiver stays separate.
- `ataniq-intake review` prints, for each path that needs its own sign-off,
  the argument `--accept-path-sha256 HEX` to paste into `integrate`: the
  SHA-256 of the raw bytes of the path, as 64 lower-case hex digits. The line
  holds only bytes that the command made, and the escaped path stands on a
  line of its own above it. `integrate` takes the flag, repeatable, makes the
  review itself first and refuses a review that moved, and a digest that no
  flagged path of that review has. A refusal of an incomplete sign-off names
  each path at the end of its own line and the argument to add on the next,
  and names a path that was accepted and is not flagged without an argument.
  Every blank in a path is shown as `\x20` there, in the refusals and in the
  reasons of the flags, so that a long path padded with blanks cannot imitate
  a line of the command. `--accept-path` stays for a path that you type
  yourself, and `--ordinary` takes neither. A value of `--accept-path` that does not unescape is no
  longer repeated in the usage error.
- The review of a merge that the host built, in the owner channel's build, asks
  for a sign-off for a path with an odd name (a colon, a `~` and a digit, a
  control character and the like) that a commit of the branch adds and a later
  one removes, or changes and a later one changes back. Such a path enters the
  history although the net change does not show it, and its name was no reason
  for a flag before. The card lists it as `history-only` and says that it was
  flagged in a commit of the branch. A review under a policy asked for that
  sign-off already, because an odd path is never on the policy's `ordinary`
  list; the reason it prints now also says `an odd path` and why. The review of
  a lead branch without a policy flags the same paths as before. In every
  review the reason of a `history-only` flag on a path outside the net change now
  says "added and removed again, or changed and changed back".
- `ataniq-intake verify --records-readers` writes its verification records into
  a folder that a group may read. Root prepares the folder, with the checking
  account as owner, the group of the readers and mode 02750. The group reads the
  records and not the raw output of a run, and can write nothing. Without the
  switch such a folder is refused, and with it one of any other mode is.
  `review` takes `--records-owner UID` together with `--records` and then reads
  the shared folder of the account with that number, which must own it. It
  writes nothing there. Without the new flags every records folder must
  belong to the caller and have mode 0700, as before.
- `ataniq-intake integrate` takes `--verifications DIR` with
  `--verifications-owner UID`, both or neither, and then reads the verification
  records of that account from its shared folder. A pass counts from there alone.
  A failed check that is final under a policy counts from there and from the
  caller's own records. DIR must be outside the state root and another folder
  than `--records`, which stays the caller's own with mode 0700 and gets the
  intake record. Without the two flags `integrate` works as before.
- `ataniq-intake init --readers` makes an exchange mirror that a group may read.
  Root prepares the state root for it, with the group of the readers and mode
  02750; one of any other mode is refused and nothing is made. The mirrors
  folder gets mode 02750, and one that exists with another mode, or with another
  group than the state root, is refused. Everybody in the group reads all the
  collected commits of the project and can write nothing. Without the flag
  `init` makes a mirror for the calling account alone, as before, and no
  existing mirror changes.
- `ataniq-intake branches`, `review` and `verify` take `--state-owner UID` and
  then read the state root and the mirror of that account, which must belong to
  it, must not be writable by their group and must give others nothing. The
  account is named by its number only; any other value, an empty one too, is a
  usage error. The records and work folders stay the caller's own. `init`,
  `fetch` and `integrate` do not have the option. Without it the three work as
  before, on a state that the caller owns.
- `ataniq-intake review` and `integrate` hold a fixed number of verification
  records in memory, however many a records folder has. Before, the lookups kept
  every record of the tip, so an account that fills the folder it shares (up to
  100000 names of 1 MiB each) could make the integrating account's command run
  out of memory. `review` keeps the newest three and counts the others, and
  `integrate` keeps one and counts the matches for its refusal. The output and
  the choice of the record are the same. Every record is still read and decoded,
  so the time grows with the folder, and the quota that root sets on the
  checking account bounds it.
- Managed startup keeps the desk, admin and seat gate off when the control
  journal is missing, replaced, incomplete or lacks its matching state pin.
  New stores require explicit initialization. Existing unpinned installations
  and older pins require owner review.
- A mirror whose config has a setting of the section `hook` (git runs the
  command of a hook for the events it names, whatever `core.hooksPath` says) or
  the driver of a merge driver, `merge.NAME.driver`, also with an empty name,
  is refused, as one with a diff command or textconv was before. The other
  `merge` settings stay allowed.
- The authority host's no-AI check now reads a file that a bare `import NAME`
  in an imported Caddyfile can load. It passed over every name without a dot or
  a glob character as a snippet's name, so a file of that name beside the
  importing file was never read. It now looks beside the file: a file there is
  scanned like any imported file (a provider-key placeholder or an outbound
  `reverse_proxy` target is a finding, a link to nothing or a folder is
  incomplete), and a name with no such file is still a snippet's name.
- The authority host's no-AI check no longer passes a file it may read
  differently from the shell. It now reports `incomplete` for a glob with a
  negated bracket or a character class, for a brace list in a sourced path, for
  `set -o` or a declaration with `-x` whose name is an expansion, and for a
  setting of `ZDOTDIR`, also by an assigning expansion (`${ZDOTDIR:=...}`). A
  provider name set behind `builtin` or `command`, after fish's `and`, `or`,
  `not` and `begin`, or by an assigning expansion is now a hit. Fish's `set -q`
  and `set -e` no longer count as a setting. A profile, a unit or an
  environment file that uses such a form now fails the check, so run the boot
  check after the update and before a reboot.
- The authority host's no-AI check now finds a provider key in forms of a shell
  file that hid it. A command behind a redirection (`2>/dev/null export
  NAME=value`) is read, and a source of what a command prints (`. <(cmd)`,
  `. /dev/stdin`, fish's `cmd | source`) is `incomplete`. So is a word behind
  `>!`, `>>!`, `>&!`, `&>!`, `&>>!` or `<>!` (`. >! file`), which is the
  redirection's file for some shells and a word of the command for others, a word
  behind the file of `&>` or `&>>` (`cmd &>file . other`), which starts another
  command in dash, each of `>>|`, `>&|`, `&>|`, `>>&|` and `>>&!` (zsh's, the last
  csh's too), a source with a descriptor where its path stands (`. 10>file`), a
  command that starts with a `<(...)`, and a
  `<(` in a `[[ ... ]]` conditional that is not closed before the `]]` or holds a
  `]]`. Where a written name
  is a finding, a name the check cannot know is `incomplete`: `declare "$n=v"`,
  `env "$n=v" cmd`, csh's `setenv $n v`, fish's `set $n v` and `${!n:=v}`, and
  so is an option that is an expansion (`set $x`). `${NAME[0]:=v}` and zsh's
  `${=NAME:=v}` name the variable. A `NAME=value` among the words of a command
  counts (`nohup env NAME=value cmd`, also `echo NAME=value`, but not those of
  `alias` or `set`), and a command behind `exec`, `time`, `noglob`, `nocorrect`
  or `-`, or right after the `]]` of a conditional, is read. An assigning
  expansion also counts in backquotes and in a here-document with an unquoted
  delimiter, a setting of `GLOBIGNORE` in every way the check reads is
  `incomplete`, and a quote that shells read differently (`"${X:-it's}"`) is
  `incomplete` and hides nothing after it, nor does an apostrophe in a comment
  between parentheses. In a fish file the words after a `(cmd)` are read as part
  of the command around it. A profile that uses such a form now fails the check,
  so run the boot check after the update and before a reboot.
- Every managed lead's network now reaches only the provider's listed hosts,
  through the host's egress proxy on loopback; names do not resolve inside, and
  a start is refused before any card when the proxy does not answer with its
  signature. A lead started before this change keeps its network until it stops.
- The dev agent kit rejects folder names with an extra trailing slash.
  It checks the installed `bin/qargi` and guard hook, even when reusing a
  folder. Its steps warn when the lack of a Qargi tree blocks all agent calls.
- A managed start hides the host's recordings folder from the lead. The
  launcher names it to the starter (`ataniq-probe --managed-start` takes
  `--recordings DIR`), the holder names the same folder from its layout, and a
  start in which only one of them names it is refused. A bind of the folder,
  of a path below it or of its parent is refused. The holder refuses a start
  as `not-qualified` when the folder is a symbolic link or lies below one,
  whether it exists or not, and when it cannot be looked up for any reason but
  its absence. A missing folder below plain folders changes nothing.
- The sandbox inputs of a lead now refuse, in every identity mode, a place for
  the lead's Qargi records (`qargi_records_inside`) in the folder of the managed
  settings, or below it. The records are read-write, so such a place would have
  given the lead a writable folder of managed policy. A folder above it was
  refused already.
- The release managed settings of a Claude lead deny the web fetch and web
  search tools, keep the managed tool-server list empty, turn the account's
  connectors off, refuse every plugin marketplace and set the client's network
  switches. The keys bind the client, not a program the lead runs.

## [0.0.21] - 2026-12-15

### Fixed

- Corrected a changelog link that blocked the documentation site build.
  Repository checks now reject unsupported link targets and code blocks
  in release notes.
- Updated the capability table and contributor instructions to describe
  the four test jobs and the separate dash check.

## [0.0.20] - 2026-12-15

### Added

- The authority-host witness can poll a pinned render-broker anchor peer and
  sign receipts, challenged reads and refusals. Local root can enroll, inspect
  and retire broker keys through the existing owner socket.
- The control journal lists unfinished credential additions in the order
  their cards were raised and tracks the latest record time across restarts.
  It refuses out-of-order records and reuse of an ended card ID. Only an
  approved addition can be recorded as applied or void.
- The control journal records seat credential additions. It syncs
  `key-add.used` before each `key-add` record and restores the marker on
  open. Older daemons cannot read a journal containing these records.
- In the dev launch build only, root can run
  `ataniqd-devlaunch admin define --project NAME` after enrollment and
  provisioning to list the held lead at the desk. A start requires a desk
  window and an approved start card.
- The dev launch holder also journals the failing step and the error text of a
  refused managed start, cut to printable ASCII with long encoded runs removed
  and bounded to 240 bytes. A release build does not.
- A refused managed start now carries the judgement's problems in the text of the
  error (the holder's words and the wire are unchanged), so the dev holder's
  journal line names which check refused the start.
- The dev launch holder reports the workload probe's refusal in its journal
  when the first terminal line identifies why a managed start failed.
- Added a dev seat kit that renders the scratch seat's service and HTTP front
  and prints the steps for choosing a gate port the daemon account can bind,
  starting or restarting the daemon, and pinning its current gate listener.
  The owner checks proxy-only access before seat startup. Pairing uses an
  unrecorded terminal and the lead logs only the outcome. The kit refuses an
  output folder at or below a production marker. The kit and deploy helper
  recognize newline-only filenames in marker directories.
- `ataniqd admin pair --add` shows the new credential's claims and waits for
  approval at the seat. Before installing an older daemon, run
  `ataniqd check-key-add-rollback --managed CONFIG` on the stopped gate to
  check for a key-add marker or journal record. Both commands also read
  control journals upgraded in place from version 1.
- Root can request an additional seat credential with `add` on `pair.code`.
  Confirmation raises a five-minute approval card for the presenting principal
  and leaves the key list unchanged. One of the 16 card slots is kept for root.
  A valid `pair --add --replace` withdraws a pending card. After revocation
  of the last owner key, plain `pair --replace` also withdraws it so owner
  recovery can proceed. Pairing status clears when the card ends. If the
  daemon cannot record the end, further adds wait for restart and recovery.
- The gate records seat approval before adding an owner passkey. The seat and
  root see the new key's ID, fingerprint words and kind on success. A denied,
  expired or withdrawn card leaves the key list unchanged.
- The seat pairing library can hold a confirmed credential for a key-add
  card without adding it to the owner's keys. The pairing view shows this
  phase and clears the confirmation prompt on an unknown phase.
- On restart the gate withdraws unfinished pairing cards and checks approved
  additions against the key list. Both the full credential ID digest and the
  public key digest must match. The daemon logs whether the key was added.
  The owner checks **Paired passkeys** at the seat. If any outcome write
  fails, the gate refuses `pair --add` until restart, even if a later
  withdrawal succeeds.
- Add version 3 managed inputs with skill manifest and instruction file pins;
  older inputs remain readable and report skills as unpinned.
- Add a maturity table and describe the ruled Qargi and Ataniq direction in
  the README and architecture brief.
- The service-user install kit provisions the anchor relay account and unit.
  The owner sets the authority IP and TCP port and supplies the relay pins.
- Added `ataniq-render anchor-relay` and a broker client that verifies authority-witness receipts and challenged reads over the relay’s local socket.
- The render broker, `ataniq-render serve`, and its witness,
  `ataniq-render-witness serve`, are new provisional, unqualified programs for
  the managed leads' Qargi gates: the broker holds the paid generator API keys
  and enforces the owner's signed budget envelopes, and the witness, a
  separate process under its own account, keeps the record that detects a
  restore of the broker's store. The broker makes its instance key on its first
  start and prints the fingerprint once for the owner to pin, reads the owner
  pin from root's signers file, the packs from root's packs folder and the gate
  peers from root's peers file, and serves a gate socket and, for root, an
  operator socket whose `enter_key` request is the only way a provider key
  enters (`ataniq-render key enter` sends it, and a key takes effect after a
  restart). It reaches providers only by exact host names resolved over systemd-resolved's
  Varlink socket, never to a private or its own address, follows no redirect
  and sends the key on submit and poll only. The witness's phase 1 does not
  detect a restore of both folders together. Until a qualify command exists,
  only trial envelopes can be admitted on a new store with the shipped
  commands. See `docs/render-broker.md`.
- A test, `tests/namespace_registry_test.go`, holds every SSHSIG namespace the
  repository signs or verifies in one table with its owner package, and fails
  on a namespace missing from the table, on one that two packages use, and on a
  row no code declares.
- The installer's base phase now creates the render gate group (no members,
  now or later) and writes the systemd units of the render broker and its
  phase-1 witness: a socket and a service for each, and a third socket for the
  broker, root's operator socket. Its `tmpfiles.d` file makes the three run
  folders: the broker's owned by root with the gate group and the witness's by
  root with the broker's own group, both 0750, and the operator socket's
  owned by root with mode 0711. So the broker's socket is open to root and the
  gate group, the witness's to the broker's account alone and the operator
  socket to root alone; the broker may reach the internet but no local or
  private address, and the witness has no network. The kit also makes the
  broker's packs folder, empty and root's, and names the gate peers file, which
  the owner writes by hand. The units are installed, never enabled or started,
  and the owner's steps say to leave them so until their executables are
  installed. The render state folders must now lie directly in `/var/lib`.
- `make devlaunch-build` now also builds the dev render broker,
  `ataniq-render-devlaunch`, and the dev render witness,
  `ataniq-render-witness-devlaunch`. The dev deploy kit installs eleven
  executables instead of nine, pins their hashes in the launcher's digests and
  the dev waiver's `builds`, reports six unit lines and restarts the two render
  units only when they were already running, the witness first. The dev
  command `ataniqd activation set-builds` takes the two new flags
  `--ataniq-render` and `--ataniq-render-witness`, and a waiver from before
  them gains both at its next deploy. The dev agent kit adds
  `sources.render_gate_dir` to every inputs file it renders.
- The read-only service-user check now judges the render gate group and the
  three render run folders. It refuses a missing `ataniq-render-gate` group
  and any member of it, a service account or any other, since a workload gets
  the group per start and nobody joins it, and it refuses a run folder that is
  missing or has another owner, group or mode.
- A managed lead whose root-owned inputs file names `sources.render_gate_dir`
  now gets a read-only bind of the render broker's gate folder at
  `/ataniq/render`, so its Qargi gate reaches `/ataniq/render/render.sock`,
  and its workload gets the render gate group as one supplementary group of
  its unit at that start. The row is opt-in and changes the profile digest only
  with it; the folder must be exactly the host layout's, the group stays
  memberless, and the broker's gate peers file still decides who it admits.
- The installer's base phase now creates the system accounts of the render
  broker and its phase-1 witness, each with its own group, no supplementary
  group and no login shell, and a private state folder (mode 0700) for each.
  The read-only service-user check checks both accounts and both folders.
- The seat understands `key-add` cards and the `key-probation` and
  `clock-back` refusals. It syncs `key-add.used` before relaying key changes
  and before recording either refusal on any card or act.
  Before installing an older seat, stop the seat and run
  `ataniq-seat check-journal-rollback --seat-journal DIR`. Proceed only on
  exit 0. The check refuses while a writer holds the journal lock and
  checks the marker in the folder opened for that journal even if the
  folder is renamed.
- The seat shows the proposed owner passkey, its claimed model and all eight
  fingerprint words on a key-add card. The kind, model, AAGUID and backup
  flags are claims. A zero AAGUID shows as “none reported” and still
  allows approval. A missing required field or a cut field leaves only
  Deny available. The seat explains the 24-hour limit on key changes and
  reports when the host clock prevents an addition.

### Changed

- The dev agent kit lists `/root` and `/var/lib` as the never-mounted paths of a
  lead's inputs, not `/home`: the sandbox has its own home folder below that
  name, so assertions 1 and 6 could never pass with `/home` on the list. The
  dev holder's journal line now allows 720 bytes.
- The dev agent kit now renders version 3 managed inputs that pin the stand-in skill pack and the lead's instruction file. Its printed provisioning steps install the read-only skill set and manifest.
- In the dev launch build only, a managed lead's start card carries the
  requested provider profile digest used by the home bind. The card still
  signs the exact provisioning file, including its sandbox profile digest.
- The outward keys guide clarifies when to enter a PIN, how qargi verifies
  tags and which deploy keys to replace. The sandbox guides describe what
  seccomp must allow and how to check nested member boxes in case S8.
- The dev launch deploy helper refuses an older daemon or seat when its
  journal has a `key-add.used` marker and its help lacks the corresponding
  rollback check. It also refuses if it cannot check either journal folder.
  The self-test covers linked folders, nonregular markers and failed help
  probes on both sides.
- The outward keys guide now covers the owner's daily and backup FIDO2 keys,
  the test-only key and the rules for pushes from the AI host. It distinguishes
  qargi's release signatures from optional Git commit signing. The deployment
  guide keeps the authority host's passphrase-protected release key in place
  pending a trial and design for phone approval with WebAuthn over NFC.
  The render broker guide clarifies how to upgrade the dev witness.
- Document the owner's two-host sitting for render-broker anchor enrollment,
  when a restart restores service, and how to start over after an AI host
  restore leaves the broker behind the authority's anchor.
- Document how to set the old dev render state aside as evidence at the anchor
  upgrade, start over with a new broker key, and enroll and pin it. The guide
  also covers restarting a running dev relay. The authority-host and AI-host
  guides cover witness rollback and recovery, the release names file and the
  relay account on existing hosts.
- The render broker releases reserved units when a submission is refused before
  connecting (`TRANSPORT_REFUSED`) or its wall clock expires before dispatch
  (`WALL_CLOCK_SPENT`). The call still counts. Any other submission without a
  complete answer, including a failed or timed-out connection attempt, returns
  `PROVIDER_NO_ANSWER`. The outcome is uncertain and the units stay reserved.
  The witness independently checks owner signatures before registering an
  envelope, reconciling spend or releasing quarantine. The new witness refuses
  a version 1 document and the broker answers `BROKER_DOWN`.
  Before the deploy on scratch, the lead stops the dev render sockets and
  services and the owner installs or renews the dev waiver. If the witness
  restarts against version 1 state, the smoke check can fail or the witness
  can exit just after the deploy reports success. On the authority host, the
  owner retires the old slot with `anchor-retire`. On scratch, the lead moves both
  state folders aside intact, keeps them as evidence and starts the units,
  including the sockets. The owner enrolls the new instance key on the
  authority host and re-pins its verified fingerprint on Qargi's side. On
  scratch, the lead restarts the broker and re-provisions the operator
  configuration. The owner re-enters the credentials, the lead restarts the
  broker to load them, and the owner signs a new envelope for the new key.
  The lead registers it on scratch.
  See Upgrading the dev witness in docs/render-broker.md.
- `ataniq-render lookup` now prints the plain provider job id of the attempt,
  as the owner decided, where it printed only that a job id was recorded.
  Keys, URLs and every other field of the answer stay withheld, and a job id
  that is not plain visible ASCII, or that holds a URL, prints as
  `[withheld]`. See `docs/render-broker.md`.
- Rolling back to 0.0.19 after running this release is not supported for a daemon that has written to its registry journal. The registry journal now records a `ledger-checkpoint` entry when a dev definition is accepted, and 0.0.19 refuses a journal that holds one (`unknown record kind`). `ataniqd init --managed` also no longer creates the managed journal: the daemon creates it, at version 3, on its first start with its home pins. Keep a copy of the daemon's state folder from before the upgrade if you may need to roll back, and restore that copy together with the 0.0.19 binaries.
- The seat gate gives each passkey after the first a 24-hour wait before it
  can approve a key change. A removal cannot leave only keys on probation.
  The gate refuses additions when its clock is behind the newest key list
  or control journal record. This clock check never blocks a removal.
- The seat gate now reports `key-probation` before asking a key on probation
  to approve a key change or opening a removal card that would leave only
  keys on probation. A key on probation can still deny a change.
  If the gate refuses a change at commit because of probation or a clock
  rollback, it reports `key-probation` or `clock-back` respectively.
- Start cards show skill pack and instruction file pins; approval is withheld when the pack list cannot be shown whole.
- `make test` and all `test-*` targets now give each Go package 40 minutes
  by default so that `./tests/` has time to finish under load. Override the
  timeout with `TEST_TIMEOUT`, for example `make test TEST_TIMEOUT=20m`.

### Fixed

- The console shows an expired or closed pairing after confirmation and checks
  fresh status if the reply was lost. If that status shows no open pairing,
  the console reports an unknown outcome and directs the owner to check paired
  passkeys on the seat control page or in the owner key list. It gives restart
  and passkey guidance only for an uncertain first credential write. Other
  recovery refusals use the same message on the console, owner channel and
  admin pairing command.
- The managed desk shows the holder's refusal code when the daemon proves the
  holder stopped before the workload was sent. An unknown code displays as
  `refused`.
- On a narrow desk, a command receipt shows its full recovery ID below the
  result.
- The dev agent kit's printed steps create the lead's mailbox, the project's
  published folder and the clone's empty `.git/info/exclude` as the workload
  user, so the first managed start can use those sources.
- With an active dev render service, the deploy helper refuses an unreadable
  clock or waiver timestamp and enforces the loader's five-minute allowance
  before `signed_at` during preflight. Install rechecks the prepared waiver
  immediately before the first rename so expiry during staging leaves the
  installed executables and pins in place.
- Pair confirmation now logs the filesystem cause when the daemon cannot
  open, inspect or read the enrollment marker.
- If the gate commits the first enrollment record and then cannot write its
  marker, pairing confirmation reports `owner-recovery-needed` immediately
  and directs the operator to owner recovery.
- An uncertain first credential write after enrollment is logged and reported
  as `owner-recovery-needed`. Restart the daemon to reopen the list, then try
  the passkey at login. Desk lists paired passkeys on a managed seat. Use
  owner recovery if no usable key remains. The console checks fresh pairing
  status before it offers confirmation again.
- A managed start keeps the close proof for its launch when the daemon's
  retry gets the answer first, so its receipt can report a proven refusal.
- The dev launcher's waiver-uses record includes the refusal reported by the
  holder even when the manager's start reply was lost.
- If the daemon cannot record approval for a new passkey, it now refuses
  further `admin pair --add` requests until restart, just as it does when it
  cannot record a denial.
- The managed gate can now raise a key-add card for an owner without a named
  principal. The seat and daemon log identify that owner as "this gate's owner".
- The service-user layout check accepts a regular `start.definition` owned by
  root with a holder's group and mode 0440. It reports incorrect file metadata
  as `LaunchFolderNotRootOwned`.
- The managed holder can check assertion 3 under its socket filter. After the
  probe reports, the holder counts queued loopback and abstract socket
  connections on its existing listeners. It checks again just before writing the
  release frame. A hit observed by either check refuses the start. A connection
  arriving after a listener's last empty read is not counted before the frame.
- Both managed setup kits now use `ataniqd init --managed` to prepare the
  instance identity. The daemon creates its version 3 journal on first start.
  Managed initialization refuses an existing scratch journal and preserves it.
- The daemon logs the cause when confirming a first seat credential requires
  owner recovery, including failures to write the enrollment marker or key.
- The console shows owner recovery guidance even when a pairing confirmation
  refusal supplies no text.
- The admin pairing command, owner channel and console now explain that root
  cannot pair a replacement when the gate requires owner recovery. When
  pairing cannot start, the console shows the required passkey confirmation
  or owner recovery guidance and offers only to close the view.
- Peer admission no longer refuses a peer when a signal interrupts its liveness check; the check is repeated.
- The stopped-daemon rollback check runs in every build. It requires an
  existing state folder and daemon lock and preserves the lock file contents.
- Daemon shutdown can now cancel a managed start whose holder refusal is still
  being closed. Even after both launcher names settle, the daemon keeps
  retrying the close until it proves the stop or the role's launch changes.
  The live desk shows the submitted command ID with a command refusal.
  On narrow desks the ID remains visible even when the refusal text
  contains parentheses.
  The dev launcher rechecks instance trust after processing waiver expiry
  and before recording a start refusal.
- An idle render broker verifies its authority slot every 30 minutes. A
  matching mark keeps it running, a conflicting mark halts it immediately,
  and 24 hours without verified contact still halts paid calls. Replacing a
  full anchor store or re-provisioning the witness requires fresh broker keys,
  pins and envelopes for every broker. The anchor firewall sitting now includes
  updating the signed release's no-AI ruleset digest. A release switch also
  pauses broker slot reads before startup takes a generation. After a storage
  failure, `ataniq-witness anchor-status` reports that the store is broken.
- The authority-host anchor sitting now uses one release switch that carries both the anchor-aware witness and the new firewall digest, and says to stay in the same sitting without a reboot until then. Enrolling an existing broker key is stated to be for the first adoption only.
- A render broker write that disagrees with witness history and carries no
  owner record or registration evidence halts the broker with `BROKER_DOWN`.
  If the witness refuses an invalid owner record, the broker stays available.
- The render broker can recover an outstanding attempt after a receipt was
  prepared but its store write failed, even when the retry runs at a later time.
- Submit and poll receipts record a null HTTP status when the required
  response body is cut off in transit.
- The render broker keeps the reservation if any provider address reached
  a dial, even when a later address fails the socket policy check. A local
  address refused before a connection attempt releases the reservation.
- A render broker whose witness refuses the startup prepare reports the
  witness’s code and stays down. Only the generation advances.
- A submit deadline reached during the provider exchange keeps the reserved
  units. A wall clock spent before dialing releases them.
- The scratch gate refuses verified requests when it cannot open the deciding
  keys. A damaged list requires owner recovery. A locked list reports unavailable
  keys. In both cases the gate withdraws the request and releases the merge pin.
- Scratch `owner.keys-off` and `owner.key-revoke` report `owner-recovery-needed`
  for an unusable enrollment. The key listing still shows its historical
  credentials.
- The scratch owner channel refuses a verified request with
  `owner-recovery-needed` when enrollment needs recovery before card
  publication. It releases the admission and merge pin.
- The seat link's control reference lists the refusal codes for an unknown or
  revoked credential and for a key removal target that is unavailable.
- The phone escapes the passkey ID in the removal form and its confirmation
  card the same way it escapes IDs in the paired passkey list.
- The seat journals the target and card ID when a phone opens a key removal.
  It records and relays both approval and denial, and can replay either outcome.
- With `--gate`, login opens Desk when the last hello offered control and
  Cards when it omitted control. Desk, Projects and Leads links follow the
  last hello through reconnects and remain available when Cards cannot load,
  including when the card list reaches its read limit. The Leads pages also
  keep the links at their read limit. Opening a section the gate has stopped
  offering shows its unavailable page. With `--gate-entry`,
  login opens Cards even for one entry. Its Desk is at `/g/FINGERPRINT/control/`.
- The seat journal records `removal-target-unavailable` when the gate refuses
  a passkey removal because the target is unavailable. The outcome remains
  distinct from `control-stale` when the journal is reopened.
- During owner recovery, the gate reports `key-revoked` when its readable
  history identifies the requesting principal's credential as revoked.
  A desk act with that credential ends all of its seat sessions. A live
  caller who selects a removed key sees that the target is unavailable.
- The holder refuses a pinned skill file that returns data beyond its reported
  size, including a file pinned as empty.
- Refuse skill packs with inconsistent ASCII letter case in file or directory
  names, paths used as both files and directories, or paths deeper than 32
  segments when computing a digest, writing a manifest or verifying a start.
- The service-user layout check accepts the launcher's `holder/STEM/state/`
  directory when the holder owns it with its own group and mode 0700.
- When the gate reports an unknown caller key on a desk act, the seat closes
  all sessions for that passkey and shows the same recovery advice it gives
  for a revoked key.

### Security

- A signed last-key removal now takes effect in order with root desk unlocks and
  break-glass windows. Root can still open a stop-only window during owner
  recovery.
- Replaying an enrolled seat key list now reports damage if a credential lacks
  its owner class. Historical unbound passkeys remain readable.
- An interrupted first seat enrollment now leaves a key list that earlier
  daemons refuse before the enrollment marker is written.
- The managed holder uses the inputs it checked before installing its filter
  when it sends the workload its expected definition digest.
- The managed holder checks pinned skills and instructions before releasing a
  start, and refuses unpinned skills in release builds.
- Managed holders refuse a start when the sandbox inputs have changed since
  seat approval, even if the replacement skills match their own pins.
- The scratch deploy helper refuses a pre-enrollment daemon while the gate
  holds a key list (`keys.log`) or an enrollment marker (`keys.enrolled`).
  On any other managed host, before rolling back to a pre-enrollment daemon,
  stop the daemon and its activation sockets and run the installed daemon's
  `ataniqd check-legacy-rollback --managed CONFIG` as the daemon user.
  Proceed only if it verifies pristine enrollment.
- The hook port and render broker now refuse peers whose cgroup paths contain
  ASCII control bytes, including in subgroups of an allowed unit.
- The release activation draft includes the render broker and witness hashes
  when both executables are present. Both services and the anchor relay now
  verify their running executable against the signed record (the waiver on
  scratch) before opening state, keys or sockets.
  On upgrade, a host with a six-hash record or no record cannot start either
  render service or the relay until the owner drafts and signs a new record
  with both render hashes. Stop the render units, install the record,
  signature and signer pin, then start the units. A diagnostic now names the
  cause before `refused: activation-render-hash`. For an invalid record it
  includes the loader's reason code, such as `waiver-expired`.
  On scratch, even a running broker's witness needs a live waiver to restart.
  When the broker or witness is running, the dev deploy refuses before copying
  files with `refused: waiver-stale` if the waiver is absent or expired, or
  the build has reached its dev sunset. Renew an expired waiver before deploy.
  When both render executables are absent, `ataniqd activation draft` writes
  the six-hash record and prints its render startup restriction on stderr.
- The render broker checks both local state folders against the authority
  witness and anchors its generation before serving. It confirms owner events
  and periodically anchors spending. A signed refusal or 24 hours without an
  accepted advance halts paid calls. Release builds require the anchor pins.
- The broker's service now asks its transport whether a key is on file, so with
  no key file a launch is refused at admission with `CREDENTIAL_POLICY` instead
  of being admitted and refused at send.
- A file argument of the operator commands that cannot be read is named by its
  position (`argument 2`), never by the value given, which may be a pasted
  signed URL, and a reply is read by the exchange's one time limit, the witness
  client's too.
- The operator commands print only the answer kinds and codes the specification
  and the server name, and each other value by its own form: an envelope id, an
  attempt id and a key label print when they match the identifier grammar
  exactly (lowercase letters, digits and hyphens, not starting with a hyphen,
  at most 64 bytes) and as `[withheld]` otherwise (a
  key-shaped value, mixed case, with an underscore or over 64 bytes, never
  prints in one), and a vendor or plan tier prints when it is of that grammar or
  plain bounded text that the credential store would not accept as a key.
  `register` and `lookup` print the envelope and the attempt of the operator's
  own record in preference to the broker's.
- The service-account kit's base phase next steps name `key enter LABEL` of the
  installed render executable as the way a provider key enters, in place of
  saying no command sends one. Root pipes the key to the command, which refuses
  terminal input.
- Each request the broker sends to the provider now reads the clock just before
  it goes out and is checked against the witness's clock floor, and the submit's
  time limit and the envelope's validity window are judged at that same reading:
  an envelope that expires while the send-time recheck runs is refused at send
  with `ENVELOPE_EXPIRED`, and nothing is sent.
- Once the broker is down, every write is refused as well: an operation whose
  request was out when the broker went down records no receipt for the answer
  and answers `BROKER_DOWN`, and the next start books the attempt
  `RESTART_OUTCOME_UNKNOWN`.
- An immediate launch whose submit is refused with `CLOCK_ROLLBACK` after its
  admission committed can be executed once the clock recovers, as a deferred one
  can, instead of answering `STALE_OPERATION` until a restart.
- A write the broker makes once it is down answers `BROKER_DOWN` first, never
  `CLOCK_ROLLBACK` or another refusal of the write itself.
- A request to the provider is judged against the clock floor the witness has
  taken, so a write still on its way to the witness, or one that failed, no
  longer gets a request refused with `CLOCK_ROLLBACK`. The broker reads the
  clock for each check of the clock floor and for each write only under the lock
  that orders its writes, so a clock moving forward no longer answers
  `CLOCK_ROLLBACK`, or takes the broker down after an accepted job, when another
  envelope's write lands between the reading and its use.
- The time limit a request to the provider carries is measured from the latest
  clock reading of the operation, so a clock corrected back no longer gives a
  request more than the launch's `wall_clock_seconds`.
- A status poll that repeats a stored timeout reports `BROKER_DOWN` when another
  envelope's write halted the broker while the poll was out.
- Each request also consumes the operation's remaining time on a monotonic
  clock, including time spent waiting for a paused fetch to resume.
- Concurrent completions of one poll handle send one poll. The other completion
  receives `STALE_OPERATION`.
- Requests queued when the broker halts return BROKER_DOWN without issuing a
  handle or serving receipts.
- A paused completion keeps its handle across a clock rollback before work
  begins.
- Polls report PROVIDER_TIMEOUT when their budget expires during credential
  lookup or the provider exchange.
- A backwards elapsed-clock reading preserves the remaining budget across polls
  and a paused fetch.
- Key entry accepts one complete line from a pipe or regular file and refuses
  terminal input.
- A broker halt fences the first byte of each reply and prevents
  credential-store writes.
- A timely poll keeps its HTTP outcome when closing the response body takes it
  past the deadline.
- A completion refused before sending keeps the time already charged to its
  handle on retry.
- Registration refuses an invalid owner signature before locking either named
  envelope.
- A timely redirect stops the envelope even with an invalid Location or
  unreadable body. Status-only outcomes skip the body.
- Retrying an admission after a pre-send refusal uses its remaining time budget.
- A halt before key rotation returns BROKER_DOWN. A committed rotation can lose
  its acknowledgement. To resolve it, the owner enters the intended key again
  under the same label and waits for ok.
- The IPC reader clears partially received credential frames when a read fails.
- Oversized submit and poll JSON stops the envelope with PROVIDER_MALFORMED and
  keeps the reservation.
- A provider JSON read interrupted before the deadline retains its HTTP status
  and stops the envelope with PROVIDER_MALFORMED.
- A key rotation requires a write deadline before storage and bounds its reply
  prefix to two seconds.
- A pre-send refusal charges both clock readings before attempting its receipt,
  including when the validity window closes.
- Required submit and poll reads that reach their deadline yield
  PROVIDER_TIMEOUT and discard the body.
- The elapsed deadline starts with the first monotonic sample even when the wall
  clock is invalid.
- Complete key frames keep the credential in clearable byte buffers on both
  sides of the operator socket.
- Interrupted reads preserve timely status, media type and overflow evidence
  when judging a provider answer.
- Each provider timeout and the submit validity check include time spent waiting
  for a credential write before dispatch.
- A late delivery after valid ready usage settles with FETCH_FAILED. Receipt
  construction checks each code against its permitted outcome.
- The key splitter clears and refuses a non-string credential field before
  general JSON decoding.
- The broker judges a body timeout by its own clock. A reader reporting a
  deadline early follows the interrupted-read rules.
- The client closes the connection and clears its request if it cannot set the
  exchange deadline.
- A forbidden stored receipt quarantines its envelope at startup. Healthy
  envelopes and successor registration remain available.
- Only headers observed strictly before the deadline can decide a submit, poll
  or fetch by HTTP status.
- Fetches refuse repeated, list-valued or malformed Content-Type fields with
  OUTPUT_TYPE_MISMATCH and withhold the slot.
- The IPC splitter refuses nested key members and clears the whole frame before
  decoding request metadata.
- The broker checks that each receipt declares the envelope state its outcome
  permits.
- The first excess body byte decides a size violation only if it arrives before
  the deadline.
- Fetches enforce HTTP media-type grammar, including parameter quoting and
  whitespace, before publishing a slot.
- History and retired status report the verified stop state after all owner
  decisions.
- Repeated decisions reuse verified receipt chains while checking the witness on
  every gate.
- Provider requests keep their original deadline across a delay between dispatch
  and transport.
- Stop replay requires the unresolved stops to agree with the signed decisions.
- The render broker refuses to start if its store holds state and its witness
  anchor is missing. The owner starts over with a new broker key, enrollment
  and envelopes.
- The render broker detects a changed witness between operations and stops
  serving. A write-ahead anchor limits restart recovery to the pending witness
  save or its abandon.
- The render witness now requires signed receipts to prove each advance of an
  envelope's receipt head and the resulting counters and stops, including a
  pending release. Older dev witness journals require a fresh start.
- The phone accepts only the three supported passkey kinds for a login.
  First pairing now records durable enrollment. Losing the last owner key or
  either copy of the enrollment evidence requires owner recovery.
  Card authorization now checks the stored owner class.
  Desk acts require the session's live owner credential and record its ID in
  the control journal. The owner can remove a passkey from the phone by
  signing its removal card. The scratch console reports when recovery or an
  owner passkey is required. Removing the last key requires owner recovery.
- Pinned starts require a root-owned generation for the pack tree, manifest
  and instructions, with a size for every skill file and a 256 MiB total.
  Reprovision older pinned inputs with the updated kit. Provisioning preserves
  existing generations and reports differences without printing skill text.
- The daemon refuses approval of a start card with more than 16 skill packs.
  The seat can still deny the start.

## [0.0.19] - 2026-12-04

### Added

- The desk broker closes the control window with `c` and locks the desk with
  `L`, each after confirmation. Unlocking still needs the seat or root.
- The desk reports an unknown outcome together with the locally submitted
  command ID when a start, stop or brake-stop cannot be settled: a reply with
  conflicting result and error fields or without an explicit success or
  failure, a response without an explicit request ID or with a malformed
  envelope or error body, a connection-level refusal carrying the submitted
  request ID, a `forbidden` or `internal` reply, a malformed response rejected
  by the stream reader (reported after terminal restoration), an admitted
  command whose receipt has a malformed or null launch ID, and a protocol
  refusal that lists the requested version or omits the version that answered,
  which also requires reconciliation.
- After you confirm an action, the desk ends its session when a read it makes
  before sending the action fails with a refusal other than `forbidden` (the
  window status read, for one), instead of treating the refusal as the
  action's own and showing the seat comparison code of a request it can no
  longer confirm. Until a pass of reads succeeds the desk treats the window
  status as unreadable. The desk clears denied codes and consumed
  confirmations before waiting for a command receipt, and detaches old output
  on every read that changes the viewed launch or removes its view permission.
- A managed start enforces its 40-second command deadline when writing the
  first bind to the home, and stops an unsent bind when either grant deadline
  or the receipt deadline expires. A possibly delivered bind is looked up by
  request ID, and the daemon can recover a lost reply by looking up the
  original bind. A failed home handshake after the start deadline settles a
  known-unsent bind as `not-done`, while a bind that wrote bytes still
  requires reconciliation. A start receipt stays `uncertain` when the
  registry cannot prove that the bound launch was abandoned.
- The desk confirmation screen guards every start, stop, brake-stop, close and
  lock with a 600 ms wait and a fresh key. Keys queued during the wait are
  discarded, and continuous terminal input dismisses an unverified
  confirmation while leaving the desk responsive to shutdown. A confirmation
  is hidden when its permission expires, and cancellation keys are honored
  while the desk is reading. When a stop or start confirmation expires, the
  desk dismisses it as it paints the ordinary footer, and the first advertised
  key works at once. The desk offers start, stop and brake-stop confirmations
  only when the selected role can appear in the prompt, and it shows the
  `j/k select` hint only when the selection can move.
- A resize during a confirmation never turns an earlier key into a
  confirmation. A key read across a resize, a resize seen while the permission
  is rechecked, and a resize that returns to the original size each discard
  stale input. If the operation still fits, the desk repaints and starts a
  fresh 600 ms wait, and quit keys (`q`, Ctrl-C, Ctrl-D) leave the desk during
  and after that wait, even when continuous input prevents the repaint. A
  cancellation after `y` still stops submission when a resize clips the
  prompt. The desk cancels a confirmation read at a different terminal size
  than the painted prompt, and a confirmed action if the terminal reports a
  different or unknown size after the final verification paint. It preserves
  each reported terminal dimension and requires both before accepting a
  confirmation. Resizing below eight rows or 24 columns dismisses the
  confirmation before another key can act on it.
- The start, stop, brake-stop and close confirmations fit a 60-column
  terminal. For example, the start prompt reads "Start tools/lead after launch
  12·aaaaaa with its seat card?" ("Start tools/lead (first launch) with its
  seat card?" for a first launch), the stop and brake-stop prompts end
  "(launch 12·aaaaaa), 2 coordinators?", and the close prompt reads "Close
  this desk's window or withdraw its request?". The close prompt covers both
  closing the desk's current window and withdrawing its pending request, even
  if the seat acts during confirmation.
- The managed desk can request a seat-approved control window, read its epoch,
  expiry and pending card code, close the window and lock the desk. Directory
  rows report coordinator counts when the registry can establish them.
- The desk verifies comparison codes against a fresh status for the selected
  lead and launch, and start and stop require that row's live, unlocked
  window. An expired comparison card leaves an unresolved request visible and
  closable. The desk derives its header, the seat comparison code, the offered
  keys and the selection keys from one rule over its whole state. While it
  holds a window request that its window has not opened, `j` and `k` do not
  move the selection to another lead, which would drop `c` and offer a second
  window request that withdraws the first. A status the desk cannot read or
  does not know shows no window state and no comparison code and offers no
  window or lead command that opens or starts anything.
- When the selected directory row disappears, the desk shows "window status
  unavailable" (not "seat decision pending", and with no comparison code),
  keeps the connection-wide close available, and keeps the pending request
  and its close. A request whose card expired while the daemon still reports
  it pending stays closable, and no second window request is offered. After a
  row returns, also as the only row, the desk selects that lead again and
  reads its window status. When the seat denies a request and the row then
  disappears, the desk stops offering the close for the ended request and does
  not refuse to select the only remaining row; a status read that shows the
  request neither pending nor open retires it, and while the status cannot be
  read the desk keeps the request. When the selected row disappears while
  another lead stays listed, the selection stays put. Directory lock stays
  available when the desk loses the row that last reported a lock.
- The desk stays connected when the daemon refuses a window status read, for
  example when the lead's row leaves between the directory read and the status
  read: it shows `window status unavailable` with no comparison code and no
  window controls, keeps the request and its close, and reads again on the
  next refresh. When the daemon stops offering the window status of the
  selected lead (such as a root break-glass window opened while a request
  waited), the desk shows the same, keeps the request, and offers no window
  request, start request, start or stop until the status can be read again;
  the view-tier `b` brake-stop stays offered when the lead has a recorded
  launch and the directory gives its coordinator count. During a root
  break-glass window the desk can confirm a brake-stop using the selected
  launch's directory count, and a changed or unknown count prevents
  submission. The desk keeps the login open when a directory change
  interrupts a refresh, clears the pending confirmation and retries the
  listing up to twice on the same connection.
- If a dropped desk connection still occupies the daemon's control slot, the
  broker retries a refused parent open with bounded backoff. A successful
  reconnect returns to the view tier and requires fresh approval for control.
- Window request replies and pending window or start card status report the
  remaining card lifetime against the current wall clock, and the first
  start-card reply shows it even if the wall clock steps forward while the
  request is checked. The daemon reports a window request's remaining
  duration, and the desk measures it from reply receipt, so a wall-clock step
  in transit preserves the close action when the directory advances to a
  replacement launch (the desk and daemon must be upgraded together). The
  window request reply in the desk guide lists the required `remaining_ns`
  field alongside its wall-clock expiry.
- After a wall clock adjustment, `window.status` reports the earliest of the
  remaining idle time, remaining absolute time and the closing time signed by
  the seat. The desk keeps the comparison code visible across a wall clock
  step when status confirms the same pending card and supplies its corrected
  expiry. A matching status can shorten a pending request's lifetime after
  its comparison code disappears, so an expired request releases the
  replacement launch, and on a replacement launch an unopened request stays
  withdrawable until its elapsed deadline, including after a wall-clock step.
  Desk windows measure the idle allowance from the instant an effect or start
  rebind passes its expiry check.
- The desk can request a seat-approved control window for a lead awaiting its
  first launch. The seat card shows “no launch yet”. The first start still needs
  its own seat card. Update the seat to a release that can read this card.
- The managed control journal records and replays window requests with all 16
  targets without interrupting other desks' admissions, and brake admissions
  and receipts support full-length directory targets, including bindings that
  need escaping. A seat window requires a binding ID of 1 to 128 printable
  ASCII bytes without spaces.
- Control journal replay rejects extended directory targets with an empty
  identity field or zero generation in either stored representation. Format 2
  control journals reject incomplete directory identities even in short
  printable targets; format 1 replay keeps short printable identifiers opaque
  and validates long and base64-encoded targets as directory identities.
- Closing an idle desk reports the current journal health, including a failure
  during command admission, and a broken journal removes the window request
  capability. The desk reports an applied window close or lock even when its
  journal is unavailable, and a lock sends its receipt before ending the
  parent stream. The desk checks and sends close and lock on the directory
  target, and confirming a close cancels it if a fresh read shows the request
  or window has ended.
- The desk offers to start a lead only with the approved start card's own ID
  and live grant deadline. The managed desk offers the window request key only
  for a recorded launch, and rows awaiting their first launch remain available
  for browsing. The daemon and desk withhold both start controls when the home
  snapshot can no longer confirm that a lead is awaiting its first launch.
  Window status, start and stop offers, and desk rebinds are bound to the
  launch actually held by the window.
- The desk retains a start card while the seat commits its decision, and
  status reports a settled grant once, including when approval crosses a
  status read. It keeps the start card ID when a matching pending status
  arrives after expiry, so the next read can recognize the seat's approval. A
  start card that waits for the seat survives its lead's row leaving the
  directory and returning: the desk shows its comparison code again once the
  lead's status confirms the same window and launch, and forgets the card when
  the window or launch changed or the card ran out. While the daemon shows a
  start card pending, also after the desk's card for it ran out, `s` offers no
  second start request, which the daemon would refuse as `start-pending`. A
  start card that expires during the final directory check, or a start-card
  request whose window expires during the directory lookup, is withdrawn
  without spending the target's shared request spacing.
- A pending window request stays withdrawable when the directory advances to
  another launch before the seat decides. The desk follows its request across
  a change of launch and releases it when its lead reports that it has ended.
  An expired, unopened request releases the desk selection when the same row
  shows a replacement launch, even if the card was already cleared. A pending
  window renewal becomes void if its predecessor drops a requested target
  before approval, and a request is retired when the same row confirms that a
  different request opened its window. Desk requests reject malformed `lead2/`
  identities before they can reach the format 2 control journal.
- The dev agent kit, `qualification/devlaunch/agent-kit.sh`, renders a managed
  lead's version 2 inputs file, its sources and a copy of the stand-in agent
  for the scratch machine, and prints the root steps that provision the lead:
  the workspace and the lead's clone, the agent's copy, the sandbox inputs
  with their lock, the prepare mode run as the workload user, and the stamp.
  It runs none of them and starts nothing; agents run only `--dry` and
  `--self-test`, and the lead runs `--write` on the scratch machine only.
- The dev configuration kit, `qualification/devlaunch/prepare.sh`, renders the
  dev launch configuration files of the scratch machine from the daemon's
  printed identity, the home's printed pins and an inputs file: the daemon's
  managed configuration, the home's configuration, the launcher's instance and
  projects files, the seat pins, the desk map, `desk.conf` and an unsigned
  waiver draft. It prints the bring-up steps in order, with who types each and
  each command quoted for the shell, up to the dev witness, where it stops
  until one exists; and it refuses a slot whose authority is not the daemon's.
  It installs nothing and starts nothing; agents run only `--dry` and
  `--self-test`, and the lead runs `--write` on the scratch machine only.
- `ataniq-console --daemon` shows a band on every screen while the daemon is in
  the dev launch mode (the waiver's eight words and when it ends, red in its
  last day and after it), which no key closes, and the leads view marks every
  lead `DEV`; a release daemon never sends it.
- The dev launch build of `ataniq-holder` (never a release build) checks its
  host and its own place at every start, before it reads its command line: it
  writes the dev mark line on standard error and refuses, exit 2, a production
  host and an executable outside the dev folder or not named as the holder
  (`--version` is exempt from the folder rule only).
- The dev launch build of `ataniq-holder` now serves a managed launch through
  to a dev-local release under the dev waiver: after the handoff and the
  managed start it releases only with the judgement (assertion 10 excused
  while no qualification record exists), its written `judged` answer, no
  production marker and the waiver read again, and writes the event line
  `dev-local-release` first. A release build still refuses `--managed` with
  `managed-not-ready` (or `managed-tag` with the canary tag).
- The dev launch build of `ataniq-home` (never a release build) checks its host
  and its own place at every start, before it reads its configuration: it
  writes the dev mark line on standard error and refuses a production host and
  an executable outside the dev folder. `serve --managed` and `project enroll`
  in that build also refuse a home, witness or daemon key listed in the
  production pins file, and every launch record it writes names the dev
  waiver's digest.
- In the dev launch build only, never a release build, `ataniqd run --managed
  CONFIG` now runs the managed daemon on the scratch machine: after its host,
  sunset and waiver checks it serves the daemon socket (hello and status), the
  inherited desk socket, the inherited root admin socket and the seat gate,
  checks the home and catches the registry up, and settles the launches a
  previous run left unsent. Starting the daemon alone starts no lead: a dev
  trial start needs its waiver and the seat's approval of its card, and a
  config without `home.log_id` is refused before the registry is opened. It
  refuses to run from outside its dev folder or with a home, witness or
  instance key listed in the production pins file, and leaves the seat gate off
  when the gate's key or a seat pin is listed there. Every release build still
  refuses `run --managed` with `managed-not-ready` before it reads a file.
- The dev launch deploy kit also installs the release `ataniq-seat` for the dev
  seat. The helper accepts it only when the Go build information of the
  executable names the seat's command, built static, trimmed and untagged for
  linux/amd64. The kit pins it in the launcher's digests and restarts the dev
  seat's unit only when it is running.
- The dev launch unit proof, `qualification/devlaunch/unitproof.sh`, is the
  lead's root proof, on the scratch machine, of what the managed launch relies
  on: the go-file condition on a transient system unit, the fence, `BindsTo`,
  the ptrace floor, the launch handoff on the holder's standard input, and a
  rehearsal of the managed start's gate and terminal through pasta, the dev
  probe and bubblewrap. It starts only its own transient units and no managed
  lead; any other agent runs only `--dry` and `--self-test`.
- `ataniq-launcher devlaunch uses` (the dev launch build only, never a release
  build, and root only) prints the waiver-uses record the dev launcher keeps:
  every dev waiver it accepted, every start with its card and build hashes,
  each stop (once per unit and signal), every refused start and the waiver's
  expiry, as hash-chained lines
  with the chain's verdict and the run anchor's. It reads only. The dev launcher
  also checks the production markers when it starts and before each start, and
  refuses a start whose clock is behind the record's last line.
- `make devlaunch-build` also builds the dev witness, with the dev launch tag,
  as `build/devlaunch/ataniq-witness-devlaunch`, beside the daemon, the holder,
  the launcher and the home. It is for the scratch machine only and starts
  nothing; the witness's keys, slot and certificate are the owner's. The guard
  test holds the recipe to exactly its five builds.
- The dev launch deploy kit (`qualification/devlaunch/deploy.sh` and its root
  helper `deploy-root.sh`) builds and installs the dev witness,
  `ataniq-witness-devlaunch`, with the other executables: nine in the stage and
  the manifest, into `/usr/lib/ataniq-devlaunch/` with the same mode and owner,
  and its hash in the launcher's digests and the summary. It has no unit yet,
  so no unit is queried, restarted, enabled or started for it, and it is not in
  the waiver's `builds`; its keys, slot and certificate are the owner's. A stage
  or manifest of the earlier eight executables is refused.
- The managed holder (`ataniq-holder --managed --launch-dir DIR`) now also
  reads, before it ends in `managed-not-ready`, the launcher's projects file,
  its own unit, root's sandbox inputs for its role (lead roles only), the
  launch's hook folder and its state folder, with the new refusals
  `projects-file`, `sandbox-inputs`, `agent-digest`, `hook-folder` and
  `state-folder` (exit 2); it first makes itself non-dumpable
  (`launch-handoff` when it cannot). Every build still starts nothing.
- `make managed-build` builds the six managed executables of a release with no
  build tag into `build/managed/`, each under its release name (`ataniqd`,
  `ataniq-holder`, `ataniq-launcher`, `ataniq-home`, and `ataniq-probe` and
  `ataniq-hook` static for Linux/amd64): the executables whose SHA-256 the
  managed activation record names. It runs doctor and starts nothing, and no CI
  job uses it yet.
- The managed desk shows its connection tier, lists leads and can open a live
  output pane. Its phase 1 controls display seat codes and confirmations outside
  the pane and reconnect as a viewer. Window actions require the daemon to
  advertise its request and status operations.
- The managed desk can stop the exact launch shown in its directory. A normal
  stop requires a control window. The rate-limited brake also works with the
  home offline. Both return a journaled command receipt.
  The managed desk protocol adds seat-decided start requests, single-use grants
  and recoverable start receipts. The dev daemon raises the seat's start card
  from root's words in the managed inputs file while its waiver lists
  `pk4-client`. Its waiver deadline applies to desk requests, approvals and
  starts. Any other build refuses the request with `policy-unavailable`.
- Version 2 of the managed inputs file adds a `card` member for a lead's
  definition revision, provider (with its three launch rules set to `true`),
  sandbox, egress and budget. Version 1 files stay valid and raise no card.
  The dev launch daemon plans a desk start card from the registry, the home's
  ledger row and the inputs file. The plan records root's stated values with
  the SHA-256 of the file as the definition's digest. Every other build
  refuses to plan from them (`start-facts-unchecked`).
  See `docs/managed-provisioning.md`.
- In the dev launch build, press `v` on the desk to view a managed lead's
  screen once this daemon has released its start. The view is read only and
  uses a viewer ticket bound to that one view. A restarted daemon views no
  managed lead, and a release build still views none.
- The host layout gains a sandbox inputs folder and an agents folder
  (`/etc/ataniq/sandbox-inputs` and `/usr/lib/ataniq-agents`, and
  `/etc/ataniq-devlaunch/sandbox-inputs` and
  `/usr/lib/ataniq-devlaunch-agents` in a dev launch build). Root writes one
  managed inputs file for each project's lead, `<project>/lead.json`, with a
  lock file and a stamp beside it, readable by every local account but the
  lock. Nothing reads them yet, and no build starts a managed lead. See
  `docs/managed-provisioning.md`.
- The managed daemon of the dev launch build now carries a start after the
  seat's approval through the holder's checks: it dials the holder only
  through a folder that root made, checking the peer before the first byte,
  proves itself with the launch's secret, starts the agent once and waits for
  the holder's judgement and release. On any failure it closes the launch and
  stops what started. After a restart it stops every managed lead it finds
  open, and refuses a start of a lead it has not closed yet
  (`restart-closing`). The console has words for the new reasons
  (`status-lost`, `restart-closing`, `holder-peer` and the holder's refusals
  among them). A release build still refuses `run --managed`.
- Added an owner checklist for the managed desk, with its SSH login, seat
  pairing, control windows and stop controls. The guides identify the live
  output and start checks that are still pending on the dev launch build.
- Locking a managed desk ends its open lead views with a `closing` line
  before disconnecting control.
- `ataniq-probe --managed-prepare --inputs INPUTS` is the one-time
  provisioning step run as the workload user: it refuses root and a one-use
  unit, makes the lead's folders and mount points, checks them, starts no
  process and writes no stamp.
- `ataniq-probe --managed-start --hook-dir HOOKDIR --inputs INPUTS` is the
  workload unit's starter of a managed lead. It refuses unless its unit is this
  launch's and runs nothing else, dials `start.sock` only through its pinned
  folder and only to the sibling holder unit, runs the start sequence's
  workload half and starts only the vector of root's file, in a new session
  with no other descriptor, and exits with its status. Nothing starts a managed
  lead yet.
- `ataniq-probe pass-fds` takes an optional `--connect FD,FD2 DEV:INO PATH`.
  It connects to the socket at `PATH` only when that entry is a socket with
  that device and inode (no link is followed), after every walk and file,
  waits up to 10 seconds for one admission byte from the holder, and places
  the connection at `FD` and `FD2`. Any failure is exit 98 and starts nothing;
  `--read` and `--write` are unchanged. Nothing passes the option yet.
- `ataniq-probe`'s inside mode takes an optional
  `--release-expect EPOCH:INTENT:DIGEST` beside `--release-fd M`. With it,
  `M` must be a connected unix stream socket that is the report descriptor's
  own (the gate connection), a spec whose digest is not `DIGEST` is refused
  with no report (exit 98), and the agent starts only after one complete
  version 2 release frame (`assert.BoundReleaseFrame`) that binds the role
  epoch, the intent and the digest from the command line and the SHA-256 of
  the probe's own report line. End of file, a partial frame or another binding
  is exit 95 and starts nothing. Without the option nothing changes (a socket
  is still refused). Nothing passes the option outside tests yet.
- `ataniq-probe`'s inside mode takes an optional `--release-fd M`: after a
  report that passes it closes its report descriptor and starts the agent only
  after one complete release frame on M, a read-only pipe or FIFO (the frame is
  `assert.ReleaseFrame`: the spec digest and the SHA-256 of the report line).
  End-of-file, a partial frame or a wrong byte is exit 95 and starts nothing.
  Without the option nothing changes, and nothing passes it yet.
- An install kit for the managed layout of an AI host,
  `deploy/ai-host/svc-users/install.sh`, driven by a names file
  (`deploy/ai-host/names/release.names`, or `dev.names` for the scratch
  machine): in phases it plans the access groups and service accounts, the
  persistent folders, the `tmpfiles.d` and `sysctl.d` files, the unit files of
  the home, the daemon and the launcher with the broker, desk and root admin
  sockets, the two slices, the launcher's instance and projects files and,
  with the release names, the trust root's executables and digest file from a
  release manifest. It prints every step with its exact command and every
  file's text; `--run` is root's and applies a plan only with `--confirm` of
  that plan's SHA-256: the owner's with the release names, and, on the scratch
  machine only, the lead's with the dev names. It never starts, enables or
  reloads a unit. Other agents run only `--dry` and `--self-test`. It refuses
  an existing account or group whose user or group number another has (or that
  has a member it must not have), checks every folder from `/` down to each
  input and each file it writes, and checks the form of every value of the
  instance file, never printing a refused one. It refuses a host whose
  `/etc/nsswitch.conf` lists accounts or groups from a source other than
  `files` and `systemd`, since its checks see only the accounts `getent`
  lists. See its guide, `deploy/ai-host/svc-users/INSTALL.md`.
- The authority host's witness can push a notice to the owner's phone through
  the seat's notifier: on every reclaim, every claim after a yield and the
  first ownership change held for acknowledgement. A test notice the push
  service accepted at each witness start makes the notice path ready, and only
  then can `slot-policy --auto-reclaim on` succeed; a notice that is not
  delivered makes it not ready again until a later one is. New: the witness
  configuration's `notice_socket` and the notifier's `--witness-notices`.
  The witness counts a notice delivered only when the notifier's socket is
  served by the user `seat-notify`, as the kernel reports it; on a host
  without that user it has no notice path.

### Changed

- CI runs `make test-devlaunch` as a fourth job, which builds and uploads nothing.
- At waiver expiry, the running dev daemon refuses new starts and requests
  stops for leads with open dispatches. The dev launcher attempts stops for
  each expired waiver it has seen, even when the daemon is down, while the
  launcher process runs and trusts its waiver-uses record. When writable, the
  record attributes delivered expiry signals with `asked_by` set to `expiry`.
  The expiry snapshot lists open launches from the trusted consumed record.
  It marks a launch `stopping` when its remaining groups await proof of exit
  after a verified SIGTERM, and `unstoppable` for other unproven stops. If the
  launcher cannot trust the consumed record, it records `launches: null` and
  `unstoppable: true`.
- Only the managed holder in the dev launch build of `ataniq-holder`
  (scratch machine only) now writes `"dev_launch":true` and `"waiver_digest"`
  to `holder.json` and every line of `events.jsonl`. The digest identifies
  the dev waiver for that launch.
- Dev launch builds (`ataniq_devlaunch`, the scratch machine only) now use
  the one-use unit names every build derives, `ataniq-m2-` and 32 hex digits
  with `-holder.service` or `-workload.service`, in place of an `ataniq-dev-`
  prefix under which the dev launcher refused every start with
  `layout-mismatch`. The dev slice, accounts, paths and service units keep
  their `ataniq-dev` names. Release builds are unchanged.
- The dev launch unit proof treats what the holder and workload accounts wrote
  as data: the holder's listening-socket value must be digits and a colon
  before it becomes a word of the workload's command, a file name or a peer
  process number the accounts chose cannot move root's owner check or its
  `/proc` read, the results folder must be new, and the lines it prints and
  records are cleaned of control bytes.
- `ataniq-home project enroll --config FILE --project NAME --actor WORD
  --authorization WORD` replaces `project seed`, `confirm` and `open`: it
  runs the three steps in one witness session and yields once at the end, so
  a project's enrollment waits for at most one `slot-reclaim-ack` instead of
  one before each later step. A step the ledger already holds prints `already
  applied`, so running the command again finishes an enrollment that stopped
  part way.
- Correct the managed daemon help and guides to distinguish the dev launch
  build from release, canary and owner-channel builds.
- In this release managed launch, starting a managed lead, works only in the
  dev launch build, which is for the scratch machine and needs the owner's
  waiver and the seat decision. Release builds start no unit or managed lead
  until a signed activation record and the seat decision exist.

### Fixed

- A desk start waiting to write to the home rechecks its grant before each
  send. Expiry after a partial write still requires a lookup by request ID.
- Each dev start checks the current local account database. Removing or
  reassigning the daemon account now refuses a start by the running daemon.
- The dev configuration kit identifies the installed witness and where the
  owner enrolls it. The desk guide describes live output from a released holder
  and how to confirm an intended trial start, read its receipt and reconcile
  an uncertain outcome using the command ID.
- The dev launch deploy kit's root helper no longer takes a dev service unit
  whose state it could not read for one that is not running: it refuses the
  install before it puts anything in place when the state query fails or is
  incomplete or the unit is changing state, and `deploy.sh` refuses an
  install reply whose unit actions do not follow from the units' states, and
  a unit that was not running before the install and runs after it fails the
  smoke check, since it may run the old executable.
- In the dev launch build, a seat-approved start can now reach the home's bind.
  The daemon's start preflight checks the role, its registry entry, the waiver,
  the dev accounts and the host. A refusal still gives `launch-refused`, with a
  log line naming the check. Every release build still refuses `run --managed`.
- The dev launcher checkpoints the expiry inventory before fencing. A restart
  can recover launches even when the waiver audit filled during the stop.
- The dev launcher sends one successful expiry TERM to the same observed
  invocation during its grace period when the daemon and watcher both ask.
- A verified managed start drops the target from other desks' windows and
  closes a window that has lost its last target.
- The managed holder checks again that its state folder is empty just before
  it opens its event log, removes a `start.sock` that fails its check after
  binding, stops serving a refused start once its service or terminal ended,
  and ends a released start whose attach and control service ended by itself
  with `serve-ended`, exit 2, instead of 0.
- A launch notice to the desk now compares role epochs under the desk's lock,
  so one read before a newer launch can no longer close a window opened on it.
  A start that binds nothing no longer closes the window of the start that did
  bind before that one's rebind, and a launch recorded for a lead whose row the
  directory no longer shows still reaches the windows that hold it.
- The root launcher refuses a projects-file line whose project, with `/lead`
  added, is not a lead's role (such as `a/coord`, which names a coordinator's
  role), as the managed holder already did.
- A launch the registry records now drops the target from every other desk's
  window and closes a window that has lost its last target, also when the
  start that bound it could not prove its outcome (its receipt stays
  uncertain) and when the home's launch check recorded it. A late notice of an
  older launch no longer revokes a window that holds a newer one.
- The seat's pending list and card details now show the same start card expiry
  as the desk after a wall-clock adjustment.
- A dev launcher keeps the launch in its waiver-expiry inventory when a fence or emptiness check spans the deadline, including after restart.

### Security

- The daemon refuses to reopen a control journal with malformed extended directory target IDs, including base64-encoded targets. Existing short identifier records still replay.
- The daemon rechecks the desk window before recording a fresh command or approving a renewal when a directory read spans the deadline.
- A cancellation read after confirmation still cancels the desk command while the desk rechecks permission, even if dispatch has yet to receive the key.
- A managed desk that disconnects during a start loses its authority as soon
  as the control reader observes the disconnect. Disconnecting also cancels
  an in-flight stop or brake-stop. If the daemon cannot prove the stop, it
  records an uncertain receipt with reason `stop-unproven` under the
  submitted command ID.
- The desk rechecks its terminal input queue after draining it so a write
  larger than the first readable count is checked again before a new prompt.
- The desk discards queued keys, including quit, from a superseded screen.
  A key can only confirm or cancel the prompt the terminal had finished
  displaying.
- The desk silently drops confirmation and cancellation keys read in the first
  600 ms after it finishes writing a new prompt and flushing terminal input.
- The desk discards terminal typeahead when it finishes painting a new screen or prompt, including keys waiting behind an earlier read.
- Managed starts recheck the seat-approved card and policy after the home
  answers a bind. A changed plan abandons the launch before dispatch.
- The daemon rechecks the desk connection, window and seat grant after its last registry read. A disconnect during that read abandons an already bound launch.
- A backward wall-clock step can no longer extend the five-minute lifetime
  of a desk start grant, including while the daemon checks a start.
- Desk window approval and use expire at the earlier of the elapsed limit and the seat card's signed closing time, including after a clock adjustment.
- A desk window or renewal closes by the time printed on its seat card, including when approval takes several minutes.
- The managed desk journals the scope and card digest before publishing a
  window request, and the verified seat decision before opening the window.
  Close and lock records identify the actor and reason. Existing journals
  upgrade on open and retain their earlier records.
- An accepted desk window request counts toward the six-per-hour limit even
  if the daemon subsequently fails to raise its seat card.
- The desk ends the connection on contradictory window or start-grant status.
  Upgrade the desk and daemon together. Open replies from older daemons omit
  the held launch that the desk now requires.
- The root launcher refuses a managed start, at `start-holder` and at
  `start-workload`, with the new refusal `ptrace-scope` when
  `kernel.yama.ptrace_scope` is below 2 or cannot be read, the level the
  service-user install already sets; at `start-holder` no name is consumed,
  at `start-workload` no start is sent. The managed holder's standard input
  is now a socket on which the launcher hands it the per-launch secret and
  its terminal, only after the holder said it is ready, never through a file.

## [0.0.18] - 2026-12-01

### Added

- `ataniqd admin`, root's commands of a managed daemon's admin socket, run as
  root on a managed host: `break-glass list` shows the live desk control
  connections, and `break-glass open --conn CONN --lead TARGET --minutes N
  --ops OP[,OP] [--reason TEXT]` opens a window of 1 to 30 minutes on one of
  them that never allows start (a stop-only window in this phase), journaled
  with root's reason and told to the seat; `pair` shows a one-time pairing
  code only as a QR drawing and confirms the first seat credential on a typed
  `yes` (a later one needs the seat's confirmation and is refused with
  `seat-confirm-needed`); `desk unlock` and `desk brake-off --desk ACCOUNT`
  act on one desk. The client checks the socket's path (root's, mode 0600)
  and that the daemon's hello came from the configured daemon user. No build
  serves the socket yet, so on a host every command ends at exit 20 (no
  admin socket), or at exit 10 where there is no managed configuration; a
  build with a tag refuses them at exit 2.
- A read-only check of the desk accounts of an AI host,
  `deploy/ai-host/desk/desk-kit.sh`, for the owner's sitting S5 and the
  hardware-key sitting: it judges the desk account and its groups, its files,
  sshd's effective settings for it, its key lines, its session-end rules, the
  desk socket folder and socket, the desk map, `desk.conf` and Yama, from one
  listing of the host, and prints plain steps for each finding, never a
  command. It creates, changes and starts nothing, and under `--check` runs
  only sshd's read-only test mode beside the listing tools. Agents run only its
  `--self-test`, which judges saved listings in place.
- `make devlaunch-build` builds the managed commands with the dev launch build
  tag (`ataniq_devlaunch`) into `build/devlaunch/`, each named with a
  `-devlaunch` suffix (`ataniqd-devlaunch`, `ataniq-holder-devlaunch`,
  `ataniq-launcher-devlaunch`, `ataniq-home-devlaunch`), for the scratch
  machine only. It runs doctor and starts nothing, and no release and no CI job
  uses it. `make test-devlaunch` runs the tests of the code behind that tag; CI
  does not run it yet.
- The dev launch deploy kit, `qualification/devlaunch/deploy.sh`, builds the
  dev launch binaries of a commit and installs them on the scratch machine
  named as its argument, through a root helper the owner installs there
  (`qualification/devlaunch/deploy-root.sh`) and his sudo rule for it. The
  helper refuses a host that shows a production marker, and restarts only
  the dev service units already running. After a deploy it pins the installed
  hashes in the dev launcher's digests and in the dev waiver's `builds`,
  through the dev build's `ataniqd activation set-builds`, raising the
  waiver's epoch by one. The layout table names the service units of the
  daemon, the home and the launcher.
- `ataniqd activation set-builds` (the dev launch build only, never a release
  build) reads an activation record on its standard input and writes it back to
  standard output with the six executable hashes given as flags (`--ataniqd`,
  `--ataniq-holder`, `--ataniq-launcher`, `--ataniq-probe`, `--ataniq-hook` and
  `--ataniq-home`, each 64 lower hex digits) and its activation epoch raised by
  one. It writes no file, refuses to run as root and installs nothing.
- The `hello` and `status` results of the daemon may carry a `dev_launch`
  member (the waiver's digest, its eight words, when it ends, its epoch and its
  projects). Only a daemon built for the dev launch mode on a scratch machine
  sends it, never a release build, and clients refuse a malformed one.
  `ataniqd status` prints it first, as a `dev-launch` line.
- The holder takes the managed command line the root launcher builds,
  `ataniq-holder --managed --launch-dir DIR`. It reads and checks, writing and
  starting nothing, the launch folder's place in the host layout, the
  installed managed activation record, the launcher's root-owned instance file
  and the launch record copy in the folder (against the home key in that file),
  the record's binding to the activation record, and the hashes of the probe
  and hook executables. It then refuses with `managed-not-ready` (exit 2) in
  every build, since no release path exists yet. A build with the
  `ataniq_canary` tag refuses `--managed` with `managed-tag` before it reads
  anything.
- `ataniq-home activation show --config FILE` reads the installed managed
  activation record once and prints the line `ataniqd activation check`
  prints, `activation ok epoch N sha256 HEX digest WORDS` (exit 0), or the
  record's `off` (exit 3) or `invalid` (exit 4) reason, so the owner compares
  the two lines and the hash noted when signing. It writes nothing.
- `ataniq-home client enroll --config FILE --daemon-pin FILE --uid N
  --cgroup PATH [--replace]` pins the one daemon a managed home serves: it
  reads the line `ataniqd identity export` printed, checks that its authority
  is the public key's and the ledger's, and writes the 0600 `daemon.pin` with
  the daemon's user ID and unit control group in the binding directory. The
  same pin again is `daemon pin unchanged`; another needs `--replace`, which
  takes the exclusive installation lock. It refuses root and never opens the
  daemon's state folder.
- `ataniq-home project seed|confirm|open --config FILE --project NAME --actor
  WORD --authorization WORD` enrolls a managed project at the home for the
  enrolled daemon, one ledger step per command: it serves the witness link,
  claims a session, opens the store with its launch log (the first managed
  command creates the log), appends and advances the step and yields the
  session. A repeated step prints `already applied`. A step whose claim
  follows a yield waits for the owner's `slot-reclaim-ack` at the witness.
  `ataniq-home pins` also prints `home_key_id`, the ledger's authority, store,
  incarnation and ID, and the launch log's `log_id` (or `log_id=absent`) once
  a binding exists, for the daemon's managed configuration.
- `ataniq-home serve --config FILE --managed` serves the enrolled daemon on
  the home gate socket of the build's layout (`/run/ataniq-home/gate.sock` in
  a release build): it serves the witness link, opens the store with its
  launch log, starts the witness refresh and only then the gate, which admits
  only the pinned daemon's user ID and control group. A launch record is
  issued only on a fresh witness view and a valid activation record whose
  epoch is not below the one kept in `activation.seen` beside the binding;
  lookups and snapshots need no fresh view. SIGTERM stops the gate, then
  yields the witness session and prints `home serve managed stopped
  yielded=true`; a fenced home exits 1 with `witness-fenced` and no yield. It
  starts no unit and no process.
- `ataniqd run --managed CONFIG`, the entry of the managed daemon, which no
  build runs yet: every build refuses it before it reads any file, with
  `managed-not-ready` (exit 10), and at exit 2 in a build with the
  `ataniq_canary` or `ataniq_ownerchannel` tag or with any other flag of
  `run`. The daemon stays read-only. Two read-only commands of the managed
  activation record: `ataniqd activation draft` prints the unsigned record of
  this host (the exact file bytes, RFC 8785 and one LF) from the managed
  configuration and the hashes of the six executables, every other input a
  required flag; `ataniqd activation check` prints `activation ok epoch N
  sha256 HEX digest WORDS`, or the record's `off` or `invalid` reason (exit 3
  or 4).
- `ataniq-seat --seat-journal DIR` keeps the seat's own append-only journal on
  the authority host: for every control card decision the seat relays, the
  canonical bytes of the card the phone was shown, their digest, the decision,
  the assertion's credential ID and the time, written and synced before the
  decision is sent, and its outcome after; and the seat's own acts on a desk
  (close, lock, brake off, unlock). The file is `DIR/seat-journal.v1.jsonl`,
  one canonical record to a line chained by digest, with the folder at mode
  0700 and the file at 0600 under an exclusive lock. For a start card the
  digest is the `card_sha256` the home signs into the launch record, so the
  owner can compare the two without trusting the daemon. Without the flag, or
  while the journal cannot be opened, written or is full, the seat relays no
  control card decision (fixed codes `seat-journal-off`,
  `seat-journal-unusable`, `seat-journal-failed`, `seat-journal-full`);
  Qargi decisions, pairing and reading go on. A torn last line is cut and
  noted, and any other damage refuses the journal.
  `ataniq-seat journal-check --seat-journal DIR [--card-sha256 HEX]` reads it
  without a lock or a change and prints the counts, the decisions with no
  outcome, and the decisions of a digest. The seat's guard now also passes
  the control port through, which it did not before, so the control pages
  and decisions are reachable once the gate offers them.
- A read-only check of the service-user layout of an AI host,
  `deploy/ai-host/svc-users/svc-users.sh`, for the owner's sitting S5: it
  judges the accounts and groups of the managed path, the root-owned trust root
  and its digest and instance files, the runtime folders and sockets, the units,
  the polkit rules and Yama, from one listing of the host, and prints plain
  steps for each finding, never a command. It creates, changes and starts
  nothing. Agents run only its `--self-test`, which judges saved listings in
  place.
- `make test-dash` runs the tests of `./tests/` with their shell set to dash,
  the shell CI's `/bin/sh` is, from a host whose `/bin/sh` is bash (it
  refuses with `missing: dash` when dash is not installed; `DASH=PATH` names
  another dash, and `/bin/sh` is not changed). The shell the shell tests
  use is now `$ATANIQ_TEST_SH` (an absolute path to an executable) when set,
  else `/bin/sh`: their stubs start with it and their scripts run with it.
  A test run through `scripts/go-tool.sh` while `ATANIQ_TEST_SH` is set is
  never cached (the wrapper adds `-count=1`), so a result under one shell
  never stands for another. `make test` is unchanged, and CI does not run
  the target.

### Changed

- `ataniq-desk` authenticates the daemon by its greeting, not by the desk
  socket's peer credentials, which are root's once the system manager makes
  the socket and the daemon only inherits it. The broker now requires that
  root made the socket and that the daemon's first frame, a fixed greeting
  line, came with the kernel-checked credentials (SCM_CREDENTIALS) of the
  user that `desk.conf` names, before it sends a byte; a greeting without
  credentials, from another user, or after any other byte is refused. The
  daemon's desk listener sends that greeting only to a desk it admits; a peer
  whose user is not the desk's gets one version 2 `unauthorized` line and the
  connection closes, with no greeting. `desk.conf` is unchanged. The desk
  guide describes this: the desk socket must be root's, made by the system
  manager, and the broker sends nothing until the daemon's greeting has come
  with the kernel-checked credentials of the user `desk.conf` names. It no
  longer says the broker checks the socket's peer user.
- The sandbox hook helper `ataniq-hook` no longer needs the `ataniq_canary`
  build tag: ordinary builds and `make test` now include it. Its behaviour is
  unchanged: it reports one bounded hook observation for its row and exits
  silently, including when the hook port is unavailable. `make canary-build`
  still builds it into `build/canary/ataniq-hook`.

### Fixed

- The canary run script's clean-up chain keeps waiting for the owner's key
  after a signal when `/bin/sh` is dash: a read that a trapped signal cut
  short made every later read of the same input fail at once under dash, so
  the second wait of a chain took the end of the input for a missing key.
  One no-op command with a redirection between the reads ends that state,
  and bash behaves as before.
- Stopping a scratch lead no longer signals a unit of an older epoch whose
  launch intent the registry never recorded: such a unit is shown `unknown`
  (`stale-unit`) and left alone. A late unit of a recorded launch whose reply
  was lost is still stopped.
- The AI host's service-user check (`deploy/ai-host/svc-users/svc-users.sh`)
  now reads the `[Socket]` section of the desk socket unit as systemd does.
  An indented `ListenStream` or a tab-indented `SocketMode` was dropped from
  its listing, so a second listener or a wrong mode passed while systemd
  applied it. Blanks at either end of a line are now stripped, blank and
  comment lines are skipped, and a line it cannot read as `KEY=VALUE`, one
  that ends in a backslash, or a section header that is not closed stops the
  check instead of passing.

### Security

- `ah-release build` and `ah-release check`, and the no-AI check that
  `ah-switch` and the boot check run on a release, now refuse a file of the
  release's `bin/` that was built with the canary, owner-channel or dev launch
  build tag, that holds the dev build's mark, or that is an executable whose
  Go build information cannot be read: `FAIL: tagged-binary` for the builder
  and the check (a build makes nothing), `HIT tagged-binary` for the no-AI
  check. The detail names the tag, or says `mark` or `unreadable`.

## [0.0.17] - 2026-11-30

### Added

- `share/ah-fetch`, the authority host's pull helper, run by the owner as
  `sudo ah-fetch ID` in tmux: a thin POSIX sh wrapper whose every check of
  the fetched bytes is the installed `ah-switch`'s. It refuses unless it
  runs as root with a terminal, reads `/etc/authority-host/fetch.conf`
  line by line (`AI_HOST`, an address; `AI_PORT`; `EXPORT`; `SIGN_KEY`;
  `SIGNERS`; never sourced, each value checked), takes a single-run lock
  and needs systemd 257. It fetches the one file `EXPORT/ID.tar` with sftp
  in a transient systemd unit (a dynamic user, systemd's sandbox, address
  filters that let through only `AI_HOST`, the key, `known_hosts` and the
  batch as credentials) into a bounded tmpfs at `/run/ah-fetch/in`. The
  unit checks its own sandbox in its one, unprivileged step, then waits at
  a gate for one byte that the helper sends only once systemd's own record
  of the unit (`systemctl show`) says that check exited 0 and the gate
  runs, and only when `ah-switch netproof UNIT --allow AI_HOST` exits 0.
  Root copies the archive, runs `ah-switch stage ID --from ARCHIVE`
  (passing `--counter-jump N` and `--second-builder-digest HEX`, the
  archive's SHA-256 a second builder printed, whose shape it checks and
  which the stage compares with the archive; every pull carries it unless
  the release's only changes are the fixed ones), signs
  `SHA256SUMS` with `ssh-keygen -Y sign` in a cleared environment (the
  passphrase is the owner's consent), verifies it against
  `allowed_signers`, shows `ah-switch --dry`, asks for a yes and switches
  with hangup, interrupt and terminate ignored (the dry run and the switch
  get the same `--counter-jump N` as the stage, since the switch applies
  the counter rule again), then prints
  `ah-switch status`; the owner types the ack. Every output from the AI
  host or the switch is shown made visible, nothing typed is echoed or
  logged, and any failure stops before the signing prompt. A stage not
  switched to is kept with its archive and a root-only marker holding the
  archive's SHA-256: `--resume ID` stages it again (and reuses its
  signature only when it verifies), `--drop ID` and `--clean` remove kept
  stages, `--local FILE.tar` skips the fetch only, `--fetch-only ID` (for a
  baseline) runs the same gated fetch, keeps root's copy as
  `/var/lib/ah-fetch/ID.tar` and prints its path and SHA-256 without staging
  or signing anything, with a hint whose stage command carries
  `--second-builder-digest HEX`, `HEX` typed from an independent rebuild's
  own output and never copied from the printed SHA-256, which the stage
  compares with it (an archive of the ID already kept there
  with no marker is never replaced: every run of the ID but `--resume` is
  refused until `--drop ID` removes it), and `--self-test`
  prints the pinned unit line and the tool list and runs nothing. After a
  healthy switch it prints one notice line when the installed helper
  differs from the live release's `share/ah-fetch`, or the release has
  none, and never copies, replaces or runs that copy. An empty
  `--counter-jump` or `--second-builder-digest` is a usage error, and a
  Ctrl-C at a prompt of `--resume` removes the kept stage, its archive and
  its marker, so that a new pull of the release is not refused. The unit's
  check of its own sandbox strips the carriage return that real ssh and
  sftp put at the end of each line before it matches a refused connect,
  so that it passes on a real host, and the pull qualification's checks of
  ssh, sftp and sshd output strip it too.
- `qualification/pull-deploy/qualify.sh`, the owner's qualification of the
  authority host's pull on a throwaway scratch machine with systemd 257 or
  newer. `--run` (the owner's alone, as root) proves on a real kernel that
  `ah-switch netproof` finds cgroup_skb programs in both directions on a unit
  made with the helper's own properties and is refused without root or
  without a capability (EPERM); that it refuses a unit without address
  lines, with accounting only, under a slice with its own allow list, or
  with `RestrictNetworkInterfaces`; that the fetch unit's gate holds sftp
  until its byte and a gate that times out leaves no unit; that from inside
  the unit loopback and a second local address are refused while the
  allowed address reaches a local read-only sftp export; and that one whole
  pull of a test release through `ah-fetch` ends in a healthy switch. Each
  check prints PASS or FAIL with its evidence in a results folder, bpftool's
  view is recorded once, and everything the run made is removed on exit or
  on a signal. `--dry` prints every step with its exact command and
  `--self-test` prints the units and commands; neither runs anything, and
  they are the only modes an agent runs. The scratch machine must have an nftables ruleset loaded,
  as an authority host does, and `--run` refuses before it makes anything
  when `nft list ruleset` prints nothing; the guide gives a minimal
  default-deny ruleset and a systemd-nspawn container route for a
  development host that has AI tools.
- `ah-release build` also writes the release archive `ID.tar` beside the
  release folder and prints its size and SHA-256 (`archive ID.tar (N
  bytes) sha256 HEX`): one canonical, uncompressed USTAR file of the
  folder, entries sorted by path with every folder first, only folders
  and regular files, owner 0 with no names, time 0, no PAX or GNU records,
  folders and `bin/` files 0755 and every other file 0644, so a second
  builder of the same inputs writes the same bytes and one digest covers
  the content, the modes and the folders. A name is now at most 100 bytes
  and a path must fit a USTAR header (`bad-name`), a folder of the source
  other than `bin`, `etc` and `share` may not be empty (`empty-folder`),
  and an existing `ID.tar` is refused like an existing folder (`exists`).
- `ah-release check` also reports the two rules the switch's import and
  `ah-switch stage` hold: a file with an execute bit outside `bin/`
  (`FAIL: exec-outside-bin`) and an empty folder other than `bin`, `etc`
  and `share` (`FAIL: empty-folder`), each with the path it is about.
- `ah-switch netproof UNIT --allow ADDR` proves, before the fetch client
  of a pull starts, that the transient fetch unit may reach only `ADDR`.
  From `systemctl show`, each output parsed as a whole: `IPAddressDeny` is
  any, `IPAddressAllow` is exactly `ADDR`, `IPAccounting` is no, the
  unit's filter paths and `BPFProgram` are empty (systemd prints no
  `BPFProgram` line for an empty one, which reads as empty), and
  `RestrictNetworkInterfaces` is unset (no line, an empty value or `~`, as
  systemd prints an unset one), and no parent slice, from the unit's
  `Slice` up to `-.slice`, sets `IPAddressAllow`, `IPAddressDeny`,
  `IPIngressFilterPath`, `IPEgressFilterPath` or `BPFProgram` or has
  `IPAccounting=yes`; the slices must be the folders of the unit's
  `ControlGroup`. A repeated or unknown property is refused. From the
  kernel: cgroup_skb
  programs are attached to the unit's own cgroup for ingress and for
  egress, and the unit, its main process, its cgroup and its slices are
  the same after the query. It prints the escaped report and exits 0 only
  on a full proof, 1 on any refusal (`netproof: REFUSED:`), and 2 on a
  usage error, which includes not running as root and any `--root`.
- `ah-switch stage ID --from FILE.tar` stages a release archive of
  `ah-release build`: when `--from` names a regular file it is read in Go
  and refused (`archive-invalid`, `bad-entry`, `bad-name`, `empty-folder`
  or a limit's code, with nothing kept) unless every header is byte for
  byte the canonical one, the paths are sorted with each folder first and
  none twice, only folders and regular files appear, the padding is zero
  and the two zero end blocks end the file, all within the switch's entry,
  size and per-file limits. It is extracted with the import's rules for
  new files and checked as a folder is; what was parsed, written again,
  must have the archive's own length and SHA-256, which the summary prints
  as its `digest:` (the SHA-256 of `SHA256SUMS`, still the signed object,
  follows as `sums digest:`). A folder `--from` stages as before.
- The switch's import and `ah-switch stage` refuse a file with an execute
  bit outside `bin/` (`bad-mode`) and an empty folder other than `bin`,
  `etc` and `share` (`empty-folder`), the builder's own rules.
- `ah-switch stage` compares its checked copy with the live release before
  the summary and its digests: every path that is added, removed or changed
  (an execute bit alone included) is listed with its class, expected or
  unexpected, and no content of a file is ever shown. Expected by the fixed
  rules are a `MANIFEST` whose `id`, `counter` and `commit` lines alone
  differ, each naming its release (a `commit` value that starts with the
  short commit of the release ID), and a plain service unit
  `etc/systemd/system/NAME.service` that is byte-equal to the live one once
  the live release ID is replaced by the new one, `NAME` a valid plain
  systemd unit name (letters, digits and `:_.-` only, not starting with `.`
  or `-`, the whole name at most 255 bytes). No other file of
  `etc/systemd/` has a fixed rule: a drop-in of any unit, a template or an
  instance (`@`), a unit of any other type and the systemd manager's own
  configuration (`etc/systemd/system.conf.d/`, say) need a matching second
  build like any other change. Without a matching second build the
  stage's `SHA256SUMS`, the bytes the owner signs, must also be byte for
  byte the form the release builder writes of its own lines (one line
  `<sha256>  <path>` per file, sorted by path, nothing else: no blank line,
  no binary marker, a final newline); any other form fails the stage with
  `compare-failed` naming `SHA256SUMS` and saying that a matching second
  build is needed. `--second-builder-digest HEX`, for a stage
  from a release
  archive only, takes the SHA-256 a second builder printed for the archive
  (64 lowercase hex digits); the stage compares it with the archive's own
  as soon as it has read the archive and fails with
  `builder-digest-mismatch`, naming both, when they differ. When they are
  equal the archive is byte for byte what the tagged source builds, so
  every change is expected. Any other change (in `bin/`, `etc/`, `share/`
  or any other folder, added, changed or removed) fails the stage with
  `compare-failed`, naming the path and saying that a matching second
  build is needed, before anything is signed, and keeps no copy: in
  practice every pull carries the digest of an independent rebuild of the
  tag. The list's last line says either that every change is explained
  (by the fixed rules or by a matching second build) or which change needs
  a second build, and the summary's `changes:` line says which applied.
  Every path is printed whole and escaped, never cut (a path of a release
  is at most 255 bytes). With no current release no fixed rule explains
  any path, so a first release is staged only from an archive with a
  matching `--second-builder-digest`; without one the stage fails with
  `first-release-needs-builder` before it copies anything. A comparison
  that cannot be made whole (a read, a bound, a file that no longer matches
  its sums, a live release that does not verify, a line that cannot be
  written) fails the stage with `compare-failed` the same way.
- `ah-switch stage ID --from INCOMING_DIR [--counter-jump N]` copies an
  incoming release folder with the switch's own import into a new
  root-owned folder of `/var/lib/authority-host/stage` (made mode 0700 the
  first time, outside `releases/`; the input must lie apart from both),
  and checks only that copy: links, special and hard-linked files, every
  name and sum of `SHA256SUMS`, no `SHA256SUMS.sig` brought with it
  (`signature-brought`), `MANIFEST` and `SHA256SUMS` in printable ASCII
  (`not-printable`), `MANIFEST` against the typed ID, the command lists,
  the units' environment and the counter rule of a switch; a units'
  environment it cannot check whole (an `EnvironmentFile=` whose specifier
  it does not resolve, so the variables are not checked), which a switch
  only notes, fails the stage with `unit-env-missing`. It then prints
  a one-screen summary, every value quoted, and the SHA-256 of
  `SHA256SUMS`, the bytes a signature covers, and exits 0; any step that
  fails exits 1 and keeps no copy. It takes the switch lock shared, never
  makes the state folder, a lock file, a journal, `deploy.json` or an
  import record, writes nothing in `releases/` and runs no file of the
  release. `--root DIR` runs it on a test tree without `--allow-exec`.

### Changed

- The changelog fold refuses a fragment with a line that starts with `<`
  after its leading spaces and any list or quote markers (such as `- `,
  `1. ` or `>`), with exit 2 and nothing changed, naming the fragment and
  the line, and `make changelog-check` (the fold's `--check`) also fails
  (exit 1) on such a line of `CHANGELOG.md`, naming `CHANGELOG.md:N`. A
  wrapped placeholder such as `<file>` first in a line can begin a raw HTML
  block on the project's site and make its check fail; the site of 0.0.16
  could not be built for one such line. The changelog rule refuses every
  such line, which is stricter than the site's own check, and finds it
  before a tag. `--check` prints `CHANGELOG.md: no line starts with <` after
  its line on the fragments when it passes, and is refused (exit 2), naming
  the path, when `CHANGELOG.md` is missing or is not a regular file.
- `ah-release build` refuses a path inside a release of more than 255
  bytes (`bad-name`), the USTAR limit, where it allowed 512: the builder
  and `ah-switch` now share one rule for the names, the length and the
  depth (16 folders) of a path inside a release.
- `ah-switch` refuses a release whose counter is more than 8 above the
  highest counter ever attempted (a host that never switched counts as 0)
  with the new failure code `counter-jump`, at the counter step and with
  nothing run, unless `--counter-jump N` names exactly that counter: a
  counter is used for good, and a jump is now always the owner's choice.
  `--counter-jump` naming another counter, or given to `--rollback-to`,
  `status`, `boot`, `recover`, `inhibit-clear` or `ack`, is a usage error.

### Removed

- The authority host's push is gone. `deploy/authority-host/deploy.sh`, its
  tests and every guide section about pushing (the deploy key, the deploying
  user, its sudo rule and "Who may switch") are removed: no account takes a
  login from an AI host and no sudo rule names the switch. A release is now
  pulled by the owner, in his own session on the authority host, with
  `sudo ah-fetch --second-builder-digest HEX ID` (see `deploy/authority-host/DEPLOY.md`, rewritten for the
  pull: the read-only export folder on the AI host, the fetch key,
  `known_hosts` and `/etc/authority-host/fetch.conf`, the signing key and
  `allowed_signers`, the one-time hand install of `ah-fetch` and the switch,
  and what the owner types). The release signing key now lives on the
  authority host, not on the laptop (`docs/outward-keys.md`). The README
  documents `ah-switch stage`, `ah-switch netproof`, `--counter-jump`, the
  failure codes `counter-jump`, `signature-brought`, `not-printable`,
  `compare-failed`, `bad-mode`, `empty-folder` and `archive-invalid`, the
  release archive and its limits (255-byte paths, 100-byte names, depth 16),
  the stage folder and the classes of the comparison. The bootstrap is said
  once to be trust on first use, with a second builder's archive digest
  recommended before its first root run. A test fails when the guide and
  `ah-fetch` disagree about an option or a `fetch.conf` key. An older host
  removes its deploying account by the new section "Removing the deploying
  account of an older host".
  The boot unit moved from `bootstrap/` to
  `deploy/authority-host/share/ah-switch-boot.service`, so every release
  carries it, listed in `SHA256SUMS` and covered by the owner's signature;
  the guides install it from the verified live release (its line checked,
  read through `cat -v`), and no step fetches it from the AI host by hand.
  DEPLOY.md and the README say plainly that every pull needs
  `--second-builder-digest HEX` from an independent rebuild of the tag (the
  second builder rebuilds the tag and prints the archive's digest) unless
  the only changes are the fixed ones, and that a first pull (no live
  release) always needs it; the baseline's stage on a new host carries it
  wherever it appears, and its digest is the second builder's, never one the
  AI host sent. No guide asks the owner to read a diff before signing: the
  stage shows none. The failure rows of `first-release-needs-builder` and of
  a `compare-failed` change that needs a second build say to pull again with
  the second builder's digest, and the guide says once that a matching
  digest proves the release is what the tagged source builds, not what that
  source does; the pull qualification's first pull passes the digest of a
  second build of the same inputs.

## [0.0.16] - 2026-11-29

### Added

- The authority host's README has a short routine, "After a package update,
  before a reboot": it runs the boot check dry, with the command the boot
  unit runs (the release's own `ah-noaicheck`, phase `post`, with a new
  listing of the firewall), and says what to do with each kind of finding. It
  also says what the boot check is for: a tripwire for the owner's own
  mistakes and for drift, which does not stop a local account that wants to
  hide a tool.
- `ataniqd identity export [--state-dir DIR]` prints the daemon's public
  identity as one JSON line: version, authority, store incarnation, the fixed
  store `ataniqd` and the Ed25519 public key in hexadecimal. It prints no
  private byte. A home reads it to pin the daemon without ever reading the
  daemon's state root.
- The record of a control card, the card the owner decides on the seat for a
  desk's control window, its renewal, the start of a lead and the unlock of a
  locked desk, is built and tested in `internal/approval/controlcard` (schema
  `ataniq.control-card/1`, canonical bytes, digest, a fresh short code per card
  and, for a start, the values of the bind-launch request). The owner's
  decision on such a card is a passkey assertion over a new challenge domain,
  `ataniq.seat.control/1` (`ownerwire.ControlChallenge`), which a login or a
  Qargi decision never satisfies, and `card.ToolInputLabel` is the label of a
  permission card's tool input. No command raises or shows these cards yet.
- `ataniq-desk`, the desk account's login shell, is added with `make desk-build`:
  a broker that takes the terminal, checks the daemon's user on the desk socket
  before it sends anything, and one Landlock- and seccomp-confined renderer
  process per viewed lead, joined by a checked cell-grid format. It has no
  control or view screen yet. See `docs/desk-control.md`.
- The lead sandbox qualification harness checks its own evidence against the
  bubblewrap arguments of the plan. Case G1 has a third result,
  `bind-source-facts-complete`, with the keys `argv_bind_count`,
  `facts_complete`, `omitted_facts`, `unexpected_facts`, `mismatched_facts` and
  `argv_problem` in `bind_sources`; it fails when a bind source has no fact.
  Case S21 has a fourth result, `planted-paths-cover-the-binds`, with the keys
  `argv_mount_points`, `paths_covered`, `unplanted_points`, `unexpected_paths`
  and `argv_problem` in `planted_paths`; it fails when a mount point is not
  planted or a planted path is no mount point. The evidence format stays 3, with
  keys only added.
- The authority-host witness can hand a home its session back without the
  owner, once the owner turns it on: a home yields its session on a clean stop,
  and a restarted home can reclaim one that has been silent for 7 minutes,
  at most 3 times before the owner acknowledges. Every session obtained this
  way, or by a claim after a yield, may read and launch but cannot advance
  ownership until `ataniq-witness slot-reclaim-ack`. New owner commands
  `slot-policy`, `slot-reclaim-ack` and `slot-status`; the policy cannot be
  turned on until a notice path is ready, which nothing ships yet. The
  owner's controls keep their own revision and receipt chain, so changing the
  policy or acknowledging never stops the running home's next advance. An
  acknowledgement names the reclaims the owner saw and is refused if another
  has landed since: `slot-reclaim-ack` acknowledges only with `--seen-count N
  --seen-digest HEX`, the `seen_count` and `seen_digest` that `slot-status`
  prints; without them it commits nothing and prints what it would cover and
  the command to run. Its receipt records what it covered. The witness
  refuses, as an invalid request, a boot identifier, launch-log identifier or
  invocation identifier in a claim, yield or reclaim that is not 1 to 128
  bytes of printable ASCII without a space, and `slot-status` prints
  `last_launch` in quotes like `boot_id`, so a home's identifier can neither
  end the line the owner reads before acknowledging a reclaim nor carry a
  terminal escape sequence. A reclaim is refused with `notice-not-ready`
  while the witness's notice path is not ready, even when the owner turned the
  policy on earlier, for example before a restart with the path broken; the
  owner relies on the pushed notice to learn of a reclaim, and replaying the
  journal is unaffected. The new
  message kinds are additive, so a home that does not know them keeps working;
  switch the witness first. Nothing here is used until the owner switches the
  authority host.

### Changed

- `ah-noaicheck` runs its direct AI tests first, each to completion and on a
  budget of its own, before any open-ended walk: the release's own units,
  the running processes, the installed packages (the forbidden ones), the
  startup files and the credential paths of each home, the agent and
  installer names in every folder of the PATH inventory and in each home's bin
  folders, the environment files and the enabled units. The names are asked
  for one by one in each folder, so the check never lists a folder to look
  for a binary there. Only then does it walk `/usr/local`, `/opt`, the
  `node_modules` folders, the system's bin subfolders and every home (its
  tool manager folders included), and read the ports and the firewall. A
  nested or oversized tree that spends the run's budget can no longer make
  the check skip a running agent, a forbidden package or a planted binary: the
  report lists them and ends with `HIT incomplete budget`.
- `ah-noaicheck` marks every hit as a finding (`HIT`) or a note (`NOTE`, an
  installed package that is not in a filled `packages.allow`), in the text and,
  as `class`, in `--json`. It exits 0 when no hit is a finding (notes
  allowed), 1 when any hit is a finding and 2 on a usage or read error; there
  is no other status (before, any hit exited 1, an unlisted package included).
  A finding is what the check found (an agent binary, installer, credential
  path, provider-key variable, agent process, forbidden package, unit, port,
  firewall difference or outbound proxy target) and also every incomplete
  result, a check that did not finish or could not see a place: the budget
  spent, a walk stopped by its depth, an input that is not a regular file, a
  process list it cannot use, a file or folder it could not read, parse or
  resolve, a release policy left unset, a pinned firewall digest without a
  listing. Where the place lies makes no incomplete result a lesser one,
  since a shell startup file can route around any rule that depends on it,
  and nothing accepts one: the owner fixes the cause. A source inside a
  function body in a startup file that the check cannot resolve is now `HIT
  incomplete env-source <file>` (it was the note `deferred-source`), and an
  `XDG_CONFIG_HOME` that the check cannot use is
  `HIT incomplete env-xdg <file>`. The text's last line is `ok`, or `FAILED n
  hit(s)` counting the findings; `--json` has `result` `ok` or `failed`.
- `ah-switch boot` stops decisions at boot for any finding of the no-AI check,
  and a switch, a rollback and a recovery fail on any finding. Every
  incomplete result is a finding (a profile that sources a file by a path the
  check cannot resolve, a file it cannot parse, a spent budget, a missing
  list), and nothing accepts one: the owner fixes the cause and runs the check
  again before the next boot (see the README's "After a package update,
  before a reboot"). An installed package that is not in a filled
  `packages.allow` is a note: the check exits 0, boot qualifies `current` and
  nothing is owed. Before, boot treated any hit as a failure, an unlisted
  package included, and stopped decisions.
- The authority host's package allowlist stays empty by rule. With an empty
  `packages.allow` the no-AI check prints `NOTE packages not enforced` and
  nothing else, also under `--require-policy` (which no longer makes it a
  `HIT policy packages.allow empty`) and without making the run incomplete,
  so `ah-release check` and a switch accept the empty list. A package named in
  `forbidden-packages.list` is still a hit. `ah-release baseline` takes
  `--packages` as optional and then keeps the source's own, empty,
  `share/packages.allow`; a `--packages` file with no entry is accepted too
  and writes an empty list.
- The console started with `--daemon` no longer decides approvals at the desk.
  Its approvals view shows each card and the card's status on the seat, offers
  no sign-off, approve or deny and draws no confirm code, and says "decide on
  the seat" with the card's reference and four-word tag in the list and on the
  card. It sends no `owner.decide` to the daemon, whatever the daemon says of
  the decider's place. The pair-a-phone view is unchanged.
- The owner journal's schema number is now 3, because a request's count may
  name the control principal its card belongs to. The daemon upgrades a journal
  of number 2 when it opens it, after checking it whole, and a daemon that reads
  only up to number 2 refuses the upgraded journal as one written by a newer
  schema instead of serving its cards to the scratch owner channel. A journal is
  not taken back to number 2.
- The owner channel refuses a request that names a control principal when it
  has no way to name the principal of a card whose count was lost (no
  `PrincipalOf`). Before, such a card fell back to the scratch owner channel
  after a restart. The error is `ErrNoPrincipalOf`, and requests of no principal
  are taken as before.
- Upgrading a seat host: the seat unit of a release built from 0.0.14 on takes
  its gate from `SEAT_GATE_ARGS`, no longer from `SEAT_GATE`. A `seat.env` that
  has only the old line leaves the new seat without a gate: it exits at once,
  and the switch fails its health check after it stopped the services. Before
  switching, add one line to `/etc/authority-host/seat/seat.env`, with the
  address and port of the old `SEAT_GATE` and the pin file the seat uses:
  `SEAT_GATE_ARGS="--gate ADDR:PORT --gate-pin-file PIN_FILE"`, for example
  `PIN_FILE` = `/etc/authority-host/seat/gate.pin`. Keep the old line for a
  rollback and any `SEAT_NOTIFY_ARGS` line. `DEPLOY.md` of the authority host
  has the step, "Upgrading a seat that has `SEAT_GATE`", and the README the
  section "Upgrading from `SEAT_GATE`".

### Fixed

- `ah-noaicheck` matches a glob as the invoking shell and systemd do: a name
  that begins with a dot is matched by a pattern that begins with an explicit
  dot (`. /etc/extra.d/.*.conf`, `EnvironmentFile=/etc/app.d/.*.env`) and by
  no other. Before, every dot-prefixed match was dropped, so a provider
  assignment in a dot file that such a glob reads was neither a finding nor an
  incomplete result.
- `ah-noaicheck` no longer takes a glob for fully read when the profile that
  sources it changes what the glob matches, or runs a command it does not read:
  `shopt -s dotglob`, `setopt globdots`, `extglob`, `extendedglob`,
  `nocaseglob` (or `shopt`, `setopt`, `unsetopt` or `set -o` with an
  expansion), an assignment to `GLOBIGNORE`, a glob qualifier or extended
  pattern right after the sourced path (`. ~/d/*(D)`), and `eval` with an
  argument are each `HIT incomplete env-syntax FILE`. Before, a provider
  assignment in a dot file such a profile read, or in what `eval` ran, was
  neither a finding nor an incomplete result.
- `ah-noaicheck` parses a file once for each syntax and each shell dialect that
  reaches it. A file that one scan reads as a shell profile and another as an
  environment file (a unit's EnvironmentFile= naming a user's profile, a
  profile folder's link to a file a unit names) is parsed in each syntax, so
  a key in it is found whichever scan reads it first. The invoking shell's
  dialect (fish, or the POSIX family) is carried from the startup entry
  through every file it sources and is part of the parse and of the files the
  scan has done: a fish config that links to or sources a file without the
  `.fish` suffix, which sets `SEAT_API_KEY` with `set -x`, is a finding, and
  a file only bash reaches is not read as fish.
- `ataniq-desk` no longer fails every view on a host whose cgroup exposes the
  CPU-limit files: the Go runtime's cgroup-aware `GOMAXPROCS` is turned off in
  the binary, so a renderer holds only its three pipes.
- The owner channel tells only the operator about a card whose request has no
  count in the owner journal yet, such as an approval decided at the door with
  no decision in the journal. Such a card belongs to no principal until it is
  counted, so the line no longer reaches the notices of the scratch owner
  channel.
- `ah-switch`'s unit environment check (step 1) now reads the drop-in folders
  systemd reads for a unit, not only `/etc/systemd/system/UNIT.d`: also
  `/run/systemd/system` and `/usr/lib/systemd/system` (and the other
  system unit folders), the prefix folders (`ataniq-.service.d`) and the
  type's `service.d`. Before, a variable set by a drop-in of one of them was
  refused as set by nothing. The check still does not read the manager's own
  environment (`DefaultEnvironment=`, `systemctl set-environment`); a
  refusal now says so and the README lists it among the limits.
- `ah-switch`'s unit environment check (step 1) now counts only the variables
  systemd expands in an `Exec*=` line: `$NAME` as a whole word and `${NAME}`
  anywhere, not `--opt=$NAME`, not a variable inside the word of a shell
  (`/bin/sh -c 'exec app $NAME'`), and nothing in a line whose executable has
  the `:` prefix. Before, such a line could refuse a switch for a variable
  that systemd leaves alone.
- `ah-switch`'s unit environment check (step 1) now reads quotes in an
  environment file as systemd does: a quote opens only at the start of a value
  or right after a closing quote. Before, a line such as `NOTE=owner's host`
  opened a quote that hid the lines below it, and the refusal said the file had
  no line for a variable that it had.
- `ah-switch`'s unit environment check (step 1) now follows symbolic links as
  systemd does: an absolute link in the path of an environment file or of a
  host drop-in starts again at the root of the switch, and a drop-in linked to
  `/dev/null` is masked (it sets nothing and hides a release drop-in of the
  same name). Before, the check refused such a host as unreadable
  (`unit-env-missing`) although its units start. A link that leaves the root
  of a `--root` test, or a loop of links, is still refused.
- `ah-switch`'s unit environment check (step 1) now treats an optional
  `EnvironmentFile=-` file as systemd does: whatever goes wrong with it (it is
  a folder, a relative path, a link that leaves the root, not readable) it sets
  nothing and the switch goes on, where it was refused as unreadable before. A
  glob in a folder of the path, not only in the last component
  (`/etc/app*/x.env`), is matched on the host instead of being reported as a
  missing file.
- `ah-switch`'s unit environment check (step 1) now keeps the
  `PassEnvironment=` names in a list of their own, as systemd does: an empty
  `Environment=` line of a drop-in no longer drops them, and an empty
  `PassEnvironment=` line drops them and nothing else. Before, a host whose
  drop-in reset `Environment=` was refused for a variable that
  `PassEnvironment=` still gave.
- `ah-switch` now reads, in step 1 and before anything is stopped, moved or
  imported, the variables the `ExecStart=` lines of a release's units refer to
  (`$NAME` and `${NAME}`) and the `Environment=` lines and `EnvironmentFile=`
  files that should set them, as they are on the host, and refuses a switch
  forward when one is set by none of them (`unit-env-missing`, naming the unit,
  the variable and the file), in a dry run as in a real switch and with
  `--root`. A variable set but empty is refused too, unless the unit declares
  it optional with a `# ah-switch-optional-env: NAME` comment (the seat's
  `SEAT_NOTIFY_ARGS`); an `EnvironmentFile=-` file may be missing. A rollback
  prints a warning instead. Before, such a host failed its health check after
  the services had been stopped, as when a seat unit that took `SEAT_GATE_ARGS`
  met a `seat.env` that still held only `SEAT_GATE`.
- `ataniq-desk` marks every descriptor it inherited above stderr
  close-on-exec when it starts as a broker, before it starts any renderer.
  A descriptor its starter left open without the flag (an sshd, a login
  manager or a CI runner can) was passed on to each renderer, which refused
  to start; the desk's tests failed on such a runner. The renderer still
  refuses any descriptor but its three pipes.

## [0.0.15] - 2026-11-28

### Added

- Added the conversation page contract shared by the desk and the seat:
  message IDs that are stable within one viewer's projection, backward and
  forward paging with opaque cursors, the end, gap, reset and withheld states,
  and the desk's `conversation.read` request and response values. No daemon
  serves it yet.
- The seat card shows the four-word binding tag beside the short digest, and
  the decide answer carries it as `binding_tag`. Decisions still compare the
  full digest.
- The seat's card list shows the four-word binding tag on each waiting row
  when the daemon's listing carries the binding digest, and "Open for binding
  tag." when it does not. The card page already shows it.

### Changed

- The leads view shows why a scratch action is unavailable beside its key,
  including separate reasons for writer and viewer tickets. Pressing that key
  shows the reason without sending a command or opening a prompt.
- The console's live attach client now drops input still waiting to be sent
  when it loses the writer role or its connection is replaced, instead of
  letting it reach a screen the user no longer sees. It counts the drop as
  `client-input-fenced` (also `InputFenced` in the live status) and says so in
  one notice. `Config.ReconnectAsViewer` makes the client reconnect as a viewer
  after such a loss, with `Config.ViewerTickets` for the viewer tickets; the
  default keeps the scratch `--attach` behaviour. Queued input given up with a
  connection is now counted as fenced, no longer as `client-input-dropped`,
  which counts only a full queue.
- The live console now shows "EPOCH CHANGED · select the lead again" with
  the old lead and epoch when the attach client stops because the lead's epoch
  changed, shows the role, state and reason while resyncing or waiting for a
  renewed ticket, and no longer gives a stopped session the focus.
- The console's leads view is now viewer-only unless it is started with
  `ataniq-console --daemon DIR --scratch-writer`. Without the flag the hint has
  no `[w]` and says "writer off: start with --scratch-writer", the `w` key
  sends nothing, and the console never asks the daemon for a writer ticket. With
  the flag, `w` is offered for scratch leads only, when the daemon lists the
  writer role in `ticket_roles` or, with no `ticket_roles`, the whole legacy
  scratch interface; a hello without `ticket_roles` no longer offers a writer by
  itself. A writer attach made from the view becomes a viewer for good when it
  loses the writer role, with viewer tickets from the daemon.
- A viewer attach from the leads view asks the daemon for a new viewer ticket
  each time it connects, so a viewer that the holder dropped connects again
  without the owner asking. It is pinned to the lead and epoch of the selected
  row and stops, asking the owner to select the lead again, when the epoch
  changed or the lead is gone. A busy holder or a refusal is shown in the
  status, and an unreachable daemon is waited out. The writer attach is
  unchanged.
- Correct the handoff design and owner runbook to describe fencing before
  commit, rollback at a new generation and recovery from quarantine. The
  runbook now explains which parts of a live cutover are still unbuilt.
- The console's leads view and its guide now describe when a lead's one message
  per epoch is spent: as soon as the daemon has recorded the message, before
  the request is written to the holder, and not when the request is written. A
  scratch lead gets it back in three cases only: the holder answered not
  delivered, the holder refused the request itself (not busy), or the request
  was never sent because the holder's socket could not be dialled or its write
  deadline could not be set.

### Fixed

- The console's live attach pin now treats epoch 0 and an empty lead as
  pinned values, completes the pin only after a Welcome passes the role
  check, and stops when a ticket source reports a stale selection on the
  scratch attach path too, instead of polling for tickets.
- A writer attach from the leads view is now pinned to the lead and epoch of
  the selected row, as a viewer attach is, and so is the viewer it becomes when
  it loses the writer role: if another epoch answers, it stops and asks the
  owner to select the lead again, instead of attaching to it. Quitting the
  console while that viewer fallback is asking the daemon for a ticket now
  cancels the request at once, instead of waiting for it to time out, so the
  lead is not left with an unused viewer ticket outstanding.
- Releasing the writer of a lead's holder now also voids a writer ticket that
  was issued but not yet used, so a ticket from before the release can no
  longer attach a writer after it.
- Scratch and canary leads record an inject before sending it. The inject-sent
  line, which now carries an effect id that no restart of the daemon repeats, is
  written before the request frame, and nothing is sent when it cannot be
  written: the inject is refused as unavailable and spends nothing. A daemon
  killed in between can no longer have a message delivered that its evidence
  does not know. A holder socket that cannot be dialled leaves an
  `inject-refused` line with the code `unsent`, which frees a scratch lead's
  message; the canary's message stays spent. The canary slice, scratch leads and
  runbook guides describe this order.
- Stopping a lead's unit now signals its control group by the identity the
  daemon recorded, not the unit by name. SIGKILL writes to the group's
  `cgroup.kill` through the group's open directory, SIGTERM goes to pidfds of
  the processes the group lists, and a group that was removed or replaced is
  never written to. A state without a recorded control group identity is
  refused, and `systemctl kill` is no longer run.
- Witness configuration files accept trailing ASCII whitespace, including a
  final newline. Configuration errors identify the field or reason without
  printing its value.

## [0.0.14] - 2026-11-27

### Added

- Added `make home-build` and the Linux `ataniq-home` command for the
  checkpoint home identity ceremony. Use `identity-init` to create the home ledger and TLS keys
  and `pins` to print the two public values for the witness operator.
  The read-only `check` verifies the home identity and the witness credentials.
- Added `ataniq-home observe` to append synthetic events for one disposable
  mirror and compare the replayed home head, a challenged witness receipt
  and an optional owner archive.
  Home retirement preserves the ledger and blocks further use of that
  installation. Offline status reports retirement and the last comparison.
- Added the home witness listener and its offline `serve --check` preflight.
  The home can prepare, resume and finalize enrollment with an owner-carried
  receipt. `ataniq-home status` verifies the binding and replays the local
  ledger without contacting the witness.
- `make canary-build` now builds the static hook helper at
  `build/canary/ataniq-hook`. The run kit lists it separately from the
  binaries that `canary-run.sh` uses and hashes.
- Console approval cards show a four-word tag of the card's binding digest.
  Waiting and recent cards show the tag in the list when the backend supplies
  the digest. For daemon listings, open the card to read its tag.
- A client API server can opt into `ataniq.client/2`. Its authenticated
  `hello` lists the operations available for each visible target. Managed
  requests require a verified client identity and a current target permission.
- The Codex holder pack includes an app-server stdio codec for the pinned
  0.172.0 schema. The codec requests a read-only thread with on-request
  approval and binds to the thread the server returns. Each message needs an
  idle thread and reserves its turn start until the server rejects the request
  or names a turn in its answer and reports that turn completed. Forgetting a
  timed-out start keeps the reservation for a late answer. If the outcome never
  arrives, further messages return `ErrTurn` until the session restarts.
  Closing the thread or reporting a system error prevents further messages on
  that thread. Steering checks the target turn.
  A turn-scoped permission reply grants only the selected subset
  and answers the original, unaltered request once. The codec returns an
  ID-matched decline for stale, invalid or excess permission requests, command
  and file approvals, user input, MCP elicitation and unsupported requests.
  Protocol sessions escape backslashes and non-printable characters in event
  text, including message deltas and error details, while preserving newlines
  and tabs.
- The console's leads view has words for the refusal `holder-version-skew`
  of a start, a ticket and a message: the holder and the daemon are other
  builds, so the owner runs the holder and the daemon from one checkout (a
  holder built again, or the daemon restarted with the matching build), and
  restarts a lead that is running. A refused start leaves the lead stopped, so
  starting it again alone is refused again. It also has words for a lead the
  daemon shows `degraded`, with the reason `holder-version-skew`, because its
  running holder is another build: the daemon leaves its unit running, and
  the owner stops the lead, then starts it again.
- Added a durable Linux checkpoint witness that journals receipts and settlement
  fences and lets the local owner recover an interrupted genesis publication.
- The internal desk link authenticates both ends with pinned TLS keys and gives
  each connection its enrolled device principal and role. Revoking a principal
  closes its live connections and removes its device pins.
- Split the enrollment library into home preparation, owner submission and home
  finalization. An interrupted ceremony can resume with the original request.
  The home can save an owner-only binding and verify it against the ledger.
- The daemon serves the host's side of the guided new-project interview over
  the seat gate: the capability `genesis` and its one operation,
  `seat.genesis`, with the verbs start, round, answer, change, summary, finish
  and discard. The questions are the host's own, from the versioned catalog,
  and the answers fill a typed project brief and nothing else: an answer is a
  message from the owner and never an approval. The threads are kept by a new
  store (`internal/genesis/thread`), one file each (mode 0600, written whole
  and synced) in `owner/genesis/` of the state folder, a folder the daemon
  makes with mode 0700 when the gate starts and refuses when it is a link, not
  the daemon user's or writable by group or others. A refused folder does not
  stop the daemon: it logs one line with a fixed reason word (such as
  `folder-link`) and starts the gate without `genesis`, so the phone offers no
  "New project" until the folder is fixed and the daemon restarted. At most two threads are open (a third start is `genesis-busy`), eight
  files are kept, a thread untouched for 14 days is discarded, text that looks
  like a key or a password is refused `genesis-secret-shaped` (a pasted key
  or an obvious assignment such as `password=...`; names, web addresses and
  paths pass, and a bare git commit id is refused), and a thread
  that is finished is frozen with the digest of its brief (an answer, a
  change or a discard of it is `genesis-done`). A file that is not as
  the daemon wrote it is not served and is logged once, in fixed text, and
  never repaired; no log line holds an answer. A restart serves the same
  threads. The gate's start line now lists every capability it serves in words,
  `genesis` last (for example `pair, read, login, decide, watch and genesis`).
  An answer to a round the thread has already taken (a double tap, a second
  tab) is `genesis-stale-round`, the thread's state and not a bad answer. The
  refusal bound counts only `genesis-bad-answer` and `bad-params` of the
  interview, and not `genesis-stale-round`, `genesis-busy`, `genesis-done`,
  `genesis-unknown-thread`, `genesis-secret-shaped` or `genesis-over-cap`, so
  that a few taps never shut the seat out of approvals.
- The tagged build's daemon command gains `ataniqd genesis list` and
  `ataniqd genesis handoff TAG` (`--state-dir DIR` as the other commands), for
  the desk: `list` prints one line per finished guided interview that holds a
  plan (tag, kind, plan digest, finish day), and `handoff` prints, for a
  software plan, comment lines and one command line,
  `qargi project new NAME --methodology gitflow`, with a name made by the host
  from the kind of project and the thread's tag. Ataniq never runs it: the
  owner runs it himself, Qargi prints its plan and token, and creating the
  project needs his own words. The command never carries a URL, a provider, a
  folder, gates, a deployment, a plan token, approval words or any of the
  owner's own text, and is held to a closed grammar. Other kinds are refused
  "A hand-off for this kind of project is not available yet." (exit 3). Both
  read the thread folder without writing anything, whether or not the daemon
  runs.
- The seat shows the project plan of the guided new-project interview on the
  phone. The summary links "See the draft plan" when every required answer is
  given and a plan template serves the kind of project, and otherwise says how
  many answers are filled in (or that there is no template for the kind yet);
  the finished page links "See the plan" and says that handing a plan to a
  project is a later step; it does not say the plan is kept, since the link
  shows what the desk has when it is followed. The plan page
  (`/projects/<id>/plan`) shows "Draft plan" or "Plan, revision N" with the
  title and the first six digits of the project's id, the plan's short digest,
  the fixed lines "A plan binds nothing: nothing has started, and nothing
  starts from this page." and, for a draft, "This is a draft; finishing the
  interview keeps it as revision 1.", the first demo, what waits for you (your
  review points and always "Publishing, releases, pushing code, credentials
  and raising any limit always wait for you, whatever the plan says."), the
  outside services, where the files live, the budget band (advisory), the
  estimate (an estimate, not a promise), the warnings, the milestones and their
  tasks in sections you open, your own notes quoted as your words, each with
  the question it answers above it ("A note" for a note of your own), and "What
  a charter would cover", a draft of words that allows nothing: its list holds
  the work areas, the outside services, where it would stop for you and the
  line "Always stopping for you before publishing, releases, pushing code,
  credentials and raising any limit.", and the monthly budget band follows it
  as a sentence of its own (advisory; nothing enforces it yet). The page has
  two links and no button, form or script, and nothing is signed or started from
  it. A plan that cannot be drawn yet, or a kind with no template, is a page of
  fixed words. The seat's link reads the plan in one call of the interview's
  room and keeps a draft 10 seconds and a kept plan 5 minutes; a change of an
  answer forgets the draft.
  The summary of a brief with answers missing says, above the finish button,
  that finishing now draws no plan and that a finished brief cannot be
  changed.
- The daemon serves the project plan of the guided new-project interview over
  the seat gate: `seat.genesis` gains the verb `plan` (the thread alone) and
  the result state `plan`, which carries the plan record member by member,
  its digest (`plan_digest`, which the wire holds the plan's bytes to) and
  `stored`. On a thread at its summary whose brief is complete, `plan` answers
  a preview, compiled on each read and kept nowhere; `finish` of such a
  thread compiles revision 1 and stores it in the thread's file, in the same
  write as the frozen brief, and `plan` of the finished thread answers that
  stored plan, the same after a restart. A stored plan is never compiled
  again: a later change of a template never alters it. A thread finished
  before this change is given its plan the first time one is asked of it,
  stored once; its file needs no migration. A brief that is not complete
  (the owner finished early) is refused `genesis-not-ready`, and a kind in
  the owner's own words, which no template serves, `genesis-no-template`;
  neither counts against the refusal bound. A result's progress says
  `plan_ready` when `plan` would answer a plan. The log says
  `genesis: a plan was drawn` and holds nothing of the plan.
- A finished project brief can be compiled into a project plan
  (`ataniq.project-plan/1`, `internal/genesis/plan`): milestones and tasks
  chosen from a versioned template of the brief's kind (software, publishing
  or media), with gates, a first demo, every external service named, an
  advisory budget band and an estimate band. The plan is a proposal that
  binds nothing; the owner's own words are kept in it for the owner's eyes
  only, choose nothing and are never given to an agent.
- The seat offers the guided new-project interview on the phone when the
  daemon's gate lists `genesis`: a "New project" button on the card list and
  the projects in progress, then pages of one to three multiple-choice
  questions of the desk's own catalog (each option with a one-line example,
  "Other" in your own words, a short note of about 200 letters (200 bytes), "You decide for me" and
  "Skip" where the question allows them), a summary grouped by what you chose,
  what was decided for you and the defaults, a "Change" on each row, "Looks
  right: finish" and "Discard this project". The pages are made on the server
  and each act is a plain form answered with a redirect; a refusal is a fixed
  line, and text that looks like a password or a key is refused and never
  shown back. Nothing starts and no agent is given the answers: they are kept
  by the daemon in `owner/genesis/` of its state folder and sent nowhere else.
  `seat.genesis` has a new verb, `list`, which answers the open projects, so a
  restarted seat finds them again. The seat keeps 12 of the gate's 60 calls a
  minute (in its 80-second window) for the interview, taken from the reads and
  the decisions (with the Leads pages' room below, the reads now have 12 and
  the decisions 8, 4 decisions). `ataniq-seat` needs nothing
  configured for it, and logs the capabilities each hello of the gate lists,
  with whether the phone offers "New project". Every response of the seat now
  carries `Referrer-Policy: same-origin` (it was `no-referrer`), under which a
  browser keeps the `Origin` header of a form's post to the seat and still
  sends no address to another site; a proxy in front must not set a policy of
  its own on the seat's site, or the project pages' forms are refused. When the seat refuses a call because its own room is spent, or the project pages' limit of one credential is reached, it writes a fixed-text line to its log naming which, at most one in 30 seconds for each, so that "The desk is busy" can be traced.
- The lead holder records its own build identity, read from the Go build
  information of the executable that actually runs (`/proc/<pid>/exe`, never
  the path it was started by): the main module and its version, the VCS
  revision and whether the checkout was modified, and as provenance the Go
  version and the build tags. It is the member `build` of `holder.json` and the
  field `build` of the `start` event of the holder's event log. A holder that
  cannot read it refuses to start, with exit status 2. The member is added,
  and nothing older refuses it: a daemon or `ataniq-scratch` of an earlier
  release never reads `holder.json`, and the canary run kit's
  `ataniq-canary fields` prints any member.
- The daemon (canary and scratch mode) and `ataniq-scratch` refuse a holder
  that is not their own build, with the named reason `holder-version-skew` and
  a message that names what was found and both builds: before a start, from
  the build of the holder binary, and before an attach ticket and (in the
  daemon) a message, from the build the running holder recorded in its
  `holder.json`; a `holder.json` of another epoch than the one to be attached
  is refused first, with `stale-epoch`, as it is not the record of the holder
  that would be asked, and so is, in the daemon, a role shown `starting` whose
  holder has not written its `holder.json` yet (the console's leads view words
  `stale-epoch` as "the epoch changed or the lead is not ready yet"). The same
  build is the same main module path, module version, VCS revision and
  modified flag (the message names both module paths when they differ); build
  tags and the Go version are not compared, and a build without a VCS revision
  is never the expected one. A holder that records no build, as every holder
  before this release, is refused as an older holder. Nothing changes on a
  refusal (a refused message is not spent), and stop and status are not
  checked, nor are the status questions of the daemon's ready observer, so a
  skewed lead can still be stopped. In scratch mode the code of the refused
  receipt of `lead.start`, `lead.ticket` and `lead.inject` is
  `holder-version-skew`. A holder that starts as another build than the one
  checked before the start (its executable replaced in between, which the
  start looks up again) records that build in the `holder.json` it writes
  from its own running executable. `ataniq-scratch start` reads that file,
  of the epoch and of the launch intent it gave the holder, before it reports
  the holder started, also when the holder did not answer its status in time,
  and refuses the start `holder-version-skew` when it records another build;
  a unit is never stopped by it: it is left running and the refusal names
  `systemctl --user stop` with the unit (a `--direct` holder, its own child,
  is ended as after any failed start). In the daemon's scratch mode the
  start is not refused: `lead.start` has already returned a `done` receipt with the state
  `starting` when the ready observer reads the file, after the holder answers
  its status or, when it does not, after each question. A lead whose file
  records another build is never shown `ready`: it is shown `degraded` with
  the reason `holder-version-skew`, whether this daemon launched it or
  adopted it, and a file that is missing or cannot be read changes nothing
  and is read again. A lead an earlier daemon showed `ready` is checked again
  before the new daemon serves: one whose `holder.json` records another build
  than the new daemon's is shown `degraded` the same way, never `ready`, and
  a `degraded` state that cannot be written ends the daemon's start at the
  reconcile step (exit 16), before anything is served. The
  daemon never stops a holder for its build: the unit is left running, its
  ticket and message are refused, and the owner stops the lead and starts it
  again; the next `lead.start` is refused `holder-version-skew` while the
  executable is the other build. The canary's holder is refused at its ticket
  and message.
- The canary-tagged sandbox command `ataniq-hook <row>` reports one bounded
  hook observation using the fields and digests declared for that row. It
  exits silently, including when the hook port is unavailable.
- Initialize each daemon state root with `ataniqd init --state-dir DIR` before
  running it. The registry records the instance authority and store incarnation.
  Use the same command on a stopped scratch root to migrate its existing journal.
- Under the canary tag, a daemon in scratch mode now takes its leads' written
  replies to the owner, read only. Each lead's chat is switched at the desk with
  `ataniqd chat list --config CONFIG` and `ataniqd chat set KEY off|read
  --config CONFIG`, and its quarantine emptied with `ataniqd chat purge KEY
  --config CONFIG` (the operations `chat.list`, `chat.set` and `chat.purge`,
  which the daemon lists after the six lead operations, so the console's check
  of lead control is unchanged, and which the seat gate does not serve); every
  lead is off whenever the daemon starts, a switch takes effect at once, and
  sending is not built (`send` is refused `chat-send-not-built`). A turn-on
  needs one of the four names of the lead's quarantine free, and is refused
  `chat-quarantine-full` (exit 31, with one fixed line) otherwise; the purge
  runs only while the lead is proven stopped (`chat-lead-not-stopped`, exit
  30, otherwise) and removes what it can in bounded steps, each of which
  removes something, wide and deep folders over repeated runs, never
  following a link or leaving the quarantine. While a lead's chat is on,
  one scanner of its own takes its replies every 2 seconds, stops with the
  switch, the daemon or a store that fails, and logs counts only. Every
  `lead.define` and `lead.start` writes the reply instructions into the lead's
  empty instruction file while the lead is proven stopped, by an exchange that
  puts back an owner's version saved meanwhile, never over the owner's own
  text, and deletes no owner's version: one an upgrade displaced or a crash
  left is kept beside the file as `instructions.md.displaced-N`, which the
  daemon reports in its log and never deletes; neither touches the reply folder
  (`/home/lead/.ataniq-replies`), which
  each turn-on of the chat makes afresh. The instructions say that Cards are
  the only path of an approval and a chat message grants no authority, that
  the daemon makes a fresh folder at each turn-on, and that a full folder or
  an odd entry stops chat until the owner turns it on again. When the
  instruction file cannot be installed safely, the define or start is refused
  `chat-folder`, which the console words as such. A new
  read-only chat port, `leaddaemon.LeadChat`, answers the seat's `seat.chat`
  from the same chats (off leads as bare rows and `chat-off`, a stopped chat or
  a failed store as `chat-busy`, at most 40 calls a minute, and `chat-busy`
  until the daemon binds it). See `docs/scratch-leads.md`, "Lead replies".
- Under the canary tag, the stand-in agent now writes one short reply to the
  lead's reply folder (`~/.ataniq-replies`) after each commit it makes
  (`Stand-in: handled <7-character commit id>.`, written to a dot-name and
  renamed to `<seq>-standin.txt`, below one held descriptor of the folder it
  listed), so the outbox can be proved with no AI. It writes nothing when the
  folder is missing, is a link, cannot be written or holds more than 64 names,
  or when three of its own replies are waiting, and never makes or changes the
  folder. See `docs/scratch-leads.md`, "Lead replies".
- Under the canary tag, `internal/leadchat` holds the daemon's side of a
  scratch lead's written replies to the owner, read only and not wired into
  the daemon or the seat yet: a reader of the lead's outbox
  (`/home/lead/.ataniq-replies`, one plain-text file per reply, closed and
  renamed from a dot-name to `NAME.txt`), reached by descriptor from the state
  root with `openat2` and no fallback, without following a link or crossing a
  mount point, that moves each reply it takes into a claim folder of the
  daemon's by one rename that replaces nothing and reads only that claim,
  takes only a settled regular file of the daemon's user with one link,
  readable by its owner, no write bit for group or other and at most 2000
  bytes, drops a claim it cannot read whole within three tries or 30 seconds,
  never claims or removes drafts and other names, stops the lead's chat with
  one line when the outbox holds more than 32 entries, holds a folder, a link
  or a special file, or is replaced, removed or no longer private, and takes
  at most 6 a minute and 60 an hour; and a chat store per lead
  (`<state root>/chat/<layout role>.jsonl`, strict synced JSON lines, at most
  8 MiB, locked and checked by handle, that replays after every compaction)
  that stores each claim at most once in a conversation, drops text that is
  not plain or too long, withholds text shaped like a key, a token or a full
  commit id (any bare word of 40 or 64 hexadecimal digits), keeps 500 entries or
  14 days, and has a per-lead switch `off` or
  `read` that, when turned on, makes a fresh outbox (mode 0700) in a private
  staging folder (`<state root>/leads/<layout role>/staging`), holds it open
  and proves with a probe there that the file system can claim, sets the
  earlier outbox aside unread, an empty one included, in the lead's quarantine
  (`<state root>/leads/<layout role>/quarantine`, at most four, which the
  owner purges), and publishes the held folder at the outbox's name by a
  rename that replaces nothing, refusing the turn-on when the name was taken
  or replaced meanwhile; it deletes the stored replies when turned off, and
  is off again after every restart. See `docs/scratch-leads.md`, "Lead
  replies".
- The live attach pane keeps up to 64 rows that scroll off the main screen
  on this client. In the narrow layout, Page Up and Page Down move through
  those rows. A page stays fixed while more output arrives. Restoring a
  holder snapshot starts a fresh window of recent output.
- Added an internal decoder library for Qargi schema-1 marshal status, check,
  handoff and refusal evidence. It checks evidence per feature and distinguishes
  a held feature from an unreachable remote.
- A guide to the outward keys (`docs/outward-keys.md`): the deploy, push and
  signing keys live in the owner's laptop agent with a confirmation for each
  use, forwarded to the development host only for a deploy, push or release
  session, on a connection of its own (no shared connection, whose forwarded
  agent may be another), and torn down when the step is done (`ssh-add -D`
  on the outward agent, then close the login); a confirmation is accepted
  only right after the owner started the step that causes it, and any other
  prompt is refused as an incident; destination constraints (`ssh-add -h`)
  need OpenSSH 8.9 at both ends of every hop, a FIDO2 key 8.2 on the laptop
  and the authority host as well; the repository fetches through a
  read-only route and pushes with the laptop's key; commits and tags are
  signed with a public-key literal (`gpg.format ssh`), so the private part
  stays in the agent; a cutover replaces every exposed key with a new,
  distinct keypair made on the laptop, and withdraws the old ones from all
  three key stores, the git host, the authority host's `authorized_keys` and
  the release signers file `ah-switch` verifies against, checking there that
  the old signing key is rejected and the new one accepted; for git, the old
  signing key is revoked (`gpg.ssh.revocationFile`) and history is verified
  by object ids recorded beforehand, since `valid-before` is judged by the
  signing time the object itself records; branch and tag protection is the
  owner's setting on the git host.
- The owner can correct an enrolled home with `ataniqd project-home --replace`
  before any lead is defined. A conflict prints the recorded authority.
- Daemon startup and scratch-seat `run --check` list each project missing a
  home and the leads it blocks. Missing homes allow the daemon to start.
- Enroll each project's home with `ataniqd project-home` after initializing
  the daemon state root. Lead define, launch and coordinator admission now refuse
  an unset or foreign home with a distinct code. The registry journals the
  qualified assignment and checks its generation and revision.
- `make scratch-seat-build` builds the daemon with both build tags,
  `ataniq_ownerchannel` and `ataniq_canary`, into the ignored folder
  `build/scratch-seat/`, for the owner's own trial of real scratch leads with
  the seat gate. It runs doctor first and starts nothing, and it is the one
  target that builds with both tags: `make ownerchannel-build` stays the one
  with the owner channel's tag alone and `make canary-build` the one with the
  canary tag alone. No release, no CI job and no other target uses it, and the
  guard tests hold its recipe to exactly the mkdir of its folder and one build
  of `./cmd/ataniqd`, with `doctor` its sole prerequisite.
- The daemon of `make scratch-seat-build` (both build tags) now gives the seat
  gate the scratch leads' replies: `build/scratch-seat/ataniqd run --scratch
  CONFIG --owner-channel --seat-gate IP:PORT` serves the capability `chat`, read
  only, from `leaddaemon.LeadChat`, and the gate's start line is followed by
  `seat gate: chat: replies the scratch leads wrote to their outboxes; read
  only`. The phone's Leads pages show what each lead wrote to its reply folder
  once the desk turned its chat on with `ataniqd chat set KEY read --config
  CONFIG`; every lead is off whenever the daemon starts, and a lead turned off
  is refused `chat-off` at once. `--trial` is refused with `--scratch` and
  with `--canary` (exit status 2, from the flags before any config is read),
  so a daemon with leads never serves the phone trial's samples; the trial
  alone and the owner channel without `--scratch` are unchanged. The owner
  prepares the scratch roots, the non-trial `owner/scratch.json` of the state
  root, the gate's key and pinned seat key and the seat origin. See
  `docs/scratch-leads.md`, "Running real leads with the seat".
- The owner's runbook for an attended proof of real lead replies on the phone,
  `docs/scratch-seat-proof.md`, linked from the scratch leads guide: one
  sitting with the daemon of both tags on the phone trial's state folder, so
  that the trial's gate key, seat pins and paired phones are reused, first
  with the stand-in lead and then, only once the drop rule (a separate
  change, installed by the owner at the start of sitting 1) is in place and
  the network check passes again, one real Claude lead, in three terminals
  (daemon, console, desk), with every step that starts or stops a process or
  defines a lead marked OWNER ONLY. Nothing of the trial is renamed, moved,
  masked or swapped: the daemon of both tags takes `run --scratch CONFIG
  --owner-channel --owner-settings DIR`, reads the owner channel's settings
  from `DIR/scratch.json` and never from `owner/scratch.json` of the state
  root (the folder sits beside the state and runtime roots, not inside
  them), and the owner stops the trial and starts it again with his own
  commands while the state folder's lock keeps the two daemons apart. The
  daemon refuses to start (exit 10), naming every rule that fails, a folder
  that is not private or that is, lies in or holds the trial's settings
  folder `owner/`, the state or runtime root, a path a lead's sandbox
  reaches (each lead's folder, mirror, mailbox, published and holder
  runtime folders, the agent install, the probe, the host paths every
  sandbox binds), the gate's folder, the key list or the journal, decided on
  the resolved path and on the folders' identities (so a bind mount of a
  guarded folder itself given as the folder is caught; the checks guard
  against mistakes, not attackers, and a mount layout the owner or root
  makes, such as a bind of a folder within a guarded one, nested mounts, a
  mount made later or another namespace, is outside them; a lead cannot
  make a mount on the host), and a settings file that
  is a link, not private, has a second name, is the key list, the journal,
  a gate file or the trial's settings, or holds a trial's settings, or
  settings whose drop folder, mirror, work folder or sandbox template the
  folder is, lies in or holds; the
  folder is opened by its handle with no link followed and the file opened
  beneath it, so a link planted after the check changes nothing, and the
  settings are decoded from the bytes read from the descriptor that was
  checked, never from a second open by name.
  `--check` with the same flags prints every check the daemon makes before
  its locks (also the root marker, the gate's key and pins and the daemon's
  socket path) and one the start does not make, the socket paths of the
  leads' holders, pass or FAIL with the reason, and what it would read,
  then exits 0 or 10 (a refusal says the sitting failed preflight and names
  the start that would fail: the daemon's, or for a holder's socket path
  alone the later start of that lead's holder), binding, locking, making and
  starting nothing. `qualification/scratch-seat/prepare.sh`
  writes the scratch config and the settings folder (modes 0600 and 0700)
  and the files they name in a folder of the proof's own, with leads fresh
  for each sitting (`standin-N`, `live-N`): `--dry` prints from the values
  alone, `--self-test` computes only (an exported `CDPATH` is cleared
  before the script finds its own folder), `--write` checks the state folder, the
  tools and the root first (physical paths, an existing parent that is not
  and lies not in the state folder, its `owner/`, the checkout or a
  temporary folder, by path and by identity, and a root that is not there
  yet), makes the root and every folder below it with `mkdir` of a new name
  and writes only into folders it has just made (a root that is there is
  refused, an earlier run's included), runs git in a
  cleared environment, never writes in the trial's state folder, never
  deletes and starts nothing, and `--status`
  refuses a `--state` that is not the config's `state_root` (the same device
  and inode), passes `--expect-state` with it to each of the daemon's
  checks, which refuses (exit 10) before reading a file of the trial when
  it is not the state root it decoded from the config in that invocation,
  and runs the daemon's `--check` (the printed steps that run
  `--status` carry the selected `--daemon`); with `--record` (before the
  sitting) it then takes the baseline, the digests of the trial's gate key,
  certificate, pins and settings and the daemon's prefix of the key list
  and digest of its head, both of one snapshot (prepare opens neither file
  of the key list), and writes them, whole, into `evidence/step-g` (synced
  to disk, published by a rename that replaces nothing, not even an empty
  folder made meanwhile, and the evidence folder synced before it says
  `recorded`; a refusal of the key check writes nothing, and the step is
  taken again);
  with `--compare` it then refuses a record of
  the digests taken before the sitting that does not name each of the six
  files once (the names compared as text, checked as bytes so that a NUL
  is refused rather than dropped, read once and compared from that one
  reading, before any listed file is opened), compares the trial's gate key, certificate, pins and settings
  with it (any exit status of `sha256sum -c` but 0 is CHANGED), and has the daemon judge the key list. For that the daemon of
  both tags takes `run --scratch CONFIG --owner-channel --check
  --keys-prefix`, which checks the key list and its head with the journal's
  own checks read only, on the files themselves (the ownership, mode and
  link-count checks of the journal's opener and its replay, with an exact
  head; nothing is created, repaired or written, anywhere; a pass is a
  snapshot of the files' identity, metadata, content and head agreement,
  and whether the list can be opened for writing and locked is checked
  only at the daemon's start), and prints the
  list's length and SHA-256 and the SHA-256 of its head, from the bytes it
  checked, and `--check --keys-since
  LEN:SHA256`, which checks them again, checks that the prefix is the
  list's beginning and names the type of each record appended since:
  counter records alone (a phone login) hold, and any other record, a
  changed old byte, a head that does not count the list or any damage is
  CHANGED. It takes an IPv4 gate only. It also writes
  the owner's network check `netcheck.sh` (its connect test in the network
  shape of a scratch lead's sandbox: the plan's pasta arguments and the
  profile's bubblewrap flag set for the lead's identity, which a test
  holds; it probes the gate's numeric address with curl, no configuration
  file and no proxy, from this host, from the lead's network in this shell
  and in a throwaway user unit with the lead unit's fixed properties,
  classifies each probe as connected, refused, or filtered or timed out,
  passes the lead's network only on a timeout the probe itself reports
  after the sandbox showed the route it takes to the gate's address and
  the source address the kernel selects for it, both from the kernel's own
  lookup, `ip -4 route get` (a unicast route: not local, a loopback gate
  included, not a reject, unreachable or blackhole route, not on lo; a
  lookup that fails or cannot be made is indeterminate; without them the
  probe did not run), takes curl's "could not connect" (status 7,
  no time to connect), a probe that did not run and a wrapper that ended
  with a status other than 0 for findings, and the runbook
  records its exit status). The runbook's last steps compare the trial's
  files byte for byte with the record and start the trial again. A test in
  `cmd/ataniqd` takes a trial-shaped state folder to the scratch daemon and
  back on the files `--write` makes and shows the gate's key, the pins, the
  paired keys and the trial's settings the same bytes after it; another
  holds the script's gate check to the daemon's.
- The scratch security-key verifier checks console decision signatures against
  the enrolled key, TLS connection and displayed card. Hardware qualification
  and decision dispatch are pending.
- A scratch daemon's gate (`ataniqd run --scratch CONFIG --owner-channel
  --seat-gate ADDR`, both tags) lists `wait-chat` too: its chat cursor covers
  the leads whose chat the desk set to `read` and that a scan has not stopped
  (each lead's switch generation and head), sampled together as one state of
  the desk, and moves when such a lead gets a new entry (a reply, or the line
  that says replies were dropped) or a lead's chat is turned on or off; a
  lead whose chat is off moves nothing, and a reply that arrives while it is
  off leaves no gap in its sequence numbers. Its start line ends
  `... genesis, chat and wait-chat`.
- The seat's log now has a line of counts, at most every 10 minutes and only
  after a period in which the seat refused a call for want of room: `ataniq-seat:
  calls of the link in the last N minutes, taken/refused by kind: public T/R,
  read T/R, decide T/R, genesis T/R, wait T/R`. It holds numbers and fixed
  words only. The rooms are unchanged. A measurement of them is recorded in the
  seat gate design: three card lists reloading every 20 seconds and a lead's
  conversation refreshed once in 10 seconds left 42 of 90 card list reloads busy.
- The seat's card list reads its hints over a stream (`POST /api/watch/stream`,
  server-sent events read with a same-origin fetch), with its long poll as
  the fallback. Both wake as soon as the seat hears of a change; the stream
  holds none of the session's three held polls and names the kind of each
  hint. It says only that the cards moved, with the version the poll
  answers; the list reloads by the same rule as before (at most once every
  20 seconds, never over typed text, and only while it is shown: a hidden
  list reloads once for a change it missed when it is shown again). It asks
  the gate nothing, does not keep the session alive, ends with the session,
  a logout or the seat's shutdown, and lasts 25 seconds at most from its
  request, its opening included, before the list opens another. At most 3
  streams are open for one passkey (a fourth list falls back to the poll),
  12 are opened a minute, 32 are open in all, and 3 openings of one passkey
  (8 in all) are in progress, bounded before the body is read. Each stream
  the shown list opens holds the notices back for 30 seconds and counts the
  cards it shows as seen, as a poll does; nothing the seat writes on it
  counts, so a card the list has not shown yet still brings its notice. Any
  refusal or failure of the stream (its first heartbeat not within 8
  seconds, a hint it cannot read, a stream cut inside an event), or a
  browser that cannot read one, falls back to the long poll, which the Card
  page keeps. A proxy in front must pass the stream on unbuffered and
  uncompressed; not yet qualified on the deployed path or on a phone.
- The phone trial now shows a Leads directory and read-only sample conversations
  after login. Open a shared lead to read, page through its history or refresh.
  The Leads pages carry their own STAND-IN banner: "These leads and
  conversations are samples held by the phone trial. No real lead is read, and
  nothing here is an approval." Every sample line, the system lines too (such as
  "Sample: lead restarted, epoch 3"), begins "Sample:". The Leads pages' calls
  are reads of the desk, counted in a room of their own at the gate, apart
  from the card lists' reads (see the entry on the Leads pages' room).
- The seat gate has a read-only view of the leads' conversations, served in
  the phone trial only from STAND-IN samples: the gate operation `seat.chat`
  under the capability `chat`, with the verbs `leads` (up to 8 leads, each
  with its chat switch `off`, `read` or `send`, a state word, an epoch and a
  head; an off lead's row carries nothing but its name and switch) and `read`
  (one page of a lead's retained conversation after a sequence number, at
  most 16 entries, paged by encoded bytes within 16 KiB, with `more` and
  `reset`). No verb sends. An entry's text is up to 2000 bytes of plain text
  (line feeds allowed; other controls and bidirectional and format controls
  refused), a lead's text is untrusted and shown to the owner only, and a
  shortened entry is marked `cut`. The refusals `chat-off`,
  `chat-unknown-lead` and `chat-busy` are not counted by the refusal bound.
  `ataniqd run --owner-channel --trial --seat-gate ADDR` gives its gate the
  STAND-IN (`internal/chat/standin`: three sample leads and conversations
  held in memory, every result marked `stand_in`), and its start line ends
  `... genesis and chat` followed by a line that says the chat is the
  STAND-IN's; every other gate lists no `chat`. No lead, conversation file or
  other port of the daemon is read or reached. The seat's lead pages are not
  built yet.
- Repeat `ataniq-seat --gate-entry NAME,HOST:PORT,PIN_FILE` with one
  `--identity DIR` to see cards, projects and leads from several gates at
  one seat. Log in to each instance separately. Rows name their instance
  and retain its pinned identity when opened. An offline gate shows the
  session's last directory rows marked stale while other gates remain usable.
- The seat's Leads pages follow the chat hint over the card list's stream
  (`POST /api/watch/stream`, opened with `{"leads":"<cursor>"}`), which
  carries one kind of event, `chat-changed`, with the cursor alone: never a
  lead, a count or a text, and nothing of a lead whose chat is off. A
  conversation open at its newest message shows new replies by itself, read
  again through its ordinary page at most once every 40 seconds (2 calls of
  the Leads pages' 5 in 80 seconds: one following conversation fits, and a
  refresh by hand or a second following tab beside it can meet the busy
  page) and only while shown, never over typed text, an open dialog or a
  link or other control that has the focus; scrolled away, holding the
  focus or on older messages it shows "New replies." with a link **Show
  newest**, which loads the page that holds the newest message, and the
  Leads page shows "Leads changed." with **Refresh**. A read set off by
  another lead's reply, with nothing new for this lead, shows the
  conversation's newest messages again, as its own address does, and keeps
  following, rather than an empty page. Nothing takes the
  focus, and the status line is the page's one live region. The stream asks
  the gate nothing, shares the card list's limits (3 streams of one
  passkey, card lists and Leads pages together, 32 in all), takes no
  notices' foreground lease and counts no card as seen. With no live hint
  (a gate without `wait-chat`, a lost link), in a browser that cannot read
  the stream, or on any failure the page says "Not live", moves no more and
  keeps its Refresh link; there is no poll of the chat. In the phone trial
  the samples never change, so the pages never move. Not yet qualified on
  the deployed path or on a phone.
- The seat's link asks for the chat hint: its hello lists `wait-chat`, and its
  one watcher sends the extended `seat.wait` to a gate that lists `wait-chat`
  and `chat` (the plain one to any other, and to one that refuses the
  extended params), with no call or room beyond the waits'. Each wait is
  bound to one connection: it is not sent when the connection changed after
  it was made, and never carries another connection's cursor. The hint (the
  cursor and the connection it came on) is dropped on a lost link, also
  while the watcher pauses, a new connection, a gate that no longer lists it,
  an answer without a cursor and any failed wait, and is never read as live
  for a connection that is not the current one. The seat's pages do not use
  it yet.
- The seat's pages behind the login have a main navigation: a short row of
  plain links at the top of every card and project page, "Cards" and, when
  the desk runs new projects, "Projects", with the current part marked in
  bold with a bar and announced as the current page, and a "Skip to content"
  link that the first Tab reaches. The status, pairing, login and error pages
  have none, the row adds no Log out, and the plan page still has links only.
  In a browser window at least about 960 pixels wide (60rem) the row becomes
  a column on the left that stays in place while the page scrolls, beside a
  column of comfortable width (wider for the card list and the project
  list); narrower windows keep the phone layout.
- The seat gate's live wait can carry a chat hint, opt-in on both sides: a gate
  that serves `watch` and `chat` and whose chat port gives a cursor lists the
  new capability `wait-chat`, last, and then also takes `seat.wait` params
  with `chat` (the cursor the seat last saw, 0 for none) and answers with
  `chat`, the cursor now, an integer up to 2^53-1 and never any text. The
  cursor is a keyed digest (HMAC-SHA-256 under a random key the daemon makes
  for each binding of its source and never sends) over the leads whose chat
  the desk switched on (their key, switch generation and head) and nothing
  else: a lead whose chat is off moves no cursor and changes no answer or its
  timing, and a cursor says nothing a seat can recognise across a restart.
  Cursor equality is only a change hint and never authorizes a read. A chat
  change answers a held wait no sooner than 18 seconds after it began, a Card
  change at once, and a cursor source that fails gives the plain Card result
  with no `chat`. The extended wait never recovers an uncertain journal: it
  answers `unavailable` and leaves the recovery to the daemon's tick. A seat
  or gate that does not know the extension sends and receives exactly the old
  shapes; the plain form now refuses a `chat` member. The phone trial's gate
  lists it (its start line ends `... genesis, chat and wait-chat`); its
  STAND-IN cursor never moves within a run.
- The federation guide lists the state root's identity files, journal,
  migration backup and daemon lock, with their contents and recovery roles.
- Add `ataniq-witness enroll-submit` so the local owner can compare the
  Prepared digest with the home device, submit enrollment over the witness
  owner socket and archive the signed receipt and witness status.
- Added witness owner commands to archive a freshly challenged slot head,
  release a fenced writer's session, and retire the slot with a disposition.
- Ship `ataniq-witness` as an optional authority-host release component. It
  polls one pinned home, records durable checkpoints and serves signed status
  and storage acknowledgement over a private owner socket. The release switch
  checks its health and stops it on rollback. The operator guide covers pin
  exchange, recovery, backup limits and re-enrollment.

### Changed

- Instance authority fingerprints now include the domain and version of the
  Ed25519 authority in their SHA-256 input.
- The outward keys guide documents authority-host release signing with a
  passphrase-protected Ed25519 key held on the owner's laptop, including
  per-use confirmation and a 30-minute agent lifetime.
- The daemon console opens the lead directory whenever the daemon offers
  `lead.list`. The client checks each command against the current connection's
  offer and keeps the original command ID if a reconnect prevents a retry.
- Every existing daemon state root needs `ataniqd init` once. Back it up with
  the daemon stopped. Older builds cannot open the journal after init. The
  daemon refuses hard-linked journals and journals replaced while opening.
  Scratch preflight now reports identity refusals with the daemon's exit code.
- Scratch lead instructions now direct executors to return results and patches
  to the home lead and name the daemon's `project-home-foreign` refusal.
- Managed leads now carry an instance-qualified Qargi lead name. Coordinator
  labels use the same parent name. The sandbox profile digest changes, so
  existing profile digest pins must be recomputed. Running leads keep their
  old `QARGI_LEAD` until their next start.
- At 80x24 and phone SSH sizes such as 60x20, `ataniq-console --attach`
  shows the live terminal below the role, connection state and `q` detach
  hint. A writer requests the viewport size. A viewer sees the top left
  of the holder's screen.
- Claiming a project locally after an executor-only designation warns and
  requires `ataniqd project-home --confirm-self`.
- Existing daemon state roots need a project home set once per project. With
  the daemon stopped, run `ataniqd init --state-dir DIR`, then
  `ataniqd project-home --state-dir DIR --home self PROJECT` on its home
  instance. Use that instance's authority ID on each executor.
- The lead registry reads a journal written by another build of the daemon
  when that build added record members and nothing else: replay ignores a
  record member it does not know instead of refusing the whole journal as
  corrupt, and a launch intent's profile digest is taken from the requested
  profile as its define record stores it, so recorded launch digests stay
  valid when a later build adds a member. A value it does not know in a member
  it knows (a provider, a desired or shown state, an outcome) is still damage,
  as are an unknown record kind and another format version: the journal does
  not open and the daemon exits 14. A role whose stored profile has a member
  this build does not know, or names a pack, or whose define record repeats
  a member anywhere, its envelope's `payload` and the line's final `hash`
  included (exactly or as a case
  alias encoding/json matches to the same field, which no build writes),
  replays but is not launched
  (`ErrLaunchProfile`) until it is defined again: in scratch mode its start is
  refused with the code `profile-not-launchable`, and the console's leads view
  says to define the lead again. A fixture journal written by an earlier build
  is read back byte for byte by the tests.
- Init reports journal creation, migration with a record count, or an existing
  binding. Migration keeps the exact v1 bytes in `registry/registry.jsonl.v1`.
  Older builds cannot open the migrated journal.
- The seat's Leads pages now have a room of their own at the gate, 5 calls in
  80 seconds (opening Leads, selecting a lead and refreshing it once), 2 taken
  from the reads, which keep 12 for the card lists, 2 from the decisions (now
  8: 4 decisions in 80 seconds) and 1 from the watcher's waits (now 5: an idle
  seat's 4 and one for a reconnect, which was measured to meet no `wait-full`
  and no wait for room); pairing and login keep 12 (6 logins), which pairing a
  phone and then logging in on it needs, and the total stays 60 requests a
  minute. A Leads page past its room says "The desk is busy. Try again in a
  minute." and never takes a card list's read: measured with three card lists
  reloading every 20 seconds and a conversation refreshed once in 10 seconds,
  no list reload is busy (42 of 90 were while the Leads pages shared the
  reads), and the owner's visit of the Leads pages once in 80 seconds never
  is. The seat's log names the Leads pages' calls kind `chat`, and its line of
  counts gains `chat T/R` after `read T/R`.
- The seat's Leads pages now show a read-only cockpit with lead context, a
  paged conversation, a link to Cards and a timeline. On a phone the page opens
  on the lead's name and the conversation, then the other panes. The Leads page
  says "Chat is off for this lead. Turn it on at the desk." under an off lead.
  The trial labels its sample project, gate and events STAND-IN.
- The authority-host seat unit reads one or more named gates from
  `SEAT_GATE_ARGS` in `seat.env`. Replace the old `SEAT_GATE` address with
  one `--gate-entry NAME,ADDR:PORT,PIN_FILE` per gate. Seat notices are off
  with named entries, including a single entry.
- `ataniqd init --restored` preserves the authority of a restored key and
  creates a fresh `store.incarnation`. The old journal belongs to the previous
  incarnation and is refused.
- `make test-canary` and both runs of `make test-ownerchannel` no longer run
  the repository checks in `./tests/`, which build the same under every tag
  set; they run once per suite, untagged, in `make test`, and a tagged run with
  no tagged package runs `./tests/` alone, so that `go test` is never given an
  empty package list. A new check, `TestCanaryTagTestsClosure`, lists the
  `./tests/` test closure under each of the four tag sets and fails when a
  file of it, a Go file or another source (assembly, C and the like), has a
  build constraint that names `ataniq_canary` or `ataniq_ownerchannel`, or
  when a tag set selects other sources or other cgo flags (compiler and linker
  flags and `pkg-config` packages, in order, package by package) than the
  untagged build, so that running `./tests/` under a tag again is a deliberate
  change. It reads only the headers of the sources the go command reads on
  the host, each once. The targeted checks of both tags are now run once,
  without `-tags`.
- Witness identifiers require printable ASCII. Initialization and offline
  publication each print one success line after closing the store.
- The witness unit documents owner-local provisioning. The host no-AI
  check reports a missing egress drop-in even when local health passes.
- Witness release lists document the inherited seat and notifier commands
  and check their order when the overlays change.

### Fixed

- Recover an interrupted first stage write at the confirmed enrollment head.
  The home clears the unsent stage after claiming a fresh witness session.
  Both home preflight commands check retirement and the installation directory.
  The witness certificate can be one raw DER certificate or a single PEM
  CERTIFICATE block.
  Inhibited enrollment and observation now direct the owner to switch status.
- Home observation reports the original interrupted advance and its owner
  action so the owner can reconcile the session before retrying. A restart can
  reclaim the session after an intent was staged before its ledger append.
  Status marks stale comparisons and shows the latest restore or retirement
  refusal. Observe prints start and launch counts only with a comparison verdict.
  Identity initialization syncs the seed, TLS files and their directory
  entries before it reports success.
- Attach retries back off when the holder repeatedly grants the wrong role.
  Each mismatch still releases the granted place immediately.
- A console that redeems a ticket for the wrong role now detaches immediately,
  freeing the holder's place and reporting the roles it requested and received.
  The attach client also supports renewing viewer tickets in memory after a
  lost connection or a resync.
- When a service departure cannot be confirmed, `ah-switch` reports the unit
  and its observed state. For a failed service it gives the owner the
  `systemctl reset-failed` command to run before retrying.
- Authority host switches record the owning service of each shipped service
  drop-in. A release that configures a host service through a drop-in must
  leave that service inactive or absent before the next release reloads.
- Authority host switches and rollbacks keep decisions inhibited when a legacy
  deployment lacks its service inventory. After stopping the services, the owner
  can record the inventory from the original import with
  `ah-switch recover --services-stopped` and retry the departure.
- Forward switches stop and check every departing service before reloading
  the target, including on retry. Notifier and witness overlays now stop the
  notifier. Add its stop to the host list when upgrading an existing host.
- Authority-host release validation, the standalone no-AI check and switch
  import now refuse user services and their drop-ins under `etc/systemd/user/`
  with `user-service`. The switch checks departing services through the system
  manager.
- Authority-host rollback and recovery verify departing services with systemd
  before reloading the target and keep decisions inhibited on failure. Witness
  releases validate the host’s canonical witness stop before activation.
- An explicit authority-host rollback stops services from both the host and
  departing release stop lists before reloading the target. A failed stop keeps
  decisions inhibited and the rollback available for retry.
- Both authority-host release checks report `unit-syntax` for systemd units
  and drop-ins that begin with a UTF-8 byte-order mark.
- The authority-host release and host checks report `unit-syntax` for
  non-ASCII whitespace and invisible format characters in systemd units and
  drop-ins, so those characters cannot hide a service from release validation.
- A `project-assignment-busy` reply from the daemon now gives the canary
  command the same refusal exit status (30) as other assignment refusals.
- Scratch-seat `--status --record` gives the same refusal across GNU `mv`
  versions when another folder takes the baseline name. It keeps that folder
  intact and reports where the staged baseline was left.
- The client API counter snapshot now counts requests answered `forbidden`,
  including refusals during parsing, dispatch, and the delivery recheck.
- A late Codex start answer for a completed turn now preserves later activity.
  The holder keeps a second message blocked while the thread is busy and can
  still report progress and interrupt the newer turn.
- The Codex codec keeps progress from each live turn when turns overlap.
  Interrupting targets the latest live turn announced by the server. A new
  message waits for all live turns to finish and an idle thread status.
- The Codex holder accepts the next message when a turn completes before its
  start answer arrives. A stale idle status for an accepted turn no longer
  hides its progress or prevents the holder from interrupting it.
- The console keeps directory selections and conversation scroll positions with
  their home, project, lead, conversation and launch epoch. Offline rows stay
  visible as stale. A changed target clears its selection and open draft.
- The console's leads view now explains why a lead is degraded when the holder
  gives no usable status or reports that the agent exited.
- An offline cockpit refresh keeps the leads view open with its message draft
  or stop confirmation intact.
- The leads view names the operation or ticket role the daemon does not offer.
  A message refused for a missing operation leaves the editor available for
  another message in the same epoch.
- After a lead list outage, a receipt that confirms nothing was sent lets the
  operator try the message again in the same epoch.
- The terminal console no longer exits when it opens a branch-prune approval
  card. A prune changes no file and so has no diff summary; the console now
  opens the card and can approve or deny it from the desk.
- The leads view shows why a scratch lead is degraded and lets the owner stop
  its current epoch. Unreadable rows still refuse every command.
- A change on the new-project summary that clears later answers now has their
  questions asked again, after the last round too, so the brief can still be
  completed and planned.
- The new-project interview now asks every required question within its six
  rounds, so a finished interview can be planned.
- A new-project interview that answers "You decide for me" on the language,
  the sign-in or where a web app runs can now be planned: those answers count
  as given, and the plan says some answers were decided for you. Finishing
  accepts them as your answers, as the summary now says.
- The holder requires `ATANIQ_AUTHORITY_TAG` to contain exactly 16 lowercase
  hexadecimal digits before a managed lead can start.
- `ah-noaicheck` reads continued directives in installed systemd units,
  drop-ins and manager configuration. The stock systemd-pcrosseparator
  service passes the host scan, and a provider key set on a continuation
  line is reported by name.
- A damaged `store.incarnation` now reports how to remove the damaged file
  and restore the original key with a fresh incarnation.
- `ataniqd init` checks a pre-identity registry journal before creating an
  authority key. A corrupt record leaves the original journal available for
  repair and the root uninitialized.
- Daemon identity and journal refusals identify the affected path. Supplying
  `--label` after the first `ataniqd init` now reports an error.
- The terminal lead-control table keeps an open message or stop confirmation
  on its lead across renames and reordering. If the lead disappears or its
  epoch changes, the table clears the selection and field. Use j or k to
  select a lead again. A ticket for a selection that changed cannot attach.
- One malformed lead row or last receipt no longer hides the whole leads list.
  The console shows the reason on that row and keeps other leads usable.
- A key from the pre-release instance format now reports its origin and
  directs the owner to run init on a fresh root.
- A malformed `--home` prints the accepted format and exits with usage
  status 2. Missing-home refusals explain that enrollment needs a stopped daemon.
- Init validates the legacy journal under the migration lock and removes stale
  `.registry-check-*` replay copies left by earlier builds.
- Restoring an incarnation with a journal in place now requires explicit
  acknowledgement with `--leave-old-journal`. Scratch preflight reads the
  journal header and reports a foreign binding with exit 14. Missing-key
  messages distinguish an intact root from a restore.
- The authority-host switch counts exit 5 from a single-unit systemctl stop as
  already stopped, including when retrying or settling a rollback.
- Rollback can leave an unverifiable release after the host stop list succeeds.
  The switch skips the untrusted stop list and qualifies the target.
- The sandbox guide now describes identity validation at daemon startup and
  the public tag passed to the holder at launch.
- A scratch lead stays ready through a single missed health poll. Two
  consecutive misses in one epoch mark the holder unreachable, and a confirmed
  agent exit is shown immediately. Successful status polls no longer fill the
  holder's event log.
- Scratch leads now show `degraded` at the desk and `unknown` on the phone
  when a health poll loses contact with the holder or finds the agent has
  exited. A fresh healthy status for the same launch restores `ready`.
- The scratch guides list the registry header check and its exit code, and
  explain when the daemon takes the journal lock and when holders check their
  socket paths.
- In scratch mode, the daemon's scan at start of the leads it adopted
  `starting` could, when a lead was stopped and started again while the scan
  ran, start the observer of the old epoch in place of the new epoch's,
  which then ended without looking at the new holder: the lead stayed
  `starting`. An observer is no longer started for a lead that has one of a
  later epoch.
- Scratch-seat step f enrolls every configured project before the trial
  restarts. The switch to the proof daemon confirms those homes.
- The seat no longer reuses a real lead directory for 20 seconds. Each Leads
  page asks the desk for the directory and the transcript, so a lead whose chat
  the desk turns off shows as off on the next page, with nothing left of its
  state. Only the phone trial's sample directory and pages are still reused.
  The "Lead restarted" notice no longer carries over a reset, a change of the
  lead's chat setting or a fall of its epoch, where the name may belong to
  another lead.
- A seat conversation opened without a page cursor (`/leads/daemon/KEY`, the
  directory's link, **Refresh** and **Jump to newest**) now ends at the
  lead's latest message: when long messages did not all fit on the page, or
  replies arrived while it was read, it reads on toward the latest message,
  at most twice more (up to 4 of the Leads pages' 5 calls in 80 seconds),
  instead of stopping short with **Show later**. **Jump to newest** links to
  that address rather than to a window counted back from the head, which the
  same limit could cut short. A further read that meets a busy desk keeps
  the page read so far.
- The daemon's seat gate no longer stops for good when accepting a connection
  fails, as it does when descriptors or memory run out: it tries again after
  a wait that starts at 5 ms and doubles to at most 1 s, so phone approvals
  come back by themselves once the cause is gone. The daemon logs
  `seat gate: accepting a connection failed; retrying until one succeeds` when
  such failures begin.
- When the desk answers that a passkey is no longer paired, the seat ends
  every session that passkey logged in (another tab's or another phone's
  login, and their open card-list streams), not only the session whose tap
  learnt it. A logout still ends its own session only.
- The seat keeps phone-shaped text plain on iPhone, gives pages and answer
  links clearer names, and offers a fresh read on temporary errors and
  pending decisions. Status messages, touch targets and scrolling navigation
  are more accessible. Rejected answers lead back to the question to fix.
  The interview shows actual progress and explains when answers become final.
  Plans explain their limits and let you expand the draft charter details.
- Daemon identity checks follow symbolic links in parent directories of the
  state root. A linked identity file is refused with its name.
- A viewer using a ticket service waits for a fresh ticket before dialing.
  Empty polls no longer register refused handshakes at the holder.
- The authority-host witness guide uses port 7444 for the home endpoint,
  leaving 7443 for the seat gate.
- The witness link reports a refused owner read as refused when the owner
  certificate is missing or untrusted, even if the request write fails.
- Witness preflight reports an occupied or unusable owner socket path and
  rejects overlapping state, key, guard and runtime locations.
- The recovery guide names the switch guard checks before acknowledgement
  and separates offline signing-seed custody from the store backup.
- The witness unit stops retrying fixed refusals and limits repeated starts
  after a crash. The operator guide covers attended restart.
- The witness names the obsolete `guard` key on refusal. Service startup checks
  on-disk egress settings without invoking systemctl. Owner preflight and the
  host no-AI check still verify the manager’s effective grants.
- The witness recovery guide directs interrupted publication to offline
  completion immediately after signed status. It reserves guard clearing and
  acknowledgement for recovery from storage errors or an unclean process end.

### Security

- AP14 level 1 for an AI host (`deploy/ai-host/README.md`): the owner takes
  passwordless and cached sudo away from the everyday user by hand, from the
  guide's steps: the edits with `visudo -f` (remove the `NOPASSWD:` tag in
  place, keep one password-asked grant, never delete a rule), the drop-in
  `/etc/sudoers.d/zz-ap14-level1-NAME` (`Defaults:NAME timestamp_timeout=0`,
  checked with `visudo -c`) and the root-owned standing-grants register
  `/etc/ataniq/grants`, one fresh root-owned file per grant; a register
  folder found not root's or writable by others is set right in place, never
  moved or replaced.
  `deploy/ai-host/ap14-level1.sh --check --user NAME` is the read-only check
  of the result, run by the owner as root from a copy installed as root's own
  file: it runs `sudo -n -l -U NAME` once and judges only what sudo prints
  (a `NOPASSWD` command; `targetpw`, `rootpw`, `runaspw`, `!authenticate` or
  `exempt_group`, global or command-specific, judged in every word of a
  setting so that a quoted value with blanks is read; a non-zero
  `timestamp_timeout`; no `timestamp_timeout=0`), checks the register and every folder above it by
  stat rules, and prints plain steps for the owner, never an edit command. It
  changes nothing. It stops, never clean (exit 3), on a failed or unknown
  sudo output, anything on sudo's error output, an unreadable register, and a
  user with no sudo grant until the owner answers that root can log in
  another way (`--other-root-login`). Verification is `--check` again and the
  owner's `sudo -k; sudo -n true` in a new login, whose limit the guide states.
  Groups, polkit, doas, setuid files and root-run paths are a checklist for the
  owner; the user's own shell start files and `PATH` folders are a known limit
  of level 1. `--self-test` runs unprivileged and judges saved `sudo -l`
  outputs and register listings in place, never running sudo and writing
  nothing. Agents run only `--self-test` and the Go tests.
- Authority-host checks reject systemd line continuations and control characters
  in units and drop-ins with a `unit-syntax` finding.
- Managed desk streams accept only `ataniq.client/2` and check the enrolled
  principal's permission for the requested target at dispatch and delivery.
  A request that supplies its own principal is refused. The local version 1
  socket serves its own scratch inventory and extensions.
- The authority host's `deploy.sh` logs in with the checked ssh agent's key
  only, isolated from the development host's ssh configuration: every ssh and
  rsync runs with `-F /dev/null` (no `IdentityFile`, `IdentityAgent`,
  `ProxyJump` or alias of a config applies) and explicit options: batch mode,
  no key file, `IdentityAgent=SSH_AUTH_SOCK`, public-key authentication only
  (no password, keyboard-interactive, GSSAPI, host-based or PKCS#11), no proxy,
  no shared connection (`ControlMaster=no`, `ControlPath=none`), no agent
  forwarded further, and `StrictHostKeyChecking=yes` with only the known-hosts
  file the owner names. The destination comes from the owner's environment:
  `AUTHORITY_HOST_SSH` must now be `USER@HOST` (an ssh alias no longer works),
  `AUTHORITY_HOST_KNOWN_HOSTS` is required, and `AUTHORITY_HOST_PORT` sets a
  port other than 22. Except for `--self-test`, which prints the options, it
  refuses when the known-hosts file is missing, or `SSH_AUTH_SOCK` is unset or
  its agent holds no key, and `--dry` ends with a reminder that the use must
  have popped a confirmation on the laptop. DEPLOY.md has the owner's
  procedure, "The deploy key": kept on the laptop and loaded with
  `ssh-add -c -h -t`, the agent forwarded for the deploy session only, a
  `restrict,from=` line on the authority host, how to prove it (the negative
  check tests each identity under review, one key file at a time, on the
  driver's own connection: the same destination, port and known-hosts file,
  no ssh configuration, no proxy and no agent), and the same with a FIDO2
  key; the git push command of `docs/outward-keys.md` uses the same options.
- Authority-host release checks require an unprefixed executable path for each
  systemd service or socket command, as used by the shipped units.
- The phone's `kinds` setting accepts only WebAuthn kinds. Listing
  `security-key` raises a settings error. Scratch security-key verification
  requires an explicit opt-in, a laptop desk, and a disposable local
  `ref-move` card for `feature finish`.
- Scratch security-key verification requires witnessed enrollment. A stored
  `attested` claim is rejected until enrollment can verify attestation.
- Scratch security-key enrollment and signature verification reject malformed
  Ed25519 keys and points of small order, including the identity.
- The seat refuses a POST that carries `Sec-Fetch-Site` or `Content-Type`
  twice, and any request with two `__Host-seat` cookies, now counted before
  they are parsed, so a second cookie with a malformed value no longer hides.
  The card-list stream takes a body of exactly one string member `version`
  (absent, null or repeated is 400) and opens only once the seat's watcher
  has a version.
- The no-AI check detects TCP listeners owned by the witness account
  after its unit link is removed, including on baseline-approved ports.
- Require a literal home endpoint for witness polling and document the
  single-destination output filter and matching home source restriction.
- Release checks reject references to the witness binary in other units’
  executable commands, including quoted paths and shell arguments.
- The witness now uses the switch guard at `/var/lib/authority-host` and
  refuses an unusable guard directory during preflight. Remove the former
  `guard` key from the witness configuration.
- Witness preflight and the host no-AI check validate the owner’s single
  address grant against the canonical numeric home endpoint.
- Both authority-host release checks verify the executable path in unit
  commands and reject links inside the release. Installation checks the
  witness unit link target. Witness preflight and the host no-AI check
  verify inherited address grants and the running system manager’s policy.
  Group- or world-writable witness TLS directories fail preflight.
- Release checks require every shipped witness unit setting and reject
  release drop-ins that override the witness sandbox.

## [0.0.13] - 2026-11-23

### Added

- Add `deploy/authority-host/bootstrap/host-bootstrap.sh`, the one-time
  setup of the authority host, run on the host as root. `--dry` (the
  default) prints every step and changes nothing; `--apply` creates
  `/opt/authority-host/releases`, `/etc/authority-host` and
  `/var/lib/authority-host` (0755, root:root), installs the host's
  `stop.list` (the single line `/usr/bin/true`, an existing list is kept)
  and installs the switch binary given with `--switch-bin` as
  `/usr/local/sbin/ah-switch` only when its SHA-256 is the one given with
  `--switch-sha256`. It writes no switch policy (the first scratch deploys
  run in manual mode), links the Caddyfile to the current release only with
  `--link-caddy` (keeping the old file once as
  `Caddyfile.pre-authority-host`), refuses any folder above what it touches
  that is not a real folder owned by root and closed to group and others,
  and never starts, restarts or enables a service.
  Add `deploy/authority-host/deploy.sh`, the deploy driver run on the
  development host: with `AUTHORITY_HOST_SSH` (never printed; the output says
  `the authority host`) it runs `ah-release check --no-noaicheck` on a built
  release folder (never the release's no-AI check, which would report this
  machine's own agent tools),
  copies it to the host's incoming folder with `rsync -a --delete`, and runs
  `sudo /usr/local/sbin/ah-switch --from INCOMING/ID ID` over `ssh -o
  BatchMode=yes`. `--dry` (the default) only lists what rsync would copy and
  prints the ssh command (it contacts the host read-only, through ssh and
  `rsync -n`; the remote rsync reads the destination, no files are copied and
  the switch is not run), `--go` does it and is refused unless
  `--confirm ID` equals the release id, and `--self-test` computes the
  commands and starts nothing (no ah-release, rsync or ssh).
  The driver never runs a file of the incoming folder: the no-AI check is
  the switch's own, on the verified copy it imports, before anything
  changes. The switch prints no `HIT` line of that check, only that it failed;
  `DEPLOY.md` has the owner run the checker by hand to read them, and says what
  a repeated `--go` of an imported release (`release-exists`) and a `rolled-back`
  result against a `failed-recovery` one mean.
  `DEPLOY.md` links the Caddyfile before the first switch (the shipped
  release restarts caddy in the switch and requires `/healthz` from it) and
  has the owner acknowledge the outcome (`ah-switch ack --txn ID[,ID...]
  --asked WORDS`, the ids copied from `ah-switch status`) before a later
  switch or a rollback, which the switch refuses while an outcome is owed.
  `DEPLOY.md` ("Who may switch") gives the sudo rule for the deploying
  user, limited to the switch form (`--from INCOMING/ID ID`, an argument
  regex for sudo 1.9.10 or newer) and checked with `sudo -l -U`:
  `inhibit-clear`, `ack` and `recover` run only from the owner's own root
  session, and a broader rule for the same account defeats that.
  `DEPLOY.md` has root copy the bootstrap script and the switch binary
  into a new root-only folder, compare their hashes with those typed from the
  build host, and run only those copies (even for `--dry`); the README's
  baseline collection does the same for the release whose checker it runs
  before any switch has verified a release.
  `DEPLOY.md` adds the front end's port 80 to the collected listeners before
  the baseline (caddy is stopped while it is taken, and the switch's check
  after the reload refuses a listener `ports.allow` does not name), carries
  `--link-caddy` in both bootstrap commands, and says that a failed check
  after the reload happens after the activation: inspect `status` and the
  installed release, run the check by hand, acknowledge, deploy a higher
  counter.
  `deploy/authority-host/DEPLOY.md` gives the first-deploy sequence, the
  rollback and what to do when a step fails.
- The authority host's no-AI check follows the `import` lines of a release's
  Caddyfile that name an absolute path (a glob in the last component too) and
  reads each file on the host, as it reads an owner-local `EnvironmentFile=`:
  the shipped Caddyfile's `/etc/authority-host/seat/site.caddy` is no longer
  outside the check. An imported file gets the placeholder scan of the
  release's own files (a name like a provider key is a `HIT env`) and a new
  one, `HIT proxy <file> outbound-target`, for a `reverse_proxy` upstream that
  is not a Unix socket, `localhost`, a loopback address or a bare port. A file
  that is not there is `HIT incomplete caddy-import <path>`; the import is a
  pass only when the file was read.
- Add `ah-noaicheck`, the authority host's no-AI check: a small static
  program that reads a host tree (`--root`, default `/`) and prints one
  `HIT <kind> <path-or-name>` line per sign of an AI agent tool, then
  `RUN complete` or `RUN incomplete` and `ok` or `FAILED n hit(s)`
  (`--json` for one JSON object): an agent binary or an installer such as
  `npm` or `mise` in the folders of an explicit PATH inventory (the
  system bin folders, their immediate subfolders and every folder the
  system and home startup files, and the files they source, put on PATH),
  anywhere in `/usr/local` and
  `/opt`, in any `node_modules/.bin`, in a home's bin and install folders
  or as an executable file anywhere in a home, an agent credential folder
  in a home, a provider-key variable in an environment file, profile or
  unit (each read in its own syntax, by name only: a function's plain
  local declarations passed over but its global or exported ones
  (`declare -gx`, `typeset -x`) kept, home-relative sources resolved per
  home, a configured `XDG_CONFIG_HOME` followed, a source in a function
  body that it cannot resolve only a `NOTE deferred-source` line, and
  the units read through each systemd manager's effective unit view, with
  the attached user folders, lookup precedence, masks by link or empty
  file, dependency entries resolved by name, linked dependency folders,
  `EnvironmentFile=` resets and each manager's own specifiers), an agent
  process, an enabled unit not in
  `units.allow`, a listening TCP port not in `ports.allow`, a package
  forbidden or not in `packages.allow` and, when the release pins one, a
  firewall rule set whose digest differs. `--phase pre`, before a switch,
  also reads the candidate release's own units and the variables its
  front-end configuration refers to, by format (in a Caddyfile Caddy's
  `{env.NAME}` and `{$NAME}`, in Caddy's JSON, read as JSON, only
  `{env.NAME}`; shell-style `$NAME` and `${NAME}` are literal text, never
  matched, and so is every comment and literal, a `$` in a JSON value
  included; a reference it cannot read (a `{$NAME:default}` without its
  closing brace included, which names nothing), or JSON that does not
  parse, as
  `HIT incomplete release-syntax <file>`, never its text), merges each
  candidate unit with its drop-ins (an empty `EnvironmentFile=` dropping
  the ones before it) before opening the files they name, one unit at a
  time, charging what it keeps to the run's memory budget and stopping,
  incomplete, when that is spent, and leaves out
  the ports, the digest and the installed packages' `packages.allow`
  check (the old host's packages; forbidden packages are still checked);
  `--phase post`, after it, runs everything; `full`, the default, checks
  the host as it is. `--require-policy`, which the switch passes, makes an
  empty `units.allow`, `packages.allow` or `ports.allow` and a release
  without `share/nft.digest` a hit (`HIT policy`); without it the
  unenforced policies are `NOTE` lines and the run is incomplete.
  Whatever the check cannot cover (a walk at its depth limit, an entry of
  unknown type, its budget of entries, bytes, time, memory and nesting
  spent (charged before the work, a profile's nested expansions and loop
  fan-out included, and each path a source or PATH element stands for in
  each home and configured `XDG_CONFIG_HOME` folder, streamed one at a
  time and no longer built once a budget is spent), an
  unusable `/proc`, a process whose `/proc` folder stays without a name,
  a socket table without its own protocol's header, a missing or empty
  pacman database or a package entry without a name, a pinned firewall
  digest without a listing, a file it cannot parse, a source or PATH
  folder it cannot resolve, a missing required `EnvironmentFile=`, a
  list, listing or `nft-digest` FILE that is not a regular file, never
  read or waited on: `HIT incomplete input <name>`)
  is a `HIT incomplete` line, and every hit that is not a finding makes
  the run incomplete, never a pass. `ah-noaicheck ports` checks only the
  listening ports. It exits 0 clean, 1 on a hit and 2 on an error, never
  prints a file's content or a value, escapes every path in its errors,
  and reads its lists from the release's `share/`
  (`deploy/authority-host/share`), whose forbidden-package list names, by
  exact name, `nodejs` and each of its LTS series, the package managers
  that install agent tools, and `ollama` with its accelerator variants. A
  renamed binary is not caught by
  name: the package allowlist and the egress filter cover that. Two
  stated limits are accepted: bash-completion's array-driven startup
  loop stays `HIT incomplete env-source` (the library is outside the
  host's package baseline), and an enabled unit whose dependency link
  leads to a mask is a `NOTE unit masked` line even when a higher folder
  holds a unit of that name.
- The authority host's release source has the notifier's part in
  `deploy/authority-host/notify/`, laid over the base tree and the seat's part:
  `ataniq-seat-notify.service` (user and group `seat-notify`, a group of its own that the seat's unit joins as a supplementary group, socket
  `/run/seat-notify/notify.sock` with mode 0660 in `RuntimeDirectory=`, key and
  subscriptions in `/var/lib/seat-notify`, `IPAddressDeny=any` and no allow in
  the file: the owner's drop-in allows the resolver and the push service's
  range, the seat's hardening, never enabled) and the validators and reload
  lists with its lines added (`test -L` of its link, a restart before the
  seat's). The seat's unit takes an optional word, `$SEAT_NOTIFY_ARGS`, from
  its environment file (empty by default), so `--notify-socket` is the
  owner's to set. `ah-release check` excuses this one unit, by name, from the
  stop list (it decides nothing), only while its `ExecStart` runs the release's
  `ataniq-seat-notify` and no other binary, and does not count it as the
  decision service a release that is not static must have. The README ("The notifier") and
  DEPLOY.md ("Deploying the notifier") say what it installs, the owner's
  one-time steps in order, how to test it with `send-test`, what breaks when
  it is down (nothing but notices) and how to roll back; the README's seat
  section now says the seat dials the notifier's local socket, and both
  documents say that the front proxy's read timeout must exceed 30 seconds
  and its buffering be off for `/api/watch`, which the phone's pages hold up
  to 25 seconds.
- `ah-release build` replaces `{release}` in every file under the source's
  `etc/systemd` (units and drop-ins) with the release's own folder on the
  host, `/opt/authority-host/releases/<id>`, so a decision service's unit can
  run the binary of its own release (`ExecStart={release}/bin/NAME`). A unit
  that ran `/opt/authority-host/current/bin/NAME` failed the switch's
  `systemd-analyze verify` on the first switch to a release shipping `NAME`,
  since `current` was still the release before it. Such a file over 4 MiB is
  refused (`too-large`), and `ah-release check` reports a unit that still
  holds `{release}` (`unit-placeholder`).
- Add `ah-release`, the release builder of the authority host.
  `ah-release build` makes the release folder `ah-switch` imports,
  `DIR/<counter>-<short commit>`, from the given binaries (`ah-noaicheck` and
  `ah-switch` are required) and the `etc/` and `share/` of
  `deploy/authority-host`: folders 0755, files 0644 (0755 for `bin/*`), no
  link, a `MANIFEST` and a `SHA256SUMS` in the format the switch reads, and no
  time in any content, so two builds of one input are byte-identical. It
  refuses an existing release, a counter below 1, a commit or value with
  characters the switch would not read, and a link, fifo, device, socket or
  odd name in the source. A `--components static` build writes a no-op
  `bin/ah-pkgstep` of its own (a POSIX `sh`
  script that checks its arguments and exits 0 on a first switch or an
  unchanged snapshot, and refuses with exit 1 a snapshot change it cannot
  make, which the switch refuses before the step ever runs), so a first
  switch of a static release needs no hand-made package step; the build
  refuses a `--bin ah-pkgstep` with a static release (`static-package-step`,
  exit 2), because a release that must move the package snapshot is not
  static. `ah-release check DIR/<id>` reads a built folder
  back: its sums, manifest and shape, the coverage of its command lists that
  the switch leaves to the builder (a validator for every shipped Caddy,
  nftables and systemd file, a restart or reload of each shipped family, a
  stop and a restart of every decision service, no decision service in a
  static release), and the release's own no-AI check, which must exit 0 and
  print no hit and is run only when nothing else was found (a checker whose
  hash does not match `SHA256SUMS` is never run; what runs is a private
  copy of the bytes it verified, started as the open file that was hashed
  and not as a path, so a renamed temporary folder cannot swap it; a checker
  changed since is not run, `noaicheck-changed`; a relative `DIR/<id>`, a
  relative `--root` and a relative `TMPDIR` are made absolute, since the
  checker runs from the folder `/`). Both print only fixed reasons and plain names, never a
  file's content. `ah-release baseline --src DIR --units FILE --ports FILE
  --packages FILE --nft FILE [--out DIR] [--stamp TEXT]
  [--require-default-deny]` makes a scratch copy
  of the source tree whose allowlists are filled from files the owner
  collected on the host (the unit names of the no-AI check's `HIT unit`
  lines, `ss -H -ltn` ports, `pacman -Qq`, `nft list ruleset`): it refuses
  anything but a regular file of at most 2 MiB, an invalid line, an empty
  result and an output folder that exists or lies in the source, drops
  duplicates, sorts, takes `nft.digest` with the function of `ah-noaicheck
  nft-digest`, and never writes into the source. It enrolls any firewall
  listing, but for each of the hooks input, output and forward without a
  base chain of type `filter` with `policy drop` for IPv4 and IPv6 (a `nat`
  or `route` chain does not count, nor one whose first rule accepts every
  packet, with a plain or a named counter; no other rule is read; a listing
  that ends inside a block counts none) it prints a `WARNING:
  no-default-deny HOOK` line and writes the same words into the header of
  `nft.digest`; `--require-default-deny` refuses such a listing instead. See the README, "Filling the
  allowlists". `deploy/authority-host` now holds the source tree of the
  first, static release: a hardened Caddyfile (admin endpoint off, server
  timeouts, security headers, `/healthz`, a static site) and its validator,
  reload, health and stop lists. See `deploy/authority-host/README.md`, "The
  release builder".
- The seat release's `share/validators.list` has `test -L
  /etc/systemd/system/ataniq-seat.service`: the switch refuses the release
  before anything changes when the owner's link of the seat's unit (setup
  step 5) is missing, instead of failing the reload's restart and the stop
  list's stop (exit 5) after `current` moved. DEPLOY.md has the
  troubleshooting row.
- The authority host's release source has the seat app's part in
  `deploy/authority-host/seat/`, laid over the base tree to make a release
  that is not static: `ataniq-seat.service` (user `seat`, socket
  `/run/seat/http.sock` in `RuntimeDirectory=seat`, its key in
  `/var/lib/seat`, no network but the gate's address from the owner's
  drop-in, no listener, the design's hardening, never enabled: the reload
  list starts it), a Caddyfile with the snippet `(seat)`
  (`reverse_proxy unix//run/seat/http.sock`, the Host passed as it came,
  `Origin` and `Sec-Fetch-Site` untouched, `X-Seat-Client-Addr` set on every
  request, nothing cached) and the import of the owner's site file
  `/etc/authority-host/seat/site.caddy`, and lists that validate the unit,
  restart the seat, check it on its socket and stop it
  (`systemctl stop ataniq-seat.service`). The README ("The seat app") and
  DEPLOY.md ("Deploying the seat app") say how to make the release, the
  owner's one-time setup of the host, how the switch starts and stops the
  seat, and how to roll back.
- Add `ah-switch`, the release switch of the authority host.
  `ah-switch --from INCOMING_DIR ID` imports a release folder into
  `/opt/authority-host/releases/ID` as new, read-only, root-owned files
  (folders and regular files only, within limits of entries, size and
  time; staged in a new folder of its own, the only one it ever removes,
  and refused before anything is created or removed when the incoming
  folder is, contains or lies beneath `releases/` or anything in it; the
  incoming folder is opened once, without blocking or following a link,
  so a FIFO swapped in never holds the lock),
  recording the digest of the tree it made (paths, inodes, sizes,
  hashes), and `ah-switch ID` activates an imported release, refusing a
  folder without that record or that no longer matches it: it checks its
  `SHA256SUMS` over every file and, when the root-owned switch policy
  `/etc/authority-host/switch-policy.json` asks for it, its SSH signature by
  the policy's principal; refuses a counter not above the highest ever
  attempted or any counter the host shows (its links, its last recorded
  switch, its release folders, the append-only
  `/var/lib/authority-host/counters.log` of every counter attempted), and
  a `highest-counter` below the counters used, before recording anything;
  runs its no-AI check before activation (`--phase pre`: the release's
  units and the host, without ports and firewall) before and after the
  release's package step (a static release whose snapshot is not the
  host's is refused before anything begins, and so is one while the
  package state is unknown or on a host with a `current` and no recorded
  snapshot, which its no-op step could only certify; a step that fails or
  is interrupted leaves the package state unknown, refusing further
  switches until the owner states the snapshot or a release with its own
  step runs it again to the end; the step holds the
  owner-only switch lock and dies with it, and one that outlives its
  switch is named by its process id), then its validators;
  renames a new `current` link over the old one, reloads and checks every
  health command within one 60-second deadline, runs the no-AI check
  again (`--phase post`, with the live listeners and a listing of the
  loaded firewall) before recording success, going back to the old
  release (after stopping the failed release's services) with that
  release's own reload and health lists and its no-AI check, or stopping
  the decision services, with the host's own
  `/etc/authority-host/stop.list` first (its programs are bare names or
  protected host programs like a release's; any other absolute path
  refuses the list, loudly, without blocking a journal's recovery), when it cannot (that list runs
  before the stopping phase is saved, and, while a journal is stopping,
  first in every command, under the lock, even when `releases/`, the
  counter or the record cannot be used). Every transaction
  first writes `/var/lib/authority-host/decisions.inhibit`, the one file
  a decision-capable service looks up: it may start while the file is
  there (and answer its readiness probe) but refuses every decision unless
  one lookup before the decision finds no such file (the package
  `internal/authorityhost/decisionguard` is that lookup as code, `Check`,
  which refuses on the file in any form, on a missing or linked state
  folder or one it may not open, and on one removed or replaced between
  its lookups, and looks the file up in the folder it pinned, so that a
  folder moved away and put back meanwhile still answers with its guard; the journal `txn.json` is never there without it: a healthy end renames the journal
  over the inhibit, then removes the inhibit, the one step that lets
  decisions through; a power loss between the two leaves the journal in
  the inhibit, which the next command writes back and settles and which
  `inhibit-clear` and `ack` refuse); the switch removes it only
  when the transaction ends healthy, after running the reload list,
  health check and post-activation no-AI check (`--phase post`, the
  firewall and listeners as they are now) of `current` again when it
  finds a healthy transaction not yet settled (a reboot may have come;
  when any of it fails, the release not verifying again included, the
  host's stop list runs, the failure is journaled so that an interrupted
  settling never qualifies it away, a failed no-AI check is
  recorded as the check's verdict, the command and every retry of the
  same request exit 1 and the outcome stays owed with the failure until
  acknowledged); a
  failure keeps it across a reboot until a healthy switch or
  `ah-switch inhibit-clear --asked WORDS` (recorded with the time). All
  of it is one transaction journaled in `txn.json`, phase by phase
  (packages, links, activating, restoring, stopping, done), with the trust
  it began with;
  the next command resumes an interrupted one from its phase, a link
  counts as moved only once its folder is synced, a failed stop keeps the
  transaction open (so does a journal that cannot be saved as restoring,
  after the stops of the failed release and of the host ran), and every settled outcome is owed in its own file,
  `/var/lib/authority-host/owed.json` (written before the journal is
  removed, never in `deploy.json`, and not taken back by a printed result
  line): the same request run again reports it instead of doing it again
  and leaves it owed (a report that cannot be written exits 1),
  a rollback bound to its request id so that a retry never resolves
  `previous` anew, any other switch or rollback reports it and is refused,
  and only the owner's `ah-switch ack --txn ID[,ID...] --asked WORDS` takes
  it back (naming the transactions of every outcome owed, as `status` and
  the switch print them, `status` and `boot` only once no transaction is still open,
  since settling one may change its outcome, so that an ack repeated
  after a newer outcome became owed is never taken for that one: a
  mismatch is refused and changes nothing, a repeat keeps the first
  receipt; recorded with the time; when the outcomes it prints cannot be written or flushed it
  records nothing, keeps them owed and exits 1, as a retry does; an ack
  interrupted after its record is finished by the next ack, which keeps
  the recorded words and time); `--dry` only shows it.
  `ah-switch --rollback-to previous` goes back under the same policy,
  `ah-switch recover --counter N` restores a missing counter,
  `ah-switch recover --package-state SNAPSHOT` settles an unknown package
  state, a journal that does not match the host (its links, or a counter
  below those attempted since) is never resumed until
  `ah-switch recover --discard-journal TXN` sets it aside (only a journal
  proven stale: one whose evidence cannot be read is neither resumed nor
  discarded; decisions stay inhibited under a plain record of the
  discard, and every command that finds a journal writes a missing
  inhibit back first, before it runs a stop or refuses anything: the
  transaction's, or beside a journal that cannot be read a plain record
  no boot takes over, which also replaces boot's own record found there;
  an inhibit that is there, even one that cannot be read, is kept as
  evidence by every command that refuses),
  `ah-switch recover --services-stopped` settles a transaction whose stop
  commands failed on the owner's word,
  `ah-switch status` shows the state under a shared lock, `--dry` prints
  every step and changes nothing, `--root DIR` works on another folder
  (running programs there only with `--allow-exec`), and
  `--noaicheck PATH` runs another no-AI check only when it is protected
  root-owned code and the switch is not run through sudo (any protected
  host program, `/usr/bin/true` included, would pass, so a sudo rule for
  the switch never chooses it), bound to the transaction by its SHA-256
  and checked again before every run, from a private copy made from the checked
  descriptor and hashed again. A program of a release's lists is a file
  of the release (`{release}/bin/...`, in any list), a protected
  root-owned host program such as `/usr/bin/systemctl`, or a bare name in
  the fixed search path; any other absolute path is refused when the
  release is verified. The outcome is written to
  `/var/lib/authority-host/deploy.json` as stable failure codes, never a
  program's output. `ah-switch boot`, run as root at every boot by the
  shipped unit `deploy/authority-host/bootstrap/ah-switch-boot.service`
  (a oneshot that fails closed, which only the owner installs and
  enables, by hand), keeps decisions refused after a reboot until the
  host is qualified since that boot: under the lock, before it runs anything, it writes the
  decision inhibit as its own record when none is there and no journal is
  pending (or takes over the record of a boot that did not finish; beside
  a pending journal it never writes its own record, only the
  transaction's or a plain one no boot takes over), qualifies `current` again as a
  settling transaction does (verified with the switch policy's trust, its
  reload list, health check and post-activation no-AI check) and removes
  only that record, only when all of it passed; a failure is first
  written into that record (which no later boot takes over, also once its
  outcome is acknowledged; when that write fails, the `ack` of the outcome
  writes it first, and refuses, the outcome still owed, when it cannot), then runs the host's stop list, is owed
  (`direction: boot`, `requalify_failed`, shown by `status` with its
  `ack`) and keeps decisions inhibited; any other
  inhibit it finds (a transaction's, a held journal, a failure, one left
  for `inhibit-clear`, one it cannot read strictly) stays as found while
  it settles an open journal as any command does, and it never
  acknowledges anything, and its own qualification writes nothing to
  `deploy.json` (settling an open transaction records that transaction
  there, as any command does); a crash or a kill at its time limit during
  the stop list leaves that list unfinished, not resumed, for the owner
  to finish by hand while decisions stay refused; exits 2, 3 and 4, and a
  kill before its first write, leave no inhibit of its own (it ran
  nothing then); a host with nothing
  deployed (no `current`, release folder, `deploy.json`, journal or
  inhibit it cannot read, which may hold one) is refused with exit 4 and
  nothing changed, an outcome owed beside such an inhibit is printed
  without its `ack` command, while a deployed host whose
  `current` is missing, or cannot be read, fails closed with exit 1
  (saying that nothing was qualified). Exit codes are 0
  ok, 1 failed, 2 usage, 3 locked and 4 nothing deployed (`boot`).
  Known limits (an old journal restored by root can replay a settled
  transaction; a package step's descendant that keeps the lock open
  keeps every command out until it is stopped) are in
  `deploy/authority-host/README.md`.
- `ataniq-console --daemon DIR` now opens the pair-a-phone view with `P`. It
  pairs over the same owner connection as the approvals view, so the daemon
  still sees one console as the decider, and it reads the approval app's
  address from the first line of `ataniq/owner-local/seat-origin` in
  `$XDG_CONFIG_HOME` (or `~/.config`) once, when the console starts. The file
  must be a regular file, not a link, at most 1 KiB and not writable by its
  group or by others; otherwise the view says "pairing origin not configured"
  and asks the daemon for nothing, and the address is never in a message or a
  log. A pending pairing whose fingerprint is not exactly eight words is
  refused as a bad answer, and a call whose context is already over is not
  made. See `docs/terminal-console.md`.
- The console's pair-a-phone view shows, under the eight words and before the
  owner confirms, what the phone's authenticator claimed when its backend gives
  it: "Claimed, not proven: vault passkey, synced." The line uses the view's own
  words for the known kinds and backup states, and a change of the claim drops
  the confirm question. A confirmed key of a known kind reads "Paired. Kind,
  claimed: vault passkey." A key paired without a claim reads "Paired. Kind:
  unverified (no claim made)."
- The console has a pair-a-phone view, opened with `P`, for adding a phone as an
  approving device from the desk. It appears only when the console is given a
  pairing backend and the approval app's address (`Options.WithPairing`):
  without one, `P` shows
  "pairing is not configured" and does nothing, and the help page does not list
  it. Enter asks the daemon for a one-time code and the view draws a QR code
  that holds the app's address and the code in its fragment, black on white
  with a white margin in either theme, with the seconds left; a terminal too
  small for it (even with the smallest margin that scanners read) gets
  "terminal too small: need W x H" and never a clipped code.
  The code appears only inside the QR, never as text. The view reads the
  daemon's state every two seconds; when the phone's key arrives it shows the
  eight words (64 bits of the key's fingerprint), which the phone shows too, and
  `c` then `y` confirms (a `y` typed with the `c` is not taken; it is refused
  while any of the eight words is off screen or cut, and the view says the
  terminal is too small) or `x` rejects; both name the pending key's id, and
  the question is dropped when the words,
  the id or the terminal size change; Esc closes the view at any time
  and confirms nothing, and a code left waiting ends by itself when it
  expires. Nothing is trusted until the owner confirms at the desk. The
  address must be `https` with a host name, no port but 443, no path and no
  userinfo; with any other value the view says "pairing origin not configured"
  and draws no QR. What the daemon sends (words, id, kind) is cleaned before it
  is drawn, and its error text is never drawn. The fingerprint is eight words
  (64 bits) from its first release, not six: nothing is paired in production
  yet, so the owner's key list accepts exactly eight words and there is no
  migration. See `docs/terminal-console.md`.
- `make ownerchannel-build` builds the daemon with the owner channel's build tag
  into the ignored folder `build/owner/`, for the owner's own trial of the
  unqualified channel. It runs doctor first and starts nothing. No release, no
  CI job and no other target uses it, and the guard tests refuse any other
  recipe that names the tag.
- Pairing a phone records the kind of its passkey as a claim. The seat relays
  the registration's authenticator data and relying party id with `seat.pair`;
  the daemon registers the credential from them, refusing one whose data does
  not name the same credential and key or lacks user verification, and, on a
  seat gate with a seat origin, one for another relying party than the
  origin's host (`credential-invalid`, the code left unused), and keeps
  the kind its AAGUID claims (`platform-passkey`, `vault-passkey` or
  `passkey`), the AAGUID, the backup flags and the sign counter. The pending
  `owner.pair-status` and the key list show the kind, the AAGUID and the
  backup flags as optional members, and not the sign counter, which is kept
  internally: `keys.log` keeps all of them, with a counter record that only
  raises the highest sign counter. A key paired without them stays of the kind
  `unverified`, which can neither log in nor decide.
- The phone trial, a STAND-IN rig for scratch state in the tagged build
  (`make ownerchannel-build`): `ataniqd trial init --state-dir DIR` writes the
  trial's settings, `ataniqd run --owner-channel --trial` serves sample cards,
  and `ataniqd trial submit --kind finish|branch-prune [--count N]` makes them on
  demand, so the owner can try the phone end to end against a real daemon. A
  decision goes through the real path (challenge, passkey assertion,
  verification, record, journal evidence) and applies nothing: an approved
  card ends not-applied, "applied: nothing (trial)". See the "Phone trial"
  section of `docs/seat-gate.md`.
- The scratch settings (`owner/scratch.json`) take an optional `"kinds"`: the
  kinds of credential the project accepts for a phone's decision
  (`platform-passkey`, `vault-passkey`, `passkey`), every kind when absent or
  empty. The policy applies when a decision's challenge is asked and when the
  decision is made; a login belongs to no project, so it checks only that the
  daemon knows the key's kind. A name that is not a kind, or a kind named
  twice, refuses the settings. Kinds are claims of the phone, so the policy is
  advisory.
- Add the lead control plane for scratch leads, in a build with the
  `ataniq_canary` tag only: `ataniqd run --scratch CONFIG` serves six
  operations (`lead.list`, `lead.define`, `lead.start`, `lead.stop`,
  `lead.ticket` and `lead.inject`) through the client protocol's extension
  seam, for up to eight leads of throwaway `scratch-` projects named in an
  owner-only config, with a `max_running` cap. Each command is bound to a client
  string and a command id in a durable table (`lead-commands.jsonl`) and answered
  with a receipt (`in-progress`, `done`, `refused`, `unavailable` or
  `uncertain`); a replay returns the stored receipt and never runs the command
  again, and a daemon restart ends an unfinished command as `uncertain` (a
  ticket as `unavailable`). The
  place gate for a scratch root is the marker `scratch-root.json`, written only
  by the new `ataniq-canary scratch-init`; `ataniq-canary scratch-clean` removes
  what a define left when it was cut short, by the owner's hand. The daemon
  computes each lead's sandbox profile digest with the holder's own code unless
  the owner pins one, which weakens the canary's independent pin; the client
  string is a namespace, not an identity. `ataniq-console --daemon` offers a
  leads view on `L` when the daemon lists the six operations (define, start,
  stop, message and attach, with the receipt of each command, then back to the
  list) and says "no lead control in this daemon" otherwise. A release daemon
  contains none of it and registers no operation; the release console carries
  the inert leads view. See `docs/scratch-leads.md`.
- A scratch lead is shown `ready` once its holder reports up, in a build with
  the `ataniq_canary` tag under `ataniqd run --scratch`: after `lead.start`,
  and at daemon start for a lead shown `starting` that the daemon adopted, a
  background observer asks the holder's control socket for its status (for up
  to 60 s, retrying with a growing wait) and, when the holder answers for the
  same epoch and role, sets the shown state `ready` with the reason
  `holder-ready` and `ataniq-observation` evidence. `ready` means the holder
  is up and the agent was started; the agent's login is not observed, and it
  is not a claim that the agent works. `lead.start` answers `starting` at
  once. A proven stop or a newer epoch wins over the observer, a stop that is
  refused or fails leaves it, a slow or silent holder leaves the lead
  `starting`, and the daemon joins the observer at shutdown. The canary has no
  observer. See `docs/scratch-leads.md`.
- A scratch lead's `lead.list` rows carry two members, always present:
  `state_reason`, the reason code the registry shows with the shown state (a
  promoted lead reads `ready` with `holder-ready`), and `message_result`, the
  holder's three words (`outcome`, `reason`, `written`) about the current
  epoch's last message, empty when no message was sent or the answer is not
  known (the daemon keeps it while it runs and reads it from the command table
  after a restart while the message's receipt is the lead's last). The summary
  receipt of a row leaves out its `message` as well as its `result`, which
  keeps the largest list under 8 KiB. A row without the members is read by the
  console as one with both empty. See `docs/scratch-leads.md`.
- The epoch of a scratch lead takes one message, and a message that was not
  delivered does not spend it. When the holder answers `not-now` or `refused`
  with nothing written, or refuses the request itself (`disabled`,
  `wrong-epoch` or `bad-request`), the epoch's message stays free,
  `lead.list` shows `message_spent` as `false`, and the lead may send another
  message in the same epoch (the same message id is not refused). Everything
  that may have reached the lead stays spent: a submitted or uncertain result,
  no answer, a closed connection, an answer that does not decode, a refusal
  code the daemon does not know, a result or refusal that could not be written
  to the evidence, and a holder's `busy` (a holder that says a delivery is
  running is delivering something the daemon has no record of; the console
  shows the message as `sent-unsure`). A restarted daemon reads the evidence
  back and keeps the epoch free only when the message has its `inject-result`
  line with `not-now` or `refused` and nothing written, or its `inject-refused`
  line with `holder-disabled`, `holder-wrong-epoch` or `holder-bad-request`; a
  daemon killed after the `inject-sent`
  line and before the closing line leaves the epoch spent, as does any closing
  line without a matching `inject-sent` line or one that comes twice. The
  canary's rule that every sent message spends the epoch is unchanged. See
  `docs/scratch-leads.md`.
- The console's leads view says plainly what became of a message. A done
  message is drawn from the holder's three words (outcome, reason, written):
  "NOT delivered: nothing was written" with the reason (the lead's screen is
  not idle or is blocked, the program version is untested, the text was
  refused), "the message was submitted", or "result unknown" with what is
  known of what was written, and the line says whether the epoch's message is
  free (a message that was not delivered, as far as the list's row says) or
  spent; the line of a message that was not delivered is not drawn "free" while
  the daemon holds the epoch spent, and says so until the list is read. The MSG
  column agrees:
  `free`, `free (not delivered)`, `sent` (only when the words say the message
  was submitted), `sent-unsure` (something may have reached the lead, the
  words are not known, or the daemon holds the epoch spent with none) or
  `spent, not delivered` (the daemon holds the epoch spent after a message that
  was not delivered because it could not write the evidence line), and `m`
  sends another message while the epoch's message is free. A lead whose state
  is `ready` with the reason `holder-ready` gets a line that says the holder is
  up and the agent started and that its login is not observed. See
  `docs/terminal-console.md`.
- The console's leads view keeps what became of a message on its status line
  when the list is read again. The daemon's list holds each lead's last command
  as a summary without its result, and the view keeps the answer's three words
  (outcome, reason, written) of the message just sent, and a ticket's folder and
  ticket file, while the list shows the same command; a list receipt that has
  words of its own is shown as it is. The list's summary has no epoch, so the
  line also keeps the epoch the answer was for: when the lead has moved to
  another epoch since, the line of a message that was not delivered says that
  the lead is at another epoch now and that epoch's message is not known, and
  does not call the new epoch's message free or spent. See
  `docs/terminal-console.md`.
- The console's leads view reads the list again every two seconds while a lead
  is `starting` or `stopping`, as it already did while a receipt is in
  progress, so a started lead turns `ready` without `r` and the reading stops
  when none is. A lead that is `unknown` is not read by a timer. See
  `docs/terminal-console.md`.
- The console's leads view draws `-` in the MSG column of a lead that is not
  running (state stopped, ended or desired, or unknown with the reason
  `launch-unsettled` or `launch-reply-lost`, or no epoch), where it drew the
  words of the lead's last epoch's message; `off` stays for a lead whose
  messages are off. A lead that is unknown for another reason (for example
  `control-group-not-proven-empty` or `competing-unit`) may have a unit that
  runs with a message sent, so its column shows `free`, `sent`, `sent-unsure`
  or `spent, not delivered` as for any other lead. See
  `docs/terminal-console.md`.
- The console's leads view says what settles a lead whose launch is not
  settled. A lead that is `unknown` with the reason `launch-unsettled` or
  `launch-reply-lost` gets the line "launch settles by itself 40 s after the
  start; if not, stop the lead or restart", the same words answer a stop or a start
  refused with `intent-pending` (which does not tell the owner to read the
  list, because reading it does not settle the launch), and a start refused for
  the limit of running leads while such a lead is listed says that the
  unknown lead holds a slot until its launch settles by itself, 40 s after the
  start, and that stopping the lead or a restart of the daemon is what is left
  if it is still unknown after that (a lead that is unknown for another reason,
  which the daemon has no timer for, is said to hold a slot until it is
  settled, with no promise of a self-settle) (a launch's own unit that was adopted
  leaves the lead `unknown`, and a stop ends it). `docs/scratch-leads.md` has the recovery after a killed
  daemon. See `docs/terminal-console.md`.
- The console's leads view words a refused attach ticket "the holder refused
  the ticket; a writer may already be attached", because the receipt carries no
  reason beyond `ticket-refused` and the holder grants one writer at a time. See
  `docs/terminal-console.md`.
- The daemon in scratch mode settles a launch that is not settled itself when
  the late-start window ends, so a lead left `unknown` by a daemon killed in
  the middle of a start (reason `launch-unsettled`) or by a start whose reply
  was lost (`launch-reply-lost`) needs no daemon restart. A timer per such
  lead waits until the intent's deadline (the late-start window of 30 s and its
  margin of 10 s, on the registry's clock) and asks the lifecycle to settle
  that one role by the rules of the reconcile: with no unit loaded and its
  control group empty, the intent is closed as abandoned and the lead reads
  `stopped`, with a proof, and leaves the `max_running` count. A unit that is
  loaded at the deadline does not settle the lead and is never signalled (the
  launch's own unit is adopted, another is reported and the intent abandoned,
  and the lead stays `unknown`), a manager that does not answer, or a control
  group that is not proven empty, is tried again at growing waits (the lead
  stays `unknown`, with the reason `control-group-not-proven-empty` in the
  second case), and a lead shown `unknown` for `registry-recovered` has no
  timer. The timer starts nothing, never waits for the role's lock, ends on a
  stop, a new start and at shutdown, and ends with one log line that names the
  restart when the daemon's reconcile at start did not act on a cut of the
  registry's journal. See `docs/lead-daemon.md` and
  `docs/scratch-leads.md`.
- Add a screen recorder for scratch leads, in a build with the `ataniq_canary`
  tag only, for the owner who makes the fixtures of a new agent version by
  hand: a lead whose scratch config says `"record_screens": true` (optional,
  `false` when absent) is started with `ataniq-holder --record-dir`, and its
  holder writes, raw, into the folder `record` of the lead's runtime folder one
  fixture pair (`NNNN.txt`, `NNNN.json`) per distinct screen that stood still
  for about 300 ms, at most every 500 ms, the screen shown at the end, and one
  every 3 seconds of a screen that never stands still, such as the working
  screen (marked `"sampled": true`), each window title (`titles.jsonl`) and
  each OSC 7501 payload (`osc7501.jsonl`).
  The folder is 0700 and its files 0600, with a `README.txt` that says the
  files are raw (scrub before use; do not commit); a start whose folder exists
  is refused, with the code `record-folder-left`, which the leads view of
  `ataniq-console` shows as "an earlier record folder is there: move or delete
  it, or turn record_screens off"; the screens stop at 400 pairs and the recording at 8 MiB, each
  with a line in `LIMIT.txt`, and it never blocks the agent. A recording of
  the login screen holds a login URL and code: delete the folder once the
  fixtures are made. Without the field nothing changes.
- `ataniq-seat` approves and denies on the phone, from the Card page only
  (`/cards/{id}`), when the seat gate offers decisions (on a gate that does
  not, the Card page holds no form and allows no passkey): one sign-off box
  per flagged path and Approve, offered when the card model allows it and the
  page showed every part of the card whole (a part with a path or a ref of
  more than 1024 characters, a name in the header of more than 64, or a line
  of the plan or of the lead's note of more than 4000, cut on the page, is
  not read; Approve is then withheld and the page says which part, approve
  at the desk, and a page of the whole path list that cuts a path does not
  count) and enabled once every box is ticked; Deny,
  with an optional reason, available with no box ticked. A tap asks `POST
  /api/decide-challenge`; the seat builds the decision from the card it showed
  (the browser sends only the id of the page's form, the action, the indexes
  of the boxes and the reason), takes the tap only when that page showed the
  binding the session read last (a tab left open on a card replaced since is
  told the card changed, before any challenge or passkey), recomputes the
  daemon's challenge before the phone is asked, and shows the action, the
  card, its project, target and revision; a second tap asks one passkey
  assertion with user verification for the session's own credential, sent once
  by `POST /api/decide`. A cancel sends nothing. A lost answer shows "Decision
  sent. Outcome unknown." and only "Look again", and the card is not decided
  again until its Card page is read again by a GET whose read began after the
  answer was lost (a read made while the decision was on its way, or begun
  before, may show the card as it was, and then says to look again); nothing
  is queued. A page counts as read, and a Card page settles a lost answer,
  only once it was written and flushed to the connection (a proxy in front may
  still lose it). The pages of a card's whole path list count for the review they were read for, so pages read before a card
  was replaced do not count for the replacement. A held approve shows the
  host's line and the held words. Each refusal is fixed words; a passkey no
  longer paired ends the session. Decision challenges are limited to 10 a
  minute per credential, and an expired card gets none. A decision's words go
  to the seat gate exactly as the seat checked them against the gate's cap (a
  flagged path full of `&`, `<` or `>` is no longer escaped on the way, so it
  does not grow past the cap); a decision whose words are over the cap is not
  sent and the phone says "This is too large to send."; it is decided at the
  desk. So is one whose decision record the daemon could not journal (its
  sign-offs past the record's 8 KiB): the daemon refuses its challenge
  before the phone is asked, and nothing was decided. A request body over 8 KiB sent without a declared length is now
  refused 413, as one with it is.
  Scratch state and the STAND-IN door only; unqualified.
- `ataniq-seat` shows the cards on the phone behind a session, read-only as
  the first step (the decide control of the Card page is described in the
  entry on approving and denying on the phone): the card list
  (`/cards/`), a card (`/cards/{id}`) and the pages of a card's whole path
  list (`/cards/{id}/paths/{n}`), each a GET (a `HEAD` is refused 405 and asks
  the daemon nothing). A page without a session goes to the login page and
  asks the daemon nothing. The seat builds each card from the record's bytes
  with the card model after checking their digest, shows a lead's text only as
  escaped plain text, shows a prune's ref line with the branch its deleted ref
  was merged into and that branch's tip, as the desk does, and says on every
  page that the desk runs a STAND-IN door on scratch state. The list and the
  pages of a card's path list have no decide control. Reads are limited to 20
  a minute per paired credential, and the reads of every session together to
  20 calls of the seat gate in 80 seconds (the first page of a card's path
  list may call it twice); a read past them says the desk is busy and asks
  nothing.
- `ataniq-seat` follows the authority host's decision contract: before it
  relays a decision's challenge or a decision to the gate, every time, it
  asks `decisionguard.Check` of the release switch's state folder,
  `--decision-guard DIR` (an absolute folder, `/var/lib/authority-host` when
  not given). While `decisions.inhibit` is there, or the folder or the file
  cannot be looked up, nothing is relayed and the phone shows "Decisions are
  paused on this host. Nothing was sent." under the code
  `decisions_inhibited`, and may tap again once decisions are taken again; a
  refused decision's room at the gate is given back. It fails closed: on a
  host without that folder no decision is relayed. Pairing, login and the
  reading of cards decide nothing and go on. Each refusal is logged with the
  guard's fixed code.
- The seat gate of `ataniqd run --owner-channel --seat-gate ADDR` serves a
  login and a decision from the owner's phone (the capabilities `login` and
  `decide`: `seat.login-challenge`, `seat.login`, `seat.challenge`,
  `seat.decide`) when the seat origin is configured: the owner-local file
  `ataniq/owner-local/seat-origin` in the configuration folder, holding
  `https://` and a lower-case domain name, read once at start. Each login and
  each decision, a deny included, is a passkey assertion with user
  verification over a challenge the daemon draws from its own record of the
  card (and only for a decision whose record fits the journal's 8 KiB; one
  that would not is refused `record-too-large` before the phone is asked), kept in memory for 5 minutes and one use by the seat that asked (at
  most 32 decision and 16 login challenges; a restart drops them), verified
  against a key on `owner/keys.log` that is not revoked and of a kind the
  verifier knows, and the seat origin. A login belongs to no project, so the
  scratch settings' `"kinds"` apply when a decision's challenge is asked and
  when the decision is made, not at a login. The key is checked
  again right before the decision is journaled, so a revoke at the desk that
  returned first wins. A phone decision is journaled as confirmed by passkey
  with the assertion's evidence (a decision record confirmed by passkey that
  denies and carries sign-offs is refused `decision-invalid`), needs no
  activity at the desk, and goes through the day's limit as at the desk (an
  approve past it is held, a deny never). The highest sign counter is kept,
  and one that does not grow is reported as a possible copy, not refused; two
  verifications at once are compared in turn. When `owner/keys.log` has no
  room left for counter records (some four thousand raises, shared with
  rejected pairings), the daemon's log says so once per key and the counter
  is kept in memory until a restart; a phone's synced passkey, which reports
  0, needs none. Without an origin, or with a file
  that is refused or holds no canonical origin, the gate serves pairing and
  the reads only, as before. The start line names the origin and what the gate
  serves, or why it serves pairing and the reads only. Scratch state and the
  STAND-IN door only; unqualified. See `docs/lead-daemon.md`.
- `ataniq-seat gate-init --identity DIR` makes the seat's own key for the seat
  gate: `cert.pem` and `key.pem` in DIR, the key with mode 0600, DIR made with
  mode 0700 when it is missing. It prints one line, the key's fingerprint (64
  lower-case hex digits) for the gate's pin list, and nothing else. It never
  overwrites: an existing key file, or a folder that others can write, is
  refused and nothing is written.
- `ataniq-seat` can relay pairing to the daemon through the seat gate, with
  `--gate HOST:PORT`, `--gate-pin-file PATH` and `--identity DIR`, given all
  three or none. The pin file holds the gate key's fingerprint, exactly one,
  64 lower-case hex digits; it must be a regular file, not a link, of at most
  1 KiB, that group and other cannot write. `--identity` is the folder
  `ataniq-seat gate-init` wrote. The link uses pinned-key TLS at both ends and
  redials when it drops; a wrong pin never connects. While the link is down
  the phone is told `daemon_unavailable`; a code the daemon refused is
  `code_refused`, and any other refusal is `daemon_error`. The pairing code is
  never printed. Without the three flags pairing answers `daemon_unavailable`,
  as before. The seat hands the daemon at most 6 pairings in 11 minutes from
  all clients together, besides 5 tries per client in 15 minutes; a pairing
  past it is answered `rate_limited`. The gate does not count refused
  pairings against the seat, so strangers cannot shut out the owner's logins,
  reads and decisions with them; the bound keeps what strangers can make the
  seat send (the daemon's log lines, tries at an open code) small. Its cost:
  strangers who spend it keep the owner's own pairing on the phone waiting
  while they keep it up, never the desk.
- The daemon built with the owner channel's tag can serve the seat gate, the
  link of the phone's seat app, with `ataniqd run --owner-channel --seat-gate
  ADDR`. ADDR is one IP address of the host and a port; a host name, a wildcard,
  multicast or broadcast address and a zero port are refused. The gate is TLS
  1.3 with pinned keys: `ataniqd seat-gate init` makes the gate's key in
  `owner/gate/` of the state folder and prints its fingerprint, and the seat
  keys it lets in are pinned in `owner/gate/seat-pins` (mode 0600, one
  fingerprint per line, at most 4), which `ataniqd seat-gate pins` lists and the
  daemon reads at start. It serves the pairing call and the reads of the cards
  in frames of up to 257 KiB, so the largest card fits. With the seat origin
  configured it also serves a login and a decision from the phone, and without
  one it serves only the pairing call and the reads and decides nothing (see
  the entry on the login and the decision). A seat whose key is not pinned
  never reaches the service. A seat refused 16 times within 10 minutes for what
  it sent is answered `too-many-refusals` until those refusals age out; a
  refused pairing, which the seat relays for anyone who reaches its pairing
  page, is not counted, so a stranger cannot shut the owner's seat out with
  wrong codes. At start one line
  gives the address and the gate's key fingerprint, never a pin. Without the
  flag nothing listens on the network. Provisional and unqualified, for scratch
  state only. See `docs/lead-daemon.md`.
- The phone's pages of `ataniq-seat` update by themselves. The card list
  reloads when the set of waiting cards changes (at most once every 20 seconds,
  never over typed text), and a Card page, which never reloads by itself, says
  "This card changed or was decided elsewhere. Look again." and disables
  Approve, Deny and their controls when its card was decided elsewhere or
  changed. A status line says "Not live" when the page cannot be kept current,
  "Not live: the desk is out of reach" while the link to the desk fails, and
  "Session ended. Log in again." when the session is gone. The seat keeps one
  long call, `seat.wait` (capability `watch`), at the gate for the whole seat,
  and each page asks the seat, never the gate: more tabs add no call of the
  gate. A poll does not extend a session's idle time, and a stale Approve is
  still refused by the seat and the daemon; the page only withdraws the offer
  sooner. The seat's reads now share 20 calls of the gate in 80 seconds (the
  long call has 6), and a front proxy for the seat must allow a held request of
  up to 25 seconds on `/api/watch` (read timeout above 30 seconds, buffering
  off). A new card that comes in through the daemon's door shows up within
  about 30 seconds. See "Live refresh" in docs/seat-gate.md.
- `ataniq-seat` has a login page, `/login/`, for a phone with a passkey paired
  at the desk. The seat asks the daemon through the seat gate for a login
  challenge and its allow-list, recomputes the challenge from the gate's pin
  before the phone is asked, and keeps it with the browser that asked; the
  phone signs it with user verification, and the daemon verifies the
  assertion. A login starts a session: a `__Host-seat` cookie (Secure,
  HttpOnly, SameSite=Strict) holding a fresh 256-bit value kept server-side,
  ended after 30 minutes idle, 12 hours at most, or by `POST /api/logout`; the
  Log out button goes to the login page only when the seat answered the
  logout with its own acknowledgement (no redirect is followed), and
  otherwise says "Logout not confirmed" and stays. Login
  challenges are limited to 10 per client in 15 minutes and 8 a minute in all.
  The seat counts every call it sends the gate, by kind, over 80 seconds, and
  keeps each kind to its room there: pings 6, pairings and logins 12 (6
  logins), reads 26, decisions 16 (8 decisions), which make the gate's 60 a
  minute; a call without room is not sent and the phone says the desk is busy.
  A decision's challenge is asked only with room for the decision too, kept
  for that one challenge, so a decision the phone signed is never refused for
  the gate's rate, from any session of the passkey. A login challenge is
  likewise asked only with room for its login, so the owner's login is never
  refused as busy after the passkey; strangers who draw login challenges
  can still use up the room for challenges, the owner's too, for up to 5
  minutes at a time, and with it the room for pairings.
  A login belongs to no project and to no card: it proves that the phone holds
  a paired key of a kind the daemon knows, and decides nothing. The login
  page, and the Card page when it offers a decision, alone allow
  `publickey-credentials-get`, to the seat's own origin. A gate that has the
  seat origin serves the login; a gate without one answers that the desk does
  not take phone logins.
- The seat gate guide and design now describe the phone's notices. A notice is
  a push to the Home Screen app that says "N waiting", sent by the notifier
  (`ataniq-seat-notify`) when the count of waiting cards rises above what was
  last told, with no page of the seat polling in the last 60 seconds, at most
  once in 2 minutes when the count does not rise, at most 30 a day, and never
  while the seat is not live; it shows nothing of a card, has no action and a
  tap opens the card list. The guide ("Notices" in docs/seat-gate.md) gives the
  steps to turn notices on at the phone (Add to Home Screen, open it from there,
  Enable notices, allow), to stop them and to test with `send-test`, the status
  texts, and troubleshooting rows; the design ("Notices" in
  docs/design/seat-gate.md) gives the protocol bounds, the service worker's
  rules, the content security policy's `manifest-src` and `worker-src`, the
  Trusted Types policy `seat-sw` for the service worker's registration, the
  notifier's egress and limits, the privacy cost (Apple's push service sees
  the timing and size of each push) and what a taken-over seat or notifier can
  do. Both say that the seat reaches no network address but the gate's, and, for
  notices, the notifier's local socket. Notices are built, not deployed and not
  tried on a phone.
- The seat can now turn notices on from the phone. When `ataniq-seat` runs
  with `--notify-socket` (a notifier that also takes subscriptions), the card
  list shows a Notices section with Enable notices and Stop notices buttons and
  a status line: notices work only from the Home Screen app on iPhone, so the
  page says to add it to the Home Screen, open it from there and tap Enable.
  The tap asks the phone's permission, registers a service worker (`/sw.js`)
  and hands the notifier the phone's push subscription through
  `POST /api/push/subscribe`; Stop notices drops it through
  `POST /api/push/unsubscribe` (the subscription is named by the SHA-256 of its
  address), and `POST /api/push/info` gives the push key. These calls need a
  session and are limited to 6 a minute for a credential. The seat serves a web
  app manifest (`/manifest.webmanifest`, the Home Screen app opens on
  `/cards/`) and its icons. A notice shows only "N waiting", or "Cards are
  waiting" for anything else, has no buttons and carries nothing of a card, and
  a tap on it opens the card list. The content security policy gains
  `manifest-src 'self'` and `worker-src 'self'`. Without `--notify-socket`
  these routes answer 404 and the pages show nothing about notices.
- `ataniq-seat-notify` (command `cmd/ataniq-seat-notify`, static, the standard
  library and packages `webpush` and `seatnotice` only) is the notifier of the
  seat's notices: the one unit that holds the VAPID key and the push
  subscriptions and talks to a push service. `vapid-init --key PATH` makes a
  new key file of mode 0600, never overwriting, and prints the public key
  only. `run` serves the seatnotice protocol on a Unix socket (mode 0660) to
  one user, the seat's, looked up once at the start and checked by the
  kernel's peer credentials; it keeps at most 4 subscriptions in a strict,
  atomically written file of mode 0600, accepts only endpoints on the hosts
  of `--push-hosts` (exactly `web.push.apple.com` by default, https and port
  443), sends `{"n":N}` with the topic `waiting` to each in turn, drops a
  subscription the push service says is gone, and sends at most 30 pushes in
  any hour. It logs fixed text and counts, never an endpoint or a key.
  `send-test --socket PATH N` is the owner's one test push, run as the seat
  user.
- Add `docs/seat-gate.md`, the operator guide of the phone approval path, for
  the scratch build with the owner channel's tag: what runs on the lead host and
  on the authority host, the keys of both ends (`ataniqd seat-gate init|pins`,
  `ataniq-seat gate-init`) and the pin file on each side, the owner-local origin
  file on both hosts, the firewall rule (one gate port, from the seat host only)
  and the reverse proxy rules (original Host kept, `Origin` and
  `Sec-Fetch-Site` untouched, the client-address header overwritten on every
  request, no caching, no redirects), rotation of a seat key, the gate key, the
  origin and a passkey, with what breaks when the order is wrong, pairing,
  login and the approve or deny of a card with a fresh passkey, the credential
  kinds and the accepted-kinds policy, what the STAND-IN banner and "scratch
  only" mean, the known limits and a troubleshooting table of the refusals the
  app shows. `docs/lead-daemon.md` no longer says the daemon has no network
  listener: the seat gate is its one, only with `--owner-channel --seat-gate`,
  and the accepted-kinds policy is applied, as the guide now says. Provisional
  and unqualified, for scratch state only.
- The seat's pairing page, once it shows the eight words and they match,
  also shows a fixed line, "When the desk has confirmed these words, log in:",
  with a "Log in" link to the login page. The phone is not told when the desk
  confirms, so the page does not redirect by itself. The line and link are not
  shown before the words, on a failure or when the words do not match.
- `owner.show`, on the owner connection and over the seat gate, marks a card
  whose decision is journaled and not yet taken by the door with
  `"on_its_way": true` (left out when false), so that a phone whose answer to
  a decision was lost can tell a decision on its way from none by reading the
  card again.

### Changed

- The intake no longer lets a lead choose a converter or a path in the owner's
  process. `ataniq-intake review` reads each commit as the raw object the lead
  wrote (`git rev-list` and `git cat-file`, not `git log`) and parses the
  headers itself, so git never converts a message from the charset that the
  commit's own `encoding` header names. A commit with an `encoding` header other
  than UTF-8 (`utf8` and any case of `UTF-8` pass) is refused, with its id and
  the value escaped, and so is a commit object whose headers are not in the form
  git writes (exit status 1; the lead commits the branch again). Commit text
  that is not valid UTF-8 is still shown escaped. A header or subject over
  32 KiB, a commit over 64 KiB, or commits over 8 KiB each on average are a
  limit error. A header of many continuation lines is parsed in time linear in
  its size, and the call's time limit and context are checked between the
  commits that are parsed. The `gitenv` package no longer allows the `git log`
  subcommand at all, so no owner-side command can convert a message.
  `ataniq-intake fetch` names the source of the fetch to the owner's git as a
  `file://` URL (a `%` in the path is written `%25`; a path with `@[` in it
  cannot be passed so, as git changes it, and a template whose `serve.repository`
  holds one is refused when it is loaded), so git never reads a
  bundle file at the template's `serve.repository` path itself and always starts
  the sandboxed upload-pack, also for a bundle that appears at the path after
  the checks. As a second layer it refuses a template whose `serve.repository`
  path exists on the host (a regular file, a symlink, any folder, or a path that
  cannot be checked), before the measure runs and again before git starts; a
  path that does not exist passes, as does the clone's own path while it is a
  real folder (a clone that was replaced by a symlink or a file in between is a
  hostile tree, exit status 1). The refusal's hint says that the path exists or
  cannot be checked and that the mirror was not changed, which holds for both
  checks. The `qualify-mirror` report gets the fact `repository_on_host` in
  `s16-fetch.clone`. See `docs/lead-intake.md` and
  `docs/qualification-lead-mirror.md`.
- The owner channel (tagged build only) now says why it refuses a merge whose
  feature has a commit with an `encoding` header other than UTF-8: the request
  is still refused `request-invalid` with no card, but the reply the lead reads
  and the request's status carry the line "a commit declares an encoding other
  than UTF-8" instead of "the host could not review the merge". The line is
  fixed and repeats neither the commit's id nor the header's value; the lead
  commits the branch again in UTF-8. See `docs/lead-daemon.md`.
- The seat's card page asks the decision guard too (read-only, nothing is
  logged): while decisions are paused on the authority host a pending card
  shows "Decisions are paused on this host." and no Approve or Deny form
  instead of buttons that every tap would refuse. The card stays readable;
  the refusal of a challenge and of a decision, pairing, login and the reads
  are unchanged.
- Tighten the supervisor, approval and security design pages. A nomination from
  a remote supervisory agent names a request that already exists in an instance
  and supplies no part of the card or of what is approved, and no agent text
  appears on a card in the first version; a card that is not decided expires
  and the request stays as it was. Each instance assigns and fences a remote
  supervisory agent alone, by a port credential and a client class the instance
  binds. The session that reads lead transcripts is never the session that
  acts, enforced by client identity in the instance, and the instance records
  what was sent to a provider. The idea that no grantee holds a signing key is marked as a
  proposal, and the joint request to Qargi as a request. Specification only;
  nothing is implemented.

### Fixed

- Pairing a phone refuses a credential id of 1024 bytes, which WebAuthn does
  not allow and the assertion verifier refuses: the owner wire and the list of
  deciding keys now take at most 1023 bytes, as the verifier does, so no
  credential is paired that could never approve.
- The scratch pass of the tagged build (`make ownerchannel-build`) numbers the
  cards of its stand-in door from the time of day and past the highest number
  its journal holds for the day, not from 1 on every start, so that a restart
  on the same state folder no longer makes a card with the id of one that was
  decided, which could not be decided itself.
- The seat's notices back off exponentially after a failed call to the notifier
  (a minute, then 2, 4, 8, 16 and 30 minutes, ended by a call the notifier
  took) and count only the calls the notifier answered, a count taken or a
  refusal with a code such as `rate_limited`, toward the 30 a day. A notifier
  that is down for half an hour no longer uses up the day's notices; calls that
  got no answer are held to 200 a day. Before, every call counted and a fixed
  minute's wait spent the 30 in half an hour.
- The seat does not send the phone a notice, a minute after the Cards page is
  closed, for cards the owner already saw on it: the count a live poll found is
  taken as seen and raises the count last announced to at least it. A card that
  arrives after the last poll still brings its notice.
- The notifier's `notify` call has its own deadline of 15 seconds on both sides
  (`seatnotice` `NotifyDeadline`), where `info`, `subscribe` and `unsubscribe`
  keep 2: a push to the phone may take up to 5 seconds, with up to four
  subscriptions, and a call cut at 2 seconds was counted as failed after the
  push service had accepted the message, so the seat sent it again a minute
  later. The notifier bounds all the pushes of one notify to 12 seconds, and the
  seat's own bound on the call is 20 seconds, so the client's deadline ends a
  slow call.
- The authority host's README and DEPLOY.md no longer say that a notifier that
  cannot start fails the switch's reload: the unit is `Type=simple`, so the
  restart succeeds once the process is forked, the health check is the seat's,
  and the switch ends `ok` while systemd restarts the notifier every 5
  seconds. They say how the owner sees it (`systemctl status`, the journal, the
  missing socket, `send-test`, the page's Enable notices failing) and what to
  do. The design document's limits also say what a taken-over seat can do to
  the notifier within its host policy: subscribe its own push-host endpoints up
  to the four places, replace or remove the owner's subscription, and cause up
  to 30 pushes an hour.
- Tapping a notice from the seat opens the Cards list also before the service
  worker controls any page: the worker looks at uncontrolled windows too,
  navigates one before it focuses it (a worker cannot navigate a page it does
  not control, and focusing first could use up the tap's permission to open a
  window) and otherwise opens the list in a window of its own. It still takes
  no control of pages and handles no requests.

### Security

- The notifier's unit runs in a group of its own, `seat-notify`, not in the
  seat's group, so the notifier, the one unit with egress, cannot reach the
  seat's socket in `/run/seat` (and so cannot send the seat a client address
  of its choosing). Its socket folder and socket belong to
  `seat-notify:seat-notify` (0750 and 0660), and the seat's unit joins that
  group with `SupplementaryGroups=seat-notify`, so the group must exist on the
  host before the seat's release is switched to (the README's setup makes it,
  with the seat's user as a member and Caddy not). Tests hold that the
  notifier's unit names no group `seat` and the seat's names `seat-notify`.
- The seat's content security policy pins the Trusted Types policy names with
  `trusted-types seat-sw`, the one policy `push.js` makes to register the
  service worker, with no `default` and no `allow-duplicates`, so a script that
  runs on the origin cannot make a policy of its own. A test holds that every
  policy any script creates is named, and no other.

## [0.0.12] - 2026-11-20

### Added

- Add the console's approvals client for the daemon: `ataniq-console --daemon DIR`
  shows the daemon's approvals when the daemon serves the owner channel. It lists
  the daemon's cards, opens one, reads a path list or a patch larger than one
  response in pages, sends the owner's decision once and shows the outcome the
  daemon gives, and reads and sets the daily limit. The cockpit's approval
  controls and the approvals view follow what the daemon's hello lists. A
  release daemon has no owner channel, so no approval is possible with it: the
  console then says "no owner channel in this build". A lost connection drops
  what was typed and decides nothing, and a decision that got no answer is
  never sent again until the card is opened again. `--no-bell` now also works
  with `--daemon`.
- Add the daemon's side of the owner connection, in a build with the
  `ataniq_ownerchannel` tag only: `ataniqd run --owner-channel` registers the
  `owner.*` operations of the console's approvals through the client protocol's
  extension seam, on the same socket and the same protocol (`ataniq.client/1`).
  The place of the one connection that may decide goes to a console of the
  owner that names itself and has a controlling terminal, checked through an
  injected inspector (the real one reads the process with a pidfd); a second
  console is read-only, and a client with no terminal and a decision frame from
  any other connection are refused and counted. The flag is refused until the
  host's side of a card is built into the command. Release builds have no such
  flag and register no owner operation, and `hello` lists what it lists today.
  The connection that holds the place of the one that may decide is kept
  for up to ten minutes without a request (other connections keep the
  server's 30 seconds), so the place is not lost while the owner reads a card;
  a connection that is not the decider and sends more than 16 decision frames
  is closed, and the frames past the 16th are not journaled. The bound is per
  connection: a process of the same user can connect again.
- Add contract tests of the daemon's owner connection against the real service,
  journal and host adapter, in a build with the `ataniq_ownerchannel` tag only:
  every `owner.*` operation answered over the client protocol and read back
  through the wire package's decoders, the code each failure takes on the wire
  (a connection that is not the decider, a door that cannot be reached, a
  service that stopped), the decision of a stopped service delivered once by the
  next daemon, and a second daemon that cannot open a journal the first holds.
  Nothing changes in a release build.
- Add end-to-end tests of the owner channel for a host with no seated lead, in
  a build with the `ataniq_ownerchannel` tag only: the console's approvals
  model, the console's client, the daemon with its owner connection, the
  service, the real journal, the host adapter and a temporary bare mirror in one
  test, with the stand-in for the planner's door and a fake verification suite.
  One request is followed from the file the lead drops to the ref that moves,
  and the cases that need no seat are run on it: a branch that moves or a
  request that is withdrawn with the card open, a target that moves after the
  decision, a decision used twice, expiry, a stop at each crash point and a
  restart with a held decision, the summary of a known change set and of 5,000
  paths read in pages, missing and surplus sign-offs, a wrong digest, epoch,
  revision or id, a merge made by the lead, restarts of the console and the
  daemon, a journal and a door that disagree, attributes in the tree, failed and
  cut verifications, and hostile commit headers. The confirm code is found in
  no place of the host or on the wire, and the plan token only on the card and
  in the journal's copy of the decision record. Cases that need a seated lead
  or the real door stay for step 2b. Nothing changes in a release build.
- Add the host adapter of the owner channel, in a build with the
  `ataniq_ownerchannel` tag only: the service's interfaces joined to the real
  merge builder, the intake (merge-mode review, summary, one ref transaction
  with the old value, no checkout and no hook), the journal in the daemon's
  state folder, and a verifier that keeps each run as a verification record.
  A merge the host built stays pinned under `refs/ataniq/pending/`, so the
  mirror's own maintenance cannot remove it or its parents; the adapter adds no
  maintenance. A request enters through a file-drop collector that exists for
  the scratch pass only: a request file in a private folder, refused before
  anything is built when it is not a request or its feature name is outside the
  grammar, with a reply file beside it as the only reply this build writes.
  `ataniqd run --owner-channel` now builds the host's side of a card from
  `owner/scratch.json` in the state folder, over a stand-in for the planner's
  door that keeps nothing across a restart. It is provisional and unqualified,
  and no suite runner is installed yet, so the flag is still refused until one
  is. Release builds contain none of it.
- The intake can review a merge the host built, in a new merge mode of the
  `internal/intake` package: the base is the target's tip, the tip is the
  merge under a pin in `refs/ataniq/pending/`, and `Integrate` moves the target
  from the one to the other and writes no other ref. It adds a fuller summary
  for the owner's approval card (binary by content, forced-text line counts
  with renames off, new bytes, and lists of binary files, symbolic links, mode
  changes and submodules), an `odd-path` flag for paths the matcher cannot read
  safely, a check of the repository's `info/attributes` before each diff of a
  merge, and a digest of the execution-config rule set. No command uses it yet,
  and the lead-branch review is unchanged.
- Add `make test-ownerchannel`, which runs the tests of code behind the
  `ataniq_ownerchannel` build tag, alone and together with `ataniq_canary`, as
  a third CI job, and a guard in `tests/` that keeps that tag out of release
  builds: tagged files only in the daemon, its command and the host adapter,
  no command depending on the owner channel's service, journal, host adapter
  or stand-in without the tag, no module used only with the tag, and a
  workflow that names the target and never the tag.
- The intake's verification has a merge mode, for the merge the host builds
  under `refs/ataniq/pending/`: the request and the stored record carry the
  merge and the base (the target's tip) it was built against, the verification
  script refuses to run a gate unless the fetched commit is a merge of two
  parents whose first is the base (status 93), and `Integrate` of a merge
  counts only merge-mode records of that merge on that base. Records of a lead
  branch are unchanged and still read. No command uses it yet.
- The inject fence's result line now carries the shape of the screen it read,
  numbers and flags only, no text, after the failed conditions: `screen WxH
  alt B cursor X,Y last-row N` (the size, the alternate-screen flag, the
  cursor, and the last row that holds anything). When the screen is not one the recogniser knows, the line says
  `composer not read` instead of `composer false empty false ...`, which read
  as a composer that holds text. A `not-now` on a live claude now says whether
  the screen was on the alternate screen and where the cursor was. The
  recogniser's rules and fixtures are unchanged.
- The holder's counters gain `alt_screen_on` and `alt_screen_off`, the times
  the emulator entered and left the alternate screen. They are listed in the
  status answer, on the `exit` event and in `final.json` with the other
  counters. `alt_screen_on` above zero says the agent drew with a fullscreen
  renderer; both at zero says it drew on the main screen, which the inject
  fence never reads. The session carries them in its own counters, so the
  final record and the `exit` event hold them even though the pane is where
  they are counted.

### Changed

- The host adapter of the owner channel (tagged build only) now verifies the
  merge it builds in the merge mode of verification: the record names the
  merge as the tip, the target's tip it was built on as the base and the pin
  under `refs/ataniq/pending/` that keeps it alive, instead of a made-up lead
  ref, and only such a record counts for the approval. A lead-mode record of
  the same commit, or a merge record on another base, is no evidence, and an
  approval with no counting record is not applied, with a notice that says so
  instead of a moved ref. `ataniqd run --owner-channel` now has a real suite
  runner (the intake's verification in the sandbox template, run through the
  pin): `owner/scratch.json` gains the keys `sandbox` (the template file) and
  `work` (the runs' folder), both under a scratch root and outside the state
  folder, and the daemon refuses the flag without them. Building the runner
  starts nothing; a sandbox starts when a request is verified.
- The owner-channel guides (daemon, console, intake) now say, case by case,
  which of the plan's cases the end-to-end test ran on the stand-in, which it ran
  in part, and which need a seated lead or the real door, in place of "to be
  confirmed". They also state where the confirm code and the plan token are, that
  the verification sandbox was never run for real, and that an interrupted
  request is answered request-invalid. The reason for keeping the sandbox
  template out of the state folder is corrected in the intake guide.
- Correct the docs on the owner channel: the release console contains the
  client side of it and only a release daemon has none (README, architecture,
  lead daemon and terminal console guides), and the list of what ran on a
  stand-in puts the coverage of OC3, OC13, OC28 and OC29 where it is.
- The tagged daemon's scratch guard (`ataniqd run --owner-channel`) now also
  refuses a drop folder that is, lies inside or contains a default state or
  runtime folder or the state folder (with its `owner/` folder), a sandbox
  template inside the drop folder, the mirror or the work folder, and a work
  folder that is, lies inside or contains the drop folder. The reason given for
  keeping the template out of the state folder is corrected in the guide.
- The guides now describe the owner channel of the tagged daemon: release builds contain no owner channel, the tag `ataniq_ownerchannel` and `make test-ownerchannel`, the daemon flag `--owner-channel` with the scratch settings (`door`, `roots`, `sandbox`, `work`) and the STAND-IN banner, and the console, which shows the daemon's approvals only when the daemon's `hello` lists the owner operations. A list says which cases ran on a stand-in and which wait for a seated lead, to be confirmed against the end-to-end test. None of it is qualified. The console guide also says that `--no-bell` works with `--daemon`, and the intake guide lists the `odd-path` flag and says that merge mode covers the review as well as the verification.
- `ataniq-canary check-inputs` now counts the holder's two sockets
  (`attach.sock` and `control.sock` in the runtime folder) in the trial of the
  spec, as the holder does. An inputs file whose `never_mounted` list had 60 or
  61 entries was accepted by `check-inputs` and then refused by the holder at
  its first step (`mount_substrings: more than 64 entries`); it is now refused
  by `check-inputs`. This is in a build with the `ataniq_canary` tag only.
- `ataniq-canary check-inputs` (and `profile-digest`, which runs it first) now
  refuses what the holder refuses at its first step, `validate-config`, so that
  the owner's step 8 catches it and not step 11. It runs the holder's own trial
  of the profile and the spec on the inputs file (`sandboxstart.TrialValidate`,
  the code the holder runs), with the agent command line, environment and
  pinned digest of the config, and for the runtime `claude` it requires
  `sources.managed_marker`, which the holder requires too, and a
  managed-settings file that holds that text, which only assertion 8 inside
  the sandbox checks, after the launch, so that this is earlier than the
  holder. An inputs file without the key, as the run
  kit's prepare script wrote it, was accepted by step 8 and refused by the
  holder, which then ended the unit at once. A refusal names the field and
  never a value or a path. `docs/canary-slice.md` lists what it checks and
  shows the key. A new test derives the keys the holder requires from its own
  trial and fails when `check-inputs` accepts a file without one. This is in a
  build with the `ataniq_canary` tag only.
- Fix the attended canary run kit's texts after passes A and B. Step 5 of pass B
  now asks for `confirmed` only when the account used for the sandbox login
  lists that login as its own revocable entry, or a separate throwaway account is
  used (pass B run 1 showed Claude Code logins listed as Unknown rows), and step
  23 says how to identify the login and accepts `cannot-identify: <what you see>`
  as a finding. Step 20 prints the review's `Digest:` and `Tip:` lines and asks
  `integrate succeeded` up to three times. The clean-up chain no longer
  overwrites the first proof of the stop between the epochs (the files it writes that
  already exist get the suffix `-chain`). The preflight and the checklists list the daemon at step 10
  and say why. `docs/canary-slice.md` records what pass B showed.
- Bound the attended canary run's wait for the daemon. Each ask of the daemon's
  status is cut off after 5 seconds by `timeout(1)`, so a socket that accepts
  and never answers no longer holds each ask for about 10 seconds, and a wait
  ends after its 60 seconds plus one ask, about 65 seconds at most. Step 14 no
  longer says the ticket was taken when the ticket result names no file. The
  three variables that shorten the wait are read by the test entry only, and the
  preflight checks that `timeout` is on `PATH`.
- `canary-prepare.sh --pass B` now puts `CLAUDE_CODE_NO_FLICKER=1` in the live
  agent's environment beside `DISABLE_AUTOUPDATER=1`. It selects claude's
  fullscreen (alternate-screen) renderer, the only one the screen recogniser
  has fixtures for; without it claude chooses the renderer per process and the
  first pass B drew on the main screen, where the fence answered `not-now`.
  The preflight of a live root now requires both names in `agent.env` and gives
  a FIX naming the one that is missing. The environment is part of the profile
  digest, so a root prepared earlier needs a new root and a new pin. The kit's
  README, the checklist and `docs/canary-slice.md` say so, and
  `docs/lead-injection.md` says that every recorded claude screen is from the
  fullscreen renderer. Step 22 prints the two alternate-screen counters from
  `final.json`, and step 16 names `alt_screen_on` as the thing the lead reads;
  `alt_screen_on` above zero in the final record is what confirms the
  renderer choice, which is likely the cause and not yet confirmed by a run.
- Make the attended canary run easier on the owner, without the script ever
  answering for him. A step that waits for something he starts or stops in
  another terminal (the daemon at steps 10 and 26, the console's ticket at step
  14, the listeners at steps 6 and 24) now asks for it every second for up to 60
  seconds instead of failing at once. Step 26 says when the daemon still answers
  or a root still exists and asks again, up to 5 more times, before it fails.
  `canary-prepare.sh` writes `answers.hint`, suggested paths that the run shows
  as "(Enter for: PATH)" at its four path prompts and takes for an empty line (a
  typed path wins; no word such as `yes` or `read` is ever a hint), and
  `CHECKLIST.txt`, one page with the real paths and what each prompt expects;
  `--template-review`, `--unit-report` and `--plan-summary` name the files to
  suggest. A wrong file is refused before it is recorded and asked again up to
  3 more times: a qualify-mirror report where the template's review is asked
  for, or a report of another template. The new `canary-preflight.sh --root DIR`
  is a read-only look before the run: one line per check, `ok:` or `FIX:` with
  the command to type, and `READY` with the three things to type or `NOT READY`.
  The guide is `qualification/canary/run/README.md`.
- Let the owner carry on in pass B of the attended canary run when the fence
  answers `not-now` having written nothing: step 17 now takes the same path as
  a refusal and pass A's first epoch (the owner clears the pane and pastes the
  message himself). Step 16 ends with the owner's checks of the pane (the empty
  composer, no dialog, the last row reading the mode the config expects with no
  notice, then `Ctrl+\` and no key or mouse for 3 seconds), and step 14 says what
  the window size means to the fence. Step 15 tells the owner how to carry the
  login URL out of the pane, accepts `logged-in` or `failed`, and lists changed
  files even when the folder was empty before. Step 6 lists the listeners once
  more before it fails, step 23 names the login by its time and warns that a
  wrong row ends the lead's own session, and step 26 also looks for this
  runtime's token and code shapes. Step 25 now counts the changes of the real
  config folder, which the owner's own sessions write, and judges only the files
  of the login's kind at the top of the folder. The preflight checks for `ss`
  and prints the pass the root was made for.
- Tell the owner of the attended canary run two things the console and the unit
  need. At the paste step the script, the page and the guide now say to give the
  session pane the focus first (select it and press Enter): a paste while the
  console has the focus itself is dropped without a word, and the first Enter
  only moves the focus. Between the two epochs of pass A the script now also
  reverts the unit with `systemctl --user revert`, so that the second start does
  not load the `MemoryMax` drop-in of the first. The guide lists three limits it
  does not remove: the script cannot see that the first epoch's console is
  closed, step 12 may read the waiver before the holder has written it, and a
  stop may leave no final record.
- Prepare pass B of the attended canary run the way pass A is prepared:
  `canary-prepare.sh --pass B --claude PATH [--model NAME]` copies the tested
  claude (one regular file, never a link) to `ROOT/agent-install/claude` after
  its `--version`, run with an empty environment, names 2.1.325, and writes a
  live config (`agent.argv` the executable itself, `agent.env`
  `DISABLE_AUTOUPDATER=1`, `footer_mode` `manual`), the inputs file with the
  terminal values, and a pin computed last, after the environment is in place.
  It also writes `netcheck.sh`, which the owner runs by hand to check DNS,
  HTTPS and `claude --version` in the sandbox's shape and under the unit's
  limits, and a pass B `CHECKLIST.txt`. The preflight checks a pass B root's
  claude copy, version, `DISABLE_AUTOUPDATER` and footer mode, and
  `ataniq-canary show` prints the names of `agent.env`, never a value. The
  README gains "The set-up of pass B".
- Change step 14 of the attended canary run so that the owner is not racing the
  30 seconds of the attach ticket. The script now prints the exact console
  command, with its real folder and ticket file, before it mints; the owner
  starts the console first (it waits for a ticket) and presses Enter, and only
  then does the script mint, check that the ticket went to the file it printed,
  and watch that file. The old question whether the used ticket was refused is
  gone, because the console empties the file and the second console never
  presents the ticket: in the first epoch the owner now starts the console once
  more in a fourth terminal, sees that it does not attach and says "waiting for
  a ticket", and the script reads that the ticket file is empty and that the
  holder's event log shows no second attach. The owner is told to close the
  first epoch's console before the second epoch, because a console left open
  takes the next ticket. The page, the preflight's READY text and the guide say
  the same.
- Correct the terminals the attended canary run's page and its preflight name:
  the daemon stays in front of its terminal until Ctrl-C at step 26, so the
  owner needs four, T1 for the script, T2 for the daemon, T3 for the console
  and T4 for the second console of step 14 and the integrate command of
  step 20. `CHECKLIST.txt`, the preflight's READY text, the run's own prompts at
  steps 10 and 14 and the guide now agree.
- Make the attended canary run say why a holder ended at its start. The holder
  reports a refused start on its standard error, which is the unit's journal;
  the event log holds only a code. Step 11 now prints the last 40 lines of the
  journal (`journalctl --user --unit UNIT --since` the first start) before it
  fails because the unit is not active or the role is not starting, and step 22
  keeps up to 500 lines of it in the evidence (`out/22-e1-unit-journal.out`,
  with the epoch in its name).
- The canary run script's step 14 mints a read-only viewer ticket in the second
  epoch of pass A and keeps the writer ticket in the first. A writer's attach
  resizes the session to the console's pane, and the screen the stand-in draws
  once is recognised by the fence only at its recorded size, so at most window
  sizes the second epoch's inject ended `not-now, not-ready`. The owner only
  watches in the second epoch. The message text the script prints to compare is
  now between two marker lines with no prefix (text copied from the screen
  carried the prefix and the stand-in found no token), and the guide, the
  checklist and step 14 say the first epoch's window limits (a paste is dropped
  below 100 by 30), that a first-epoch refusal by the fence is expected, and that
  pasta may write two lines on the agent's pane. This is in a build with the
  `ataniq_canary` tag only.

### Fixed

- The console's owner client asks the daemon again when the owner leaves the
  approvals view and opens it again, after an answer that the daemon has no
  owner channel, so a daemon restarted with `--owner-channel` is found without
  restarting the console. Between those actions it still remembers the answer
  and does not dial for each reading.
- The tagged daemon's `owner/scratch.json` now also refuses a repeated key that
  differs only in case (`drop` and `Drop`), which the decoder takes for the
  same key.
- The file-drop collector of the tagged daemon now answers a request that a
  stop left taken but never handled: on its first scan after the start, a
  request in the `collected` folder with no reply that neither the service nor
  the door knows gets one `request-invalid` reply asking for a new request id,
  instead of waiting for an answer that never came. A reply that exists is never
  written over, and the request is not submitted again.
- The tagged daemon's `owner/scratch.json` now refuses a key that appears twice
  in one object, as its documentation said; the decoder used to keep the last
  value without a word.
- The tagged daemon's host adapter now tells a lead that a verification could
  not run, not that its gates failed, when the verification script ended with
  one of its own statuses 90 to 93 (the pin moved, the fetch or the checkout
  failed, or the commit is not a merge on the base). The run is still kept as
  a record and is no pass.
- Fix the review findings of the host adapter of the owner channel (builds with
  the tag `ataniq_ownerchannel` only). A second request file for an id that was
  taken is set aside in the `collected` folder and never answered, so it no
  longer takes the only reply file of the first request. A change with an odd
  path now makes a card that flags the path (the new flag kind `odd-path`, which
  needs a sign-off) instead of a silent refusal. The refusal codes
  `feature-name`, `feature-moved`, `record-too-large` and `binding-mismatch` of
  the intake reach the lead's reply instead of `request-invalid`. `Apply` says
  `not-applied` where nothing was written (the repository's attributes, a ref
  lock held by another writer). `ataniqd run --owner-channel` now refuses, with
  the configuration's exit code, a state folder that is, lies in or holds the
  account's default state or runtime folder, a scratch root of that kind, and a
  mirror that is not under a scratch root; `owner/scratch.json` must carry
  `"door": "stand-in"` and `"roots"`; and the daemon prints "owner channel:
  STAND-IN door, scratch state: no real approval" at start.
- `ataniqd canary start` now refuses, before it changes anything, when the
  holder's state folder or the folder of the role lock
  (`<state root>/roles/<project>`) is missing or not private, as it already
  did for the holder's runtime folder. Each has its own fixed refusal text and
  the path goes to the daemon's log only. Before, the start answered
  `starting` for a unit that ended at once, and the reason was in the journal
  alone. This is in a build with the `ataniq_canary` tag only.
- Refuse, at `ataniq-canary show` and `check-inputs`, a live canary agent with
  `inject` true whose `agent.footer_mode` is not `manual` or `auto`, the
  screen recogniser's names of the mode, so that the footer's text (`manual
  mode on`, or the old sample `sample mode on`) is caught before the message
  is spent instead of ending every inject `not-now`. A live agent's
  `agent.argv[0]` must also be a file under `/ataniq/agent/` that exists as a
  regular file in `sources.agent_install` (no wrapper). This is in a build with
  the `ataniq_canary` tag only.
- Fix `canary-prepare.sh` with the real tagged binaries, which it could not
  finish. It now copies the probe to `bin/ataniq-probe` in the root (mode
  0700, as it copies pasta) and the inputs file names that copy as
  `executables.probe`: the default `--bin`, `build/canary` of the checkout, is
  in `never_mounted`, so the holder's validate step refused it as a bind
  source. Step 9 of `canary-run.sh` compares the probe copy with the built
  probe, as it compares the stand-in. `ataniq-canary profile-digest` and
  `check-inputs` read the lead's copy of the managed settings once
  provisioning has made it, and before that, when prepare asks for the digest,
  the file `provision.managed_settings` names, which provisioning copies; a
  missing marker is refused in both cases. Before, they failed with
  `sources.managed_settings cannot be read: its folder cannot be opened`. A
  prepare that fails after it made the root now ends by saying how to remove
  the half-made root by hand; it deletes nothing. The second replay screen is
  now the recorded `collapsed-paste-footer-c`, which the holder reads as a
  submitted paste; `-a` carries a damaged title that reads as a busy agent, so
  the second epoch's fence ended "not submitted". The Go change is in a build
  with the `ataniq_canary` tag only.
- `ataniq-canary provision` now makes the folder of the lead's role lock,
  `<state root>/roles/<project>` (and `<state root>/roles` above it), with mode
  0700, owned by the caller, checked like the other folders and reported as
  `made folder` or `kept folder`. The holder takes its role lock with an open
  that makes the file and not its folder, so on a provisioned root it refused
  at its first start with `--role-lock cannot be taken as the role lock: no
  such file or directory` and the unit ended at once. The folder must be empty
  when a run keeps it, so a lock left by an earlier holder is refused as a
  leftover; remove `<state root>/roles/<project>` with the other folders when
  you provision again. New tests start the holder from a tree that
  provisioning made, with no folder made by hand. This is in a build with the
  `ataniq_canary` tag only.
- Fix `canary-prepare.sh`, `canary-reset.sh` and `canary-preflight.sh` run by
  their bare name from their own folder (`sh canary-preflight.sh`), which failed
  with `cd: canary-preflight.sh: Not a directory`. They now find their folder
  with no fork when `$0` holds no slash, and in `/` for `/name`.
- Fix two details of the attended canary run kit. In the second epoch the run
  now prints the console command with `--viewer`, matching the read-only ticket
  it mints. Step 12's wait no longer takes an empty or failed answer from
  `systemctl` for the unit's end: it asks again within the same asks. The
  first-time prepare message for a non-empty root no longer gives a delete
  command for a folder that does not carry the prepare mark.
- Fix the attended canary run's set-up for the guard hook's marker. The holder
  refuses a claude start without `sources.managed_marker` and its assertion 8
  searches the managed-settings file for that text, but `canary-prepare.sh`
  wrote neither, so step 11 would end with the holder exiting at once and the
  step saying only that the unit was not active. Prepare now writes a
  managed-settings file that names the guard hook, `/ataniq/qargi/guard-hook`,
  as its PreToolUse hook command, and `sources.managed_marker` `guard-hook` in
  the inputs file; the hash the inputs file records is that of the file as
  written. `canary-preflight.sh` runs `ataniq-canary check-inputs` and looks for
  the marker (and for it in the managed settings), and says to use a fresh
  root when the inputs file is from an earlier prepare. The guide's example of
  the inputs file and the slice's gain the key.
- Fix the findings of the advisor review of the pass B run kit. Step 17 asks
  again (up to three times) on an empty answer instead of ending the pass after
  the login is spent, the dry run names the word `pasted`, and the pass B
  checklist now agrees with the run's prompts at steps 16, 17, 25 and 26 and
  with prepare's order (mirror qualification, then `netcheck.sh`). Step 25 takes
  only a credential file as proof that the canary wrote a login (not the state
  file), compares against the canary's own folder as it is at step 25 (also when
  step 15 left no manifest), and, when no login was completed, asks about a
  difference instead of counting it as a finding. The preflight of a live root says FIX
  when `agent.argv` has no `--model` (and prepare's note no longer says to
  prepare the same root again), and asks for `ss` only for a live root.
  `netcheck.sh` binds resolved's upstream resolv.conf only when the host's file
  is the local stub, as the holder does. AGENTS.md and CLAUDE.md name
  `netcheck.sh` as run only by the owner's hand. The README and the slice guide
  say that `show` prints the names of the agent's environment.
- Reword the message of the attended canary run so that a live agent writes the
  value only: the file `canary-token.txt` in the top folder of the repository
  holds exactly one line, the value after the label on the next line, then a
  line feed. The `canary-token: ` line stays for the stand-in and the daemon's
  admission. When the gate of step 20 fails, the script now also prints the
  first 3 lines the file holds, so that the wrong reading is seen; the gate
  itself is unchanged.
- Run kit, pass B: the checklist and the printed next steps of
  `canary-prepare.sh --pass B` now tell the owner to run `qualify-mirror` for
  the new root (the commands with its paths) or to give the preflight
  `--mirror-report`, since the preflight wants that root's report. They say how
  to add a model when `--model` was not given; step 15 asks for a no when no
  model argument is shown. `netcheck.sh` binds `/etc/ssl`,
  `/etc/ca-certificates`, `/etc/nsswitch.conf` and `/lib64` only where the host
  has them. The dry text of step 9 names the check that `argv[0]` is under
  `/ataniq/agent`.
- Fix the findings of the review of the run script's pass B fixes. Step 16's
  question also takes `go-on` (the fence then answers not-now and the owner
  pastes the message), and any other answer ends the pass with the reason.
  Step 15 asks again until `logged-in` or `failed`. Step 25 counts a changed
  login file as a finding only when its new hash is one the canary's own config
  folder holds; any other change becomes a question to the owner and the lead,
  and a new `projects/-work-*` path (the sandbox's working folder) is always a
  finding. Step 20's display of the token file opens the file once, checks the
  opened file, is bounded and timed, and never follows a symlink or waits on a
  FIFO. Step 23 prints the login time in local time too, as about. Step 26 looks
  for `code=` only in the form of a URL query.
- Fix step 25 of pass B of the attended canary run: the owner's question about
  a changed login file now reads the owner's answer (it read the next line of
  the changes file), the file must match the canary's own file under the same
  name, a change is a finding without a question when the canary's own login
  wrote no file of its kind in its own folder, and the result line names the
  files the owner explained. Step 20 no longer opens a file at the filesystem
  root when the lead's folder cannot be resolved. The README names `go-on` at
  step 16 and the new judgement of step 25.
- Correct two fix lines of `canary-preflight.sh`. The line for a stale profile
  digest pin now also runs `ataniq-canary check-inputs`, as `canary-prepare.sh`
  does after it pins. The line for a root that is not prepared names a fresh
  `--root` when the folder already holds files, which prepare refuses; for an
  empty or missing folder it still names the same root.
- The canary run script's step 12 now waits for the holder's second write of
  `holder.json` (the epoch named and `sandbox_started` true), for up to 90
  seconds, or until the unit is no longer active, and prints the unit's journal
  before it fails. A quick Enter could read the file between the holder's two
  writes and fail the pass. This is in a build with the `ataniq_canary` tag only.
- Fix the attended canary run's step 26 so that an end of input (Ctrl-D, or a
  terminal that hangs up) at one of its Enters still records a failure when a
  daemon still answers or a root still exists, as it did before the step began
  to ask again. A missing key no longer hides either.
- The canary stand-in agent now gives its git the `GIT_CONFIG_GLOBAL` of its own
  environment (a new `GitConfigGlobal` field of `standin.Config`, filled by
  `ataniq-canary-standin` from the environment; it is the only variable besides
  `HOME` that git gets). The sandbox names the identity file that provisioning
  wrote with that variable, and the stand-in had dropped it, so inside the
  sandbox its commit failed with `unable to auto-detect email address` (the
  second epoch's `result.txt` said `failed: git commit`) and the pass could not
  show a commit. New tests lay the world out as the sandbox does: a repository
  with no identity of its own, an empty home, and the identity only in the file
  the variable names. This is in a build with the `ataniq_canary` tag only.
- The lead unit no longer sets `NoNewPrivileges`. With it, the command that
  pasta runs in its user namespace has no `CAP_SETUID`, so the nested
  bubblewrap could not set up its uid map and the sandbox start was refused.
  Bubblewrap sets no-new-privs on the agent it execs, as observed with
  bubblewrap 0.13.1; no probe assertion checks that yet, and a later one
  should. The holder, pasta and the probe's pass-through step now run without
  no-new-privs (they are Ataniq's own code and distro programs that are not
  set-uid).

## [0.0.11] - 2026-11-19

### Added

- The provisional terminal console has an approvals view. `g` opens it from
  console focus (never from session focus, where every key goes to the
  session), and Enter on the pending gate in the right pane opens the oldest
  waiting card. The view lists the waiting cards, the recent decisions and the
  standing rules, shows a card with its plan, diff summary, flagged paths and
  evidence, and opens the full patch in a pager. `L` in the list opens the
  daily card limit of the project under the cursor. A decision is made only on
  the card: an approval needs a code typed from the card's title, a denial
  needs no code; while a field is open every key goes to the field, and Esc
  goes back one step at a time. The pending gate, the timeline (asked,
  decided, applied) and the status line (waiting cards and the age of the
  oldest) follow the cards. When you return
  after a while the console shows a short summary of what happened while you
  were away, and rings the terminal's bell for a card that arrives while you
  are away; `--no-bell` turns the bell off. In this release only `--demo` has
  cards: they are sample cards, the header says "sample cards: a decision
  changes nothing", and a decision on one changes nothing outside the console.
  No approval is possible in a release build: without `--demo` the approvals
  view says "no owner channel in this build". The view is provisional and
  claims no qualification.
- The terminal console guide now describes the approvals view, the card and its
  confirm step, the daily limit's screen, the arrival summary and the bell, and
  presence, and lists plainly what is a sample and what is not qualified. No
  approval is possible in a release build, the sample cards change nothing, and
  the daemon view is read-only.
- The provisional terminal console can show the daemon's leads:
  `ataniq-console --daemon DIR`, where DIR is the folder that holds the
  daemon's socket, shows the projects with their lead and coordinators and
  each one's state, and asks the daemon again every few seconds. The view is
  read-only: every control stays unavailable with its reason, and there is no
  session terminal in it. With no daemon, a slow one or one that speaks
  another protocol, it shows that plainly with the next step in place of the
  leads, and keeps asking. `--daemon` cannot be combined with `--demo`,
  `--attach` or `--return-key`. The view is provisional and is not a
  qualification.
- Add four subcommands to `ataniq-canary`, the provisioning command of the
  canary slice, which exists only in a build with the `ataniq_canary` tag:
  `show --config CONFIG` prints, as `key=value` lines, the names, numbers and
  paths of the config that the attended run script needs (the role, the layout
  role, the unit, both roots, the holder's folders, the evidence file, the
  limits, the agent kind and arguments, the mirror, the lead's home and tree,
  the sandbox inputs path and the sources provisioning makes) and never the
  agent's environment, the git identity or the profile digest; `check-inputs
  --config CONFIG --inputs FILE` checks the sandbox inputs file against the
  config and names the field that differs, never its value; `fields --file
  FILE` prints every value of one JSON object as a sorted `path=value` line,
  with a string that is not plain ASCII printed quoted; `scrub-screen --file
  FILE` replaces the screen text in a copy of the holder's final record by its
  SHA-256 and prints the hash, never the text. The first three change nothing
  on the host, and the last rewrites only the file it is given.
- Add the canary slice, one short attended session that joins the parts built
  side by side: `ataniqd run --canary CONFIG` serves the one throwaway lead of
  its config and `ataniqd canary define|start|ticket|inject|stop` drive it, the
  daemon starts a holder in a transient user unit with memory, swap and task
  limits, `ataniq-holder --canary` starts the lead sandbox with the waiver of
  assertion 10 (`assertion 10 waived: canary slice, no qualification record`,
  the text in `holder.json` and the daemon's evidence, a code in the holder's event log), a
  stand-in agent receives one injected message through the fence, and one commit
  comes back through `ataniq-intake`. `ataniq-canary` provisions the folders and
  `qualification/canary/run/canary-run.sh` is the attended run. Every result of
  the message spends the epoch's one message. It is not a qualification, passes
  no case and is not the week-long canary lead: its result is a list of facts,
  and a real run is the owner's act. Canary mode exists only in a build with
  the `ataniq_canary` tag and under `--canary`, so release builds do not
  contain it: they have no such flag or command, and their holder answers
  `inject` with `disabled`. It accepts only the project prefix `throwaway-`,
  which is now reserved, so a daemon that defines real leads must refuse a
  project that carries it, and only the three gates of the binary, the place
  (roots that are not the defaults, with a marker file) and the invocation let
  the waiver or the injection open. While tagged code exists the whole suite is
  `make test` and then `make test-canary`. The guide is `docs/canary-slice.md`.
- Add canary mode to the lead holder, in a build with the `ataniq_canary` tag
  only: `ataniq-holder --canary --sandbox-inputs FILE` starts the agent through
  the start sequence of the lead sandbox with no controlling terminal, writes
  the waiver of assertion 10 into `holder.json` and the event log, and shows the
  OSC 7501 counters in its status; `--inject` opens injection through the
  control socket and `--expected-mode` names the footer mode a delivery needs.
  A start the sequence refuses exits with status 4 and leaves no agent and no
  `holder.json`. `ataniq-holder --version` prints the name and the version, and
  in a tagged build the tag. Without the tag the holder is unchanged apart from
  `--version`: the four flags are unknown and it hosts a scratch agent only.
  Canary mode also refuses `--inject` without a non-empty `--expected-mode`, and
  a `--runtime`, `--runtime-version`, `--tree`, `--state-dir` or `--runtime-dir`
  that does not match the sandbox inputs and the lead's layout; it starts the
  plan's first process in `/`; and it makes its `lead-has-run` mark only just
  before that process starts, so a start that fails earlier leaves none.
- Add `ataniq-canary profile-digest --config CONFIG --inputs FILE` to the
  canary slice's command, which exists only in a build with the
  `ataniq_canary` tag. It prints the sandbox profile digest the holder will
  compute for the config and the inputs file, as one line of 64 lower-case hex
  digits, so the owner can pin it in `holder.profile_digest` before the first
  start; the holder refuses a start whose digest is not the pin, so a wrong
  pin fails the real start at step 12. It refuses a file that is not the
  config's `holder.sandbox_inputs`, the file the holder reads (the resolved
  paths are compared), checks the file against the config as `check-inputs`
  does, computes the digest with the holder's own code, starts and writes
  nothing, and prints no environment value and no path of its own (a refusal
  to read the file repeats the path given to `--inputs`, as `check-inputs`
  does).
- Add two helper scripts to the canary run kit, in
  `qualification/canary/run/`. `canary-prepare.sh [--root DIR] [--dry]` writes
  the set-up of pass A under a new root (default `ataniq-canary-a` in the cache
  folder): the roots, a throwaway mirror, the config, the sandbox inputs, the
  replay screens and the stand-in copy, and it pins `holder.profile_digest`
  with `ataniq-canary profile-digest`. `canary-reset.sh --root DIR [--dry]`
  deletes only `ROOT/state` and `ROOT/runtime` of a prepared root after the
  owner types `reset` on a terminal, refuses while an `ataniq-*` unit is loaded
  or an `ataniqd` or `ataniq-holder` of the root runs, and makes the two roots
  and the mirror again. Both are run only by the owner's hand, and neither
  starts a unit, a daemon, a sandbox or an agent; `--dry` prints the plan and
  writes nothing.
- The run script now reads the facts of steps 1, 2, 3, 8, 12 and 20 itself,
  where the lead used to type `yes`, and fails the step when the fact is false.
  Step 1 fails on an open Qargi run of the checkout or a loaded `ataniq-*`
  unit, step 2 unless the two fact reports passed, step 3 unless HEAD is the
  commit of `develop` and no tracked file has a change, and steps 8, 12 and 20
  unless the mirror lists the upstream branch, `holder.json` says the sandbox
  started with the pinned profile version and digest, and the upstream branch
  is at the lead's commit. When it cannot read a fact (no `qargi`, a list it
  does not know, an open run whose `repo.path` cannot be read) it asks the
  lead as before and says so in the log. The `--self-test` entry gains
  `open-runs`, `unread-runs`, `list-scan`, `loaded-units`, `tracked-changes`,
  `unit-facts`, `plan-facts`, `holder-start`, `upstream-id` and `lead-id`.
- Add the kit of the attended canary run. `make canary-build` runs doctor and
  builds, with the `ataniq_canary` tag, into `build/canary/` (ignored) the
  binaries the run uses (`ataniqd`, `ataniq-holder`, `ataniq-canary`,
  `ataniq-canary-standin`, `ataniq-console`, `ataniq-intake`, `ataniq-probe`;
  the stand-in and the probe static) and runs none of them; it is the one target
  that builds binaries with the tag, and no release and no CI job uses it.
  `qualification/canary/run/canary-run.sh --pass A|B --config CONFIG [--dry]
  [--evidence DIR]` is the run script, a POSIX shell script that starts a real
  unit, sandbox and agent and is run only by the owner's hand with the lead
  present. It prints each of the 26 steps with what it does, the expected
  result and the gate it serves, waits for Enter before every step that runs
  anything (the start, the read-back of the unit's limits and the balancing of
  the memory limit are one step with one key), never answers a prompt, and
  records each of the owner's own acts with the answer and the time. `--dry`
  prints everything, runs no command and needs no binary and no config;
  `--self-test NAME [VALUE...]` is the test entry, which gives sample values to
  one of the script's own functions, prints its answer and starts nothing. The
  evidence goes to a dated folder of mode 0700 with a manifest of names, sizes,
  times and hashes. A failure runs the clean-up chain: in pass B steps 22, 24,
  25 and 26 from step 6 on, and 21 and 23 as well from step 15 on; in pass A
  steps 22 and 26 from step 11 on. `qualification/canary/run/README.md` says
  what each pass needs beforehand, with a filled example of the config and of
  the sandbox inputs file, what the evidence folder holds, and the undo by
  hand. `tests/canary_runkit_test.go` checks the target, the `AGENTS.md` lines
  and the script, which it runs with `--dry` and `--self-test` only, over stubs
  that must not be called.
- The lead holder's session has the critical section an injection fence needs:
  it holds the input lock for a whole function, holds writer input in the order
  it came and delivers it afterwards (unless a write inside the fence failed,
  which breaks the input like any failed write and refuses the held input),
  applies the agent's output only when the fence says so (at most 4 MiB is
  held, counted in `held_output_full`; the reader waits for room and drops
  nothing, and the end of the fence applies the backlog for at most 250 ms and
  leaves the rest to one goroutine, in order), answers the OSC strings the
  console pane does not know through handlers the holder installs, and shows the
  fence the screen as text with its faint runs, the parser and mode state, and
  the time since the screen last changed. Nothing in a release build calls it.
  The session's input lock and output reader were reworked in every build,
  release holders included: with no fence the reader applies each slice as it
  did, a failed write breaks the input as before, the pty host starts the agent
  as before unless a caller asks otherwise, and the session's counters gain
  `held_output_full` (always 0 without a fence). No release code path uses the
  fence, so nothing a release's callers see is meant to change, but the lock and
  the reader are new code in those builds.
- Add `make test-canary` and a second CI job, `test-canary`, for the tests of
  code behind the build tag `ataniq_canary`, which compiles canary mode. The
  target runs doctor, then the tests with the tag over every package that holds
  a Go file whose build constraint names it, found at run time from every form
  of constraint line Go builds with the tag and skipping the folders `./...`
  skips, and over `./tests/`. `make test` stays untagged and does not build that
  code, so while tagged code exists the whole suite is `make test` and then
  `make test-canary`. The job runs the target after the same checkout, bootstrap
  and doctor steps, has read-only permissions and keeps or uploads nothing. No
  release and no other target builds with the tag. `tests/canary_tag_test.go`
  holds the line: reading every folder but `.git`, the top-level `build` and a
  nested module inside a folder `./...` skips (so a module the build uses, such
  as a directory replacement, is read), a file whose constraint names the tag
  lies only under the paths set for it and in no folder `./...` skips
  (`testdata`, a dot or an underscore), every file that names the tag in a
  constraint does so in a `//go:build` line that the go command applies (a plus
  build line alone is refused, and the header is not read past code that follows
  a block comment), and every file of a package that exists only with the tag
  carries a `//go:build` line that needs it, each constraint read as the go
  command reads it; the tag is named only in the recipes of `test-canary` and
  `canary-build` in the `Makefile`, which names those two targets nowhere else
  and includes no other file, and nowhere under `.github/` or `scripts/`;
  without the tag no command depends on those packages and `ataniqd` depends on
  nothing under `internal/inject`; tagged code uses no module that untagged code
  does not; and no file under `.github/` names `canary-build` or the tag, and no
  run line there names `qualification/canary/`, no workflow uses a local action
  outside `.github/`, also when it is written in a flow mapping or a block
  scalar, while the `test-canary` job runs the make target, uses only
  `actions/checkout` and `actions/setup-go`, has no `if` or `continue-on-error`,
  holds only listed keys, as `test.yml` holds only listed top-level keys (so
  that no `env`, `shell`, `defaults` or `working-directory` changes what the
  target does or whether it runs), and is written without flow style, complex or
  merge keys, anchors, aliases or tags. The keys of the workflow files are read
  the same quoted or not and with white space before the colon.
- Add memory, swap and task limits to the lead unit specification
  (`leadunit.Limits`, `Spec.Limits`). A specification with limits starts its
  unit with `MemoryMax=`, `MemorySwapMax=` and `TasksMax=` set in the start
  call; one without limits is unchanged. The values come from configuration and
  are held to bounds (memory 256 MiB to 64 GiB, swap 0 to 64 GiB where 0 means
  no swap, tasks 16 to 65,536). The in-memory manager records them, and the
  lifecycle's new optional `Options.Limits` function gives the limits of a role
  at each launch; the start checks them with `Limits.Validate` before the
  registry changes and refuses limits outside the bounds like a preflight
  refusal.
  `leadunit-qualify` starts its unit with limits from its flags
  (`--memory-max`, `--swap-max`, `--tasks-max`, `--memory-lowered`; a memory or
  swap size must be a whole number of 4096-byte pages), reads them back from
  `systemctl --user show` and the control group files, lowers the memory limit
  once, checks that the runtime folders hold the unit's drop-in folder while it
  runs and that nothing is left after the stop; it has not been run.
- Add the message and the result to the control wire of the lead holder: an
  `inject` request may carry a `message_id` and a `text`, both or neither and on
  no other operation, and an ok response may carry an `inject` result with a
  closed outcome, reason and written amount. The holder still answers `inject`
  with `disabled`; the lead injection guide describes the format.

### Changed

- Owner-side git reads now ignore attributes from any tree for diffs, logs and
  merges: the pinned git environment sets the attribute source to the empty
  tree for `diff`, `diff-tree`, `log` and `merge-tree`, so a `.gitattributes`
  a lead committed can no longer mark a file as binary in a diff or change
  how a merge joins two sides. `log` now gets `--no-ext-diff` and
  `--no-textconv` as `diff` does, so a patch in a log starts no textconv
  program named in the repository's config. The environment also accepts
  `merge-tree` in one form only (`--write-tree`, the output flags
  `--name-only`, `--no-messages` and `-z`, `--end-of-options` and two full
  object ids, so no option can change what is merged), and `hash-object` in
  the one form that writes a commit, for a merge built by the host, and gains
  a check that refuses a repository whose own `info/attributes` is not empty,
  since git reads that file whatever the attribute source is. Provisional:
  shown by tests on the installed git only, and not part of any
  qualification.
- Let the client protocol package carry extension operations that the program
  serving it registers. A request may carry `params`, one JSON object; `hello`
  lists the extension operations after `hello` and `status` and says
  `mutations: true` only when a registered extension changes something, and the
  package gains a `Call` method for them. No release build registers one, so
  `hello` still lists two operations and says `mutations: false`.
- Change the lead sandbox proposal to revision 4 of the lead-hosting design. It
  is still a proposal that awaits qualification and the owner's decision on the
  profile; nothing here is qualified, safe or supported, and nothing uses it
  yet. The layout: every lead has the folder of its working Qargi records
  (`<state>/leads/<role>/qargi`, always bound read-write, at an inside path the
  inputs give) and four parent folders, `/ataniq/requests`, `/ataniq/mailbox`,
  `/ataniq/mail` and `/coord`, which are only bound folders; the git identity is
  bound as the folder that holds it, at `/ataniq/git`; the profile version is 4.
  There are eleven start-up assertions: assertion 11 looks at the four parent
  folders and that no coordinator's tree or home is visible, and assertion 7 is
  checked on both sides. Rule B1 of the design is applied to the checks: they
  walk by handle without following links, from the state root the caller owns
  or, for a source outside it, from the root of the file system. A bind source
  Ataniq supplies now reaches bubblewrap as a descriptor (`--bind-fd`,
  `--ro-bind-fd`): the pass-through step, `ataniq-probe pass-fds`, walks to it
  by handle (`--walk-dir FD ROOT REL`, `--walk-file FD ROOT REL`), and a walk it
  refuses is exit 96 before bubblewrap starts. The step now takes at most 128
  descriptors in all, no longer 8 files. A row of the host (`/usr`, the `/etc`
  files other than `resolv.conf`) is still bound by path. Whether bubblewrap
  mounts the object behind a descriptor is a qualification item, and the harness
  takes a bubblewrap release of 0.10.0 as its assumed minimum. In the harness
  configuration `git_identity_file` is now `git_identity_dir`, a folder that
  holds the file `config` and nothing else, and `qargi_records_inside` is
  required; the evidence files have format 3 (format 2 added the walks and the
  descriptors of the bind sources, format 3 the facts of case S21). The harness
  gains the opt-in case S21, planted bind paths: at every path the start walk
  looks at (the mount points and the tree's `.git` folder) it plants a symbolic
  link to a path outside and then an entry of the wrong type, runs the checks of
  a start, records whether the start was refused, by which check and with which
  problem and path, puts the original entry back and looks at the result, in its
  own step, `planted-bind-paths`, before the probe spec. It never launches (a
  run whose only case is S21 skips the launch phase), and it needs `--run`,
  `coordinator_reviewed` and the new configuration key
  `scratch_folders_disposable`, the statement that the folders under the state
  root are disposable scratch folders and not a live lead's; a dry run does
  nothing for it and says so. Its results are `planted-paths-refused`,
  `planted-paths-refused-other-runtime` (the other runtime's start, by the walk
  alone, at the paths in folders the configuration names) and
  `planted-paths-restored`, each ok, failed or not-checked; its facts are
  `planted_paths` in `summary.json` (evidence format 3). It is made from
  outside, as a stand-in for a lead that plants from inside. `AGENTS.md` names
  the qualification build, `make qualification-leadsandbox-build`.

## [0.0.10] - 2026-11-17

### Added

- Add `ataniq-holder`, the per-agent holder process: one process for one
  hosted agent. It owns the agent's terminal (the PTY master and the emulator
  that mirrors its screen), the attach and control sockets, the event log and
  the final record, takes the role lock, and writes a state file (`holder.json`)
  before it starts the agent. The agent's environment is exactly the `--env`
  list and nothing of the holder's own. It refuses to run without `--scratch`
  (exit 2), because it launches no sandbox, so it hosts only a scratch agent
  (the lead sandbox proposal is built beside it, unqualified, and not joined to
  it); it also refuses to start when `dev.tty.legacy_tiocsti` is not 0, when a
  signal the agent needs is ignored, or when the state or runtime folder is not
  a private directory of the user. SIGTERM, SIGINT, SIGQUIT, SIGUSR1 and
  SIGUSR2 stop it with a final record, and the record of an earlier epoch is
  kept as `final.json.previous`. A second holder for a held role exits 3 and
  changes nothing of the first. It is provisional and unqualified, and hosts no
  real lead; `ataniq-scratch` starts it. It is built with the Go runtime's
  cgroup-aware `GOMAXPROCS` turned off (`containermaxprocs=0`), so it keeps no
  descriptor of the cgroup's `cpu.max` open and its `GOMAXPROCS` does not follow
  a cgroup CPU quota.
- Add `ataniq-intake`, a provisional owner command for the reviewed intake of
  a managed lead's work through the exchange mirror, a bare repository in the
  state folder that is the only way out of a lead. `init` creates the mirror,
  `fetch` brings a lead's branches into it, `branches` lists them, `review`
  shows the change and lists under "Needs your sign-off" each path that needs
  its own approval, with its flag kind (and, with `--records`, the gates of
  the verification records of the tip). The kinds are `exec-config` (a path in
  the execution-config set), `symlink`, `submodule`, `aliased` (a changed path
  in a folder that a symbolic link with an execution-config name stands for)
  and `history-only` (a path of one of those kinds in some commit of the
  branch that the net change does not show, such as one added and removed
  again; it still enters the history). `verify` runs
  gates in a sandbox and stores the result in the records folder, and
  `integrate` moves an upstream branch to a reviewed, verified tip,
  fast-forward only. The sign-off is typed as arguments (`--accept-change`,
  and one `--accept-path` for each flagged path); the command never asks a
  question. Everything a lead wrote is shown escaped and labelled "unverified
  lead data". The same `--path-rule` list must be given to `review` and to
  `integrate`. The command does not touch a working checkout, which gets the
  commits by its own fetch from the mirror. No sandbox is shipped or
  qualified: `fetch` and `verify` run the commands of a template file that the
  owner writes, and refuse without a usable one. A verification pass is
  evidence, not proof, and after the sign-off the code runs as the owner like
  any merged code. See [the lead intake guide](https://github.com/rett/ataniq/blob/master/docs/lead-intake.md).
- Add `ataniq-probe`, a static helper command of the lead sandbox proposal. It
  is unqualified, runs on Linux only (elsewhere it builds and exits with a
  message), and only the opt-in lead sandbox qualification harness launches it:
  no holder and no daemon uses it. It has two modes. `ataniq-probe --spec PATH
  --report-fd N -- AGENT ARGV...` runs the inside checks of the proposal, writes
  exactly one report line to descriptor N (and nothing else to it: the holder
  takes that line as its signal and fails the start on any further byte), and
  exits 97 without starting the agent when the report does not allow a start.
  Otherwise it gives the agent a new session with descriptor 0 as its
  controlling terminal when that is a terminal, makes every descriptor above 2
  close-on-exec so the exec closes it, and executes the agent with the
  environment as Go reads it (os.Environ: a name that appears twice is passed on
  once, with its first value, and an entry without `=` as it is). A usage error
  or any failure to read the spec, write the report, get the terminal or execute
  the agent is exit 98. The agent path is checked first, before the report is
  written, to be an executable regular file, otherwise it is exit 98 with no
  report; a file that the kernel then refuses to execute is exit 98 after a good
  report, which a holder cannot tell from an agent that exited 98. `ataniq-probe
  pass-fds [--read FD=PATH]... [--write FD=PATH]... -- COMMAND ARGV...` runs on
  the host between pasta and bubblewrap, because pasta closes the descriptors it
  inherits: it takes descriptor numbers in decimal digits without a leading
  zero, opens up to 8 files (read-only regular files, or write-only appending
  regular files and FIFOs, never created or truncated, links not followed; every
  path must lie in folders only the holder can write, as the checks on a path
  are not atomic with the open), places each at exactly its number (a FIFO that
  no process has open for reading is refused at once and does not wait), makes
  every other descriptor above 2 close-on-exec and executes the command with the
  environment as Go reads it, as above; any error is exit 98 and nothing is
  executed. Both modes refuse (exit 98, one line) a number that is one of the Go
  runtime's own descriptors, which it holds when a standard stream was
  non-blocking at start: a target number in the pass-through mode, the report
  descriptor in the inside mode. Like `ataniq-holder`, it is built with the Go
  runtime's cgroup-aware `GOMAXPROCS` turned off, so the runtime holds no
  descriptor of the cgroup's `cpu.max` at a number the caller may use.
- Add `ataniq-scratch`, a development launcher that hosts a scratch agent (no
  project, no lead role, a disposable home) in a holder, in a transient systemd
  user unit or as a direct child with `--direct`, and stands in for the daemon
  to issue attach tickets over the holder's control socket. `start`, `ticket`,
  `status`, `release-writer` and `stop` are its subcommands. `start` takes the
  agent as an absolute path, because the holder does no `PATH` search, and
  refuses any other with exit status 2. It is provisional and unqualified, and
  not for a real lead.
- Add `ataniqd`, a provisional and unqualified daemon skeleton. It is
  read-only: it starts, stops and manages no unit and defines no lead, and no
  flag changes that. `ataniqd run [--state-dir DIR] [--runtime-dir DIR]` (state
  defaults to `$XDG_STATE_HOME/ataniq`, else `$HOME/.local/state/ataniq`;
  runtime to `$XDG_RUNTIME_DIR/ataniq`, with no default and no fallback to a
  shared folder when `XDG_RUNTIME_DIR` is unset) refuses to run as root,
  creates the state folder with mode 0700 and refuses one that is not the
  caller's or is open to group or others, takes `daemon.lock` there (a second
  daemon exits with its own code and names the lock as held, with the pid in
  the file shown as a hint, not as proof), takes a second lock,
  `daemon.sock.lock` in the runtime folder, opens the registry journal in
  `registry/` (a corrupt one stops the daemon and nothing is repaired),
  reconciles once, removes a stale socket only once it holds both locks, and
  serves `hello` and `status` on `daemon.sock` until SIGTERM or SIGINT. The
  runtime folder lock keeps two daemons with different state folders and one
  runtime folder from taking each other's socket: the second exits with code 17
  and says that another daemon serves that folder, with the pid in the lock
  shown as a hint. It is refused before it opens its registry, so it has
  reconciled nothing and written nothing to its journal. A socket path that is
  too long for a Unix socket is refused before the runtime folder or the lock
  file is made. A socket or lock file that a crashed daemon left does not block
  the next start. At shutdown it stops accepting, waits for the connections for
  a bounded time, closes the listener (which removes the socket) under the
  runtime folder lock, closes the registry, releases the runtime folder lock
  and releases the daemon lock last;
  when the server does not end in that time it exits with code 19, says what is
  left and closes the listener; the registry and both locks are left to the end
  of the process. It never stops a lead or any unit. The reconcile reads the
  units and may write the registry's journal, the states stopped, ended or
  unknown with their proof or reason and the outcomes adopted or abandoned of
  launch intents, and, once it has acted on every role of a registry whose
  journal was cut when it was opened, the acknowledgement of that cut, which
  is a record of its own kind in the journal; it starts, stops and signals
  nothing. A cut that was acknowledged shows no more in `status`; a cut that
  stays unacknowledged (the manager did not answer for a role, or the
  reconcile stopped first) shows as the reconcile not completed, and the next
  start acts on it again. When systemd cannot be
  asked (also when the registry has no role to ask about), when any call to it
  failed during the reconcile, or when the reconcile ran out of time (also in
  its last step), the daemon still serves the roles as the registry has them,
  with the reconcile shown as not completed, which is also how an
  unacknowledged recovery of the registry shows, as the protocol has no field
  for the reason. An answer such as "not loaded" is not a failure. Reconcile
  runs at start only, not on a timer. Each start-up step that fails has its own
  exit code (10 to 18) and one line on standard error. The socket is mode 0600
  in a 0700 folder, and a peer is accepted only when its user id equals the
  daemon's, which does not tell one process of that user from another. `ataniqd
  status [--socket PATH] [--json]` prints one line per role (role, kind, state,
  reason, epoch, desired, manager, and for a coordinator its parent and
  instance) and one for the daemon, or the status result as JSON; every string
  from the socket is escaped, so a hostile one cannot act on the terminal. Only
  `run` takes SIGTERM and SIGINT as the request to stop; they end `status` at
  once. `status` exits 0 when the daemon answered, 20 when no daemon answers,
  21 when it refuses the user and 22 for an answer that is not valid or an
  error the daemon answered. The requested and the observed profile stay apart,
  and a field that was not observed is shown as not observed. The protocol has
  no place for the proof of a stopped or ended state or for the unit evidence,
  so `status` shows neither. `ataniqd version` prints the version, `0.0.0-dev`
  unless set with a linker flag, because the `VERSION` file cannot be embedded
  from the command's folder. Leads, coordinators, the holder, the sandbox and
  the console are not part of it, and nothing in it has run against systemd.
  The same change adds `leadunit-qualify`, an opt-in harness for the systemd
  unit manager that `ataniqd` uses, and the one new command that can start a
  unit. Without `--run` it prints its plan and touches nothing. With `--run
  --state-dir DIR` it starts one transient user unit,
  `ataniq-qualify-<random>.service`, and one bound to it,
  `ataniq-qualify-<random>-child.service`, never under the name of a role,
  checks the manager against them, prints one JSON report and cleans its units
  up. It is run by hand: no test and no make target runs it, and no run of it
  is recorded. See [the lead daemon guide](https://github.com/rett/ataniq/blob/master/docs/lead-daemon.md).
- `ataniq-console --attach DIR --ticket-file FILE [--viewer]` shows a live
  scratch session from a holder in the cockpit: one writer, one read-only
  viewer, no takeover. A console that waits for a ticket does not connect, so
  it does not touch the holder, and a refused ticket file shows its reason. It
  is provisional and unqualified, and for a scratch agent only.
- Add the `internal/inject` packages for fenced message injection into a
  terminal-hosted lead, as a library with no command using it yet. They
  classify a session as idle, working, blocked, ended or unknown for claude
  2.1.325 and codex 0.169 (also spelled 0.169.0) from OSC 7501 reports, window
  titles and screen recognisers built from recorded sessions; any other version
  is refused. The fence pastes a message only into a composer it reads as empty
  and idle, writes nothing while it sees an approval dialog, and presses Enter
  only when a second check after the paste finds the composer idle and holding
  the header, or showing a pasted-text marker that was not there before.
  Durable command states keep a command `uncertain`, and its lead's queue
  frozen, until an operator decides that it was delivered, or drops it, or
  sends it again as a new command; nothing retries. Message admission fixes
  the header, the senders and edges (never `owner`), the text and marker rules,
  and the caps of 16 messages and 64 KiB for a target's queue (a project lead
  or the supervisor), 6 a minute for a sender and 4 KiB for a text. It is
  provisional and unqualified, built from recorded screens of an earlier
  prototype and never run against a real agent: neither the `ataniqd` skeleton
  nor `ataniq-holder`, which are built beside it, uses it (the daemon has no
  queue and delivers nothing, and the holder answers an `inject` request with
  `disabled`), nothing reads delivery from the conversation file, and no live
  agent was used.
  See [lead injection](https://github.com/rett/ataniq/blob/master/docs/lead-injection.md).
- Add `docs/lead-sandbox.md`, a guide to the lead sandbox proposal: the launch
  plan, nested sandboxes under owner decision R17, the file-system view, the
  clone rules, the environment allowlist, network and DNS, the probe, the ten
  start-up assertions, symlink-safe reads, the profile digest and the open
  points. It is a proposal that awaits qualification and the owner's decision on
  the profile; nothing starts a sandbox in ordinary use, and no command uses it
  yet. Add the opt-in qualification harness `qualify` for the proposal, with its
  guide `docs/qualification-lead-sandbox.md`, and the target `make
  qualification-leadsandbox-build`, which runs the doctor and builds the harness
  and `ataniq-probe`, and starts no sandbox and launches nothing. Both are
  unqualified infrastructure: the harness records facts for a coordinator and
  says nothing about the sandbox being qualified, safe or supported.
- Add `qualify-mirror`, an opt-in harness that records what a real sandbox
  template does with a hostile lead clone: the fetch into the exchange mirror
  and the review of a lead branch, and, if the template has a verification
  section, two gates that probe it. It is run by hand with a config and a new
  output file, is not part of `make test` and is not built by any Makefile
  target. It works in a scratch state root and writes one JSON report of facts
  with no pass, supported or qualified field: a person reads the facts and
  decides. It qualifies no sandbox by itself. See
  [the lead mirror qualification manual](https://github.com/rett/ataniq/blob/master/docs/qualification-lead-mirror.md).

### Changed

- Link the lead guides from `README.md` and `docs/architecture.md`, which now
  name the lead injection guide, the lead intake guide and the two opt-in
  qualification manuals (lead sandbox, lead mirror) beside the holder, sandbox
  and daemon guides. The guides point at each other and no longer say that a
  holder or a daemon does not exist: each says what the others built, and that
  none of these parts calls another yet. `docs/lead-intake.md` adds that the
  owner's git reads a git bundle file found on the host at the template's
  `serve.repository` path, so that path must not exist on the host.
  `docs/lead-daemon.md` no longer says that the daemon's packages build on
  Linux only: the daemon runs on Linux only, and for another system `ataniqd`
  builds as a stub and the packages compile without their Linux files.
  The status notes of the two amendments of 2026-11-17 in `docs/design` no
  longer say that the scratch holder and attach client are being built and that
  no recogniser exists: they name what is built, and say that it is not joined
  and that nothing sets `ready`. No contract text changes.
  The maturity section of `README.md` describes the tree without naming a
  release; it named 0.0.8.
  `docs/terminal-console.md` says of `--attach` that the mode is not managed
  by the daemon, where it said that there is no daemon.
  Documentation only.
- Amend the runtime and client protocol contracts for a lead hosted as a
  terminal program (owner decision of 2026-11-17). Its `ready` state is an
  Ataniq observation of the hosted terminal, never a provider report: the
  holder runs for the current epoch, the stream is open, the runtime version is
  the pinned one, login is checked or says `login: not checked`, and the screen
  is an idle composer. The screen then gates each delivery and never proves
  health, authority or completion. Its attach stream is a ticketed terminal
  data plane, not a second command path: Ataniq admits no command, decision or
  grant from it. It has one writer, one viewer and no takeover, accepts a peer
  of the holder's own OS user only, and carries the stated same-user limit.
  The amendment is a specification. Beside it, `ataniq-holder`,
  `ataniq-scratch` and `ataniq-console --attach` build the attach stream for a
  scratch agent only, with tickets from a development stand-in and not from a
  typed command. Nothing sets `ready`: the holder reports the idle
  classification as `unknown` and does not use the screen recognisers of
  `internal/inject`. None of it is joined to the daemon, and none is qualified.
- Bound what the console's session pane keeps of a session's output, in the
  patched `x/vt`. A cell keeps at most 64 bytes of a grapheme cluster, cut at
  a character boundary; the rest is dropped and counted, and a megabyte of
  combining marks costs bounded memory and linear time. Only a fixed table
  of known terminal modes is recorded (the ones the emulator acts on, the ones
  the pane and console follow, and the ones a full-screen agent commonly sets);
  setting or resetting any other mode number is ignored and counted, a request
  for it is answered "not recognised", and setting 100 000 distinct numbers
  does not grow memory. A hyperlink whose URL is over 2 KiB or whose
  parameters are over 256 bytes is dropped and counted, and the text after it
  has no link; a screen (the main and the alternate each) keeps at most 256
  distinct live links, and text printed under a further link is drawn without
  it and counted; and the data of an OSC, DCS or APC string is cut at 64 KiB
  (it was 4 MiB), with the rest dropped and counted. The emulator exposes the
  counts of every cap it hit through `Counters`.
  Clearing or resetting the screen, switching the alternate screen and
  scrolling a whole region cost the lines they change and no longer every
  cell, so a program that does these in a loop (for example a full-screen
  program that clears the screen on every frame) no longer stalls the pane for
  seconds or minutes, and the pane feeds the emulator in slices of 4 KiB, so
  that a draw waits for one slice of output at most. Output that scrolls a
  region with left and right margins set can still take about a minute for
  64 KiB on the largest screen; see `third_party/patched/x-vt/NOTICE.md`.

## [0.0.9] - 2026-11-17

### Added

- Add `ataniq-console`, a provisional terminal console built on Bubble Tea.
  It is a fixture console, not a qualification: `ataniq-console --demo
  [--theme dark|light]` shows fictional, read-only projects, persistent leads,
  subagents, tasks and conversations, and without `--demo` it reports that the
  backend is unavailable. Dark is the default theme. Nothing typed reaches a
  process, and every control (approve, deny, full attach, send, interrupt,
  detach) is unavailable and listed with its reason under Ctrl+K; `a` says why
  full attach is unavailable. Live control, provider integration, use over SSH
  and terminal restoration after a startup error remain unqualified.
- Show the console as a cockpit in a window of 100x30 or more, on the alternate
  screen: three panes (projects and leads with a context block; a session
  block, an embedded session terminal and a focus bar; evidence and approvals
  with the attachment contract, the pending gate and the lead's binding), a
  timeline and a key bar. Below that size it shows single-column pages. The
  session terminal replays a synthetic recording through an embedded emulator
  and is labelled "fixture recording, not a live session" in every state.
  Tab cycles the panes and Enter on the session focuses it. In session focus
  every key goes to the session, `q` and Ctrl+C included, except the return
  key (`Ctrl+\` by default, set with `--return-key ctrl+KEY`) and F12, which
  zooms the pane to the window in either focus. Both work with CapsLock,
  NumLock or ScrollLock on. The return key is read from the byte 0x1c and from
  `CSI 92;5u`; without the kitty keyboard protocol Ctrl+4 sends the same byte
  and returns too. Ctrl+Enter is never bound. A recording that ends shows its
  last screen, dimmed, under a banner with the exit status or "unknown",
  saying that the terminal stream ended, not necessarily the agent; in session
  focus any key but F12 returns to the console, and in console focus `r`
  replays the recording. `--recording NAME` picks a fixture recording and
  `--linger DURATION` (default 30s) keeps the session open after its end so
  the keys can be tried; `mouse-held.jsonl` sets mouse reporting and focus
  events and never resets them, to try the mouse by hand during the linger
  time. The console asks the outer terminal for mode 2027 at start, also over
  SSH, so that the pane can draw grapheme clusters as the terminal measures
  them, and for focus events only in session focus and only when the session
  asked.
- Confine mouse selection in the cockpit to the session terminal. While the
  cockpit is shown the console asks the outer terminal for mouse reporting, so
  the terminal's own selection no longer spans the window; the single-column
  pages below 100x30 leave the mouse to the terminal. In session focus a
  session that asked for the mouse still gets it. Otherwise a left-button drag
  in the session terminal selects its text, stays inside the pane, and on
  release copies the text to the outer terminal's clipboard with OSC 52 (wide
  characters and grapheme clusters once, trailing blanks dropped, rows joined
  with newlines, a wrapped line as two lines). A selection over 1 MiB is not
  copied and the key bar says so. A click alone, a selection of blanks, a
  press outside the pane and the wheel copy nothing, and a press, a key or
  paste sent to the session, a resize, F12, `r` or output that changes the
  selected text clears the selection. Shift+drag gives the terminal's own
  selection in most terminals, Ghostty included. A terminal that refuses OSC 52
  writes copies nothing.
- Pin the Bubble Tea v2.1.1 terminal console toolkit and its module
  dependencies, and preserve their dependency notices in
  `third_party/terminal-console`. The session terminal is built on
  `charmbracelet/x/vt` v0.1.0, a new dependency, which with
  `charmbracelet/x/ansi` v0.11.9 is carried as a patched, in-tree copy under
  `third_party/patched`, selected by `replace` lines in `go.mod`. The patches
  keep a grapheme cluster whole when it arrives in two writes, keep a UTF-8
  character such as U+2733 from ending a window title early, and keep no
  scrollback for the alternate screen, whose default of 10000 lines let a
  full-screen program grow memory by hundreds of megabytes. Each copy has a
  `NOTICE.md` and is dropped once an upstream release contains the fixes.
  `go mod verify` does not cover directory replacements, so the doctor says so
  and git protects the copies, and `make test` also runs their own tests
  (`make test-patched` runs only those; it covers x/vt and x/ansi with its
  parser, kitty and iterm2 subpackages, not the sixel subpackage, which needs
  an uncached module).
- Record each change's changelog entry as a fragment file in `changelog.d`,
  named `<section>-<slug>.md` (section: added, changed, deprecated, removed,
  fixed or security), in the same commit as the change, so parallel features no
  longer collide on `CHANGELOG.md`. `scripts/changelog-fold.sh` (`make
  changelog-fold`) folds the fragments under their headings in the Keep a
  Changelog order, each section's fragments sorted by name, and removes them;
  `--into VERSION` folds into the dated `## [VERSION]` section that `qargi
  release start VERSION` makes, and refuses when it does not exist, while
  without it the fold writes to `[Unreleased]`. It refuses an unknown section
  or a malformed fragment (including one with Windows line ends) without
  changing anything, replaces `CHANGELOG.md` in one rename so an interrupted
  run leaves it intact, is safe to repeat, and `--dry-run` writes nothing.
  `make changelog-check` fails while any fragment is left. The release flow is
  `qargi release start VERSION`, then `make changelog-fold ARGS='--into
  VERSION'` as the first fix commit on the release branch, then `make
  changelog-check`, then `qargi release push`; a hotfix does the same before
  its pull request, and CI runs the check on both and on manual runs of those
  branches. Entries already in `CHANGELOG.md` stay where they are.

### Changed

- Add the feature coordinator to the design documents. A coordinator is an
  ephemeral delegate of a project lead for exactly one feature: it holds no
  seat or lead assignment epoch, is never a handoff target and never approves.
  Its questions go to its lead; the owner may watch it and type into it as its
  single writer, with the lead notified and its powers unchanged. It may
  prepare, verify, apply and merge runs into its own feature, sync it and clean
  any run of its feature; the lead runs the whole-suite verify, and start and
  finish of a feature, push, release, hotfix, prune and adoption of other
  actors' runs stay with the lead, and approval with the owner. Its label only
  narrows what it may do and is never identity; identity comes only from a
  bound file Ataniq writes. A lead quiesces its coordinators before a handoff,
  and a stalled coordinator is confirmed stopped before its runs are adopted.
  The approvals document states that no approval, plan token or grant passes to
  or through a coordinator, that a lead's feature delegation to one is neither a
  grant nor an approval, and that the owner typing into one is not an approval.
  Specification only; nothing is implemented.
- Record the order of work in the design documents. Qualification comes first
  and sandbox qualification precedes any Ataniq-managed lead; a provider's
  remote control stays an optional launch profile during the transition; a
  Codex lead is an interactive `codex` in its own session. Session hosting is
  decided by an attended spike and documented after it. Nothing here is
  implemented.
- Add a design document for approvals and delegation. Only the owner's direct
  words, or a delegation-chain grant whose signatures verify back to the
  owner's root key, approve anything. Grants have scope, expiry, a use count
  (single use for a sub-grant), revocation and audit; a message is never the
  authority, though a signed grant may travel by message and the gate verifies
  it; an owner channel is unreachable by leads; and relayed direction is never
  an approval. Delegation grants are kept in one qargi store and are honoured
  for qargi gates only in the first version. The designated-approver wording in
  the design baseline and client protocol is corrected to match. Specification
  only; nothing is implemented.
- Add a design document for roles and the authority split. Each project has
  exactly one assigned lead and a single supervisor spans projects; both are
  assignable roles separate from agent identity, provider, model and effort.
  A role changes hands only by a verified handoff (reconcile, exclusive
  ownership, fence the old holder) that grants no authority. If any step
  fails the outgoing holder keeps the role and an unresolvable outcome goes
  to the owner; who verifies each step is left to the handoff contract. The
  supervisor never acts on its own project's gates. Ataniq owns processes,
  sessions, lifecycle, attach, messaging, scheduling and escalation routing,
  qargi owns development tasks, evidence and gates, and each record has one
  authoritative system. Specification only; nothing is implemented.
- Record the owner-approved interface direction in the design documents: a
  terminal-first Bubble Tea console is the primary operator client, a web
  console with the same information architecture comes later, a shared typed
  command and event contract sits under both with MCP as the agent-facing
  surface, dark is the default theme, and unavailable or unqualified controls
  are shown with their reason. This replaces the earlier assistant-ui web
  console first direction. Only the fixture console is implemented.
- `make doctor` checks offline that every package and test for the host
  platform loads from the module cache with hashes matching `go.sum`, and that
  cached modules are unchanged since download. It prints the Go diagnostic,
  which names the failing module when the failure is in a module, and leaves
  out Go's `go: downloading` lines, which are misleading offline; when nothing
  is left it prints `(no diagnostic from go)`. A missing module is fixed with
  `make bootstrap`. For a checksum mismatch, restore `go.sum`, or run
  `chmod -R u+w` on the named module directory in the module cache, remove it
  and run `make bootstrap`. A modified module is handled the same way: its
  files are read-only, so run `chmod -R u+w` on it first, remove it, then run
  `make bootstrap`. Any other load error is in the failing package and is
  fixed there. It also checks that `grep` is installed, which the Go helper
  uses. When it is not, doctor prints `missing: grep` and skips the Go checks,
  and bootstrap, test and build stop with `missing: grep`.

## [0.0.8] - 2026-11-15

### Added

- Add a finite synthetic controller-handoff ledger, proof and generation model,
  independent evidence verifier and 36 frozen rows, including four
  mutated-evidence controls, plus five supplemental verifier checks.
  Real controller authority, receiving-gate exclusivity, native attachment,
  credential mediation and durable native admission remain unqualified.

### Changed

- Update README maturity and qualification scope to match this release.

## [0.0.7] - 2026-11-15

### Added

- Add private internal administration, resource, status and conflict contracts,
  bounded canonical bindings and projection helpers, preserving the public v1
  command contract and vectors.
- Add a private v2 encrypted cursor codec with canonical bounded decoding,
  bounded per-codec epoch reservations, rotation, failed-mint and fresh-construction tests.
  Authentication, service authorization and durable receipt integration remain
  pending.
- Extend SQLite default-VFS qualification with checked directory synchronization,
  explicit FULL checkpoint and close checks, descriptor-selected sync denial on
  the harness's pinned directory alias and SQLite's live main descriptor, and
  bounded lifecycle, identity-replacement and refusal controls. The directory
  denial target is the harness-owned alias. Directory-entry persistence for main-file creation and WAL creation/removal, production
  lifecycle, pooling, power-loss behavior and broader durability remain unqualified.

### Changed

- Update the README to describe the internal contracts, cursor codec and bounded
  SQLite lifecycle checks in this release, with production limits and native
  terminal priority retained.

## [0.0.6] - 2026-11-14

### Added

- Add a bounded Linux/amd64 SQLite default-VFS settlement qualification harness with
  child-only sync-failure injection, strict capability controls and relational
  evidence. Production durability remains unqualified, including directory lifecycle,
  pooling and live admission. See the qualification guide for the full scope.

### Changed

- Add a review of README and any website claims for every release, including hotfixes,
  to the contributing workflow.
- Correct the README maturity overview and clarify qualification limits.

## [0.0.5] - 2026-11-14

### Added

- Document journal recognition's read-only and recovery boundaries and its
  synthetic qualification fixtures.

- Add bounded trusted internal journal v1 recognition under existing-store
  ownership, preserving committed WAL state and pending recovery without writer
  SQL or journal recovery. Share the read-only preflight with ordinary Open;
  recognition grants no migration or public disclosure authority.

## [0.0.4] - 2026-11-14

### Added

- Add pure typed application command contracts for queued input and exact queued
  cancellation, bounded strict JSON codecs, owned canonical binary bindings and
  eight portable golden vectors. Keep authentication, durable admission and
  provider execution outside this package.

- Document application wire and canonical contracts, parser limits, immutable
  receipts and current status, and the boundary to future authentication and
  durable admission, including owner disposition for held queued work.

### Fixed

- Distinguish applied cancellation commands from cancelled queued inputs and
  specify the resource revision and historical cursor in admission receipts.

- Clarify authority ownership per independent Unix-user instance and the journal
  schema v1 shipped in 0.0.3, retaining explicit future schema evolution and
  unchanged ordinary opening behavior.

## [0.0.3] - 2026-11-14

### Fixed

- Retain one exact grant-conflict event per immutable attempt, preserve context
  errors on retiring Release retries, and preserve proven retired generations
  during Close without changing their evidence or durable uncertainty.

- Preserve exact empty journal BLOB outcomes when saving Prepared observations;
  reconcile a lost Release response only from the exact retired generation.
  Return unknown on failed grant-conflict commits, verify the pinned DQS probe
  diagnostic, and reject new lifetime admission promptly during Close.
  Add actual-driver, retirement, conflict, cancellation and explicit bounded
  capacity-recovery regressions without changing the schema or dispatch policy.

- Update the design index to describe the implemented guarded dispatch journal.

- Validate journal policy and grant expiry bounds by UTC instant across caller
  and host timezones.

- Preserve admitted journal failures across Release/Close retirement, reject
  late calls without changing retired activations, and capture coherent bounded
  snapshot failure projections. Reject foreign Prepare bindings before waiting
  or cancellation, retaining foreign Save isolation. Cover retirement response
  loss, cancellation, dirty reopen and independently counted no-replay behavior.

- Require native main-file OFD locking before journal ownership acquisition,
  and verify it after a consumed SQLite schema read on preflight and every
  physical connection before writer settings. Rejected competing opens and
  unrelated main-file descriptor closure preserve the live owner's SQL locks;
  processes already using POSIX SQLite locking are refused before acquisition.

### Added

- Document exact-generation Release response reconciliation, empty receipt BLOB
  preservation, failed conflict status, precise DQS diagnostics and prompt Close
  admission refusal. Describe fixed-bound FULL recovery refusal and the existing
  explicit larger-MaxBytes reopen path with preserved evidence and no automatic
  bound increase or capacity guarantee.

- Document journal retirement admission/publication ordering, coherent volatile
  snapshot capture, foreign-call isolation and the narrow settled-Denied
  retirement response-loss case, distinguishing draft and final regressions
  and graceful-close evidence from waited SIGKILL recovery.
- Document guarded journal composition, exact policy/grant binding, failure and
  retirement semantics, bounded eager inspection, and offline crash evidence
  with its limits; retain the accepted lifecycle and OFD ownership contract.
- Add an internal offline guarded dispatch journal on the owned SQLite lifecycle:
  exact-attempt capabilities, immutable trusted policy registration, atomic
  one-use grants, monotonic revocation, durable activation/recovery fences,
  bounded retirement, exact receipts and contradictions, and eager inspection
  with stable event identities. Exercise the frozen coordinator with fake
  boundaries, bounded SQLite faults and waited SIGKILL/reopen fixtures.
- Document journal OFD startup ordering, post-read verification and the separate
  SQLite-managed POSIX shared-memory lock domain, with caller path/filesystem
  responsibilities and the limits of the lifecycle regression evidence.
- Pin the SQLite journal driver and preserve its dependency notices.
- Add Linux journal storage Create/Open/Close/Info with exclusive inode ownership,
  transactional authority and stable identities, read-only identity preflight,
  verified SQLite connection settings, and finite operation and page bounds.
  This lifecycle foundation does not yet implement guarded dispatch journaling.
- Document journal lifecycle APIs, defaults, ownership, connection verification,
  refusal behavior and the distinction between ordinary reopen and unsupported
  restore; link the bounded foundation from the design contract index.

## [0.0.2] - 2026-11-14

### Added

- Add an internal deterministic effect-dispatch coordinator with explicit
  journal and current-authority start boundary ports. This is source-only
  infrastructure and does not qualify a provider or supply durable storage.
- Document the coordinator entrypoint, port obligations and integration limits.

### Changed

- Reject ASCII and Unicode whitespace in dispatch identities and approval IDs.
- Keep cancellation-independent saving an optional integration strategy.
- Clarify dispatch uncertainty projections and future durable recovery obligations.
- Cover cancelled outcome saves and separately retained completion evidence.
- Fence ambiguous dispatch preparation, retain conflicting receipt evidence,
  and recheck grant authority at the actual start boundary.
- Document receipt identity, recovery fencing and fresh grant checks.
- Cover grant target, payload and epoch binding conflicts.
- Validate dispatch journal receipts and isolate payload ownership across ports.
- Clarify unresolved dispatch evidence and the bounded boundary test scope.

## [0.0.1] - 2026-11-14

### Changed

- Clarify inspection marker ordering, cleanup authority and persistence limits.

- Keep the validated FD1 attempt directory open while inspection records an
  integrity incident, avoiding a second acquisition before marker publication.

- Clarify that host inspection can durably record an integrity incident and
  describe the separate durability-failure limitation.
- Persist inspection-detected typed FD1 integrity incidents in the owned attempt
  directory, preserving the start fence and original cleanup authority after
  artifact restoration and reopening.
- Record sanitized source-pinned FD1 and no-pressure entry host observations
  in the host manual while retaining their separate historical provenance.
- Describe the developer qualification foundation and pending production work
  in the README, including the provider-specific Codex mock tests.
- Add the opt-in `--r1-memory` probe mode with separate strict fixed R1
  request/context/control/evidence schemas, exact byte-hash binding, pinned
  read-only control reads, bounded anonymous-memory helper and private self-exec
  child protocol. Test ordering, retention, accounting, deadlines and failures
  with fake allocation and bounded child-only handshake checks. Ordinary probe,
  hold, FD1 and host launch behavior remained unchanged at that source stage.
  Pressure R1 host launches remain unsupported. The later `r1-entry` host case
  admits no-pressure child entry. No pressure run or runtime qualification
  support is claimed by this source change.
- Preserve nonblocking mode on R1 input/output and private child pipes by caching
  raw descriptors before setup. A bounded stalled-handshake regression covers
  pipe timeout and actual abort/reap without running the pressure actor.
- Reject contradictory R1 failure phases, consumed hashes and touch accounting
  in both wire directions while preserving partial touch and failed cleanup.
  Withhold uncorroborated child handshake identities on metadata failure while
  retaining the owned process for bounded cleanup. Document the R1-only
  `/dev/null` qualification dependency for future host integration; no launcher,
  bind, actual pressure run or runtime support claim is added.
- Latch typed FD1 release/collection authentication incidents before fallback
  saves or finalizer reads, so immediate artifact restoration cannot erase a
  detected failure. Keep the original authenticated cleanup authority and start
  fence across restart without trusting never-adopted evidence. Preserve both
  the original cause and save error when an unknown transition cannot persist;
  a failed save cannot establish cleanup. No live qualification claim is added.
- Retain every detected typed FD1 collection integrity incident across failed
  observations, entry authentication and both completion saves, preserving raw
  evidence and original errors. Retain authenticated stop authority before
  budget/handle checks and through refused bound/released saves. Exact cleanup
  remains available with a persistent start fence; failed durable saves retain
  filesystem poisoning. These recovery corrections add no live matrix claim.
- Preserve authenticated typed FD1 bindings during cleanup-only recovery of a
  lost service-start acknowledgement, including interruption during cancellation.
  Reject inconsistent typed cleanup saves. Retain original inspect/stop authority
  after artifact loss or change, exposing `fd1_integrity_failure` and reconciliation
  reason `typed-runtime-integrity-failed`; keep new starts fenced after cleanup and
  restart. Artifact restoration cannot clear the recorded failure or qualify the
  attempt. Recheck integrity after durable observation saves so mid-save artifact
  changes remain inconclusive while retaining raw evidence. This adds no live FD1
  matrix claim.
- Add the explicit optional `descriptor_profile: fd1-typed` host selection,
  frozen directory/leaf plan challenge and metadata-only read-only bind.
  Authenticate separate runtime artifact evidence before durable binding and
  release, preserving historical absent-profile encodings and plan hashes.
  This supplies no live qualification or dynamic backend closure claim.
- Integrate fixed directory128/pipe256/Unix-stream384/regular512 capabilities
  through the owned injector, released final wrapper and typed observation
  collection. Authenticate and retain runtime bindings separately from the
  immutable plan; close every temporary alias/peer before publication, validate
  without channel consumption and preserve strict regular-file link checks.
  Require scoped fresh direct controls, exact typed inventories and complete
  operation evidence. Retain failed observations and explicit socket-admission
  test gaps; the reviewed live FD1 matrix remains a separate lead action.

- Require exact descriptor inventory rows and durable owned stdio regular-file
  identities before accepting complete post-exec host qualification evidence.
  Reject empty or contradictory tables while retaining failed raw observations
  separately from lifecycle cleanup; this adds no runtime support claim.
- Add a versioned final descriptor policy to new bounded host qualification
  attempts: use a private static-driver reexec, pinned-thread close_range
  CLOEXEC/UNSHARE, raw role revalidation and fail-closed syscall.Exec. Keep
  sparse synthetic aliases and restricted weakened controls, separate planned
  receipts from post-exec fake/BPF identity observations, and preserve legacy
  command digests and failed isolation evidence for inspect and exact cleanup.
  This is backend-chain hardening infrastructure, not runtime/provider support.
- Reject qualification ELF runtime metadata touched by overlapping PT_LOAD
  mapping pages, including logically disjoint segments; check host-page rounding
  overflow for both dynamic and runtime string extents.
- Keep qualification campaign fences sticky across early save/create failures
  and later successful completions. Publish phase/reason only after durable
  replacement, validate ownership before failure markers, and retain restart
  fencing without changing cleanup or launch authority.
- Read qualification subject ELF dependencies from loader-visible program headers
  and bounded runtime tables; reject RPATH/RUNPATH tags and malformed dependency
  strings even with absent or mismatched section headers, sharing checks across
  static and dynamic subjects and every frozen launch-chain check.
- Distinguish sandbox probe directory pin and Unix socket/setup failures from
  target open/connect results; reject overlong Unix paths and insufficient nonce
  budgets before fixture access, and require exact nonce replies followed by EOF
  under a bounded deadline while preserving successful open/connect facts.
- Preserve sandbox probe open/connect effects and exact failed stages with
  known errno, while keeping incomplete exchanges inconclusive; specify Unix
  fixture UID projection and complete frozen-path caller requirements.
- Preserve Codex fixture ledger diagnostics on failure and strengthen shutdown
  and oversized request regression checks.
- Check Codex proxy attempts and upstream receipts after bounded fixture shutdown,
  and detect continuations that cross the offline gate before observation.
- Bound Codex qualification subprocess output drains and report cleanup failures.
- Reject extra or malformed Codex mock receipts and unsuccessful terminal turns.
- Check every Codex mock request against the recorded complete tool profile,
  and document the request-gate fixture's admission limits.
- Restore fixture checks for isolated Go environment settings.
- Confine documentation source reads to the checked root.
- Record the verified bootstrap toolchain for offline checks with older Go drivers.
- Isolate Go module mode and confine documentation link checks to their root.
- Enforce the exact Go pin and isolate offline gates from inherited Go settings.

### Added

- Raw `fake-dir-fd`, `fake-pipe-fd` and `fake-socket-fd` observations with an
  optional immutable `fd1-typed` challenge and a strict bounded four-record
  `inherited-bindings.json` schema. Validate context and fixed object identities
  before content access, bound nonblocking channel reads and require exact
  synthetic frames plus EOF while preserving intermediate effects. Owned child
  regressions cover rejection without consumption. The opt-in host integration
  is described above; live FD1 qualification remains separate and existing
  serialized request meanings are preserved.
- Explicit Linux/amd64 bubblewrap qualification driver with durable campaign
  ownership and restart fencing, exact service/slice reconciliation, private
  reexec fake-FD injection, finite ready/hold cancellation evidence and offline
  static builds. Deterministic transcript checks cover crash/identity failures;
  live host behavior and full profile support remain separate verification gates.
- Bounded Linux/amd64 sandbox observation protocol and static probe for passive
  inventory and owned fake file, descriptor and Unix fixtures, plus a flat
  trusted-side reader requiring independent workload-stop and frozen-tree proof.
  Backend execution and qualification decisions remain separate gates.
- An experimental offline Codex mock probe and request-gate fixture; the
  exact external subject is opt-in and remains unqualified.
- Offline checks for local documentation links, references and heading anchors.
- Pinned Go development toolchain, bootstrap, offline doctor and test gates.
- Clarified dispatch fencing, single-use approvals, authorization projections,
  operations views and federation limits in the proposed design contract.
- README entry point to the design contract and its selected client and runtime direction.
- Design contract baseline for authority, runtime recovery, client protocol,
  security qualification, work relationships and executable acceptance scenarios.
- MIT license and copyright attribution to Everett C. Haimes III.
- Initial MCP-first architecture brief and Go core/TypeScript UI decision.
- Federation architecture with directional grants, MCP task and message
  exchange, local admission, revocation, recovery, and acceptance criteria.
- Initial two-host federation target and load-balancing requirements covering
  eligibility, shared quotas, capacity reservations, and safe reassignment.
