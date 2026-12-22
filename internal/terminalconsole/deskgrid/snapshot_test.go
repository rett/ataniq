package deskgrid

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestReplacementFrames(t *testing.T) {
	for _, n := range []int{1, chunkSize, chunkSize + 1, 3*chunkSize + 5, SnapshotLimit} {
		src := bytes.Repeat([]byte("a"), n)
		var b bytes.Buffer
		if err := WriteSnapshot(&b, src); err != nil {
			t.Fatal(err)
		}
		first, err := ReadFrame(&b)
		if err != nil {
			t.Fatal(err)
		}
		data, err := ReadSnapshot(&b, first)
		if err != nil || b.Len() != 0 || !bytes.Equal(data, src) {
			t.Fatalf("size %d failed", n)
		}
	}
	for _, n := range []int{0, SnapshotLimit + 1} {
		var b bytes.Buffer
		if WriteSnapshot(&b, make([]byte, n)) == nil || b.Len() != 0 {
			t.Fatal("invalid size accepted")
		}
	}
}

func TestInterruptedReplacement(t *testing.T) {
	var b bytes.Buffer
	if err := WriteSnapshot(&b, make([]byte, chunkSize+32)); err != nil {
		t.Fatal(err)
	}
	first, err := ReadFrame(&b)
	if err != nil {
		t.Fatal(err)
	}
	tail := b.Bytes()
	for _, n := range []int{0, 1, 4, 5, 10, len(tail) - 1} {
		if data, err := ReadSnapshot(bytes.NewReader(tail[:n]), first); err == nil || data != nil {
			t.Fatal("partial state escaped")
		}
	}
	var other bytes.Buffer
	if err := WriteFrame(&other, KindBytes, []byte("never render")); err != nil {
		t.Fatal(err)
	}
	var dup bytes.Buffer
	if err := WriteFrame(&dup, KindSnapshot, first.Payload); err != nil {
		t.Fatal(err)
	}
	gap := bytes.Clone(tail)
	binary.BigEndian.PutUint32(gap[9:13], chunkSize+1)
	wrong := bytes.Clone(tail)
	binary.BigEndian.PutUint32(wrong[5:9], chunkSize+31)
	for _, bad := range [][]byte{other.Bytes(), dup.Bytes(), gap, wrong} {
		if data, err := ReadSnapshot(bytes.NewReader(bad), first); err == nil || data != nil {
			t.Fatal("interleaved or reordered state escaped")
		}
	}
}
