//go:build linux && !ataniq_devlaunch

package launcher

// The release counterpart of devlaunch_linux.go. A release build has no
// waiver-uses record: the store is a type with no member, opening it reads and
// writes nothing, and every call the server makes on it is a no-op.

// usesStore is the dev launch build's waiver-uses record: none in a release
// build.
type usesStore struct{}

// openUses opens nothing: a release launcher keeps no waiver-uses record.
func openUses(*Config) (*usesStore, error) { return nil, nil }

// Close releases nothing.
func (*usesStore) Close() {}
