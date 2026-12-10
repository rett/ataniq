//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/leaddaemon"
)

const devSetBuildsRootSentence = "ataniqd activation set-builds: refusing to run as root; the deploy helper runs it as the lead's user"

const devSetBuildsMaxEpoch = "18446744073709551615"

// devSetBuildsFlagNames are the eight flags in the order of the usage line.
var devSetBuildsFlagNames = []string{"ataniqd", "ataniq-holder", "ataniq-launcher", "ataniq-probe", "ataniq-hook", "ataniq-home",
	"ataniq-render", "ataniq-render-witness"}

// devSetBuildsRead returns a testdata file of internal/activation.
func devSetBuildsRead(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "internal", "activation", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// devSetBuildsHash is the n-th made-up hash, 64 lower hex, distinct from the
// fixture's.
func devSetBuildsHash(n int) string {
	return strings.Repeat(strconv.Itoa(n), 64)
}

// devSetBuildsNew returns eight new distinct hashes, one per flag.
func devSetBuildsNew() []string {
	var out []string
	for i := range devSetBuildsFlagNames {
		out = append(out, devSetBuildsHash(i+1))
	}
	return out
}

// devSetBuildsArgs is the command line of the eight hashes.
func devSetBuildsArgs(hashes []string) []string {
	args := []string{"activation", "set-builds"}
	for i, n := range devSetBuildsFlagNames {
		args = append(args, "--"+n, hashes[i])
	}
	return args
}

// devSetBuildsRun runs the command on in, as an unprivileged user, and returns
// the exit code, standard output and standard error.
func devSetBuildsRun(t *testing.T, in []byte, args []string) (int, string, string) {
	t.Helper()
	r := newActivationRig(t)
	rd := devSetBuildsFeed(t, in)
	code := r.run(args)
	if code == leaddaemon.ExitOK && rd.Len() != 0 {
		t.Error("the input was not read to its end")
	}
	return code, r.out.String(), r.err.String()
}

// devSetBuildsFeed sets the input seam for the test to a reader of in. Its Len
// tells how much of in is still unread.
func devSetBuildsFeed(t *testing.T, in []byte) *bytes.Reader {
	t.Helper()
	old := devSetBuildsInput
	rd := bytes.NewReader(in)
	devSetBuildsInput = rd
	t.Cleanup(func() { devSetBuildsInput = old })
	return rd
}

// devSetBuildsDecode decodes bytes that must be a dev waiver.
func devSetBuildsDecode(t *testing.T, b []byte) activation.Record {
	t.Helper()
	rec, err := activation.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// devSetBuildsWithEpoch re-encodes the fixture with another epoch.
func devSetBuildsWithEpoch(t *testing.T, epoch uint64) []byte {
	t.Helper()
	rec := devSetBuildsDecode(t, devSetBuildsRead(t, "waiver.json"))
	rec.ActivationEpoch = epoch
	b, err := activation.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// devSetBuildsSplice is the deploy helper's own check, as the input cut at the
// values that may change: it returns the input with the epoch digits and the
// hash values of builds put in, and the render pair put in after the probe's
// value when the input has none. hashes are the eight in the order of the
// flags.
func devSetBuildsSplice(t *testing.T, in []byte, epoch string, hashes []string) []byte {
	t.Helper()
	s := string(in)
	const epochKey = `"activation_epoch":"`
	if strings.Count(s, epochKey) != 1 {
		t.Fatalf("%s occurs %d times", epochKey, strings.Count(s, epochKey))
	}
	i := strings.Index(s, epochKey) + len(epochKey)
	j := i + strings.IndexByte(s[i:], '"')
	var out strings.Builder
	out.WriteString(s[:i] + epoch)
	rest := s[j:]
	const first = `"builds":{"ataniq-holder":"`
	if strings.Count(rest, first) != 1 {
		t.Fatalf("%s occurs %d times", first, strings.Count(rest, first))
	}
	k := strings.Index(rest, first) + len(first)
	out.WriteString(rest[:k])
	rest = rest[k:]
	// The values in the order of builds in RFC 8785 form: holder, home, hook,
	// launcher, probe, render, render witness, ataniqd; hashes are in the
	// order of the flags. An input without the render pair has the probe's
	// value followed by the daemon's member: the pair goes in between.
	byKey := []string{hashes[1], hashes[5], hashes[4], hashes[2], hashes[3], hashes[6], hashes[7], hashes[0]}
	nexts := []string{`","ataniq-home":"`, `","ataniq-hook":"`, `","ataniq-launcher":"`, `","ataniq-probe":"`,
		`","ataniq-render":"`, `","ataniq-render-witness":"`, `","ataniqd":"`}
	pair := strings.Contains(rest, `"ataniq-render":"`)
	if pair != strings.Contains(rest, `"ataniq-render-witness":"`) {
		t.Fatal("the input has one member of the render pair")
	}
	for n := 0; n < len(byKey); n++ {
		if len(rest) < 64 {
			t.Fatal("the input ends inside builds")
		}
		out.WriteString(byKey[n])
		rest = rest[64:]
		if !pair && n == 4 {
			// The input has no pair: the probe's value is followed by the
			// daemon's member, and the pair goes in between.
			if !strings.HasPrefix(rest, nexts[6]) {
				t.Fatalf("after the probe's hash the input has %.20q, want %q", rest, nexts[6])
			}
			out.WriteString(nexts[4] + byKey[5] + nexts[5] + byKey[6] + nexts[6])
			rest = rest[len(nexts[6]):]
			n = 6
			continue
		}
		if n < len(nexts) {
			if !strings.HasPrefix(rest, nexts[n]) {
				t.Fatalf("after hash %d the input has %.20q, want %q", n, rest, nexts[n])
			}
			out.WriteString(nexts[n])
			rest = rest[len(nexts[n]):]
		}
	}
	out.WriteString(rest)
	return []byte(out.String())
}

func TestDevSetBuilds(t *testing.T) {
	fixture := devSetBuildsRead(t, "waiver.json")

	t.Run("ReplacesOnlyBuilds", func(t *testing.T) {
		hashes := devSetBuildsNew()
		code, out, errOut := devSetBuildsRun(t, fixture, devSetBuildsArgs(hashes))
		if code != leaddaemon.ExitOK || errOut != "" {
			t.Fatalf("exit %d, stderr %q", code, errOut)
		}
		want := devSetBuildsDecode(t, fixture)
		want.ActivationEpoch++
		want.Builds.Ataniqd, want.Builds.Holder, want.Builds.Launcher = hashes[0], hashes[1], hashes[2]
		want.Builds.Probe, want.Builds.Hook, want.Builds.Home = hashes[3], hashes[4], hashes[5]
		want.Builds.Render, want.Builds.RenderWitness = hashes[6], hashes[7]
		if got := devSetBuildsDecode(t, []byte(out)); !reflect.DeepEqual(got, want) {
			t.Errorf("output %+v, want %+v", got, want)
		}
	})

	// The fixture is a waiver from before the render pair: the output gains
	// it. A waiver that has the pair has it replaced like the other six.
	t.Run("RenderPair", func(t *testing.T) {
		if bytes.Contains(fixture, []byte("ataniq-render")) {
			t.Fatal("the fixture already has a render member")
		}
		first, second := devSetBuildsNew(), devSetBuildsNew()
		for i := range second {
			second[i] = devSetBuildsHash(9 - i)
		}
		code, once, errOut := devSetBuildsRun(t, fixture, devSetBuildsArgs(first))
		if code != leaddaemon.ExitOK || errOut != "" {
			t.Fatalf("exit %d, stderr %q", code, errOut)
		}
		got := devSetBuildsDecode(t, []byte(once))
		if got.Builds.Render != first[6] || got.Builds.RenderWitness != first[7] {
			t.Errorf("the pair is %q %q, want %q %q", got.Builds.Render, got.Builds.RenderWitness, first[6], first[7])
		}
		if err := got.Builds.Check(activation.ExeRender, first[6]); err != nil {
			t.Errorf("the render hash does not check: %v", err)
		}
		if err := got.Builds.Check(activation.ExeRenderWitness, first[7]); err != nil {
			t.Errorf("the render witness hash does not check: %v", err)
		}
		code, twice, errOut := devSetBuildsRun(t, []byte(once), devSetBuildsArgs(second))
		if code != leaddaemon.ExitOK || errOut != "" {
			t.Fatalf("second run: exit %d, stderr %q", code, errOut)
		}
		if want := devSetBuildsSplice(t, []byte(once), "5", second); twice != string(want) {
			t.Errorf("a waiver with the pair: the output is not the input with the epoch and the eight hashes put in:\n got %s\nwant %s", twice, want)
		}
		if len(twice) != len(once) {
			t.Errorf("a waiver with the pair: output %d bytes, input %d", len(twice), len(once))
		}
		// One member of the pair alone is no waiver set-builds takes.
		half := strings.Replace(once, `,"ataniq-render-witness":"`+first[7]+`"`, "", 1)
		code, out, errOut := devSetBuildsRun(t, []byte(half), devSetBuildsArgs(second))
		if code != leaddaemon.ExitConfig || out != "" || !strings.Contains(errOut, "builds.ataniq-render-witness: missing member") {
			t.Errorf("half a pair: exit %d, stdout %q, stderr %q", code, out, errOut)
		}
	})

	t.Run("KeepsRelease", func(t *testing.T) {
		code, out, errOut := devSetBuildsRun(t, fixture, devSetBuildsArgs(devSetBuildsNew()))
		if code != leaddaemon.ExitOK || errOut != "" {
			t.Fatalf("exit %d, stderr %q", code, errOut)
		}
		in, got := devSetBuildsDecode(t, fixture), devSetBuildsDecode(t, []byte(out))
		if got.Builds.Release == "" || got.Builds.Release != in.Builds.Release {
			t.Errorf("builds.release %q, want %q", got.Builds.Release, in.Builds.Release)
		}
		for _, c := range []struct {
			name      string
			got, want any
		}{
			{"format", got.Format, in.Format}, {"schema", got.Schema, in.Schema},
			{"machine", got.Waiver.Machine, in.Waiver.Machine}, {"not_after", got.Waiver.NotAfter, in.Waiver.NotAfter},
			{"reason", got.Waiver.Reason, in.Waiver.Reason}, {"absent_checks", got.Waiver.AbsentChecks, in.Waiver.AbsentChecks},
			{"production_pins_sha256", got.Waiver.ProductionPinsSHA256, in.Waiver.ProductionPinsSHA256},
			{"instance", got.Instance, in.Instance}, {"home", got.Home, in.Home}, {"witness", got.Witness, in.Witness},
			{"scope", got.Scope, in.Scope}, {"phase", got.Phase, in.Phase},
			{"profile_digests", got.ProfileDigests, in.ProfileDigests}, {"providers", got.Providers, in.Providers},
			{"signed_at", got.SignedAt, in.SignedAt}, {"report_digest", got.ReportDigest, in.ReportDigest},
		} {
			if !reflect.DeepEqual(c.got, c.want) {
				t.Errorf("%s: %v, want %v", c.name, c.got, c.want)
			}
		}
	})

	t.Run("RaisesEpochByOne", func(t *testing.T) {
		for _, c := range []struct {
			epoch uint64
			want  string
		}{{3, "4"}, {9, "10"}, {99, "100"}, {18446744073709551614, devSetBuildsMaxEpoch}} {
			in := devSetBuildsWithEpoch(t, c.epoch)
			code, out, errOut := devSetBuildsRun(t, in, devSetBuildsArgs(devSetBuildsNew()))
			if code != leaddaemon.ExitOK || errOut != "" {
				t.Errorf("epoch %d: exit %d, stderr %q", c.epoch, code, errOut)
				continue
			}
			got := devSetBuildsDecode(t, []byte(out))
			if strconv.FormatUint(got.ActivationEpoch, 10) != c.want || !strings.Contains(out, `"activation_epoch":"`+c.want+`"`) {
				t.Errorf("epoch %d: output epoch %d, want %s", c.epoch, got.ActivationEpoch, c.want)
			}
		}
		in := devSetBuildsWithEpoch(t, ^uint64(0))
		code, out, errOut := devSetBuildsRun(t, in, devSetBuildsArgs(devSetBuildsNew()))
		want := "ataniqd activation set-builds: activation_epoch: at its maximum, cannot be raised\n"
		if code != leaddaemon.ExitConfig || out != "" || errOut != want {
			t.Errorf("maximum: exit %d, stdout %q, stderr %q", code, out, errOut)
		}
	})

	t.Run("OnlyHashSpansDiffer", func(t *testing.T) {
		hashes := devSetBuildsNew()
		for _, c := range []struct {
			epoch uint64
			want  string
		}{{3, "4"}, {9, "10"}, {99, "100"}} {
			in := devSetBuildsWithEpoch(t, c.epoch)
			code, out, errOut := devSetBuildsRun(t, in, devSetBuildsArgs(hashes))
			if code != leaddaemon.ExitOK || errOut != "" {
				t.Fatalf("epoch %d: exit %d, stderr %q", c.epoch, code, errOut)
			}
			want := devSetBuildsSplice(t, in, c.want, hashes)
			if out != string(want) {
				t.Errorf("epoch %d: the output is not the input with the seven values put in:\n got %s\nwant %s", c.epoch, out, want)
			}
			// The epoch's digits grow by one when every digit is 9.
			grow := 0
			if c.epoch == 9 || c.epoch == 99 {
				grow = 1
			}
			// The render pair, which the input lacks, adds its two members.
			pair := len(`,"ataniq-render":"","ataniq-render-witness":""`) + 2*64
			if len(out) != len(in)+grow+pair {
				t.Errorf("epoch %d: output %d bytes, input %d", c.epoch, len(out), len(in))
			}
		}
	})

	t.Run("RepeatRaisesEpochAgain", func(t *testing.T) {
		hashes := devSetBuildsNew()
		code, once, errOut := devSetBuildsRun(t, fixture, devSetBuildsArgs(hashes))
		if code != leaddaemon.ExitOK || errOut != "" {
			t.Fatalf("first run: exit %d, stderr %q", code, errOut)
		}
		code, twice, errOut := devSetBuildsRun(t, []byte(once), devSetBuildsArgs(hashes))
		if code != leaddaemon.ExitOK || errOut != "" {
			t.Fatalf("second run: exit %d, stderr %q", code, errOut)
		}
		a, b := devSetBuildsDecode(t, []byte(once)), devSetBuildsDecode(t, []byte(twice))
		if b.ActivationEpoch != a.ActivationEpoch+1 || b.ActivationEpoch != devSetBuildsDecode(t, fixture).ActivationEpoch+2 {
			t.Errorf("epochs %d and %d", a.ActivationEpoch, b.ActivationEpoch)
		}
		if want := devSetBuildsSplice(t, []byte(once), "5", hashes); twice != string(want) {
			t.Errorf("the second output is not the first with the epoch raised")
		}
		// With the input's own hashes only the epoch value differs.
		in := devSetBuildsDecode(t, []byte(once))
		own := []string{in.Builds.Ataniqd, in.Builds.Holder, in.Builds.Launcher, in.Builds.Probe, in.Builds.Hook, in.Builds.Home,
			in.Builds.Render, in.Builds.RenderWitness}
		code, out, errOut := devSetBuildsRun(t, []byte(once), devSetBuildsArgs(own))
		if code != leaddaemon.ExitOK || errOut != "" {
			t.Fatalf("own hashes: exit %d, stderr %q", code, errOut)
		}
		if want := strings.Replace(once, `"activation_epoch":"4"`, `"activation_epoch":"5"`, 1); out != want {
			t.Errorf("with its own hashes the output differs from the input in more than the epoch")
		}
	})

	t.Run("RefusesRoot", func(t *testing.T) {
		r := newActivationRig(t)
		r.geteuid = func() int { return 0 }
		feed := devSetBuildsFeed(t, fixture)
		code := r.run(devSetBuildsArgs(devSetBuildsNew()))
		if code != leaddaemon.ExitConfig || r.out.Len() != 0 || r.err.String() != devSetBuildsRootSentence+"\n" {
			t.Errorf("exit %d, stdout %q, stderr %q", code, r.out.String(), r.err.String())
		}
		if feed.Len() != len(fixture) {
			t.Error("the input was read")
		}
	})

	t.Run("FlagsExact", func(t *testing.T) {
		good := devSetBuildsNew()
		var cases [][]string
		for i := range devSetBuildsFlagNames {
			args := []string{"activation", "set-builds"}
			for j, n := range devSetBuildsFlagNames {
				if j != i {
					args = append(args, "--"+n, good[j])
				}
			}
			cases = append(cases, args)
		}
		full := devSetBuildsArgs(good)
		cases = append(cases,
			append(slices.Clone(full), "--ataniqd", good[0]),
			append(slices.Clone(full), "--release", "x"),
			append(slices.Clone(full), "--unknown", "x"),
			append(slices.Clone(full), "extra"),
			append(slices.Clone(full), "--epoch", "9"),
			[]string{"activation", "set-builds"},
		)
		for _, args := range cases {
			r := newActivationRig(t)
			feed := devSetBuildsFeed(t, fixture)
			code := r.run(args)
			if code != leaddaemon.ExitUsage || r.out.Len() != 0 || !strings.Contains(r.err.String(), "usage: ataniqd activation set-builds") {
				t.Errorf("%v: exit %d, stdout %q, stderr %q", args[2:], code, r.out.String(), r.err.String())
			}
			if feed.Len() != len(fixture) {
				t.Errorf("%v: the input was read", args[2:])
			}
		}
	})

	t.Run("RefusesBadHash", func(t *testing.T) {
		for _, bad := range []string{
			strings.Repeat("A", 64), strings.Repeat("a", 63), strings.Repeat("a", 65),
			strings.Repeat("a", 63) + "g", "", strings.Repeat("a", 63) + " ",
		} {
			hashes := devSetBuildsNew()
			hashes[3] = bad
			r := newActivationRig(t)
			feed := devSetBuildsFeed(t, fixture)
			code := r.run(devSetBuildsArgs(hashes))
			if code != leaddaemon.ExitUsage || r.out.Len() != 0 || feed.Len() != len(fixture) {
				t.Errorf("%q: exit %d, stdout %q, input read %v", bad, code, r.out.String(), feed.Len() != len(fixture))
			}
		}
	})

	t.Run("RefusesUndecodable", func(t *testing.T) {
		// One line, one LF, but a space after the opening brace.
		spaced := append([]byte("{ "), fixture[1:]...)
		for _, c := range []struct {
			name, want string
			in         []byte
		}{
			{"CR", "file: contains CR", bytes.Replace(fixture, []byte("\n"), []byte("\r\n"), 1)},
			{"SecondLF", "file: expected one line", append(slices.Clone(fixture), '\n')},
			{"ExtraMember", "record: unknown member", bytes.Replace(fixture, []byte("}\n"), []byte(`,"zzz":"x"}`+"\n"), 1)},
			{"NotCanonical", "file: not in RFC 8785 canonical form", spaced},
			{"Empty", "file: expected one line", nil},
			{"Over16KiB", "input: over 16384 bytes", bytes.Repeat([]byte("a"), activation.MaxRecordBytes+1)},
		} {
			code, out, errOut := devSetBuildsRun(t, c.in, devSetBuildsArgs(devSetBuildsNew()))
			if code != leaddaemon.ExitConfig || out != "" {
				t.Errorf("%s: exit %d, stdout %q", c.name, code, out)
			}
			if !strings.HasPrefix(errOut, "ataniqd activation set-builds: ") || !strings.Contains(errOut, c.want) {
				t.Errorf("%s: stderr %q, want it to hold %q", c.name, errOut, c.want)
			}
			// A refusal names a member and a rule, never a value of the input.
			for _, secret := range []string{"trial of the managed path", "984421547a2b06c0", "2b1179fd4818834e"} {
				if strings.Contains(errOut, secret) {
					t.Errorf("%s: stderr %q holds a value of the input", c.name, errOut)
				}
			}
		}
	})

	t.Run("RefusesReleaseRecord", func(t *testing.T) {
		code, out, errOut := devSetBuildsRun(t, devSetBuildsRead(t, "record.json"), devSetBuildsArgs(devSetBuildsNew()))
		if code != leaddaemon.ExitConfig || out != "" || !strings.HasPrefix(errOut, "ataniqd activation set-builds: ") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
	})

	t.Run("ReadsNoFile", func(t *testing.T) {
		f, err := parser.ParseFile(token.NewFileSet(), "devlaunch_waiver_linux.go", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		allowed := []string{"errors", "flag", "fmt", "io", "os", "reflect", "ataniq/internal/activation", "ataniq/internal/leaddaemon"}
		for _, imp := range f.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); !slices.Contains(allowed, p) {
				t.Errorf("imports %s", p)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			switch use := id.Name + "." + sel.Sel.Name; {
			case id.Name == "os" && sel.Sel.Name != "Stdin":
				t.Errorf("uses %s", use)
			case use == "activation.Load", id.Name == "hostlayout", use == "time.Now":
				t.Errorf("uses %s", use)
			}
			return true
		})
	})
}
