package leaddaemon

import (
	"reflect"
	"testing"
)

// No test of this package runs with the real check of the egress proxy: a test
// binary that dials the host's own proxy would pass on a host that runs one and
// fail on every other. The init of managed_plan_egress_linux_test.go sets the
// fake, under every tag set.
func TestManagedPlanNeverDialsInTests(t *testing.T) {
	if reflect.ValueOf(planEgressCheck).Pointer() == reflect.ValueOf(checkEgressProxy).Pointer() {
		t.Error("the tests of this package run with the real check of the egress proxy")
	}
}
