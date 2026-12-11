// Package devstandin is the scratch machine's stand-in provider for the
// render broker's end-to-end proof: an implementation of rbstate.Transport
// that answers submit, poll and fetch the way an installed pack's generator
// rules expect, in process, so that a dev broker runs a whole launch to its
// settlement with no network and no paid key.
//
// It is never part of a release. The package itself carries no build tag, so
// its tests run with every suite, but the only importer is the dev launch
// build of cmd/ataniq-render (its file built with linux and ataniq_devlaunch),
// and the untagged closure of every command is held free of it
// (tests/render_standin_test.go).
//
// For each pack of generator-rules/1 with a submit-poll-fetch/1 operation it
// answers, keyed by the request's host and path:
//
//   - a submit (POST to a service host and the pack's submit path, carrying
//     the pack's submit key header) with 200 and the job id and the exact
//     poll URL at the pack's job_id_path and polling_url_path. The job id
//     carries the request's image count, width, height and output format, so
//     that a broker restarted mid-job polls a job the stand-in still knows;
//   - a poll of a job with 200 and the first pending state for the first
//     Options.PendingPolls polls this process sees of it, then with the ready
//     state, one result address per image on the pack's first download host
//     (or Options.DownloadHost), and the usage fields at ready: cost as the
//     derived units times credits_per_unit and output megapixels rounded as
//     the pack rounds them, so the settlement agrees with the derived units;
//   - a fetch of a result address, with no credential, with 200, the media
//     type of the job's format and a small body that starts with the type's
//     magic bytes.
//
// A request the stand-in cannot read (a wrong method, a credential on a
// fetch, a missing key header) answers an error, which the core treats as
// possibly sent; an unknown endpoint or job answers 404 and a body it cannot
// read 422, which the core judges as it judges a provider. Nothing is ever
// written to a socket, and the request's key label is never looked up.
package devstandin

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/big"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbpack"
	"ataniq/internal/renderbroker/rbstate"
)

// ErrRefused is the answer to a request the stand-in does not take: a wrong
// method for its step, a credential on a fetch or no key header on a submit
// or poll. The core treats it as possibly sent.
var ErrRefused = errors.New("devstandin: request refused")

// ResultPath is the path prefix of every result address the stand-in hands
// out: https://HOST/stand-in/JOB/INDEX.
const ResultPath = "/stand-in/"

// DefaultPendingPolls is the number of pending answers before ready when
// Options names none.
const DefaultPendingPolls = 1

// Options configures the stand-in.
type Options struct {
	// PendingPolls is how many polls of a job answer pending before it is
	// ready; zero takes DefaultPendingPolls and a negative value none.
	PendingPolls int
	// DownloadHost is the host of the result addresses; empty takes each
	// pack's first download host. It must be one of the pack's download
	// hosts and of the envelope's hosts.download, or the core refuses the
	// fetch (DOWNLOAD_HOST_NOT_ALLOWED).
	DownloadHost string
}

// Transport is the stand-in provider.
type Transport struct {
	packs   []*pack
	pending int
	prefix  string

	mu    sync.Mutex
	next  int64
	polls map[string]int
}

// pack is what the stand-in reads of one pack's generator.json.
type pack struct {
	name                  string
	hosts, download       []string
	resultHost            string
	submitPath, pollPath  string
	submitAuth, pollAuth  string
	queryName             string
	jobIDPath, pollingURL string
	statusPath, resultURL string
	pending               []string
	ready                 string
	mediaTypes            map[string]string
	count, width, height  string
	format                string
	tierPixels            int64
	creditsPerUnit        int64
	costPath, mpPath      string
	mpPixels, mpDecimals  int64
}

// generator is the part of generator.json the stand-in reads.
type generator struct {
	Name    string `json:"name"`
	Rules   string `json:"rules"`
	Service struct {
		Hosts         []string `json:"hosts"`
		DownloadHosts []string `json:"download_hosts"`
	} `json:"service"`
	Transport struct {
		Submit struct {
			Method     string  `json:"method"`
			Path       string  `json:"path"`
			AuthHeader *string `json:"auth_header"`
		} `json:"submit"`
		Poll struct {
			Method     string  `json:"method"`
			Path       string  `json:"path"`
			QueryName  string  `json:"query_name"`
			AuthHeader *string `json:"auth_header"`
		} `json:"poll"`
	} `json:"transport"`
	Operation struct {
		Kind           string   `json:"kind"`
		JobIDPath      string   `json:"job_id_path"`
		PollingURLPath string   `json:"polling_url_path"`
		StatusPath     string   `json:"status_path"`
		ResultURLsPath string   `json:"result_urls_path"`
		Pending        []string `json:"pending"`
		Ready          string   `json:"ready"`
	} `json:"operation"`
	Limits struct {
		MediaTypes map[string]string `json:"media_types"`
	} `json:"limits"`
	Request struct {
		FormatField string `json:"format_field"`
	} `json:"request"`
	Units struct {
		Derivation struct {
			Kind        string `json:"kind"`
			CountField  string `json:"count_field"`
			WidthField  string `json:"width_field"`
			HeightField string `json:"height_field"`
			TierPixels  int64  `json:"tier_pixels"`
		} `json:"derivation"`
	} `json:"units"`
	Usage struct {
		Kind             string `json:"kind"`
		CreditsPerUnit   int64  `json:"credits_per_unit"`
		OutputMPPixels   int64  `json:"output_mp_pixels"`
		OutputMPDecimals int64  `json:"output_mp_decimals"`
		Fields           []struct {
			Path string `json:"path"`
			Role string `json:"role"`
		} `json:"fields"`
	} `json:"usage"`
}

