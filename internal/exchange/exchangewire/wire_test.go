package exchangewire

import (
	"bytes"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/exchange/sandboxplan"
)

// TestWireLines holds that every form round-trips and that the limits of the
// number and of the line are where the package says.
func TestWireLines(t *testing.T) {
	hellos := []struct {
		h    Hello
		line string
	}{
		{Hello{Measure, "ataniq", "coder"}, "ataniq-exchange 1 measure ataniq coder\n"},
		{Hello{Pack, "p", "r"}, "ataniq-exchange 1 pack p r\n"},
		{Hello{Pack, "a-b-0", "x9"}, "ataniq-exchange 1 pack a-b-0 x9\n"},
	}
	for _, tc := range hellos {
		got, err := FormatHello(tc.h)
		if err != nil || string(got) != tc.line {
			t.Errorf("FormatHello(%+v) = %q, %v; want %q", tc.h, got, err, tc.line)
		}
		back, err := ParseHello([]byte(tc.line))
		if err != nil || back != tc.h {
			t.Errorf("ParseHello(%q) = %+v, %v; want %+v", tc.line, back, err, tc.h)
		}
	}

	answers := []struct {
		a    Answer
		line string
	}{
		{Answer{Kind: KindOK}, "ataniq-exchange 1 ok\n"},
		{Answer{Kind: KindSize, Size: 0}, "ataniq-exchange 1 size 0\n"},
		{Answer{Kind: KindSize, Size: 1}, "ataniq-exchange 1 size 1\n"},
		{Answer{Kind: KindSize, Size: 1234567}, "ataniq-exchange 1 size 1234567\n"},
		{Answer{Kind: KindSize, Size: 999999999999999999}, "ataniq-exchange 1 size 999999999999999999\n"},
	}
	for _, c := range ServeCodes() {
		answers = append(answers, struct {
			a    Answer
			line string
		}{Answer{Kind: KindRefused, Code: c}, "ataniq-exchange 1 refused " + string(c) + "\n"})
	}
	for _, tc := range answers {
		got, err := FormatAnswer(tc.a)
		if err != nil || string(got) != tc.line {
			t.Errorf("FormatAnswer(%+v) = %q, %v; want %q", tc.a, got, err, tc.line)
		}
		back, err := ParseAnswer([]byte(tc.line))
		if err != nil || back != tc.a {
			t.Errorf("ParseAnswer(%q) = %+v, %v; want %+v", tc.line, back, err, tc.a)
		}
	}

	t.Run("the number", func(t *testing.T) {
		if MaxSizeDigits != sandboxplan.MaxMeasureDigits || MaxSizeDigits >= len(strconv.FormatInt(math.MaxInt64, 10)) {
			t.Fatalf("MaxSizeDigits is %d, the measure parser reads %d", MaxSizeDigits, sandboxplan.MaxMeasureDigits)
		}
		// The largest size of the line is one the measure parser reads.
		line, err := FormatAnswer(Answer{Kind: KindSize, Size: 999999999999999999})
		if err != nil {
			t.Fatal(err)
		}
		if n, err := sandboxplan.ParseMeasure([]byte(strings.Fields(string(line))[3] + "\n")); err != nil || n != 999999999999999999 {
			t.Errorf("the measure parser reads %d, %v", n, err)
		}
		for _, n := range []int64{1000000000000000000, math.MaxInt64} {
			if _, err := FormatAnswer(Answer{Kind: KindSize, Size: n}); !errors.Is(err, ErrLine) {
				t.Errorf("FormatAnswer of the size %d: %v", n, err)
			}
		}
		for _, n := range []string{
			"",                     // no number
			"-1",                   // a sign
			"+1",                   // a sign
			"01",                   // a leading zero
			"00",                   // a leading zero
			"1000000000000000000",  // 19 digits
			"9223372036854775807",  // 19 digits, the largest int64
			"9223372036854775808",  // 19 digits past int64
			"9999999999999999999",  // 19 digits past int64
			"10000000000000000000", // 20 digits
			"1e3",                  // not decimal
			"0x10",                 // not decimal
			"1 2",                  // two words
			"１",                    // a digit outside ASCII
		} {
			line := "ataniq-exchange 1 size " + n + "\n"
			if a, err := ParseAnswer([]byte(line)); !errors.Is(err, ErrLine) {
				t.Errorf("ParseAnswer(%q) = %+v, %v; want ErrLine", line, a, err)
			}
		}
		if _, err := FormatAnswer(Answer{Kind: KindSize, Size: -1}); !errors.Is(err, ErrLine) {
			t.Errorf("FormatAnswer of a negative size: %v", err)
		}
	})

	t.Run("the line", func(t *testing.T) {
		// The longest names that the name rule allows fit, in both modes.
		p := strings.Repeat("p", 63)
		r := strings.Repeat("r", 63)
		for _, m := range []Mode{Measure, Pack} {
			line, err := FormatHello(Hello{m, p, r})
			if err != nil || len(line) > MaxLine {
				t.Fatalf("FormatHello with the longest names = %d bytes, %v", len(line), err)
			}
			if h, err := ParseHello(line); err != nil || h != (Hello{m, p, r}) {
				t.Errorf("ParseHello with the longest names: %+v, %v", h, err)
			}
		}
		// A line of MaxLine bytes is read, one more byte is refused.
		full := "ataniq-exchange 2 " + strings.Repeat("x", MaxLine-len("ataniq-exchange 2 \n")) + "\n"
		if len(full) != MaxLine {
			t.Fatalf("the line is %d bytes", len(full))
		}
		if _, err := ParseHello([]byte(full)); !errors.Is(err, ErrVersion) {
			t.Errorf("ParseHello of %d bytes: %v, want ErrVersion", len(full), err)
		}
		over := "ataniq-exchange 2 x" + full[len("ataniq-exchange 2 "):]
		if len(over) != MaxLine+1 {
			t.Fatalf("the long line is %d bytes", len(over))
		}
		if _, err := ParseHello([]byte(over)); !errors.Is(err, ErrLine) {
			t.Errorf("ParseHello past the limit: %v", err)
		}
		if _, err := ParseAnswer([]byte(over)); !errors.Is(err, ErrLine) {
			t.Errorf("ParseAnswer past the limit: %v", err)
		}
		// A name that the name rule refuses is refused both ways.
		for _, h := range []Hello{
			{Measure, "", "r"}, {Measure, "p", ""}, {Measure, "P", "r"}, {Measure, "-p", "r"},
			{Measure, "p q", "r"}, {Measure, strings.Repeat("p", 64), "r"}, {"other", "p", "r"}, {"", "p", "r"},
		} {
			if _, err := FormatHello(h); !errors.Is(err, ErrLine) {
				t.Errorf("FormatHello(%+v): %v", h, err)
			}
			line := "ataniq-exchange 1 " + string(h.Mode) + " " + h.Project + " " + h.Role + "\n"
			if _, err := ParseHello([]byte(line)); !errors.Is(err, ErrLine) {
				t.Errorf("ParseHello(%q): %v", line, err)
			}
		}
	})

	t.Run("ReadLine", func(t *testing.T) {
		r := strings.NewReader("ataniq-exchange 1 ok\nGIT-STREAM")
		line, err := ReadLine(r)
		if err != nil || string(line) != "ataniq-exchange 1 ok\n" {
			t.Fatalf("ReadLine = %q, %v", line, err)
		}
		rest, _ := io.ReadAll(r)
		if string(rest) != "GIT-STREAM" {
			t.Errorf("ReadLine took bytes past the newline: the rest is %q", rest)
		}
		exact := strings.Repeat("x", MaxLine-1) + "\n"
		if line, err := ReadLine(strings.NewReader(exact)); err != nil || string(line) != exact {
			t.Errorf("a line of MaxLine bytes: %d bytes, %v", len(line), err)
		}
		over := strings.Repeat("x", MaxLine) + "\n"
		r = strings.NewReader(over)
		if line, err := ReadLine(r); !errors.Is(err, ErrTooLong) || len(line) != MaxLine {
			t.Errorf("a line of MaxLine+1 bytes: %d bytes, %v", len(line), err)
		}
		if r.Len() != 1 {
			t.Errorf("ReadLine read past MaxLine bytes: %d left", r.Len())
		}
		if line, err := ReadLine(strings.NewReader("part")); err != io.EOF || string(line) != "part" {
			t.Errorf("an unfinished line = %q, %v", line, err)
		}
		if line, err := ReadLine(strings.NewReader("")); err != io.EOF || len(line) != 0 {
			t.Errorf("nothing = %q, %v", line, err)
		}
	})
}

