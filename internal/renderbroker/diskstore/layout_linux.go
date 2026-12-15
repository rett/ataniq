package diskstore

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"ataniq/internal/renderbroker/rbjson"
)

// format names the layout in every root.
const format = "ataniq-render-diskstore/1"

// The two domains, as a root names them.
const (
	kindStore   = "store"
	kindWitness = "witness"
)

// layout is a domain split into the files of a save: the root, and the
// envelope and output files by name.
type layout struct {
	root      []byte
	envelopes map[string][]byte
	outputs   map[string][]byte
}

// ref names a file by the sha256 of its bytes and gives its size.
type ref struct {
	name string // the lowercase hex of the sha256
	size int64
}

func refOf(data []byte) ref {
	return ref{name: strings.TrimPrefix(rbjson.ByteDigest(data), "sha256:"), size: int64(len(data))}
}

func (r ref) value() map[string]any {
	return map[string]any{"sha256": "sha256:" + r.name, "size": r.size}
}

// parseRef reads a {"sha256", "size"} member; a name that is not 64
// lowercase hex digits is damage, so no root can name another path.
func parseRef(v any) (ref, error) {
	o, ok := v.(map[string]any)
	if !ok || len(o) != 2 {
		return ref{}, errors.New("not a file reference")
	}
	digest, _ := o["sha256"].(string)
	size, ok := o["size"].(int64)
	name, found := strings.CutPrefix(digest, "sha256:")
	if !ok || !found || !validName(name) || size < 0 {
		return ref{}, errors.New("not a file reference")
	}
	return ref{name, size}, nil
}

