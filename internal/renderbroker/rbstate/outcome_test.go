package rbstate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbpack"
	"ataniq/internal/renderbroker/rbrecord"
)

// The outcome tables of section 7.2, row by row, under the fixture pack's
// exchange and zero-charge rule (status 402 with detail "Insufficient
// credits").

func fixturePack(t *testing.T) *Pack {
	t.Helper()
	p, err := loadPack(os.DirFS(filepath.Join(vectorPacks, "pack-fixture")))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOutcome(t *testing.T) {
	p := fixturePack(t)
	x := p.Exchange
	if x.SubmitAuth != "x-key" || x.PollAuth != "x-key" || x.PollPath != "/v1/get_result" || x.QueryName != "id" ||
		x.JobIDPath != "id" || x.PollingURLPath != "polling_url" || x.StatusPath != "status" ||
		x.ResultURLsPath != "result.samples" || !slices.Equal(x.Pending, []string{"Pending"}) || x.Ready != "Ready" ||
		x.CostPath != "cost" {
		t.Fatalf("exchange %+v", x)
	}
	lost := errors.New("reset by peer")
	long := strings.Repeat("j", 256)

	t.Run("submit", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			resp      Response
			err       error
			qualified bool
			status    string
			code      rbrecord.Code
			job       string
		}{
			{name: "cut off after headers", resp: Response{Status: 402}, err: ErrConnectionLost, status: "uncertain", code: rbrecord.ProviderNoAnswer},
			{name: "deadline before dialing", err: ErrWallClockBeforeDial, status: "refused", code: rbrecord.WallClockSpent},
			{name: "transport policy refusal", err: ErrTransportRefused, status: "refused", code: rbrecord.TransportRefused},
			{name: "connection lost after the send", err: ErrConnectionLost, status: "uncertain", code: rbrecord.ProviderNoAnswer},
			{name: "any transport failure", err: lost, status: "uncertain", code: rbrecord.ProviderNoAnswer},
			{name: "3xx, body never read", resp: Response{Status: 307, Body: []byte(`{"x": NaN}`)}, status: "uncertain", code: rbrecord.RedirectRefused},
			{name: "5xx carrying NaN (17e)", resp: Response{Status: 503, Body: []byte(`{"x": NaN}`)}, status: "uncertain", code: rbrecord.ProviderNoAnswer},
			{name: "1xx", resp: Response{Status: 102}, status: "uncertain", code: rbrecord.ProviderNoAnswer},
			{name: "2xx other than 200", resp: Response{Status: 202, Body: []byte(`{"id": "job-1"}`)}, status: "uncertain", code: rbrecord.ProviderNoAnswer},
			{name: "4xx carrying NaN (17d)", resp: Response{Status: 402, Body: []byte(`{"detail": "Insufficient credits", "x": NaN}`)}, qualified: true, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "4xx, empty body", resp: Response{Status: 402}, qualified: true, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "4xx, repeated member", resp: Response{Status: 402, Body: []byte(`{"detail": "x", "detail": "Insufficient credits"}`)}, qualified: true, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "4xx zero charge, qualified (17)", resp: Response{Status: 402, Body: []byte(`{"detail": "Insufficient credits"}`)}, qualified: true, status: "refused", code: rbrecord.ProviderNoCredit},
			{name: "4xx zero charge, unqualified (r15b)", resp: Response{Status: 402, Body: []byte(`{"detail": "Insufficient credits"}`)}, status: "uncertain", code: rbrecord.ProviderRejectedBillingUnknown},
			{name: "4xx, other detail (17b)", resp: Response{Status: 402, Body: []byte(`{"detail": "Payment Required"}`)}, qualified: true, status: "uncertain", code: rbrecord.ProviderRejectedBillingUnknown},
			{name: "4xx, other status (17c)", resp: Response{Status: 422, Body: []byte(`{"detail": "Insufficient credits"}`)}, qualified: true, status: "uncertain", code: rbrecord.ProviderRejectedBillingUnknown},
			{name: "4xx, strict but not an object", resp: Response{Status: 402, Body: []byte(`["Insufficient credits"]`)}, qualified: true, status: "uncertain", code: rbrecord.ProviderRejectedBillingUnknown},
			{name: "200 carrying NaN", resp: Response{Status: 200, Body: []byte(`{"id": "job-1", "x": NaN}`)}, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "200 carrying Infinity", resp: Response{Status: 200, Body: []byte(`{"id": "job-1", "x": Infinity}`)}, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "200, not an object", resp: Response{Status: 200, Body: []byte(`"job-1"`)}, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "200, not UTF-8", resp: Response{Status: 200, Body: []byte("{\"id\": \"job-\xff\"}")}, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "200, no job id", resp: Response{Status: 200, Body: []byte(`{"polling_url": "x"}`)}, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "200, numeric job id", resp: Response{Status: 200, Body: []byte(`{"id": 34}`)}, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "200, non-scalar job id (55c)", resp: Response{Status: 200, Body: []byte(`{"id": {"a": 1}}`)}, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "200, empty job id", resp: Response{Status: 200, Body: []byte(`{"id": ""}`)}, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "200, job id over 256 characters", resp: Response{Status: 200, Body: []byte(`{"id": "` + long + `j"}`)}, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "200, lone surrogate job id (55b)", resp: Response{Status: 200, Body: []byte(`{"id": "job-\ud800", "polling_url": "x"}`)}, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "200, reversed surrogates", resp: Response{Status: 200, Body: []byte(`{"id": "\udc00\ud800"}`)}, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "200, repeated job id", resp: Response{Status: 200, Body: []byte(`{"id": "job-1", "id": "job-2"}`)}, status: "uncertain", code: rbrecord.ProviderMalformed},
			{name: "200, valid job id (T-accept)", resp: Response{Status: 200, Body: []byte(`{"id": "job/0055 +é"}`)}, job: "job/0055 +é"},
			{name: "200, 256 characters", resp: Response{Status: 200, Body: []byte(`{"id": "` + long + `"}`)}, job: long},
			{name: "200, surrogate pair", resp: Response{Status: 200, Body: []byte(`{"id": "job-😀"}`)}, job: "job-\U0001F600"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				o, acc := JudgeSubmit(tc.resp, tc.err, x, func(status int, members map[string]json.RawMessage) bool {
					return p.Rules.ZeroCharge(tc.qualified, status, members)
				})
				if o.Status != tc.status || o.Code != tc.code {
					t.Fatalf("outcome %+v, want %s %q", o, tc.status, tc.code)
				}
				if (tc.err != nil) != (o.HTTP == nil) || (o.HTTP != nil && *o.HTTP != int64(tc.resp.Status)) {
					t.Fatalf("http %v", o.HTTP)
				}
				if (acc != nil) != (tc.job != "") || (acc != nil && acc.job != tc.job) {
					t.Fatalf("accepted %+v, want job %q", acc, tc.job)
				}
			})
		}
	})

	t.Run("the poll URL", func(t *testing.T) {
		want := "https://api.bfl.ai/v1/get_result?id=job%2F0055%20%2B%C3%A9"
		if got := PollURL("https://api.bfl.ai", x, "job/0055 +é"); got != want {
			t.Fatalf("poll URL %s", got)
		}
		for body, ok := range map[string]bool{
			`{"polling_url": "` + want + `"}`:                                 true,
			`{"polling_url": "https://api.bfl.ai/v1/get_result?id=job/0055"}`: false,
			`{"polling_url": "` + strings.ToLower(want) + `"}`:                false,
			`{"polling_url": 1}`:                                              false,
			`{}`:                                                              false,
		} {
			members, _, _ := strictJSON([]byte(body))
			if pollingAddressMatches(members, x, want) != ok {
				t.Errorf("%s: match %v", body, !ok)
			}
		}
	})

	t.Run("poll", func(t *testing.T) {
		ok200 := func(body string) Response { return Response{Status: 200, Body: []byte(body)} }
		for _, tc := range []struct {
			name   string
			resp   Response
			err    error
			code   rbrecord.Code
			ready  bool
			urls   []string
			noHTTP bool
		}{
			{name: "the wall clock runs out", err: ErrWallClock, code: rbrecord.ProviderTimeout, noHTTP: true},
			{name: "cut off after headers", resp: Response{Status: 200}, err: ErrConnectionLost, code: rbrecord.PollFailed, noHTTP: true},
			{name: "no answer", err: ErrConnectionLost, code: rbrecord.PollFailed, noHTTP: true},
			{name: "3xx (32)", resp: Response{Status: 302, Body: []byte(`{}`)}, code: rbrecord.RedirectRefused},
			{name: "402 carrying NaN (32b)", resp: Response{Status: 402, Body: []byte(`{"x": NaN}`)}, code: rbrecord.PollFailed},
			{name: "503 carrying NaN (32c)", resp: Response{Status: 503, Body: []byte(`{"x": NaN}`)}, code: rbrecord.PollFailed},
			{name: "2xx other than 200", resp: Response{Status: 204}, code: rbrecord.PollFailed},
			{name: "200 carrying NaN (01b)", resp: ok200(`{"id": "job-1", "status": "Ready", "extra": NaN}`), code: rbrecord.ProviderMalformed},
			{name: "200, truncated (19e)", resp: ok200(`{"id": `), code: rbrecord.ProviderMalformed},
			{name: "200, no job id (34c)", resp: ok200(`{"status": "Ready"}`), code: rbrecord.ProviderMalformed},
			{name: "200, numeric job id (34d)", resp: ok200(`{"id": 34, "status": "Ready"}`), code: rbrecord.ProviderMalformed},
			{name: "200, another job (34)", resp: ok200(`{"id": "job-other", "status": 1}`), code: rbrecord.JobMismatch},
			{name: "200, numeric state (34f)", resp: ok200(`{"id": "job-1", "status": 1}`), code: rbrecord.ProviderMalformed},
			{name: "200, no state", resp: ok200(`{"id": "job-1"}`), code: rbrecord.ProviderMalformed},
			{name: "200, pending", resp: ok200(`{"id": "job-1", "status": "Pending"}`)},
			{name: "200, failed", resp: ok200(`{"id": "job-1", "status": "Error"}`), code: rbrecord.ProviderFailedBillingUnknown},
			{name: "200, ready (T-ready)", resp: ok200(`{"id": "job-1", "status": "Ready", "result": {"samples": ["https://a", "https://b"]}}`),
				ready: true, urls: []string{"https://a", "https://b"}},
			{name: "200, ready without results", resp: ok200(`{"id": "job-1", "status": "Ready"}`), code: rbrecord.ProviderMalformed},
			{name: "200, ready with a non-string result", resp: ok200(`{"id": "job-1", "status": "Ready", "result": {"samples": [1]}}`), code: rbrecord.ProviderMalformed},
			{name: "200, ready with results not in an object", resp: ok200(`{"id": "job-1", "status": "Ready", "result": ["https://a"]}`), code: rbrecord.ProviderMalformed},
		} {
			t.Run(tc.name, func(t *testing.T) {
				o, polled := JudgePoll(tc.resp, tc.err, "job-1", x)
				if o.Code != tc.code || (tc.code == "") != (o.Status == "") || (tc.code != "" && o.Status != "uncertain") {
					t.Fatalf("outcome %+v, want %q", o, tc.code)
				}
				if tc.noHTTP != (o.HTTP == nil) || (o.HTTP != nil && *o.HTTP != int64(tc.resp.Status)) {
					t.Fatalf("http %v", o.HTTP)
				}
				if (polled != nil) != (tc.code == "") || (polled != nil && (polled.ready != tc.ready || !slices.Equal(polled.urls, tc.urls))) {
					t.Fatalf("polled %+v", polled)
				}
			})
		}
	})

	t.Run("fetch", func(t *testing.T) {
		png := []byte("\x89PNG\r\n\x1a\nbytes")
		types := []string{"image/png"}
		for _, tc := range []struct {
			name string
			resp Response
			err  error
			code rbrecord.Code
		}{
			{name: "no answer", err: ErrConnectionLost, code: rbrecord.FetchFailed},
			{name: "the wall clock runs out", err: ErrWallClock, code: rbrecord.FetchFailed},
			{name: "3xx (33)", resp: Response{Status: 302, MediaType: "image/png"}, code: rbrecord.RedirectRefused},
			{name: "5xx", resp: Response{Status: 500}, code: rbrecord.FetchFailed},
			{name: "missing content type observed before the deadline", resp: Response{Status: 200, MediaTypeChecked: true}, code: rbrecord.OutputTypeMismatch},
			{name: "late fetch", resp: Response{Status: 200, MediaTypeChecked: true}, err: ErrWallClock, code: rbrecord.FetchFailed},
			{name: "a type the slot does not allow", resp: Response{Status: 200, Body: png, MediaType: "image/jpeg"}, code: rbrecord.OutputTypeMismatch},
			{name: "too large", resp: Response{Status: 200, Body: append(png, 0), MediaType: "image/png"}, code: rbrecord.OutputTooLarge},
			{name: "stored", resp: Response{Status: 200, Body: png, MediaType: "image/png"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				code, stored := JudgeFetch(tc.resp, tc.err, types, int64(len(png)))
				if code != tc.code || (stored == nil) != (code != "") {
					t.Fatalf("code %q, stored %+v", code, stored)
				}
				if stored != nil && (stored.SHA256 != rbjson.ByteDigest(png) || stored.Size != int64(len(png)) ||
					stored.MediaType != "image/png" || stored.BodyB64 != encodeBytes(png)) {
					t.Fatalf("stored %+v", stored)
				}
				if c := tc.code; c != "" && stopping[c] != (c != rbrecord.FetchFailed) {
					t.Fatalf("%s stops: %v", c, stopping[c])
				}
			})
		}
	})

	t.Run("a result host in both lists", func(t *testing.T) {
		envelope, pack := []string{"download-2.test.invalid"}, []string{"download-1.test.invalid", "download-2.test.invalid"}
		for address, ok := range map[string]bool{
			"https://download-2.test.invalid/results/1.png":        true,
			"https://download-2.test.invalid":                      true,
			"https://download-2.test.invalid?x=1":                  true,
			"https://download-2.test.invalid#f":                    true,
			"https://download-1.test.invalid/results/1.png":        false, // the pack's only
			"https://download-3.test.invalid/results/1.png":        false, // in neither
			"http://download-2.test.invalid/results/1.png":         false,
			"https://download-2.test.invalid:443/results/1.png":    false,
			"https://user@download-2.test.invalid/1.png":           false,
			"https://download-2.test.invalid@evil.test.invalid/1":  false,
			"https://DOWNLOAD-2.test.invalid/1.png":                false,
			"https://download-2.test.invalid/a b.png":              false,
			"https://download-2.test.invalid\\@evil.test.invalid/": false,
			"": false,
		} {
			if ResultHostAllowed(address, envelope, pack) != ok {
				t.Errorf("%q: allowed %v", address, !ok)
			}
		}
		// The envelope's list alone does not allow a host the pack lacks.
		if ResultHostAllowed("https://download-2.test.invalid/1.png", envelope, []string{"download-1.test.invalid"}) {
			t.Error("a host outside the pack's list is allowed")
		}
	})

	t.Run("the receipt at T-ready", func(t *testing.T) {
		clean, disagree := rbpack.Settlement{Settled: 1}, rbpack.Settlement{Settled: 4, Overrun: 3, Code: "USAGE_DISAGREEMENT"}
		unreadable := rbpack.Settlement{Reserved: 1, Code: "USAGE_UNREADABLE"}
		for _, tc := range []struct {
			name     string
			s        rbpack.Settlement
			findings []rbrecord.Code
			status   string
			code     rbrecord.Code
		}{
			{"clean (01)", clean, nil, "settled", ""},
			{"usage disagreement (19)", disagree, nil, "settled", rbrecord.UsageDisagreement},
			{"unreadable usage (19c)", unreadable, nil, "uncertain", rbrecord.UsageUnreadable},
			{"unreadable over a stopping finding", unreadable, []rbrecord.Code{rbrecord.DownloadHostNotAllowed}, "uncertain", rbrecord.UsageUnreadable},
			{"a stopping finding over a disagreement", disagree, []rbrecord.Code{rbrecord.FetchFailed, rbrecord.OutputCountMismatch}, "settled", rbrecord.OutputCountMismatch},
			{"a disagreement over a failed fetch", disagree, []rbrecord.Code{rbrecord.FetchFailed}, "settled", rbrecord.UsageDisagreement},
			{"a failed fetch (37)", clean, []rbrecord.Code{rbrecord.FetchFailed}, "settled", rbrecord.FetchFailed},
			{"the first stopping finding", clean, []rbrecord.Code{rbrecord.DownloadHostNotAllowed, rbrecord.RedirectRefused}, "settled", rbrecord.DownloadHostNotAllowed},
		} {
			if status, code := ReadyOutcome(tc.s, tc.findings); status != tc.status || code != tc.code {
				t.Errorf("%s: %s %q, want %s %q", tc.name, status, code, tc.status, tc.code)
			}
		}
		for _, tc := range []struct {
			published, slots int
			want             string
		}{{0, 1, "none"}, {1, 1, "complete"}, {1, 2, "partial"}, {2, 2, "complete"}, {0, 2, "none"}} {
			if got := Delivery(tc.published, tc.slots); got != tc.want {
				t.Errorf("delivery %d of %d: %s", tc.published, tc.slots, got)
			}
		}
	})

	t.Run("the codes that stop", func(t *testing.T) {
		// Section 10: these stop; every other provider outcome does not.
		for _, c := range []rbrecord.Code{rbrecord.RedirectRefused, rbrecord.PollURLMismatch, rbrecord.JobMismatch,
			rbrecord.ProviderMalformed, rbrecord.UsageUnreadable, rbrecord.DownloadHostNotAllowed,
			rbrecord.OutputCountMismatch, rbrecord.OutputTypeMismatch, rbrecord.OutputTooLarge, rbrecord.UsageDisagreement} {
			if !(outcome{Code: c}).Stops() {
				t.Errorf("%s does not stop", c)
			}
		}
		for _, c := range []rbrecord.Code{rbrecord.ProviderNoCredit, rbrecord.ProviderRejected, rbrecord.ProviderNoAnswer,
			rbrecord.ProviderRejectedBillingUnknown, rbrecord.ProviderTimeout, rbrecord.PollFailed,
			rbrecord.ProviderFailedBillingUnknown, rbrecord.FetchFailed, rbrecord.ResultExpired} {
			if (outcome{Code: c}).Stops() {
				t.Errorf("%s stops", c)
			}
		}
	})

	t.Run("strict strings", func(t *testing.T) {
		for raw, want := range map[string]string{
			`"a"`: "a", `"é"`: "é", `"😀"`: "\U0001F600", `"\"\\\/\b\f\n\r\t"`: "\"\\/\b\f\n\r\t",
		} {
			if got, ok := jsonString(json.RawMessage(raw)); !ok || got != want {
				t.Errorf("%s: %q %v", raw, got, ok)
			}
		}
		for _, raw := range []string{`"\ud800"`, `"\udc00"`, `"\ud800A"`, `"\ud800x"`, `"\x"`, `"\u12"`, `"a`, `1`, `"a"b"`, "\"\x01\""} {
			if got, ok := jsonString(json.RawMessage(raw)); ok {
				t.Errorf("%s: accepted as %q", raw, got)
			}
		}
	})
}

func TestAnswerSizeAtBoundary(t *testing.T) {
	p := fixturePack(t)
	padded := func(body string) []byte {
		return []byte(body + strings.Repeat(" ", maxAnswerBytes-len(body)))
	}
	for _, extra := range []bool{false, true} {
		body := padded(`{"detail":"Insufficient credits"}`)
		poll := padded(`{"id":"job","status":"Pending"}`)
		if extra {
			body = append(body, ' ')
			poll = append(poll, ' ')
		}
		out, _ := JudgeSubmit(Response{Status: 402, Body: body}, nil, p.Exchange, func(status int, members map[string]json.RawMessage) bool {
			return p.Rules.ZeroCharge(true, status, members)
		})
		polled, _ := JudgePoll(Response{Status: 200, Body: poll}, nil, "job", p.Exchange)
		if extra {
			for _, got := range []outcome{out, polled} {
				if got.Code != rbrecord.ProviderMalformed || got.Status != "uncertain" || !got.Stops() {
					t.Errorf("overflow: %+v", got)
				}
			}
		} else if out.Code != rbrecord.ProviderNoCredit || polled.Code != "" {
			t.Errorf("exact limit: submit %s, poll %s", out.Code, polled.Code)
		}
	}
}
