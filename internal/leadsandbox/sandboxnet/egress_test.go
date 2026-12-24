package sandboxnet

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestProxyRequest(t *testing.T) {
	got := ProxyRequest("h.test:443")
	if want := "CONNECT h.test:443 HTTP/1.1\r\nHost: h.test:443\r\n\r\n"; string(got) != want {
		t.Errorf("request\ngot  %q\nwant %q", got, want)
	}
}

// countingReader counts the bytes a Read takes, so a reader that took more
// than the head is caught although bytes.Reader would hand them out.
type countingReader struct {
	r     *bytes.Reader
	taken int
}

func (c *countingReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.taken += n
	return n, err
}

type failingReader struct{ err error }

func (f failingReader) Read([]byte) (int, error) { return 0, f.err }

func TestReadProxyHead(t *testing.T) {
	const head = "HTTP/1.1 200 OK\r\nAtaniq-Egress: x\r\n\r\n"
	r := &countingReader{r: bytes.NewReader([]byte(head + "\x16tunnel bytes"))}
	got, err := ReadProxyHead(r, 4096)
	if err != nil || string(got) != head {
		t.Fatalf("head %q, error %v", got, err)
	}
	if r.taken != len(head) {
		t.Errorf("%d bytes taken, want %d", r.taken, len(head))
	}
	if next, _ := r.r.ReadByte(); next != 0x16 {
		t.Errorf("the next byte is %#x, want the tunnel's first", next)
	}
	// The end exactly at the limit is a head; one byte less is not.
	if got, err := ReadProxyHead(strings.NewReader(head+"rest"), len(head)); err != nil || string(got) != head {
		t.Errorf("at the limit: %q, %v", got, err)
	}
	over := &countingReader{r: bytes.NewReader([]byte(head))}
	if _, err := ReadProxyHead(over, len(head)-1); err == nil {
		t.Error("a head over the limit is accepted")
	}
	if over.taken > len(head)-1 {
		t.Errorf("%d bytes taken over a limit of %d", over.taken, len(head)-1)
	}
	// An end of input before the head's end.
	for _, in := range []string{"", "HTTP/1.1 200 OK\r\n", "HTTP/1.1 200 OK\r\n\r", "HTTP/1.1 200 OK\n\n"} {
		if _, err := ReadProxyHead(strings.NewReader(in), 4096); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%q: error %v, want an unexpected end", in, err)
		}
	}
	broken := errors.New("broken")
	if _, err := ReadProxyHead(failingReader{broken}, 4096); !errors.Is(err, broken) {
		t.Errorf("a read error gives %v", err)
	}
	for _, limit := range []int{0, -1} {
		if _, err := ReadProxyHead(strings.NewReader(head), limit); err == nil {
			t.Errorf("limit %d is accepted", limit)
		}
	}
}

