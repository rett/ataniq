package rbvector

import (
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// vendoredFields parses the durable-field table of the vendored formats.md.
func vendoredFields(t *testing.T) []durableField {
	t.Helper()
	spec := string(read(t, filepath.Join(vectors, "..", "formats.md")))
	_, body, ok := strings.Cut(spec, "<!-- durable-fields:begin -->")
	body, _, ok2 := strings.Cut(body, "<!-- durable-fields:end -->")
	if !ok || !ok2 {
		t.Fatal("formats.md lost its durable-field markers")
	}
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if len(lines) < 3 || lines[0] != "| Field | Domain | Class | Witnessed as | Role |" || lines[1] != "|---|---|---|---|---|" {
		t.Fatalf("durable-field table header %q", lines[:min(2, len(lines))])
	}
	row := regexp.MustCompile("^\\| `([^`]+)` \\| ([a-z]+) \\| ([a-z-]+) \\| ([^|]+) \\| [^|]+ \\|$")
	var rows []durableField
	for _, line := range lines[2:] {
		m := row.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("unparsed durable-field row %q", line)
		}
		f := durableField{path: m[1], domain: domainName(m[2]), class: fieldClass(m[3])}
		if m[4] != "—" {
			for _, k := range strings.Split(m[4], ", ") {
				key, ok := strings.CutPrefix(k, "`")
				if key, ok2 := strings.CutSuffix(key, "`"); ok && ok2 {
					f.through = append(f.through, key)
					continue
				}
				t.Fatalf("%s: witness key %q", f.path, k)
			}
		}
		rows = append(rows, f)
	}
	return rows
}

func rowIndex(domain domainName) map[string]durableField {
	rows := map[string]durableField{}
	for _, f := range durableFields {
		if f.domain == domain {
			rows[f.path] = f
		}
	}
	return rows
}

