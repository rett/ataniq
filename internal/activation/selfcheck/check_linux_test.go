package selfcheck

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"

	"ataniq/internal/activation"
)

type source struct {
	image                io.Reader
	state                activation.State
	opens, closes, loads int
}

func (s *source) OpenSelf() (io.ReadCloser, error) {
	s.opens++
	return s, nil
}

func (s *source) Read(p []byte) (int, error)       { return s.image.Read(p) }
func (s *source) Close() error                     { s.closes++; return nil }
func (s *source) LoadActivation() activation.State { s.loads++; return s.state }

func TestSystemOpenSelf(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	self, err := (System{}).OpenSelf()
	if err != nil {
		t.Fatal(err)
	}
	defer self.Close()
	h := sha256.New()
	if _, err := io.Copy(h, self); err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(file)
	if !bytes.Equal(h.Sum(nil), want[:]) {
		t.Fatal("OpenSelf and os.Executable have different SHA-256 hashes")
	}
}

func TestCheck(t *testing.T) {
	const image = "running broker"
	b := activation.Builds{
		Render:        fmt.Sprintf("%x", sha256.Sum256([]byte(image))),
		RenderWitness: fmt.Sprintf("%x", sha256.Sum256([]byte("running witness"))),
	}
	valid := func(b activation.Builds) activation.State {
		return activation.State{Status: activation.Valid, Verified: &activation.Verified{Record: activation.Record{Builds: b}}}
	}
	for _, tc := range []struct {
		name       string
		exe        activation.Executable
		state      activation.State
		want       error
		diagnostic string
	}{
		{"match", activation.ExeRender, valid(b), nil, ""},
		{"mismatch", activation.ExeRenderWitness, valid(b), refused, "activation: hash mismatch\n"},
		{"absent", activation.ExeRender, activation.State{Status: activation.Off}, refused, "activation: record absent\n"},
		{"invalid", activation.ExeRender, activation.State{Status: activation.Invalid,
			Reason: &activation.Error{Reason: activation.ReasonInvalid, Detail: "untrusted detail\nfrom input"}},
			refused, "activation: record invalid: invalid\n"},
		{"invalid without reason", activation.ExeRender, activation.State{Status: activation.Invalid}, refused, "activation: record invalid\n"},
		{"missing pair", activation.ExeRender, valid(activation.Builds{}), refused, "activation: render pair absent\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := &source{image: strings.NewReader(image), state: tc.state}
			var diag strings.Builder
			if err := Check(src, &diag, tc.exe); err != tc.want {
				t.Fatalf("Check() = %v, want %v", err, tc.want)
			}
			if diag.String() != tc.diagnostic {
				t.Errorf("diagnostic %q, want %q", diag.String(), tc.diagnostic)
			}
			if src.opens != 1 || src.closes != 1 || src.loads != 1 {
				t.Fatalf("opens %d, closes %d, loads %d", src.opens, src.closes, src.loads)
			}
		})
	}
	src := &source{image: iotest.ErrReader(io.ErrUnexpectedEOF), state: valid(b)}
	var diag strings.Builder
	if err := Check(src, &diag, activation.ExeRender); err != refused || src.closes != 1 || src.loads != 0 {
		t.Fatalf("read error: %v, closes %d, loads %d", err, src.closes, src.loads)
	}
	if diag.String() != "activation: running executable unreadable\n" {
		t.Fatalf("read error diagnostic %q", diag.String())
	}
}

// An invalid state carries a reason from the loader and free-form detail.
// Only the reason constant belongs in the diagnostic, on a single line.
func checkReasonDiagnostics(t *testing.T, reasons ...activation.Reason) {
	t.Helper()
	for _, reason := range reasons {
		t.Run(string(reason), func(t *testing.T) {
			src := &source{image: strings.NewReader("image"), state: activation.State{
				Status: activation.Invalid,
				Reason: &activation.Error{Reason: reason, Detail: "detail\nfrom the record"},
			}}
			var diag strings.Builder
			err := Check(src, &diag, activation.ExeRender)
			want := "activation: record invalid: " + string(reason) + "\n"
			if err != refused || diag.String() != want {
				t.Fatalf("Check returned %v with diagnostic %q, want refusal and %q", err, diag.String(), want)
			}
		})
	}
}

func TestReasonDiagnostics(t *testing.T) {
	checkReasonDiagnostics(t, activation.ReasonAbsent, activation.ReasonInvalid,
		activation.ReasonRollback, activation.ReasonOutOfScope, activation.ReasonMismatch,
		activation.ReasonPhase, activation.ReasonBuildMismatch)
}
