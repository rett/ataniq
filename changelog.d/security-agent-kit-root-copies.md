- The dev agent kit's `agent`, `inputs` and `check` steps no longer trust `OUT`,
  which the account that ran the kit can change after the kit's check. `agent` and
  `inputs` copy each file with mode 0600 beside its final name, compare the
  copies with SHA-256 values in the step's own text, and only then give them their
  modes and names, so a link swapped into `OUT` shows no file of root's and a file
  in use is replaced whole or not at all. When a copy differs, or a folder has the
  name of one of the three files, none of the three is installed. When a rename
  fails, the step says that some may be new and is typed again. The kit hashes the
  file that `--pasta` leads to for this. `check` compares with values in its text
  and no longer with `OUT/SHA256SUMS`, and says that the copy of pasta is not among
  its files. The installed files, owners and modes are the same. `inputs` leaves a
  skill generation that is there as it is with every GNU `mv`, so the step may be
  typed again. It stops when a link or a file has the generation's name, or when the
  rename fails, and removes its stage folder.