// TestWireClosedCodes holds that the parsers refuse every code outside the
// lists and every line outside the forms.
func TestWireClosedCodes(t *testing.T) {
	if len(ServeCodes()) != 11 || len(LauncherCodes()) != 6 {
		t.Fatalf("the lists hold %d and %d codes", len(ServeCodes()), len(LauncherCodes()))
	}
	for _, c := range ServeCodes() {
		if IsLauncherCode(c) {
			t.Errorf("%q is on both lists", c)
		}
	}
	// The lists are copies.
	ServeCodes()[0] = "changed"
	if !IsServeCode(CodeVersion) || IsServeCode("changed") {
		t.Error("ServeCodes returned the list itself")
	}

	answers := map[string]string{
		"an unknown code":                      "ataniq-exchange 1 refused unknown\n",
		"an empty code":                        "ataniq-exchange 1 refused \n",
		"a code in capitals":                   "ataniq-exchange 1 refused GIT\n",
		"trailing bytes after ok":              "ataniq-exchange 1 ok x\n",
		"trailing bytes after a code":          "ataniq-exchange 1 refused git x\n",
		"trailing bytes after the size":        "ataniq-exchange 1 size 12 x\n",
		"a trailing space":                     "ataniq-exchange 1 ok \n",
		"two spaces":                           "ataniq-exchange 1  ok\n",
		"a missing newline":                    "ataniq-exchange 1 ok",
		"a carriage return":                    "ataniq-exchange 1 ok\r\n",
		"two lines":                            "ataniq-exchange 1 ok\nataniq-exchange 1 ok\n",
		"a NUL byte in the code":               "ataniq-exchange 1 refused git\x00\n",
		"a NUL byte at the end":                "ataniq-exchange 1 ok\x00\n",
		"a NUL byte in the number":             "ataniq-exchange 1 size 1\x002\n",
		"a hello where an answer belongs":      "ataniq-exchange 1 pack p r\n",
		"another first word":                   "ataniq-exchange2 1 ok\n",
		"no protocol number":                   "ataniq-exchange ok\n",
		"nothing":                              "",
		"only a newline":                       "\n",
		"a refusal without a code":             "ataniq-exchange 1 refused\n",
		"free text":                            "fatal: something went wrong\n",
		"the protocol number with a leading 0": "ataniq-exchange 01 ok\n",
	}
	for _, c := range LauncherCodes() {
		answers["the launcher code "+string(c)] = "ataniq-exchange 1 refused " + string(c) + "\n"
	}
	for name, line := range answers {
		if a, err := ParseAnswer([]byte(line)); !errors.Is(err, ErrLine) {
			t.Errorf("%s: ParseAnswer(%q) = %+v, %v; want ErrLine", name, line, a, err)
		}
	}
	for _, c := range LauncherCodes() {
		if _, err := FormatAnswer(Answer{Kind: KindRefused, Code: c}); !errors.Is(err, ErrLine) {
			t.Errorf("FormatAnswer wrote the launcher code %q: %v", c, err)
		}
	}
	for _, a := range []Answer{
		{}, {Kind: 9}, {Kind: KindRefused, Code: "unknown"}, {Kind: KindRefused},
		{Kind: KindOK, Size: 1}, {Kind: KindOK, Code: CodeGit}, {Kind: KindSize, Code: CodeGit}, {Kind: KindRefused, Code: CodeGit, Size: 3},
	} {
		if line, err := FormatAnswer(a); !errors.Is(err, ErrLine) {
			t.Errorf("FormatAnswer(%+v) = %q, %v; want ErrLine", a, line, err)
		}
	}

	hellos := map[string]string{
		"trailing bytes":     "ataniq-exchange 1 pack p r x\n",
		"a missing newline":  "ataniq-exchange 1 pack p r",
		"a NUL byte":         "ataniq-exchange 1 pack p\x00 r\n",
		"a missing role":     "ataniq-exchange 1 pack p\n",
		"an answer":          "ataniq-exchange 1 ok\n",
		"a carriage return":  "ataniq-exchange 1 pack p r\r\n",
		"a tab":              "ataniq-exchange 1 pack\tp r\n",
		"another first word": "git-upload-pack 1 pack p r\n",
	}
	for name, line := range hellos {
		if h, err := ParseHello([]byte(line)); !errors.Is(err, ErrLine) {
			t.Errorf("%s: ParseHello(%q) = %+v, %v; want ErrLine", name, line, h, err)
		}
	}

	// Another protocol number is its own error, on both sides.
	for _, line := range []string{"ataniq-exchange 2 pack p r\n", "ataniq-exchange 0 ok\n", "ataniq-exchange 123456789 anything at all\n"} {
		if _, err := ParseHello([]byte(line)); !errors.Is(err, ErrVersion) {
			t.Errorf("ParseHello(%q): %v, want ErrVersion", line, err)
		}
		if _, err := ParseAnswer([]byte(line)); !errors.Is(err, ErrVersion) {
			t.Errorf("ParseAnswer(%q): %v, want ErrVersion", line, err)
		}
	}
	// A number that is not one, or another number past the line limit, is
	// not a version: it is a line outside the forms.
	for _, line := range []string{"ataniq-exchange x pack p r\n", "ataniq-exchange -1 pack p r\n", "ataniq-exchange 2 " + strings.Repeat("x", MaxLine) + "\n", "ataniq-exchange 2"} {
		if _, err := ParseHello([]byte(line)); !errors.Is(err, ErrLine) {
			t.Errorf("ParseHello(%q): %v, want ErrLine", line, err)
		}
	}
}

