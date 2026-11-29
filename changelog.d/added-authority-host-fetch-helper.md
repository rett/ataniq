- The authority host gets `share/ah-fetch`, a POSIX `sh` helper the owner runs
  as root in his own session (`sudo ah-fetch ID`, inside `tmux`) to pull a
  release instead of having one pushed. It refuses a systemd older than 256
  (`PrivateTmp=disconnected` needs it, `--expand-environment` 254, `PrivateIPC`
  248), then fetches release ID from the AI host in systemd's own service
  sandbox, not a hand-built one: `sftp` runs as a transient unit
  (`systemd-run --wait --pipe --collect --quiet --expand-environment=no`) with
  a dynamic user that exists only while the unit runs (no standing account), a
  private keyring, a private IPC namespace, a `/dev` of its own
  (`PrivateDevices=yes` binds the host's `/dev/shm`, `/dev/mqueue` and
  `/dev/hugepages` into it, so `InaccessiblePaths=-/dev/shm -/dev/mqueue
  -/dev/hugepages` hides them), a `/tmp` and `/var/tmp` of its own in memory
  (`PrivateTmp=disconnected`), a read-only file system but the capped fetch
  folder (a 512 MiB tmpfs outside every home), a `/run` that is an empty
  read-only tmpfs but for the one socket
  `/run/systemd/userdb/io.systemd.DynamicUser` (the client looks up the dynamic
  user there), the fetch folder and the credentials, and a `/var` that is an
  empty read-only tmpfs (`TemporaryFileSystem=/run:ro /var:ro`; only the
  helper's own privileged steps use `/var/lib/ah-fetch`, and they run outside
  the unit's namespace), so that no socket file under `/run` or `/var` is there
  but that one (not the D-Bus system bus, journald, systemd-resolved, nscd,
  nor the other sockets of userdb: the multiplexer, the one that runs the
  host's NSS modules, homed, machined; nor anything under `/var/lib`,
  `/var/spool`, `/var/cache` or `/var/log`). A socket file in another folder
  (`/etc`, `/usr`, `/srv`, `/opt`, `/mnt`, `/media`) stays reachable when its
  mode lets the unit's user connect, because Linux lets a process connect to
  a socket on a read-only mount, and so do the abstract-namespace sockets of
  the host's network namespace, because no file hides them and the unit's
  network is the host's. No new
  privileges, no capability, no namespaces, the system calls of
  `@system-service` less `@keyring` (a key put in the uid's keyring would
  outlive the unit) and `io_uring` (it makes sockets that
  `RestrictAddressFamilies=` does not cover), a denied call failing with
  `EPERM` instead of killing the process (so a hijacked client that makes
  denied calls in children floods no log), limits for memory, tasks, file size
  and run time, and a network of the AI host's address only
  (`IPAddressDeny=any`, `IPAddressAllow=` that address; `AI_HOST` of
  `/etc/authority-host/fetch.conf` must be an address, a name is refused).
  Some of those settings do nothing, without a word, when the kernel lacks what
  is behind them, so the unit checks itself: its last own `ExecStartPre=` (no
  `+`, so inside the same sandbox) stops the run before the client starts
  unless `/proc/self/status` shows `Seccomp: 2`, `NoNewPrivs: 1` and all-zero
  `CapBnd` and `CapEff`, `/proc/1` and `/proc/sys` are not there
  (`ProtectProc=invisible`, `ProcSubset=pid`), `id -un` names the unit's user
  (with a message of its own: the first real pull is the first run as a system
  unit, and the name service's lookup of the dynamic user is first tried
  there), the unit's cgroup holds `memory.max` 1073741824 and `pids.max` 32
  (`MemoryMax=`, `TasksMax=`), and a TCP connect to an address outside the
  allow rule fails with the whole line `ssh: connect to host ADDRESS port 9:
  Operation not permitted` or `... Connection timed out` (not `timed out during
  banner exchange`, which a connect that works to a silent listener gives; a
  host firewall that drops loopback port 9 gives the second line without the
  address rule, and the probe's message says the rule is not in force or that
  the client words its connect line differently).
  A privileged step right after the probe writes a marker in the helper's
  root-only work folder, and the helper says the sandbox failed only when the
  marker is absent: with the marker there, a line like the probe's in the
  output is the AI host's, and the helper says so and tells the owner to treat
  the AI host as hostile; `No such file` and `No space left` are read as the AI
  host's answer only then too. That a fetch took longer than its 600 s is told
  by the measured time alone, never by the client's exit code: the AI host can
  make the client exit with 124, 137 or 143 at once, and that, after a short
  time, is reported as a failed fetch whose exit code the AI host can choose.
  The fetch key and the `known_hosts` file reach the unit by `LoadCredential=`,
  from `/etc/authority-host/fetch/`; the signing key (`SIGN_KEY`) must be a
  root-owned file with no access for group or others. `ah-fetch --self-test`
  prints the exact `systemd-run` line, and a test pins it. The helper stops the
  unit when the fetch ends (that ends every process in it), and as a second
  line it refuses when a unit of the fetch is left (`systemctl is-active`) or
  when any file owned by the unit's dynamic uid (`find -uid`) exists on a writable local
  filesystem outside the fetch folder (it looks from the mount point of every
  local filesystem of `/proc/self/mounts` that is not read-only; it prints how
  many there are and writes the list to a root-only file in `/var/lib/ah-fetch`;
  a name with a byte outside letters, digits and `._@+-/` is counted and never
  printed; the uid must be one of systemd's dynamic range, 61184 to 65519; a
  dynamic uid is handed out again, so a file of a stopped `DynamicUser` service
  from before can raise a false alarm, which the message says; the scan ends
  within 300 s and Ctrl-C does not stop it). It runs after every fetch that
  started, also when the log is over its bound, the unit will not stop or the
  helper gets a signal, so that a stray file is always named. What the
  fetch wrote is shown only when it fails, each line after `| ` and with its
  control bytes made visible, and the log is removed when the helper ends.
  One run at a time: a second one is refused while the first holds the lock on
  `/var/lib/ah-fetch`.
  The helper refuses a link, a hard link, an unlisted or missing file, a name
  outside the switch's own set (letters, digits and `._@+-`) or over its
  limits (128 bytes to a name, 16 folders deep, 512 bytes to a path; these
  checks come first and any path from the AI host is printed cut to 80 bytes),
  a sum that fails, control bytes in `MANIFEST` or `SHA256SUMS`, a
  `go_version`, `built_on` or `package_snapshot` that the builder would not
  write (1 to 128 bytes of letters, digits and `._:+-`), a `SHA256SUMS.sig`
  from the AI host, an ID the switch would refuse, a missing highest counter on
  a host that has a current release, a counter that is not above the highest,
  or one that jumps by more than 8 (unless `--counter-jump N` names it; a stage
  kept after that remembers the accepted jump for `--resume`). It shows the
  digest, the counter step and every path that differs from the live release,
  sorted into expected changes (the id, counter and commit of `MANIFEST`, a
  unit that differs only by the release id) and unexpected ones (any other
  `MANIFEST` key, as `KEY: OLD -> NEW`, a file, a file that is executable in
  one release and not in the other, an added file that is executable, an added
  or removed folder; only the executable bit is compared, because the switch
  seals what it imports to 0444 or 0555), with nothing fetched shown raw, and
  repeats the digest and the count of unexpected changes just above the prompt.
  After the owner types the ID it signs `SHA256SUMS` with `ssh-keygen -Y sign`
  (the key is `SIGN_KEY` of `/etc/authority-host/fetch.conf`, default
  `/root/ataniq-signing/owner_ed25519`), verifies the signature, runs the
  installed `ah-switch --dry`, asks for the ID once more (the helper asks, not
  `ah-switch`) and runs `ah-switch`, ignoring hangup, interrupt and terminate
  itself until it ends; `ah-switch` does not keep terminate ignored, which is
  why the run is in `tmux`. `--local DIR ID` stages a folder the owner brought
  himself when the pull cannot connect; `--resume ID` and `--drop ID` take a
  stage kept on purpose; `--self-test` prints what it would run and runs
  nothing. The helper ships in every release as `share/ah-fetch`; the owner
  installs it by hand. The `activation` mode of the design is not built yet.
  Nothing uses it until the owner switches the authority host to a release
  that carries it.
