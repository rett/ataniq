package mailboxwire

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func sample() Result {
	return Result{
		V: 1, Nonce: nonce, Outcome: Pushed, New: strings.Repeat("a1", 20), Run: 1234, RunOutcome: RunFailure,
		Failed: []string{"test", "test-canary"}, Develop: strings.Repeat("b2", 20),
		DevelopReadAt: "2030-01-02T03:04:05Z", At: ResultTime(time.Date(2030, 1, 2, 4, 4, 6, 9, time.FixedZone("x", 3600))),
	}
}

func TestResultHasOneForm(t *testing.T) {
	want := `{"v":1,"nonce":"` + nonce + `","outcome":"pushed","new":"` + strings.Repeat("a1", 20) +
		`","run":1234,"run_outcome":"failure","failed":["test","test-canary"],"develop":"` + strings.Repeat("b2", 20) +
		`","develop_read_at":"2030-01-02T03:04:05Z","at":"2030-01-02T03:04:06Z"}` + "\n"
	got, err := FormatResult(sample())
	if err != nil || string(got) != want {
		t.Fatalf("the form is %q, %v\nwant %q", got, err, want)
	}
	if r, err := ParseResult(got); err != nil || !reflect.DeepEqual(r, sample()) {
		t.Errorf("it parsed to %+v, %v", r, err)
	}
	// The least a result can say: nothing was pushed.
	none, err := FormatResult(Result{V: 1, Nonce: nonce, Outcome: Refused, RunOutcome: RunNone, At: "2030-01-02T03:04:05Z"})
	if err != nil || !strings.Contains(string(none), `"new":"","run":0,"run_outcome":"none","failed":[],"develop":"","develop_read_at":"",`) {
		t.Errorf("an empty result: %q, %v", none, err)
	}
	if _, err := ParseResult(none); err != nil {
		t.Error(err)
	}

	for name, text := range map[string]string{
		"nothing":                 "",
		"not JSON":                "pushed\n",
		"an array":                "[" + strings.TrimSpace(want) + "]\n",
		"no newline":              strings.TrimSuffix(want, "\n"),
		"two newlines":            want + "\n",
		"two objects":             want + want,
		"text after":              strings.TrimSuffix(want, "\n") + " and more\n",
		"a space":                 strings.Replace(want, `"v":1`, `"v": 1`, 1),
		"an unknown key":          strings.Replace(want, `"v":1`, `"v":1,"note":"read me"`, 1),
		"a doubled key":           strings.Replace(want, `"v":1`, `"v":1,"v":1`, 1),
		"a missing key":           strings.Replace(want, `"run":1234,`, "", 1),
		"a key in other letters":  strings.Replace(want, `"run":`, `"Run":`, 1),
		"another order":           strings.Replace(want, `"v":1,"nonce":"`+nonce+`"`, `"nonce":"`+nonce+`","v":1`, 1),
		"null":                    strings.Replace(want, `["test","test-canary"]`, "null", 1),
		"an escaped letter":       strings.Replace(want, "pushed", `\u0070ushed`, 1),
		"a number with exponent":  strings.Replace(want, "1234", "1234e0", 1),
		"free text as an outcome": strings.Replace(want, "pushed", "pushed, all is well", 1),
	} {
		if text == want {
			t.Fatalf("%s: the case changes nothing", name)
		}
		if r, err := ParseResult([]byte(text)); err != ErrResult {
			t.Errorf("%s: %+v, %v", name, r, err)
		}
	}
}

func TestResultValues(t *testing.T) {
	for name, change := range map[string]func(*Result){
		"another version":              func(r *Result) { r.V = 2 },
		"a bad nonce":                  func(r *Result) { r.Nonce = "x" },
		"an unknown outcome":           func(r *Result) { r.Outcome = "merged" },
		"a short commit":               func(r *Result) { r.New = "a1b2c3d" },
		"a commit in capitals":         func(r *Result) { r.New = strings.Repeat("A1", 20) },
		"pushed without a commit":      func(r *Result) { r.New = "" },
		"a run below zero":             func(r *Result) { r.Run = -1 },
		"a run too high":               func(r *Result) { r.Run = 1 << 53 },
		"an unknown run outcome":       func(r *Result) { r.RunOutcome = "green" },
		"a run with no outcome":        func(r *Result) { r.RunOutcome, r.Failed = RunNone, nil },
		"an outcome with no run":       func(r *Result) { r.Run = 0 },
		"failed jobs of a success":     func(r *Result) { r.RunOutcome = RunSuccess },
		"nine jobs":                    func(r *Result) { r.Failed = strings.Fields("a b c d e f g h i") },
		"a job name with a blank":      func(r *Result) { r.Failed = []string{"see this"} },
		"a job name in capitals":       func(r *Result) { r.Failed = []string{"Test"} },
		"an empty job name":            func(r *Result) { r.Failed = []string{""} },
		"a long job name":              func(r *Result) { r.Failed = []string{strings.Repeat("a", MaxJobName+1)} },
		"develop without its time":     func(r *Result) { r.DevelopReadAt = "" },
		"a time without develop":       func(r *Result) { r.Develop = "" },
		"a time with a zone":           func(r *Result) { r.At = "2030-01-02T03:04:05+01:00" },
		"a time with parts of seconds": func(r *Result) { r.At = "2030-01-02T03:04:05.5Z" },
		"a day that is none":           func(r *Result) { r.At = "2030-02-30T03:04:05Z" },
		"no time":                      func(r *Result) { r.At = "" },
	} {
		r := sample()
		change(&r)
		if b, err := FormatResult(r); err != ErrResult {
			t.Errorf("%s was written: %q, %v", name, b, err)
		}
	}
	r := sample()
	r.New, r.Develop = strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	r.Failed = slices.Repeat([]string{strings.Repeat("a", MaxJobName)}, MaxFailed)
	if b, err := FormatResult(r); err != nil || len(b) > MaxBody(KindResult) {
		t.Errorf("the longest result: %d bytes, %v", len(b), err)
	}
}
