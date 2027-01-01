package egressproxy

import (
	"bufio"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// unlisted is a public name that the harness's Hosts do not have.
const unlisted = "www.example.com"

func anyName(c *Config) { c.AnyName = true }

func TestAnyNameTunnels(t *testing.T) {
	longest := strings.Repeat(strings.Repeat("a", 61)+".", 4) + "com"
	h := start(t, anyName)
	for i, host := range []string{
		unlisted, "example.com", "xn--bcher-kva.example", "1.example.com", "127.0.0.1.example.com",
		"localhost.example.com", "local.example.com", "0x7f.com", "a.0xyz", longest,
		listed, // the names of Hosts pass too, a special one included
	} {
		hello := helloFor(host)
		c, _, answer := h.connect(host, hello)
		if answer != ok200() {
			t.Fatalf("%s: answer %q", host, answer)
		}
		up := h.takeUpstream()
		if got := readN(t, up, len(hello)); got != string(hello) {
			t.Fatalf("%s: the upstream read %q", host, got)
		}
		h.dialer.mu.Lock()
		dials := h.dialer.addrs
		h.dialer.mu.Unlock()
		if len(dials) != i+1 || dials[i] != "tcp "+host+":443" {
			t.Fatalf("%s: dials %q", host, dials)
		}
		c.Close()
		up.Close()
		h.log.wait(t, "tunnel host="+host+" port=443 up="+strconv.Itoa(len(hello))+" ")
	}
}

// TestAnyNameIsOffByDefault: the zero value is the list alone.
func TestAnyNameIsOffByDefault(t *testing.T) {
	h := start(t, nil)
	if _, _, answer := h.connect(unlisted, nil); answer != refusal(403, "Forbidden") {
		t.Fatalf("answer %q", answer)
	}
	if line, want := h.log.wait(t, "refused "), "refused reason=not-listed"+byTest+" host="+unlisted; line != want {
		t.Errorf("journal %q, want %q", line, want)
	}
	if n := h.dialer.calls.Load(); n != 0 {
		t.Errorf("%d dials", n)
	}
	for _, hosts := range [][]string{nil, {}} {
		c := Config{Hosts: hosts, AnyName: true, Port: 443, Signature: signature, Dialer: &fakeDialer{}, Log: func(string) {}, DialTime: time.Second}
		if _, err := New(c); err == nil {
			t.Error("AnyName took the place of Hosts")
		}
	}
}

// TestRefuse: a host that the caller keeps back passes neither by the list nor as
// any public name, in no spelling, and the answer can change from one CONNECT to
// the next. The others pass.
func TestRefuse(t *testing.T) {
	var kept atomic.Value
	kept.Store(unlisted)
	h := start(t, func(c *Config) {
		anyName(c)
		c.Refuse = func(host string) bool { return host == kept.Load() }
	})
	refused := func(host, reason string) {
		t.Helper()
		if _, _, answer := h.connect(host, nil); answer != refusal(403, "Forbidden") {
			t.Errorf("%s: answer %q", host, answer)
		}
		if line, want := h.log.wait(t, "refused reason="+reason+byTest+" host="+host), "refused reason="+reason+byTest+" host="+host; line != want {
			t.Errorf("journal %q, want %q", line, want)
		}
	}
	passes := func(host string) {
		t.Helper()
		before := h.dialer.calls.Load()
		c, _, answer := h.connect(host, helloFor(host))
		if answer != ok200() || h.dialer.calls.Load() != before+1 {
			t.Errorf("%s: answer %q", host, answer)
		}
		h.takeUpstream().Close()
		c.Close()
	}
	refused(unlisted, "denied")
	refused("WWW.example.com", "not-public")
	refused(unlisted+".", "not-public")
	if n := h.dialer.calls.Load(); n != 0 {
		t.Errorf("%d dials", n)
	}
	passes(listed)
	passes("example.com")
	kept.Store(listed)
	refused(listed, "denied")
	passes(unlisted)
}

// TestAnyNameRefusals says for each form what the parser makes of it: not an
// authority (malformed), an address (literal) or a name, which is then
// refused as not public. None reaches the dialer.
func TestAnyNameRefusals(t *testing.T) {
	h := start(t, func(c *Config) {
		anyName(c)
		c.HostsOnly = true
		c.RefusalLinesPerMinute = 1000
	})
	const word = "(not a host name)"
	for _, tc := range []struct{ target, reason, logged string }{
		// Addresses that the parser takes as such.
		{"93.184.216.34:443", "literal", "93.184.216.34"},
		{"127.0.0.1:443", "literal", "127.0.0.1"},
		{"[::1]:443", "literal", "[::1]"},
		{"::1:443", "literal", "::1"},
		{"2606:4700:4700::1111:443", "literal", "2606:4700:4700::1111"},
		{"[2606:4700:4700::1111]:443", "literal", "[2606:4700:4700::1111]"},
		{"[::ffff:127.0.0.1]:443", "literal", "[::ffff:127.0.0.1]"},
		{"[64:ff9b::7f00:1]:443", "literal", "[64:ff9b::7f00:1]"},
		{"[fe80::1%25eth0]:443", "literal", word},
		{"fe80::1%www.example.com:443", "literal", word},
		// Brackets always mean an address, also around other text.
		{"[127.0.0.1]:443", "literal", "[127.0.0.1]"},
		{"[www.example.com]:443", "literal", word},
		{"[0x7f000001]:443", "literal", word},
		// Older spellings of addresses are names to the parser.
		{"2130706433:443", "not-public", word},           // decimal
		{"0x7f000001:443", "not-public", word},           // hex
		{"017700000001:443", "not-public", word},         // octal
		{"127.1:443", "not-public", word},                // two parts
		{"127.0.1:443", "not-public", word},              // three parts
		{"0177.0.0.1:443", "not-public", word},           // an octal part
		{"0x7f.0.0.1:443", "not-public", word},           // a hex part
		{"127.0.0.0x1:443", "not-public", "127.0.0.0x1"}, // the last part hex
		{"0x7f.0x0.0x0.0x1:443", "not-public", "0x7f.0x0.0x0.0x1"},
		{"0x5d.0xb8d822:443", "not-public", "0x5d.0xb8d822"}, // a public one
		{"127.0x:443", "not-public", "127.0x"},
		{"0X7F.0.0.0X1:443", "not-public", word},
		{"1.2.3.4.5:443", "not-public", word},
		{"999.1.1.1:443", "not-public", word},
		{"127.0.0.1.:443", "not-public", word},
		{"127.0.0.1%eth0:443", "not-public", word},
		{"\xef\xbc\x91\xef\xbc\x92\xef\xbc\x97.0.0.1:443", "not-public", word}, // full-width digits
		{"127\xe3\x80\x820\xe3\x80\x820\xe3\x80\x821:443", "not-public", word}, // ideographic dots
		// Names that are not canonical.
		{"WWW.example.com:443", "not-public", word},
		{"www.example.com.:443", "not-public", word},
		{"www..example.com:443", "not-public", word},
		{".example.com:443", "not-public", word},
		{"*.example.com:443", "not-public", word},
		{"-a.example.com:443", "not-public", word},
		{"_gateway:443", "not-public", word},
		{"a_b.example.com:443", "not-public", word},
		{"b\xc3\xbccher.example.com:443", "not-public", word},
		{"user@www.example.com:443", "not-public", word},
		{"www.example.com/x:443", "not-public", word},
		{"www.example.com%00.internal:443", "not-public", word},
		{strings.Repeat("a", 64) + ".com:443", "not-public", word},
		{strings.Repeat("abcdefg.", 32) + "com:443", "not-public", word},
		// Names without a dot and special names.
		{"localhost:443", "not-public", word},
		{"myhost:443", "not-public", word},
		{"com:443", "not-public", word},
		{"a.localhost:443", "not-public", "a.localhost"},
		{"a.b.localhost:443", "not-public", "a.b.localhost"},
		{"printer.local:443", "not-public", "printer.local"},
		{"nas.corp:443", "not-public", "nas.corp"},
		{"nas.home:443", "not-public", "nas.home"},
		{"nas.intranet:443", "not-public", "nas.intranet"},
		{"nas.lan:443", "not-public", "nas.lan"},
		{"nas.localdomain:443", "not-public", "nas.localdomain"},
		{"nas.private:443", "not-public", "nas.private"},
		{"metadata.google.internal:443", "not-public", "metadata.google.internal"},
		{"router.home.arpa:443", "not-public", "router.home.arpa"},
		{"home.arpa:443", "not-public", "home.arpa"},
		{"1.0.0.127.in-addr.arpa:443", "not-public", "1.0.0.127.in-addr.arpa"},
		{"a.invalid:443", "not-public", "a.invalid"},
		{"unlisted.example.test:443", "not-public", "unlisted.example.test"},
		{"abcdef.onion:443", "not-public", "abcdef.onion"},
		// Ports.
		{unlisted + ":80", "port", unlisted},
		{unlisted + ":8443", "port", unlisted},
		{unlisted + ":22", "port", unlisted},
		// No authority, so the line names nothing.
		{unlisted + ":0443", "malformed", ""},
		{unlisted + ":+443", "malformed", ""},
		{unlisted + ":https", "malformed", ""},
		{unlisted, "malformed", ""},
		{":443", "malformed", ""},
		{"[]:443", "malformed", ""},
		{"[::1:443", "malformed", ""},
		{"www.example.com:22:443", "malformed", ""},
		{"https://" + unlisted + ":443", "malformed", ""},
	} {
		code, text := 403, "Forbidden"
		want := "refused reason=" + tc.reason + byTest
		if tc.reason == "malformed" {
			code, text = 400, "Bad Request"
		} else {
			want += " host=" + tc.logged
		}
		before := len(h.log.all())
		c := h.dial()
		io.WriteString(c, "CONNECT "+tc.target+" HTTP/1.1\r\nHost: "+unlisted+":443\r\n\r\n")
		if answer := readAnswer(t, bufio.NewReader(c)); answer != refusal(code, text) {
			t.Errorf("%q: answer %q", tc.target, answer)
		}
		c.Close()
		if got := h.log.all()[before:]; !slices.Equal(got, []string{want}) {
			t.Errorf("%q: journal %q, want %q", tc.target, got, want)
		}
	}
	// Another method with a public name.
	c := h.dial()
	io.WriteString(c, "GET https://"+unlisted+"/ HTTP/1.1\r\nHost: "+unlisted+"\r\n\r\n")
	if answer := readAnswer(t, bufio.NewReader(c)); answer != refusal(405, "Method Not Allowed") {
		t.Errorf("GET: answer %q", answer)
	}
	if n := h.dialer.calls.Load(); n != 0 {
		t.Errorf("%d dials", n)
	}
}

// TestAnyNameChecksTheHello: the first record is judged as for a listed name.
func TestAnyNameChecksTheHello(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first []byte
		end   string
	}{
		{"another public name", helloFor("example.com"), "sni-mismatch"},
		{"a listed name", helloFor(listed), "sni-mismatch"},
		{"a name below", helloFor("a." + unlisted), "sni-mismatch"},
		{"upper case", helloFor(strings.ToUpper(unlisted)), "sni-mismatch"},
		{"trailing dot", helloFor(unlisted + "."), "sni-mismatch"},
		{"zero byte", helloFor(unlisted + "\x00"), "sni-mismatch"},
		{"no name", record(helloBody(helloSpec{})), "sni-mismatch"},
		{"two names", record(helloBody(helloSpec{names: []string{unlisted, "example.com"}})), "sni-mismatch"},
		{"ech", record(helloBody(helloSpec{names: []string{unlisted}, ech: true})), "ech"},
		{"no TLS", []byte("SSH-2.0-x\r\n"), "not-tls"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := start(t, anyName)
			c, r, answer := h.connect(unlisted, nil)
			if answer != ok200() {
				t.Fatalf("answer %q", answer)
			}
			if _, err := c.Write(tc.first); err != nil {
				t.Fatal(err)
			}
			up := h.takeUpstream()
			expectClosed(t, r)
			expectClosed(t, up)
			want := "tunnel host=" + unlisted + " port=443 up=0 down=0 seconds=0" + byTest + " end=" + tc.end
			if line := h.log.wait(t, "tunnel "); line != want {
				t.Fatalf("journal %q, want %q", line, want)
			}
		})
	}
}

