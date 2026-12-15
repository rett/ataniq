package rbpack

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"math/big"
	"slices"
	"strings"
	"unicode/utf8"

	"ataniq/internal/renderbroker/rbjson"
)

const (
	maxUnits   = 1<<53 - 1
	tierPixels = 1_048_576
)

var (
	ErrUnsupported     = errors.New("PACK_UNSUPPORTED")
	ErrBodyInvalid     = errors.New("BODY_INVALID")
	ErrBodyField       = errors.New("BODY_FIELD_NOT_ALLOWED")
	ErrUsageUnreadable = errors.New("USAGE_UNREADABLE")
)

type fieldRule struct {
	kind               string
	required           bool
	min, max, multiple int64
	values             []string
	maxItems, maxBytes int64
	magic              map[string][]byte
}

type usageField struct{ path, role, unit string }
type zeroRule struct {
	status       int64
	path, equals string
}

// Rules contains the executable rules of a supported generator pack.
type Rules struct {
	fields                               map[string]fieldRule
	count, width, height, format         string
	creditsPerUnit, mpPixels, mpDecimals int64
	costPath, mpPath                     string
	usage                                []usageField
	zero                                 []zeroRule
}

// LoadRules reads generator.json from the manifest-verified pack snapshot.
func LoadRules(pack fs.FS) (*Rules, error) {
	raw, err := fs.ReadFile(pack, "generator.json")
	if err != nil {
		return nil, err
	}
	root, err := rbjson.Parse(raw)
	if err != nil {
		return nil, ErrUnsupported
	}

	var d ruleDecoder
	d.object(root, "credential limits modality models name operation request rules service transport units usage version zero_charge", "fixture_note")
	if note, ok := root["fixture_note"]; ok {
		ruleValue[string](&d, note)
	}
	d.require(root["rules"] == "generator-rules/1")
	formats := d.metadata(root)
	d.operation(root["operation"])
	d.transport(root["transport"])

	r := &Rules{fields: make(map[string]fieldRule)}
	r.request(&d, root["request"], formats)
	r.units(&d, root["units"])
	r.usageRules(&d, root["usage"])
	zero := d.object(root["zero_charge"], "kind rules")
	d.require(zero["kind"] == "status-and-field/1")
	for _, item := range ruleValue[[]any](&d, zero["rules"]) {
		row := d.object(item, "body_path equals status")
		status := ruleValue[int64](&d, row["status"])
		d.require(status >= 400 && status < 500)
		r.zero = append(r.zero, zeroRule{status, d.path(row["body_path"]), ruleValue[string](&d, row["equals"])})
	}
	if d.invalid {
		return nil, ErrUnsupported
	}
	return r, nil
}

// All schema and executability failures have the same protocol verdict.
// Type mismatches leave zero values and invalidate the whole pack.
type ruleDecoder struct{ invalid bool }

func (d *ruleDecoder) require(ok bool) {
	if !ok {
		d.invalid = true
	}
}

func ruleValue[T any](d *ruleDecoder, raw any) T {
	v, ok := raw.(T)
	d.require(ok)
	return v
}

func (d *ruleDecoder) object(raw any, required string, optional ...string) map[string]any {
	obj := ruleValue[map[string]any](d, raw)
	keys := strings.Fields(required)
	for _, k := range keys {
		_, ok := obj[k]
		d.require(ok)
	}
	for _, k := range optional {
		if _, ok := obj[k]; ok {
			keys = append(keys, k)
		}
	}
	d.require(len(obj) == len(keys))
	return obj
}

func (d *ruleDecoder) text(raw any) string {
	s := ruleValue[string](d, raw)
	d.require(s != "")
	return s
}

func (d *ruleDecoder) path(raw any) string {
	path := d.text(raw)
	for part := range strings.SplitSeq(path, ".") {
		d.require(part != "")
	}
	return path
}

func (d *ruleDecoder) strings(raw any) []string {
	items := ruleValue[[]any](d, raw)
	values := make([]string, len(items))
	for i, item := range items {
		values[i] = ruleValue[string](d, item)
	}
	return values
}

