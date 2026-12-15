package rbstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbpack"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

// The two durable domains of formats.md section 1, typed. Every member is a
// row of the durable-field table, under the same name, and nothing else; the
// serialized form is the one rbvector/domains.go fixes, byte for byte both
// ways. Signed records (envelopes, receipts, owner records, qualifications,
// release plan attempts, pending release states and audit entries) are kept
// as their stored bytes: judging them is verification, which works on the
// exact bytes.

// StoreDoc is the store domain.
type StoreDoc struct {
	Config         Config                     `json:"config"`
	Qualifications map[string]json.RawMessage `json:"qualifications"`
	// LastTime is a copy of the last write time; it decides nothing.
	LastTime *string `json:"last_time"`
	// Fenced caches the witnessed ids with no store entry, recomputed at
	// every startup. Decisions read the witness instead.
	Fenced    map[string]string `json:"fenced"`
	Audit     []json.RawMessage `json:"audit"`
	Envelopes map[string]*Entry `json:"envelopes"`
}

// Config is the broker configuration: owner pin, key entries, limits,
// installed packs and the version.
type Config struct {
	OwnerPin       rbsig.OwnerPin      `json:"owner_pin"`
	Version        string              `json:"version"`
	InstalledPacks map[string]string   `json:"installed_packs"`
	KeyEntries     map[string]KeyEntry `json:"key_entries"`
	Limits         Limits              `json:"limits"`
}

type KeyEntry struct {
	Kind      string `json:"kind"`
	Prepaid   bool   `json:"prepaid"`
	AutoTopUp bool   `json:"auto_top_up"`
	Terms     Terms  `json:"terms"`
}

type Terms struct {
	URL        string `json:"url"`
	PlanTier   string `json:"plan_tier"`
	DeclaredOn string `json:"declared_on"`
}

// Limits are the operator limits of section 9, which a vector may override.
type Limits struct {
	DecisionBurst              int64 `json:"decision_burst"`
	DecisionsPerMinute         int64 `json:"decisions_per_minute"`
	EvidenceBytesPerEnvelope   int64 `json:"evidence_bytes_per_envelope"`
	FutureSkewSeconds          int64 `json:"future_skew_seconds"`
	HistoryPage                int64 `json:"history_page"`
	LaunchFreshnessSeconds     int64 `json:"launch_freshness_seconds"`
	MaxEnvelopeLifetimeSeconds int64 `json:"max_envelope_lifetime_seconds"`
	MaxReceiptsPerEnvelope     int64 `json:"max_receipts_per_envelope"`
	OutputBytesPerEnvelope     int64 `json:"output_bytes_per_envelope"`
	ReceiptReserve             int64 `json:"receipt_reserve"`
	TrialMaxCalls              int64 `json:"trial_max_calls"`
	TrialMaxUnits              int64 `json:"trial_max_units"`
}

// Entry is the store entry of one envelope. The slot it is filed under is
// its key in StoreDoc.Envelopes, which injected damage can make differ from
// the envelope's own id (misfile_envelope); see LookupSlot.
type Entry struct {
	Envelope json.RawMessage `json:"envelope"`
	// OwnerPin is the pin that accepted the envelope; every later
	// verification of it and of its owner records uses this pin.
	OwnerPin rbsig.OwnerPin `json:"owner_pin"`
	// Digest is absent only after damage (drop_store_digest).
	Digest       *string                    `json:"digest,omitempty"`
	RegisteredAt string                     `json:"registered_at"`
	Receipts     []json.RawMessage          `json:"receipts"`
	Counters     rbrecord.Counters          `json:"counters"`
	Stopped      []Stop                     `json:"stopped"`
	StopNotices  map[string]int64           `json:"stop_notices"`
	OwnerRecords map[string]json.RawMessage `json:"owner_records"`
	// Reconciles indexes owner records by digest to their receipt sequence.
	Reconciles    map[string]Checked[int64]   `json:"reconciles"`
	ReleasePlans  map[string]Plan             `json:"release_plans"`
	Conflicts     map[string]int64            `json:"conflicts"`
	Intents       map[string][]string         `json:"intents"`
	Terminal      bool                        `json:"terminal"`
	OwnerSlotUsed bool                        `json:"owner_slot_used"`
	EvidenceBytes int64                       `json:"evidence_bytes"`
	OutputBytes   int64                       `json:"output_bytes"`
	Bucket        Checked[Bucket]             `json:"bucket"`
	Attempts      map[string]Checked[Attempt] `json:"attempts"`
	// Quarantined and Retired are copies of the witness; they decide
	// nothing.
	Quarantined *string      `json:"quarantined"`
	Retired     *RetiredCopy `json:"retired"`
}

