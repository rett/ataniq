- An install kit for the managed layout of an AI host,
  `deploy/ai-host/svc-users/install.sh`, driven by a names file
  (`deploy/ai-host/names/release.names`, or `dev.names` for the scratch
  machine): in phases it plans the access groups and service accounts, the
  persistent folders, the `tmpfiles.d` and `sysctl.d` files, the unit files of
  the home, the daemon and the launcher with the broker, desk and root admin
  sockets, the two slices, the launcher's instance and projects files and,
  with the release names, the trust root's executables and digest file from a
  release manifest. It prints every step with its exact command and every
  file's text; `--run` is root's, the owner's, and applies a plan only with
  `--confirm` of that plan's SHA-256. It never starts, enables or reloads a
  unit. Agents run only `--dry` and `--self-test`. See its guide,
  `deploy/ai-host/svc-users/INSTALL.md`.
