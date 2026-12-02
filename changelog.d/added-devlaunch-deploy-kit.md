- The dev launch deploy kit, `qualification/devlaunch/deploy.sh`, builds the
  dev launch binaries of a commit and installs them on the scratch machine
  named as its argument, through a root helper the owner installs there
  (`qualification/devlaunch/deploy-root.sh`) and his sudo rule for it. The
  helper refuses a host that shows a production marker, and restarts only
  the dev service units already running. After a deploy it pins the installed
  hashes in the dev launcher's digests and in the dev waiver's `builds`,
  through the dev build's `ataniqd activation set-builds`, raising the
  waiver's epoch by one. The kit also installs the release `ataniq-seat` for
  the dev seat, which the helper accepts only when the Go build information of
  the executable names the seat's command, built static, trimmed and untagged
  for linux/amd64, pins it in the launcher's digests, and restarts the dev
  seat's unit only when it is running. The layout table names the service
  units of the daemon, the home and the launcher.