func (d *ruleDecoder) metadata(root map[string]any) []string {
	d.text(root["name"])
	d.text(root["version"])
	d.require(root["modality"] == "image")
	models := ruleValue[[]any](d, root["models"])
	d.require(len(models) > 0)
	for _, item := range models {
		d.text(d.object(item, "id")["id"])
	}
	credential := d.object(root["credential"], "kind credential_ref")
	d.require(credential["kind"] == "api-key")
	d.text(credential["credential_ref"])
	service := d.object(root["service"], "vendor hosts download_hosts")
	d.text(service["vendor"])
	for _, key := range []string{"hosts", "download_hosts"} {
		hosts := d.strings(service[key])
		d.require(len(hosts) > 0)
		for _, host := range hosts {
			d.require(rbjson.ValidHostname(host))
		}
	}
	limits := d.object(root["limits"], "concurrency max_mp_tier max_output_bytes max_references media_types output_formats result_lifetime_seconds")
	for _, key := range []string{"concurrency", "max_mp_tier", "max_output_bytes", "result_lifetime_seconds"} {
		d.require(ruleValue[int64](d, limits[key]) > 0)
	}
	d.require(ruleValue[int64](d, limits["max_references"]) >= 0)
	formats := d.strings(limits["output_formats"])
	media := ruleValue[map[string]any](d, limits["media_types"])
	for _, kind := range media {
		d.text(kind)
	}
	for _, format := range formats {
		d.text(media[format])
	}
	return formats
}

func (d *ruleDecoder) operation(raw any) {
	op := d.object(raw, "kind failed_billing job_id_encoding job_id_path pending polling_url_path ready result_urls_path status_path")
	d.require(op["kind"] == "submit-poll-fetch/1" && op["job_id_encoding"] == "rfc3986-query-value/1" && op["failed_billing"] == "unknown")
	for _, k := range []string{"job_id_path", "polling_url_path", "result_urls_path", "status_path"} {
		d.path(op[k])
	}
	ready := ruleValue[string](d, op["ready"])
	d.require(!slices.Contains(d.strings(op["pending"]), ready))
}

func (d *ruleDecoder) transport(raw any) {
	transport := d.object(raw, "submit poll fetch")
	for _, op := range []string{"submit", "poll", "fetch"} {
		keys := "method client_retries redirects auth_header"
		if op != "fetch" {
			keys += " path"
		}
		if op == "poll" {
			keys += " query_name"
		}
		t := d.object(transport[op], keys)
		method := "GET"
		if op == "submit" {
			method = "POST"
		}
		d.require(t["method"] == method && t["client_retries"] == int64(0) && t["redirects"] == "refuse")
		if op == "fetch" {
			d.require(t["auth_header"] == nil)
		} else {
			d.text(t["auth_header"])
			d.require(strings.HasPrefix(d.text(t["path"]), "/"))
		}
		if op == "poll" {
			d.text(t["query_name"])
		}
	}
}

func (r *Rules) request(d *ruleDecoder, raw any, formats []string) {
	req := d.object(raw, "fields format_field kind reference_fields")
	d.require(req["kind"] == "json-object/1")
	for name, raw := range ruleValue[map[string]any](d, req["fields"]) {
		d.require(name != "sync")
		r.fields[name] = d.field(raw)
	}
	r.format = d.text(req["format_field"])
	format := r.fields[r.format]
	d.require(format.required && format.kind == "enum")
	for _, v := range format.values {
		d.require(slices.Contains(formats, v))
	}
	listed := make(map[string]bool)
	for _, name := range d.strings(req["reference_fields"]) {
		d.require(!listed[name] && r.fields[name].kind == "references")
		listed[name] = true
	}
	for name, field := range r.fields {
		if field.kind == "references" {
			d.require(listed[name])
		}
	}
}

