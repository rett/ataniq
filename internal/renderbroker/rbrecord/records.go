// Package rbrecord implements the revision 16 render broker wire records.
package rbrecord

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
)

// Format is the required discriminator carried by every record.
type Format string

func (f Format) recordFormat() Format { return f }

// Record is a discriminated §4 wire object. Decode returns its concrete pointer.
type Record interface {
	recordFormat() Format
}

var formats = map[Format]reflect.Type{
	"render-envelope/1":     reflect.TypeFor[Envelope](),
	"render-qualify/1":      reflect.TypeFor[Qualify](),
	"render-registration/1": reflect.TypeFor[Registration](),
	"render-launch/1":       reflect.TypeFor[Launch](),
	"render-status/1":       reflect.TypeFor[Status](),
	"render-receipts/1":     reflect.TypeFor[Receipts](),
	"render-output/1":       reflect.TypeFor[Output](),
	"render-stop/1":         reflect.TypeFor[Stop](),
	"render-reconcile/1":    reflect.TypeFor[Reconcile](),
	"render-job-lookup/1":   reflect.TypeFor[JobLookup](),
	"render-release/1":      reflect.TypeFor[Release](),
	"render-receipt/1":      reflect.TypeFor[Receipt](),
}

// Decode returns a pointer to the record named by format. All fields, even
// nullable ones, must be present. Signature fields are carried without authentication.
func Decode(wire []byte) (Record, error) {
	obj, err := rbjson.Parse(wire)
	if err != nil {
		return nil, err
	}
	name, _ := obj["format"].(string)
	t := formats[Format(name)]
	if t == nil {
		return nil, rbjson.ErrMalformed
	}
	rec := reflect.New(t)
	if !bind(rec.Elem(), obj) {
		return nil, rbjson.ErrMalformed
	}
	return rec.Interface().(Record), nil
}

// Encode checks the typed record and returns its canonical bytes. Request
// bodies use rbjson.Parse's object representation (in particular, int64).
func Encode(rec Record) ([]byte, error) {
	v := reflect.ValueOf(rec)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if !v.IsValid() || v.Kind() != reflect.Struct || formats[rec.recordFormat()] != v.Type() {
		return nil, rbjson.ErrMalformed
	}
	wire, err := json.Marshal(rec)
	if err != nil {
		return nil, rbjson.ErrMalformed
	}
	decoded, err := Decode(wire)
	if err != nil {
		return nil, err
	}
	// Marshal can silently replace invalid UTF-8 and coerce Go values in an
	// open body. Only emit a value its wire type can represent losslessly.
	if !reflect.DeepEqual(reflect.ValueOf(decoded).Elem().Interface(), v.Interface()) {
		return nil, rbjson.ErrMalformed
	}
	return rbjson.Canonicalize(wire)
}

// The tagged Go fields are the schema. Pointers permit null, slices require
// arrays (including []), and the sole open object is the launch request body.
func bind(dst reflect.Value, src any) bool {
	switch dst.Kind() {
	case reflect.Pointer:
		if src == nil {
			return true
		}
		dst.Set(reflect.New(dst.Type().Elem()))
		return bind(dst.Elem(), src)
	case reflect.Struct:
		obj, ok := src.(map[string]any)
		if !ok || len(obj) != dst.NumField() {
			return false
		}
		for i := 0; i < dst.NumField(); i++ {
			name := dst.Type().Field(i).Tag.Get("json")
			v, found := obj[name]
			if !found || !bind(dst.Field(i), v) {
				return false
			}
		}
	case reflect.Slice:
		items, ok := src.([]any)
		if !ok {
			return false
		}
		dst.Set(reflect.MakeSlice(dst.Type(), len(items), len(items)))
		for i, v := range items {
			if !bind(dst.Index(i), v) {
				return false
			}
		}
	default:
		v := reflect.ValueOf(src)
		if v.Kind() != dst.Kind() || !v.CanConvert(dst.Type()) {
			return false
		}
		dst.Set(v.Convert(dst.Type()))
	}
	if rule, ok := dst.Interface().(interface{ valid() bool }); ok {
		return rule.valid()
	}
	return true
}

type Identifier string
type Digest string
type Timestamp string
type Date string
type Positive int64
type Count int64

var digestPattern = regexp.MustCompile("^sha256:[a-f0-9]{64}$")

func (id Identifier) valid() bool { return rbjson.ValidIdentifier(string(id)) }

func (d Digest) valid() bool { return digestPattern.MatchString(string(d)) }

func (t Timestamp) valid() bool { return rbjson.ValidTime(string(t)) }

