// Package asklink takes a question of an agent from the agent's network helper
// to the service that shows it to the user, and brings the answer back. Both run
// as the same user on the same machine, outside every sandbox.
//
// The socket is ask.sock in a folder that the caller names. Package ownsocket
// says what the folder must be, and both ends refuse a peer of another user.
// Whoever can open the socket can ask in the name of any agent, so a sandbox
// must never see that folder.
//
// Each connection carries one question. The client sends the line
// "ataniq-ask/1" with its line feed, then the agent's name, then the JSON of the
// client's permission hook. The server sends localask.Result.JSON and closes.
// Each of the three is its length in four bytes, high byte first, and as many
// bytes; none is empty. Neither side sends anything else. Whatever breaks these
// rules ends the connection without an answer, and that is no decision.
//
// The name comes from the helper, which has it from its own command line. A name
// in the JSON counts for nothing.
//
// The connection is the question's life. When one side goes away, also by a
// crash, the other side's wait ends at once: the server's context ends, and the
// client has no decision. Nothing is asked again after a restart.
package asklink
