package clientapi

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The values of the tests are made up: the digest is not the digest of any
// waiver and the words are not read from it.
const (
	devDigest = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	devWords  = "acorn almond anchor anvil apple arrow aspen atlas"
)

func devValue() DevLaunch {
	return DevLaunch{
		WaiverSHA256: devDigest,
		Words:        devWords,
		NotAfter:     time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC),
		Epoch:        3,
		Projects:     []string{"alpha", "beta-2"},
	}
}

const devGolden = `{"waiver_sha256":"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",` +
	`"words":"acorn almond anchor anvil apple arrow aspen atlas",` +
	`"not_after":"2026-01-08T00:00:00Z","epoch":3,"projects":["alpha","beta-2"]}`

// devHandler is a Handler whose results the test chooses.
type devHandler struct {
	hello  *DevLaunch
	status *DevLaunch
}

func (h *devHandler) Hello(context.Context) HelloResult {
	return HelloResult{Version: "0.0.0-dev", DevLaunch: h.hello}
}

func (h *devHandler) Status(context.Context) (StatusResult, error) {
	return StatusResult{Leads: []LeadStatus{}, DevLaunch: h.status}, nil
}

// devMember is one member of the object a case builds: its name and its JSON
// text.
type devMember struct{ name, raw string }

func devMembers() []devMember {
	return []devMember{
		{"waiver_sha256", `"` + devDigest + `"`},
		{"words", `"` + devWords + `"`},
		{"not_after", `"2026-01-08T00:00:00Z"`},
		{"epoch", `3`},
		{"projects", `["alpha","beta-2"]`},
	}
}

