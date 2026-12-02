- An install kit for the managed layout of an AI host,
  `deploy/ai-host/svc-users/install.sh`, driven by a names file
  (`deploy/ai-host/names/release.names`, or `dev.names` for the scratch
  machine): `--dry` plans, phase by phase, the access groups and service
  accounts, the persistent folders, the `tmpfiles.d` and `sysctl.d` files, the
  unit files of the home, the daemon and the launcher with the broker, desk and
  root admin sockets, the two slices, the launcher's instance and projects
  files and, with the release names, the trust root's executables and digest
  file from a release manifest, and prints every step with its exact command
  and every file's text. It changes nothing on the host and never starts,
  enables or reloads a unit. Agents run only `--dry` and `--self-test`.