func (d Date) valid() bool {
	_, err := time.Parse(time.DateOnly, string(d))
	return err == nil
}

func (n Positive) valid() bool { return n >= 1 }

func (n Count) valid() bool { return n >= 0 }

type EnvelopeRef struct {
	ID     Identifier `json:"id"`
	SHA256 Digest     `json:"sha256"`
}

type PackRef struct {
	Name   Identifier `json:"name"`
	SHA256 Digest     `json:"sha256"`
}

type Head struct {
	Sequence Positive `json:"sequence"`
	SHA256   Digest   `json:"sha256"`
}

type Counters struct {
	Calls        Count `json:"calls"`
	ReservedOpen Count `json:"reserved_open"`
	Settled      Count `json:"settled"`
}

type Envelope struct {
	Format      `json:"format"`
	ID          Identifier         `json:"id"`
	WorkItem    Identifier         `json:"work_item"`
	Purpose     string             `json:"purpose"`
	Generator   EnvelopeGenerator  `json:"generator"`
	Unit        string             `json:"unit"`
	Caps        Caps               `json:"caps"`
	Bounds      Bounds             `json:"bounds"`
	Hosts       Hosts              `json:"hosts"`
	NotBefore   Timestamp          `json:"not_before"`
	ExpiresAt   Timestamp          `json:"expires_at"`
	Credential  Credential         `json:"credential"`
	Ceiling     Ceiling            `json:"ceiling"`
	Estimate    Estimate           `json:"estimate"`
	GateKey     GateKey            `json:"gate_key"`
	Predecessor *Predecessor       `json:"predecessor"`
	BrokerKeyID string             `json:"broker_key_id"`
	IssuedAt    Timestamp          `json:"issued_at"`
	Signature   rbsig.SSHSignature `json:"signature"`
}

type EnvelopeGenerator struct {
	Pack       Identifier `json:"pack"`
	PackSHA256 Digest     `json:"pack_sha256"`
	Model      string     `json:"model"`
	Operation  string     `json:"operation"`
}

type Caps struct {
	PerCallUnits   Positive `json:"per_call_units"`
	AggregateUnits Positive `json:"aggregate_units"`
	MaxCalls       Positive `json:"max_calls"`
}

type Bounds struct {
	MaxImagesPerCall   Positive `json:"max_images_per_call"`
	MaxMPTier          Positive `json:"max_mp_tier"`
	MaxReferenceImages Count    `json:"max_reference_images"`
	OutputFormats      []string `json:"output_formats"`
}

type Hosts struct {
	Submit   []string `json:"submit"`
	Poll     []string `json:"poll"`
	Download []string `json:"download"`
}

type Credential struct {
	Kind    string     `json:"kind"`
	Label   Identifier `json:"label"`
	Prepaid Prepaid    `json:"prepaid"`
}

type Prepaid struct {
	Declared  bool   `json:"declared"`
	AutoTopUp bool   `json:"auto_top_up"`
	Source    string `json:"source"`
}

type Ceiling struct {
	Kind string `json:"kind"`
}

type Estimate struct {
	Currency     string `json:"currency"`
	PerUnit      string `json:"per_unit"`
	AsOf         Date   `json:"as_of"`
	EstimateOnly bool   `json:"estimate_only"`
}

type GateKey struct {
	Alg    string `json:"alg"`
	KeyID  string `json:"key_id"`
	Public string `json:"public"`
}

type Predecessor struct {
	ID     Identifier `json:"id"`
	SHA256 Digest     `json:"sha256"`
	Spent  Counters   `json:"spent"`
}

func (e Envelope) valid() bool {
	return (e.Purpose == "ordinary" || e.Purpose == "qualification-trial") &&
		e.Generator.Operation == "submit-poll-fetch/1" && e.Credential.Kind == "api-key" &&
		e.Credential.Prepaid.Source == "owner-declared" && e.Ceiling.Kind == "prepaid-balance" &&
		e.Estimate.EstimateOnly && rbjson.ValidDecimal(e.Estimate.PerUnit) &&
		e.GateKey.Alg == "ed25519" && validBase64(e.GateKey.Public, base64.StdEncoding, 32) &&
		validKeyID(e.GateKey.KeyID) && validKeyID(e.BrokerKeyID)
}

func validBase64(s string, enc *base64.Encoding, size int) bool {
	if len(s) != enc.EncodedLen(size) {
		return false
	}
	b, err := enc.Strict().DecodeString(s)
	return err == nil && len(b) == size
}