func devObject(ms []devMember) string {
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = strconv.Quote(m.name) + ":" + m.raw
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// devWith replaces the JSON text of one member.
func devWith(name, raw string) string {
	ms := devMembers()
	for i := range ms {
		if ms[i].name == name {
			ms[i].raw = raw
		}
	}
	return devObject(ms)
}

// devWithout drops one member.
func devWithout(name string) string {
	var out []devMember
	for _, m := range devMembers() {
		if m.name != name {
			out = append(out, m)
		}
	}
	return devObject(out)
}

func devPlus(m devMember) string { return devObject(append(devMembers(), m)) }

func devQuoted(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func devNames(n int) string {
	names := make([]string, n)
	for i := range names {
		names[i] = "p" + strconv.Itoa(1000+i)
	}
	b, _ := json.Marshal(names)
	return string(b)
}

func inHello(member string) string {
	return `{"protocols":["ataniq.client/1"],"limits":{"max_request_bytes":1,"max_response_bytes":1,"idle_timeout_seconds":1,"max_connections":1},` +
		`"operations":["hello","status"],"mutations":false,"version":"0.0.0-dev","dev_launch":` + member + `}`
}

func inStatus(member string) string {
	return `{"daemon":{"pid":1,"started_at":"2026-01-01T00:00:00Z","registry_revision":1,"boot_id":"b","last_reconcile_completed":true,"last_reconcile_at":null},` +
		`"leads":[],"dev_launch":` + member + `}`
}

func TestDevLaunchWire(t *testing.T) {
	t.Run("RoundTrip", func(t *testing.T) {
		v := devValue()
		if err := v.Validate(); err != nil {
			t.Fatalf("a full value is refused: %v", err)
		}
		b, err := json.Marshal(v)
		if err != nil || string(b) != devGolden {
			t.Fatalf("marshal: %s %v\nwant %s", b, err, devGolden)
		}
		var back DevLaunch
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatal(err)
		}
		if back.WaiverSHA256 != v.WaiverSHA256 || back.Words != v.Words || !back.NotAfter.Equal(v.NotAfter) ||
			back.NotAfter.Location() != time.UTC || back.NotAfter.Nanosecond() != 0 ||
			back.Epoch != v.Epoch || !slices.Equal(back.Projects, v.Projects) {
			t.Errorf("round trip: %+v, want %+v", back, v)
		}

		hello := HelloResult{Protocols: []string{Protocol}, Operations: []string{OpHello, OpStatus}, Version: "0.0.0-dev", DevLaunch: &v}
		hb, err := json.Marshal(hello)
		if err != nil || !strings.HasSuffix(string(hb), `,"dev_launch":`+devGolden+`}`) {
			t.Fatalf("hello: %s %v", hb, err)
		}
		var hback HelloResult
		if err := json.Unmarshal(hb, &hback); err != nil || hback.DevLaunch == nil || hback.DevLaunch.Epoch != 3 ||
			!slices.Equal(hback.DevLaunch.Projects, v.Projects) {
			t.Errorf("hello round trip: %+v %v", hback.DevLaunch, err)
		}
		status := StatusResult{Leads: []LeadStatus{}, DevLaunch: &v}
		sb, err := json.Marshal(status)
		if err != nil || !strings.HasSuffix(string(sb), `,"dev_launch":`+devGolden+`}`) {
			t.Fatalf("status: %s %v", sb, err)
		}
		var sback StatusResult
		if err := json.Unmarshal(sb, &sback); err != nil || sback.DevLaunch == nil || sback.DevLaunch.Words != devWords {
			t.Errorf("status round trip: %+v %v", sback.DevLaunch, err)
		}

		c := v.Clone()
		if c == &v || c.WaiverSHA256 != v.WaiverSHA256 || !slices.Equal(c.Projects, v.Projects) {
			t.Fatalf("clone: %+v", c)
		}
		c.Projects[0] = "changed"
		if v.Projects[0] != "alpha" {
			t.Error("the clone shares its projects with the original")
		}
		var none *DevLaunch
		if none.Clone() != nil {
			t.Error("the clone of nil is not nil")
		}
	})

	t.Run("AbsentByDefault", func(t *testing.T) {
		// The result object of the example hello line of docs/lead-daemon.md.
		const docHello = `{"protocols":["ataniq.client/1"],"limits":{"max_request_bytes":65536,"max_response_bytes":1048576,"idle_timeout_seconds":30,"max_connections":32},"operations":["hello","status"],"mutations":false,"version":"0.0.0-dev"}`
		hello := HelloResult{
			Protocols:  []string{Protocol},
			Limits:     Limits{MaxRequestBytes: 65536, MaxResponseBytes: 1048576, IdleTimeoutSeconds: 30, MaxConnections: 32},
			Operations: []string{OpHello, OpStatus},
			Version:    "0.0.0-dev",
		}
		b, err := json.Marshal(hello)
		if err != nil || string(b) != docHello {
			t.Errorf("hello: %s %v\nwant %s", b, err, docHello)
		}
		sb, err := json.Marshal(StatusResult{Leads: []LeadStatus{}})
		if err != nil || strings.Contains(string(sb), "dev_launch") {
			t.Errorf("status: %s %v", sb, err)
		}

		// A plain decode of the result type, which is all this checks: a null
		// member drops the banner there. The client refuses a null on the
		// wire (TestDevLaunchMemberOnTheWholeResult), so none reaches it.
		for name, doc := range map[string]string{
			"absent": docHello,
			"null":   inHello("null"),
		} {
			var h HelloResult
			if err := json.Unmarshal([]byte(doc), &h); err != nil || h.DevLaunch != nil {
				t.Errorf("hello %s: %+v %v", name, h.DevLaunch, err)
			}
		}
		for name, doc := range map[string]string{
			"absent": inStatus("null")[:strings.Index(inStatus("null"), `,"dev_launch"`)] + `}`,
			"null":   inStatus("null"),
		} {
			var s StatusResult
			if err := json.Unmarshal([]byte(doc), &s); err != nil || s.DevLaunch != nil {
				t.Errorf("status %s: %+v %v", name, s.DevLaunch, err)
			}
		}
	})

	t.Run("StrictDecode", func(t *testing.T) {
		type refused struct {
			name string
			doc  string
			bad  string // text of the bad value the error must not repeat
		}
		var cases []refused
		add := func(name, doc, bad string) { cases = append(cases, refused{name, doc, bad}) }

		add("unknown member", devPlus(devMember{"extra", `1`}), "extra")
		for _, m := range devMembers() {
			add("missing "+m.name, devWithout(m.name), "")
			add("null "+m.name, devWith(m.name, `null`), "")
			add("repeated "+m.name, devPlus(m), "")
		}
		add("key in another case", strings.Replace(devWith("epoch", `3`), `"epoch"`, `"Epoch"`, 1), "Epoch")
		add("both cases of a key", devPlus(devMember{"Epoch", `3`}), "Epoch")
		add("key all upper case", strings.Replace(devWith("words", `"`+devWords+`"`), `"words"`, `"WORDS"`, 1), "WORDS")
		add("not an object", `[]`, "")
		add("a string", `"x"`, "")
		add("an empty object", `{}`, "")

		for name, raw := range map[string]string{
			"waiver_sha256 a number":  `5`,
			"words an array":          `["a"]`,
			"not_after a number":      `5`,
			"epoch a string":          `"3"`,
			"epoch a bool":            `true`,
			"epoch an object":         `{}`,
			"projects a string":       `"alpha"`,
			"projects an object":      `{}`,
			"projects a number":       `1`,
			"projects holds a number": `[1]`,
			"projects holds null":     `[null]`,
			"projects holds an array": `[["a"]]`,
		} {
			member, _, _ := strings.Cut(name, " ")
			add("wrong type: "+name, devWith(member, raw), "")
		}

		upper := strings.ToUpper(devDigest)
		for name, d := range map[string]string{
			"digest upper case": strings.Replace(devDigest, "aabbccddeeff00", "AABBCCDDEEFF00", 1),
			"digest all upper":  upper,
			"digest 63 hex":     devDigest[:63],
			"digest 65 hex":     devDigest + "0",
			"digest not hex":    "g" + devDigest[1:],
			"digest empty":      "",
		} {
			add(name, devWith("waiver_sha256", devQuoted(d)), d)
		}

		words := strings.Fields(devWords)
		for name, w := range map[string]string{
			"seven words":      strings.Join(words[:7], " "),
			"nine words":       devWords + " birch",
			"double space":     strings.Replace(devWords, "acorn almond", "acorn  almond", 1),
			"leading space":    " " + devWords,
			"trailing space":   devWords + " ",
			"upper case":       strings.Replace(devWords, "acorn", "Acorn", 1),
			"a digit":          strings.Replace(devWords, "acorn", "acorn1", 1),
			"a 17-byte word":   strings.Replace(devWords, "acorn", strings.Repeat("q", 17), 1),
			"a tab":            strings.Replace(devWords, "acorn almond", "acorn\talmond", 1),
			"a newline":        strings.Replace(devWords, "acorn almond", "acorn\nalmond", 1),
			"a hyphen":         strings.Replace(devWords, "acorn", "ac-orn", 1),
			"a non-ASCII word": strings.Replace(devWords, "acorn", "acorné", 1),
			"empty":            "",
		} {
			add("words "+name, devWith("words", devQuoted(w)), w)
		}

		for name, v := range map[string]string{
			"offset":          "2026-01-08T00:00:00+00:00",
			"offset east":     "2026-01-08T02:00:00+02:00",
			"fraction":        "2026-01-08T00:00:00.5Z",
			"zero fraction":   "2026-01-08T00:00:00.000Z",
			"date only":       "2026-01-08",
			"lower-case z":    "2026-01-08T00:00:00z",
			"zero date":       "0000-00-00T00:00:00Z",
			"space for T":     "2026-01-08 00:00:00Z",
			"no zone":         "2026-01-08T00:00:00",
			"leading space":   " 2026-01-08T00:00:00Z",
			"trailing space":  "2026-01-08T00:00:00Z ",
			"hour 24":         "2026-01-08T24:00:00Z",
			"month 13":        "2026-13-08T00:00:00Z",
			"day 31 of april": "2026-04-31T00:00:00Z",
			"empty":           "",
		} {
			add("not_after "+name, devWith("not_after", devQuoted(v)), v)
		}

		for name, raw := range map[string]string{
			"zero":              `0`,
			"minus one":         `-1`,
			"a fraction":        `1.5`,
			"an exponent":       `1e0`,
			"a whole exponent":  `3e0`,
			"a zero fraction":   `3.0`,
			"a string":          `"3"`,
			"too large":         `18446744073709551616`,
			"an explicit plus":  `+3`,
			"a leading zero":    `03`,
			"a negative zero":   `-0`,
			"hex":               `0x3`,
			"a very long digit": strings.Repeat("9", 40),
		} {
			add("epoch "+name, devWith("epoch", raw), "")
		}

		b64 := strings.Repeat("a", 64)
		for name, raw := range map[string]string{
			"empty":               `[]`,
			"unsorted":            `["beta","alpha"]`,
			"a duplicate":         `["alpha","alpha"]`,
			"upper case":          `["Alpha"]`,
			"leading hyphen":      `["-alpha"]`,
			"trailing hyphen":     `["alpha-"]`,
			"64 bytes":            `["` + b64 + `"]`,
			"an empty name":       `[""]`,
			"a NUL":               `["a\u0000b"]`,
			"a slash":             `["a/b"]`,
			"a space":             `["a b"]`,
			"an underscore":       `["a_b"]`,
			"a non-ASCII letter":  `["café"]`,
			"a lone surrogate":    `["a\ud800b"]`,
			"65 entries":          devNames(65),
			"unsorted at the end": `["a","c","b"]`,
		} {
			add("projects "+name, devWith("projects", raw), "")
		}

		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				for target, doc := range map[string]string{
					"DevLaunch":    c.doc,
					"HelloResult":  inHello(c.doc),
					"StatusResult": inStatus(c.doc),
				} {
					var err error
					switch target {
					case "DevLaunch":
						var v DevLaunch
						err = json.Unmarshal([]byte(doc), &v)
					case "HelloResult":
						var v HelloResult
						err = json.Unmarshal([]byte(doc), &v)
						if err == nil && v.DevLaunch != nil {
							t.Errorf("%s: kept %+v", target, v.DevLaunch)
						}
					default:
						var v StatusResult
						err = json.Unmarshal([]byte(doc), &v)
						if err == nil && v.DevLaunch != nil {
							t.Errorf("%s: kept %+v", target, v.DevLaunch)
						}
					}
					if err == nil {
						t.Errorf("%s accepted %s", target, doc)
						continue
					}
					if c.bad != "" && strings.Contains(err.Error(), c.bad) {
						t.Errorf("%s: the error repeats the value: %v", target, err)
					}
				}
			})
		}

		// A decode that fails leaves the receiver as it was.
		keep := devValue()
		if err := json.Unmarshal([]byte(devWith("epoch", `0`)), &keep); err == nil || keep.Epoch != 3 {
			t.Errorf("a refused decode changed the receiver: %+v %v", keep, err)
		}

		// What the member accepts: the edges of every rule.
		ok := map[string]string{
			"64 projects":      devWith("projects", devNames(64)),
			"63-byte project":  devWith("projects", `["`+strings.Repeat("a", 63)+`"]`),
			"one letter":       devWith("projects", `["a"]`),
			"digits and dash":  devWith("projects", `["0-9","a-b-c"]`),
			"16-byte word":     devWith("words", devQuoted(strings.Replace(devWords, "acorn", strings.Repeat("q", 16), 1))),
			"one-byte word":    devWith("words", devQuoted(strings.Replace(devWords, "acorn", "q", 1))),
			"epoch large":      devWith("epoch", `18446744073709551615`),
			"white space":      " " + strings.Replace(devValueJSON(t), ",", " , ", 1) + " ",
			"unicode-escaped":  strings.Replace(devValueJSON(t), `"epoch"`, `"\u0065poch"`, 1),
			"a time far later": devWith("not_after", `"9999-12-31T23:59:59Z"`),
		}
		if !strings.Contains(ok["unicode-escaped"], `"\u0065poch"`) {
			t.Fatal("the unicode-escaped case holds no escape")
		}
		for name, doc := range ok {
			var v DevLaunch
			if err := json.Unmarshal([]byte(doc), &v); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}

		// Validate refuses each value the table can express in Go.
		bad := map[string]func(*DevLaunch){
			"digest upper":         func(v *DevLaunch) { v.WaiverSHA256 = strings.ToUpper(v.WaiverSHA256) },
			"digest 63":            func(v *DevLaunch) { v.WaiverSHA256 = v.WaiverSHA256[:63] },
			"digest 65":            func(v *DevLaunch) { v.WaiverSHA256 += "0" },
			"digest empty":         func(v *DevLaunch) { v.WaiverSHA256 = "" },
			"seven words":          func(v *DevLaunch) { v.Words = strings.Join(strings.Fields(v.Words)[:7], " ") },
			"nine words":           func(v *DevLaunch) { v.Words += " birch" },
			"double space":         func(v *DevLaunch) { v.Words = strings.Replace(v.Words, " ", "  ", 1) },
			"leading space":        func(v *DevLaunch) { v.Words = " " + v.Words },
			"trailing space":       func(v *DevLaunch) { v.Words += " " },
			"upper word":           func(v *DevLaunch) { v.Words = strings.Replace(v.Words, "acorn", "Acorn", 1) },
			"digit word":           func(v *DevLaunch) { v.Words = strings.Replace(v.Words, "acorn", "acorn1", 1) },
			"17-byte word":         func(v *DevLaunch) { v.Words = strings.Replace(v.Words, "acorn", strings.Repeat("q", 17), 1) },
			"tab":                  func(v *DevLaunch) { v.Words = strings.Replace(v.Words, " ", "\t", 1) },
			"words empty":          func(v *DevLaunch) { v.Words = "" },
			"year before 0":        func(v *DevLaunch) { v.NotAfter = time.Time{}.Add(-time.Hour * 24 * 366 * 5) },
			"time with offset":     func(v *DevLaunch) { v.NotAfter = v.NotAfter.In(time.FixedZone("x", 3600)) },
			"time with a fraction": func(v *DevLaunch) { v.NotAfter = v.NotAfter.Add(time.Nanosecond) },
			"time past year 9999": func(v *DevLaunch) {
				v.NotAfter = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
			},
			"epoch zero":      func(v *DevLaunch) { v.Epoch = 0 },
			"no projects":     func(v *DevLaunch) { v.Projects = nil },
			"empty projects":  func(v *DevLaunch) { v.Projects = []string{} },
			"unsorted":        func(v *DevLaunch) { v.Projects = []string{"b", "a"} },
			"duplicate":       func(v *DevLaunch) { v.Projects = []string{"a", "a"} },
			"upper project":   func(v *DevLaunch) { v.Projects = []string{"A"} },
			"leading hyphen":  func(v *DevLaunch) { v.Projects = []string{"-a"} },
			"trailing hyphen": func(v *DevLaunch) { v.Projects = []string{"a-"} },
			"64 bytes":        func(v *DevLaunch) { v.Projects = []string{strings.Repeat("a", 64)} },
			"empty name":      func(v *DevLaunch) { v.Projects = []string{""} },
			"NUL":             func(v *DevLaunch) { v.Projects = []string{"a\x00b"} },
			"65 entries": func(v *DevLaunch) {
				v.Projects = nil
				for i := 0; i < 65; i++ {
					v.Projects = append(v.Projects, "p"+strconv.Itoa(1000+i))
				}
			},
		}
		for name, mutate := range bad {
			v := devValue()
			mutate(&v)
			if err := v.Validate(); err == nil {
				t.Errorf("Validate accepted %s", name)
			} else if !strings.HasPrefix(err.Error(), "clientapi: dev_launch") {
				t.Errorf("%s: the error does not name the member: %v", name, err)
			}
			if _, err := json.Marshal(v); err == nil {
				t.Errorf("%s: marshalled alone", name)
			}
			if _, err := json.Marshal(HelloResult{DevLaunch: &v}); err == nil {
				t.Errorf("%s: a hello holding it marshalled", name)
			}
			if _, err := json.Marshal(StatusResult{DevLaunch: &v}); err == nil {
				t.Errorf("%s: a status holding it marshalled", name)
			}
		}
	})

	t.Run("ServerPassesItThrough", func(t *testing.T) {
		v := devValue()
		ts := startServer(t, &devHandler{hello: v.Clone(), status: v.Clone()}, Options{})
		c, err := Dial(context.Background(), ts.path)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		hello, err := c.Hello(context.Background())
		if err != nil || hello.DevLaunch == nil {
			t.Fatalf("hello: %+v %v", hello, err)
		}
		if got := hello.DevLaunch; got.WaiverSHA256 != v.WaiverSHA256 || got.Words != v.Words || !got.NotAfter.Equal(v.NotAfter) ||
			got.Epoch != v.Epoch || !slices.Equal(got.Projects, v.Projects) {
			t.Errorf("hello carries %+v, want %+v", got, v)
		}
		status, err := c.Status(context.Background())
		if err != nil || status.DevLaunch == nil || status.DevLaunch.Words != v.Words || status.DevLaunch.Epoch != v.Epoch {
			t.Fatalf("status: %+v %v", status.DevLaunch, err)
		}

		// A value that does not validate: the server answers internal, and the
		// client sees an error, never a hello without the member.
		bad := devValue()
		bad.Epoch = 0
		ts = startServer(t, &devHandler{hello: &bad, status: &bad}, Options{})
		c2, err := Dial(context.Background(), ts.path)
		if err != nil {
			t.Fatal(err)
		}
		defer c2.Close()
		var ce *Error
		if h, err := c2.Hello(context.Background()); err == nil || !errors.As(err, &ce) || ce.Code != CodeInternal {
			t.Errorf("hello with an invalid value: %+v %v", h, err)
		}
		if s, err := c2.Status(context.Background()); err == nil || !errors.As(err, &ce) || ce.Code != CodeInternal {
			t.Errorf("status with an invalid value: %+v %v", s, err)
		}
	})
}

