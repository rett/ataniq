package witnessd

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

// Format is the format every frame on the witness socket names.
const Format = "render-witness/2"

// The request kinds.
const (
	KindRead       = "read"
	KindGenesis    = MarkGenesis
	KindPrepare    = MarkPrepare
	KindCommit     = MarkCommit
	KindGeneration = MarkGeneration
)

// The reply kinds: the witness's state, a refusal and the hello.
const (
	kindState   = "state"
	kindRefused = "refused"
	kindHello   = "hello"
)

// The refusal codes, each the error of the same meaning.
const (
	CodeVersion   = "VERSION"
	CodeBrokerKey = "BROKER_KEY"
	CodeMalformed = "MALFORMED"
	CodeConflict  = "CONFLICT"
	CodeHistory   = "HISTORY"
	CodeEmpty     = "EMPTY"
	CodeExists    = "EXISTS"
	CodeNotCommit = "NOT_COMMIT"
	CodeDown      = "DOWN"
)

var codeErrors = []struct {
	code string
	err  error
}{
	{CodeVersion, ErrVersion}, {CodeBrokerKey, ErrBrokerKey}, {CodeMalformed, ErrMalformed}, {CodeConflict, ErrConflict}, {CodeHistory, ErrHistory},
	{CodeEmpty, ErrEmpty}, {CodeExists, ErrExists}, {CodeNotCommit, ErrNotCommit},
}

// codeOf is the refusal code of an operation's error: DOWN for a witness
// that cannot serve (broken, closed or failed).
func codeOf(err error) string {
	if code, ok := rbstate.WitnessRefusalCode(err); ok {
		return string(code)
	}
	for _, c := range codeErrors {
		if errors.Is(err, c.err) {
			return c.code
		}
	}
	return CodeDown
}

// errorOf is the error a refusal code stands for.
func errorOf(code string) error {
	for _, c := range codeErrors {
		if c.code == code {
			return c.err
		}
	}
	return ErrDown
}

// ErrVersion identifies a peer speaking another render witness protocol.
var ErrVersion = errors.New("witnessd: incompatible render witness version")

// ErrDown says that the witness answered that it serves nothing.
var ErrDown = errors.New("witnessd: the witness serves nothing")

// MaxDocumentBytes bounds a witness document on the socket.
const MaxDocumentBytes = 32 << 20

// Bound the base64 document and the receipt evidence in one prepare.
const maxFrame = MaxDocumentBytes/3*4 + MaxDocumentBytes + 4096

// request is one request on the socket.
type request struct {
	rbstate.Evidence
	Kind    string
	After   int64  // genesis, prepare, commit, generation
	At      int64  // read
	Witness []byte // genesis, prepare, commit
}

var requestMembers = map[string][]string{
	KindRead:       {"at", "format", "kind"},
	KindGenesis:    {"broker_key", "after", "format", "kind", "witness"},
	KindPrepare:    {"registration", "prior", "receipts", "owner_records", "after", "format", "kind", "witness"},
	KindCommit:     {"after", "format", "kind", "witness"},
	KindGeneration: {"after", "format", "kind"},
}

func canonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return rbjson.Canonicalize(raw)
}

func encodeRequest(r request) ([]byte, error) {
	want, ok := requestMembers[r.Kind]
	if !ok {
		return nil, fmt.Errorf("witnessd: unknown request kind %q", r.Kind)
	}
	obj := map[string]any{"format": Format, "kind": r.Kind}
	for _, name := range want {
		switch name {
		case "registration":
			obj[name] = r.Registration
		case "prior":
			obj[name] = r.Prior
		case "broker_key":
			obj[name] = r.BrokerKey
		case "receipts":
			obj[name] = map[string][]json.RawMessage{}
			if r.Receipts != nil {
				if err := checkReceiptEncoding(r.Receipts); err != nil {
					return nil, err
				}
				obj[name] = r.Receipts
			}
		case "owner_records":
			obj[name] = map[string]json.RawMessage{}
			if r.OwnerRecords != nil {
				obj[name] = r.OwnerRecords
			}
		case "after":
			obj[name] = r.After
		case "at":
			obj[name] = r.At
		case "witness":
			if len(r.Witness) > MaxDocumentBytes {
				return nil, fmt.Errorf("%w: a document of %d bytes", ErrMalformed, len(r.Witness))
			}
			obj[name] = base64.StdEncoding.EncodeToString(r.Witness)
		}
	}
	return canonical(obj)
}

