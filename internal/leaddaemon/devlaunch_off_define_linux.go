//go:build linux && !ataniq_devlaunch

package leaddaemon

var devAdminKinds []adminKind
var devAdminWords []string

type devAdminConfig struct{}

func (*managedDaemon) devAdminConfig() devAdminConfig             { return devAdminConfig{} }
func (*Admin) devOperation(AdminOp, func(any) error) (any, error) { return nil, refuse(AdminUnknownOp) }
