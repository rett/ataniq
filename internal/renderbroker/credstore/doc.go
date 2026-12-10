// Package credstore is the render broker's credential store: the provider
// API key the owner entered, one per credential label (formats.md sections 1
// and 11, rule 6). It implements the transport's Credentials
// (transport.Credentials), which is the only reader of a key.
//
// # On the disk
//
// The keys live in the folder DirName of the broker's state folder
// (hostlayout RenderStateDir), beside but never under the names of the
// instance key (hostkey's broker.key and broker.key.new). The state folder
// must be a folder, not a link, owned by the running uid with no group or
// world bits. The credentials folder is created there at mode 0700 on first
// use and must then be a folder, not a link, owned by the running uid and
// exactly 0700. Each key is the file named by its label (an identifier of
// section 2.5, so never a dotted name) holding the key bytes alone, at mode
// 0600, owned by the running uid, with one link. A key is written to
// LABEL.new (created exclusively, never through a link), synced, renamed
// onto LABEL and the folder synced; a leftover LABEL.new is removed by the
// next write of that label and never read.
//
// # Entering a key
//
// A key enters only through Store.Enter, the call the broker's operator
// path (root's operator socket) makes with what the owner typed. The ipc
// package does not carry a credential request yet: its request kinds map
// one to one onto rbstate.Broker operations, and the composition that adds
// one routes it to Enter. A key is 1 to MaxKeyBytes visible ASCII bytes
// (0x21 to 0x7e), the bytes an HTTP header value carries unchanged.
//
// # Never shown
//
// The store logs nothing. No error of this package, and nothing it answers
// but Key, holds key bytes: a refused key is described by its rule alone.
// Labels answers labels only. The core never sees a key: it names the label
// in the request (rbstate.Request.KeyLabel) and the transport puts the key
// in the header, so no answer, receipt, lookup or store byte can hold one.
package credstore
