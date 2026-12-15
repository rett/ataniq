package frame

import (
	"bytes"
	"encoding/binary"
	"errors"
	"reflect"
	"testing"

	cp "ataniq/internal/checkpoint"
)

func TestAnchorFrames(t *testing.T) {
	// The v2 table before anchors ended at numeric kind 28.
	legacy := arity[:29]
	for i, tc := range []struct {
		kind     Kind
		fields   int
		mutation bool
	}{
		{AnchorAdvance, 1, true}, {AnchorRead, 3, false}, {OwnerAnchorEnroll, 2, true},
		{OwnerAnchorStatus, 3, false}, {OwnerAnchorRetire, 2, true}, {AnchorAnswer, 1, false}, {AnchorStatus, 2, false},
	} {
		if tc.kind != Kind(29+i) || tc.kind.Mutation() != tc.mutation {
			t.Fatal(tc)
		}
		fields := make([][]byte, tc.fields)
		for j := range fields {
			fields[j] = []byte{byte(j + 1)}
		}
		m := New(tc.kind, fields...)
		if tc.mutation {
			m.Nonce[0] = 42
		}
		wire, err := m.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		got, err := ReadMessage(bytes.NewReader(wire))
		if err != nil || !reflect.DeepEqual(m, got) {
			t.Fatal(tc, err)
		}
		if _, err := readFrame(bytes.NewReader(wire), nil, legacy); !errors.Is(err, ErrProtocol) {
			t.Fatalf("legacy decoder accepted %v", tc.kind)
		}
		if _, err := New(tc.kind, fields[1:]...).Marshal(); !errors.Is(err, ErrProtocol) {
			t.Fatal("short arity", tc)
		}
		wire = append(wire, 0, 0, 0, 0)
		binary.BigEndian.PutUint32(wire, uint32(len(wire)-4))
		if _, err := ReadMessage(bytes.NewReader(wire)); !errors.Is(err, ErrProtocol) {
			t.Fatal("extra field", tc)
		}
		fields[0] = make([]byte, cp.MaxFrame)
		if _, err := New(tc.kind, fields...).Marshal(); !errors.Is(err, ErrProtocol) {
			t.Fatal("oversize", tc)
		}
	}
}
