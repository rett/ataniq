- The dev agent kit takes a Claude lead's first project memory. With
  `--memory-dir DIR` and `--memory-list FILE`, `--write` copies the listed
  Markdown files of that folder, and no other file, into `OUT/memory` and writes
  their hashes to `OUT/memory.sha256`. The SHA-256 of that file is the digest
  that the owner is shown, and the kit prints it. The kit judges the list and
  every file before it makes anything, follows no link, refuses both options for
  the stand-in and with `--update`, and prints no content of a memory file.
  Without the options its output is unchanged.
