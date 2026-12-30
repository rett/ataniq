// Package mailboxconnect is the calling side of a mailbox delivery: the
// program that the coordinating lead's account runs to put one file into the
// mailbox of a managed lead. The other side is mailboxserve.
//
// # The steps of [Run], in order
//
//  1. file: the file is opened without following a link at its last name. It
//     must be a plain file of the calling account, and it is read once. More
//     bytes than the kind allows, or none, is refused with size. A file of the
//     kind log is a raw log of any size: its end is made fit for a delivery
//     ([EscapeLog]), and there is no other way for a log. One in which the
//     marker word of a message remains is refused with text.
//  2. secret: a log or a letter that holds one of the Markers is refused. This
//     is a plain search for those bytes in what would be sent, so a key that is
//     split, re-encoded or of another kind passes.
//     project: a result that names another project or role than the Config is
//     refused. The service refuses it too.
//  3. socket: the path is absolute, clean and at most 107 bytes; its folder is
//     a real folder of root, not writable by group or others; the last name is
//     a socket.
//  4. connect: the dial succeeds within 5 seconds.
//  5. peer: the listener's user id, as the kernel recorded it, is root's.
//  6. The hello and the body are sent, within 15 seconds, and the write side is
//     closed. The one answer line must come within 30 seconds after that,
//     which is more than the service takes with every limit of its own used up.
//
// # What it prints
//
// Exactly one line on standard output:
//
//	delivered NUMBER
//	refused WORD
//	unclear
//
// WORD is a word of the closed lists of mailboxwire, never bytes that the
// other side chose. The exit status is 0, 1 and 3 in that order, and 2 for a
// Config that is not valid, which prints a line on standard error alone.
//
// "unclear" means that every byte of the body went out and no answer in the
// form came back: the file may be there or not. It is never reported as
// delivered. The same delivery again, with the same nonce, is the way to find
// out: the service answers with the number of the file that is there, or
// delivers it now. When the body did not go out as a whole, the service cannot
// have delivered it, and the word is no-answer (or reply, for an answer
// outside the form).
//
// # The fields for tests
//
// WantFolderOwner, WantListener, Peer and Limits are for tests only, and their
// zero value is the production value. A command sets none of them.
package mailboxconnect
