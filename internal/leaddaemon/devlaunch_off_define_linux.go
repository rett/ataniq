//go:build linux && !ataniq_devlaunch

package leaddaemon

import "context"

var devAdminKinds []adminKind
var devAdminWords []string

type devAdminConfig struct{}

func (*managedDaemon) devAdminConfig() devAdminConfig { return devAdminConfig{} }
func (*Admin) devOperation(context.Context, AdminOp, func(any) error) (any, error) {
	return nil, refuse(AdminUnknownOp)
}
