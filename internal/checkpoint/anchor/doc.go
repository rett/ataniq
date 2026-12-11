// Package anchor holds the authority host's independent copy of a render
// broker's last witnessed position. Restoring both local broker folders can
// otherwise restore a spent budget. A broker checking a fresh challenged
// read can refuse startup if its local journal lacks the held mark. Rolling
// back the authority host's own store is not detectable by this store alone.
//
// Enroll creates one empty slot per Ed25519 instance key. Retire closes that
// key permanently. A render-anchor/1 record signs the canonical broker JSON
// without the signature member, naming the activation epoch, generation,
// sequence and head, witness document digest, predecessor mark and UTC time.
// Previous is null only for the first advance. The store verifies the enrolled
// key, requires the exact held predecessor, a strictly increasing sequence
// and a nondecreasing generation. Only a byte-identical retry of the last
// record recovers its original receipt, including at capacity.
//
// The authority signs a receipt binding the full wire digest, epoch and
// store sequence (enroll and retire also consume sequence numbers). It signs
// refusals for malformed records, unknown or retired keys, lower positions,
// conflicting histories and exhaustion of the store's advance capacity.
// Read authenticates a record or an empty slot under a fresh caller nonce.
// Status also reports the held generation, time and per-slot advance count.
//
// On Linux, Create and Open require a private directory on a filesystem
// supporting flock, atomic rename and durable file and directory fsync.
// Each append stages and syncs the next signed frame, appends and syncs the
// same frame in the journal, renames the staged file over the committed tip
// and syncs the directory. Calls serialize through publication. A storage
// error latches the handle broken until close and reopen. Open proves the
// signed chain from genesis through the separate tip, every transition and
// its original receipt. It discards an interrupted append only beyond the
// proven tip, where the bytes match its signed staged successor. Damage or
// truncation of the committed journal returns ErrDamaged.
package anchor
