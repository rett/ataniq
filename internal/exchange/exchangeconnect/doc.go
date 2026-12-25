// Package exchangeconnect is the launcher of the collecting side of the
// exchange: the program that git starts in place of git-upload-pack, and the
// measure that the fetch runs before it.
//
// [Run] checks the socket, connects, checks the listener's account, sends
// the hello of exchangewire and reads one answer line. A measure prints the
// size of the answer and ends. A pack relays git's stream both ways, parses
// nothing of it, and returns as soon as the stream from the socket has
// ended, without waiting for the end of standard input.
//
// # The checks, in order
//
//  1. socket: the path is absolute, clean and at most 107 bytes; the folder
//     that holds it is a real folder of the wanted owner (root) and not
//     writable by group or others; the last name is a socket (lstat, no
//     link followed).
//  2. connect: the dial succeeds within 5 seconds.
//  3. peer: the listener's user id, as the kernel recorded it
//     (internal/peercred), is the wanted one (root).
//  4. The hello is sent; one answer line of at most 160 bytes must come
//     within 15 seconds. It is read one byte at a time, so that no byte of
//     git's stream is taken. No byte at all is no-answer; a line outside the
//     forms or the closed list is reply. A refusal of the serving side is
//     printed with its code.
//  5. A measure needs the size line and prints the number and a newline on
//     standard output; an ok line is reply.
//  6. A pack needs the ok line; then standard input is copied to the socket
//     and the socket to standard output. The end of standard input closes
//     the write side of the socket only. Run returns as soon as the copy
//     from the socket has ended, after it closed standard output, without
//     waiting for standard input: 0 after a clean end, 1 when the copy
//     broke (git, which reads the stream, says what broke). 120 seconds
//     without a byte in either direction is idle.
//
// Every refusal prints "ataniq-intake connect: refused: CODE" on standard
// error and returns 1. The code is always a word of the closed lists of
// exchangewire, never bytes that the other side chose. A Config whose
// project or role is not a name is a usage fault and returns 2.
//
// # The fields for tests
//
// WantFolderOwner, WantListener, Peer and Limits are for tests only, and
// their zero value is the production value: root as the owner of the
// socket's folder and as the listener, the system's peer reader and the
// limits above. They are exported so that the test of a command, in another
// package, can start the test binary as the launcher against a socket and a
// folder the test user owns. A command sets none of them.
package exchangeconnect