func validName(name string) bool {
	if len(name) != 64 {
		return false
	}
	for i := range len(name) {
		if c := name[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// canonical serializes a value read by rbjson.Parse in canonical form.
func canonical(o map[string]any) ([]byte, error) {
	wire, err := json.Marshal(o)
	if err != nil {
		return nil, err
	}
	return rbjson.Canonicalize(wire)
}

// splitDomain checks that wire is a domain in canonical form and splits it
// into files. Output bodies are kept outside the store's entries only where
// the body is a base64 string that decodes and encodes back to itself; any
// other value, which only damage leaves there, stays in the entry. Nothing in
// it touches the disk, so its errors leave the store as it was.
func splitDomain(kind string, wire []byte, limits limits) (*layout, error) {
	doc, err := rbjson.Parse(wire)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if again := canonicalOrNil(doc); string(again) != string(wire) {
		return nil, fmt.Errorf("%w: not in canonical form", ErrMalformed)
	}
	envelopes, ok := doc["envelopes"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: no envelopes object", ErrMalformed)
	}
	l := &layout{envelopes: map[string][]byte{}, outputs: map[string][]byte{}}
	refs := map[string]any{}
	for _, id := range slices.Sorted(maps.Keys(envelopes)) {
		entry, ok := envelopes[id].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: envelopes.%s is not an object", ErrMalformed, id)
		}
		outputs := map[string]any{}
		if kind == kindStore {
			if outputs, err = l.takeOutputs(id, entry, limits); err != nil {
				return nil, err
			}
		}
		file, err := canonical(map[string]any{"entry": entry, "outputs": outputs})
		if err != nil {
			return nil, err
		}
		if int64(len(file)) > limits.document {
			return nil, fmt.Errorf("%w: envelope %s holds %d bytes", ErrTooLarge, id, len(file))
		}
		r := refOf(file)
		l.envelopes[r.name] = file
		refs[id] = r.value()
	}
	delete(doc, "envelopes")
	root, err := canonical(map[string]any{"format": format, "domain": kind, "doc": doc,
		"envelopes": refs, "sha256": rbjson.ByteDigest(wire)})
	if err != nil {
		return nil, err
	}
	if int64(len(root)) > limits.document {
		return nil, fmt.Errorf("%w: the root holds %d bytes", ErrTooLarge, len(root))
	}
	l.root = root
	return l, nil
}

func canonicalOrNil(o map[string]any) []byte {
	wire, err := canonical(o)
	if err != nil {
		return nil
	}
	return wire
}

// takeOutputs moves the output bodies of one store entry into l.outputs,
// leaving "" in their place, and returns their references by attempt and
// slot. It changes entry.
func (l *layout) takeOutputs(id string, entry map[string]any, limits limits) (map[string]any, error) {
	refs := map[string]any{}
	attempts, _ := entry["attempts"].(map[string]any)
	for attemptID, a := range attempts {
		attempt, _ := a.(map[string]any)
		outputs, _ := attempt["outputs"].(map[string]any)
		slots := map[string]any{}
		for slot, o := range outputs {
			output, _ := o.(map[string]any)
			body, ok := output["body_b64"].(string)
			if !ok {
				continue
			}
			raw, err := base64.StdEncoding.Strict().DecodeString(body)
			if err != nil || base64.StdEncoding.EncodeToString(raw) != body {
				continue
			}
			if int64(len(raw)) > limits.output {
				return nil, fmt.Errorf("%w: envelope %s attempt %s output %s holds %d bytes", ErrTooLarge,
					id, attemptID, slot, len(raw))
			}
			r := refOf(raw)
			l.outputs[r.name] = raw
			slots[slot] = r.value()
			output["body_b64"] = ""
		}
		if len(slots) > 0 {
			refs[attemptID] = slots
		}
	}
	return refs, nil
}

// reader reads a file of a folder by reference, checking its size and
// sha256.
type reader func(r ref) ([]byte, error)

// joinDomain puts a domain back together from its root and the files it
// names, and checks it against the root's sha256.
func joinDomain(kind string, root []byte, envelope, output reader) ([]byte, error) {
	o, err := rbjson.Parse(root)
	if err != nil || string(canonicalOrNil(o)) != string(root) {
		return nil, fmt.Errorf("%w: the root is not a canonical object", ErrDamaged)
	}
	if len(o) != 5 || o["format"] != format || o["domain"] != kind {
		return nil, fmt.Errorf("%w: the root is not a %s root of %s", ErrDamaged, kind, format)
	}
	doc, ok := o["doc"].(map[string]any)
	refs, ok2 := o["envelopes"].(map[string]any)
	digest, ok3 := o["sha256"].(string)
	if !ok || !ok2 || !ok3 {
		return nil, fmt.Errorf("%w: the root's members", ErrDamaged)
	}
	if _, ok := doc["envelopes"]; ok {
		return nil, fmt.Errorf("%w: the root's doc holds envelopes", ErrDamaged)
	}
	envelopes := map[string]any{}
	for _, id := range slices.Sorted(maps.Keys(refs)) {
		r, err := parseRef(refs[id])
		if err != nil {
			return nil, fmt.Errorf("%w: envelope %s: %v", ErrDamaged, id, err)
		}
		file, err := envelope(r)
		if err != nil {
			return nil, fmt.Errorf("envelope %s: %w", id, err)
		}
		entry, err := joinEnvelope(file, output)
		if err != nil {
			return nil, fmt.Errorf("envelope %s: %w", id, err)
		}
		envelopes[id] = entry
	}
	doc["envelopes"] = envelopes
	wire, err := canonical(doc)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	if rbjson.ByteDigest(wire) != digest {
		return nil, fmt.Errorf("%w: the domain does not match the root's sha256", ErrDamaged)
	}
	return wire, nil
}

// joinEnvelope reads an envelope file and puts its output bodies back.
func joinEnvelope(file []byte, output reader) (map[string]any, error) {
	o, err := rbjson.Parse(file)
	if err != nil || string(canonicalOrNil(o)) != string(file) {
		return nil, fmt.Errorf("%w: not a canonical object", ErrDamaged)
	}
	entry, ok := o["entry"].(map[string]any)
	refs, ok2 := o["outputs"].(map[string]any)
	if len(o) != 2 || !ok || !ok2 {
		return nil, fmt.Errorf("%w: not an envelope file", ErrDamaged)
	}
	attempts, _ := entry["attempts"].(map[string]any)
	for _, attemptID := range slices.Sorted(maps.Keys(refs)) {
		slots, ok := refs[attemptID].(map[string]any)
		attempt, ok2 := attempts[attemptID].(map[string]any)
		outputs, ok3 := attempt["outputs"].(map[string]any)
		if !ok || !ok2 || !ok3 || len(slots) == 0 {
			return nil, fmt.Errorf("%w: attempt %s: outputs out of place", ErrDamaged, attemptID)
		}
		for _, slot := range slices.Sorted(maps.Keys(slots)) {
			r, err := parseRef(slots[slot])
			stored, ok := outputs[slot].(map[string]any)
			if err != nil || !ok || stored["body_b64"] != "" {
				return nil, fmt.Errorf("%w: attempt %s output %s out of place", ErrDamaged, attemptID, slot)
			}
			raw, err := output(r)
			if err != nil {
				return nil, fmt.Errorf("attempt %s output %s: %w", attemptID, slot, err)
			}
			stored["body_b64"] = base64.StdEncoding.EncodeToString(raw)
		}
	}
	return entry, nil
}
