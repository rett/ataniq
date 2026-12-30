// Package mailboxserve puts one file into the mailbox of a managed lead: the
// program that serves one connection of a delivery.
//
// # Where it runs
//
// A unit installed by root listens on a Unix socket. For each connection it
// starts, as the lead's workload account and inside a bubblewrap view with no
// /proc and no network, one program that calls [Run] with the connection as
// its standard input and output and the journal as its error stream. In the
// view /usr is read-only and the mailbox folder of the lead is bound, writable,
// at /ataniq/mail-in/PROJECT. The lead sees the same folder in its own sandbox
// read-only, as /ataniq/mailbox, so nobody inside can write there. The unit of
// the dev layout is rendered by qualification/devlaunch/agent-kit.sh.
//
// It is the mirror image of exchangeserve and shares the checks of servecheck
// with it. The two views are kept apart: that one holds a lead's tree
// read-only and nothing else, this one holds a mailbox and nothing else, and
// each program refuses the other's view.
//
// # The checks, in order
//
// Each failure writes the refused answer of mailboxwire to the connection and
// the one line "refused WORD" to the error stream, and returns 1. A Config that
// is not valid is refused with the word internal and returns 2.
//
//  1. account: the effective user id is not 0 and is the owner of the mailbox
//     folder.
//  2. listener: the input is a connected Unix stream socket and the output is
//     the same socket.
//  3. hello: one line within 5 seconds, read one byte at a time, at most 256
//     bytes. A line outside the form is refused with hello, another protocol
//     number with version, another project or role than the configured one
//     with project.
//  4. view: the root folder holds exactly usr, bin, lib, lib64, dev and
//     ataniq; ataniq holds exactly mail-in; mail-in holds exactly the
//     project's name. So /proc, /etc, /run, a home, the tree and the login
//     folder are shown absent on every connection. The project's folder is
//     then opened without following a link, and everything after works on that
//     open folder: it must belong to the account, be the root of a mount of
//     its own, and the mount must be writable.
//  5. network: every network interface is a loopback device.
//  6. size: the announced size is at least 1 byte and at most the limit of the
//     kind: result 4 KiB, log 16 KiB, letter 64 KiB.
//  7. body: exactly that many bytes come within 10 seconds, and then the end
//     of the caller's stream. Fewer, later or more is the one word body.
//  8. hash: their SHA-256 is the announced one.
//  9. text: the body passes command.CheckBody, the rule for the text that the
//     desk sends to a lead: valid UTF-8, printable runes and newlines only,
//     something besides blanks, and no marker word. This holds for every kind.
//     Every line of a log also starts with "| " ([mailboxwire.LogPrefix]).
//  10. result: a body of the kind result is exactly the one form of
//     mailboxwire.Result, with the nonce of the hello. One that names another
//     project or role than the configured one is refused with project: the
//     hello says where the caller sends it, the result whose it is.
//  11. busy: the folder is locked (flock on the open folder). Another delivery
//     that holds the lock is waited for, at most 5 seconds.
//  12. odd-folder: the folder is not writable by group or others and holds
//     only plain files of the account with names of the form below, no number
//     and no nonce of a kind twice, and at most one leftover. Anything else (a
//     link, a folder, a FIFO, another name) is a refusal, and nothing in the
//     folder is changed.
//  13. nonce-used: a file with the nonce and the kind is there and holds
//     another body. When it holds the same body the delivery is a repeat: the
//     number of that file is the answer and nothing is written.
//  14. full: with the new file the folder would hold more than 200 files or 16
//     MiB, or the numbers are used up. No file is ever removed to make room: it
//     could be unread.
//  15. write: the file could not be written, for example on a full disk. What
//     was written of it is removed.
//
// The body is never repaired, only refused.
//
// # The file
//
// The name is NUMBER-KIND-NONCE.txt. NUMBER has 8 digits and is one higher
// than the highest in the folder, so a higher number is a later delivery. The
// bytes are first written to the name ".incoming" in the same folder, created
// exclusively, with mode 0444, and synced. That name is then renamed without
// replacing anything (renameat2 with RENAME_NOREPLACE), and the folder is
// synced. So a reader never sees a part of a file under its final name, and a
// name that starts with a dot is not for it. A delivery that died leaves at
// most one ".incoming", a plain file; the next one, which holds the lock,
// removes it before it writes its own.
//
// The first line of a letter and of a log is written here and not by the
// caller ([FirstLine]): it says where the text comes from and that it approves
// nothing. The body follows as it came. A result has no such line; it is one
// JSON object.
//
// When the folder cannot be synced after the rename, the file is there but may
// not outlive a crash of the machine. Then nothing is answered and the journal
// gets "unclear": the caller says unclear too, and the same delivery again
// syncs the folder and gets the number.
//
// # What it writes
//
// The connection gets one line of mailboxwire. The error stream gets one line,
// before the answer, so that it is there even when the caller has gone:
//
//	delivered kind=KIND number=NUMBER size=BYTES project=PROJECT role=ROLE
//	repeated kind=KIND number=NUMBER size=BYTES project=PROJECT role=ROLE
//	unclear kind=KIND number=NUMBER size=BYTES project=PROJECT role=ROLE
//	refused WORD
//
// BYTES is the announced size of the body. No line holds a byte of a body, a
// nonce, a hash or a name from the folder.
//
// # What it does not check
//
// The caller's account is not checked here, as in exchangeserve: the door is
// the socket, and its owner and mode decide who may connect. Any process of an
// account that may connect can deliver.
//
// The lock is one that a reader can take as well: a process of the lead that
// opened the folder can hold it and so make deliveries fail with busy. It
// harms only its own mail, and no file is lost by it.
//
// The time limits here bound the caller. A file system that hangs is bounded
// only by a limit of the unit on its run time, which whoever writes the unit
// must set.
//
// # The fields for tests
//
// Every outside fact that Run uses is taken through an exported field of
// [Config] that only tests set and whose zero value means the real fact:
// ViewRoot, Mount, Interfaces, Geteuid, CheckSocket, HelloTimeout, BodyTimeout
// and LockTimeout. A command sets none of them.
package mailboxserve
