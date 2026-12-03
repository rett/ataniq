package main

import (
	"context"
	"encoding/json"
	"slices"

	"ataniq/internal/clientapi"
)

func revocation(op string) bool {
	return op == clientapi.OpWindowClose || op == clientapi.OpDeskLock
}

func (s deskState) operationTarget(op string) string {
	if !revocation(op) {
		return s.row().Target
	}
	return s.directoryTarget()
}

func (s deskState) directoryTarget() string {
	// Directory() has checked that hello names at most one list target.
	for target, ops := range s.caps {
		if slices.Contains(ops, clientapi.OpDirectoryList) {
			return target
		}
	}
	return ""
}

func (s *deskState) revoke(ctx context.Context, c deskRPC, op string, outcome *string) error {
	var raw json.RawMessage
	if err := c.Call(ctx, s.operationTarget(op), op, struct{}{}, &raw); err != nil {
		return err
	}
	r, err := clientapi.DecodeRevocationReceipt(op, raw)
	if err != nil {
		return err
	}
	if op == clientapi.OpDeskLock {
		*outcome = "Desk locked. Unlock it on the seat."
		if r.Journal == "unavailable" {
			*outcome = "Desk locked; the control journal is unavailable, so the lock may be unrecorded. Unlock it on the seat."
		}
		return errDeskDropped
	}
	s.dropRequest()
	s.clearCard()
	s.note = "Window closed."
	if r.Journal == "unavailable" {
		s.note = "Window closed; the control journal is unavailable, so the close may be unrecorded."
	}
	return s.reread(ctx, c)
}
