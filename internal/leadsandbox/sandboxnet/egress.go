package sandboxnet

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// The egress proxy's exchange, as the probe, the launcher, the daemon's
// planner and the proxy share it. These are pure functions: they open no
// connection and read no file. The caller owns the connection and its
// deadline ([ProxyCheckTimeout]).

// egressHeader is the name of the header line that signs each answer of the
// proxy, compared as written.
const egressHeader = "Ataniq-Egress"

// The errors of [CheckSignedAnswer]. None of them quotes the answer.
var (
	errNoSignature       = errors.New("sandboxnet: there is no egress signature to check the proxy's answer against")
	errHeadUnended       = errors.New("sandboxnet: the proxy's answer has no end of its head")
	errControlByte       = errors.New("sandboxnet: the proxy's answer head holds a bare CR or LF or another control byte")
	errNotHTTP11         = errors.New("sandboxnet: the proxy's answer is not HTTP/1.1")
	errMissingSignature  = errors.New("sandboxnet: the proxy's answer has no " + egressHeader + " line")
	errRepeatedSignature = errors.New("sandboxnet: the proxy's answer has more than one " + egressHeader + " line")
	errOtherSignature    = errors.New("sandboxnet: the proxy's answer is signed for another policy or list")
	errNoProxy           = errors.New("sandboxnet: the network policy has no egress proxy")
)

// The errors of [CheckPortFloor]. None holds the value read.
var (
	errNoHostPort      = errors.New("sandboxnet: there is no egress port on the host to hold the unprivileged port floor to")
	errPortFloorUnread = errors.New("sandboxnet: the unprivileged port floor cannot be read")
	errPortFloorLow    = errors.New("sandboxnet: the unprivileged port floor lets an unprivileged account bind the egress port")
)

// ProxyRequest is the one request a client sends the proxy for a tunnel to
// target, a "host:port".
func ProxyRequest(target string) []byte {
	return []byte("CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n")
}

// ReadProxyHead reads the head of the proxy's answer: at most limit bytes, up
// to and including the first "\r\n\r\n", and not one byte past it, so what
// follows (the tunnel's first bytes) stays in r. It reads one byte at a time.
// A head without its end within limit bytes is an error, and so is an end of
// input before the head's end.
func ReadProxyHead(r io.Reader, limit int) ([]byte, error) {
	if limit < 1 {
		return nil, fmt.Errorf("sandboxnet: the limit %d of the proxy's answer head is not positive", limit)
	}
	var head []byte
	var b [1]byte
	for !bytes.HasSuffix(head, []byte("\r\n\r\n")) {
		if len(head) >= limit {
			return nil, fmt.Errorf("sandboxnet: the proxy's answer head is longer than %d bytes", limit)
		}
		if _, err := io.ReadFull(r, b[:]); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return nil, fmt.Errorf("sandboxnet: the proxy's answer ended before its head did: %w", err)
		}
		head = append(head, b[0])
	}
	return head, nil
}

// CheckSignedAnswer checks the head of the proxy's answer. It is nil only
// when the head starts with "HTTP/1.1 ", the three digits of status and a
// space or "\r\n", and its header lines (those before the first empty line)
// hold exactly one line named Ataniq-Egress, as written, whose value after
// one optional space equals signature. A line before the empty line that
// holds a bare CR, a bare LF or another control byte but HTAB is refused. An
// empty signature is an error. The error says what differs and never quotes
// the head.
func CheckSignedAnswer(head []byte, status int, signature string) error {
	if signature == "" {
		return errNoSignature
	}
	if status < 100 || status > 999 {
		return fmt.Errorf("sandboxnet: the status %d to check the proxy's answer against is not three digits", status)
	}
	end := bytes.Index(head, []byte("\r\n\r\n"))
	if end < 0 {
		return errHeadUnended
	}
	lines := bytes.Split(head[:end], []byte("\r\n"))
	// Each line ends at a CRLF, so a CR or LF left in a line is bare. A
	// bare one, or any other control byte but HTAB, could make one reader
	// see a line that another does not.
	for _, line := range lines {
		for _, c := range line {
			if c < 0x20 && c != '\t' || c == 0x7f {
				return errControlByte
			}
		}
	}
	const version = "HTTP/1.1 "
	if !bytes.HasPrefix(lines[0], []byte(version)) {
		return errNotHTTP11
	}
	// The status line ends at the head's first "\r\n", so after its three
	// digits it either ends or goes on with a space.
	code := strconv.Itoa(status)
	if rest, ok := bytes.CutPrefix(lines[0][len(version):], []byte(code)); !ok || len(rest) > 0 && rest[0] != ' ' {
		return fmt.Errorf("sandboxnet: the proxy's answer does not have the status %d", status)
	}
	found := 0
	match := false
	for _, line := range lines[1:] {
		name, value, ok := bytes.Cut(line, []byte(":"))
		if !ok || string(name) != egressHeader {
			continue
		}
		found++
		match = string(bytes.TrimPrefix(value, []byte(" "))) == signature
	}
	switch {
	case found == 0:
		return errMissingSignature
	case found > 1:
		return errRepeatedSignature
	case !match:
		return errOtherSignature
	}
	return nil
}

// CheckProxyAnswer is [CheckSignedAnswer] with the policy's
// [Policy.EgressSignature]. A policy without a proxy gives an error.
func (p Policy) CheckProxyAnswer(head []byte, status int) error {
	if !p.HasProxy() {
		return errNoProxy
	}
	return CheckSignedAnswer(head, status, p.EgressSignature())
}

// CheckPortFloor checks the content of the host's
// net.ipv4.ip_unprivileged_port_start: nil only when it is a decimal of 1 to
// 5 digits, with at most one trailing "\n", whose number is greater than
// hostPort, so that no unprivileged account can bind hostPort. A readable
// value with a hostPort of 0 is an error: a policy without a port on the host
// ([Policy.ProxyHostPort]) has nothing that a floor protects. The error never
// holds the value.
func CheckPortFloor(value []byte, hostPort uint16) error {
	digits := bytes.TrimSuffix(value, []byte("\n"))
	if len(digits) < 1 || len(digits) > 5 {
		return errPortFloorUnread
	}
	n := 0
	for _, c := range digits {
		if c < '0' || c > '9' {
			return errPortFloorUnread
		}
		n = n*10 + int(c-'0')
	}
	if hostPort == 0 {
		return errNoHostPort
	}
	if n <= int(hostPort) {
		return errPortFloorLow
	}
	return nil
}
