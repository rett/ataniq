package activation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/wire"
)

type wireWitness struct {
	Slot            Slot   `json:"slot"`
	SlotEpoch       string `json:"slot_epoch"`
	PublicKeySHA256 string `json:"public_key_sha256"`
}

type wireRecord struct {
	Format          string      `json:"format"`
	Schema          int         `json:"schema"`
	ActivationEpoch string      `json:"activation_epoch"`
	Instance        Instance    `json:"instance"`
	Home            Home        `json:"home"`
	Witness         wireWitness `json:"witness"`
	Scope           []Scope     `json:"scope"`
	Phase           int         `json:"phase"`
	Builds          Builds      `json:"builds"`
	ProfileDigests  []string    `json:"profile_digests"`
	ReportDigest    string      `json:"report_digest,omitempty"` // a dev waiver without s6-qualification has none
	Providers       []Provider  `json:"providers"`
	SignedAt        string      `json:"signed_at"`
	// Waiver is embedded, so its members are members of the record: none in a
	// release build.
	Waiver
}

// nonNil returns a list that encodes as [] and never as null.
func nonNil[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

// buildsKeys are the members of every record's builds.
var buildsKeys = []string{"release", "ataniqd", "ataniq-holder", "ataniq-launcher", "ataniq-probe", "ataniq-hook", "ataniq-home"}

// buildsMembers returns the member names builds must have exactly: buildsKeys,
// and the render pair too when the profile allows it (renderBuilds) and the
// object names either member, so that a pair with one member is refused as the
// other's absence and a release record that names one as an unknown member.
func buildsMembers(v any) []string {
	keys := slices.Clone(buildsKeys)
	if !renderBuilds {
		return keys
	}
	if m, ok := v.(map[string]any); ok {
		_, r := m[string(ExeRender)]
		_, w := m[string(ExeRenderWitness)]
		if r || w {
			keys = append(keys, string(ExeRender), string(ExeRenderWitness))
		}
	}
	return keys
}

// baseKeys are the members of every record. The profile adds its own and may
// drop report_digest (see memberSet).
var baseKeys = []string{"format", "schema", "activation_epoch", "instance", "home", "witness", "scope", "phase",
	"builds", "profile_digests", "report_digest", "providers", "signed_at"}

// Encode validates r and returns the bytes of its file: the RFC 8785 bytes of
// the record and one LF. It is the only way to make the bytes that Decode
// accepts.
func Encode(r Record) ([]byte, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(wireRecord{
		Format:          r.Format,
		Schema:          r.Schema,
		ActivationEpoch: strconv.FormatUint(r.ActivationEpoch, 10),
		Instance:        r.Instance,
		Home:            r.Home,
		Witness: wireWitness{
			Slot:            r.Witness.Slot,
			SlotEpoch:       strconv.FormatUint(r.Witness.SlotEpoch, 10),
			PublicKeySHA256: r.Witness.PublicKeySHA256,
		},
		Scope:          r.Scope,
		Phase:          r.Phase,
		Builds:         r.Builds,
		ProfileDigests: nonNil(r.ProfileDigests),
		ReportDigest:   r.ReportDigest,
		Providers:      nonNil(r.Providers),
		SignedAt:       r.SignedAt,
		Waiver:         r.Waiver.encoded(),
	})
	if err != nil {
		return nil, invalid("record: not encodable")
	}
	canon, err := wire.CanonicalizeLimit(raw, MaxRecordBytes)
	if err != nil {
		return nil, invalid("record: not canonicalizable within %d bytes", MaxRecordBytes)
	}
	if len(canon)+1 > MaxRecordBytes {
		return nil, invalid("record: over %d bytes", MaxRecordBytes)
	}
	return append(canon, '\n'), nil
}

// Digest is the lower hex SHA-256 of Namespace, one NUL byte and the exact file
// bytes. It is the activation_digest of a launch binding. Compute it over the
// bytes that were verified, never over a re-read or a re-encoding.
func Digest(file []byte) string {
	h := sha256.New()
	h.Write([]byte(Namespace))
	h.Write([]byte{0})
	h.Write(file)
	return hex.EncodeToString(h.Sum(nil))
}

// Decode reads the bytes of a record file strictly. Every refusal is an *Error
// of reason invalid whose detail names the member and never a value. The file
// must be exactly what Encode makes: the RFC 8785 bytes and one final LF.
func Decode(file []byte) (Record, error) {
	if len(file) > MaxRecordBytes {
		return Record{}, invalid("file: over %d bytes", MaxRecordBytes)
	}
	if bytes.IndexByte(file, '\r') >= 0 {
		return Record{}, invalid("file: contains CR")
	}
	if n := bytes.Count(file, []byte{'\n'}); n != 1 || file[len(file)-1] != '\n' {
		return Record{}, invalid("file: expected one line ending in one LF and nothing after it")
	}
	body := file[:len(file)-1]
	canon, err := wire.CanonicalizeLimit(body, MaxRecordBytes)
	if err != nil {
		return Record{}, invalid("file: not valid JSON of the canonical subset%s", cause(err))
	}
	if !bytes.Equal(canon, body) {
		return Record{}, invalid("file: not in RFC 8785 canonical form")
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return Record{}, invalid("file: not valid JSON")
	}
	r, bad := build(v)
	if bad != nil {
		return Record{}, bad
	}
	if bad := r.validate(); bad != nil {
		return Record{}, bad
	}
	again, err := Encode(r)
	if err != nil || !bytes.Equal(again, file) {
		return Record{}, invalid("file: does not re-encode to its own bytes")
	}
	return r, nil
}

// cause names the kind of a refusal of the canonicalizer, in fixed phrases. A
// member name of the file is never copied into one: the file is not trusted,
// and its names are content.
func cause(err error) string {
	if errors.Is(err, assignment.ErrLimit) {
		return ": over the limit"
	}
	if strings.Contains(err.Error(), "duplicate member ") {
		return ": duplicate member"
	}
	if strings.Contains(err.Error(), "exact integer") {
		return ": a number that is not an exact integer"
	}
	return ""
}

// dec walks the parsed JSON, keeping the first refusal. A member name in a
// refusal is a path such as home.key_id; a value is never in one.
type dec struct{ err *Error }

type object struct {
	m    map[string]any
	path string
}

func (d *dec) fail(format string, args ...any) {
	if d.err == nil {
		d.err = invalid(format, args...)
	}
}

func (o object) name(key string) string {
	if o.path == "" {
		return key
	}
	return o.path + "." + key
}

// object returns v as an object with exactly the given members.
func (d *dec) object(v any, path string, keys ...string) object {
	m, ok := v.(map[string]any)
	if !ok {
		if path == "" {
			path = "file"
		}
		d.fail("%s: expected an object", path)
		return object{path: path}
	}
	// The members the schema names come first, so that a renamed member is
	// reported as the missing one. A member the schema does not name is never
	// quoted: only the object that holds it is.
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			d.fail("%s: missing member", object{path: path}.name(k))
		}
	}
	for k := range m {
		if !slices.Contains(keys, k) {
			where := path
			if where == "" {
				where = "record"
			}
			d.fail("%s: unknown member", where)
			break
		}
	}
	return object{m: m, path: path}
}

