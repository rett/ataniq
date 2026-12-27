//go:build !ataniq_devlaunch

package sendtable

import "testing"

// TestSendTableReleaseBuild asks with the constant of a build without the dev
// launch tag, as Sendable does: a candidate row does not count there, and a
// qualified row does. Sendable itself refuses the key of the table's row, which is
// a candidate.
func TestSendTableReleaseBuild(t *testing.T) {
	if sendCandidates {
		t.Fatal("a build without the dev launch tag counts candidate rows")
	}
	wantNotSendable(t, sendable(sampleRows, candidateKey, sendCandidates), "on trial")
	if err := sendable(sampleRows, qualifiedKey, sendCandidates); err != nil {
		t.Errorf("a qualified row is refused: %v", err)
	}
	wantNotSendable(t, Sendable(sendTable[0].SendKey), "on trial")
}
