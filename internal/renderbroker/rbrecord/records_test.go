package rbrecord

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
)

const vectorDir = "../testdata/render-broker/vectors"

type example struct {
	file, path, format string
	wire               json.RawMessage
}

// The vector and formats.md §4 inventories both contain twelve formats.
// Fail on an unfamiliar format or a signed object without a discriminator.
var vectorFormats = []string{
	"render-envelope/1", "render-qualify/1", "render-registration/1", "render-launch/1",
	"render-status/1", "render-receipts/1", "render-output/1", "render-stop/1",
	"render-reconcile/1", "render-job-lookup/1", "render-release/1", "render-receipt/1",
}

func eachVector(t *testing.T, visit func(example)) {
	t.Helper()
	for _, dir := range []string{"flux-3-1", "qargi", "common"} {
		files, err := filepath.Glob(filepath.Join(vectorDir, dir, "*.json"))
		if err != nil || len(files) == 0 {
			t.Fatalf("vectors in %s: %v", dir, err)
		}
		for _, file := range files {
			wire, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			walkVector(t, filepath.Base(file), "$", bytes.TrimSpace(wire), visit)
		}
	}
}

func walkVector(t *testing.T, file, path string, raw json.RawMessage, visit func(example)) {
	switch raw[0] {
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatal(file, path, err)
		}
		if f, ok := obj["format"]; ok {
			var name string
			if err := json.Unmarshal(f, &name); err != nil || !slices.Contains(vectorFormats, name) {
				t.Fatalf("%s %s: unclassified format %s", file, path, f)
			}
			visit(example{file, path, name, raw})
			return
		}
		if obj["signature"] != nil || strings.HasSuffix(path, ".record") {
			// The body-digest example has a member named signature. Section
			// 2.3 hashes that entire body, which is not a signed §4 record.
			if file == "canonical-json.json" && path == "$.preimages[2].value" {
				return
			}
			t.Fatalf("%s %s: unclassified record", file, path)
		}
		for _, k := range slices.Sorted(maps.Keys(obj)) {
			walkVector(t, file, path+"."+k, obj[k], visit)
		}
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			t.Fatal(file, path, err)
		}
		for i, v := range items {
			walkVector(t, file, fmt.Sprintf("%s[%d]", path, i), v, visit)
		}
	}
}

// These are negative inputs, not exceptions to closed decoding. Every other
// record, including one with a bad signature, must round-trip unchanged.
func malformedExample(e example) bool {
	switch e.file {
	case "50-malformed-launches.json":
		switch e.path {
		case "$.inputs.events[2].record", "$.inputs.events[3].record", // missing declared, extra Attempt_id
			"$.inputs.events[4].record", "$.inputs.events[5].record": // duplicate slot names
			return true
		}
	case "q13-malformed-receipts.json":
		// Other q13 cases break kind/status invariants with well-typed
		// fields. Those still round-trip for the consumer to verify.
		switch e.path {
		case "$.cases[4].inputs.stream[0]", // reserved is a string
			"$.cases[5].inputs.stream[0]",  // unknown status
			"$.cases[6].inputs.stream[0]",  // missing cumulative
			"$.cases[7].inputs.stream[0]",  // outputs is an object
			"$.cases[8].inputs.stream[0]",  // sequence zero
			"$.cases[9].inputs.stream[0]",  // extra member
			"$.cases[10].inputs.stream[0]", // null usage
			"$.cases[11].inputs.stream[0]", // reading without valid
			"$.cases[13].inputs.stream[0]", // negative overrun
			"$.cases[15].inputs.stream[0]": // provider is an array
			return true
		}
	case "q14-history-string-sequence.json":
		return e.path == "$.inputs.history[1]"
	case "q15-live-string-sequence.json":
		return e.path == "$.inputs.stream[1]"
	}
	return false
}

