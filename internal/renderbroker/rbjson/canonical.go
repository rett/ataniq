package rbjson

import (
	"maps"
	"slices"
	"strconv"
)

// Canonicalize returns the canonical UTF-8 encoding of the entire wire object.
func Canonicalize(wire []byte) ([]byte, error) {
	obj, err := Parse(wire)
	if err != nil {
		return nil, err
	}
	return canonical(obj), nil
}

// RecordBytes returns the signing preimage. Strict parsing covers the entire
// input, including the top-level signature member that is then removed.
func RecordBytes(wire []byte) ([]byte, error) {
	obj, err := Parse(wire)
	if err != nil {
		return nil, err
	}
	delete(obj, "signature")
	return canonical(obj), nil
}

// Only Parse produces these values. Store pending values and punctuation in
// reverse output order so container depth does not consume the Go call stack.
func canonical(obj map[string]any) []byte {
	var b []byte
	pending := []any{obj}
	for len(pending) > 0 {
		last := len(pending) - 1
		value := pending[last]
		pending = pending[:last]
		switch v := value.(type) {
		case map[string]any:
			b = append(b, '{')
			pending = append(pending, byte('}'))
			keys := slices.Sorted(maps.Keys(v))
			for i := len(keys) - 1; i >= 0; i-- {
				key := keys[i]
				pending = append(pending, v[key], byte(':'), key)
				if i > 0 {
					pending = append(pending, byte(','))
				}
			}
		case []any:
			b = append(b, '[')
			pending = append(pending, byte(']'))
			for i := len(v) - 1; i >= 0; i-- {
				pending = append(pending, v[i])
				if i > 0 {
					pending = append(pending, byte(','))
				}
			}
		case byte:
			b = append(b, v)
		case string:
			b = appendString(b, v)
		case int64:
			b = strconv.AppendInt(b, v, 10)
		case bool:
			b = strconv.AppendBool(b, v)
		case nil:
			b = append(b, "null"...)
		}
	}
	return b
}

func appendString(b []byte, s string) []byte {
	b = append(b, '"')
	const hex = "0123456789abcdef"
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"', '\\':
			b = append(b, '\\', c)
		case '\b':
			b = append(b, '\\', 'b')
		case '\t':
			b = append(b, '\\', 't')
		case '\n':
			b = append(b, '\\', 'n')
		case '\f':
			b = append(b, '\\', 'f')
		case '\r':
			b = append(b, '\\', 'r')
		default:
			if c < ' ' {
				b = append(b, '\\', 'u', '0', '0', hex[c>>4], hex[c&15])
			} else {
				b = append(b, c)
			}
		}
	}
	return append(b, '"')
}
