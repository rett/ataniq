// Package ipc is the render broker's local IPC server: the gate socket that
// qargi's gate reaches and root's operator socket, both Unix stream sockets.
//
// # Frames
//
// A frame is a 4-byte big-endian length and then that many bytes of
// canonical JSON (formats.md section 2.2): one object, members sorted, no
// white space, integers only. The reader refuses a length of 0 or one over the
// socket's limit after the four length bytes, before it allocates, and a body
// that does not parse strictly (section 2.1) or is not exactly its own
// canonical encoding. Every frame names its format, "render-ipc/1", and its
// kind.
//
// Signed records travel as standard base64 strings of their exact bytes, in
// both directions: the request's record (and an import's receipts) reaches
// the broker byte for byte as the client sent it, whatever its white space,
// member order or escaping, and every record of an answer (receipts, history,
// the ack, the output and the lookup) reaches the client byte for byte as the
// broker made it. The server never parses, canonicalizes or re-encodes a
// record; the broker alone judges it, so a record that is not valid JSON is
// the broker's MALFORMED, not a refusal of the frame.
//
// # Connections
//
// A connection carries one exchange: the server reads the peer's credentials
// before it reads or writes a byte and closes a peer it does not admit with
// nothing written; it then sends a hello frame with its own credentials
// (SCM_CREDENTIALS), reads one request, runs it and writes one reply, and
// closes. Nothing after the first request is read. A request that does not
// start within the idle limit, or whose frame does not complete within the
// started limit, ends the connection with nothing written. The number of
// connections served at once is bounded per socket; another is closed at
// once.
//
// The gate socket admits a peer only when a configured gate peer names its
// user and its process passes that gate peer's admission walk, the hook
// port's (internal/peeradmit): the pidfd's process, its leader alive and not
// a zombie, no more than 4096 threads, the leader and every thread in the
// gate peer's control group (exactly the unit, or the unit and below it),
// and the pidfd still alive after the reads. It serves a request only when
// the project and role it carries are those of a gate peer that admitted the
// connection. Root is never a gate peer. The operator socket admits root alone. The qualify and
// operator requests are served on the operator socket only; the gate's signed
// requests (launch, execute, status, complete, receipts, output, stop) on the
// gate socket only; the owner-signed records (register, reconcile, lookup,
// release) and import on both.
//
// # Sockets
//
// In production both sockets are made by the system manager and inherited
// (socket activation); the server checks the descriptor and the folders
// before it builds a listener, and never binds, creates, changes or removes a
// file there. [Listen] binds a socket on a path, for tests.
package ipc
