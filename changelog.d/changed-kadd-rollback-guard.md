- The dev launch deploy helper refuses an older daemon or seat when its
  journal has a `key-add.used` marker and its help lacks the corresponding
  rollback check. It also refuses if it cannot check either journal folder.
  The self-test covers linked folders, nonregular markers and failed help
  probes on both sides.
