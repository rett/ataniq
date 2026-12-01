- A read-only check of the desk accounts of an AI host,
  `deploy/ai-host/desk/desk-kit.sh`, for the owner's sitting S5 and the
  hardware-key sitting: it judges the desk account and its groups, its files,
  sshd's effective settings for it, its key lines, its session-end rules, the
  desk socket folder and socket, the desk map, `desk.conf` and Yama, from one
  listing of the host, and prints plain steps for each finding, never a
  command. It creates, changes and starts nothing, and under `--check` runs
  only sshd's read-only test mode beside the listing tools. Agents run only its
  `--self-test`, which judges saved listings in place.
