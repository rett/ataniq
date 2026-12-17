// Package deliverywire authenticates one Linux sandbox delivery measurement
// for isolated qualification. Neither endpoint authorizes a start or release.
// The caller supplies a private transport, provisions one independent trusted
// context and measurement key per exchange, and keeps byte inputs stable
// throughout each call. Discard the exchange on any transport failure.
//
// Frames are a big-endian uint32 body length, body and HMAC-SHA256 over
// direction label || length || body. The request body is a fresh 32-byte
// challenge, SHA-256 of json.Marshal(Context), then canonical JSON pins.
// The response body is SHA-256 of the entire request frame, SHA-256 of
// the exact probe line including LF, then files, folders, stores and bytes
// as four big-endian uint32s. No failure frame or permission exists.
package deliverywire

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"sync/atomic"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/delivery"
)

const (
	requestLabel  = "ataniq.deliverywire.v1.request\x00"
	responseLabel = "ataniq.deliverywire.v1.response\x00"
	overhead      = 4 + sha256.Size
	maxPinsBytes  = 512 << 10

	// MaxRequestBytes and ResponseBytes include framing and authentication.
	MaxRequestBytes = overhead + 64 + maxPinsBytes
	ResponseBytes   = overhead + 64 + 16
)

type refusal string

func (e refusal) Error() string { return string(e) }

// ErrRefused is the only error exposed by either endpoint.
const ErrRefused = refusal("delivery measurement refused")

// Key is a one-use measurement key. Copies share consumption state.
type Key struct{ state *secret }
type secret struct {
	used atomic.Bool
	raw  [32]byte
}

func (Key) String() string     { return "deliverywire.Key{redacted}" }
func (k Key) GoString() string { return k.String() }

// ImportKey is for the workload end of a trusted provisioning channel.
// Import the bytes from Key.Take exactly once and discard them. Never
// supply a launch secret. Reprovisioning or restoring old state defeats
// replay protection across processes.
func ImportKey(raw []byte) (Key, error) {
	if len(raw) != 32 || [32]byte(raw) == [32]byte{} {
		return Key{}, ErrRefused
	}
	return Key{&secret{raw: [32]byte(raw)}}, nil
}

// Take consumes the key for transfer over the trusted channel only.
// In one process pass the Key directly to NewWorkload instead.
func (k Key) Take() ([32]byte, error) {
	if k.state == nil || k.state.used.Swap(true) {
		return [32]byte{}, ErrRefused
	}
	raw := k.state.raw
	clear(k.state.raw[:])
	return raw, nil
}

func seal(label string, key [32]byte, body []byte) []byte {
	frame := make([]byte, 4, len(body)+overhead)
	binary.BigEndian.PutUint32(frame, uint32(len(body)))
	frame = append(frame, body...)
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte(label))
	mac.Write(frame)
	return mac.Sum(frame)
}

func open(label string, key [32]byte, frame []byte) []byte {
	if len(frame) < overhead || int(binary.BigEndian.Uint32(frame)) != len(frame)-overhead {
		return nil
	}
	end := len(frame) - sha256.Size
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte(label))
	mac.Write(frame[:end])
	if !hmac.Equal(frame[end:], mac.Sum(nil)) {
		return nil
	}
	return frame[4:end]
}

// Holder retains a commitment to the original context and challenge via
// the request digest. Copies share one attempt to verify the answer.
type Holder struct {
	key     Key
	request [32]byte
	profile string
	want    inventory
}

