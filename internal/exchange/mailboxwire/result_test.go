package mailboxwire

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// asked is the nonce of the lead's request in the sample.
const asked = "00112233445566778899aabbccddeeff"

func sample() Result {
	return Result{
		V: 1, Nonce: nonce, Project: "sample", Role: "lead", Request: asked, Word: WordRunFailed, Detail: "second-try", Branch: "feature/a.b_c-1",
		New: strings.Repeat("a1", 20), Origin: strings.Repeat("c3", 20), Runs: []int64{1234, 1240},
		Failed: []string{"test", "test-canary"}, Develop: strings.Repeat("b2", 20),
		DevelopReadAt: "2030-01-02T03:04:05Z", At: ResultTime(time.Date(2030, 1, 2, 4, 4, 6, 9, time.FixedZone("x", 3600))),
	}
}

func TestResultHasOneForm(t *testing.T) {
	want := `{"v":1,"nonce":"` + nonce + `","project":"sample","role":"lead","request":"` + asked + `","word":"run-failed","detail":"second-try","branch":"feature/a.b_c-1","new":"` +
		strings.Repeat("a1", 20) + `","origin":"` + strings.Repeat("c3", 20) +
		`","runs":[1234,1240],"failed":["test","test-canary"],"develop":"` + strings.Repeat("b2", 20) +
		`","develop_read_at":"2030-01-02T03:04:05Z","at":"2030-01-02T03:04:06Z"}` + "\n"
	got, err := FormatResult(sample())
	if err != nil || string(got) != want {
		t.Fatalf("the form is %q, %v\nwant %q", got, err, want)
	}
	if r, err := ParseResult(got); err != nil || !reflect.DeepEqual(r, sample()) {
		t.Errorf("it parsed to %+v, %v", r, err)
	}
	// The least a result can say.
	none, err := FormatResult(Result{V: 1, Nonce: nonce, Project: "p", Role: "r", Word: WordMalformed, At: "2030-01-02T03:04:05Z"})
	if err != nil || !strings.Contains(string(none), `"request":"","word":"malformed","detail":"","branch":"","new":"","origin":"","runs":[],"failed":[],"develop":"","develop_read_at":"",`) {
		t.Errorf("an empty result: %q, %v", none, err)
	}
	if _, err := ParseResult(none); err != nil {
		t.Error(err)
	}

	for name, text := range map[string]string{
		"nothing":                 "",
		"not JSON":                "run-failed\n",
		"an array":                "[" + strings.TrimSpace(want) + "]\n",
		"no newline":              strings.TrimSuffix(want, "\n"),
		"two newlines":            want + "\n",
		"two objects":             want + want,
		"text after":              strings.TrimSuffix(want, "\n") + " and more\n",
		"a space":                 strings.Replace(want, `"v":1`, `"v": 1`, 1),
		"an unknown key":          strings.Replace(want, `"v":1`, `"v":1,"note":"read me"`, 1),
		"a doubled key":           strings.Replace(want, `"v":1`, `"v":1,"v":1`, 1),
		"a missing key":           strings.Replace(want, `"runs":[1234,1240],`, "", 1),
		"no request":              strings.Replace(want, `"request":"`+asked+`",`, "", 1),
		"no project":              strings.Replace(want, `"project":"sample",`, "", 1),
		"no role":                 strings.Replace(want, `"role":"lead",`, "", 1),
		"an empty project":        strings.Replace(want, `"sample"`, `""`, 1),
		"another version":         strings.Replace(want, `"v":1`, `"v":2`, 1),
		"a key in other letters":  strings.Replace(want, `"runs":`, `"Runs":`, 1),
		"another order":           strings.Replace(want, `"v":1,"nonce":"`+nonce+`"`, `"nonce":"`+nonce+`","v":1`, 1),
		"null":                    strings.Replace(want, `["test","test-canary"]`, "null", 1),
		"null for the runs":       strings.Replace(want, `[1234,1240]`, "null", 1),
		"an escaped letter":       strings.Replace(want, "run-failed", `\u0072un-failed`, 1),
		"a number with exponent":  strings.Replace(want, "1234", "1234e0", 1),
		"free text as the word":   strings.Replace(want, "run-failed", "run-failed, see the log", 1),
		"free text as the detail": strings.Replace(want, "second-try", "please try again", 1),
		"the keys of before":      strings.Replace(want, `"word":"run-failed"`, `"outcome":"pushed"`, 1),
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
	refused := map[string]func(*Result){
		"another version":              func(r *Result) { r.V = 2 },
		"a bad nonce":                  func(r *Result) { r.Nonce = "x" },
		"a bad request":                func(r *Result) { r.Request = "x" },
		"a request in capitals":        func(r *Result) { r.Request = strings.ToUpper(asked) },
		"a long request":               func(r *Result) { r.Request = asked + "0" },
		"no project":                   func(r *Result) { r.Project = "" },
		"a project in capitals":        func(r *Result) { r.Project = "Sample" },
		"a project with a slash":       func(r *Result) { r.Project = "../sample" },
		"a long project":               func(r *Result) { r.Project = strings.Repeat("a", 64) },
		"no role":                      func(r *Result) { r.Role = "" },
		"a role with a blank":          func(r *Result) { r.Role = "the lead" },
		"a role that starts with -":    func(r *Result) { r.Role = "-lead" },
		"no word":                      func(r *Result) { r.Word = "" },
		"an unknown word":              func(r *Result) { r.Word = "merged" },
		"a sentence as detail":         func(r *Result) { r.Detail = "see the log" },
		"a detail in capitals":         func(r *Result) { r.Detail = "Late" },
		"a detail with a digit":        func(r *Result) { r.Detail = "try2" },
		"a detail that starts with -":  func(r *Result) { r.Detail = "-late" },
		"a long detail":                func(r *Result) { r.Detail = strings.Repeat("a", MaxDetail+1) },
		"a short commit":               func(r *Result) { r.New = "a1b2c3d" },
		"a commit in capitals":         func(r *Result) { r.New = strings.Repeat("A1", 20) },
		"a short origin":               func(r *Result) { r.Origin = "a1b2c3d" },
		"a run 0":                      func(r *Result) { r.Runs = []int64{0} },
		"a run below zero":             func(r *Result) { r.Runs = []int64{-1} },
		"a run too high":               func(r *Result) { r.Runs = []int64{1 << 53} },
		"runs that fall":               func(r *Result) { r.Runs = []int64{2, 1} },
		"a run twice":                  func(r *Result) { r.Runs = []int64{2, 2} },
		"nine runs":                    func(r *Result) { r.Runs = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9} },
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
	}
	for _, b := range []string{
		"master", "release/1", "Develop", "develop/x", "feature", "feature/", "feature/A", "feature/a/b", "feature/a b",
		"feature/.a", "feature/-a", "feature/_a", "feature/a..b", "feature/a.lock", "feature/a.", "refs/heads/develop",
		"feature/" + strings.Repeat("a", MaxFeatureName+1),
	} {
		refused["the branch "+b] = func(r *Result) { r.Branch = b }
	}
	for name, change := range refused {
		r := sample()
		change(&r)
		if b, err := FormatResult(r); err != ErrResult {
			t.Errorf("%s was written: %q, %v", name, b, err)
		}
	}
	for _, b := range []string{"", "develop", "feature/a", "feature/1", "feature/a.lock.b", "feature/" + strings.Repeat("a", MaxFeatureName)} {
		r := sample()
		r.Branch = b
		if _, err := FormatResult(r); err != nil {
			t.Errorf("the branch %q: %v", b, err)
		}
	}
	r := sample()
	r.Word, r.Detail, r.Branch = WordRunBroken, strings.Repeat("a", MaxDetail), "feature/"+strings.Repeat("a", MaxFeatureName)
	r.New, r.Origin, r.Develop = strings.Repeat("a1", 32), strings.Repeat("c3", 32), strings.Repeat("b2", 32)
	r.Project, r.Role = strings.Repeat("a", 63), strings.Repeat("a", 63)
	r.Runs = []int64{maxRun - 7, maxRun - 6, maxRun - 5, maxRun - 4, maxRun - 3, maxRun - 2, maxRun - 1, maxRun}
	r.Failed = slices.Repeat([]string{strings.Repeat("a", MaxJobName)}, MaxFailed)
	if b, err := FormatResult(r); err != nil || len(b) > MaxBody(KindResult) {
		t.Errorf("the longest result: %d bytes, %v", len(b), err)
	}
}

