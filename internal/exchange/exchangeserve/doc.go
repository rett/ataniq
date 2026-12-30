// Package exchangeserve is the checked start: the program that serves one
// connection of the exchange on the side of a managed lead's clone.
//
// # Where it runs
//
// A unit installed by root listens on a Unix socket. For each connection it
// starts, as the lead's account and inside a bubblewrap view with no /proc
// and no network, one program that calls [Run] with the connection as its
// standard input and output. In the view /usr and the lead's tree (at
// /ataniq/clone/PROJECT) are read-only. The view's own root folder (with the
// folders on the way to the tree) and the small /dev are memory folders of
// the instance, empty of host files and gone when it ends; the process can
// write there, and the unit's memory limit counts what it writes. Not
// everything in the view is read-only. Run checks its view, walks the clone
// and measures it, and only then replaces the process with git-upload-pack.
//
// The unit hands the socket over in blocking mode, and a blocking
// descriptor takes no deadline. So the time limit of the hello does not rest
// on a deadline of the file: before each one-byte read Run polls the
// descriptor with the time left. The final step puts the descriptor in
// blocking mode (it may arrive non-blocking in a test), so git always takes
// it over blocking.
//
// The unit passes the connection on descriptors 0 and 1 and the journal on
// 2. Git gets the connection on 0 and 1, /dev/null on 2 and nothing else:
// the final step marks every descriptor from 3 up close-on-exec
// (close_range with CLOSE_RANGE_CLOEXEC, Linux 5.11; on an older kernel
// every open one below the limit of open files, at most 65536). When the
// start fails, the journal is put back on 2 before Run writes the refusal.
//
// # The checks, in order
//
// Each failure writes the refused answer of exchangewire to the connection,
// the one line "refused CODE" to the error stream, and returns 1. A Config
// that is not valid, a Clone that is not ROOT/ataniq/clone/PROJECT included,
// is refused with the code internal and returns 2.
//
//  1. account: the effective user id is not 0 and is the owner of the Clone
//     folder.
//  2. listener: the input is a connected Unix stream socket and the output
//     is the same socket (same device and inode).
//  3. hello: one line within 5 seconds, read one byte at a time, at most 160
//     bytes. A line outside the form is refused with hello, another protocol
//     number with version, another project or role than the configured one
//     with project.
//  4. view: the root folder holds exactly usr, bin, lib, lib64, dev and
//     ataniq; ataniq holds exactly clone; clone holds exactly the project's
//     name, a real folder on a mount with the read-only flag. So /proc,
//     /etc, /home, /run and /tmp are shown absent on every connection.
//  5. network: every network interface is a loopback device. A list that
//     cannot be read is a refusal.
//  6. hostile-tree: the clone passes clonecheck.
//  7. source-size: the clone's .git/objects is at most MaxSource bytes and
//     2 000 000 entries, and every entry there, the folder itself included, is
//     a regular file or a real folder. One walk from the folder that check 6
//     opened holds both ([safefs.Root.PlainTreeSize]), so what is measured is
//     what was checked. A limit is refused with source-size. A symlink (which
//     git would follow out of the measured tree), a FIFO, a socket or a device
//     is refused with hostile-tree and never opened. A tree that is over a
//     limit and holds such an entry too gets the code of what the walk meets
//     first; both are refusals. A walk that fails for another reason, as a
//     walk may while the lead writes an object, is tried again, three walks in
//     all; when the third fails too the code is hostile-tree. Check 6 has seen
//     .git/objects as a real folder; a regular file put in its place since
//     then passes as a tree of one file, in which git finds no object. The
//     rule on the entries is the serving side's own: clonecheck asks for
//     single names and lists no folder.
//  8. git: /usr/bin/git-upload-pack is there and may be executed, checked
//     in both modes so that a measure shows it too.
//  9. A measure is answered with the size line and returns 0. A pack is
//     answered with the ok line, writes "served pack project=P role=R
//     source=N" to the error stream and replaces the process with
//     /usr/bin/git-upload-pack --strict --timeout=60 CLONE/.git, with a fixed
//     environment (see [Run]), the socket as its standard input and output
//     and /dev/null as its error stream. After the ok line only git writes
//     to the socket: a start that still fails writes "refused git" to the
//     error stream alone and returns 1. The --timeout of git-upload-pack
//     does not bound a silent caller under protocol version 2 (tried with
//     git 2.56: it waits for the end of the caller's stream). The
//     launcher's idle limit closes the connection, which is that end, and
//     git then ends. A caller that keeps its end open without such a limit
//     is bounded only by a limit of the unit on its run time
//     (RuntimeMaxSec).
//
// # What it writes
//
// No line that Run writes holds a path, a name or a byte of the clone: the
// connection gets the lines of exchangewire and the error stream gets the
// fixed lines above, whose only words from outside are the configured
// project and role and the counted size. Git's error stream never reaches
// the error stream of Run: git quotes repository text in its errors, and a
// lead can write a secret there.
//
// # What it does not check
//
// The caller's account is not checked here, on purpose. Inside a user
// namespace the peer's user id may not read as itself, and the door is the
// socket: its owner and mode decide who may connect. The launcher of the
// collecting side checks the listener's account the other way.
//
// The walk of check 7 holds for the moment it ran. The lead can change the
// clone after it, before or while git reads it (git opens CLONE/.git by its
// path). So the size limit and the rule on the entries refuse the plain cases
// early and are not a wall. What bounds the rest is the view, the clone's own
// account, the unit's limits, and the collecting side's limits and checks on
// what arrives.
//
// Beyond the names that clonecheck looks at, only the entries of .git/objects
// must be plain. HEAD, config, packed-refs and the refs may be links or FIFOs.
// Git runs as the clone's own account in the view, and the clone's config can
// name any file of the view by an include, so a link there reaches nothing
// more. A FIFO there makes git wait, which costs the lead's own connection.
// The launcher's idle limit ends that connection but not the git that waits on
// the FIFO, which does not see the end of the stream; only a limit of the unit
// on its run time (RuntimeMaxSec) ends that process, and a limit on memory or
// tasks does not. The unit is not part of this package: whoever writes it must
// set that limit. A check of a few names beside a config that the lead writes
// would look like a wall and be none.
//
// # The fields for tests
//
// Every outside fact that Run uses is taken through an exported field of
// [Config] that only tests set and whose zero value means the real fact:
// ViewRoot (the view's root folder), ReadOnly (the mount flags of the
// clone), Interfaces (the list of network interfaces), Geteuid (the
// effective user id), CheckSocket (the socket test of the input and output),
// HelloTimeout (the clock of the hello), CanExec (the check of the program)
// and Exec (the final step). They are exported so that the end-to-end test
// of a command, in another package, can run Run for each connection of a
// test listener. A command sets none of them.
package exchangeserve