// journalLine is every form that a line may have with HostsOnly.
var journalLine = regexp.MustCompile(`^(` +
	`tunnel host=[a-z0-9.-]{3,253} port=443 up=\d+ down=\d+ seconds=\d+ uid=\d+ end=[a-z-]+` +
	`|refused reason=[a-z-]+ uid=\d+( host=([a-z0-9.:\[\]-]{1,64}|\(not a host name\)))?` +
	`|refused-held count=\d+ uid=\d+)$`)

// TestAnyNameForgesNoLine: text that looks like a journal line does not get
// into the journal as one, nor as a member of one.
func TestAnyNameForgesNoLine(t *testing.T) {
	h := start(t, func(c *Config) {
		anyName(c)
		c.HostsOnly = true
		c.RefusalLinesPerMinute = 1000
	})
	const forged = "tunnel host=forged.example.com port=443"
	requests := []string{
		"CONNECT a.com\n" + forged + ":443 HTTP/1.1\r\n\r\n",
		"CONNECT a.com\r\n" + forged + ":443 HTTP/1.1\r\n\r\n",
		"CONNECT a.com\r" + forged + ":443 HTTP/1.1\r\n\r\n",
		"CONNECT a.com uid=0 end=forged:443 HTTP/1.1\r\n\r\n",
		"CONNECT a.com\tuid=0\tend=forged:443 HTTP/1.1\r\n\r\n",
		"CONNECT a.com\x0buid=0:443 HTTP/1.1\r\n\r\n",
		"CONNECT a.com\x1b[2Kforged:443 HTTP/1.1\r\n\r\n",
		"CONNECT a.com\x00forged:443 HTTP/1.1\r\n\r\n",
		"CONNECT a.com\xe2\x80\xa8forged:443 HTTP/1.1\r\n\r\n",
		"CONNECT a.com\\nforged:443 HTTP/1.1\r\n\r\n",
		"CONNECT host=forged:443 HTTP/1.1\r\n\r\n",
		"CONNECT [::1%\tuid=0]:443 HTTP/1.1\r\n\r\n",
		"CONNECT www.example.com:443 HTTP/1.1\r\n" + forged + "\r\n\r\n",
		"forged www.example.com:443 HTTP/1.1\r\n\r\n",
	}
	for _, request := range requests {
		c := h.dial()
		io.WriteString(c, request)
		readAnswer(t, bufio.NewReader(c))
		c.Close()
	}
	// A server name is the client's text too, and no line has it.
	_, r, _ := h.connect(unlisted, helloFor("x\n"+forged))
	expectClosed(t, r)
	h.stop()
	lines := h.log.all()
	if len(lines) != len(requests)+1 {
		t.Errorf("%d lines for %d connections: %q", len(lines), len(requests)+1, lines)
	}
	for _, l := range lines {
		if !journalLine.MatchString(l) || strings.Contains(l, "forged") {
			t.Errorf("journal line %q", l)
		}
	}
}