// Stop is an unresolved stop. By is derived from the signed receipt at
// Sequence.
type Stop struct {
	Code     string `json:"code"`
	Sequence int64  `json:"sequence"`
	By       string `json:"by"`
}

// Plan is a committed release plan.
type Plan struct {
	OwnerRecord string            `json:"owner_record"`
	Attempts    []json.RawMessage `json:"attempts"`
	Release     Pair              `json:"release"`
	Receipts    []Pair            `json:"receipts"`
	Digest      string            `json:"digest"`
}

// Bucket is the decision rate bucket: Tokens as of Time.
type Bucket struct {
	Time   string `json:"time"`
	Tokens int64  `json:"tokens"`
}

type RetiredCopy struct {
	By string `json:"by"`
}

// Phase is an attempt's durable phase.
type Phase string

const (
	PhaseAdmitted   Phase = "admitted"
	PhaseAccepted   Phase = "accepted" // T-accept: the job id is stored
	PhaseReady      Phase = "ready"    // T-ready: ready time and result addresses stored
	PhaseSettled    Phase = "settled"
	PhaseReconciled Phase = "reconciled"
	PhaseRefused    Phase = "refused"
	PhaseRefusedPre Phase = "refused-pre" // refused with no call made
	PhaseUncertain  Phase = "uncertain"
	PhaseUnreadable Phase = "unreadable"
)

var phases = []Phase{PhaseAdmitted, PhaseAccepted, PhaseReady, PhaseSettled, PhaseReconciled,
	PhaseRefused, PhaseRefusedPre, PhaseUncertain, PhaseUnreadable}

// Attempt holds the per-attempt rows of the durable-field table.
type Attempt struct {
	AttemptID     string                  `json:"attempt_id"`
	IntentID      string                  `json:"intent_id"`
	LaunchSHA256  string                  `json:"launch_sha256"`
	Request       rbrecord.ReceiptRequest `json:"request"`
	Packs         rbrecord.ReceiptPacks   `json:"packs"`
	Model         string                  `json:"model"`
	Slots         []string                `json:"slots"`
	SlotTypes     map[string][]string     `json:"slot_types"`
	Declared      int64                   `json:"declared"`
	Derived       int64                   `json:"derived"`
	Reserved      int64                   `json:"reserved"`
	Called        bool                    `json:"called"`
	Origin        string                  `json:"origin"`
	BodyB64       string                  `json:"body_b64"`
	Shape         Shape                   `json:"shape"`
	Qualification *string                 `json:"qualification"`
	Snapshot      Snapshot                `json:"snapshot"`
	// Epoch is the instance generation of the admission; a refused-pre
	// attempt has none.
	Epoch             *int64                  `json:"epoch,omitempty"`
	Phase             Phase                   `json:"phase"`
	Rev               int64                   `json:"rev"`
	JobID             *string                 `json:"job_id"`
	HTTPStatus        *int64                  `json:"http_status"`
	ReadyAt           *string                 `json:"ready_at"`
	ResultURLs        []string                `json:"result_urls"`
	Readings          []rbpack.Reading        `json:"readings"`
	EvidenceExhausted bool                    `json:"evidence_exhausted"`
	Outputs           map[string]StoredOutput `json:"outputs"`
	Receipts          []int64                 `json:"receipts"`
	SlotsLeft         int64                   `json:"slots_left"`
	// PubPending exists only once a refetch has reserved its publication.
	PubPending   *bool `json:"pub_pending,omitempty"`
	RepeatIntent bool  `json:"repeat_intent"`
}

func (a *Attempt) check() error {
	if !slices.Contains(phases, a.Phase) {
		return fmt.Errorf("unknown phase %q", a.Phase)
	}
	return nil
}

