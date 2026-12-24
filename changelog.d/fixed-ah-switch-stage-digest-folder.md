- `ah-switch stage` with `--second-builder-digest` no longer stages a folder
  that was put in the place of the archive while the stage began. It dropped
  the digest without a word, so the owner believed that it was compared. The
  stage now fails with `file-changed` and keeps nothing.