// TestResultWords holds the closed list, and for each word whether it needs a
// new commit and whether it may name failed jobs.
func TestResultWords(t *testing.T) {
	list := strings.Fields(`pushed run-started run-passed malformed not-supported tip-moved shape not-forward scan
		origin-moved owner-first no-run run-failed run-broken run-waits review-open develop-open unclear not-read stopped
		branch-deleted branch-kept`)
	if got := Words(); len(got) != len(list) {
		t.Fatalf("the list has %d words, want %d", len(got), len(list))
	}
	for i, w := range Words() {
		if string(w) != list[i] {
			t.Errorf("word %d is %s, want %s", i, w, list[i])
		}
		accepted := func(newCommit string, failed ...string) bool {
			_, err := FormatResult(Result{V: 1, Nonce: nonce, Project: "p", Role: "r", Word: w, New: newCommit, Failed: failed, At: "2030-01-02T03:04:05Z"})
			return err == nil
		}
		if !accepted(strings.Repeat("a1", 20)) {
			t.Errorf("%s with a new commit was refused", w)
		}
		needsNew := slices.Contains([]string{"pushed", "run-started", "run-passed"}, string(w))
		if accepted("") == needsNew {
			t.Errorf("%s without a new commit: accepted %v", w, !needsNew)
		}
		mayFail := w == "run-failed" || w == "run-broken"
		if accepted(strings.Repeat("a1", 20), "test") != mayFail {
			t.Errorf("%s with a failed job: accepted %v", w, !mayFail)
		}
	}
	Words()[0] = "changed"
	if Words()[0] != WordPushed {
		t.Error("the list can be changed from outside")
	}
}
