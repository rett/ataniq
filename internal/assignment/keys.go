package assignment

import (
	"cmp"
	"slices"
)

// Keys returns the key of every row of the ledger, sorted by home, then
// project, then role, each compared byte by byte. The slice is the caller's: a
// change to it changes neither the ledger nor a later call's result.
func (l Ledger) Keys() []Key {
	keys := make([]Key, 0, len(l.rows))
	for k := range l.rows {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b Key) int {
		return cmp.Or(cmp.Compare(a.Home, b.Home), cmp.Compare(a.Project, b.Project), cmp.Compare(a.Role, b.Role))
	})
	return keys
}
