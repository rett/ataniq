package phonectl

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// SocketName is the name of the service's socket in [Places.Control].
const SocketName = "phone.sock"

const (
	greeting = "ataniq-phone-control/1\n"

	maxRequest = 1 << 10
	maxAnswer  = 32 << 10 // the longest list of phones takes half of it
	maxError   = 500

	// transferTime bounds one side's sending, and answerTime the work of a
	// call. Only a test notice takes longer than a moment.
	transferTime = 10 * time.Second
	answerTime   = 30 * time.Second
)

// The names of the calls.
const (
	callState   = "state"
	callStart   = "start-pairing"
	callPairing = "pairing"
	callConfirm = "confirm"
	callReject  = "reject"
	callForget  = "forget"
	callTest    = "test-notice"
)

type request struct {
	Call string `json:"call"`
	ID   string `json:"id,omitempty"`
}

// answer has an Error, or what belongs to the call.
type answer struct {
	Error   string   `json:"error,omitempty"`
	State   *State   `json:"state,omitempty"`
	Code    string   `json:"code,omitempty"`
	Pairing *Pairing `json:"pairing,omitempty"`
	Test    *Test    `json:"test,omitempty"`
}

// State is how the service stands.
type State struct {
	Version string  `json:"version"`
	Origin  string  `json:"origin"`
	Phones  []Phone `json:"phones"`
	Notices bool    `json:"notices"`
	// Open is how many questions of agents wait for an answer.
	Open int `json:"open"`
}

// Phone is a phone that is paired.
type Phone struct {
	ID     string    `json:"id"`
	Paired time.Time `json:"paired"`
}

// Pairing is where a pairing stands.
type Pairing struct {
	// Open says that the code can still be used.
	Open bool `json:"open"`
	// Words are those of the key that a phone made, once one waits for
	// [Client.Confirm]. ID names that key.
	Words string `json:"words"`
	ID    string `json:"id"`
}

// Test is how a test notice went.
type Test struct {
	Phones int `json:"phones"` // that have notices on
	Taken  int `json:"taken"`  // for which the push service took the notice
}

func appendPart(b []byte, v any) ([]byte, error) {
	part, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	b = binary.BigEndian.AppendUint32(b, uint32(len(part)))
	return append(b, part...), nil
}

// readPart reads JSON into v. It takes only the bytes that appendPart writes.
func readPart(r io.Reader, most int, v any) error {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n == 0 || n > uint32(most) {
		return fmt.Errorf("a part of %d bytes, not 1 to %d", n, most)
	}
	part := make([]byte, n)
	if _, err := io.ReadFull(r, part); err != nil {
		return err
	}
	err := json.Unmarshal(part, v)
	if err == nil {
		var again []byte
		if again, err = json.Marshal(v); err == nil && !bytes.Equal(again, part) {
			err = errors.New("other bytes than this version writes")
		}
	}
	if err != nil {
		return errors.New("the message is malformed")
	}
	return nil
}

// ends says that the other side has sent all and closed its half.
func ends(c net.Conn) bool {
	n, err := c.Read(make([]byte, 1))
	return n == 0 && err == io.EOF
}

func checkPeer(c net.Conn, peer func(net.Conn) (uint32, error)) error {
	uid, err := peer(c)
	if err != nil {
		return err
	}
	if int(uid) != os.Geteuid() {
		return fmt.Errorf("the other end is user %d", uid)
	}
	return nil
}