func TestFieldTable(t *testing.T) {
	// The encoded table is the vendored one: every row, in order, with its
	// domain, class and witness keys.
	t.Run("vendored", func(t *testing.T) {
		vendored := vendoredFields(t)
		for i := range max(len(vendored), len(durableFields)) {
			switch {
			case i >= len(vendored):
				t.Errorf("row %d %s is not in formats.md", i, durableFields[i].path)
			case i >= len(durableFields):
				t.Errorf("row %d %s of formats.md is not encoded", i, vendored[i].path)
			default:
				got, want := durableFields[i], vendored[i]
				if got.path != want.path || got.domain != want.domain || got.class != want.class || !slices.Equal(got.through, want.through) {
					t.Errorf("row %d: encoded %s %s %s %v, formats.md %s %s %s %v", i,
						got.path, got.domain, got.class, got.through, want.path, want.domain, want.class, want.through)
				}
			}
		}
	})

	// Each class carries what it needs: a witnessed field its witness keys, a
	// derived field what it is recomputed from, and nothing else.
	t.Run("classes", func(t *testing.T) {
		stores, witnesses := rowIndex(inStore), rowIndex(inWitness)
		seen := map[string]bool{}
		for _, f := range durableFields {
			id := string(f.domain) + ":" + f.path
			if seen[id] {
				t.Errorf("%s: duplicate row", id)
			}
			seen[id] = true
			switch {
			case f.domain == inWitness && f.class != authority, f.domain == inStore && f.class == authority:
				t.Errorf("%s: class %s in the %s", f.path, f.class, f.domain)
			case f.domain != inStore && f.domain != inWitness:
				t.Errorf("%s: domain %s", f.path, f.domain)
			case (f.class == witnessed) != (len(f.through) > 0), (f.class == derived) != (len(f.from) > 0):
				t.Errorf("%s: %s with witness keys %v and sources %v", f.path, f.class, f.through, f.from)
			}
			for _, from := range f.from {
				domain, path, _ := strings.Cut(from, ":")
				if _, ok := rowIndex(domainName(domain))[path]; !ok || from == id {
					t.Errorf("%s: derived from %s, which is no other row", f.path, from)
				}
			}
			// Every field below a row is a row of the same domain.
			if i := strings.LastIndex(f.path, "."); i >= 0 {
				parent := strings.TrimSuffix(strings.TrimSuffix(f.path[:i], ".*"), "[]")
				if _, ok := map[domainName]map[string]durableField{inStore: stores, inWitness: witnesses}[f.domain][parent]; !ok {
					t.Errorf("%s: no row for %s", f.path, parent)
				}
			}
		}
	})

	// The witness keys named by the store rows are witness keys: a global key
	// or a member of the summary, and every summary member but committed is
	// given by exactly one direct member of a store entry.
	t.Run("witness keys", func(t *testing.T) {
		witnesses := rowIndex(inWitness)
		given := map[string]int{}
		for _, f := range durableFields {
			for _, key := range f.through {
				path := key
				if member, ok := strings.CutPrefix(key, "current."); ok {
					path = "envelopes.*.current." + member
					if rest, ok := strings.CutPrefix(f.path, "envelopes.*."); ok && !strings.ContainsAny(rest, ".[") {
						given[member]++
					}
				} else if key == "owner_pin" {
					path = "envelopes.*.owner_pin"
				} else if strings.Contains(key, ".") {
					t.Errorf("%s: witness key %s", f.path, key)
				}
				if _, ok := witnesses[path]; !ok {
					t.Errorf("%s: witness key %s has no witness row", f.path, key)
				}
			}
		}
		summary := slices.Sorted(maps.Keys(childFields(inWitness, "envelopes.*.current")))
		previous := slices.Sorted(maps.Keys(childFields(inWitness, "envelopes.*.previous")))
		if !slices.Equal(summary, previous) {
			t.Errorf("previous members %v, current members %v", previous, summary)
		}
		for _, member := range summary {
			want := 1
			switch member {
			case "committed":
				want = 0
			case "entry":
				want = given[member]
			}
			if given[member] != want {
				t.Errorf("summary member %s given by %d store rows", member, given[member])
			}
		}
		for member := range given {
			if !slices.Contains(summary, member) {
				t.Errorf("store rows give %s, which is not a summary member", member)
			}
		}
		for member := range summaryProjections {
			if !slices.Contains(summary, member) {
				t.Errorf("projection for %s, which is not a summary member", member)
			}
		}
		for member := range policyProjections {
			if f, ok := childFields(inStore, "")[member]; !ok || !slices.Contains(f.through, "policy") {
				t.Errorf("projection for %s, which is not witnessed as policy", member)
			}
		}
		for _, f := range childFields(inStore, "") {
			if slices.Contains(f.through, "policy") {
				if _, ok := witnesses["policy."+f.path]; !ok {
					t.Errorf("%s is witnessed as policy, which has no member %s", f.path, f.path)
				}
			}
		}
	})

	// The entry digest covers the store entry without quarantined, retired,
	// counters and stopped, as section 1 words it, and the copies are the
	// quarantine and retirement.
	t.Run("entry and copies", func(t *testing.T) {
		var outside []string
		for name, f := range childFields(inStore, "envelopes.*") {
			if !slices.Contains(f.through, "current.entry") {
				outside = append(outside, name)
			}
		}
		slices.Sort(outside)
		if want := []string{"counters", "quarantined", "retired", "stopped"}; !slices.Equal(outside, want) {
			t.Errorf("entry leaves out %v, section 1 %v", outside, want)
		}
		copies := slices.Sorted(maps.Keys(copyMembers()))
		if !slices.Equal(copies, []string{"quarantined", "retired"}) {
			t.Errorf("copies %v", copies)
		}
		for name := range copyProjections {
			if !slices.Contains(copies, name) {
				t.Errorf("projection for %s, which is no copy", name)
			}
		}
	})
}