// New makes the stand-in for the pack directories, by name, in the form
// rbstate.Deps.Packs takes them. A directory whose generator.json is not a
// pack the stand-in can answer for is left out (Skipped names it); the
// broker refuses an unsupported pack on its own.
func New(packs map[string]fs.FS, o Options) (*Transport, error) {
	if o.DownloadHost != "" && !rbjson.ValidHostname(o.DownloadHost) {
		return nil, fmt.Errorf("devstandin: %q is not a host name", o.DownloadHost)
	}
	var nonce [6]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, fmt.Errorf("devstandin: %w", err)
	}
	t := &Transport{pending: o.PendingPolls, prefix: "standin-" + hex.EncodeToString(nonce[:]), polls: map[string]int{}}
	if t.pending == 0 {
		t.pending = DefaultPendingPolls
	}
	for _, name := range slices.Sorted(maps.Keys(packs)) {
		p, err := readPack(name, packs[name], o.DownloadHost)
		if err != nil {
			continue
		}
		t.packs = append(t.packs, p)
	}
	return t, nil
}

// Packs answers the names of the pack directories the stand-in answers for,
// sorted.
func (t *Transport) Packs() []string {
	names := make([]string, 0, len(t.packs))
	for _, p := range t.packs {
		names = append(names, p.name)
	}
	return names
}

// readPack reads the pack directory fsys, which must hold a generator.json
// of generator-rules/1 that the stand-in can answer for.
func readPack(name string, fsys fs.FS, downloadHost string) (*pack, error) {
	raw, err := fs.ReadFile(fsys, "generator.json")
	if err != nil {
		return nil, err
	}
	var g generator
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, err
	}
	d, u := g.Units.Derivation, g.Usage
	p := &pack{name: name, hosts: g.Service.Hosts, download: g.Service.DownloadHosts,
		submitPath: g.Transport.Submit.Path, pollPath: g.Transport.Poll.Path, queryName: g.Transport.Poll.QueryName,
		jobIDPath: g.Operation.JobIDPath, pollingURL: g.Operation.PollingURLPath, statusPath: g.Operation.StatusPath,
		resultURL: g.Operation.ResultURLsPath, pending: g.Operation.Pending, ready: g.Operation.Ready,
		mediaTypes: g.Limits.MediaTypes, count: d.CountField, width: d.WidthField, height: d.HeightField,
		format: g.Request.FormatField, tierPixels: d.TierPixels, creditsPerUnit: u.CreditsPerUnit,
		mpPixels: u.OutputMPPixels, mpDecimals: u.OutputMPDecimals}
	for _, f := range u.Fields {
		switch f.Role {
		case "cost":
			p.costPath = f.Path
		case "output-megapixels":
			p.mpPath = f.Path
		}
	}
	if a := g.Transport.Submit.AuthHeader; a != nil {
		p.submitAuth = *a
	}
	if a := g.Transport.Poll.AuthHeader; a != nil {
		p.pollAuth = *a
	}
	p.resultHost = downloadHost
	if p.resultHost == "" && len(p.download) > 0 {
		p.resultHost = p.download[0]
	}
	switch {
	case g.Rules != "generator-rules/1", g.Operation.Kind != "submit-poll-fetch/1",
		d.Kind != "per-image-tier/1", u.Kind != "fields-at-phase/1":
		return nil, errors.New("not a pack of the supported rules")
	case g.Transport.Submit.Method != "POST", g.Transport.Poll.Method != "GET",
		p.submitAuth == "", p.pollAuth == "", p.queryName == "":
		return nil, errors.New("not the supported transport")
	case len(p.hosts) == 0, !slices.Contains(p.download, p.resultHost), len(p.pending) == 0, p.ready == "",
		p.jobIDPath == "", p.pollingURL == "", p.statusPath == "", p.resultURL == "":
		return nil, errors.New("not the supported operation")
	case p.tierPixels <= 0, p.creditsPerUnit <= 0, p.mpPixels <= 0, p.mpDecimals < 0, p.mpDecimals > 24,
		p.costPath == "", p.mpPath == "", p.count == "", p.width == "", p.height == "", p.format == "":
		return nil, errors.New("not the supported units and usage")
	}
	return p, nil
}

