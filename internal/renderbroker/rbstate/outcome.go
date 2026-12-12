package rbstate

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbpack"
	"ataniq/internal/renderbroker/rbrecord"
)

// The outcome tables of formats.md section 7.2, as pure judgments of one
// timely provider answer each. The transport reports ErrWallClock when the
// deciding observation is late. For a timely answer the status class decides
// first. Only where a table
// interprets the body must it be strict JSON (strictJSON) before any rule
// reads it; a body that is not interpreted is never read, whatever it holds.
//
// Submit:
//   - an expired budget before dispatch or a qualifying transport refusal
//     before connecting releases units. An incomplete exchange after dispatch
//     keeps the reservation with PROVIDER_NO_ANSWER.
//   - 3xx: uncertain REDIRECT_REFUSED, which stops;
//   - 5xx, 1xx and a 2xx other than 200: uncertain PROVIDER_NO_ANSWER;
//   - 4xx: a body that is not strict JSON is PROVIDER_MALFORMED, which stops;
//     one that matches a zero_charge rule of the pack, for an attempt under a
//     qualification that establishes zero-charge outcomes, is refused
//     PROVIDER_NO_CREDIT (402) or PROVIDER_REJECTED, its units released;
//     any other is uncertain PROVIDER_REJECTED_BILLING_UNKNOWN;
//   - 200: a body that is not a strict JSON object, or a job id that is
//     missing, not a string, outside 1-256 characters or not encodable as
//     UTF-8, is PROVIDER_MALFORMED and the id is never stored; otherwise the
//     job is accepted (T-accept), and its polling address is checked
//     against the exact poll URL (POLL_URL_MISMATCH, which stops).
//
// Poll:
//   - the wall clock runs out: uncertain PROVIDER_TIMEOUT, with the job;
//   - no answer: uncertain POLL_FAILED;
//   - 3xx: uncertain REDIRECT_REFUSED, which stops;
//   - any other status but 200: uncertain POLL_FAILED;
//   - 200, in order: not a strict JSON object, or a job id that is missing,
//     not a string or not encodable: PROVIDER_MALFORMED; a valid job id that
//     differs from the stored one: JOB_MISMATCH; a state that is not a JSON
//     string: PROVIDER_MALFORMED (each stops); a pending state: polling goes
//     on; the ready state: T-ready, whose result addresses must be an array
//     of strings (PROVIDER_MALFORMED otherwise); any other state: uncertain
//     PROVIDER_FAILED_BILLING_UNKNOWN.
//
// Fetch, per slot: a result address whose host is not in both the
// envelope's and the pack's download lists is DOWNLOAD_HOST_NOT_ALLOWED and
// is never fetched; more or fewer addresses than slots are
// OUTPUT_COUNT_MISMATCH (the addresses that have a slot are still fetched).
// Then 3xx is REDIRECT_REFUSED; no answer or any other status but 200 is
// FETCH_FAILED; a media type the slot does not allow is
// OUTPUT_TYPE_MISMATCH; more bytes than the pack's max_output_bytes is
// OUTPUT_TOO_LARGE. Every one of these stops but FETCH_FAILED.

// outcome is one judged answer. A zero Status means the operation goes on.
type outcome struct {
	// Status is uncertain or refused.
	Status string
	Code   rbrecord.Code
	// HTTP is the status of the answer, nil when there was none.
	HTTP *int64
}

// stopping are the provider outcome codes that stop the envelope (section
// 10).
var stopping = map[rbrecord.Code]bool{
	rbrecord.RedirectRefused: true, rbrecord.PollURLMismatch: true, rbrecord.JobMismatch: true,
	rbrecord.ProviderMalformed: true, rbrecord.UsageUnreadable: true, rbrecord.DownloadHostNotAllowed: true,
	rbrecord.OutputCountMismatch: true, rbrecord.OutputTypeMismatch: true, rbrecord.OutputTooLarge: true,
	rbrecord.UsageDisagreement: true,
}

// Stops tells whether the outcome stops the envelope.
func (o outcome) Stops() bool { return stopping[o.Code] }

func uncertain(code rbrecord.Code, http *int64) outcome {
	return outcome{Status: "uncertain", Code: code, HTTP: http}
}

// Response is the provider's answer: the HTTP status, the body and, for a
// fetch, its media type.
type Response struct {
	Status    int
	Body      []byte
	MediaType string
	// MediaTypeChecked distinguishes a missing or invalid Content-Type from
	// a transport error that reported only the status.
	MediaTypeChecked bool
}

