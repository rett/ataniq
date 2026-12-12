package rbvector

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

type Step struct {
	Op, At, Crash, Event string
	Response             Object
}

func parseStep(o Object) (Step, error) {
	s := Step{}
	s.Op, _ = o["op"].(string)
	f := fields{"op": str}
	switch s.Op {
	case "crash":
		f["at?"] = enum("prepare", "after-store")
	case "suspend":
	case "submit", "poll", "fetch":
		f["crash?"] = enum("after-send", "after-record")
		if event, ok := o["event"]; ok {
			events := []string{"no-answer"}
			if s.Op != "fetch" {
				events = append(events, "wall-clock-exceeded")
			}
			if s.Op == "submit" {
				events = append(events, "connection-lost-after-send", "refused-before-connect")
			}
			f["event"] = enum(events...)
			switch event {
			case "no-answer":
				f["reason?"] = str
			case "refused-before-connect":
				f["reason"] = enum("host-not-pinned", "name-resolution-failed", "address-not-global-unicast", "dial-hook-refused")
			}
		} else if s.Op == "fetch" {
			f["response"] = fields{"status": num, "body_b64": str, "media_type": str}.check
		} else {
			f["response"] = fields{"status": num, "body_text": str}.check
		}
	default:
		return s, fmt.Errorf("unknown provider op %q", s.Op)
	}
	if err := f.check(o); err != nil {
		return s, err
	}
	s.At, _ = o["at"].(string)
	s.Crash, _ = o["crash"].(string)
	s.Event, _ = o["event"].(string)
	s.Response, _ = o["response"].(Object)
	return s, nil
}

type Clock struct{ now, sendNow string }

// Launch and execute take their operation reading first. Subsequent reads
// see the send-time clock, including when the broker signs its receipts.
func (c *Clock) Now() string {
	now := c.now
	if c.sendNow != "" {
		c.now, c.sendNow = c.sendNow, ""
	}
	return now
}

type signer struct {
	key ed25519.PrivateKey
	id  string
}

// VectorSigner uses the public fixture derivation in vectors/common/keys.json.
func VectorSigner() rbrecord.Signer {
	seed := sha256.Sum256([]byte("FAKE TEST KEY render-broker draft role=broker NEVER USE"))
	key := ed25519.NewKeyFromSeed(seed[:])
	id, _ := rbsig.KeyID(key.Public().(ed25519.PublicKey))
	return signer{key, id}
}
func (s signer) KeyID() string                               { return s.id }
func (s signer) Sign(data []byte) (rbsig.EdSignature, error) { return rbsig.SignEd25519(s.key, data) }

// Request contains the actual outgoing bytes. A nil Body means no body.
// AuthHeader is the name of the header, as specified by the vector.
type Request struct {
	Op, Method, URL         string
	AuthHeader, ContentType *string
	Body                    []byte
}

type Outbound struct {
	Op          string  `json:"op"`
	Method      string  `json:"method"`
	URL         string  `json:"url"`
	AuthHeader  *string `json:"auth_header"`
	ContentType *string `json:"content_type"`
	BodySHA256  *string `json:"body_sha256"`
}

type Transport struct {
	steps        []Step
	outbound     []Outbound
	crashPoint   string
	afterRecord  bool
	clockStarted bool
	fault        error
}

type providerCrash struct{}

// Checkpoint is called immediately after the witnessed prepare, store commit,
// or durable recording of a provider response, before proceeding. Unwinding
// here leaves the broker at exactly the interrupted transaction boundary.
func (t *Transport) Checkpoint(point string) {
	if point == "after-record" && t.afterRecord {
		t.afterRecord = false
		panic(providerCrash{})
	}
	if point != "after-prepare" && point != "after-store" {
		return
	}
	if point == t.crashPoint {
		panic(providerCrash{})
	}
	if len(t.steps) == 0 || t.steps[0].Op != "crash" {
		return
	}
	at := t.steps[0].At
	if (at == "prepare" && point == "after-prepare") || at == point {
		t.steps = t.steps[1:]
		panic(providerCrash{})
	}
}

// SuspendBeforeFetch consumes a pause only when the broker has reached T-ready.
// The broker owns its handle and resumes it on a later complete event.
func (t *Transport) SuspendBeforeFetch() bool {
	if len(t.steps) == 0 || t.steps[0].Op != "suspend" {
		return false
	}
	t.steps = t.steps[1:]
	return true
}

// Send returns the scripted response or provider event. Wall-clock exhaustion
// precedes the send. Connection loss follows it. Refused operations can leave
// unused steps, so the observed requests are checked against expected.outbound.
func (t *Transport) Send(r Request) (response Object, event string, err error) {
	if t.fault != nil {
		return nil, "", t.fault
	}
	if len(t.steps) == 0 {
		t.fault = fmt.Errorf("unscripted %s to %s", r.Op, r.URL)
		return nil, "", t.fault
	}
	s := t.steps[0]
	t.steps = t.steps[1:]
	if s.Op == "crash" && s.At == "" {
		panic(providerCrash{})
	}
	if s.Op != r.Op || s.Op == "suspend" || s.Op == "crash" {
		t.fault = fmt.Errorf("provider expected %s, got %s", s.Op, r.Op)
		return nil, "", t.fault
	}
	if s.Event == "wall-clock-exceeded" || s.Event == "refused-before-connect" {
		return nil, s.Event, nil
	}
	out := Outbound{Op: r.Op, Method: r.Method, URL: r.URL, AuthHeader: copyString(r.AuthHeader), ContentType: copyString(r.ContentType)}
	if r.Body != nil {
		digest := rbjson.ByteDigest(r.Body)
		out.BodySHA256 = &digest
	}
	t.outbound = append(t.outbound, out)
	if s.Crash == "after-send" {
		panic(providerCrash{})
	}
	if s.Crash == "after-record" {
		t.afterRecord = true
	}
	return s.Response, s.Event, nil
}

func copyString(s *string) *string {
	if s == nil {
		return nil
	}
	v := *s
	return &v
}

// Fakes are the simulated process environment. Domains is the durable disk:
// the store and witness the broker reads and writes, which the driver also
// snapshots, damages and rebuilds from.
type Fakes struct {
	omitOwnerCheck bool
	witnessJudged  bool
	elapsed        time.Duration
	Domains        *Domains
	Clock          Clock
	Transport      Transport
	Signer         rbrecord.Signer
}

func (f *Fakes) begin(e Event) {
	f.witnessJudged = false
	f.omitOwnerCheck = e.Params["request_check"] == false
	f.Clock = Clock{now: e.Now, sendNow: e.SendNow}
	f.Transport = Transport{steps: e.Provider, crashPoint: e.CrashPoint, outbound: []Outbound{}}
}
