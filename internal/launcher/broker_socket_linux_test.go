package launcher

import (
	"path"
	"testing"

	"ataniq/internal/hostlayout"
)

// TestBrokerSocketNameIsTheLayouts ties the broker socket's name to the
// layout's helper: the daemon dials hostlayout's BrokerSocket and never
// imports this package (which would put the root launcher's code into the
// daemon), so the two names must be one.
func TestBrokerSocketNameIsTheLayouts(t *testing.T) {
	got := hostlayout.Current().BrokerSocket()
	if path.Base(got) != BrokerSocketName {
		t.Fatalf("the layout's broker socket %q is not named %q", got, BrokerSocketName)
	}
	if path.Dir(got) != hostlayout.Current().LauncherSock {
		t.Fatalf("the layout's broker socket %q is not in LauncherSock", got)
	}
}