// Errors a Transport answers instead of a response.
var (
	// ErrWallClock: the budget ran out before dispatch, during a poll, or
	// while reading a required response body.
	ErrWallClock = errors.New("rbstate: the operation's wall clock ran out")
	// ErrConnectionLost: the request was sent and no answer came back.
	ErrConnectionLost = errors.New("rbstate: connection lost after the send")
	// ErrNotSent: the Transport refused the request before it wrote any
	// byte of it to the network; the provider received nothing. A
	// Transport's own refusals wrap it.
	ErrNotSent = errors.New("rbstate: refused before the send; nothing was sent")
	// ErrWallClockBeforeDial marks an expiry observed before asking for a connection.
	ErrWallClockBeforeDial = fmt.Errorf("%w: %w", ErrNotSent, ErrWallClock)
	// ErrTransportRefused covers host pinning, resolution, address policy and dial hook refusals.
	ErrTransportRefused = fmt.Errorf("%w: transport policy refused the connection", ErrNotSent)
	// ErrNoKey: no key is on file under the request's key label, so nothing
	// was sent. It wraps ErrNotSent. On a submit the attempt is refused at
	// send with CREDENTIAL_POLICY and its units released, as the send-time
	// recheck refuses a key entry (formats.md section 6, P4).

	ErrNoKey = fmt.Errorf("%w: no key on file under the label", ErrNotSent)
)

// accepted is a submit answer the operation goes on from: the strict body's
// members and the valid job id.
type accepted struct {
	members map[string]json.RawMessage
	job     string
}

// failedExchange keeps the status line even if the body never completed.
func failedExchange(code rbrecord.Code, resp Response) outcome {
	if resp.Status == 0 {
		return uncertain(code, nil)
	}
	return uncertain(code, ptrTo(int64(resp.Status)))
}

// JudgeSubmit judges a submit answer. zero tells whether a 4xx answer's
// strict body matches a zero-charge rule that applies to the attempt.
func JudgeSubmit(resp Response, err error, x Exchange, zero func(status int, members map[string]json.RawMessage) bool) (outcome, *accepted) {
	if errors.Is(err, ErrWallClockBeforeDial) {
		return outcome{Status: "refused", Code: rbrecord.WallClockSpent}, nil
	}
	if errors.Is(err, ErrTransportRefused) {
		return outcome{Status: "refused", Code: rbrecord.TransportRefused}, nil
	}
	if err != nil {
		return failedExchange(rbrecord.ProviderNoAnswer, resp), nil
	}
	status := int64(resp.Status)
	switch {
	case 300 <= status && status < 400:
		return uncertain(rbrecord.RedirectRefused, &status), nil
	case 400 <= status && status < 500:
		members, _, ok := resp.jsonBody(err)
		switch {
		case !ok:
			return uncertain(rbrecord.ProviderMalformed, &status), nil
		case zero(resp.Status, members):
			code := rbrecord.ProviderRejected
			if status == 402 {
				code = rbrecord.ProviderNoCredit
			}
			return outcome{Status: "refused", Code: code, HTTP: &status}, nil
		}
		return uncertain(rbrecord.ProviderRejectedBillingUnknown, &status), nil
	case status != 200:
		return uncertain(rbrecord.ProviderNoAnswer, &status), nil
	}
	members, object, ok := resp.jsonBody(err)
	if !ok || !object {
		return uncertain(rbrecord.ProviderMalformed, &status), nil
	}
	job, ok := jobID(members, x.JobIDPath)
	if !ok {
		return uncertain(rbrecord.ProviderMalformed, &status), nil
	}
	return outcome{HTTP: &status}, &accepted{members: members, job: job}
}

// PollURL is the exact poll URL of a job: the attempt's stored origin, the
// pack's poll path, and the query name with the job id encoded by
// rfc3986-query-value/1 (section 7.1).
func PollURL(origin string, x Exchange, job string) string {
	return origin + x.PollPath + "?" + x.QueryName + "=" + rbpack.QueryValue(job)
}

// pollingAddressMatches tells whether an accepted submit answer's polling
// address is a JSON string equal to the exact poll URL.
func pollingAddressMatches(members map[string]json.RawMessage, x Exchange, want string) bool {
	raw, ok := lookup(members, x.PollingURLPath)
	if !ok {
		return false
	}
	got, ok := jsonString(raw)
	return ok && got == want
}

// polled is a 200 poll answer the operation goes on from: the strict body's
// members, whether the job is ready and, if so, its result addresses.
type polled struct {
	members map[string]json.RawMessage
	ready   bool
	urls    []string
}

