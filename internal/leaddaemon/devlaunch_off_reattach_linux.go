//go:build linux && !ataniq_devlaunch

package leaddaemon

import "context"

// This file is the counterpart of devlaunch_reattach_linux.go in every build
// without the dev launch tag: such a build takes no lead back, and a restart
// closes every managed launch that it finds open.

// restartPassLine is the log line of the restart pass.
const restartPassLine = "restart: %d managed launch(es) may still hold a unit or an open name; each is closed (%s), and its role refuses a start until then"

// keptLeads are none.
type keptLeads struct{}

// reattach does nothing and logs nothing.
func (*managedDaemon) reattach(context.Context, takenHandover) {}
