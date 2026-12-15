// Package rbjson parses, canonicalizes and hashes render broker records.
package rbjson

import (
	"bytes"
	"errors"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// ErrMalformed indicates that the input violates the broker's wire format.
var ErrMalformed = errors.New("MALFORMED")

// Parse reads exactly one object. Nested values are map[string]any, []any,
// string, int64, bool or nil. Member names are unique after unescaping.
func Parse(wire []byte) (map[string]any, error) {
	p := parser{rest: wire}
	p.space()
	if !utf8.Valid(wire) || !p.take('{') {
		return nil, ErrMalformed
	}
	root := make(map[string]any)
	stack := []frame{{object: root}}
	for len(stack) > 0 {
		f := &stack[len(stack)-1]
		p.space()
		end := byte(']')
		if f.object != nil {
			end = '}'
		}
		if p.take(end) {
			stack = stack[:len(stack)-1]
			if len(stack) > 0 {
				parent := &stack[len(stack)-1]
				if f.object != nil {
					parent.put(f.object)
				} else {
					parent.put(f.array)
				}
			}
			continue
		}
		if len(f.object) != 0 || len(f.array) != 0 {
			if !p.take(',') {
				return nil, ErrMalformed
			}
			p.space()
		}
		if f.object != nil {
			key, err := p.string()
			if err != nil || !ascii(key) {
				return nil, ErrMalformed
			}
			if _, duplicate := f.object[key]; duplicate {
				return nil, ErrMalformed
			}
			f.key = key
			p.space()
			if !p.take(':') {
				return nil, ErrMalformed
			}
			p.space()
		}
		switch {
		case p.take('{'):
			stack = append(stack, frame{object: make(map[string]any)})
		case p.take('['):
			stack = append(stack, frame{array: []any{}})
		default:
			v, err := p.scalar()
			if err != nil {
				return nil, err
			}
			f.put(v)
		}
	}
	p.space()
	if len(p.rest) != 0 {
		return nil, ErrMalformed
	}
	return root, nil
}

type frame struct {
	object map[string]any
	array  []any
	key    string
}

func (f *frame) put(v any) {
	if f.object != nil {
		f.object[f.key] = v
	} else {
		f.array = append(f.array, v)
	}
}

func ascii(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

type parser struct {
	rest []byte
}

func (p *parser) space() {
	for len(p.rest) != 0 {
		switch p.rest[0] {
		case ' ', '\t', '\n', '\r':
			p.rest = p.rest[1:]
		default:
			return
		}
	}
}

func (p *parser) take(c byte) bool {
	if len(p.rest) == 0 || p.rest[0] != c {
		return false
	}
	p.rest = p.rest[1:]
	return true
}

func (p *parser) scalar() (any, error) {
	if len(p.rest) == 0 {
		return nil, ErrMalformed
	}
	var literal string
	var value any
	switch p.rest[0] {
	case '"':
		return p.string()
	case 'n':
		literal = "null"
	case 'f':
		literal, value = "false", false
	case 't':
		literal, value = "true", true
	default:
		return p.integer()
	}
	rest, ok := bytes.CutPrefix(p.rest, []byte(literal))
	if !ok {
		return nil, ErrMalformed
	}
	p.rest = rest
	return value, nil
}

func (p *parser) integer() (int64, error) {
	start := p.rest
	negative := p.take('-')
	if p.take('0') {
		if negative {
			return 0, ErrMalformed
		}
		return 0, nil
	}
	for len(p.rest) > 0 && p.rest[0] >= '0' && p.rest[0] <= '9' {
		p.rest = p.rest[1:]
	}
	const max = 1<<53 - 1
	n, err := strconv.ParseInt(string(start[:len(start)-len(p.rest)]), 10, 64)
	if err != nil || n < -max || n > max {
		return 0, ErrMalformed
	}
	return n, nil
}

func (p *parser) string() (string, error) {
	if !p.take('"') {
		return "", ErrMalformed
	}
	var decoded []byte
	for len(p.rest) > 0 {
		i := 0
		for i < len(p.rest) && p.rest[i] >= ' ' && p.rest[i] != '\\' && p.rest[i] != '"' {
			i++
		}
		span := p.rest[:i]
		p.rest = p.rest[i:]
		if p.take('"') {
			if decoded == nil {
				return string(span), nil
			}
			return string(append(decoded, span...)), nil
		}
		if !p.take('\\') || len(p.rest) == 0 {
			return "", ErrMalformed
		}
		decoded = append(decoded, span...)
		c := p.rest[0]
		p.rest = p.rest[1:]
		switch c {
		case '"', '\\', '/':
			decoded = append(decoded, c)
		case 'b':
			decoded = append(decoded, '\b')
		case 'f':
			decoded = append(decoded, '\f')
		case 'n':
			decoded = append(decoded, '\n')
		case 'r':
			decoded = append(decoded, '\r')
		case 't':
			decoded = append(decoded, '\t')
		case 'u':
			r, ok := p.hexRune()
			if !ok {
				return "", ErrMalformed
			}
			if utf16.IsSurrogate(r) {
				if !p.take('\\') || !p.take('u') {
					return "", ErrMalformed
				}
				low, ok := p.hexRune()
				r = utf16.DecodeRune(r, low)
				if !ok || r == utf8.RuneError {
					return "", ErrMalformed
				}
			}
			decoded = utf8.AppendRune(decoded, r)
		default:
			return "", ErrMalformed
		}
	}
	return "", ErrMalformed
}

func (p *parser) hexRune() (rune, bool) {
	if len(p.rest) < 4 {
		return 0, false
	}
	n, err := strconv.ParseUint(string(p.rest[:4]), 16, 16)
	p.rest = p.rest[4:]
	return rune(n), err == nil
}