// TestAnyNameFloodsNoLog: whatever ends before an accepted hello shares the
// budget, each with a new name, and the names that are kept are cut.
func TestAnyNameFloodsNoLog(t *testing.T) {
	h := start(t, anyName)
	label := strings.Repeat("a", 60)
	n := 0
	name := func(end string) string {
		n++
		return fmt.Sprintf("n%d.%s.%s.%s.%s", n, label, label, label, end)
	}
	for range 20 {
		h.connect(name("internal"), nil) // refused by its name
		h.dialer.setMode("fail")
		if _, _, answer := h.connect(name("com"), nil); answer != refusal(502, "Bad Gateway") {
			t.Fatalf("answer %q", answer)
		}
		h.dialer.setMode("upstream")
		_, r, answer := h.connect(name("com"), helloFor(unlisted))
		if answer != ok200() {
			t.Fatalf("answer %q", answer)
		}
		expectClosed(t, r)
	}
	h.stop()
	lines := h.log.all()
	if len(lines) != defaultRefusalLines+1 || lines[defaultRefusalLines] != fmt.Sprintf("refused-held count=%d%s", n-defaultRefusalLines, byTest) {
		t.Errorf("%d lines for %d connections: %q", len(lines), n, lines)
	}
	for _, l := range lines {
		if !journalLine.MatchString(l) {
			t.Errorf("journal line %q", l)
		}
	}
}

