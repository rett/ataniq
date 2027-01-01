package asklink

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

	"ataniq/internal/localagent"
	"ataniq/internal/localask"
)

// SocketName is the name of the service's socket in its folder.
const SocketName = "ask.sock"

const (
	greeting = "ataniq-ask/1\n"

	maxName   = 64 // CheckName has the real limit
	maxAnswer = 4 << 10

	// transferTime bounds one side's sending, not the wait for the user.
	transferTime = 10 * time.Second
)

func appendPart(b, part []byte) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(part)))
	return append(b, part...)
}

func readPart(r io.Reader, most int) ([]byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n == 0 || n > uint32(most) {
		return nil, fmt.Errorf("a part of %d bytes, not 1 to %d", n, most)
	}
	part := make([]byte, n)
	_, err := io.ReadFull(r, part)
	return part, err
}

func request(agent string, body []byte) []byte {
	return appendPart(appendPart([]byte(greeting), []byte(agent)), body)
}

func readRequest(r io.Reader) (agent string, body []byte, err error) {
	hello := make([]byte, len(greeting))
	if _, err := io.ReadFull(r, hello); err != nil {
		return "", nil, err
	}
	if string(hello) != greeting {
		return "", nil, errors.New("not a question")
	}
	name, err := readPart(r, maxName)
	if err != nil {
		return "", nil, err
	}
	if err := localagent.CheckName(string(name)); err != nil {
		return "", nil, err
	}
	body, err = readPart(r, localask.MaxInput)
	return string(name), body, err
}

// checkAnswer takes only what localask.Result.JSON can write: no decision, a
// plain yes, or a no with a sentence. So no answer can bring the agent's client
// a changed input or a new permission.
func checkAnswer(b []byte) error {
	if bytes.Equal(b, localask.NoDecision.JSON()) || bytes.Equal(b, localask.Allowed.JSON()) {
		return nil
	}
	type decision struct {
		Behavior string `json:"behavior"`
		Message  string `json:"message"`
	}
	type output struct {
		Event    string   `json:"hookEventName"`
		Decision decision `json:"decision"`
	}
	var got, want struct {
		Output output `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(b, &got); err != nil || got.Output.Decision.Message == "" {
		return errors.New("the answer is malformed")
	}
	want.Output = output{"PermissionRequest", decision{"deny", got.Output.Decision.Message}}
	if again, err := json.Marshal(want); err != nil || !bytes.Equal(again, b) {
		return errors.New("the answer is malformed")
	}
	return nil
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
