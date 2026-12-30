//go:build linux && !ataniq_devlaunch

package leaddaemon

import (
	"context"
	"testing"
)

func TestManagedRetireOff(t *testing.T) {
	const op = AdminOp("devlaunch.retire")
	if kind, ok := AdminOpKind(op); ok {
		t.Fatalf("release has the retire wire kind %#x", kind)
	}
	if op, ok := adminOpOfKind(0x42); ok {
		t.Fatalf("release reads the retire wire kind as %s", op)
	}
	_, err := (&Admin{}).devOperation(context.Background(), op, func(any) error {
		t.Error("release decoded a retire's params")
		return nil
	})
	if r, ok := err.(*adminRefused); !ok || r.word != AdminUnknownOp {
		t.Fatalf("release answers a retire with %v, want %s", err, AdminUnknownOp)
	}
}
