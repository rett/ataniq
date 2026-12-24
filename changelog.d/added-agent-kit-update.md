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
