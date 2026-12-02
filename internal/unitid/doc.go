// Package unitid holds the U1 unit tuple of a managed launch, its canonical
// bytes, its SHA-256 digest and the one-use systemd unit names derived from
// it: "ataniq-m2-<32 hex>-<purpose>.service", with the closed purpose set
// {holder, workload}.
//
// The package is pure computation. It does no I/O, calls no systemd, opens no
// socket and holds no state. It imports only the standard library and carries
// no build constraint, so the launch record, the launcher, the unit model and
// the registry can all import it without importing one another.
//
// A derived name proves nothing by itself. Only recomputation from a signed
// launch record binds a name to a launch: the record carries the tuple, the
// holder recomputes the digest and the names from it, and compares. The
// package therefore has no function that maps a name back to a tuple;
// [ParseName] reads only the syntax of a name and says so in its own doc. The
// description of a managed unit is display text for people and is never
// parsed.
//
// The role grammar here is strict and its own: it accepts exactly the
// canonical strings the lead role package accepts ("supervisor",
// "<project>/lead" and "<project>/coord/<feature>"), and applies no reserved
// prefix; that is the caller's rule. A test in the external test package
// holds the two grammars equal.
//
// Every refusal wraps [ErrInvalid] and names the member that failed.
package unitid
