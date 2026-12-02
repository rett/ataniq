// The cases of the package. Every frame a case reads is built here, in
// memory. No case opens a file, a socket or a process.

package startwire

import (
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

const (
	h64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	h32 = "0123456789abcdef0123456789abcdef"
	// a name no refusal may repeat
	marker = "zzmarkerzz"
)

func sampleHello() Hello { return Hello{V: 1, Stem: "stem-a"} }

func sampleStart() Start {
	return Start{
		V:            1,
		Launch:       Launch{Authority: h64, Incarnation: h32, Role: "proj/lead", RoleEpoch: 1, Intent: h32},
		InputsSHA256: h64,
		Gate:         FileID{Dev: 1, Ino: 2},
		HolderFacts: HolderFacts{
			Paths:      []string{"/launch", "/hook"},
			Identities: []FileID{{Dev: 1, Ino: 3}, {Dev: 1, Ino: 4}},
			Canary:     Canary{TCP: "tcp-a", TCP2: "tcp2-a", Abstract: "abstract-a"},
		},
		Plan: PlanRef{Digest: h64, ArgvSHA256: h64},
	}
}

func sampleReady() Ready {
	return Ready{
		V:        1,
		Plan:     PlanRef{Digest: h64, ArgvSHA256: h64},
		Spec:     []byte("spec"),
		Walk:     Walk{Made: true, Problems: 0},
		LockHeld: true,
		Steps:    []Step{{Name: "check-host", Status: "ok"}},
		Versions: Versions{Pasta: "pasta 1", Bwrap: "bwrap 1"},
		Notes:    []string{"note"},
	}
}

func sampleLaunch() LaunchOrder { return LaunchOrder{V: 1, PlanDigest: h64} }

func sampleEnd() End { return End{V: 1, Code: CodeStartPeer, Detail: "no"} }

func sampleExited() End {
	return End{V: 1, Code: CodeExited, Exit: &Exit{How: HowExited, Code: 3}}
}

// The canonical bytes of the samples, written out.
const (
	goldHello  = `{"v":1,"stem":"stem-a"}`
	goldLaunch = `{"v":1,"plan_digest":"` + h64 + `"}`
	goldStart  = `{"v":1,"launch":{"authority":"` + h64 + `","incarnation":"` + h32 +
		`","role":"proj/lead","role_epoch":1,"intent":"` + h32 + `"},"inputs_sha256":"` + h64 +
		`","gate":{"dev":1,"ino":2},"holder_facts":{"paths":["/launch","/hook"],"identities":[{"dev":1,"ino":3},` +
		`{"dev":1,"ino":4}],"canary":{"tcp":"tcp-a","tcp2":"tcp2-a","abstract":"abstract-a"}},"plan":{"digest":"` +
		h64 + `","argv_sha256":"` + h64 + `"}}`
	goldReady = `{"v":1,"plan":{"digest":"` + h64 + `","argv_sha256":"` + h64 + `"},"spec":"c3BlYw==",` +
		`"walk":{"made":true,"problems":0},"lock_held":true,"steps":[{"name":"check-host","status":"ok"}],` +
		`"versions":{"pasta":"pasta 1","bwrap":"bwrap 1"},"notes":["note"]}`
	goldEnd    = `{"v":1,"code":"start-peer","step":"","detail":"no"}`
	goldExited = `{"v":1,"code":"exited","step":"","detail":"","exit":{"how":"exited","code":3,"signal":0}}`
)

type kindCase struct {
	name   string
	kind   Kind
	body   Body
	golden string
	open   string   // the golden's start, up to and with the first member
	nested []string // the starts of the nested objects, up to and with the open brace
}

func kindCases() []kindCase {
	return []kindCase{
		{"hello", KindHello, sampleHello(), goldHello, `{"v":1,`, nil},
		{"start", KindStart, sampleStart(), goldStart, `{"v":1,`,
			[]string{`"launch":{`, `"gate":{`, `"holder_facts":{`, `"canary":{`, `"plan":{`, `"identities":[{`}},
		{"ready", KindReady, sampleReady(), goldReady, `{"v":1,`,
			[]string{`"plan":{`, `"walk":{`, `"steps":[{`, `"versions":{`}},
		{"launch", KindLaunch, sampleLaunch(), goldLaunch, `{"v":1,`, nil},
		{"end", KindEnd, sampleExited(), goldExited, `{"v":1,`, []string{`"exit":{`}},
	}
}

func TestStartwire(t *testing.T) {
	t.Run("BodyBytesAreCanonical", func(t *testing.T) {
		for _, c := range kindCases() {
			enc, e := encode(c.body)
			if e != nil || string(enc) != c.golden {
				t.Fatalf("%s: encoded %s, %v", c.name, enc, e)
			}
			if back, e := decode(c.kind, []byte(c.golden)); e != nil || !reflect.DeepEqual(back, c.body) {
				t.Fatalf("%s: decoded %#v, %v", c.name, back, e)
			}
		}
	})

	t.Run("NoFrameCarriesAPath", func(t *testing.T) {
		var got []string
		for _, b := range []struct {
			name string
			v    any
		}{{"hello", Hello{}}, {"start", Start{}}, {"ready", Ready{}}, {"launch", LaunchOrder{}}, {"end", End{}}} {
			got = append(got, members(b.name, reflect.TypeOf(b.v))...)
		}
		sort.Strings(got)
		want := []string{
			"end.code", "end.detail", "end.exit", "end.exit.code", "end.exit.how", "end.exit.signal", "end.step", "end.v",
			"hello.stem", "hello.v",
			"launch.plan_digest", "launch.v",
			"ready.lock_held", "ready.notes[]", "ready.plan", "ready.plan.argv_sha256", "ready.plan.digest", "ready.spec",
			"ready.steps[]", "ready.steps[].name", "ready.steps[].status", "ready.v", "ready.versions",
			"ready.versions.bwrap", "ready.versions.pasta", "ready.walk", "ready.walk.made", "ready.walk.problems",
			"start.gate", "start.gate.dev", "start.gate.ino", "start.holder_facts", "start.holder_facts.canary",
			"start.holder_facts.canary.abstract", "start.holder_facts.canary.tcp", "start.holder_facts.canary.tcp2",
			"start.holder_facts.identities[]", "start.holder_facts.identities[].dev", "start.holder_facts.identities[].ino",
			"start.holder_facts.paths[]", "start.inputs_sha256", "start.launch", "start.launch.authority",
			"start.launch.incarnation", "start.launch.intent", "start.launch.role", "start.launch.role_epoch",
			"start.plan", "start.plan.argv_sha256", "start.plan.digest", "start.v",
		}
		sort.Strings(want)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("the members are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		banned := []string{"path", "file", "dir", "inputs", "argv", "agent", "probe", "exec", "fd", "descriptor",
			"release", "binding", "secret", "nonce", "mac", "key", "token"}
		allowed := map[string]bool{"start.holder_facts.paths[]": true}
		for _, place := range got {
			name := place[strings.LastIndex(place, ".")+1:]
			name = strings.TrimSuffix(name, "[]")
			if name == "inputs_sha256" || name == "argv_sha256" || allowed[place] {
				continue
			}
			for _, b := range banned {
				if strings.Contains(name, b) {
					t.Errorf("%s names %q", place, b)
				}
			}
		}
		if !slices.Contains(got, "ready.walk.made") || !slices.Contains(got, "ready.walk.problems") || strings.Count(strings.Join(got, " "), "ready.walk.") != 2 {
			t.Fatal("the walk is not exactly made and problems")
		}
	})

	t.Run("CodesAreTheClosedList", func(t *testing.T) {
		want := []string{"exited", "start-version", "start-malformed", "start-oversize", "start-order", "start-peer",
			"start-launch", "inputs-refused", "tool-refused", "workspace-busy", "workspace-refused", "plan-no-release",
			"plan-mismatch", "spec-refused", "check-failed", "launch-failed", "holder-gone"}
		got := Codes()
		if !reflect.DeepEqual(got, want) || len(want) != 17 {
			t.Fatalf("Codes() = %v", got)
		}
		seen := map[string]bool{}
		for _, c := range got {
			if seen[c] || !ValidCode(c) {
				t.Fatalf("%q repeats or is not valid", c)
			}
			seen[c] = true
		}
		if got[0] = "changed"; Codes()[0] != "exited" {
			t.Fatal("a change to the slice reached the next call")
		}
		for _, c := range []string{"", "released", "gate-noise", "EXITED", "exited ", " exited", "exited\x00"} {
			if ValidCode(c) {
				t.Fatalf("%q is valid", c)
			}
		}
		if GateAdmit != 0x06 || GateAdmit <= byte(KindEnd) {
			t.Fatal("the admission byte is not 0x06, or is a kind byte")
		}
	})

	t.Run("ImportsStandardLibraryOnly", checkImports)
}

// members lists every JSON member of a type with its dotted place. A list
// adds [] to its place; the members of its elements follow it.
func members(place string, t reflect.Type) []string {
	var out []string
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name == "" {
			continue
		}
		at := place + "." + name
		ft := t.Field(i).Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Slice && ft.Elem().Kind() != reflect.Uint8 {
			at += "[]"
			ft = ft.Elem()
		}
		out = append(out, at)
		out = append(out, members(at, ft)...)
	}
	return out
}
