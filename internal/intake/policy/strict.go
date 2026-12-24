package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

// maxDepth is the deepest nesting of arrays and objects a policy file may
// have. The format needs three (the file, the gates, one gate).
const maxDepth = 4

// keys are the keys of each object of the format, by the place of the
// object: "" for the file itself and "gates[]" for one gate. Every key is
// required and is matched byte for byte.
var keys = map[string][]string{
	"": {"version", "project", "role", "template_sha256", "fetch", "screen",
		"ordinary", "owner_first", "targets", "small", "gates"},
	"fetch":   {"max_source", "max_staged", "max_mirror", "timeout_seconds"},
	"screen":  {"max_commits", "max_blob_bytes", "login_names", "markers_hex"},
	"small":   {"max_commits", "max_paths", "max_patch_bytes", "max_file_bytes"},
	"gates[]": {"name", "command"},
}

// checkShape reads data as one JSON value and refuses what Go's decoder lets
// through: a key that is not the format's, also one that differs from it only
// in letter case (the decoder matches those to a field); a key given twice; a
// missing key; a null; an object where the format has none; nesting deeper
// than maxDepth; and anything after the value but white space. It leaves the
// types of the values to the decoder.
func checkShape(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("policy: %w", err)
	}
	if tok != json.Delim('{') {
		return errors.New("policy: the file is not a JSON object")
	}
	if err := scanObject(dec, "", 1); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("policy: data after the JSON value")
	}
	return nil
}

// scanObject reads the rest of an object whose '{' was read, at place.
func scanObject(dec *json.Decoder, place string, depth int) error {
	want, ok := keys[place]
	if !ok {
		return fmt.Errorf("policy: an object where the format has none (%s)", placeName(place))
	}
	seen := make(map[string]bool, len(want))
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("policy: %w", err)
		}
		k, _ := tok.(string)
		switch {
		case !slices.Contains(want, k):
			return fmt.Errorf("policy: unknown key %q in %s", k, placeName(place))
		case seen[k]:
			return fmt.Errorf("policy: key %q twice in %s", k, placeName(place))
		}
		seen[k] = true
		child := k
		if place != "" {
			child = place + "." + k
		}
		if err := scanValue(dec, child, depth); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil { // the closing '}'
		return fmt.Errorf("policy: %w", err)
	}
	for _, k := range want {
		if !seen[k] {
			return fmt.Errorf("policy: key %q missing in %s", k, placeName(place))
		}
	}
	return nil
}

// scanValue reads one value at place.
func scanValue(dec *json.Decoder, place string, depth int) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("policy: %w", err)
	}
	switch tok {
	case nil:
		return fmt.Errorf("policy: null at %s", place)
	case json.Delim('{'), json.Delim('['):
		if depth+1 > maxDepth {
			return fmt.Errorf("policy: nested too deep at %s", place)
		}
	}
	switch tok {
	case json.Delim('{'):
		return scanObject(dec, place, depth+1)
	case json.Delim('['):
		for dec.More() {
			if err := scanValue(dec, place+"[]", depth+1); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil { // the closing ']'
			return fmt.Errorf("policy: %w", err)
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

// decodeStrict decodes data, which checkShape accepted, into v. Unknown
// fields are refused here too, as a second guard.
func decodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("policy: %w", err)
	}
	return nil
}
