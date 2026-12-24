- The authority host's no-AI check now finds a provider key in forms of a shell
  file that hid it. A command behind a redirection (`2>/dev/null export
  NAME=value`) is read, and a source of a process substitution (`. <(cmd)`) is
  `incomplete`. A profile that uses such a form now fails the check, so run the
  boot check after the update and before a reboot.