func devValueJSON(t *testing.T) string {
	t.Helper()
	return devObject(devMembers())
}

// TestDevLaunchMemberOnTheWholeResult: the client reads the member from the
// result as a whole. encoding/json clears a pointer on a null without calling
// the member's decoder and keeps the last of two equal keys, so a valid banner
// followed by a null would otherwise decode to no banner at all.
func TestDevLaunchMemberOnTheWholeResult(t *testing.T) {
	helloWith := func(members string) string {
		return `{"protocols":["ataniq.client/1"],"limits":{"max_request_bytes":1,"max_response_bytes":1,"idle_timeout_seconds":1,"max_connections":1},` +
			`"operations":["hello","status"],"mutations":false,"version":"0.0.0-dev"` + members + `}`
	}
	statusWith := func(members string) string {
		return `{"daemon":{"pid":1,"started_at":"2026-01-01T00:00:00Z","registry_revision":1,"boot_id":"b","last_reconcile_completed":true,"last_reconcile_at":null},` +
			`"leads":[]` + members + `}`
	}
	banner := `"dev_launch":` + devGolden
	cases := []struct {
		name    string
		members string
		accept  bool
		banner  bool
	}{
		{"absent", ``, true, false},
		{"one banner", `,` + banner, true, true},
		{"a key written with an escape", `,"\u0064ev_launch":` + devGolden, true, true},
		{"a banner then null", `,` + banner + `,"dev_launch":null`, false, false},
		{"null then a banner", `,"dev_launch":null,` + banner, false, false},
		{"null alone", `,"dev_launch":null`, false, false},
		{"a banner twice", `,` + banner + `,` + banner, false, false},
		{"a banner then an escaped twin", `,` + banner + `,"\u0064ev_launch":` + devGolden, false, false},
		{"an array", `,"dev_launch":[]`, false, false},
		{"a string", `,"dev_launch":"x"`, false, false},
		{"a number", `,"dev_launch":1`, false, false},
		{"a bool", `,"dev_launch":false`, false, false},
		{"another case", `,"Dev_Launch":` + devGolden, false, false},
		{"a banner and another case", `,` + banner + `,"DEV_LAUNCH":null`, false, false},
		{"a malformed banner", `,"dev_launch":` + devWith("epoch", `0`), false, false},
	}
	for _, op := range []string{OpHello, OpStatus} {
		for _, c := range cases {
			t.Run(op+"/"+c.name, func(t *testing.T) {
				result := helloWith(c.members)
				if op == OpStatus {
					result = statusWith(c.members)
				}
				path := fakeServer(t, func(r Request) []byte {
					return []byte(`{"protocol":"` + Protocol + `","request_id":"` + r.RequestID + `","ok":true,"result":` + result + `}` + "\n")
				})
				cl, err := Dial(context.Background(), path)
				if err != nil {
					t.Fatal(err)
				}
				defer cl.Close()
				var got *DevLaunch
				if op == OpHello {
					var h HelloResult
					h, err = cl.Hello(context.Background())
					got = h.DevLaunch
				} else {
					var s StatusResult
					s, err = cl.Status(context.Background())
					got = s.DevLaunch
				}
				if c.accept {
					if err != nil || (got != nil) != c.banner {
						t.Fatalf("banner %+v, err %v; want banner %v", got, err, c.banner)
					}
					return
				}
				if !errors.Is(err, ErrBadResponse) {
					t.Fatalf("banner %+v, err %v; want ErrBadResponse", got, err)
				}
				if strings.Contains(err.Error(), "0.0.0-dev") {
					t.Errorf("the error repeats a value: %v", err)
				}
				// The stream is no longer trusted.
				var again error
				if op == OpHello {
					_, again = cl.Hello(context.Background())
				} else {
					_, again = cl.Status(context.Background())
				}
				if !errors.Is(again, ErrClosed) {
					t.Errorf("after a bad result: %v", again)
				}
			})
		}
	}
}

