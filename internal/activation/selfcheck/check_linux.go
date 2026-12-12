// Package selfcheck verifies a running render executable before it opens state.
package selfcheck

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
func Check(src Source, exe activation.Executable) error {
	f, err := src.OpenSelf()
	if err != nil {
		return refused
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return refused
	}
	st := src.LoadActivation()
	if st.Status != activation.Valid || st.Verified == nil {
		return refused
	}
	if err := st.Verified.Record.Builds.Check(exe, hex.EncodeToString(h.Sum(nil))); err != nil {
		return refused
	}
	return nil
}
