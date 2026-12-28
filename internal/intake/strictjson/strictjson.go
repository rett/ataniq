// Package strictjson reads a small JSON file whose form is fixed, and refuses
// what Go's decoder lets through.
//
// Go's decoder takes the last of two equal keys, matches a key to a field
// without regard to letter case, leaves a missing field at its zero value,
// takes null for any value, and replaces bytes that are not UTF-8. Two readers
// of one such file can therefore see two different contents. [Shape.Check]
// refuses all of these, so a file that passes says one thing only. The package
// checks the form; what the values mean is the caller's to judge.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Shape is the form of one kind of file.
type Shape struct {
	// Keys holds the keys of each object, by the place of the object: "" for
	// the file itself, "a" for the object at the key a, "a[]" for an object in
	// the list at a, "a.b" below that. A key is matched byte for byte. It is
	// required, unless it is written with a "?" at its end here.
	Keys map[string][]string
	// MaxDepth is the deepest nesting of objects and lists, the file itself
	// counted.
	MaxDepth int
}

// Decode checks data with [Shape.Check] and decodes it into v. A field that v
// does not have is refused here too, as a second guard.
func (s Shape) Decode(data []byte, v any) error {
	if err := s.Check(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// Check reads data as one JSON object of the form s. It refuses bytes that are
// not UTF-8, a key that is not of the form, a key given twice, a required key
// that is missing, a null, an object where the form has none, nesting deeper
// than MaxDepth, and anything after the object but white space. It leaves the
// types of the values to the decoder. An error names keys of the file, quoted.
func (s Shape) Check(data []byte) error {
	if !utf8.Valid(data) {
		return errors.New("the file is not UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok != json.Delim('{') {
		return errors.New("the file is not a JSON object")
	}
	if err := s.object(dec, "", 1); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("data after the JSON value")
	}
	return nil
}

// object reads the rest of an object whose '{' was read, at place.
func (s Shape) object(dec *json.Decoder, place string, depth int) error {
	listed, ok := s.Keys[place]
	if !ok {
		return fmt.Errorf("an object where the format has none (%s)", placeName(place))
	}
	required := make(map[string]bool, len(listed))
	for _, k := range listed {
		name, optional := strings.CutSuffix(k, "?")
		required[name] = !optional
	}
	seen := make(map[string]bool, len(listed))
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		k, _ := tok.(string)
		if _, known := required[k]; !known {
			return fmt.Errorf("unknown key %q in %s", k, placeName(place))
		}
		if seen[k] {
			return fmt.Errorf("key %q twice in %s", k, placeName(place))
		}
		seen[k] = true
		child := k
		if place != "" {
			child = place + "." + k
		}
		if err := s.value(dec, child, depth); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil { // the closing '}'
		return err
	}
	for _, k := range listed {
		if required[k] && !seen[k] {
			return fmt.Errorf("key %q missing in %s", k, placeName(place))
		}
	}
	return nil
}

// value reads one value at place.
func (s Shape) value(dec *json.Decoder, place string, depth int) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case nil:
		return fmt.Errorf("null at %s", place)
	case json.Delim('{'), json.Delim('['):
		if depth+1 > s.MaxDepth {
			return fmt.Errorf("nested too deep at %s", place)
		}
	}
	switch tok {
	case json.Delim('{'):
		return s.object(dec, place, depth+1)
	case json.Delim('['):
		for dec.More() {
			if err := s.value(dec, place+"[]", depth+1); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil { // the closing ']'
			return err
		}
	}
	return nil
}

func placeName(place string) string {
	if place == "" {
		return "the file"
	}
	return place
}
