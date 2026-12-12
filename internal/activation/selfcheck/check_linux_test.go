package selfcheck

import (
	"crypto/sha256"
	"fmt"
	"io"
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
		name  string
		exe   activation.Executable
		state activation.State
		want  error
	}{
		{"match", activation.ExeRender, valid(b), nil},
		{"mismatch", activation.ExeRenderWitness, valid(b), refused},
		{"absent", activation.ExeRender, activation.State{Status: activation.Off}, refused},
		{"invalid", activation.ExeRender, activation.State{Status: activation.Invalid}, refused},
		{"missing pair", activation.ExeRender, valid(activation.Builds{}), refused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := &source{image: strings.NewReader(image), state: tc.state}
			if err := Check(src, tc.exe); err != tc.want {
				t.Fatalf("Check() = %v, want %v", err, tc.want)
			}
			if src.opens != 1 || src.closes != 1 || src.loads != 1 {
				t.Fatalf("opens %d, closes %d, loads %d", src.opens, src.closes, src.loads)
			}
		})
	}
	src := &source{image: iotest.ErrReader(io.ErrUnexpectedEOF), state: valid(b)}
	if err := Check(src, activation.ExeRender); err != refused || src.closes != 1 || src.loads != 0 {
		t.Fatalf("read error: %v, closes %d, loads %d", err, src.closes, src.loads)
	}
}
