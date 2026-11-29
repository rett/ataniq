- The authority host's README has a short routine, "After a package update,
  before a reboot": it runs the boot check dry, with the command the boot
  unit runs (the release's own `ah-noaicheck`, phase `post`, with a new
  listing of the firewall), and says what to do with each kind of finding. It
  also says what the boot check is for: a tripwire for the owner's own
  mistakes and for drift, which does not stop a local account that wants to
  hide a tool.
