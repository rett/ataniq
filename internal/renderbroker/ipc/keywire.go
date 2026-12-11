package ipc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

// Only control bytes, quotes and backslashes are escaped in canonical JSON.
// Both directions use the same spellings.
var keyEscapes = func() [128]string {
	var table [128]string
	for i := range 32 {
		table[i] = fmt.Sprintf(`\u%04x`, i)
	}
	table['\b'], table['\t'], table['\n'], table['\f'], table['\r'] = `\b`, `\t`, `\n`, `\f`, `\r`
	table['"'], table['\\'] = `\"`, `\\`
	return table
}()

var keyUnescapes = func() map[string]byte {
	table := make(map[string]byte)
	for c, escape := range keyEscapes {
		if escape != "" {
			table[escape] = byte(c)
		}
	}
	return table
}()

func encodeKeyRequest(r Request) ([]byte, error) {
	// Only the label is handed to the general JSON codec.
	label, err := canonical(map[string]any{"label": r.Label})
	if err != nil {
		return nil, err
	}
	defer clear(label)
	const prefix = `{"format":"` + Format + `","key":"`
	const middle = `","kind":"` + string(KindEnterKey) + `",`
	// Allocate once, so growth cannot leave an old backing array holding
	// a prefix of the key. Invalid UTF-8 follows encoding/json's U+FFFD rule.
	size := len(prefix) + len(middle) + len(label) - 1 + len(r.Key)
	for _, c := range r.Key {
		if c >= utf8.RuneSelf {
			// Allow up to three UTF-8 bytes per invalid input byte.
			size += len("�") - 1
		} else if escaped := keyEscapes[c]; escaped != "" {
			size += len(escaped) - 1
		}
	}
	body := make([]byte, 0, size)
	body = append(body, prefix...)
	for rest := []byte(r.Key); len(rest) > 0; {
		c := rest[0]
		r, n := utf8.DecodeRune(rest)
		if c < utf8.RuneSelf && keyEscapes[c] != "" {
			body = append(body, keyEscapes[c]...)
		} else {
			body = utf8.AppendRune(body, r)
		}
		rest = rest[n:]
	}
	body = append(body, middle...)
	return append(body, label[1:]...), nil
}

// splitKey rejects nested key members and removes the top-level key string
// before strict parsing or canonicalisation can copy it. The ordinary
// decoder checks the remaining frame, including its socket and closed schema.
func splitKey(body []byte) (metadata []byte, secret Secret, err error) {
	if !bytes.Contains(body, []byte(`"key"`)) && bytes.IndexByte(body, '\\') < 0 {
		return body, nil, nil
	}
	defer func() {
		if err != nil {
			clear(body)
		}
	}()
	if !json.Valid(body) || !utf8.Valid(body) {
		return nil, nil, ErrMalformed
	}
	start, end, depth := -1, 0, 0
	for i := 0; i < len(body); {
		switch body[i] {
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		case ' ', '\t', '\n', '\r':
			return nil, nil, ErrMalformed // whitespace outside a string is never canonical
		case '"':
			next := stringEnd(body, i)
			if next == len(body) || body[next] != ':' {
				i = next
				continue
			}
			name := body[i:next]
			// A member spelled with an escape cannot name a canonical key.
			// Even with all three letters escaped its token is at most 20 bytes.
			if len(name) <= 20 && bytes.IndexByte(name, '\\') >= 0 {
				var decoded string
				if json.Unmarshal(name, &decoded) == nil && decoded == "key" {
					return nil, nil, ErrMalformed
				}
			}
			if bytes.Equal(name, []byte(`"key"`)) {
				if depth != 1 || start >= 0 || body[next+1] != '"' {
					return nil, nil, ErrMalformed
				}
				start = next + 2
				end = stringEnd(body, next+1) - 1
				next = end + 1
			}
			i = next
			continue
		}
		i++
	}
	if start < 0 {
		return body, nil, nil
	}
	key, err := decodeKeyBytes(body[start:end])
	if err != nil {
		return nil, nil, err
	}
	meta := make([]byte, 0, len(body)-(end-start))
	meta = append(meta, body[:start]...)
	return append(meta, body[end:]...), key, nil
}

// stringEnd returns the offset after a quoted token in syntactically valid JSON.
func stringEnd(body []byte, quote int) int {
	for i := quote + 1; ; i++ {
		switch body[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
}

func decodeKeyBytes(raw []byte) (Secret, error) {
	key := make(Secret, 0, len(raw))
	for len(raw) > 0 {
		i := bytes.IndexByte(raw, '\\')
		if i < 0 {
			return append(key, raw...), nil
		}
		key = append(key, raw[:i]...)
		raw = raw[i:]
		n := 2
		if raw[1] == 'u' {
			n = 6
		}
		// json.Valid already checked the escape length. Require its canonical form.
		c, ok := keyUnescapes[string(raw[:n])]
		if !ok {
			clear(key)
			return nil, ErrMalformed
		}
		key = append(key, c)
		raw = raw[n:]
	}
	return key, nil
}
