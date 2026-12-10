// Package hostkey holds the render broker's own keys on the host: the broker
// instance key, an Ed25519 key that signs receipts and registration
// acknowledgements (the core's Signer), and the owner's pin, the root-owned
// render-signers file that names the one owner key allowed to sign the five
// render-* SSHSIG record formats.
//
// The instance key is created on the broker's first start in its state
// folder (hostlayout RenderStateDir) and never overwritten. The folder must
// be 0700 and owned by the running uid; the key file holds the 32-byte
// Ed25519 seed at mode 0600, and no symlink is followed at either path. The
// caller prints PinText once the key is created, so the owner can pin the
// fingerprint as broker_key_id.
//
// The pin file (hostlayout RenderSignersPath) is read the way the activation
// signers file is: at most 4 KiB, exactly one allowed-signers key line, one
// namespaces option and an ssh-ed25519 key. Root must own it, group and world
// must not be able to write it, and it must not be a symlink. The operator
// configuration's owner_pin must equal it (Pin.Check).
package hostkey
