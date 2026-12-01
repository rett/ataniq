package homeclient

import (
	"context"
	"net"
	"path/filepath"

	"ataniq/internal/hostlayout"
)

// GateSocketName is the file name of the home's gate socket inside the run
// folder of the layout table. The home's listener must use the same name.
const GateSocketName = "gate.sock"

// SocketPath is the home's gate socket in this build's layout table.
func SocketPath() string {
	return filepath.Join(hostlayout.Current().HomeGate, GateSocketName)
}

// DialHome dials the home's gate socket.
func DialHome(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", SocketPath())
}
