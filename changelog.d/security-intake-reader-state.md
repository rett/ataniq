- `ataniq-intake init --readers` makes an exchange mirror that a group may read.
  Root prepares the state root for it, with the group of the readers and mode
  02750; one without the setgid bit, or that gives others anything, is refused
  and nothing is made. The mirrors folder gets mode 02750. Everybody in the
  group reads all the collected commits of the project and can write nothing.
  Without the flag `init` makes a mirror for the calling account alone, as
  before, and no existing mirror changes.