// JudgePoll judges a poll answer for the stored job.
func JudgePoll(resp Response, err error, job string, x Exchange) (outcome, *polled) {
	switch {
	case errors.Is(err, ErrWallClock):
		return failedExchange(rbrecord.ProviderTimeout, resp), nil
	case err != nil:
		return failedExchange(rbrecord.PollFailed, resp), nil
	}
	status := int64(resp.Status)
	switch {
	case 300 <= status && status < 400:
		return uncertain(rbrecord.RedirectRefused, &status), nil
	case status != 200:
		return uncertain(rbrecord.PollFailed, &status), nil
	}
	members, object, ok := resp.jsonBody(err)
	if !ok || !object {
		return uncertain(rbrecord.ProviderMalformed, &status), nil
	}
	id, ok := jobID(members, x.JobIDPath)
	switch {
	case !ok:
		return uncertain(rbrecord.ProviderMalformed, &status), nil
	case id != job:
		return uncertain(rbrecord.JobMismatch, &status), nil
	}
	raw, _ := lookup(members, x.StatusPath)
	state, ok := jsonString(raw)
	switch {
	case !ok:
		return uncertain(rbrecord.ProviderMalformed, &status), nil
	case slices.Contains(x.Pending, state):
		return outcome{HTTP: &status}, &polled{members: members}
	case state != x.Ready:
		return uncertain(rbrecord.ProviderFailedBillingUnknown, &status), nil
	}
	raw, _ = lookup(members, x.ResultURLsPath)
	urls, ok := stringArray(raw)
	if !ok {
		return uncertain(rbrecord.ProviderMalformed, &status), nil
	}
	return outcome{HTTP: &status}, &polled{members: members, ready: true, urls: urls}
}

// ResultHostAllowed tells whether a result address is an https URL whose
// host is an exact hostname in every list: the envelope's hosts.download
// and the pack's download_hosts. An address with anything but printable
// ASCII, user information or a port has no allowed host.
func ResultHostAllowed(address string, lists ...[]string) bool {
	for i := 0; i < len(address); i++ {
		if address[i] <= ' ' || address[i] > '~' {
			return false
		}
	}
	rest, ok := strings.CutPrefix(address, "https://")
	if !ok {
		return false
	}
	host := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		host = rest[:end]
	}
	if !rbjson.ValidHostname(host) {
		return false
	}
	for _, list := range lists {
		if !slices.Contains(list, host) {
			return false
		}
	}
	return true
}

// JudgeFetch judges the fetch of one slot whose allowed media types are
// types. It answers the code of a finding, or the output to store.
func JudgeFetch(resp Response, err error, types []string, maxBytes int64) (rbrecord.Code, *StoredOutput) {
	switch {
	case errors.Is(err, ErrWallClock):
		return rbrecord.FetchFailed, nil
	case 300 <= resp.Status && resp.Status < 400:
		return rbrecord.RedirectRefused, nil
	case resp.Status != 200:
		return rbrecord.FetchFailed, nil
	case (err == nil || resp.MediaTypeChecked || resp.MediaType != "") && !slices.Contains(types, resp.MediaType):
		return rbrecord.OutputTypeMismatch, nil
	case int64(len(resp.Body)) > maxBytes:
		return rbrecord.OutputTooLarge, nil
	case err != nil:
		return rbrecord.FetchFailed, nil
	}
	return "", &StoredOutput{SHA256: rbjson.ByteDigest(resp.Body), MediaType: resp.MediaType,
		Size: int64(len(resp.Body)), BodyB64: encodeBytes(resp.Body)}
}

// ReadyOutcome decides the receipt that settles T-ready, from the
// settlement and the ready-evidence and fetch findings in slot order. An
// unreadable usage leaves the attempt uncertain with its reservation kept.
// Otherwise the attempt settles, under the first finding that stops, then a
// usage disagreement, then the first finding that does not stop.
func ReadyOutcome(s rbpack.Settlement, findings []rbrecord.Code) (status string, code rbrecord.Code) {
	if s.Code == string(rbrecord.UsageUnreadable) {
		return "uncertain", rbrecord.UsageUnreadable
	}
	for _, f := range findings {
		if stopping[f] {
			return "settled", f
		}
	}
	if s.Code != "" {
		return "settled", rbrecord.Code(s.Code)
	}
	if len(findings) > 0 {
		return "settled", findings[0]
	}
	return "settled", ""
}

// Delivery is complete when every slot is published, none when no slot is,
// and partial otherwise.
func Delivery(published, slots int) string {
	switch {
	case published == 0:
		return "none"
	case published == slots:
		return "complete"
	}
	return "partial"
}

// jsonBody admits only complete provider evidence.
func (resp Response) jsonBody(readErr error) (map[string]json.RawMessage, bool, bool) {
	if readErr != nil {
		return nil, false, false
	}
	return strictJSON(resp.Body)
}

