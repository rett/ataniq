package leadregistry

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func init() {
	v3("FrozenV2ReaderRefuses", func(t *testing.T) {
		// The reader is live: the header of a fresh version 2 journal passes it.
		dir, _ := instanceRegistry(t)
		openReg(t, dir).Close()
		h := frozenHeaderOf(t, dir)
		if h.Version != boundFormatVersion {
			t.Fatalf("a fresh bound journal has header version %d", h.Version)
		}
		if err := h.validate(); err != nil {
			t.Fatalf("the frozen reader refuses a version 2 header: %v", err)
		}
	})
}

// frozenHeaderOf decodes the header payload of the journal in dir into the
// frozen version 2 reader.
func frozenHeaderOf(t testing.TB, dir string) *frozenV2Header {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := bytes.Cut(data, []byte("\n"))
	var env envelope
	if err := json.Unmarshal(first, &env); err != nil || env.Kind != kindHeader {
		t.Fatalf("not a header line: %v", err)
	}
	h := &frozenV2Header{}
	if err := json.Unmarshal(env.Payload, h); err != nil {
		t.Fatal(err)
	}
	return h
}