// NewRequest issues the holder's only request. Send the frame to the
// workload and provision the returned Key separately. Keep the Holder
// private. Supply the same approved inputs used for PinsDigest.
func NewRequest(c Context, id lp.DeliveryIdentity, b lp.DeliveryBinds, e lp.DeliveryEvidence) (Holder, []byte, Key, error) {
	if !c.valid() || c.SpecSHA256 != id.SpecDigest {
		return Holder{}, nil, Key{}, ErrRefused
	}
	raw, want, err := encodePins(id, b, e)
	if err != nil || want.helper != c.HelperSHA256 || digest(raw) != c.PinsSHA256 {
		return Holder{}, nil, Key{}, ErrRefused
	}
	var challenge, key [32]byte
	rand.Read(challenge[:])
	rand.Read(key[:])
	if challenge == [32]byte{} || key == [32]byte{} || challenge == key {
		return Holder{}, nil, Key{}, ErrRefused
	}
	hash := c.hash()
	body := append(challenge[:], hash[:]...)
	frame := seal(requestLabel, key, append(body, raw...))
	h := Holder{Key{&secret{raw: key}}, sha256.Sum256(frame), c.SandboxProfileSHA256, want}
	return h, frame, Key{&secret{raw: key}}, nil
}

// Workload measures once in the final workload namespace.
type Workload struct {
	context Context
	key     Key
}

// NewWorkload requires independently provisioned expectations. Never
// derive either argument from the received request.
func NewWorkload(expected Context, key Key) (Workload, error) {
	if !expected.valid() || key.state == nil || key.state.used.Load() {
		return Workload{}, ErrRefused
	}
	return Workload{expected, key}, nil
}

// Qualification accepts only a complete, canonical all-OK probe line for
// this sandbox profile. No optional assertion exceptions apply here.
func validLine(profile string, line []byte) bool {
	r, err := assert.ParseProbeLine(line)
	if err != nil || r.Digest != profile || !bytes.Equal(line, assert.EncodeLine(r)) {
		return false
	}
	for _, result := range r.Results {
		if result.Status != assert.StatusOK {
			return false
		}
	}
	return true
}

// Respond uses the probe's original line and returns a frame only upon
// successful measurement. Every attempt consumes the workload key.
func (w Workload) Respond(frame, line []byte) ([]byte, error) {
	return w.respond(frame, line, delivery.Verify)
}

type measure func(lp.DeliveryIdentity, lp.DeliveryBinds, lp.DeliveryEvidence) (delivery.Evidence, error)

func (w Workload) respond(frame, line []byte, verify measure) ([]byte, error) {
	key, err := w.key.Take()
	if err != nil || len(frame) > MaxRequestBytes {
		return nil, ErrRefused
	}
	body := open(requestLabel, key, frame)
	if len(body) <= 64 || [32]byte(body) == [32]byte{} || [32]byte(body) == key ||
		[32]byte(body[32:]) != w.context.hash() || !validLine(w.context.SandboxProfileSHA256, line) {
		return nil, ErrRefused
	}
	request := sha256.Sum256(frame)
	probe := sha256.Sum256(line)
	result, err := measurePins(w.context, body[64:], verify)
	if err != nil {
		return nil, ErrRefused
	}
	reply := append(request[:], probe[:]...)
	for _, n := range []int64{int64(result.Files), int64(result.Folders), int64(result.Stores), result.Bytes} {
		reply = binary.BigEndian.AppendUint32(reply, uint32(n))
	}
	return seal(responseLabel, key, reply), nil
}

// Verify checks the response against the original request and the probe
// line received independently by the holder. Failure also spends the attempt.
func (h Holder) Verify(frame, line []byte) (delivery.Evidence, error) {
	key, err := h.key.Take()
	if err != nil || len(frame) != ResponseBytes {
		return delivery.Evidence{}, ErrRefused
	}
	body := open(responseLabel, key, frame)
	if body == nil || [32]byte(body) != h.request || !validLine(h.profile, line) ||
		[32]byte(body[32:]) != sha256.Sum256(line) {
		return delivery.Evidence{}, ErrRefused
	}
	got := delivery.Evidence{
		Files:   int(binary.BigEndian.Uint32(body[64:])),
		Folders: int(binary.BigEndian.Uint32(body[68:])),
		Stores:  int(binary.BigEndian.Uint32(body[72:])),
		Bytes:   int64(binary.BigEndian.Uint32(body[76:])),
	}
	if !h.want.plausible(got) {
		return delivery.Evidence{}, ErrRefused
	}
	return got, nil
}