// FuzzParse holds that the parsers never accept a line that their formatter
// would not write back byte for byte, and that a parsed refusal carries a
// serving code.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"ataniq-exchange 1 measure ataniq coder\n",
		"ataniq-exchange 1 pack p r\n",
		"ataniq-exchange 1 ok\n",
		"ataniq-exchange 1 size 0\n",
		"ataniq-exchange 1 size 999999999999999999\n",
		"ataniq-exchange 1 size 9223372036854775807\n",
		"ataniq-exchange 1 refused hostile-tree\n",
		"ataniq-exchange 1 refused idle\n",
		"ataniq-exchange 2 ok\n",
		"ataniq-exchange 1 ok\x00\n",
		"ataniq-exchange 1 ok",
		"",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, line []byte) {
		in := bytes.Clone(line)
		if h, err := ParseHello(line); err == nil {
			out, ferr := FormatHello(h)
			if ferr != nil || !bytes.Equal(out, in) {
				t.Fatalf("ParseHello(%q) = %+v, which formats to %q, %v", in, h, out, ferr)
			}
		} else if !errors.Is(err, ErrLine) && !errors.Is(err, ErrVersion) {
			t.Fatalf("ParseHello(%q): %v", in, err)
		}
		if a, err := ParseAnswer(line); err == nil {
			out, ferr := FormatAnswer(a)
			if ferr != nil || !bytes.Equal(out, in) {
				t.Fatalf("ParseAnswer(%q) = %+v, which formats to %q, %v", in, a, out, ferr)
			}
			if a.Kind == KindRefused && !IsServeCode(a.Code) {
				t.Fatalf("ParseAnswer(%q) gave the code %q", in, a.Code)
			}
		} else if !errors.Is(err, ErrLine) && !errors.Is(err, ErrVersion) {
			t.Fatalf("ParseAnswer(%q): %v", in, err)
		}
		if !bytes.Equal(line, in) {
			t.Fatal("a parser changed its input")
		}
	})
}
