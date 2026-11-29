// Package homegate is the socket protocol between the home process and the
// daemon (section 2 of the N1 note): a strict codec over Unix stream sockets,
// a handshake in which both sides sign a transcript, a client, a server and
// the Backend interface the home implements.
//
// The server takes the peer's credentials through [peercred.Reader] before it
// reads a byte: the user id must be the enrolled daemon's, and the peer's
// control group the daemon's unit. A peer that fails either, or any check of
// the handshake, is closed without a reply, so nothing it sends reaches the
// Backend. The handshake is
//
//	C hello        {proto_min, proto_max, authority, incarnation, store, key_id, client_nonce}
//	S hello-home   {proto, ledger, log_id, home_key_id, server_nonce, home_sig}
//	C hello-proof  {client_sig}
//	S ready        {session_key_id, fence, witness, home_sig}
//
// with the transcript T = SHA-256(hello ‖ hello-home without home_sig), each
// part its canonical JSON. home_sig of hello-home is the home key's SSHSIG
// over T in namespace [NamespaceHome]; client_sig is the instance key's SSHSIG
// over T in [NamespaceClient]; ready's home_sig is over T ‖ body in
// [NamespaceHome], and the Backend's witness read for it happens only after
// the proof verified. Every later reply but pong, a refusal included, is
// signed in [NamespaceReply] over T ‖ seq ‖ body, so a reply cannot be moved to
// another connection or another request. A pong is not signed: it is a
// liveness probe only, and a client must not take it as proof that the home is
// there. Signatures are OpenSSH SSHSIG, made and
// checked with the helpers of internal/assignment/wire; the daemon signs
// through internal/instanceid.
//
// Frames are those of the subpackage [frame], which the admin socket reuses.
// Counters travel as decimal strings. Requests carry a sequence number that
// must rise strictly within a connection; a repeat or a lower number is
// refused as malformed and the connection closes.
//
// The package imports no lead package (leadregistry, leaddaemon, leadunit);
// the Backend's request and reply bodies keep the structured members that the
// ledger and the launch log own (keys, heads, holders, units) as canonical
// JSON for the backend to decode, so this package does not depend on them.
package homegate
