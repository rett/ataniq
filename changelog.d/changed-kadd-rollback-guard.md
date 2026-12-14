- The dev launch deploy helper refuses an older daemon or seat when its
  journal has a `key-add.used` marker and its help lacks the corresponding
  rollback check. It also refuses if it cannot check either journal folder.
