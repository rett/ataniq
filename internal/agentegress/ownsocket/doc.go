// Package ownsocket makes and reaches a Unix socket that only its own user can
// use: in a folder of that user with mode exactly 0700 and no link in its path,
// with mode 0600 itself.
//
// The modes do not say who is at the other end. Both sides must compare PeerUID
// with their own user before they trust a connection.
package ownsocket
