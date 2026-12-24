package egressproxy

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestReadRequestForms(t *testing.T) {
	for _, tc := range []struct {
		in     string
		code   int
		method string
		host   string
		port   string
		lit    bool
		rest   string
	}{
		{in: "CONNECT a.example.test:443 HTTP/1.1\r\nHost: a.example.test:443\r\n\r\nTLS", method: "CONNECT", host: "a.example.test", port: "443", rest: "TLS"},
		{in: "CONNECT a.example.test:443 HTTP/1.0\r\n\r\n", method: "CONNECT", host: "a.example.test", port: "443"},
		{in: "CONNECT [::1]:443 HTTP/1.1\r\n\r\n", method: "CONNECT", host: "[::1]", port: "443", lit: true},
		{in: "CONNECT 10.0.0.1:443 HTTP/1.1\r\n\r\n", method: "CONNECT", host: "10.0.0.1", port: "443", lit: true},
		{in: "GET / HTTP/1.1\r\nHost: x\r\n\r\n", method: "GET"},
		{in: "CONNECT a.example.test:0443 HTTP/1.1\r\n\r\n", code: 400},
		{in: "CONNECT a.example.test:65536 HTTP/1.1\r\n\r\n", code: 400},
		{in: "CONNECT :443 HTTP/1.1\r\n\r\n", code: 400},
		{in: "CONNECT ::1:443 HTTP/1.1\r\n\r\n", method: "CONNECT", host: "::1", port: "443", lit: true},
		{in: "CONNECT a:b:443 HTTP/1.1\r\n\r\n", code: 400},
		{in: "CONNECT a.example.test:443 HTTP/2\r\n\r\n", code: 400},
		{in: "CONNECT  a.example.test:443 HTTP/1.1\r\n\r\n", code: 400},
		{in: "\r\nCONNECT a.example.test:443 HTTP/1.1\r\n\r\n", code: 400},
		{in: "CONNECT a.example.test:443 HTTP/1.1\r\nNo colon\r\n\r\n", code: 400},
		{in: "CONNECT a.example.test:443 HTTP/1.1\r\n folded: x\r\n\r\n", code: 400},
		{in: "CONNECT a.example.test:443 HTTP/1.1\r\nA: b\rc\r\n\r\n", code: 400},
		{in: "CONNECT a.example.test:443 HTTP/1.1\r\n", code: 400},
		{in: "CONNECT a.example.test:443 HTTP/1.1\r\nX: " + strings.Repeat("x", 100) + "\r\n\r\n", code: 431},
	} {
		r := bufio.NewReader(strings.NewReader(tc.in))
		req, perr := readRequest(r, 96)
		if tc.code != 0 {
			if perr == nil || perr.code != tc.code {
				t.Errorf("%q: %+v, want %d", tc.in, perr, tc.code)
			}
			continue
		}
		if perr != nil || req.method != tc.method || req.host != tc.host || req.port != tc.port || req.literal != tc.lit {
			t.Errorf("%q: %+v %+v", tc.in, req, perr)
			continue
		}
		if rest, _ := io.ReadAll(r); string(rest) != tc.rest {
			t.Errorf("%q: left %q", tc.in, rest)
		}
	}
}