func validKeyID(s string) bool {
	raw, ok := strings.CutPrefix(s, "SHA256:")
	return ok && validBase64(raw, base64.RawStdEncoding, 32)
}

func uniqueStrings(items []string, min, max int, allowed func(string) bool) bool {
	if len(items) < min || len(items) > max {
		return false
	}
	for i, s := range items {
		if !allowed(s) || slices.Contains(items[:i], s) {
			return false
		}
	}
	return true
}

func (b Bounds) valid() bool {
	return uniqueStrings(b.OutputFormats, 1, 2, func(s string) bool { return s == "jpeg" || s == "png" })
}

func (h Hosts) valid() bool {
	for _, list := range [][]string{h.Submit, h.Poll, h.Download} {
		if !uniqueStrings(list, 1, 8, rbjson.ValidHostname) {
			return false
		}
	}
	return true
}

type Qualify struct {
	Format    `json:"format"`
	Pack      PackRef                 `json:"pack"`
	Model     string                  `json:"model"`
	Origins   Hosts                   `json:"origins"`
	Terms     QualificationTerms      `json:"terms"`
	Facts     []string                `json:"facts"`
	Evidence  []QualificationEvidence `json:"evidence"`
	IssuedAt  Timestamp               `json:"issued_at"`
	Signature rbsig.SSHSignature      `json:"signature"`
}

type QualificationTerms struct {
	URL        string `json:"url"`
	PlanTier   string `json:"plan_tier"`
	DeclaredOn Date   `json:"declared_on"`
}

type QualificationEvidence struct {
	Kind      string `json:"kind"`
	Reference string `json:"reference"`
	SHA256    Digest `json:"sha256"`
	Dated     Date   `json:"dated"`
}

func (q Qualify) valid() bool {
	facts := []string{"model-id", "request-schema", "billing-rule", "references-billing", "tiers", "response-mapping", "zero-charge-outcomes", "recovery-non-billable", "origins"}
	return len(q.Evidence) >= 1 && len(q.Evidence) <= 16 && uniqueStrings(q.Facts, 0, len(facts), func(s string) bool { return slices.Contains(facts, s) })
}

func (e QualificationEvidence) valid() bool {
	return e.Kind == "provider-statement" || e.Kind == "trial-receipt" || e.Kind == "documentation"
}

type Registration struct {
	Format        `json:"format"`
	Envelope      EnvelopeRef       `json:"envelope"`
	Owner         rbsig.OwnerPin    `json:"owner"`
	BrokerKeyID   string            `json:"broker_key_id"`
	Pack          PackRef           `json:"pack"`
	Head          *Head             `json:"head"`
	EnvelopeState EnvelopeState     `json:"envelope_state"`
	RegisteredAt  Timestamp         `json:"registered_at"`
	Time          Timestamp         `json:"time"`
	Signature     rbsig.EdSignature `json:"signature"`
}

type EnvelopeState string

func (s EnvelopeState) valid() bool { return s == "open" || s == "stopped" }

func (r Registration) valid() bool { return validKeyID(r.BrokerKeyID) && validKeyID(r.Owner.KeyID) }

type Launch struct {
	Format       `json:"format"`
	AttemptID    Identifier        `json:"attempt_id"`
	IntentID     Identifier        `json:"intent_id"`
	Envelope     EnvelopeRef       `json:"envelope"`
	Generator    Generator         `json:"generator"`
	Operation    Operation         `json:"operation"`
	Endpoint     Endpoint          `json:"endpoint"`
	Request      Request           `json:"request"`
	Declared     Declared          `json:"declared"`
	OutputSlots  []OutputSlot      `json:"output_slots"`
	Medium       Medium            `json:"medium"`
	PriorReceipt *Head             `json:"prior_receipt"`
	IssuedAt     Timestamp         `json:"issued_at"`
	Signature    rbsig.EdSignature `json:"signature"`
}

type Generator struct {
	Pack       Identifier `json:"pack"`
	PackSHA256 Digest     `json:"pack_sha256"`
	Model      string     `json:"model"`
}

type Operation struct {
	Kind             string   `json:"kind"`
	WallClockSeconds Positive `json:"wall_clock_seconds"`
}

type Endpoint struct {
	Origin string `json:"origin"`
	Path   string `json:"path"`
}

type Request struct {
	MediaType string         `json:"media_type"`
	Body      map[string]any `json:"body"`
	SHA256    Digest         `json:"sha256"`
}

type Declared struct {
	Unit           string   `json:"unit"`
	WorstCaseUnits Positive `json:"worst_case_units"`
}

type OutputSlot struct {
	Slot       Identifier `json:"slot"`
	MediaTypes []string   `json:"media_types"`
}

