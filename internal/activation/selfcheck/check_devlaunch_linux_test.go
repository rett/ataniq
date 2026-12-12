//go:build ataniq_devlaunch

package selfcheck

import (
	"testing"

	"ataniq/internal/activation"
)

func TestDevReasonDiagnostics(t *testing.T) {
	checkReasonDiagnostics(t, activation.ReasonProductionPinsMissing, activation.ReasonMachineMismatch,
		activation.ReasonWaiverNotYetValid, activation.ReasonWaiverExpired, activation.ReasonSunset)
}
