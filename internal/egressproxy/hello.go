package egressproxy

import (
	"encoding/binary"
	"errors"
)

const (
	recordHandshake      = 22
	handshakeClientHello = 1
	extServerName        = 0x0000
	extEncryptedHello    = 0xfe0d
	nameTypeHostName     = 0
)

// clientHello is what the proxy reads of a ClientHello: its one host name,
// when it names exactly one, and whether it offers encrypted_client_hello.
type clientHello struct {
	serverName string
	oneName    bool
	ech        bool
}

var errHello = errors.New("egressproxy: not a ClientHello")

// recordLength checks a TLS record header and answers its body's length:
// a handshake record of TLS 1.x whose body is from 1 to max bytes.
func recordLength(hdr [5]byte, max int) (int, bool) {
	if hdr[0] != recordHandshake || hdr[1] != 3 || hdr[2] > 4 {
		return 0, false
	}
	n := int(binary.BigEndian.Uint16(hdr[3:]))
	return n, n > 0 && n <= max
}

// parseClientHello reads a handshake record's body that holds exactly one
// whole ClientHello (RFC 8446 section 4.1.2), without decrypting anything.
// It refuses a message split over records, trailing bytes, a length that
// does not fit and a repeated extension. The server_name extension (RFC
// 6066) counts as naming one host only when its list holds exactly one
// entry, of type host_name, that is not empty.
func parseClientHello(body []byte) (clientHello, error) {
	var h clientHello
	if len(body) < 4 || body[0] != handshakeClientHello {
		return h, errHello
	}
	n := int(body[1])<<16 | int(body[2])<<8 | int(body[3])
	if n != len(body)-4 {
		return h, errHello
	}
	r := reader(body[4:])
	if !r.skip(2+32) || !r.skipVector(1, 0, 32) || !r.skipEvenVector(2) || !r.skipVector(1, 1, 255) {
		return h, errHello
	}
	if len(r) == 0 {
		return h, nil
	}
	exts, ok := r.vector(2)
	if !ok || len(r) != 0 {
		return h, errHello
	}
	seen := map[uint16]bool{}
	for len(exts) > 0 {
		typ, ok1 := exts.uint16()
		data, ok2 := exts.vector(2)
		if !ok1 || !ok2 || seen[typ] {
			return h, errHello
		}
		seen[typ] = true
		switch typ {
		case extEncryptedHello:
			h.ech = true
		case extServerName:
			name, one, ok := serverName(data)
			if !ok {
				return h, errHello
			}
			h.serverName, h.oneName = name, one
		}
	}
	return h, nil
}

// serverName reads a server_name extension's list. one is true when the
// list holds exactly one entry, a non-empty host_name.
func serverName(data reader) (name string, one, ok bool) {
	list, ok := data.vector(2)
	if !ok || len(data) != 0 || len(list) == 0 {
		return "", false, false
	}
	entries := 0
	for len(list) > 0 {
		typ := list[0]
		list = list[1:]
		v, ok := list.vector(2)
		if !ok {
			return "", false, false
		}
		entries++
		if entries == 1 && typ == nameTypeHostName && len(v) > 0 {
			name, one = string(v), true
		}
	}
	if entries != 1 {
		return "", false, true
	}
	return name, one, true
}

// reader reads big-endian TLS fields from the front of a byte slice.
type reader []byte

func (r *reader) skip(n int) bool {
	if len(*r) < n {
		return false
	}
	*r = (*r)[n:]
	return true
}

func (r *reader) uint16() (uint16, bool) {
	if len(*r) < 2 {
		return 0, false
	}
	v := binary.BigEndian.Uint16(*r)
	*r = (*r)[2:]
	return v, true
}

// vector reads a field with a size-byte length prefix.
func (r *reader) vector(size int) (reader, bool) {
	if len(*r) < size {
		return nil, false
	}
	n := 0
	for _, b := range (*r)[:size] {
		n = n<<8 | int(b)
	}
	if len(*r)-size < n {
		return nil, false
	}
	v := (*r)[size : size+n]
	*r = (*r)[size+n:]
	return v, true
}

func (r *reader) skipVector(size, lo, hi int) bool {
	v, ok := r.vector(size)
	return ok && len(v) >= lo && len(v) <= hi
}

// skipEvenVector skips the cipher suites: at least one two-byte value.
func (r *reader) skipEvenVector(size int) bool {
	v, ok := r.vector(size)
	return ok && len(v) >= 2 && len(v)%2 == 0
}
