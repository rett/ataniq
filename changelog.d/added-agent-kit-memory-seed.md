- The dev agent kit takes a Claude lead's first project memory. With
  `--memory-dir DIR` and `--memory-list FILE`, `--write` copies the listed
  Markdown files of that folder, and no other file, into `OUT/memory` and writes
  their hashes to `OUT/memory.sha256`. The SHA-256 of that file is the digest
  that the owner is shown, and the kit prints it. The kit judges the list and
  every file before it makes anything, follows no link, refuses both options for
  the stand-in and with `--update`, and prints no content of a memory file.
  With the options it also prints two steps between `trust` and `account`:
  `memory-list` shows the owner the list and its digest, and `memory-seed` copies
  the files into the new lead's config folder. It does so once, before the
  sign-in, never over a file that is there and never back, and it checks the
  files in place against the digest that the owner saw. Without the options the
  kit's output is unchanged.