// oldAddress reads h as the C library's inet_aton does: one to four parts,
// each decimal, octal or hex, the last one filling the bytes that are left.
func oldAddress(h string) bool {
	parts := strings.Split(strings.TrimSuffix(h, "."), ".")
	if len(parts) > 4 {
		return false
	}
	for _, p := range parts {
		digits, base := p, 10
		if len(p) > 1 && p[0] == '0' {
			digits, base = p[1:], 8
			if p[1] == 'x' || p[1] == 'X' {
				digits, base = p[2:], 16
			}
		}
		if _, err := strconv.ParseUint(digits, base, 32); err != nil {
			return false
		}
	}
	return true
}

// FuzzPublicName holds what a name that AnyName lets pass must be.
func FuzzPublicName(f *testing.F) {
	for _, s := range []string{unlisted, "0x7f.0x0.0x0.0x1", "127.0.0.0x1", "1.0x", "0177.1", "a.localhost", "A.com", "a.com.", "::1", "a\n.com", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, h string) {
		if !publicName(h) {
			return
		}
		if _, err := netip.ParseAddr(h); err == nil || oldAddress(h) {
			t.Fatalf("%q is an address", h)
		}
		if !regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`).MatchString(h) || len(h) > 253 {
			t.Fatalf("%q is not canonical", h)
		}
		if regexp.MustCompile(`\.(localhost|local|internal|arpa|invalid|test|onion)$`).MatchString(h) {
			t.Fatalf("%q is special", h)
		}
	})
}
