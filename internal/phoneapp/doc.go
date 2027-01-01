// Package phoneapp is the web app that the user of this machine opens on their
// own phone: it shows the questions of the agents and takes the answers, shows
// the agents and the last results of their jobs, and stops an agent. It is an
// http.Handler with its state. It has no command, no listener and no clock.
//
// # What the caller does
//
// The caller listens on this machine only, behind a local proxy that ends TLS
// and keeps the Host header, and sets the timeouts of the server. It gives the
// one origin and the relying party id of the passkeys.
//
// To pair a phone it calls [App.StartPairing] and shows the code. Once
// [App.Pairing] has words, it shows them, and the user compares them with the
// words on the phone. Only [App.ConfirmPairing] puts the key on the list. A
// phone that is lost is revoked in the key list, which ends its sessions and its
// notices with the next request. Then [App.ForgetNotices] deletes its addresses.
//
// [App.Run] sends the notices, and [App.TestNotice] one that says it is a test.
// Nothing else reaches the network.
//
// # What holds
//
//   - Nobody gets past the pages "Pair" and "Sign in" without a passkey of the
//     list, used with the face, finger or passcode of the user.
//   - An answer names a question and the digest of the text that was shown.
//     Nothing here changes access, folders, keys or sign-ins of an agent.
//   - A request for another host or from another origin is refused, and every
//     change is a POST with a token that only a page of the app holds.
//   - The text of an agent is set by html/template, in an element of its own,
//     and never in a header, a script or an address.
//   - The address and the user that a proxy names are written to the log and
//     used for nothing else. The limits therefore count all visitors together: a
//     stranger who can reach the address can use up the tries of a pairing or
//     hold up a sign-in, but gains nothing by it.
//
// # What it is made of
//
// Questions come from localask, passkeys are checked by credkind and kept by
// seatkeys, the code and the words are seatpair's, and webpush sends. The
// package seatauth is not used: it ties each call to a gate, a session of that
// gate and a principal, and it takes a second phone only with a signature of the
// first. What is new here in its place is the check of a registration's client
// data, the store of the challenges and the sessions.
package phoneapp