func (d *dec) str(o object, key string) string {
	s, ok := o.m[key].(string)
	if !ok {
		d.fail("%s: expected a string", o.name(key))
	}
	return s
}

// counter reads an unsigned decimal string: no sign, no leading zero, fits a
// uint64. Zero is read as zero and left to the caller's lower bound.
func (d *dec) counter(o object, key string) uint64 {
	s := d.str(o, key)
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || s != strconv.FormatUint(n, 10) {
		d.fail("%s: expected a canonical unsigned decimal string", o.name(key))
		return 0
	}
	return n
}

func (d *dec) integer(o object, key string) int {
	n, ok := o.m[key].(json.Number)
	if !ok {
		d.fail("%s: expected an integer", o.name(key))
		return 0
	}
	v, err := strconv.Atoi(n.String())
	if err != nil {
		d.fail("%s: expected an integer", o.name(key))
	}
	return v
}

func (d *dec) child(o object, key string, keys ...string) object {
	return d.object(o.m[key], o.name(key), keys...)
}

func (d *dec) list(o object, key string) []any {
	l, ok := o.m[key].([]any)
	if !ok {
		d.fail("%s: expected a list", o.name(key))
	}
	return l
}

func build(v any) (Record, *Error) {
	var d dec
	top := d.object(v, "", memberSet(v)...)
	if d.err != nil {
		return Record{}, d.err
	}
	var r Record
	r.Format = d.str(top, "format")
	r.Schema = d.integer(top, "schema")
	r.ActivationEpoch = d.counter(top, "activation_epoch")
	in := d.child(top, "instance", "authority", "incarnation")
	home := d.child(top, "home", "key_id", "ledger_id", "store", "incarnation")
	wit := d.child(top, "witness", "slot", "slot_epoch", "public_key_sha256")
	if d.err != nil {
		return Record{}, d.err
	}
	r.Instance = Instance{Authority: d.str(in, "authority"), Incarnation: d.str(in, "incarnation")}
	r.Home = Home{KeyID: d.str(home, "key_id"), LedgerID: d.str(home, "ledger_id"), Store: d.str(home, "store"), Incarnation: d.str(home, "incarnation")}
	slot := d.child(wit, "slot", "witness", "authority", "store")
	if d.err != nil {
		return Record{}, d.err
	}
	r.Witness = Witness{
		Slot:            Slot{Witness: d.str(slot, "witness"), Authority: d.str(slot, "authority"), Store: d.str(slot, "store")},
		SlotEpoch:       d.counter(wit, "slot_epoch"),
		PublicKeySHA256: d.str(wit, "public_key_sha256"),
	}
	for i, e := range d.list(top, "scope") {
		o := d.object(e, top.name("scope")+"["+strconv.Itoa(i)+"]", "home", "project")
		if d.err != nil {
			return Record{}, d.err
		}
		r.Scope = append(r.Scope, Scope{Home: d.str(o, "home"), Project: d.str(o, "project")})
	}
	r.Phase = d.integer(top, "phase")
	b := d.child(top, "builds", buildsMembers(top.m["builds"])...)
	if d.err != nil {
		return Record{}, d.err
	}
	r.Builds = Builds{
		Release: d.str(b, "release"), Ataniqd: d.str(b, "ataniqd"), Holder: d.str(b, "ataniq-holder"),
		Launcher: d.str(b, "ataniq-launcher"), Probe: d.str(b, "ataniq-probe"), Hook: d.str(b, "ataniq-hook"), Home: d.str(b, "ataniq-home"),
	}
	if _, ok := b.m[string(ExeRender)]; ok {
		r.Builds.Render, r.Builds.RenderWitness = d.str(b, string(ExeRender)), d.str(b, string(ExeRenderWitness))
	}
	for i, e := range d.list(top, "profile_digests") {
		s, ok := e.(string)
		if !ok {
			d.fail("profile_digests[%d]: expected a string", i)
		}
		r.ProfileDigests = append(r.ProfileDigests, s)
	}
	if _, ok := top.m["report_digest"]; ok {
		r.ReportDigest = d.str(top, "report_digest")
	}
	for i, e := range d.list(top, "providers") {
		o := d.object(e, top.name("providers")+"["+strconv.Itoa(i)+"]", "pack", "build")
		if d.err != nil {
			return Record{}, d.err
		}
		r.Providers = append(r.Providers, Provider{Pack: d.str(o, "pack"), Build: d.str(o, "build")})
	}
	r.SignedAt = d.str(top, "signed_at")
	r.Waiver = d.waiver(top)
	if d.err != nil {
		return Record{}, d.err
	}
	return r, nil
}
