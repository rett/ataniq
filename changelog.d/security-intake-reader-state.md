- `ataniq-intake init --readers` makes an exchange mirror that a group may read.
  Root prepares the state root for it, with the group of the readers and mode
  02750; one of any other mode is refused and nothing is made. The mirrors
  folder gets mode 02750, and one that exists with another mode, or with another
  group than the state root, is refused. Everybody in the group reads all the
  collected commits of the project and can write nothing. Without the flag
  `init` makes a mirror for the calling account alone, as before, and no
  existing mirror changes.
- `ataniq-intake branches`, `review` and `verify` take `--state-owner UID` and
  then read the state root and the mirror of that account, which must belong to
  it, must not be writable by their group and must give others nothing. The
  account is named by its number only; any other value, an empty one too, is a
  usage error. The records and work folders stay the caller's own. `init`,
  `fetch` and `integrate` do not have the option. Without it the three work as
  before, on a state that the caller owns.
