package rbpack

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"ataniq/internal/renderbroker/rbjson"
)

const vectorRoot = "../testdata/render-broker"
const packRoot = "vectors/flux-3-1/"

// Read the entire fixture once. The manifest and rules reader see the same
// bytes and the manifest uses the stored mode of each regular file.
func fixtureFS(t *testing.T, name string) (fstest.MapFS, []ManifestEntry) {
	t.Helper()
	dir := os.DirFS(path.Join(vectorRoot, packRoot, name))
	pack := fstest.MapFS{}
	var entries []ManifestEntry
	err := fs.WalkDir(dir, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		mode := info.Mode()
		item := ManifestEntry{Path: name, Mode: uint32(mode.Perm())}
		switch {
		case mode.IsDir():
			item.Type = "dir"
		case mode.IsRegular():
			item.Type = "file"
			item.Content, err = fs.ReadFile(dir, name)
			if err != nil {
				return err
			}
		default:
			t.Fatalf("unexpected fixture entry %q (%s)", name, mode)
		}
		pack[name] = &fstest.MapFile{Mode: mode, Data: item.Content}
		entries = append(entries, item)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return pack, entries
}

func TestRulesPacks(t *testing.T) {
	pins, err := os.ReadFile(vectorRoot + "/vectors/common/skill-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct{ Fixtures map[string]string }
	if err := json.Unmarshal(pins, &vectors); err != nil {
		t.Fatal(err)
	}
	verdicts := map[string]error{
		"pack-bad-param":          ErrUnsupported,
		"pack-empty-domain":       ErrUnsupported,
		"pack-fixture":            nil,
		"pack-huge-domain":        ErrUnsupported,
		"pack-missing-param":      ErrUnsupported,
		"pack-numeric-states":     nil,
		"pack-ready-pending":      ErrUnsupported,
		"pack-unlisted-reference": ErrUnsupported,
		"pack-unsupported":        ErrUnsupported,
	}
	for _, name := range slices.Sorted(maps.Keys(verdicts)) {
		t.Run(name, func(t *testing.T) {
			pack, entries := fixtureFS(t, name)
			_, digest, err := BuildManifest(".", entries)
			if err != nil || digest != vectors.Fixtures[packRoot+name] {
				t.Fatalf("fixture digest %s, want %s (error %v)", digest, vectors.Fixtures[packRoot+name], err)
			}
			_, err = LoadRules(pack)
			if err != verdicts[name] {
				t.Errorf("rules verdict %v, want %v", err, verdicts[name])
			}
		})
		delete(vectors.Fixtures, packRoot+name)
	}
	if len(vectors.Fixtures) != 0 {
		t.Fatalf("unaccounted pack digest(s): %v", vectors.Fixtures)
	}
}

func fixtureRules(t *testing.T) *Rules {
	t.Helper()
	pack, _ := fixtureFS(t, "pack-fixture")
	r, err := LoadRules(pack)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Replace one member in a private copy of the pinned JSON, so each support
// check is exercised independently of the fixture's whitespace or key order.
func changeMember(t *testing.T, pack fstest.MapFS, location string, value any) fstest.MapFS {
	t.Helper()
	root, err := rbjson.Parse(pack["generator.json"].Data)
	if err != nil {
		t.Fatal(err)
	}
	keys := strings.Split(location, ".")
	var parent any = root
	for _, k := range keys[:len(keys)-1] {
		switch container := parent.(type) {
		case map[string]any:
			parent = container[k]
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(container) {
				t.Fatalf("bad test location %s", location)
			}
			parent = container[i]
		default:
			t.Fatalf("bad test location %s", location)
		}
	}
	obj, ok := parent.(map[string]any)
	if !ok {
		t.Fatalf("bad test location %s", location)
	}
	obj[keys[len(keys)-1]] = value
	raw, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	return fstest.MapFS{"generator.json": {Data: raw}}
}

func TestRulesSupport(t *testing.T) {
	pack, _ := fixtureFS(t, "pack-fixture")
	for _, tc := range []struct {
		member    string
		value     any
		supported bool
	}{
		{"rules", "generator-rules/2", false},
		{"request.fields.prompt.params.unknown", true, false},
		{"request.fields.sync", map[string]any{"type": "integer", "required": false, "params": map[string]int{"minimum": 0, "maximum": 1}}, false},
		{"request.fields.width.params.multiple_of", 0, false},
		{"request.fields.width.params.minimum", 0, false},
		{"request.fields.seed.params.minimum", -5, true},
		{"units.max_per_request", 3, false},
		{"units.derivation.count_field", "seed", false},
		{"request.format_field", "prompt", false},
		{"request.fields.output_format.params.values", []string{"jpeg", "jpeg"}, false},
		{"request.fields.output_format.params.values", []string{"gif"}, false},
		{"request.reference_fields", []string{"reference_images", "reference_images"}, false},
		{"request.fields.reference_images.params.media_types.image/jpeg", "ff0", false},
		{"usage.fields.1.path", "cost", false},
		{"usage.fields.1.role", "cost", false},
		{"usage.fields.0.authoritative_phase", "submit", false},
		{"usage.credits_per_unit", 0, false},
		{"transport.submit.client_retries", 1, false},
		{"transport.fetch.auth_header", "x-key", false},
		{"transport.poll.redirects", "follow", false},
		{"operation.ready", 1, false},
		{"zero_charge.kind", "status/1", false},
	} {
		t.Run(tc.member, func(t *testing.T) {
			_, err := LoadRules(changeMember(t, pack, tc.member, tc.value))
			if tc.supported && err != nil || !tc.supported && err != ErrUnsupported {
				t.Errorf("with %v: %v", tc.value, err)
			}
		})
	}
}

func TestRulesBody(t *testing.T) {
	r := fixtureRules(t)
	body, err := rbjson.Parse([]byte(`{"prompt":"fox","num_images":2,"width":1040,"height":1024,"output_format":"png"}`))
	if err != nil {
		t.Fatal(err)
	}
	ref := map[string]any{"media_type": "image/png", "data_b64": "iVBORw0KGgpGQUtFLVJFRi0x", "sha256": "sha256:7b124fdf79b0e3e372fe353a41368bee2d28531f96c2b80e754dd91578c8c651"}
	body["reference_images"] = []any{ref, ref}
	want := Body{Images: 2, Width: 1040, Height: 1024, Tier: 2, Derived: 4, Format: "png", References: 2}
	if got, err := r.CheckBody(body); err != nil || got != want {
		t.Fatalf("CheckBody = %+v, %v; want %+v", got, err, want)
	}
	for _, tc := range []struct {
		k     string
		value any
		want  error
	}{
		{"prompt", strings.Repeat("雪", 2000), nil},
		{"prompt", strings.Repeat("雪", 2001), ErrBodyInvalid},
		{"prompt", "", ErrBodyInvalid},
		{"prompt", nil, ErrBodyInvalid},
		{"width", int64(1025), ErrBodyInvalid},
		{"width", true, ErrBodyInvalid},
		{"num_images", int64(5), ErrBodyInvalid},
		{"output_format", "PNG", ErrBodyInvalid},
		{"seed", "0", ErrBodyInvalid},
		{"sync", true, ErrBodyField},
		{"reference_images", []any{}, nil},
		{"reference_images", make([]any, 11), ErrBodyInvalid},
		{"reference_images", ref, ErrBodyInvalid},
		{"reference_images", []any{nil}, ErrBodyInvalid},
	} {
		input := maps.Clone(body)
		input[tc.k] = tc.value
		if _, err := r.CheckBody(input); err != tc.want {
			t.Errorf("%s: got %v, want %v", tc.k, err, tc.want)
		}
	}
	for _, tc := range []struct {
		k     string
		value any
	}{
		{"media_type", map[string]any{}},
		{"media_type", "image/jpeg"},
		{"media_type", "image/webp"},
		{"data_b64", nil},
		{"data_b64", "iVBORw0KGgpG\nQUtFLVJFRi0x"},
		{"data_b64", "iVBORw0KGgo!"},
		{"sha256", false},
		{"sha256", strings.Repeat("0", 64)},
		{"extra", ""},
	} {
		bad := maps.Clone(ref)
		bad[tc.k] = tc.value
		body["reference_images"] = []any{bad}
		if _, err := r.CheckBody(body); err != ErrBodyInvalid {
			t.Errorf("reference %s: got %v", tc.k, err)
		}
	}
	delete(body, "reference_images")
	delete(body, "prompt")
	if _, err := r.CheckBody(body); err != ErrBodyInvalid {
		t.Errorf("missing prompt: %v", err)
	}
	f := fieldRule{maxBytes: 1, magic: map[string][]byte{"test": {0xff}}}
	for _, data := range []string{"/w==", "/x==", "/w", "//8="} {
		item := map[string]any{"media_type": "test", "data_b64": data, "sha256": rbjson.ByteDigest([]byte{255})}
		if data == "//8=" {
			item["sha256"] = rbjson.ByteDigest([]byte{255, 255})
		}
		if f.validReference(item) != (data == "/w==") {
			t.Errorf("reference bytes %q", data)
		}
	}
}

func TestRulesSettlement(t *testing.T) {
	r := fixtureRules(t)
	for _, tc := range []struct {
		name                 string
		count, width, height int64
		cost, mp             string
		previous             int64
		latched              bool
		want                 Settlement
	}{
		{"absent", 2, 1024, 1024, "", "", 0, false, Settlement{Settled: 2}},
		{"exact", 2, 1024, 1024, "6.000000000", "2.10", 0, false, Settlement{Settled: 2}},
		{"exact-fraction", 1, 1024, 1024, "1.5", "1.05", 0, false, Settlement{Settled: 1, Code: "USAGE_DISAGREEMENT"}},
		{"ceil", 2, 1024, 1024, "6.000000001", "", 0, false, Settlement{Settled: 3, Overrun: 1, Code: "USAGE_DISAGREEMENT"}},
		{"below-float-resolution", 333333333, 1, 1, "999999999.000000001", "", 0, false, Settlement{Settled: 333333334, Overrun: 1, Code: "USAGE_DISAGREEMENT"}},
		{"half-up", 1, 1005, 1000, "", "1.01", 0, false, Settlement{Settled: 1}},
		{"half-down-refused", 1, 1005, 1000, "", "1.00", 0, false, Settlement{Settled: 1, Code: "USAGE_DISAGREEMENT"}},
		{"below-half", 1, 1004, 1000, "", "1.00", 0, false, Settlement{Settled: 1}},
		{"ceil-each-image", 2, 1025, 1024, "12", "2.10", 0, false, Settlement{Settled: 4}},
		{"limit", 1, 1, 1, "", "", maxUnits - 1, false, Settlement{Settled: 1}},
		{"overflow", 1, 1, 1, "", "", maxUnits, false, Settlement{Reserved: 1, Code: "USAGE_UNREADABLE"}},
		{"ceil-overflow", 1, 1, 1, "3.000000001", "", maxUnits - 1, false, Settlement{Reserved: 1, Code: "USAGE_UNREADABLE"}},
		{"latch-from-submit", 1, 1, 1, "", "", 0, true, Settlement{Reserved: 1, Code: "USAGE_UNREADABLE"}},
		{"unreadable-wins", 1, 1, 1, "4", "null", 0, false, Settlement{Reserved: 1, Code: "USAGE_UNREADABLE"}},
		{"exponent", 1, 1, 1, "1.2e1", "", 0, false, Settlement{Reserved: 1, Code: "USAGE_UNREADABLE"}},
		{"string", 1, 1, 1, `"12"`, "", 0, false, Settlement{Reserved: 1, Code: "USAGE_UNREADABLE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tier, units, ok := derive(tc.count, tc.width, tc.height)
			if !ok {
				t.Fatal("derivation overflow")
			}
			body := Body{Images: tc.count, Width: tc.width, Height: tc.height, Tier: tier, Derived: units}
			answer := map[string]json.RawMessage{}
			if tc.cost != "" {
				answer["cost"] = json.RawMessage(tc.cost)
			}
			if tc.mp != "" {
				answer["output_mp"] = json.RawMessage(tc.mp)
			}
			early := r.Readings("submit", map[string]json.RawMessage{"cost": []byte(`"unreadable"`)}, 100)
			ready := r.Readings("ready", answer, 100)
			got := r.Settle(body, append(early.Readings, ready.Readings...), tc.previous, tc.latched)
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	for _, tc := range []struct{ n, w, h, want int64 }{
		{maxUnits, 1, 1, maxUnits}, {1, maxUnits, 1, 1 << 33},
		{1, 1 << 26, 1 << 27, 0}, {maxUnits, tierPixels + 1, 1, 0}, {1, 1 << 36, 1 << 36, 0},
	} {
		_, got, ok := derive(tc.n, tc.w, tc.h)
		if ok != (tc.want != 0) || got != tc.want {
			t.Errorf("derive(%d, %d, %d): %d, %v", tc.n, tc.w, tc.h, got, ok)
		}
	}

	overflow := Body{Images: 1, Width: 1 << 36, Height: 1 << 36, Derived: 1}
	if got := r.Settle(overflow, nil, 0, false); got != (Settlement{Reserved: 1, Code: "USAGE_UNREADABLE"}) {
		t.Errorf("overflowed pixel product settled: %+v", got)
	}
	pack, _ := fixtureFS(t, "pack-fixture")
	precise, err := LoadRules(changeMember(t, pack, "usage.output_mp_decimals", int64(maxUnits)))
	if err != nil {
		t.Fatal(err)
	}
	body := Body{Images: 1, Width: 1005, Height: 1000, Derived: 1}
	for _, tc := range []struct{ mp, code string }{{"1.005", ""}, {"1.01", "USAGE_DISAGREEMENT"}} {
		ev := precise.Readings("ready", map[string]json.RawMessage{"output_mp": []byte(tc.mp)}, 64)
		if got := precise.Settle(body, ev.Readings, 0, false); got.Code != tc.code {
			t.Errorf("high precision MP %s: got %+v", tc.mp, got)
		}
	}
}

func TestRulesGrammar(t *testing.T) {
	for _, tc := range []struct {
		token string
		valid bool
	}{
		{"0", true}, {"0.000000001", true}, {"999999999.999999999", true},
		{"01", false}, {"1e0", false}, {"1E+2", false}, {`"12"`, false}, {"-0", false}, {"-1", false},
		{"1.", false}, {".1", false}, {"+1", false}, {"1\n", false}, {"null", false}, {"false", false},
		{"1000000000", false}, {"1.0000000000", false}, {strings.Repeat("1", 65), false},
	} {
		if validReading(tc.token) != tc.valid {
			t.Errorf("reading %q: want valid=%t", tc.token, tc.valid)
		}
	}
	for _, tc := range []struct{ id, want string }{
		{"", ""}, {"AZaz09-._~", "AZaz09-._~"}, {"a +/%?&=b", "a%20%2B%2F%25%3F%26%3Db"},
		{"❄é\x00", "%E2%9D%84%C3%A9%00"}, {"\n", "%0A"},
	} {
		if got := QueryValue(tc.id); got != tc.want {
			t.Errorf("QueryValue(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}
	pack, _ := fixtureFS(t, "pack-fixture")
	r, err := LoadRules(changeMember(t, pack, "usage.fields.0.path", "usage.cost"))
	if err != nil {
		t.Fatal(err)
	}
	answer := map[string]json.RawMessage{"usage": []byte(`{"cost":3.0}`), "output_mp": []byte("1.05")}
	ev := r.Readings("submit", answer, 4)
	if !ev.Exhausted || ev.BytesUsed != 3 || !slices.Equal(ev.Readings, []Reading{
		{Path: "usage.cost", Unit: "credits", Value: "3.0", Phase: "submit", Valid: true},
		{Path: "output_mp", Unit: "megapixels", Value: "[evidence-budget]", Phase: "submit"},
	}) {
		t.Fatalf("budgeted readings: %+v", ev)
	}
	if got := r.Readings("pending", answer, 100); len(got.Readings) != 0 {
		t.Fatalf("pending: %+v", got)
	}
	answer["usage"] = []byte(`{}`)
	answer["output_mp"] = []byte(`"` + strings.Repeat("雪", 64) + `"`)
	ev = r.Readings("ready", answer, 1000)
	if len(ev.Readings) != 1 || ev.Readings[0].Valid || ev.Readings[0].Value != `"`+strings.Repeat("雪", 63) {
		t.Fatalf("absent and oversized: %+v", ev)
	}
}

func TestRulesZeroCharge(t *testing.T) {
	r := fixtureRules(t)
	for _, tc := range []struct {
		qualified bool
		status    int
		raw       string
		match     bool
	}{
		{true, 402, `"Insufficient credits"`, true},
		{true, 402, `"Insufficient\u0020credits"`, true},
		{false, 402, `"Insufficient credits"`, false},
		{true, 422, `"Insufficient credits"`, false},
		{true, 402, `"insufficient credits"`, false},
		{true, 402, `["Insufficient credits"]`, false},
		{true, 402, `null`, false}, {true, 402, "", false},
	} {
		body := map[string]json.RawMessage{}
		if tc.raw != "" {
			body["detail"] = []byte(tc.raw)
		}
		if got := r.ZeroCharge(tc.qualified, tc.status, body); got != tc.match {
			t.Errorf("ZeroCharge(%t, %d, %s) = %t", tc.qualified, tc.status, tc.raw, got)
		}
	}
}