func checkReceiptEncoding(byEnvelope map[string][]json.RawMessage) error {
	for _, receipts := range byEnvelope {
		for _, receipt := range receipts {
			c, err := rbjson.Canonicalize(receipt)
			if err != nil || !bytes.Equal(c, receipt) {
				return history("noncanonical receipt")
			}
		}
	}
	return nil
}

// parseFrame parses a frame body strictly: exactly its canonical encoding,
// naming the format.
func parseFrame(body []byte) (map[string]any, error) {
	obj, err := rbjson.Parse(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	again, err := rbjson.Canonicalize(body)
	if err != nil || !bytes.Equal(again, body) {
		if obj["format"] == Format && obj["kind"] == KindPrepare {
			var ev rbstate.Evidence
			if json.Unmarshal(body, &ev) == nil {
				if err := checkReceiptEncoding(ev.Receipts); err != nil {
					return nil, err
				}
			}
		}
		return nil, fmt.Errorf("%w: not canonical", ErrMalformed)
	}
	if f, _ := obj["format"].(string); f != Format {
		if strings.HasPrefix(f, "render-witness/") {
			return nil, fmt.Errorf("%w: received %s, require %s", ErrVersion, f, Format)
		}
		return nil, fmt.Errorf("%w: unknown format", ErrMalformed)
	}
	return obj, nil
}

func exactly(obj map[string]any, want []string) error {
	if len(obj) != len(want) {
		return fmt.Errorf("%w: members unknown or missing", ErrMalformed)
	}
	for _, name := range want {
		if _, ok := obj[name]; !ok {
			return fmt.Errorf("%w: %s is missing", ErrMalformed, name)
		}
	}
	return nil
}

func count(obj map[string]any, name string) (int64, error) {
	n, ok := obj[name].(int64)
	if !ok || n < 0 {
		return 0, fmt.Errorf("%w: %s is not a count", ErrMalformed, name)
	}
	return n, nil
}

func document(obj map[string]any, name string) ([]byte, error) {
	s, ok := obj[name].(string)
	if !ok {
		return nil, fmt.Errorf("%w: %s is not a string", ErrMalformed, name)
	}
	b, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil || len(b) == 0 || len(b) > MaxDocumentBytes {
		return nil, fmt.Errorf("%w: %s is not a document in base64", ErrMalformed, name)
	}
	return b, nil
}

func decodeRequest(body []byte) (request, error) {
	obj, err := parseFrame(body)
	if err != nil {
		return request{}, err
	}
	kind, _ := obj["kind"].(string)
	want, ok := requestMembers[kind]
	if !ok {
		return request{}, fmt.Errorf("%w: unknown kind", ErrMalformed)
	}
	if kind == KindPrepare {
		// Missing proof fields are a history refusal on an otherwise valid
		// prepare. Validate its header and document through the usual path.
		for _, name := range []string{"receipts", "owner_records", "registration", "prior"} {
			if _, ok := obj[name]; !ok {
				obj[name] = nil
			}
		}
	}
	if err := exactly(obj, want); err != nil {
		return request{}, err
	}
	r := request{Kind: kind}
	if kind == KindGenesis {
		key, err := document(obj, "broker_key")
		if err != nil || len(key) != ed25519.PublicKeySize {
			return request{}, ErrBrokerKey
		}
		r.BrokerKey = key
	}
	for _, name := range want {
		switch name {
		case "after":
			r.After, err = count(obj, name)
		case "at":
			r.At, err = count(obj, name)
		case "witness":
			r.Witness, err = document(obj, name)
		}
		if err != nil {
			return request{}, err
		}
	}
	if kind == KindPrepare {
		if err := json.Unmarshal(body, &r.Evidence); err != nil || r.Receipts == nil || r.OwnerRecords == nil {
			return request{}, history("missing or invalid receipt evidence")
		}
		// Hash exactly the configuration the peer supplied. A typed decode
		// alone discards unknown fields and fills in omitted zero values.
		if reg := r.Registration; reg != nil && !sameJSON(obj["registration"], reg) {
			return request{}, fmt.Errorf("%w: %w", ErrHistory, rbstate.WitnessRefusal(rbrecord.StoreStale))
		}
	}
	return r, nil
}

var (
	stateMembers   = []string{"at", "digest", "format", "generation", "head", "kind", "seq", "witness"}
	refusedMembers = []string{"code", "format", "kind"}
)

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func encodeState(s State) ([]byte, error) {
	var witness any
	if s.Witness != nil {
		witness = base64.StdEncoding.EncodeToString(s.Witness)
	}
	obj := map[string]any{"at": nullable(s.At), "digest": nullable(s.Digest), "format": Format,
		"generation": s.Generation, "head": nullable(s.Head), "kind": kindState, "seq": s.Seq, "witness": witness}
	if s.Abandoned != "" {
		obj["abandoned"] = s.Abandoned
	}
	return canonical(obj)
}

func encodeRefusal(code string) []byte {
	b, _ := canonical(map[string]any{"code": code, "format": Format, "kind": kindRefused})
	return b
}

// helloBody is the server's greeting, sent with its credentials.
func helloBody() []byte {
	b, _ := canonical(map[string]any{"format": Format, "kind": kindHello})
	return b
}

// optDigest reads a member that is null or a sha256 digest.
func optDigest(obj map[string]any, name string) (string, error) {
	switch v := obj[name].(type) {
	case nil:
		return "", nil
	case string:
		if digestPattern.MatchString(v) {
			return v, nil
		}
	}
	return "", fmt.Errorf("%w: %s is not a digest", ErrMalformed, name)
}

// decodeReply reads the server's answer: a state, or a refusal as the error
// its code stands for.
func decodeReply(body []byte) (State, error) {
	obj, err := parseFrame(body)
	if err != nil {
		return State{}, err
	}
	switch obj["kind"] {
	case kindRefused:
		if err := exactly(obj, refusedMembers); err != nil {
			return State{}, err
		}
		code, _ := obj["code"].(string)
		switch c := rbrecord.Code(code); c {
		case rbrecord.OwnerNamespace, rbrecord.OwnerKey, rbrecord.OwnerSignature, rbrecord.OwnerPrincipal, rbrecord.Retired, rbrecord.Quarantined, rbrecord.ReleaseStale, rbrecord.StoreStale, rbrecord.EnvelopeDigestMismatch, rbrecord.ReleasePending, rbrecord.ReleaseNotQuarantined, rbrecord.ReleaseCountersMismatch, rbrecord.ReconcileStale, rbrecord.SuccessorMismatch, rbrecord.SuccessorUnverifiable, rbrecord.SuccessorConflict, rbrecord.SuccessorNotFrozen:
			return State{}, fmt.Errorf("%w: %w", ErrHistory, rbstate.WitnessRefusal(c))
		}
		return State{}, &RefusedError{Code: code}
	case kindState:
	default:
		return State{}, fmt.Errorf("%w: unknown reply kind", ErrMalformed)
	}
	var s State
	if _, ok := obj["abandoned"]; ok {
		if s.Abandoned, err = optDigest(obj, "abandoned"); err != nil || s.Abandoned == "" {
			return State{}, fmt.Errorf("%w: abandoned must name a document", ErrMalformed)
		}
		delete(obj, "abandoned")
	}
	if err := exactly(obj, stateMembers); err != nil {
		return State{}, err
	}
	if s.Seq, err = count(obj, "seq"); err != nil {
		return State{}, err
	}
	if s.Generation, err = count(obj, "generation"); err != nil {
		return State{}, err
	}
	for name, p := range map[string]*string{"at": &s.At, "digest": &s.Digest, "head": &s.Head} {
		if *p, err = optDigest(obj, name); err != nil {
			return State{}, err
		}
	}
	if obj["witness"] != nil {
		if s.Witness, err = document(obj, "witness"); err != nil {
			return State{}, err
		}
	}
	if (s.Seq == 0) != (s.Head == "") {
		return State{}, fmt.Errorf("%w: the sequence and head disagree", ErrMalformed)
	}
	return s, nil
}

// RefusedError is the witness's refusal of a request. It matches, with
// errors.Is, the error its code stands for (ErrConflict, ErrHistory, ...).
type RefusedError struct{ Code string }

func (e *RefusedError) Error() string     { return "witnessd: the witness refused: " + e.Code }
func (e *RefusedError) Is(err error) bool { return errors.Is(errorOf(e.Code), err) }
