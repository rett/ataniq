// Package selfcheck verifies a running render executable before it opens state.
package selfcheck

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"ataniq/internal/activation"
)

// Source supplies the running image and the activation reader for this build.
type Source interface {
	OpenSelf() (io.ReadCloser, error)
	LoadActivation() activation.State
}

type System struct{}

func (System) OpenSelf() (io.ReadCloser, error) { return os.Open("/proc/self/exe") }
func (System) LoadActivation() activation.State { return activation.Load() }

var refused = errors.New("refused: activation-render-hash")

// Check compares the running image with its member of the verified builds.
// On refusal it writes one diagnostic before the caller reports the refusal.
func Check(src Source, diag io.Writer, exe activation.Executable) error {
	fail := func(cause string) error {
		fmt.Fprintln(diag, "activation:", cause)
		return refused
	}
	f, err := src.OpenSelf()
	if err != nil {
		return fail("running executable unreadable")
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fail("running executable unreadable")
	}
	st := src.LoadActivation()
	if st.Status == activation.Off {
		return fail("record absent")
	}
	if st.Status != activation.Valid || st.Verified == nil {
		if st.Reason != nil && st.Reason.Reason != "" {
			return fail("record invalid: " + string(st.Reason.Reason))
		}
		return fail("record invalid")
	}
	builds := st.Verified.Record.Builds
	if builds.Render == "" || builds.RenderWitness == "" {
		return fail("render pair absent")
	}
	if err := builds.Check(exe, hex.EncodeToString(h.Sum(nil))); err != nil {
		return fail("hash mismatch")
	}
	return nil
}
