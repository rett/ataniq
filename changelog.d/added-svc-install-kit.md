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