func (d *ruleDecoder) field(raw any) fieldRule {
	obj := d.object(raw, "params type required")
	f := fieldRule{kind: d.text(obj["type"]), required: ruleValue[bool](d, obj["required"])}
	switch f.kind {
	case "string":
		p := d.object(obj["params"], "min_length max_length")
		f.min, f.max = ruleValue[int64](d, p["min_length"]), ruleValue[int64](d, p["max_length"])
		d.require(0 <= f.min && f.min <= f.max)
	case "integer":
		p := d.object(obj["params"], "minimum maximum", "multiple_of")
		f.min, f.max = ruleValue[int64](d, p["minimum"]), ruleValue[int64](d, p["maximum"])
		f.multiple = 1
		if m, ok := p["multiple_of"]; ok {
			f.multiple = ruleValue[int64](d, m)
		}
		d.require(f.multiple > 0)
		if f.multiple > 0 {
			// All operands are wire integers, so the rounding fits int64.
			first := f.min - f.min%f.multiple
			if first < f.min {
				first += f.multiple
			}
			d.require(first <= f.max)
		}
	case "enum":
		p := d.object(obj["params"], "values")
		f.values = d.strings(p["values"])
		d.require(len(f.values) > 0)
		seen := make(map[string]bool)
		for _, v := range f.values {
			d.require(!seen[v])
			seen[v] = true
		}
	case "references":
		p := d.object(obj["params"], "max_items max_item_bytes media_types")
		f.maxItems, f.maxBytes = ruleValue[int64](d, p["max_items"]), ruleValue[int64](d, p["max_item_bytes"])
		d.require(f.maxItems >= 0 && f.maxBytes >= 1)
		f.magic = make(map[string][]byte)
		for media, raw := range ruleValue[map[string]any](d, p["media_types"]) {
			magic, err := hex.DecodeString(d.text(raw))
			d.require(media != "" && err == nil && len(magic) >= 1 && len(magic) <= 16)
			f.magic[media] = magic
		}
	default:
		d.invalid = true
	}
	return f
}

func (r *Rules) units(d *ruleDecoder, raw any) {
	units := d.object(raw, "derivation enforced max_per_request")
	d.text(units["enforced"])
	deriv := d.object(units["derivation"], "kind count_field width_field height_field tier_pixels")
	d.require(deriv["kind"] == "per-image-tier/1" && deriv["tier_pixels"] == int64(tierPixels))
	r.count, r.width, r.height = d.text(deriv["count_field"]), d.text(deriv["width_field"]), d.text(deriv["height_field"])
	for _, name := range []string{r.count, r.width, r.height} {
		f := r.fields[name]
		d.require(f.kind == "integer" && f.required && f.min >= 1)
	}
	count := r.fields[r.count].max
	d.require(count <= ruleValue[int64](d, units["max_per_request"]))
	_, _, ok := derive(count, r.fields[r.width].max, r.fields[r.height].max)
	d.require(ok)
}

func (r *Rules) usageRules(d *ruleDecoder, raw any) {
	usage := d.object(raw, "kind credits_per_unit fields output_mp_pixels output_mp_decimals")
	d.require(usage["kind"] == "fields-at-phase/1")
	r.creditsPerUnit = ruleValue[int64](d, usage["credits_per_unit"])
	r.mpPixels = ruleValue[int64](d, usage["output_mp_pixels"])
	r.mpDecimals = ruleValue[int64](d, usage["output_mp_decimals"])
	d.require(r.creditsPerUnit > 0 && r.mpPixels > 0 && r.mpDecimals >= 0)
	paths := make(map[string]bool)
	for _, item := range ruleValue[[]any](d, usage["fields"]) {
		f := d.object(item, "path role unit authoritative_phase")
		field := usageField{d.path(f["path"]), d.text(f["role"]), d.text(f["unit"])}
		d.require(f["authoritative_phase"] == "ready" && !paths[field.path])
		paths[field.path] = true
		switch field.role {
		case "cost":
			d.require(r.costPath == "")
			r.costPath = field.path
		case "output-megapixels":
			d.require(r.mpPath == "")
			r.mpPath = field.path
		default:
			d.invalid = true
		}
		r.usage = append(r.usage, field)
	}
	d.require(r.costPath != "" && r.mpPath != "")
}

// Body is the checked input to bounds checks and settlement.
type Body struct {
	Images, Width, Height     int64
	Tier, Derived, References int64
	Format                    string
}