// Send answers one request.
func (t *Transport) Send(r rbstate.Request) (rbstate.Response, error) {
	u, ok := parseURL(r.URL)
	if !ok {
		return rbstate.Response{}, ErrRefused
	}
	switch r.Op {
	case "submit":
		return t.submit(r, u)
	case "poll":
		return t.poll(r, u)
	case "fetch":
		return t.fetch(r, u)
	}
	return rbstate.Response{}, ErrRefused
}

// submit accepts a job of a pack whose service host and submit path the
// request names.
func (t *Transport) submit(r rbstate.Request, u *url.URL) (rbstate.Response, error) {
	p := t.find(func(p *pack) bool { return slices.Contains(p.hosts, u.Host) && u.Path == p.submitPath })
	switch {
	case p == nil:
		return notFound("no stand-in endpoint")
	case r.Method != "POST" || r.AuthHeader == nil || *r.AuthHeader != p.submitAuth || u.RawQuery != "":
		return rbstate.Response{}, ErrRefused
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(r.Body, &body); err != nil {
		return answer(422, map[string]any{"detail": "stand-in: the body is not a JSON object"})
	}
	var j job
	if !integer(body[p.count], &j.count) || !integer(body[p.width], &j.width) || !integer(body[p.height], &j.height) ||
		json.Unmarshal(body[p.format], &j.format) != nil || !token(j.format) || p.mediaTypes[j.format] == "" ||
		j.count < 1 || j.width < 1 || j.height < 1 {
		return answer(422, map[string]any{"detail": "stand-in: the body does not name a count, a size and a format"})
	}
	t.mu.Lock()
	t.next++
	j.serial = t.next
	t.mu.Unlock()
	j.prefix = t.prefix
	id := j.id()
	out := map[string]any{}
	set(out, p.jobIDPath, id)
	set(out, p.pollingURL, "https://"+u.Host+p.pollPath+"?"+p.queryName+"="+rbpack.QueryValue(id))
	return answer(200, out)
}

// poll answers pending for the job's first polls and then ready.
func (t *Transport) poll(r rbstate.Request, u *url.URL) (rbstate.Response, error) {
	p := t.find(func(p *pack) bool { return slices.Contains(p.hosts, u.Host) && u.Path == p.pollPath })
	if p == nil {
		return notFound("no stand-in endpoint")
	}
	if r.Method != "GET" || r.AuthHeader == nil || *r.AuthHeader != p.pollAuth || r.Body != nil {
		return rbstate.Response{}, ErrRefused
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != 1 || len(q[p.queryName]) != 1 {
		return notFound("no job named")
	}
	id := q[p.queryName][0]
	j, ok := parseJob(id)
	if !ok || p.mediaTypes[j.format] == "" {
		return notFound("no such job")
	}
	t.mu.Lock()
	seen, known := t.polls[id]
	if !known && j.prefix != t.prefix {
		// A job of an earlier process: its pending polls are behind it.
		seen = t.pending
	}
	t.polls[id] = seen + 1
	t.mu.Unlock()
	out := map[string]any{}
	set(out, p.jobIDPath, id)
	if seen < t.pending {
		set(out, p.statusPath, p.pending[0])
		return answer(200, out)
	}
	urls := make([]string, 0, j.count)
	for i := int64(1); i <= j.count; i++ {
		urls = append(urls, "https://"+p.resultHost+ResultPath+id+"/"+strconv.FormatInt(i, 10))
	}
	set(out, p.statusPath, p.ready)
	set(out, p.resultURL, urls)
	tier := 1 + (j.width*j.height-1)/p.tierPixels
	cost := new(big.Int).Mul(big.NewInt(j.count*tier), big.NewInt(p.creditsPerUnit))
	set(out, p.costPath, json.RawMessage(cost.String()))
	pixels := new(big.Int).Mul(big.NewInt(j.count), new(big.Int).Mul(big.NewInt(j.width), big.NewInt(j.height)))
	mp := new(big.Rat).SetFrac(pixels, big.NewInt(p.mpPixels))
	set(out, p.mpPath, json.RawMessage(mp.FloatString(int(p.mpDecimals))))
	return answer(200, out)
}

// fetch answers the output of one image of a job.
func (t *Transport) fetch(r rbstate.Request, u *url.URL) (rbstate.Response, error) {
	if r.Method != "GET" || r.AuthHeader != nil || r.Body != nil {
		return rbstate.Response{}, ErrRefused
	}
	rest, ok := strings.CutPrefix(u.Path, ResultPath)
	id, index, split := strings.Cut(rest, "/")
	j, known := parseJob(id)
	n, err := strconv.ParseInt(index, 10, 64)
	if !ok || !split || !known || err != nil || n < 1 || n > j.count || u.RawQuery != "" {
		return notFound("no such result")
	}
	p := t.find(func(p *pack) bool { return p.resultHost == u.Host && p.mediaTypes[j.format] != "" })
	if p == nil {
		return notFound("no stand-in download host")
	}
	media := p.mediaTypes[j.format]
	body := append(slices.Clone(magic[media]), "ATANIQ STAND-IN OUTPUT "+id+" "+index+"\n"...)
	return rbstate.Response{Status: 200, Body: body, MediaType: media}, nil
}

// magic are the leading bytes of a body of the media types the stand-in
// knows; another type's body has none.
var magic = map[string][]byte{
	"image/png":  {0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'},
	"image/jpeg": {0xff, 0xd8, 0xff},
	"image/webp": []byte("RIFF\x00\x00\x00\x00WEBP"),
}

// find answers the first pack, in name order, that match holds for.
func (t *Transport) find(match func(*pack) bool) *pack {
	for _, p := range t.packs {
		if match(p) {
			return p
		}
	}
	return nil
}

// job is what a job id carries.
type job struct {
	prefix               string
	serial               int64
	count, width, height int64
	format               string
}

// id is the job id: PREFIX-SERIAL-COUNTxWIDTHxHEIGHT-FORMAT, only letters,
// digits and hyphens.
func (j job) id() string {
	return fmt.Sprintf("%s-%d-%dx%dx%d-%s", j.prefix, j.serial, j.count, j.width, j.height, j.format)
}

// parseJob reads a job id the stand-in made, in this process or an earlier
// one.
func parseJob(id string) (job, bool) {
	parts := strings.Split(id, "-")
	if len(parts) != 5 || parts[0] != "standin" || len(parts[1]) != 12 || !token(parts[4]) {
		return job{}, false
	}
	if _, err := hex.DecodeString(parts[1]); err != nil {
		return job{}, false
	}
	j := job{prefix: parts[0] + "-" + parts[1], format: parts[4]}
	numbers := append([]string{parts[2]}, strings.Split(parts[3], "x")...)
	if len(numbers) != 4 {
		return job{}, false
	}
	for i, dst := range []*int64{&j.serial, &j.count, &j.width, &j.height} {
		n, err := strconv.ParseInt(numbers[i], 10, 64)
		if err != nil || n < 1 {
			return job{}, false
		}
		*dst = n
	}
	if j.width > (1<<62)/j.height || j.count > (1<<62)/(j.width*j.height) {
		return job{}, false
	}
	// The id must be the one spelling: no sign, no leading zero.
	return j, j.id() == id
}

// token reports whether s is 1 to 16 lower-case letters and digits.
func token(s string) bool {
	if len(s) == 0 || len(s) > 16 {
		return false
	}
	for _, c := range []byte(s) {
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9') {
			return false
		}
	}
	return true
}

// integer reads a JSON integer from 1 to 2^31-1.
func integer(raw json.RawMessage, dst *int64) bool {
	n, err := strconv.ParseInt(string(raw), 10, 32)
	if err != nil || n < 1 {
		return false
	}
	*dst = n
	return true
}

// set puts v at the dotted path in o, making the objects on the way.
func set(o map[string]any, path string, v any) {
	keys := strings.Split(path, ".")
	for _, k := range keys[:len(keys)-1] {
		next, ok := o[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			o[k] = next
		}
		o = next
	}
	o[keys[len(keys)-1]] = v
}

// answer is a JSON answer with the status.
func answer(status int, o map[string]any) (rbstate.Response, error) {
	body, err := json.Marshal(o)
	if err != nil {
		return rbstate.Response{}, err
	}
	return rbstate.Response{Status: status, Body: body, MediaType: "application/json"}, nil
}

func notFound(detail string) (rbstate.Response, error) {
	return answer(404, map[string]any{"detail": "stand-in: " + detail})
}

// parseURL reads an https URL with a host name and no user, port or
// fragment.
func parseURL(address string) (*url.URL, bool) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" || u.Opaque != "" ||
		!rbjson.ValidHostname(u.Host) {
		return nil, false
	}
	return u, true
}