type Medium struct {
	Name       Identifier `json:"name"`
	SHA256     Digest     `json:"sha256"`
	SpecSHA256 Digest     `json:"spec_sha256"`
}

func (s OutputSlot) valid() bool {
	return uniqueStrings(s.MediaTypes, 1, 2, func(s string) bool { return s == "image/jpeg" || s == "image/png" })
}

func (l Launch) valid() bool {
	host, ok := strings.CutPrefix(l.Endpoint.Origin, "https://")
	if !ok || !rbjson.ValidHostname(host) || l.Operation.WallClockSeconds > 3600 || l.Request.MediaType != "application/json" ||
		len(l.OutputSlots) < 1 || len(l.OutputSlots) > 16 {
		return false
	}
	seen := make(map[Identifier]bool, len(l.OutputSlots))
	for _, s := range l.OutputSlots {
		if seen[s.Slot] {
			return false
		}
		seen[s.Slot] = true
	}
	return true
}

type Status struct {
	Format    `json:"format"`
	Envelope  EnvelopeRef       `json:"envelope"`
	AttemptID Identifier        `json:"attempt_id"`
	KnownHead *Head             `json:"known_head"`
	IssuedAt  Timestamp         `json:"issued_at"`
	Signature rbsig.EdSignature `json:"signature"`
}

type Receipts struct {
	Format       `json:"format"`
	Envelope     EnvelopeRef       `json:"envelope"`
	FromSequence Positive          `json:"from_sequence"`
	IssuedAt     Timestamp         `json:"issued_at"`
	Signature    rbsig.EdSignature `json:"signature"`
}

type Output struct {
	Format    `json:"format"`
	Envelope  EnvelopeRef       `json:"envelope"`
	AttemptID Identifier        `json:"attempt_id"`
	Slot      Identifier        `json:"slot"`
	IssuedAt  Timestamp         `json:"issued_at"`
	Signature rbsig.EdSignature `json:"signature"`
}

type Stop struct {
	Format         `json:"format"`
	Envelope       EnvelopeRef       `json:"envelope"`
	Code           Code              `json:"code"`
	AtSequence     *int64            `json:"at_sequence"`
	EvidenceSHA256 *Digest           `json:"evidence_sha256"`
	IssuedAt       Timestamp         `json:"issued_at"`
	Signature      rbsig.EdSignature `json:"signature"`
}

type Reconcile struct {
	Format    `json:"format"`
	Envelope  EnvelopeRef        `json:"envelope"`
	Head      Head               `json:"head"`
	Attempt   *AttemptRef        `json:"attempt"`
	Evidence  Evidence           `json:"evidence"`
	Decision  Decision           `json:"decision"`
	IssuedAt  Timestamp          `json:"issued_at"`
	Signature rbsig.SSHSignature `json:"signature"`
}

type AttemptRef struct {
	AttemptID    Identifier `json:"attempt_id"`
	PriorReceipt Head       `json:"prior_receipt"`
}

type Evidence struct {
	Kind      string `json:"kind"`
	Reference string `json:"reference"`
	SHA256    Digest `json:"sha256"`
}

func (e Evidence) valid() bool { return e.Kind == "provider-statement" || e.Kind == "owner-review" }

type Decision struct {
	ChargedUnits *Count   `json:"charged_units"`
	ReopenStop   *StopRef `json:"reopen_stop"`
	RepeatIntent bool     `json:"repeat_intent"`
}

type StopRef struct {
	Code     Code     `json:"code"`
	Sequence Positive `json:"sequence"`
}

type JobLookup struct {
	Format    `json:"format"`
	Envelope  EnvelopeRef        `json:"envelope"`
	AttemptID Identifier         `json:"attempt_id"`
	JobRef    *Digest            `json:"job_ref"`
	IssuedAt  Timestamp          `json:"issued_at"`
	Signature rbsig.SSHSignature `json:"signature"`
}

type Release struct {
	Format    `json:"format"`
	Envelope  EnvelopeRef        `json:"envelope"`
	Head      *Head              `json:"head"`
	Counters  Counters           `json:"counters"`
	Evidence  Evidence           `json:"evidence"`
	IssuedAt  Timestamp          `json:"issued_at"`
	Signature rbsig.SSHSignature `json:"signature"`
}