func TestCodecRoundTrip(t *testing.T) {
	seen := map[string]bool{}
	eachVector(t, func(e example) {
		seen[e.format] = true
		t.Run(e.file+"/"+e.path, func(t *testing.T) {
			r, err := Decode(e.wire)
			if malformedExample(e) {
				if err != rbjson.ErrMalformed {
					t.Fatalf("want MALFORMED, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("%s: %v", e.format, err)
			}
			want, err := rbjson.Canonicalize(e.wire)
			if err != nil {
				t.Fatal(err)
			}
			got, err := Encode(r)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("encoded %s\nwant %s", got, want)
			}
		})
	})
	for _, f := range vectorFormats {
		if !seen[f] {
			t.Errorf("no vector for %s", f)
		}
	}
}

func TestCodecMutations(t *testing.T) {
	// Build one mutation table per format from all positive examples. A
	// later example can populate nullable objects or previously empty arrays.
	tested := map[string]bool{}
	eachVector(t, func(e example) {
		if malformedExample(e) {
			return
		}
		root, err := rbjson.Parse(e.wire)
		if err != nil {
			t.Fatal(err)
		}
		check := func(name string) {
			t.Helper()
			key := strings.TrimSuffix(e.format, "/1") + "/" + name
			if tested[key] {
				return
			}
			tested[key] = true
			t.Run(key, func(t *testing.T) {
				wire, err := json.Marshal(root)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := Decode(wire); err != rbjson.ErrMalformed {
					t.Fatalf("%s %s: want MALFORMED, got %v", e.file, e.path, err)
				}
			})
		}
		mutateObject(root, "$", check)
	})
}

func mutateObject(obj map[string]any, path string, check func(string)) {
	keys := slices.Sorted(maps.Keys(obj))
	obj["unknown_member"] = true
	check(path + "/unknown")
	delete(obj, "unknown_member")
	for _, k := range keys {
		v := obj[k]
		field := path + "." + k
		delete(obj, k)
		check(field + "/missing")
		// None of the nullable fields has a boolean as its non-null type.
		obj[k] = true
		if _, ok := v.(bool); ok {
			obj[k] = "boolean"
		}
		check(field + "/type")
		obj[k] = v
		switch child := v.(type) {
		case map[string]any:
			if field != "$.request.body" {
				mutateObject(child, field, check)
			}
		case []any:
			for i, item := range child {
				child[i] = nil
				check(field + "[]/type")
				child[i] = item
				if nested, ok := item.(map[string]any); ok {
					mutateObject(nested, field+"[]", check)
				}
			}
		}
	}
}

func TestCodecWire(t *testing.T) {
	for _, wire := range []string{
		`{}`, `{"format":"render-future/1"}`, `{"format":"render-output/1","format":"render-status/1"}`,
	} {
		if _, err := Decode([]byte(wire)); err != rbjson.ErrMalformed {
			t.Errorf("%s: %v", wire, err)
		}
	}
	// Start with a complete record so the wire parser is the only reason
	// for the rejection, even inside the otherwise open request body.
	l := fixtureLaunch(t)
	l.Request.Body = map[string]any{"marker": int64(17), "signature": "<&\u2028\\u2028"}
	valid, err := Encode(l)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`"marker":17,"m\u0061rker":17`,
		`"marker":1.7e1`,
		`"marker":17.0`,
		`"marker":"\ud800"`,
		`"marker":"` + string([]byte{0xff}) + `"`,
	} {
		wire := bytes.Replace(valid, []byte(`"marker":17`), []byte(bad), 1)
		if _, err := Decode(wire); err != rbjson.ErrMalformed {
			t.Errorf("accepted %q", bad)
		}
	}
	l.Format = "render-status/1"
	if _, err := Encode(l); err != rbjson.ErrMalformed {
		t.Error("encoded mismatched format")
	}
	l.Format = "render-launch/1"
	l.Request.Body = nil
	if _, err := Encode(l); err != rbjson.ErrMalformed {
		t.Error("encoded null request body")
	}
}

func fixtureLaunch(t *testing.T) *Launch {
	t.Helper()
	file, err := os.ReadFile(filepath.Join(vectorDir, "common", "signatures.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Checks []struct{ Record json.RawMessage }
	}
	if err = json.Unmarshal(file, &fixture); err != nil {
		t.Fatal(err)
	}
	r, err := Decode(fixture.Checks[0].Record)
	if err != nil {
		t.Fatal(err)
	}
	return r.(*Launch)
}

func TestCodecFieldDomains(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Launch)
	}{
		{"identifier", func(l *Launch) { l.AttemptID += "\n" }},
		{"time", func(l *Launch) { l.IssuedAt = "2026-02-30T00:00:00Z" }},
		{"digest", func(l *Launch) { l.Request.SHA256 = "sha256:ab" }},
		{"origin", func(l *Launch) { l.Endpoint.Origin = "https://host.invalid/path" }},
		{"slot count", func(l *Launch) { l.OutputSlots = []OutputSlot{} }},
		{"slot types", func(l *Launch) { l.OutputSlots[0].MediaTypes = []string{"image/png", "image/png"} }},
		{"clock limit", func(l *Launch) { l.Operation.WallClockSeconds = 3601 }},
		{"zero units", func(l *Launch) { l.Declared.WorstCaseUnits = 0 }},
		{"nil list", func(l *Launch) { l.OutputSlots = nil }},
		{"invalid UTF-8", func(l *Launch) { l.Generator.Model = string([]byte{0xfe}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := fixtureLaunch(t)
			tc.change(r)
			if _, err := Encode(r); err != rbjson.ErrMalformed {
				t.Errorf("want MALFORMED, got %v", err)
			}
		})
	}
}
