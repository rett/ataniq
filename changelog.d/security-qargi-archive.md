- The dev agent kit rejects folder names with an extra trailing slash.
  It checks the installed `bin/qargi` and guard hook, even when reusing a
  folder. Its steps warn when the lack of a Qargi tree blocks all agent calls.