// strictJSON reads a provider body as strict JSON: one UTF-8 JSON value,
// with no NaN or Infinity (which encoding/json refuses) and no member name
// repeated within an object. It answers the members of an object.
func strictJSON(body []byte) (members map[string]json.RawMessage, object, ok bool) {
	if len(body) > maxAnswerBytes || !utf8.Valid(body) || !json.Valid(body) || walkUnique(json.NewDecoder(bytes.NewReader(body))) != nil {
		return nil, false, false
	}
	if trimmed := bytes.TrimLeft(body, " \t\r\n"); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false, true
	}
	if err := json.Unmarshal(body, &members); err != nil {
		return nil, false, false
	}
	return members, true, true
}

var errRepeated = errors.New("repeated member name")

// walkUnique reads one JSON value and refuses a repeated member name at any
// depth, so that no reading of the body is ambiguous.
func walkUnique(d *json.Decoder) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	switch t {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return err
			}
			key, _ := k.(string)
			if seen[key] {
				return errRepeated
			}
			seen[key] = true
			if err := walkUnique(d); err != nil {
				return err
			}
		}
		_, err = d.Token()
	case json.Delim('['):
		for d.More() {
			if err := walkUnique(d); err != nil {
				return err
			}
		}
		_, err = d.Token()
	}
	return err
}

// lookup reads a dotted path of member names in a strict object.
func lookup(members map[string]json.RawMessage, path string) (json.RawMessage, bool) {
	for {
		key, rest, nested := strings.Cut(path, ".")
		raw, ok := members[key]
		if !ok || !nested {
			return raw, ok
		}
		members = nil
		if t := bytes.TrimLeft(raw, " \t\r\n"); len(t) == 0 || t[0] != '{' || json.Unmarshal(raw, &members) != nil {
			return nil, false
		}
		path = rest
	}
}

// jobID reads the job id at path: a JSON string of 1-256 characters that is
// encodable as UTF-8 (no lone surrogate).
func jobID(members map[string]json.RawMessage, path string) (string, bool) {
	raw, ok := lookup(members, path)
	if !ok {
		return "", false
	}
	id, ok := jsonString(raw)
	n := utf8.RuneCountInString(id)
	return id, ok && n >= 1 && n <= 256
}

// stringArray reads a JSON array of strings, each encodable as UTF-8.
func stringArray(raw json.RawMessage) ([]string, bool) {
	var items []json.RawMessage
	if t := bytes.TrimLeft(raw, " \t\r\n"); len(t) == 0 || t[0] != '[' || json.Unmarshal(raw, &items) != nil {
		return nil, false
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := jsonString(item)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// jsonString decodes one JSON string token strictly: a lone surrogate
// escape, which has no UTF-8 encoding, is refused rather than replaced.
func jsonString(raw json.RawMessage) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' || !utf8.Valid(raw) {
		return "", false
	}
	in := raw[1 : len(raw)-1]
	var out strings.Builder
	for i := 0; i < len(in); {
		c := in[i]
		switch {
		case c < 0x20 || c == '"':
			return "", false
		case c != '\\':
			out.WriteByte(c)
			i++
			continue
		}
		if i+1 >= len(in) {
			return "", false
		}
		switch e := in[i+1]; e {
		case '"', '\\', '/':
			out.WriteByte(e)
		case 'b':
			out.WriteByte('\b')
		case 'f':
			out.WriteByte('\f')
		case 'n':
			out.WriteByte('\n')
		case 'r':
			out.WriteByte('\r')
		case 't':
			out.WriteByte('\t')
		case 'u':
			r, ok := hex4(in[i+2:])
			if !ok {
				return "", false
			}
			i += 6
			if utf16.IsSurrogate(r) {
				if r >= 0xDC00 || len(in) < i+2 || in[i] != '\\' || in[i+1] != 'u' {
					return "", false
				}
				low, ok := hex4(in[i+2:])
				if !ok || low < 0xDC00 || low > 0xDFFF {
					return "", false
				}
				r = utf16.DecodeRune(r, low)
				i += 6
			}
			out.WriteRune(r)
			continue
		default:
			return "", false
		}
		i += 2
	}
	return out.String(), true
}

func hex4(b []byte) (rune, bool) {
	if len(b) < 4 {
		return 0, false
	}
	var r rune
	for _, c := range b[:4] {
		r <<= 4
		switch {
		case '0' <= c && c <= '9':
			r |= rune(c - '0')
		case 'a' <= c && c <= 'f':
			r |= rune(c - 'a' + 10)
		case 'A' <= c && c <= 'F':
			r |= rune(c - 'A' + 10)
		default:
			return 0, false
		}
	}
	return r, true
}

func encodeBytes(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
