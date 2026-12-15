// Package client is the render broker's client for its two sockets: the gate
// socket that qargi's gate reaches and root's operator socket (package ipc
// holds the server and the frames).
//
// # One exchange
//
// A connection carries one exchange, as the server serves it: the client
// dials the socket's path, reads the server's hello with the sender's
// credentials (SCM_CREDENTIALS) and checks that the hello names the socket
// it meant and comes from the broker's account (Config.BrokerUID), sends one
// request and reads one reply. The server closes the connection after it.
// A server that does not admit this process closes the connection before its
// hello, which the client reports as ErrNotAdmitted.
//
// The bounds are the server's: a request frame of at most MaxRequest bytes
// (refused before a byte is sent), a reply frame of at most MaxReply bytes
// (refused after its four length bytes, before the client allocates), and a
// deadline over the whole exchange (Config.Timeout) and the caller's
// context.
//
// # Records
//
// Signed records travel as their exact bytes: the client never parses,
// canonicalizes or re-encodes a record it sends, and the broker alone judges
// it. ReadRecordFile reads a record file as it is, without trimming a byte.
// Every record of an answer is returned as the exact bytes the broker made.
//
// # Keys
//
// EnterKey sends an enter_key request on the operator socket. The key is
// never part of an error of this package, and the client clears the frame
// that carried it once it is written. The caller clears its own copy.
//
// # What the client never shows
//
// The errors of this package hold no byte the server sent: a refusal is
// reported by its code (Refusal), and only when the code is of the form of
// a code. The answers of the broker hold no URL and no credential by the
// specification; a caller that prints an answer still prints only the
// fields it means to (cmd/ataniq-render does). The one provider value a
// lookup shows is the plain job id, through ShownJobID, which withholds an id
// that is not plain visible ASCII or that holds a URL.
package client
