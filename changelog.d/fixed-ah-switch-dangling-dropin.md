- `ah-switch` no longer refuses a release because a drop-in folder of the host
  holds a link to a file that does not exist, when that link cannot change the
  unit. If another drop-in of the same name has text, it still refuses, now
  naming both files. A link to a missing file in `/opt/authority-host`, or
  through a link of that folder, is still refused, because the switch changes
  that folder: remove the link, and if the new release ships the file, put it
  back after the switch.
