package wire_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// TestHolderAuth3Transcript plays the daemon against a stored exchange with a
// holder of launch-auth version 3 (testdata/holder-auth3): this build must send
// the very bytes that such a holder took, and read what it answered. A lead can
// run on while its daemon is replaced, so holders of that version are met by
// builds that are newer than they are. If this test fails, the change ends
// their leads at the next restart: make the change so that the old exchange
// still works. Do not change the files.
func TestHolderAuth3Transcript(t *testing.T) {
	stored := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("testdata", "holder-auth3", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// frame is a control frame as version 3 has it: the type, the length in
	// four bytes and the payload.
	frame := func(typ byte, payload []byte) []byte {
		return append(binary.BigEndian.AppendUint32([]byte{typ}, uint32(len(payload))), payload...)
	}
	sends := func(name string, payload []byte, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s is not made: %v", name, err)
		}
		var out bytes.Buffer
		if err := wire.Write(&out, wire.ControlRequests, wire.TypeRequest, payload); err != nil {
			t.Fatalf("%s is not written: %v", name, err)
		}
		if want := frame('q', stored(name)); !bytes.Equal(out.Bytes(), want) {
			t.Fatalf("%s: this build sends\n%q\nand the holder took\n%q", name, out.Bytes(), want)
		}
	}
	reads := func(name string) []byte {
		t.Helper()
		f, err := wire.NewReader(bytes.NewReader(frame('r', stored(name))), wire.ControlResponses).Next()
		if err != nil {
			t.Fatalf("%s is not read: %v", name, err)
		}
		return f.Payload
	}

	// The made-up secret and daemon nonce of the exchange, and its launch.
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = 0x10 + byte(i)
	}
	nonce := bytes.Repeat([]byte{0x41, 0x42}, 16)
	binding := wire.LaunchBinding{
		Role: "proj-lead", Home: "abababababababababababababababababababababababababababababababab", BindingID: "binding-1:test",
		Holder: wire.LaunchHolder{
			Authority: "cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd",
			Store:     "store-1", Incarnation: "efefefefefefefefefefefefefefefef",
		},
		Epoch: 7, Intent: "5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a",
	}

	offer, err := wire.NewLaunchAuthOffer(wire.VersionRange{Min: wire.ControlVersion, Max: wire.LaunchAuthVersion}, binding, nonce)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := wire.EncodeLaunchAuthOffer(offer)
	sends("offer.json", payload, err)

	hello, err := wire.DecodeLaunchAuthHello(reads("hello.json"))
	if err != nil {
		t.Fatalf("the holder's hello: %v", err)
	}
	if hello.Selected != 3 || hello.Launch != binding.Launch() {
		t.Fatalf("the hello selects version %d for the launch %+v", hello.Selected, hello.Launch)
	}
	if err := wire.VerifyLaunchAuthHello(secret, offer, hello); err != nil {
		t.Fatalf("the holder's proof: %v", err)
	}
	if err := wire.VerifyLaunchAuthHello(bytes.Repeat([]byte{1}, 32), offer, hello); !errors.Is(err, wire.RefuseAuthFailed) {
		t.Fatalf("the holder's proof under another secret: %v", err)
	}
	proof, err := wire.SealLaunchAuthProof(secret, offer, hello)
	if err != nil {
		t.Fatal(err)
	}
	payload, err = wire.EncodeLaunchAuthProof(proof)
	sends("proof.json", payload, err)

	payload, err = wire.EncodeRequest(wire.Request{Op: wire.OpStatus, Epoch: binding.Epoch})
	sends("request.json", payload, err)
	resp, err := wire.DecodeResponse(reads("status.json"))
	if err != nil || !resp.OK || resp.Status == nil {
		t.Fatalf("the holder's status: ok %t, %v", resp.OK, err)
	}
	got := *resp.Status
	if n, ok := got.Counters["output_bytes"]; !ok || n != 0 || len(got.Counters) != 30 {
		t.Errorf("the counters are %v", got.Counters)
	}
	got.Counters = nil
	if want := (wire.Status{
		Lead: "proj-lead", Epoch: 7, Runtime: "fake", Idle: "unknown", Title: "sample", Size: wire.Size{Columns: 100, Rows: 30},
		Caps: wire.Caps{MinColumns: 20, MinRows: 5, MaxColumns: 500, MaxRows: 200,
			ClientPayload: 65536, HolderPayload: 1048576, SnapshotPayload: 19922944},
		Facts: wire.Facts{StreamEnded: "no", TUIExited: "no", TreeGone: "no"}, Start: &wire.StartStatus{Phase: "released"},
		TakesMessages: true, TakesInterrupt: true,
	}); !reflect.DeepEqual(got, want) {
		t.Errorf("the status is read as\n%+v, want\n%+v", got, want)
	}
	if !got.Start.Released() {
		t.Error("the launch is not read as released")
	}
}
