//go:build linux && !ataniq_devlaunch

package leaddaemon

import "ataniq/internal/homegate/frame"

// This file is the counterpart of devlaunch_request_linux.go in every build
// without the dev launch tag: the release, canary and owner-channel builds. It
// holds stubs and no more. The admin socket of such a build has the eight
// operations of admin_wire_linux.go and no other, so a frame of any other kind
// is an unknown operation as it always was.

// adminDev is the dev launch build's attachment of the admin service. This
// build has none.
type adminDev struct{}

// runDev answers the frame of a kind that is none of the eight: the admin
// socket does not know it.
func (s *Admin) runDev(frame.Frame) (any, error) { return nil, refuse(AdminUnknownOp) }

// devAdminKind finds no operation: only the dev launch build has one.
func devAdminKind(AdminOp) (byte, bool) { return 0, false }

// devAdminWord accepts no word: only the dev launch build has refusal words
// beyond the 23 of [AdminWords].
func devAdminWord(AdminOp, string) bool { return false }
