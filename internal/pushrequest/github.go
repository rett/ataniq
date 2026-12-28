package pushrequest

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// api talks to the REST interface of GitHub about the runs of one repository.
type api struct {
	client *http.Client
	base   string // the fixed host, without a slash at its end
	repo   string // OWNER/NAME
	flow   string // the file name of the test workflow
	login
}

const (
	apiTimeout = 30 * time.Second
	maxAnswer  = 8 << 20
	// maxPages bounds the pages of one listing, 100 entries each.
	maxPages = 10
	// maxAttempts bounds the attempts of one run that are looked at.
	maxAttempts = 20
)

// newClient returns a client that takes no proxy from the environment and
// follows no redirect: a redirect would send the token where the answer says.
func newClient() *http.Client {
	return &http.Client{
		Timeout: apiTimeout,
		Transport: &http.Transport{
			Proxy:               nil,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout: apiTimeout,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func newAPI(s *Settings, now func() time.Time) *api {
	return &api{client: newClient(), base: apiBase, repo: s.GitHub.Owner + "/" + s.GitHub.Name, flow: s.Workflow, login: login{app: s.App, now: now}}
}

// apiError is an answer other than the one that was asked for. It holds the
// status, whether a rate limit was the reason, and nothing of the answer's text.
type apiError struct {
	status  int
	limited bool
}

// rateLimited knows a rate limit, which GitHub answers with 429 or with 403 and
// one of these headers. A 403 without them is about permissions.
func rateLimited(resp *http.Response) bool {
	return resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode == http.StatusForbidden &&
		(resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0"))
}

func (e *apiError) Error() string { return fmt.Sprintf("GitHub answered with status %d", e.status) }

// errNoAnswer means that no whole answer came. For a start it means that the
// start may have been made.
var errNoAnswer = errors.New("GitHub gave no whole answer")

// get renews the token even between pages of a long listing.
func (a *api) get(ctx context.Context, path string, query url.Values, into any) error {
	target := "/repos/" + a.repo + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	token, err := a.runToken(ctx)
	if err != nil {
		return err
	}
	data, err := a.request(ctx, token, http.MethodGet, target, nil, http.StatusOK)
	if err != nil {
		return err
	}
	if into != nil && json.Unmarshal(data, into) != nil {
		return errNoAnswer
	}
	return nil
}

// request returns the bounded body even on failure. An installation token
// in a refused answer still needs revoking.
func (a *api) request(ctx context.Context, auth secret, method, path string, body any, ok ...int) ([]byte, error) {
	var send io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		send = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, send)
	if err != nil {
		return nil, errors.New("the address of a GitHub request is not valid")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+auth())
	req.Header.Set("User-Agent", "push-request")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		// The error of the client can hold text of the other side.
		return nil, errNoAnswer
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	good := false
	for _, s := range ok {
		good = good || resp.StatusCode == s
	}
	if !good {
		return data, &apiError{status: resp.StatusCode, limited: rateLimited(resp)}
	}
	if err != nil || len(data) > maxAnswer {
		return data, errNoAnswer
	}
	return data, nil
}

// ghRun is what is read of a run.
type ghRun struct {
	ID         int64  `json:"id"`
	HeadBranch string `json:"head_branch"`
	HeadSHA    string `json:"head_sha"`
	Path       string `json:"path"`
	Event      string `json:"event"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Attempt    int    `json:"run_attempt"`
}

// ghJob is what is read of a job of a run.
type ghJob struct {
	ID         int64    `json:"id"`
	Name       string   `json:"name"`
	Status     string   `json:"status"`
	Conclusion string   `json:"conclusion"`
	Steps      []ghStep `json:"steps"`
}

type ghStep struct {
	Conclusion string `json:"conclusion"`
}

// The events that the runs of the test workflow start by.
const (
	eventStart = "workflow_dispatch"
	eventPush  = "push"
)

// runs reads newest first through the lower bound of the start. A missing
// page, a moving boundary or an exhausted page budget leaves no verdict.
// The caller still keeps ids seen before an error. An empty event or branch
// stands for any.
func (a *api) runs(ctx context.Context, event, branch, commit string, after int64) ([]ghRun, error) {
	q := url.Values{"per_page": {"100"}}
	for name, value := range map[string]string{"event": event, "branch": branch, "head_sha": commit} {
		if value != "" {
			q.Set(name, value)
		}
	}
	var runs []ghRun
	total := -1
	for page := 1; page <= maxPages; page++ {
		var list struct {
			Total *int     `json:"total_count"`
			Runs  *[]ghRun `json:"workflow_runs"`
		}
		q.Set("page", strconv.Itoa(page))
		if err := a.get(ctx, "/actions/workflows/"+a.flow+"/runs", q, &list); err != nil {
			return runs, err
		}
		if list.Runs == nil {
			return runs, errNoAnswer
		}
		moved := list.Total == nil || *list.Total < 0 || (page > 1 && *list.Total != total)
		if !moved {
			total = *list.Total
		}
		// A run that came in between two pages moves the rows. Every row that
		// names a run and its commit is kept all the same, even one that was
		// not asked for, and the listing as a whole gives no verdict.
		for _, r := range *list.Runs {
			if r.ID <= 0 || !isCommitID(r.HeadSHA) {
				moved = true
				continue
			}
			if (event != "" && r.Event != event) || (branch != "" && r.HeadBranch != branch) || (commit != "" && r.HeadSHA != commit) {
				moved = true
			}
			moved = moved || (len(runs) > 0 && r.ID >= runs[len(runs)-1].ID)
			runs = append(runs, r)
		}
		if moved || len(runs) > total {
			return runs, errNoAnswer
		}
		if len(runs) == total || (len(runs) > 0 && runs[len(runs)-1].ID <= after) {
			return runs, nil
		}
		if len(*list.Runs) == 0 {
			break
		}
	}
	return runs, errNoAnswer
}

// start asks GitHub to start the test workflow on a branch.
func (a *api) start(ctx context.Context, branch string, token secret) error {
	_, err := a.request(ctx, token, http.MethodPost, "/repos/"+a.repo+"/actions/workflows/"+a.flow+"/dispatches",
		map[string]string{"ref": branch}, http.StatusNoContent, http.StatusOK)
	return err
}

// run reads a run, or one attempt of it. With an error it returns what an
// incomplete answer said of the run all the same.
func (a *api) run(ctx context.Context, id int64, attempt int) (ghRun, error) {
	path := "/actions/runs/" + strconv.FormatInt(id, 10)
	if attempt > 0 {
		path += "/attempts/" + strconv.Itoa(attempt)
	}
	var r ghRun
	if err := a.get(ctx, path, nil, &r); err != nil {
		return ghRun{}, err
	}
	if r.ID != id {
		return ghRun{}, errNoAnswer
	}
	if !isCommitID(r.HeadSHA) || r.HeadBranch == "" || r.Event == "" || r.Path == "" ||
		r.Status == "" || (r.Status == "completed" && r.Conclusion == "") ||
		r.Attempt < 1 || (attempt > 0 && r.Attempt != attempt) {
		return r, errNoAnswer
	}
	return r, nil
}

func (a *api) jobs(ctx context.Context, id int64, attempt int) ([]ghJob, error) {
	var jobs []ghJob
	seen := map[int64]bool{}
	total := -1
	for page := 1; page <= maxPages; page++ {
		var list struct {
			Total *int     `json:"total_count"`
			Jobs  *[]ghJob `json:"jobs"`
		}
		path := fmt.Sprintf("/actions/runs/%d/attempts/%d/jobs", id, attempt)
		q := url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}
		if err := a.get(ctx, path, q, &list); err != nil {
			return nil, err
		}
		if list.Jobs == nil || list.Total == nil || *list.Total < 0 || (page > 1 && *list.Total != total) {
			return nil, errNoAnswer
		}
		total = *list.Total
		for _, j := range *list.Jobs {
			if j.ID <= 0 || seen[j.ID] || j.Name == "" || j.Status != "completed" || j.Conclusion == "" || j.Steps == nil {
				return nil, errNoAnswer
			}
			seen[j.ID] = true
		}
		if len(jobs)+len(*list.Jobs) > total {
			return nil, errNoAnswer
		}
		jobs = append(jobs, *list.Jobs...)
		if len(jobs) == total {
			return jobs, nil
		}
		if len(*list.Jobs) == 0 {
			break
		}
	}
	return nil, errNoAnswer
}

// judge says how a run stands: RunPassed, RunFailed, RunBroken or RunWaits,
// with a detail. It looks at every attempt, because somebody can repeat a run
// on GitHub's pages: an attempt that failed stays a failure, whatever came
// after it. An empty event or branch stands for any. An error means that GitHub
// was not read; read holds even then what an answer said of the run.
func (a *api) judge(ctx context.Context, id int64, event, branch, commit string, names []string) (judged, error) {
	newest, err := a.run(ctx, id, 0)
	if err != nil {
		return judged{read: newest}, err
	}
	if event == "" {
		event = newest.Event
	}
	if branch == "" {
		branch = newest.HeadBranch
	}
	if newest.HeadSHA != commit || newest.HeadBranch != branch || newest.Event != event || !a.isFlow(newest.Path) {
		return judged{word: RunBroken, detail: "other-run", read: newest}, nil
	}
	if newest.Attempt > maxAttempts {
		return judged{read: newest}, errNoAnswer
	}
	for n := 1; n <= newest.Attempt; n++ {
		r := newest
		if n < newest.Attempt {
			if r, err = a.run(ctx, id, n); err != nil {
				return judged{read: newest}, err
			}
		}
		if r.HeadSHA != commit || r.HeadBranch != branch || r.Event != event || !a.isFlow(r.Path) {
			return judged{read: newest}, errNoAnswer
		}
		if r.Status != "completed" {
			if n < newest.Attempt {
				return judged{read: newest}, errNoAnswer
			}
			return judged{word: RunWaits, detail: "running", read: newest}, nil
		}
		jobs, err := a.jobs(ctx, id, n)
		if err != nil {
			return judged{read: newest}, err
		}
		word, detail := judgeAttempt(r, jobs, names)
		if word == RunFailed || n == newest.Attempt {
			v := judged{word: word, detail: detail, read: newest}
			if word != RunPassed {
				v.failed = notPassed(jobs, names)
			}
			return v, nil
		}
	}
	return judged{read: newest}, errNoAnswer
}

// isFlow reports whether a run's path is the test workflow, with or without
// the ref that GitHub may put behind it.
func (a *api) isFlow(path string) bool {
	want := ".github/workflows/" + a.flow
	return path == want || (len(path) > len(want) && path[:len(want)+1] == want+"@")
}

// judgeAttempt judges one attempt that has ended. A test failed only where a
// step of a job failed: a job without such a step lost its machine, ran out
// of GitHub's time or was cancelled, and says nothing about the commit.
func judgeAttempt(r ghRun, jobs []ghJob, names []string) (Word, string) {
	passed := map[string]bool{}
	for _, j := range jobs {
		ok := j.Status == "completed" && j.Conclusion == "success"
		before, seen := passed[j.Name]
		passed[j.Name] = ok && (before || !seen)
		if j.failed() {
			return RunFailed, "test"
		}
	}
	if r.Conclusion != "success" {
		return RunBroken, "no-verdict"
	}
	// A run can end well although a job did not, when its file allows that.
	// The jobs that the settings name must have passed all the same.
	word, detail := RunPassed, ""
	for _, n := range names {
		if !passed[n] {
			word, detail = RunBroken, "job-missing"
		}
	}
	return word, detail
}

// notPassed names the jobs of an attempt that did not pass, in the form of a
// result: first those with a step that failed, then the others. A job that the
// workflow skipped is named only when the settings name it, and so is a job of
// the settings that is not there at all.
func notPassed(jobs []ghJob, names []string) []string {
	var first, then []string
	there := map[string]bool{}
	for _, j := range jobs {
		there[j.Name] = true
		switch {
		case j.failed():
			first = append(first, j.Name)
		case j.Status == "completed" && j.Conclusion == "success":
		case j.Conclusion == "skipped" && !slices.Contains(names, j.Name):
		default:
			then = append(then, j.Name)
		}
	}
	for _, n := range names {
		if !there[n] {
			then = append(then, n)
		}
	}
	return fitJobs(append(first, then...))
}

// failed reports whether a step of the job failed.
func (j ghJob) failed() bool {
	for _, st := range j.Steps {
		if st.Conclusion == "failure" {
			return true
		}
	}
	return false
}
