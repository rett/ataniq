- Before a manual rollback of a managed daemon, stop the daemon and its
  activation sockets and run the installed daemon's
  `ataniqd check-legacy-rollback --managed CONFIG` as the daemon user. Proceed
  only if it verifies pristine enrollment. If the managed instance is missing,
  the check advises keeping the installed daemon and verifying the state path.
  The scratch deploy helper enforces the same check when the candidate's help
  probe fails or omits the command. It preserves binaries and pins on refusal
  and attempts to restart only units that were active before the check.
