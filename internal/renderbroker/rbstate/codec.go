package rbstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"

	"ataniq/internal/renderbroker/rbjson"
)

// The durable domains are canonical JSON (formats.md section 2.2). A Go
// value is encoded by encoding/json and then canonicalized, so member order
// and string escaping follow section 2.2, not encoding/json. A document is
// decoded strictly: no unknown member, every collection present, and the
// decoded value must encode back to exactly the canonical bytes it came from.
// That last rule is what makes the schema closed: a missing member, a member
// spelt in another case, a null where a value is required or a value of
// another type all fail to read back.

// canonical returns the canonical bytes of any value encoding/json accepts,
// including a json.RawMessage holding a scalar.
func canonical(v any) ([]byte, error) {
	wire, err := json.Marshal(map[string]any{"v": v})
	if err != nil {
		return nil, err
	}
	c, err := rbjson.Canonicalize(wire)
	if err != nil {
		return nil, err
	}
	return c[len(`{"v":`) : len(c)-1], nil
}

// encode returns the canonical bytes of a complete value that passes its
// own rule.
func encode(v any) ([]byte, error) {
	if err := complete(reflect.ValueOf(v), ""); err != nil {
		return nil, err
	}
	if c, ok := v.(checker); ok {
		if err := c.check(); err != nil {
			return nil, err
		}
	}
	return canonical(v)
}

// checker is a semantic rule a decoded value must also pass.
type checker interface{ check() error }

// decodeStrict decodes raw into the pointer v and requires that v is
// complete, passes its own rule and encodes back to the canonical bytes of
// raw.
func decodeStrict(raw []byte, v any) error {
	want, err := canonical(json.RawMessage(raw))
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("trailing data")
	}
	if err := complete(reflect.ValueOf(v), ""); err != nil {
		return err
	}
	got, err := canonical(v)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return errors.New("does not read back to the same bytes")
	}
	if c, ok := v.(checker); ok {
		return c.check()
	}
	return nil
}

// parseCanonical decodes a whole domain and also requires the bytes to be
// canonical already, so a domain read back serializes to exactly the bytes
// it came from.
func parseCanonical(wire []byte, v any) error {
	c, err := rbjson.Canonicalize(wire)
	if err != nil {
		return err
	}
	if !bytes.Equal(c, wire) {
		return errors.New("not canonical")
	}
	return decodeStrict(wire, v)
}

// validator lets a value judge its own completeness (Checked does).
type validator interface{ validate(path string) error }

// complete requires every map and slice under v to be present: a durable
// collection is written as {} or [], never as null. Nullable members are
// pointers and are skipped when nil.
func complete(v reflect.Value, path string) error {
	if !v.IsValid() {
		return nil
	}
	if v.CanInterface() {
		if c, ok := v.Interface().(validator); ok {
			if v.Kind() != reflect.Pointer || !v.IsNil() {
				return c.validate(path)
			}
		}
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return complete(v.Elem(), path)
	case reflect.Struct:
		t := v.Type()
		for i := range t.NumField() {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			if err := complete(v.Field(i), join(path, name)); err != nil {
				return err
			}
		}
	case reflect.Map:
		if v.IsNil() {
			return fmt.Errorf("%s: null where an object is required", where(path))
		}
		iter := v.MapRange()
		for iter.Next() {
			if err := complete(iter.Value(), join(path, fmt.Sprint(iter.Key().Interface()))); err != nil {
				return err
			}
		}
	case reflect.Slice:
		if v.IsNil() {
			return fmt.Errorf("%s: null where an array is required", where(path))
		}
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return nil // a json.RawMessage
		}
		for i := range v.Len() {
			if err := complete(v.Index(i), fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func where(path string) string {
	if path == "" {
		return "value"
	}
	return path
}

// Checked holds a durable value that injected damage can reach with any
// JSON value (formats.md section 14: set_attempt, set_output, set_index,
// set_job_id). A value that reads back as T is held typed. Any other value is
// kept as its canonical bytes, so the domain still serializes byte for byte,
// and Err says why it is refused: damage is refused, never repaired.
type Checked[T any] struct {
	Value T
	Raw   json.RawMessage
	Err   error
}

// Valid wraps a typed value.
func Valid[T any](v T) Checked[T] { return Checked[T]{Value: v} }

// OK tells whether the value is typed.
func (c Checked[T]) OK() bool { return c.Err == nil }

func (c Checked[T]) MarshalJSON() ([]byte, error) {
	if c.Err != nil {
		return c.Raw, nil
	}
	return json.Marshal(c.Value)
}

func (c *Checked[T]) UnmarshalJSON(raw []byte) error {
	var v T
	if err := decodeStrict(raw, &v); err != nil {
		*c = Checked[T]{Raw: bytes.Clone(raw), Err: err}
		return nil
	}
	*c = Checked[T]{Value: v}
	return nil
}

func (c Checked[T]) validate(path string) error {
	if c.Err != nil {
		if len(c.Raw) == 0 {
			return fmt.Errorf("%s: refused value without its bytes", where(path))
		}
		return nil
	}
	if err := complete(reflect.ValueOf(c.Value), path); err != nil {
		return err
	}
	if v, ok := any(&c.Value).(checker); ok {
		if err := v.check(); err != nil {
			return fmt.Errorf("%s: %w", where(path), err)
		}
	}
	return nil
}
