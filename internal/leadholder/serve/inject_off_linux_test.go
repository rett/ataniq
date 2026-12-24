//go:build linux && !(ataniq_canary || ataniq_devlaunch)

package serve

import (
	"reflect"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// A release build's Config has nothing to give a deliverer in: the gate cannot
// be opened by a caller.
func TestReleaseBuildHasNoDeliverer(t *testing.T) {
	if n := reflect.TypeOf(InjectConfig{}).NumField(); n != 0 {
		t.Errorf("InjectConfig has %d fields in a release build", n)
	}
	if _, ok := reflect.TypeOf(Config{}).FieldByName("Deliverer"); ok {
		t.Error("Config has a Deliverer field in a release build")
	}
}

// A release build's status never says that the holder takes messages.
func TestReleaseStatusTakesNoMessages(t *testing.T) {
	e := newEnv(t, "raw; say READY; wait")
	waitScreen(t, e.sess, "READY")
	st := e.mustControl(wire.Request{Op: wire.OpStatus, Epoch: testEpoch}).Status
	if st == nil || st.TakesMessages || e.srv.takesMessages() {
		t.Errorf("a release build's status is %+v", st)
	}
}