func FuzzReadRequest(f *testing.F) {
	for _, s := range []string{
		"CONNECT api.example.test:443 HTTP/1.1\r\nHost: api.example.test:443\r\n\r\n",
		"CONNECT api.example.test:443 HTTP/1.1\r\n\r\n\x16\x03\x01\x00\x05hello",
		"CONNECT [2001:db8::1]:443 HTTP/1.1\r\n\r\n",
		"CONNECT 192.0.2.1:443 HTTP/1.0\r\nUser-Agent: x\r\n\r\n",
		"GET http://api.example.test/ HTTP/1.1\r\nHost: api.example.test\r\n\r\n",
		"CONNECT api.example.test HTTP/1.1\r\n\r\n",
		"CONNECT api.example.test:443 HTTP/1.1\n\n",
		"CONNECT api.example.test:443 HTTP/1.1\r\nX: " + strings.Repeat("y", 300) + "\r\n\r\n",
		"CONNECT \x00\xff:443 HTTP/1.1\r\n\r\n",
		"",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		const max = 256
		src := bytes.NewReader(in)
		r := bufio.NewReaderSize(src, 16)
		req, perr := readRequest(r, max)
		consumed := len(in) - src.Len() - r.Buffered()
		if consumed > max {
			t.Fatalf("read %d bytes past the limit %d", consumed, max)
		}
		if perr != nil {
			if perr.code != 400 && perr.code != 431 {
				t.Fatalf("a reader with no deadline answered %d", perr.code)
			}
			return
		}
		head := string(in[:consumed])
		if !strings.HasSuffix(head, "\r\n\r\n") || strings.Count(head, "\n") != strings.Count(head, "\r\n") {
			t.Fatalf("accepted a header block %q", head)
		}
		if !token(req.method) || req.target == "" || strings.ContainsAny(req.target, " \r\n") {
			t.Fatalf("accepted %+v", req)
		}
		if req.method == "CONNECT" {
			if req.host == "" || !canonicalPort(req.port) || req.host+":"+req.port != req.target {
				t.Fatalf("accepted the authority %+v", req)
			}
		}
	})
}

func TestParseClientHello(t *testing.T) {
	h, err := parseClientHello(helloBody(helloSpec{names: []string{listed}}))
	if err != nil || !h.oneName || h.serverName != listed || h.ech {
		t.Fatalf("%+v %v", h, err)
	}
	h, err = parseClientHello(helloBody(helloSpec{names: []string{listed}, ech: true}))
	if err != nil || !h.ech {
		t.Fatalf("%+v %v", h, err)
	}
	h, err = parseClientHello(helloBody(helloSpec{names: []string{"a.example.test", "b.example.test"}}))
	if err != nil || h.oneName {
		t.Fatalf("two names: %+v %v", h, err)
	}
	body := helloBody(helloSpec{names: []string{listed}})
	for name, bad := range map[string][]byte{
		"short":         body[:3],
		"cut":           body[:len(body)-1],
		"trailing byte": append(append([]byte(nil), body...), 0),
		"server hello":  append([]byte{2}, body[1:]...),
	} {
		if _, err := parseClientHello(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A repeated extension is refused.
	twice := helloBody(helloSpec{names: []string{listed}, extra: []byte{}})
	twice = bytes.Replace(twice, []byte{0x7a, 0x7a}, []byte{0x00, 0x2b}, 1)
	if _, err := parseClientHello(twice); err == nil {
		t.Error("a repeated extension: accepted")
	}
}

func FuzzParseClientHello(f *testing.F) {
	f.Add(helloBody(helloSpec{names: []string{"api.example.test"}}))
	f.Add(helloBody(helloSpec{names: []string{"api.example.test"}, ech: true}))
	f.Add(helloBody(helloSpec{names: []string{"a.example.test", "b.example.test"}}))
	f.Add(helloBody(helloSpec{names: []string{"api.example.test"}, nameType: 1}))
	f.Add(helloBody(helloSpec{extra: []byte("mark")}))
	f.Add([]byte{1, 0, 0, 0})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, body []byte) {
		h, err := parseClientHello(body)
		if err != nil {
			return
		}
		if len(body) < 4 || body[0] != handshakeClientHello {
			t.Fatalf("accepted %x", body)
		}
		if h.oneName && (h.serverName == "" || !bytes.Contains(body, []byte(h.serverName))) {
			t.Fatalf("named %q from %x", h.serverName, body)
		}
		if !h.oneName && h.serverName != "" {
			t.Fatalf("named %q without one name", h.serverName)
		}
	})
}