// Shape is the request shape derived from the checked body (rbpack.Body).
type Shape struct {
	Images     int64  `json:"images"`
	Width      int64  `json:"width"`
	Height     int64  `json:"height"`
	Tier       int64  `json:"tier"`
	Derived    int64  `json:"derived"`
	References int64  `json:"references"`
	Format     string `json:"format"`
}

// Snapshot is the credential attribution taken at admission.
type Snapshot struct {
	KeyLabel string                `json:"key_label"`
	Terms    rbrecord.ReceiptTerms `json:"terms"`
}

// StoredOutput holds fetched bytes with the digest and size taken at fetch.
type StoredOutput struct {
	SHA256    string `json:"sha256"`
	MediaType string `json:"media_type"`
	Size      int64  `json:"size"`
	BodyB64   string `json:"body_b64"`
}

// Pair is a two-element [sequence, string] array: an unresolved stop in a
// witnessed summary, a plan's receipt reference and its release reference.
type Pair struct {
	Sequence int64
	Value    string
}

func (p Pair) MarshalJSON() ([]byte, error) { return json.Marshal([]any{p.Sequence, p.Value}) }

func (p *Pair) UnmarshalJSON(raw []byte) error {
	var a []json.RawMessage
	if err := json.Unmarshal(raw, &a); err != nil || len(a) != 2 {
		return errors.New("expected [sequence, string]")
	}
	if err := json.Unmarshal(a[0], &p.Sequence); err != nil {
		return err
	}
	return json.Unmarshal(a[1], &p.Value)
}

// WitnessVersion identifies documents with registration-time owner pins.
const WitnessVersion = 2

// WitnessDoc is the witness domain: the authority.
type WitnessDoc struct {
	Version int `json:"version"`
	// Generation is the instance generation, one per process start.
	Generation int64 `json:"generation"`
	// LastTime is the clock floor.
	LastTime *string `json:"last_time"`
	// Audit is the last job-lookup audit sequence issued.
	Audit     int64                    `json:"audit"`
	Policy    Policy                   `json:"policy"`
	Envelopes map[string]*WitnessEntry `json:"envelopes"`
}

// Policy is the digest of the configuration and the stored qualification
// records themselves, keyed by digest.
type Policy struct {
	Config         string                     `json:"config"`
	Qualifications map[string]json.RawMessage `json:"qualifications"`
}

type WitnessEntry struct {
	// OwnerPin is fixed at registration. A summary-free slot encodes an
	// explicit null. The decoder's canonical round trip rejects omission.
	OwnerPin       *rbsig.OwnerPin `json:"owner_pin"`
	Current        *Summary        `json:"current"`
	Previous       *Summary        `json:"previous"`
	Quarantine     *string         `json:"quarantine"`
	Retired        *string         `json:"retired"`
	PendingRelease *PendingRelease `json:"pending_release"`
}

// Frozen tells whether the witness freezes the envelope: quarantined,
// retired or pending a release.
func (we *WitnessEntry) Frozen() bool {
	return we != nil && (we.Quarantine != nil || we.Retired != nil || we.PendingRelease != nil)
}

// Summary is the witnessed summary of an envelope.
type Summary struct {
	Digest    string            `json:"digest"`
	Head      *Head             `json:"head"`
	Counters  rbrecord.Counters `json:"counters"`
	Stops     []Pair            `json:"stops"`
	Notices   map[string]int64  `json:"notices"`
	Plans     map[string]string `json:"plans"`
	Entry     string            `json:"entry"`
	Committed bool              `json:"committed"`
}

type Head struct {
	Sequence int64  `json:"sequence"`
	SHA256   string `json:"sha256"`
}

type PendingRelease struct {
	OwnerRecord string          `json:"owner_record"`
	PlanDigest  string          `json:"plan_digest"`
	Final       json.RawMessage `json:"final"`
	Frozen      json.RawMessage `json:"frozen"`
}

// An envelope id maps to an entry in both domains, never to null.
func (s *StoreDoc) check() error {
	for id, e := range s.Envelopes {
		if e == nil {
			return fmt.Errorf("envelopes.%s: null entry", id)
		}
	}
	return nil
}

