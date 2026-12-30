# An exchange with a holder of launch-auth version 3

These files are the exact payloads of one authenticated status call on a managed
holder's control socket, one file for each frame, with no trailing newline:

1. `offer.json`: the daemon's offer.
2. `hello.json`: the holder's hello, with its proof.
3. `proof.json`: the daemon's proof.
4. `request.json`: the daemon's status request.
5. `status.json`: the holder's answer.

All values are made up. The secret is the 32 bytes 0x10 to 0x2f. The files were
taken from the holder's own test server when version 3 was the newest. In
`status.json` the title, the released start and the members `takes_messages` and
`takes_interrupt` were then put in, as a released managed lead has them. The two
MACs were computed a second time outside Go.

`TestHolderAuth3Transcript` plays the daemon's side against them. A lead can run
on while its daemon is replaced by one of a newer build, and its holder then
still speaks as these files do. So the files stay as they are for as long as a
daemon takes back holders of version 3. A new version gets a folder of its own.