type Receipt struct {
	Format            `json:"format"`
	Kind              string            `json:"kind"`
	Envelope          EnvelopeRef       `json:"envelope"`
	AttemptID         *Identifier       `json:"attempt_id"`
	IntentID          *Identifier       `json:"intent_id"`
	Sequence          Positive          `json:"sequence"`
	PreviousSHA256    *Digest           `json:"previous_sha256"`
	Request           *ReceiptRequest   `json:"request"`
	Packs             *ReceiptPacks     `json:"packs"`
	Model             *string           `json:"model"`
	OutputSlots       []Identifier      `json:"output_slots"`
	Status            *string           `json:"status"`
	Code              *Code             `json:"code"`
	StopDetail        *StopDetail       `json:"stop_detail"`
	OwnerRecordSHA256 *Digest           `json:"owner_record_sha256"`
	EnvelopeState     EnvelopeState     `json:"envelope_state"`
	Provider          *Provider         `json:"provider"`
	Units             *Units            `json:"units"`
	Usage             Usage             `json:"usage"`
	Cost              *Reading          `json:"cost"`
	Delivery          *string           `json:"delivery"`
	Cumulative        Counters          `json:"cumulative"`
	Outputs           []PublishedOutput `json:"outputs"`
	Terms             *ReceiptTerms     `json:"terms"`
	KeyLabel          *Identifier       `json:"key_label"`
	BrokerVersion     string            `json:"broker_version"`
	Time              Timestamp         `json:"time"`
	Signature         rbsig.EdSignature `json:"signature"`
}

type ReceiptRequest struct {
	SHA256         Digest `json:"sha256"`
	DeclaredSHA256 Digest `json:"declared_sha256"`
	LaunchSHA256   Digest `json:"launch_sha256"`
}

type ReceiptPacks struct {
	Generator PackRef `json:"generator"`
	Medium    Medium  `json:"medium"`
}

type StopDetail struct {
	By             string    `json:"by"`
	Code           Code      `json:"code"`
	AtSequence     *int64    `json:"at_sequence"`
	EvidenceSHA256 *Digest   `json:"evidence_sha256"`
	Conflict       *Conflict `json:"conflict"`
}

type Conflict struct {
	AttemptID               Identifier `json:"attempt_id"`
	OriginalLaunchSHA256    Digest     `json:"original_launch_sha256"`
	ConflictingLaunchSHA256 Digest     `json:"conflicting_launch_sha256"`
}

type Provider struct {
	JobRef     *Digest `json:"job_ref"`
	HTTPStatus *int64  `json:"http_status"`
}

type Units struct {
	Unit     string `json:"unit"`
	Declared Count  `json:"declared"`
	Derived  *Count `json:"derived"`
	Reserved Count  `json:"reserved"`
	Settled  Count  `json:"settled"`
	Overrun  Count  `json:"overrun"`
}

type Usage struct {
	Source   string    `json:"source"`
	Readings []Reading `json:"readings"`
}

type Reading struct {
	Path  string `json:"path"`
	Unit  string `json:"unit"`
	Value string `json:"value"`
	Valid bool   `json:"valid"`
	Phase string `json:"phase"`
}

type PublishedOutput struct {
	Slot      Identifier `json:"slot"`
	SHA256    Digest     `json:"sha256"`
	MediaType string     `json:"media_type"`
	Size      Count      `json:"size"`
}

type ReceiptTerms struct {
	URL        string `json:"url"`
	PlanTier   string `json:"plan_tier"`
	Source     string `json:"source"`
	DeclaredOn Date   `json:"declared_on"`
}

func (c Code) valid() bool { return rbjson.ValidCode(string(c)) }

func (d StopDetail) valid() bool { return d.By == "broker" || d.By == "qargi" || d.By == "owner" }

func (u Usage) valid() bool {
	return len(u.Readings) <= 8 && (u.Source == "provider-reported" || u.Source == "derived" || u.Source == "none")
}

func (r Reading) valid() bool {
	return (r.Phase == "submit" || r.Phase == "ready") && utf8.RuneCountInString(r.Value) <= 64
}

func (t ReceiptTerms) valid() bool { return t.Source == "owner-declared" }

// The codec checks field domains. The §4.7 invariants relating kind,
// status, units and delivery belong to receipt verification: even a forged
// but structurally valid receipt must survive encoding for that check.
func (r Receipt) valid() bool {
	switch r.Kind {
	case "attempt", "stop", "reconcile", "release":
	default:
		return false
	}
	if r.Status != nil {
		switch *r.Status {
		case "settled", "uncertain", "refused", "unsupported":
		default:
			return false
		}
	}
	if r.Delivery != nil {
		switch *r.Delivery {
		case "complete", "partial", "none":
		default:
			return false
		}
	}
	return r.Code == nil || r.Code.Listed()
}
