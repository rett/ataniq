//go:build linux && !ataniq_devlaunch

package leaddaemon

// This file is the counterpart of devlaunch_handover_linux.go in every build
// without the dev launch tag. Such a build has no handover file: it holds no
// code that writes a launch secret, reads one from a file, or looks for the
// file. Only the names that code of every build may use are here.

// leadHandover is empty: there is nothing to hand over.
type leadHandover struct{}

// handoverFile is no file.
type handoverFile struct{}

func newHandoverFile(string) *handoverFile { return &handoverFile{} }

// remove does nothing.
func (*handoverFile) remove() error { return nil }

// devHandoverConfig has no member: no restart is told from another stop.
type devHandoverConfig struct{}

// logHandoverLine logs nothing: such a build takes no lead back.
func (*managedDaemon) logHandoverLine() {}

// takenHandover is nothing taken.
type takenHandover struct{}

func (takenHandover) wipe() {}

// takeHandover looks for no file.
func (*managedDaemon) takeHandover() takenHandover { return takenHandover{} }

// dropHandover does nothing: there is no file to remove.
func (*managedDaemon) dropHandover() {}

// handOver does nothing: the next daemon closes every lead.
func (*managedDaemon) handOver(string, bool) {}
