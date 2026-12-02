package assignment

// knownKind reports a binding of a kind this build admits: legacy or managed.
// Any other kind, empty included, is refused, so a kind a later build adds
// never takes the legacy path.
func (b Binding) knownKind() bool { return b.Kind == "legacy" || b.Kind == "managed" }

// Valid reports a holder binding a ledger row may carry: a known kind, every
// identifying member set, and a managed binding's two launch members both set
// or both unset. A reader that decodes a row from outside the ledger checks it
// before it treats the row as one.
func (b Binding) Valid() bool { return b.valid() }