// TestDevLaunchEnvelopeMembers: the banner rides in the result of a hello or
// status, so a response envelope that repeats a member, or whose result of a
// success is not an object, is refused as a whole. encoding/json keeps the
// last of two equal keys, which would let a second result without the banner
// stand for the first, and decodes a null result into a result of zero values.
func TestDevLaunchEnvelopeMembers(t *testing.T) {
	helloResult := func(members string) string {
		return `{"protocols":["ataniq.client/1"],"limits":{"max_request_bytes":1,"max_response_bytes":1,"idle_timeout_seconds":1,"max_connections":1},` +
			`"operations":["hello","status"],"mutations":false,"version":"0.0.0-dev"` + members + `}`
	}
	statusResult := func(members string) string {
		return `{"daemon":{"pid":1,"started_at":"2026-01-01T00:00:00Z","registry_revision":1,"boot_id":"b","last_reconcile_completed":true,"last_reconcile_at":null},` +
			`"leads":[]` + members + `}`
	}
	banner := `,"dev_launch":` + devGolden
	cases := []struct {
		name   string
		build  func(result func(string) string, id string) string
		accept bool
	}{
		{"one result with a banner", func(r func(string) string, id string) string {
			return `"result":` + r(banner)
		}, true},
		{"a banner result then one without", func(r func(string) string, id string) string {
			return `"result":` + r(banner) + `,"result":` + r(``)
		}, false},
		{"a result without then one with", func(r func(string) string, id string) string {
			return `"result":` + r(``) + `,"result":` + r(banner)
		}, false},
		{"a banner result then null", func(r func(string) string, id string) string {
			return `"result":` + r(banner) + `,"result":null`
		}, false},
		{"a result twice, identical", func(r func(string) string, id string) string {
			return `"result":` + r(``) + `,"result":` + r(``)
		}, false},
		{"a result then an escaped twin", func(r func(string) string, id string) string {
			return `"result":` + r(banner) + `,"\u0072esult":` + r(``)
		}, false},
		{"a result then an upper-case twin", func(r func(string) string, id string) string {
			return `"result":` + r(banner) + `,"RESULT":` + r(``)
		}, false},
		{"null alone", func(r func(string) string, id string) string {
			return `"result":null`
		}, false},
		{"an array", func(r func(string) string, id string) string {
			return `"result":[]`
		}, false},
		{"a string", func(r func(string) string, id string) string {
			return `"result":"x"`
		}, false},
		{"ok twice", func(r func(string) string, id string) string {
			return `"result":` + r(banner) + `,"ok":true`
		}, false},
		{"request id twice", func(r func(string) string, id string) string {
			return `"result":` + r(banner) + `,"request_id":"` + id + `"`
		}, false},
		{"an escaped ok twin", func(r func(string) string, id string) string {
			return `"result":` + r(banner) + `,"\u006fk":true`
		}, false},
		{"an escaped request id twin", func(r func(string) string, id string) string {
			return `"result":` + r(banner) + `,"\u0072equest_id":"` + id + `"`
		}, false},
	}
	// Every escaped case holds a real JSON escape in the line it sends: a tool
	// that unescapes this file turns it into a plain twin, which proves nothing.
	for _, c := range cases {
		if strings.Contains(c.name, "escaped") && !strings.Contains(c.build(helloResult, "a"), `\u00`) {
			t.Fatalf("%s: the case holds no escape", c.name)
		}
	}
	for _, op := range []string{OpHello, OpStatus} {
		result := helloResult
		if op == OpStatus {
			result = statusResult
		}
		for _, c := range cases {
			t.Run(op+"/"+c.name, func(t *testing.T) {
				path := fakeServer(t, func(r Request) []byte {
					return []byte(`{"protocol":"` + Protocol + `","request_id":"` + r.RequestID + `","ok":true,` + c.build(result, r.RequestID) + `}` + "\n")
				})
				cl, err := Dial(context.Background(), path)
				if err != nil {
					t.Fatal(err)
				}
				defer cl.Close()
				var got *DevLaunch
				if op == OpHello {
					var h HelloResult
					h, err = cl.Hello(context.Background())
					got = h.DevLaunch
				} else {
					var s StatusResult
					s, err = cl.Status(context.Background())
					got = s.DevLaunch
				}
				if c.accept {
					if err != nil || got == nil {
						t.Fatalf("banner %+v, err %v; want the banner", got, err)
					}
					return
				}
				if !errors.Is(err, ErrBadResponse) {
					t.Fatalf("banner %+v, err %v; want ErrBadResponse", got, err)
				}
				if strings.Contains(err.Error(), "0.0.0-dev") {
					t.Errorf("the error repeats a value: %v", err)
				}
			})
		}
	}
}
