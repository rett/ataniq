- `ah-switch` no longer refuses a release because a drop-in folder of the host
  holds a link to a file that does not exist, when that link cannot change the
  unit. If another drop-in of the host with that name has text, it still
  refuses, now naming both files.
