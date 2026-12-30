package egressproxy

import (
	"bufio"
	"errors"
	"net"
	"net/netip"
	"strings"
)

// request is a read request line and its authority.
type request struct {
	method, target string
	// host and port split a CONNECT's authority; literal marks a host that
	// is an IP literal.
	host, port string
	literal    bool
}

// logHost is what a refusal line names: the CONNECT host. Any other method
// names none, since its target can carry a path and a query, content the
// client sent.
func (r request) logHost() (string, bool) {
	if r.method == "CONNECT" {
		return r.host, true
	}
	return "", false
}

// parseError is a request refused before it is judged.
type parseError struct {
	code   int
	reason string
	// host is the refusal line's host when the request line was read.
	host    string
	hasHost bool
}

var (
	errMalformed = &parseError{code: 400, reason: "malformed"}
	errOversized = &parseError{code: 431, reason: "oversized"}
)

// readRequest reads the request line and the header lines up to the empty
// line, max bytes at most, every line ended by CRLF. Bytes after the empty
// line stay in r. It refuses a request line that is not METHOD SP TARGET SP
// HTTP/1.x, a CONNECT whose target is not host:port, a header line that is
// not NAME: VALUE, a bare CR or LF, an end before the empty line (400), more
// than max bytes (431) and a read that timed out (408). Header values are
// read and dropped.
func readRequest(r *bufio.Reader, max int) (request, *parseError) {
	var (
		req   request
		first = true
		line  []byte
		n     int
	)
	for {
		if n == max {
			return request{}, errOversized
		}
		c, err := r.ReadByte()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				pe := &parseError{code: 408, reason: "header-time"}
				if !first {
					pe.host, pe.hasHost = req.logHost()
				}
				return request{}, pe
			}
			return request{}, errMalformed
		}
		n++
		if c != '\n' {
			line = append(line, c)
			continue
		}
		if len(line) == 0 || line[len(line)-1] != '\r' {
			return request{}, errMalformed
		}
		text := string(line[:len(line)-1])
		line = line[:0]
		if strings.IndexByte(text, '\r') >= 0 {
			return request{}, errMalformed
		}
		if first {
			var ok bool
			if req, ok = parseRequestLine(text); !ok {
				return request{}, errMalformed
			}
			first = false
			continue
		}
		if text == "" {
			return req, nil
		}
		if !headerLine(text) {
			return request{}, errMalformed
		}
	}
}

func parseRequestLine(text string) (request, bool) {
	parts := strings.Split(text, " ")
	if len(parts) != 3 || !token(parts[0]) || parts[1] == "" || (parts[2] != "HTTP/1.1" && parts[2] != "HTTP/1.0") {
		return request{}, false
	}
	req := request{method: parts[0], target: parts[1]}
	if req.method != "CONNECT" {
		return req, true
	}
	host, port, literal, ok := splitAuthority(req.target)
	if !ok {
		return request{}, false
	}
	req.host, req.port, req.literal = host, port, literal
	return req, true
}

// splitAuthority splits host:port, or [literal]:port, with a canonical
// decimal port from 1 to 65535.
func splitAuthority(target string) (host, port string, literal, ok bool) {
	i := strings.LastIndexByte(target, ':')
	if i < 0 {
		return "", "", false, false
	}
	host, port = target[:i], target[i+1:]
	if host == "" || !canonicalPort(port) {
		return "", "", false, false
	}
	if strings.HasPrefix(host, "[") {
		inner, found := strings.CutSuffix(host[1:], "]")
		if !found || inner == "" || strings.ContainsAny(inner, "[]") {
			return "", "", false, false
		}
		return host, port, true, true
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return host, port, true, true
	}
	if strings.ContainsAny(host, ":[]") {
		return "", "", false, false
	}
	return host, port, false, true
}

func canonicalPort(s string) bool {
	if s == "" || len(s) > 5 || s[0] == '0' {
		return false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n <= 65535
}

// headerLine accepts NAME: VALUE with a token name and no folded line.
func headerLine(text string) bool {
	name, _, found := strings.Cut(text, ":")
	return found && token(name)
}

// token is an HTTP token (RFC 9110 tchar).
func token(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			continue
		}
		if !strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c)) {
			return false
		}
	}
	return true
}