func TestCheckProxyAnswer(t *testing.T) {
	p := testPolicy(t, testHosts...)
	sig := p.EgressSignature()
	other := testPolicy(t, "api.two.test").EgressSignature()
	if sig == "" || other == "" || sig == other {
		t.Fatalf("signatures %q and %q", sig, other)
	}
	line := "Ataniq-Egress: " + sig + "\r\n"
	for _, c := range []struct {
		name   string
		head   string
		status int
	}{
		{"200 with a reason", "HTTP/1.1 200 Connection established\r\n" + line + "\r\n", 200},
		{"200 without a reason", "HTTP/1.1 200\r\n" + line + "\r\n", 200},
		{"403 without the space", "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nAtaniq-Egress:" + sig + "\r\nConnection: close\r\n\r\n", 403},
		{"bytes after the head", "HTTP/1.1 403 Forbidden\r\n" + line + "\r\nAtaniq-Egress: " + sig + "\r\n", 403},
		{"control bytes after the head", "HTTP/1.1 200 OK\r\n" + line + "\r\n\x00\x16\n\r", 200},
		{"a horizontal tab in a line", "HTTP/1.1 200 OK\r\nVia:\t1.1 proxy\r\n" + line + "\r\n", 200},
	} {
		for how, check := range map[string]func([]byte, int) error{
			"function": func(h []byte, s int) error { return CheckSignedAnswer(h, s, sig) },
			"method":   p.CheckProxyAnswer,
		} {
			if err := check([]byte(c.head), c.status); err != nil {
				t.Errorf("%s through the %s: %v", c.name, how, err)
			}
		}
	}

	ok := "HTTP/1.1 200 OK\r\n" + line + "\r\n"
	for _, c := range []struct {
		name      string
		head      string
		status    int
		signature string
		want      error
	}{
		{"an empty signature", ok, 200, "", errNoSignature},
		{"another status", ok, 403, sig, nil},
		{"a four-digit status", "HTTP/1.1 2000 OK\r\n" + line + "\r\n", 200, sig, nil},
		{"a status run on", "HTTP/1.1 200x\r\n" + line + "\r\n", 200, sig, nil},
		{"HTTP/1.0", "HTTP/1.0 200 OK\r\n" + line + "\r\n", 200, sig, errNotHTTP11},
		{"lower case", "http/1.1 200 OK\r\n" + line + "\r\n", 200, sig, errNotHTTP11},
		{"a second signature line", "HTTP/1.1 200 OK\r\n" + line + line + "\r\n", 200, sig, errRepeatedSignature},
		{"a second, other signature", "HTTP/1.1 200 OK\r\n" + line + "Ataniq-Egress: " + other + "\r\n\r\n", 200, sig, errRepeatedSignature},
		{"another digest", "HTTP/1.1 200 OK\r\nAtaniq-Egress: " + other + "\r\n\r\n", 200, sig, errOtherSignature},
		{"two spaces", "HTTP/1.1 200 OK\r\nAtaniq-Egress:  " + sig + "\r\n\r\n", 200, sig, errOtherSignature},
		{"a trailing space", "HTTP/1.1 200 OK\r\nAtaniq-Egress: " + sig + " \r\n\r\n", 200, sig, errOtherSignature},
		{"the name in lower case", "HTTP/1.1 200 OK\r\nataniq-egress: " + sig + "\r\n\r\n", 200, sig, errMissingSignature},
		{"a signature after the empty line", "HTTP/1.1 200 OK\r\n\r\n" + line + "\r\n", 200, sig, errMissingSignature},
		{"no signature", "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", 200, sig, errMissingSignature},
		{"no CRLF", "HTTP/1.1 200 OK\nAtaniq-Egress: " + sig + "\n\n", 200, sig, errHeadUnended},
		// A reader that splits at a bare LF would see the first signature
		// line, which is another policy's, and then a second one.
		{"a bare LF in the status line and a second signature line", "HTTP/1.1 200 OK\nAtaniq-Egress: " + other + "\r\n" + line + "\r\n", 200, sig, errControlByte},
		{"a bare LF before the signature line", "HTTP/1.1 200 OK\r\nX-A: 1\n" + line + "\r\n", 200, sig, errControlByte},
		{"a bare CR in a line", "HTTP/1.1 200 OK\r\nX-A: 1\rX-B: 2\r\n" + line + "\r\n", 200, sig, errControlByte},
		{"a bare CR in the signature line", "HTTP/1.1 200 OK\r\nAtaniq-Egress: " + sig + "\r\r\n\r\n", 200, sig, errControlByte},
		{"a NUL in a line", "HTTP/1.1 200 OK\r\nX-A: \x00\r\n" + line + "\r\n", 200, sig, errControlByte},
		{"a DEL in a line", "HTTP/1.1 200 OK\r\nX-A: \x7f\r\n" + line + "\r\n", 200, sig, errControlByte},
		{"an escape in the status line", "HTTP/1.1 200 \x1b[0m\r\n" + line + "\r\n", 200, sig, errControlByte},
		{"no end", "HTTP/1.1 200 OK\r\n" + line, 200, sig, errHeadUnended},
		{"an empty head", "", 200, sig, errHeadUnended},
		{"a status of two digits", ok, 20, sig, nil},
	} {
		err := CheckSignedAnswer([]byte(c.head), c.status, c.signature)
		if err == nil {
			t.Errorf("%s is accepted", c.name)
			continue
		}
		if c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: error %v, want %v", c.name, err, c.want)
		}
		noQuote(t, c.name, err, c.head, sig, other)
	}
	// A signed answer of another policy fails through the method.
	q := testPolicy(t, "api.two.test")
	if err := q.CheckProxyAnswer([]byte(ok), 200); !errors.Is(err, errOtherSignature) {
		t.Errorf("another policy's answer: %v", err)
	}
	// A policy without a proxy has nothing to check against.
	for _, name := range []PolicyName{PolicyOpen, PolicyDropLocal} {
		err := mustPolicy(t, name).CheckProxyAnswer([]byte(ok), 200)
		if !errors.Is(err, errNoProxy) {
			t.Errorf("%s: error %v", name, err)
		}
	}
	if err := (Policy{}).CheckProxyAnswer([]byte(ok), 200); err == nil {
		t.Error("the zero Policy checks an answer")
	}
}

// noQuote fails when an error text holds the head, a line of it or a
// signature.
func noQuote(t *testing.T, name string, err error, head string, sigs ...string) {
	t.Helper()
	msg := err.Error()
	if head != "" && strings.Contains(msg, head) {
		t.Errorf("%s: the error quotes the head", name)
	}
	for _, l := range strings.Split(head, "\r\n") {
		if len(l) > 8 && strings.Contains(msg, l) {
			t.Errorf("%s: the error quotes the line %q", name, l)
		}
	}
	for _, s := range append(sigs, "tunnels=") {
		if strings.Contains(msg, s) {
			t.Errorf("%s: the error holds a signature", name)
		}
	}
}

func TestCheckPortFloor(t *testing.T) {
	for _, v := range []string{"1024", "1024\n", "842", "65536\n", "01024"} {
		if err := CheckPortFloor([]byte(v), 841); err != nil {
			t.Errorf("%q: %v", v, err)
		}
	}
	for _, c := range []struct {
		value string
		want  error
	}{
		{"841", errPortFloorLow}, {"841\n", errPortFloorLow}, {"0", errPortFloorLow}, {"80\n", errPortFloorLow},
		{"", errPortFloorUnread}, {"\n", errPortFloorUnread}, {"abc", errPortFloorUnread}, {"1024 ", errPortFloorUnread},
		{" 1024", errPortFloorUnread}, {"-1", errPortFloorUnread}, {"1024\n\n", errPortFloorUnread},
		{"123456", errPortFloorUnread}, {"1024\r\n", errPortFloorUnread}, {"+1024", errPortFloorUnread},
	} {
		err := CheckPortFloor([]byte(c.value), 841)
		if !errors.Is(err, c.want) {
			t.Errorf("%q: error %v, want %v", c.value, err, c.want)
			continue
		}
		msg := err.Error()
		if v := strings.TrimSpace(c.value); v != "" && strings.Contains(msg, v) {
			t.Errorf("%q: the error holds the value", c.value)
		}
		if strings.ContainsAny(msg, "0123456789") {
			t.Errorf("%q: the error holds a number: %q", c.value, msg)
		}
	}
	if !strings.Contains(errPortFloorUnread.Error(), "cannot be read") ||
		!strings.Contains(errPortFloorLow.Error(), "lets an unprivileged account bind the egress port") {
		t.Error("the errors do not say what fails")
	}
}
