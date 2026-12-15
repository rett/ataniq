package rbstate

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// Operator configuration, rotation and the operator policy-disagreement exit
// (formats.md sections 1 and 14).
//
// An operator change carries either key_entries, which replace the key
// entries of the current configuration, or config, a whole configuration
// (owner pin, version, installed packs, key entries and limits). After the
// clock check (CLOCK_ROLLBACK):
//
//   - While the policy agrees, the change is applied and, in the same
//     witnessed step, every stored qualification that no longer verifies
//     under the new configuration (owner pin and installed pack) is pruned
//     from the store and the witness together (vector 69n). A pin rotation
//     or a pack removal therefore never leaves a qualification under the old
//     pin or pack (vectors 69l, 69m, 70). Envelopes keep the pin that
//     accepted them, so a rotation never disturbs a live one.
//   - While the policy disagrees, the change is accepted only when its
//     resulting configuration equals the witnessed configuration (vectors
//     38b-key-policy-restore, 69d). The step restores the store's
//     qualifications to exactly the witnessed records, removing any outside
//     the set and putting back any the restore lost (vectors 38c, 69l, 69o,
//     70e), so it always restores agreement and never changes the witnessed
//     policy. When it follows a deferred startup, the deferred startup checks
//     and recovery run in the same operation. Any other change answers
//     STORE_STALE and changes nothing (vector 69r).

// Operator applies an operator change: key entries or a whole configuration
// (section 1).
func (b *Broker) Operator(change []byte) Answer {
	end, down := b.beginPolicy()
	if down != nil {
		return *down
	}
	defer end()
	apply, err := ParseOperatorChange(change)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	var restored bool
	now, unlock := b.clocked()
	err = b.CommitGlobal(now, func(s *StoreDoc, w *WitnessDoc) error {
		next := apply(s.Config)
		if PolicyAgrees(s, w) {
			s.Config = next
			b.prune(s)
			return nil
		}
		digest, err := configDigest(next)
		if err != nil || digest != w.Policy.Config {
			return refusal(rbrecord.StoreStale)
		}
		s.Config = next
		s.Qualifications = maps.Clone(w.Policy.Qualifications)
		restored = PolicyAgrees(s, w)
		return nil
	})
	unlock()
	if err != nil {
		return refusedBy(err)
	}
	ok := answer("ok")
	if restored {
		return b.resume(ok)
	}
	return ok
}

// ParseOperatorChange reads an operator change: an object with exactly one
// member, key_entries or config, each in the closed schema of the store's
// configuration. It returns the change as a function of the current
// configuration.
func ParseOperatorChange(change []byte) (func(Config) Config, error) {
	o, err := rbjson.Parse(change)
	if err != nil {
		return nil, err
	}
	if len(o) != 1 {
		return nil, errors.New("an operator change has exactly one member")
	}
	member := slices.Collect(maps.Keys(o))[0]
	raw, err := json.Marshal(o[member])
	if err != nil {
		return nil, err
	}
	switch member {
	case "key_entries":
		var entries map[string]KeyEntry
		if err := decodeStrict(raw, &entries); err != nil {
			return nil, err
		}
		return func(c Config) Config {
			c.KeyEntries = maps.Clone(entries)
			return c
		}, nil
	case "config":
		var config Config
		if err := decodeStrict(raw, &config); err != nil {
			return nil, err
		}
		return func(Config) Config { return config }, nil
	}
	return nil, errors.New("unknown operator change " + member)
}

// prune removes every stored qualification that does not verify under the
// store's configuration. It runs in the write that changes the
// configuration, so the witness takes the pruned set with it.
func (b *Broker) prune(s *StoreDoc) {
	for digest, stored := range s.Qualifications {
		if !b.verifiesStored(s.Config, stored) {
			delete(s.Qualifications, digest)
		}
	}
}

// configDigest is the witnessed form of a configuration: the digest of its
// canonical bytes.
func configDigest(c Config) (string, error) {
	p, err := PolicyOf(&StoreDoc{Config: c})
	return p.Config, err
}
