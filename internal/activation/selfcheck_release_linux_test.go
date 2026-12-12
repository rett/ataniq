//go:build !ataniq_devlaunch

package activation_test

import (
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/activation/selfcheck"
)

type signedRecordSource struct {
	image string
	load  func() activation.State
}

func (s signedRecordSource) OpenSelf() (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(s.image)), nil
}

func (s signedRecordSource) LoadActivation() activation.State { return s.load() }

func TestSelfCheckSignedRecord(t *testing.T) {
	const image = "running broker"
	broker := fmt.Sprintf("%x", sha256.Sum256([]byte(image)))
	witness := fmt.Sprintf("%x", sha256.Sum256([]byte("running witness")))
	for _, tc := range []struct {
		name, render, witness string
		sign                  bool
		diagnostic            string
	}{
		{"signed pair", broker, witness, true, ""},
		{"bad signature", broker, witness, false, "activation: record invalid: invalid\n"},
		{"signed six hashes", "", "", true, "activation: render pair absent\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := signedRecordSource{image, activation.SignedRenderReader(t, tc.render, tc.witness, tc.sign)}
			var diag strings.Builder
			err := selfcheck.Check(src, &diag, activation.ExeRender)
			if (err != nil) != (tc.diagnostic != "") || diag.String() != tc.diagnostic {
				t.Fatalf("Check returned %v with diagnostic %q, want %q", err, diag.String(), tc.diagnostic)
			}
		})
	}
}