// CheckBody checks a request object as parsed by rbjson.Parse.
func (r *Rules) CheckBody(body map[string]any) (Body, error) {
	for k := range body {
		if _, allowed := r.fields[k]; !allowed {
			return Body{}, ErrBodyField
		}
	}
	var b Body
	for k, f := range r.fields {
		v, present := body[k]
		if !present && !f.required {
			continue
		}
		if !f.accepts(v) {
			return Body{}, ErrBodyInvalid
		}
		if f.kind == "references" {
			b.References += int64(len(v.([]any)))
		}
	}
	b.Images, b.Width, b.Height = body[r.count].(int64), body[r.width].(int64), body[r.height].(int64)
	b.Format = body[r.format].(string)
	var ok bool
	b.Tier, b.Derived, ok = derive(b.Images, b.Width, b.Height)
	if !ok {
		return Body{}, ErrUsageUnreadable
	}
	return b, nil
}

func (f fieldRule) accepts(raw any) bool {
	switch f.kind {
	case "string":
		s, ok := raw.(string)
		n := int64(utf8.RuneCountInString(s))
		return ok && n >= f.min && n <= f.max
	case "integer":
		n, ok := raw.(int64)
		return ok && n >= f.min && n <= f.max && n%f.multiple == 0
	case "enum":
		s, ok := raw.(string)
		return ok && slices.Contains(f.values, s)
	case "references":
		items, ok := raw.([]any)
		if !ok || int64(len(items)) > f.maxItems {
			return false
		}
		for _, item := range items {
			if !f.validReference(item) {
				return false
			}
		}
		return true
	}
	return false
}

func (f fieldRule) validReference(raw any) bool {
	ref, ok := raw.(map[string]any)
	if !ok || len(ref) != 3 {
		return false
	}
	media, okMedia := ref["media_type"].(string)
	data, okData := ref["data_b64"].(string)
	digest, okDigest := ref["sha256"].(string)
	magic, listed := f.magic[media]
	if !okMedia || !okData || !okDigest || !listed {
		return false
	}
	if int64(len(data)) > (f.maxBytes+2)/3*4 || strings.ContainsAny(data, "\r\n") {
		return false
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(data)
	return err == nil && int64(len(decoded)) <= f.maxBytes && bytes.HasPrefix(decoded, magic) && rbjson.ByteDigest(decoded) == digest
}

func derive(count, width, height int64) (tier, units int64, ok bool) {
	if count <= 0 || width <= 0 || height <= 0 || width > maxUnits/height {
		return 0, 0, false
	}
	tier = 1 + (width*height-1)/tierPixels
	if count > maxUnits/tier {
		return 0, 0, false
	}
	return tier, count * tier, true
}

// QueryValue encodes the UTF-8 bytes of a job id per rfc3986-query-value/1.
func QueryValue(id string) string {
	const digits = "0123456789ABCDEF"
	var value strings.Builder
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '-', c == '.', c == '_', c == '~':
			value.WriteByte(c)
		default:
			value.WriteByte('%')
			value.WriteByte(digits[c>>4])
			value.WriteByte(digits[c&15])
		}
	}
	return value.String()
}

// Provider objects are already parsed as strict JSON; RawMessage preserves
// the spelling and type of each reading, including nested fields.
func atPath(body map[string]json.RawMessage, path string) (json.RawMessage, bool) {
	for {
		key, rest, nested := strings.Cut(path, ".")
		raw, ok := body[key]
		if !ok || !nested {
			return raw, ok
		}
		body = nil
		if json.Unmarshal(raw, &body) != nil {
			return nil, false
		}
		path = rest
	}
}

// ZeroCharge reports whether a qualified submit refusal releases the units.
func (r *Rules) ZeroCharge(qualified bool, status int, body map[string]json.RawMessage) bool {
	if !qualified || status < 400 || status >= 500 {
		return false
	}
	for _, rule := range r.zero {
		if int64(status) != rule.status {
			continue
		}
		raw, ok := atPath(body, rule.path)
		var s string
		if ok && len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &s) == nil && s == rule.equals {
			return true
		}
	}
	return false
}

// Reading retains the evidence text (up to 64 characters) and its validity.
type Reading struct {
	Path  string `json:"path"`
	Unit  string `json:"unit"`
	Value string `json:"value"`
	Phase string `json:"phase"`
	Valid bool   `json:"valid"`
}

