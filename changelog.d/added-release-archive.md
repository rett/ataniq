- `ah-release build` also writes the release archive `ID.tar` beside the
  release folder and prints its size and SHA-256 (`archive ID.tar (N
  bytes) sha256 HEX`): one canonical, uncompressed USTAR file of the
  folder, entries sorted by path with every folder first, only folders
  and regular files, owner 0 with no names, time 0, no PAX or GNU records,
  folders and `bin/` files 0755 and every other file 0644, so a second
  builder of the same inputs writes the same bytes and one digest covers
  the content, the modes and the folders. A name is now at most 100 bytes
  and a path must fit a USTAR header (`bad-name`), a folder of the source
  other than `bin`, `etc` and `share` may not be empty (`empty-folder`),
  and an existing `ID.tar` is refused like an existing folder (`exists`).
