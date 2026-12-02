//go:build linux

package sandboxstart

import (
	"testing"

	"ataniq/internal/leadsandbox/assert"
)

// The reports of the judgement tests: a spec and the whole report of a start of
// a world, and changes of one result. Both builds' judgement tests use them.

// specOf is the spec a start of the world wrote.
func specOf(t *testing.T, w *world) assert.Spec {
	t.Helper()
	if _, err := w.run_(); err != nil {
		t.Fatal(err)
	}
	spec, err := assert.DecodeSpecBytes(w.sys.bounds[0].spec)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

// fullReport is the whole report of a start that succeeded, as a test can
// change it.
func fullReport(t *testing.T, w *world, spec assert.Spec) assert.Report {
	t.Helper()
	st, err := w.run_()
	if err != nil {
		t.Fatal(err)
	}
	return assert.Report{Version: assert.ReportVersion, Digest: spec.Digest, Results: st.Results}
}

// resultIDs are the ids of the results of one assertion (the inside and the
// outside half).
func resultIDs(rep assert.Report, number int) []string {
	var out []string
	for _, r := range rep.Results {
		if r.Number == number {
			out = append(out, r.ID)
		}
	}
	return out
}

func withResult(rep assert.Report, number int, st assert.Status) assert.Report {
	out := rep
	out.Results = append([]assert.Result(nil), rep.Results...)
	for i := range out.Results {
		if out.Results[i].Number == number {
			out.Results[i].Status = st
		}
	}
	return out
}

func withResultID(rep assert.Report, id string, st assert.Status) assert.Report {
	out := rep
	out.Results = append([]assert.Result(nil), rep.Results...)
	for i := range out.Results {
		if out.Results[i].ID == id {
			out.Results[i].Status = st
		}
	}
	return out
}
