//go:build linux && !ataniq_devlaunch

package session

type outputPrefixObserver struct{}

func (*outputPrefixObserver) feed([]byte) {}
