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
  capture, root's, into a new folder `OUT-capture-N` beside `OUT` and walks
  the copy, `capture-hand-over`, which gives the newest copy to the lead's
  account, and `capture-off`. The kit refuses the option (`capture`) without
  the agent rule on recordings in the checkout's `AGENTS.md`, for an `OUT`
  in the workspace or in a folder of the recordings, the inputs or the
  agents, and when it runs as the project's holder or workload account. The
  dev configuration kit renders `desk.conf` with a third line, `recordings=`
  and the dev layout's recordings folder, so that the desk shows each lead's
  recording state. Since an older desk refuses that key, the kit prints a
  read-only check after the file's line, `check desk.conf: ...`, that greps
  the installed desk for the words only a newer desk holds, and the guide's
  `seat-desk` step says how the line gets onto a machine that is already set
  up.
