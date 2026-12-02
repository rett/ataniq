package hostlayout

// The two sockets the managed daemon reaches by path besides the admin socket
// (U1 4.2): the desk socket, which the system manager makes and the daemon
// only inherits and checks, and the root launcher's broker socket, which the
// daemon dials. The broker socket's name is the launcher's own
// (internal/launcher's BrokerSocketName, held equal by a test of that
// package), so that the daemon dials it without importing the root launcher.

// deskSocketPath is the desk socket's place below an instance's run folder.
const deskSocketPath = "/desk/desk.sock"

// brokerSocketName is the name of the launcher's broker socket in
// LauncherSock.
const brokerSocketName = "broker.sock"

// DeskSocket returns the path of an instance's desk socket: InstanceRun,
// inst16, "desk" and "desk.sock", the folder the desk socket unit makes
// (FileDescriptorName ataniq-desk). inst16 must be sixteen lower-case hex
// digits, the first sixteen of the instance's authority, as for AdminSocket.
func (l Layout) DeskSocket(inst16 string) (string, error) {
	if err := checkInstance(inst16); err != nil {
		return "", err
	}
	return l.InstanceRun + "/" + inst16 + deskSocketPath, nil
}

// BrokerSocket returns the path of the root launcher's broker socket:
// LauncherSock and "broker.sock".
func (l Layout) BrokerSocket() string {
	return l.LauncherSock + "/" + brokerSocketName
}
