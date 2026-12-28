//go:build linux && !ataniq_devlaunch

package launcher

import (
	"context"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/launcher/brokerwire"
)

// The release counterpart of devlaunch_linux.go. A release build has no
// waiver-uses record: the store is a type with no member, opening it reads and
// writes nothing, and every call the server makes on it is a no-op.

// usesStore is the dev launch build's waiver-uses record: none in a release
// build.
type usesStore struct{}

// openUses opens nothing: a release launcher keeps no waiver-uses record.
func openUses(*Config, *consumedStore) (*usesStore, error) { return nil, nil }

// Close releases nothing.
func (*usesStore) Close() {}

func (*usesStore) checkpointDue() {}

// note records nothing.
func (*usesStore) note(*reqCtx, *connIdent, byte, brokerwire.Request, *Refusal) {}

// check refuses nothing: a release launcher has no per-start marker check and no
// clock rule of its own.
func (*usesStore) check(*reqCtx, *activation.Verified) *Refusal { return nil }

func (*usesStore) deadlinePassed(*activation.Verified) bool { return false }

// beforeStart records nothing and refuses nothing.
func (*usesStore) beforeStart(*reqCtx, launchrec.Verified, *activation.Verified, uint64) *Refusal {
	return nil
}

func (*Server) watchDevExpiry(context.Context) func() { return func() {} }

func (*usesStore) expiryTerms(byte, string, string) map[*obs]bool { return nil }

func operationKind(kind byte) byte { return kind }