func (w *WitnessDoc) check() error {
	if w.Version != WitnessVersion {
		return fmt.Errorf("unsupported witness document version %d", w.Version)
	}
	for id, we := range w.Envelopes {
		if we == nil {
			return fmt.Errorf("envelopes.%s: null entry", id)
		}
		if (we.OwnerPin == nil) != (we.Current == nil) || we.OwnerPin != nil && (we.OwnerPin.Principal == "" || we.OwnerPin.KeyID == "") {
			return fmt.Errorf("envelopes.%s: invalid owner_pin", id)
		}
	}
	return nil
}

// ParseStore and ParseWitness read a domain from its canonical bytes. A
// store value damage can reach with another type is kept, refused, in a
// Checked member; anything else that does not read back is an error.
func ParseStore(wire []byte) (*StoreDoc, error) {
	s := &StoreDoc{}
	if err := parseCanonical(wire, s); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	return s, nil
}

func ParseWitness(wire []byte) (*WitnessDoc, error) {
	w := &WitnessDoc{}
	if err := parseCanonical(wire, w); err != nil {
		return nil, fmt.Errorf("witness: %w", err)
	}
	return w, nil
}

// Encode returns a domain's canonical bytes.
func (s *StoreDoc) Encode() ([]byte, error) {
	wire, err := encode(s)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	return wire, nil
}

func (w *WitnessDoc) Encode() ([]byte, error) {
	wire, err := encode(w)
	if err != nil {
		return nil, fmt.Errorf("witness: %w", err)
	}
	return wire, nil
}

// Clone returns an independent copy.
func (s *StoreDoc) Clone() (*StoreDoc, error) {
	wire, err := s.Encode()
	if err != nil {
		return nil, err
	}
	return ParseStore(wire)
}

func (w *WitnessDoc) Clone() (*WitnessDoc, error) {
	wire, err := w.Encode()
	if err != nil {
		return nil, err
	}
	return ParseWitness(wire)
}

// NewDomains returns the domains of a broker that has written nothing yet:
// the configuration, no envelope, no qualification, no clock floor and the
// first instance generation.
func NewDomains(config Config) (*StoreDoc, *WitnessDoc, error) {
	s := &StoreDoc{Config: config, Qualifications: map[string]json.RawMessage{}, Fenced: map[string]string{},
		Audit: []json.RawMessage{}, Envelopes: map[string]*Entry{}}
	policy, err := PolicyOf(s)
	if err != nil {
		return nil, nil, err
	}
	w := &WitnessDoc{Version: WitnessVersion, Generation: 1, Policy: policy, Envelopes: map[string]*WitnessEntry{}}
	return s, w, nil
}

// Damaged lists the entry's members that injected damage left with a value
// of another type, sorted. Such an entry disagrees with the witness.
func (e *Entry) Damaged() []string {
	var bad []string
	if !e.Bucket.OK() {
		bad = append(bad, "bucket: "+e.Bucket.Err.Error())
	}
	for _, id := range slices.Sorted(maps.Keys(e.Attempts)) {
		if a := e.Attempts[id]; !a.OK() {
			bad = append(bad, "attempts."+id+": "+a.Err.Error())
		}
	}
	for _, k := range slices.Sorted(maps.Keys(e.Reconciles)) {
		if r := e.Reconciles[k]; !r.OK() {
			bad = append(bad, "reconciles."+k+": "+r.Err.Error())
		}
	}
	return bad
}

// Attempt returns a typed attempt. ok is false when it is absent; err is set
// when damage left it with a value that does not type-check.
func (e *Entry) Attempt(id string) (a *Attempt, ok bool, err error) {
	c, ok := e.Attempts[id]
	if !ok {
		return nil, false, nil
	}
	if !c.OK() {
		return nil, true, fmt.Errorf("attempt %s: %w", id, c.Err)
	}
	v := c.Value
	return &v, true, nil
}

// EnvelopeID is the id the stored envelope record names, or "" when the
// record names none.
func (e *Entry) EnvelopeID() string {
	o, err := rbjson.Parse(e.Envelope)
	if err != nil {
		return ""
	}
	id, _ := o["id"].(string)
	return id
}