func validReading(s string) bool {
	return len(s) <= 64 && rbjson.ValidDecimal(s) && !(len(s) > 1 && s[0] == '0' && s[1] != '.')
}

// Evidence is the contribution of one answer to the attempt's readings and
// the envelope's evidence meter. Exhausted sets the attempt's evidence latch.
type Evidence struct {
	Readings  []Reading
	BytesUsed int64
	Exhausted bool
}

// Readings extracts evidence from a strict provider object in pack order.
// An absent field contributes no reading. Pending answers contribute none.
func (r *Rules) Readings(phase string, body map[string]json.RawMessage, remainingBytes int64) Evidence {
	var evidence Evidence
	if phase != "submit" && phase != "ready" {
		return evidence
	}
	for _, f := range r.usage {
		raw, ok := atPath(body, f.path)
		if !ok {
			continue
		}
		end := 0
		for n := 0; end < len(raw) && n < 64; n++ {
			_, size := utf8.DecodeRune(raw[end:])
			end += size
		}
		value := string(raw[:end])
		reading := Reading{Path: f.path, Unit: f.unit, Phase: phase, Value: value, Valid: end == len(raw) && validReading(value)}
		if int64(end) > remainingBytes {
			reading.Value, reading.Valid = "[evidence-budget]", false
			evidence.Exhausted = true
		} else {
			remainingBytes -= int64(end)
			evidence.BytesUsed += int64(end)
		}
		evidence.Readings = append(evidence.Readings, reading)
	}
	return evidence
}

// Settlement is the accounting change at ready. Reserved is the amount
// still held after the decision. A nonempty code stops the envelope.
type Settlement struct {
	Settled, Reserved, Overrun int64
	Code                       string
}

// Settle applies ready evidence to the checked request. The caller supplies
// the envelope's settled count and the attempt's latched evidence-budget bit.
func (r *Rules) Settle(b Body, readings []Reading, previouslySettled int64, evidenceLatched bool) Settlement {
	unreadable := Settlement{Reserved: b.Derived, Code: ErrUsageUnreadable.Error()}
	_, derived, ok := derive(b.Images, b.Width, b.Height)
	if evidenceLatched || !ok || derived != b.Derived {
		return unreadable
	}
	result := Settlement{Settled: b.Derived}
	for _, reading := range readings {
		if reading.Phase != "ready" {
			continue
		}
		if !reading.Valid || !validReading(reading.Value) {
			return unreadable
		}
		value, _ := new(big.Rat).SetString(reading.Value)
		switch reading.Path {
		case r.costPath:
			implied := value.Quo(value, big.NewRat(r.creditsPerUnit, 1))
			if implied.Cmp(big.NewRat(b.Derived, 1)) != 0 {
				result.Code = "USAGE_DISAGREEMENT"
				ceil := new(big.Int).Quo(implied.Num(), implied.Denom())
				if !implied.IsInt() {
					ceil.Add(ceil, big.NewInt(1))
				}
				if !ceil.IsInt64() || ceil.Int64() > maxUnits {
					return unreadable
				}
				result.Settled = max(b.Derived, ceil.Int64())
			}
		case r.mpPath:
			if !r.matchesMP(b, value) {
				result.Code = "USAGE_DISAGREEMENT"
			}
		default:
			return unreadable
		}
	}
	if previouslySettled < 0 || result.Settled > maxUnits-previouslySettled {
		return unreadable
	}
	result.Overrun = result.Settled - b.Derived
	return result
}

func (r *Rules) matchesMP(b Body, reported *big.Rat) bool {
	pixels := new(big.Int).Mul(big.NewInt(b.Width), big.NewInt(b.Height))
	pixels.Mul(pixels, big.NewInt(b.Images))
	mp := new(big.Rat).SetFrac(pixels, big.NewInt(r.mpPixels))
	// The two denominators are at most 2^53-1 and 10^9. Distinct
	// fractions differ by more than 10^-25, so at 25 or more places
	// only exact equality can match a reading with at most 9 places.
	if r.mpDecimals >= 25 {
		return mp.Cmp(reported) == 0
	}
	rounded, _ := new(big.Rat).SetString(mp.FloatString(int(r.mpDecimals)))
	return rounded.Cmp(reported) == 0
}
