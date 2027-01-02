// Package phonectl is what the phone service and the command that sets it up
// share: where its files and sockets are, its settings and its notice key, and
// the link between the two. Both run as the same user on the same machine,
// outside every sandbox.
//
// # Places
//
// [FindPlaces] names three folders, and [Places.Make] makes them. Each is the
// user's own with mode 0700, and nothing follows a link below the user's state
// and runtime folders. None of them is in a folder that an agent can see. The
// state folder ataniq/phone has the settings, the notice key, the list of the
// paired phones and their addresses for notices. It is beside ataniq/local, the
// state root of the agents, and never in it.
//
// # The link
//
// The socket is phone.sock in the folder for it. Package ownsocket says what the
// folder must be, and both ends refuse a peer of another user. Whoever can open
// the socket can pair a phone, so a sandbox must never see that folder.
//
// Each connection carries one call. The client sends the line
// "ataniq-phone-control/1" with its line feed, then a request, and closes its
// half. The server sends an answer and closes. A request and an answer are each
// JSON with its length in front, in four bytes, high byte first. An unknown member,
// a missing or a double one, and anything after the end break the format, and then
// the connection ends without an answer.
//
// The calls are those of [Client]. None answers a question of an agent, and none
// gives its text: the link only says how many are open.
package phonectl
