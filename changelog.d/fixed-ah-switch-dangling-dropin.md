- `ah-switch` no longer refuses a release because a drop-in folder of the host
  holds a link to a file that does not exist, when that link cannot change the
  unit. If another drop-in of the same name has text, it still refuses, now
  naming both files. A missing target reached through
  `/opt/authority-host/current` is still refused: place such a link after the
  switch to the release that ships the file.
