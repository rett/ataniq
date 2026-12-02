//go:build linux

package sandboxstart

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"ataniq/internal/managedprovision"
	"ataniq/internal/unitid"
)

// The fakes and samples of the managed half of the sequence. Every value is
// obvious test bytes.

// goldenInputsFile is managedprovision's golden managed inputs file, which this
// package may read (its brief, lead question 3).
const goldenInputsFile = "../../managedprovision/testdata/inputs.golden"

// goldenManaged reads and decodes the golden managed inputs file.
func goldenManaged(t *testing.T) (managedprovision.Managed, []byte) {
	t.Helper()
	raw, err := os.ReadFile(goldenInputsFile)
	if err != nil {
		t.Fatal(err)
	}
	m, err := managedprovision.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	return m, raw
}

// sampleTuple is a lead's launch of the project, epoch 3.
func sampleTuple(project string) unitid.Tuple {
	return unitid.Tuple{
		Authority: strings.Repeat("a1", 32), Incarnation: strings.Repeat("b2", 16),
		Role: project + "/lead", Launch: unitid.Launch{Epoch: 3, Intent: strings.Repeat("c3", 16)},
	}
}

// editInner returns m with its inner inputs changed by edit, on the decoded
// object, encoded compact again.
func editInner(t *testing.T, m managedprovision.Managed, edit func(map[string]any)) managedprovision.Managed {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(m.Inputs, &obj); err != nil {
		t.Fatal(err)
	}
	edit(obj)
	b, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	m.Inputs = b
	m.Agent.Argv = append([]string(nil), m.Agent.Argv...)
	m.Agent.Env = append([]string(nil), m.Agent.Env...)
	return m
}

// encodeManaged is the canonical file of m.
func encodeManaged(t *testing.T, m managedprovision.Managed) []byte {
	t.Helper()
	raw, err := managedprovision.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// sub returns obj[key] as an object.
func sub(obj map[string]any, key string) map[string]any { return obj[key].(map[string]any) }
