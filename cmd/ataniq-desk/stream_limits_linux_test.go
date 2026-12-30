package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"math"
	"testing"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/viewwire"
)

// Output may end at the last position there is. More would start again at zero.
func TestPositionOverflow(t *testing.T) {
	f := newControlPeer(t)
	f.renderer = staticTestRenderer(t)
	h := holderFrames{t, f}
	const last = uint64(math.MaxUint64)
	stream := []wire.Frame{h.hello(), h.snapshot(last-3, snapshotOf(t, 80, 24, "SCREEN ")), h.output(last-3, "YES"), h.check(last), h.output(last, "")}
	f.viewStreams = [][]wire.Frame{stream, stream}
	w := f.worker()
	v := w.view()
	waitGrid(t, v, "SCREEN YES")
	f.send(h.output(last, ""), h.check(last))
	w.press('v')
	f.peerEOF()
	w.viewEnded(v, StateClosed) // it was open until the detach

	v = w.view()
	waitGrid(t, v, "SCREEN YES")
	f.sendRaw(f.lines(h.output(last, "x"), h.check(0))) // the desk may close in the middle
	w.viewEnded(v, StateLost)
	f.peerEOF()
	f.checkOperations(0, viewwire.OpViewOpen, viewwire.OpViewOpen)
}

// snapshotLine is one line of a snapshot's frame, as the daemon writes it.
func snapshotLine(seq, part int, last bool, data []byte) []byte {
	return fmt.Appendf(nil, `{"protocol":"%s","frame":"view","seq":%d,"type":"snapshot","part":%d,"last":%v,"data":"%s"}`+"\n",
		clientapi.ProtocolV2, seq, part, last, base64.StdEncoding.EncodeToString(data))
}

func TestOversizedSnapshotRefused(t *testing.T) {
	exe := staticTestRenderer(t)
	for _, tc := range []struct {
		name  string
		size  int // of the payload: the position, then the snapshot
		state string
		sent  uint64 // the operations of the renderer, the first size included
	}{
		// The renderer gets the largest one, and it is no snapshot.
		{"largest", wire.MaxSnapshotPayload, StateFailed, 2},
		{"one byte more", wire.MaxSnapshotPayload + 1, StateLost, 1},
		{"smallest", 9, StateFailed, 2},
		{"empty", 8, StateLost, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newControlPeer(t)
			f.renderer = exe
			h := holderFrames{t, f}
			f.viewStreams = [][]wire.Frame{{h.hello()}}
			w := f.worker()
			v := w.view()
			var stream bytes.Buffer
			payload := make([]byte, tc.size)
			for part := 0; len(payload) > 0; part++ {
				n := min(len(payload), viewwire.MaxPartBytes)
				stream.Write(snapshotLine(part+2, part, n == len(payload), payload[:n]))
				payload = payload[n:]
			}
			f.sendRaw(stream.Bytes()) // the desk may close in the middle
			w.viewEnded(v, tc.state)
			if v.sent != tc.sent {
				t.Fatalf("the renderer was sent %d operations, want %d", v.sent, tc.sent)
			}
			f.peerEOF()
			f.checkOperations(0, viewwire.OpViewOpen)
		})
	}
}
