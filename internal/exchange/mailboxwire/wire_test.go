package mailboxwire

import (
	"slices"
	"strings"
	"testing"

	"ataniq/internal/exchange/exchangewire"
)

var (
	nonce = strings.Repeat("0a", 16)
	hash  = strings.Repeat("0b", 32)
)

func helloLine(words ...string) string { return "ataniq-mail 1 " + strings.Join(words, " ") + "\n" }

func TestHello(t *testing.T) {
	long := strings.Repeat("p", 63)
	for _, h := range []Hello{
		{"p", "r", KindResult, nonce, 0, hash},
		{"p", "r", KindLog, nonce, 16384, hash},
		{long, long, KindLetter, nonce, 9_999_999, hash},
	} {
		line, err := FormatHello(h)
		if err != nil {
			t.Fatalf("%+v: %v", h, err)
		}
		if got, err := ParseHello(line); err != nil || got != h {
			t.Errorf("%q parsed to %+v, %v", line, got, err)
		}
	}
	if line, _ := FormatHello(Hello{"p", "r", KindLog, nonce, 7, hash}); string(line) != helloLine("p", "r", "log", nonce, "7", hash) {
		t.Errorf("the line is %q", line)
	}
	for _, h := range []Hello{
		{}, {"P", "r", KindLog, nonce, 1, hash}, {"p", "", KindLog, nonce, 1, hash}, {"p", "r", "mail", nonce, 1, hash},
		{"p", "r", KindLog, nonce[1:], 1, hash}, {"p", "r", KindLog, strings.ToUpper(nonce), 1, hash},
		{"p", "r", KindLog, nonce, -1, hash}, {"p", "r", KindLog, nonce, 10_000_000, hash}, {"p", "r", KindLog, nonce, 1, hash + "0"},
	} {
		if line, err := FormatHello(h); err != ErrLine {
			t.Errorf("%+v was written as %q, %v", h, line, err)
		}
	}
}

func TestHelloRefusals(t *testing.T) {
	good := helloLine("p", "r", "log", nonce, "7", hash)
	for name, line := range map[string]string{
		"nothing":           "",
		"no newline":        strings.TrimSuffix(good, "\n"),
		"two lines":         good + good,
		"a word more":       helloLine("p", "r", "log", nonce, "7", hash, "x"),
		"a word less":       helloLine("p", "r", "log", nonce, "7"),
		"two spaces":        strings.Replace(good, " r ", "  r ", 1),
		"a tab":             strings.Replace(good, " r ", "\tr ", 1),
		"a carriage return": strings.Replace(good, "\n", "\r\n", 1),
		"a NUL":             strings.Replace(good, " r ", " r\x00 ", 1),
		"another kind":      helloLine("p", "r", "file", nonce, "7", hash),
		"a name with ..":    helloLine("..", "r", "log", nonce, "7", hash),
		"a size with zero":  helloLine("p", "r", "log", nonce, "07", hash),
		"a size with sign":  helloLine("p", "r", "log", nonce, "+7", hash),
		"a long size":       helloLine("p", "r", "log", nonce, "12345678", hash),
		"upper-case nonce":  helloLine("p", "r", "log", strings.ToUpper(nonce), "7", hash),
		"a short hash":      helloLine("p", "r", "log", nonce, "7", hash[2:]),
		"an answer":         "ataniq-mail 1 delivered 00000001\n",
	} {
		if h, err := ParseHello([]byte(line)); err != ErrLine {
			t.Errorf("%s: %+v, %v", name, h, err)
		}
	}
	if _, err := ParseHello([]byte(strings.Replace(good, " 1 ", " 2 ", 1))); err != ErrVersion {
		t.Errorf("another number: %v", err)
	}
}

// TestTheTwoProtocolsAreApart: a hello and an answer of the commit exchange
// are no line here, and the other way round.
func TestTheTwoProtocolsAreApart(t *testing.T) {
	theirs, err := exchangewire.FormatHello(exchangewire.Hello{Mode: exchangewire.Pack, Project: "p", Role: "r"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseHello(theirs); err != ErrLine {
		t.Errorf("a hello of the exchange: %v", err)
	}
	if _, err := ParseAnswer([]byte("ataniq-exchange 1 refused view\n")); err != ErrLine {
		t.Errorf("an answer of the exchange: %v", err)
	}
	ours, err := FormatHello(Hello{"p", "r", KindLog, nonce, 7, hash})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exchangewire.ParseHello(ours); err != exchangewire.ErrLine {
		t.Errorf("our hello at the exchange: %v", err)
	}
	if _, err := exchangewire.ParseAnswer([]byte("ataniq-mail 1 refused view\n")); err != exchangewire.ErrLine {
		t.Errorf("our answer at the exchange: %v", err)
	}
}

func TestAnswer(t *testing.T) {
	for want, a := range map[string]Answer{
		"ataniq-mail 1 delivered 00000001\n": {Number: 1},
		"ataniq-mail 1 delivered 99999999\n": {Number: MaxNumber},
		"ataniq-mail 1 refused odd-folder\n": {Code: CodeOddFolder},
	} {
		line, err := FormatAnswer(a)
		if err != nil || string(line) != want {
			t.Errorf("%+v is written %q, %v", a, line, err)
		}
		if got, err := ParseAnswer(line); err != nil || got != a {
			t.Errorf("%q parsed to %+v, %v", line, got, err)
		}
	}
	for _, a := range []Answer{{}, {Number: -1}, {Number: MaxNumber + 1}, {Number: 1, Code: CodeFull}, {Code: "x"}, {Code: CodeReply}} {
		if line, err := FormatAnswer(a); err != ErrLine {
			t.Errorf("%+v was written %q, %v", a, line, err)
		}
	}
	for _, line := range []string{
		"", "ok\n", "ataniq-mail 1 delivered\n", "ataniq-mail 1 delivered 1\n", "ataniq-mail 1 delivered 00000000\n",
		"ataniq-mail 1 delivered 000000001\n", "ataniq-mail 1 delivered 0000001a\n", "ataniq-mail 1 delivered 00000001 x\n",
		"ataniq-mail 1 refused\n", "ataniq-mail 1 refused nothing\n", "ataniq-mail 1 refused reply\n", "ataniq-mail 1 size 5\n",
	} {
		if a, err := ParseAnswer([]byte(line)); err != ErrLine {
			t.Errorf("%q parsed to %+v, %v", line, a, err)
		}
	}
	if _, err := ParseAnswer([]byte("ataniq-mail 3 delivered 00000001\n")); err != ErrVersion {
		t.Errorf("another number: %v", err)
	}
}

func TestClosedLists(t *testing.T) {
	all := append(ServeCodes(), CallerCodes()...)
	for i, c := range all {
		if slices.Contains(all[:i], c) {
			t.Errorf("%s is there twice", c)
		}
		if strings.Trim(string(c), "abcdefghijklmnopqrstuvwxyz-") != "" || c == "" {
			t.Errorf("%q is no word", c)
		}
	}
	ServeCodes()[0] = "changed"
	if !IsServeCode(CodeAccount) || IsServeCode("changed") {
		t.Error("the list can be changed from outside")
	}
	if MaxBody(KindResult) != 4096 || MaxBody(KindLog) != 16384 || MaxBody(KindLetter) != 65536 || MaxBody("x") != 0 {
		t.Error("the limits of the kinds changed")
	}
}
