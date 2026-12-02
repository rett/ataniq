// Package homewitness is the daemon's verifier of the home's witness view: the
// implementation of the homeclient.Witness port (N1 section 2.4, "At the
// daemon").
//
// What it proves. A view that verifies carries the witness's own signed
// receipt of a session read, signed under the pinned witness key, for the
// pinned slot and slot epoch, on the pinned ledger and home key, made by the
// slot's current session key (so the home holds that session), and, when the
// view is nonce-bound, made for this connection's nonce: the receipt's
// challenge is the one the caller computed from its own nonce and transcript.
// When the witness signed the boot the home claimed on, it is the view's boot.
// Verify returns the session key ID and fence of the signed state, which
// homeclient compares with the home's signed ready.
//
// What it does not prove. The age of the view: homeclient judges it from the
// home's sent_boottime_ns. For an unbound view (the home's cached view, served
// when its read budget is spent), which read it was, beyond the same session
// and fence: its challenge is not the daemon's and is not compared, and N1
// judges that view by age only.
//
// It reaches no witness, reads no file and opens no socket: it verifies the
// receipt the home carries. The dev build uses it unchanged, with the dev
// witness's pinned key. The daemon must not import internal/homeserve, whose
// closure is the home's; the receipt's text form and opener are
// internal/checkpoint's, which is why this leaf exists.
package homewitness
