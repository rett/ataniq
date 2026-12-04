package assert

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/profile"
)

func TestReleaseFrame(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	line := []byte(ReportPrefix + `{"version":2,"digest":"` + digest + `","results":[]}` + "\n")

	t.Run("Shape", func(t *testing.T) {
		if ReleaseFrameBytes != 166 {
			t.Fatalf("ReleaseFrameBytes is %d, want 166", ReleaseFrameBytes)
		}
		sum := sha256.Sum256(line)
		want := "ATANIQ-PROBE-RELEASE v1 spec=" + digest + " report=" + hex.EncodeToString(sum[:]) + "\n"
		got, err := ReleaseFrame(digest, line)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("frame %q, want %q", got, want)
		}
		if len(got) != ReleaseFrameBytes || len(want) != ReleaseFrameBytes {
			t.Errorf("frame is %d bytes (the literal %d), want %d", len(got), len(want), ReleaseFrameBytes)
		}
		if !bytes.HasPrefix(got, []byte(ReleasePrefix)) || ReleasePrefix != "ATANIQ-PROBE-RELEASE " {
			t.Errorf("frame %q does not start with %q", got, ReleasePrefix)
		}
		if bytes.Count(got, []byte("\n")) != 1 || got[len(got)-1] != '\n' {
			t.Errorf("frame %q does not hold one newline, at its end", got)
		}
		if ReleaseVersion != 1 {
			t.Errorf("ReleaseVersion is %d", ReleaseVersion)
		}
	})

	t.Run("BindsSpecAndReport", func(t *testing.T) {
		base, err := ReleaseFrame(digest, line)
		if err != nil {
			t.Fatal(err)
		}
		other, err := ReleaseFrame(strings.Repeat("cd", 32), line)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(base, other) || len(other) != len(base) {
			t.Errorf("another spec digest: %q and %q", base, other)
		}
		for _, i := range []int{len(ReportPrefix), len(ReportPrefix) + 20, len(line) - 2} {
			changed := bytes.Clone(line)
			changed[i] ^= 0x01
			f, err := ReleaseFrame(digest, changed)
			if err != nil {
				t.Fatalf("byte %d: %v", i, err)
			}
			if bytes.Equal(base, f) || len(f) != len(base) {
				t.Errorf("a line that differs at byte %d gives %q", i, f)
			}
		}
	})

	t.Run("LineRoundTrip", func(t *testing.T) {
		s := testSpec(profile.Claude)
		cases := map[string]*fakeSys{"all ok": goodSystem(s)}
		// Details with escapes, a quote and a backslash, and one cut to
		// MaxDetailBytes: the owner paths exist under names that hold them.
		odd := goodSystem(s)
		odd.env = append(odd.env, "EVIL\x1b[2J\nINJECT=1", `QUOTE"AND\BACKSLASH=1`)
		odd.mounts = append(odd.mounts, Mount{Point: "/run/example/\x1b]0;x\x07\n\"q\"\\b", Options: "rw", SuperOptions: "rw"})
		cases["escapes"] = odd
		// A resolver error is quoted as it is, so EscapeDetail makes its
		// escapes and cuts it.
		long := goodSystem(s)
		long.lookupErr = errors.New("lookup failed \x1b[31m\t" + strings.Repeat(`a "quoted" \back\slash `, 40))
		for _, p := range s.OwnerPaths {
			long.setDir(p)
		}
		cases["cut"] = long
		var sawEscape, sawQuote, sawBackslash, sawCut bool
		for name, sys := range cases {
			rep := RunInside(s, sys)
			for _, res := range rep.Results {
				sawEscape = sawEscape || strings.Contains(res.Detail, `\u001b`)
				sawQuote = sawQuote || strings.Contains(res.Detail, `"`)
				sawBackslash = sawBackslash || strings.Contains(res.Detail, `\back\slash`)
				sawCut = sawCut || len(res.Detail) > MaxDetailBytes-8 && strings.HasSuffix(res.Detail, "...")
			}
			line := EncodeLine(rep)
			parsed, err := ParseProbeLine(line)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			want, err := ReleaseFrame(s.Digest, line)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			got, err := ReleaseFrame(s.Digest, EncodeLine(parsed))
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s: the rebuilt line gives another frame:\n%q\n%q", name, EncodeLine(parsed), line)
			}
		}
		if !sawEscape || !sawQuote || !sawBackslash || !sawCut {
			t.Errorf("the cases do not cover every kind of detail: escape %v quote %v backslash %v cut %v", sawEscape, sawQuote, sawBackslash, sawCut)
		}
	})

	t.Run("RefusesBadInput", func(t *testing.T) {
		for name, d := range map[string]string{
			"empty":      "",
			"upper-case": strings.Repeat("AB", 32),
			"63 digits":  strings.Repeat("a", 63),
			"65 digits":  strings.Repeat("a", 65),
			"not hex":    strings.Repeat("g", 64),
		} {
			f, err := ReleaseFrame(d, line)
			if r := refusalOf(t, err); r.Field != "release frame" || f != nil {
				t.Errorf("digest %s: field %q frame %q", name, r.Field, f)
			}
		}
		long := append([]byte(ReportPrefix), bytes.Repeat([]byte("x"), MaxReportLineBytes)...)
		long = append(long, '\n')
		for name, l := range map[string][]byte{
			"empty":                 nil,
			"too long":              long,
			"no prefix":             []byte(`{"version":2}` + "\n"),
			"no newline":            bytes.TrimSuffix(line, []byte("\n")),
			"two newlines at end":   append(bytes.Clone(line), '\n'),
			"a newline inside":      append([]byte(ReportPrefix+"{}\n"), line...),
			"another prefix's case": bytes.Replace(line, []byte("REPORT"), []byte("report"), 1),
		} {
			f, err := ReleaseFrame(digest, l)
			if r := refusalOf(t, err); r.Field != "release frame" || f != nil {
				t.Errorf("line %s: field %q frame %q", name, r.Field, f)
			}
		}
	})
}

func TestReleaseBinding(t *testing.T) {
	intent := strings.Repeat("0f", 16)
	digest := strings.Repeat("ab", 32)
	line := []byte(ReportPrefix + `{"version":2,"digest":"` + digest + `","results":[]}` + "\n")
	b := ReleaseBinding{RoleEpoch: 7, Intent: intent, Digest: digest}

	t.Run("ArgRoundTrip", func(t *testing.T) {
		for _, e := range []uint64{1, 7, 10, 1<<63 + 5, ^uint64(0)} {
			in := ReleaseBinding{RoleEpoch: e, Intent: intent, Digest: digest}
			arg, err := in.Arg()
			if err != nil {
				t.Fatalf("epoch %d: %v", e, err)
			}
			if want := strconv.FormatUint(e, 10) + ":" + intent + ":" + digest; arg != want {
				t.Fatalf("Arg %q, want %q", arg, want)
			}
			back, err := ParseReleaseBinding(arg)
			if err != nil || back != in {
				t.Fatalf("parse %q: %+v %v", arg, back, err)
			}
			again, err := back.Arg()
			if err != nil || again != arg {
				t.Fatalf("Arg of the parse %q, want %q (%v)", again, arg, err)
			}
		}
	})

	t.Run("ArgRefusals", func(t *testing.T) {
		for name, bad := range map[string]ReleaseBinding{
			"epoch 0":        {RoleEpoch: 0, Intent: intent, Digest: digest},
			"upper intent":   {RoleEpoch: 1, Intent: strings.ToUpper(intent), Digest: digest},
			"short intent":   {RoleEpoch: 1, Intent: intent[:31], Digest: digest},
			"short digest":   {RoleEpoch: 1, Intent: intent, Digest: digest[:63]},
			"not hex digest": {RoleEpoch: 1, Intent: intent, Digest: strings.Repeat("g", 64)},
		} {
			if arg, err := bad.Arg(); refusalOf(t, err).Field != "release binding" || arg != "" {
				t.Errorf("%s: Arg gave %q", name, arg)
			}
		}
		for name, s := range map[string]string{
			"epoch 0":      "0:" + intent + ":" + digest,
			"leading zero": "01:" + intent + ":" + digest,
			"sign":         "+1:" + intent + ":" + digest,
			"21 digits":    "100000000000000000000:" + intent + ":" + digest,
			"overflow":     "18446744073709551616:" + intent + ":" + digest,
			"upper intent": "1:" + strings.ToUpper(intent) + ":" + digest,
			"short intent": "1:" + intent[:30] + ":" + digest,
			"short digest": "1:" + intent + ":" + digest[:62],
			"two fields":   "1:" + intent,
			"four fields":  "1:" + intent + ":" + digest + ":x",
			"a space":      "1 :" + intent + ":" + digest,
			"empty":        "",
			"other sep":    "1;" + intent + ":" + digest,
		} {
			got, err := ParseReleaseBinding(s)
			if r := refusalOf(t, err); r.Field != "release binding" || got != (ReleaseBinding{}) {
				t.Errorf("%s: field %q, got %+v", name, r.Field, got)
			}
		}
	})

	t.Run("BoundFrameGolden", func(t *testing.T) {
		sum := sha256.Sum256(line)
		want := "ATANIQ-PROBE-RELEASE v2 epoch=7 intent=" + intent + " spec=" + digest + " report=" + hex.EncodeToString(sum[:]) + "\n"
		got, err := BoundReleaseFrame(b, line)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Fatalf("frame %q, want %q", got, want)
		}
		if ReleaseVersionBound != 2 || !bytes.HasPrefix(got, []byte(ReleasePrefix+"v2 ")) {
			t.Errorf("frame %q is not version 2", got)
		}
		max := b
		max.RoleEpoch = ^uint64(0)
		long, err := BoundReleaseFrame(max, line)
		if err != nil {
			t.Fatal(err)
		}
		if len(long) != MaxBoundReleaseFrameBytes || MaxBoundReleaseFrameBytes != 233 {
			t.Errorf("the frame of the largest epoch is %d bytes, want %d (233)", len(long), MaxBoundReleaseFrameBytes)
		}
		f0, err0 := BoundReleaseFrame(ReleaseBinding{Intent: intent, Digest: digest}, line)
		f1, err1 := BoundReleaseFrame(b, bytes.TrimSuffix(line, []byte("\n")))
		if refusalOf(t, err0).Field != "release binding" || refusalOf(t, err1).Field != "release frame" || f0 != nil || f1 != nil {
			t.Errorf("an epoch of 0 or a line without its newline gave a frame: %q %q", f0, f1)
		}
	})

	t.Run("BoundFrameBindsEveryMember", func(t *testing.T) {
		base, err := BoundReleaseFrame(b, line)
		if err != nil {
			t.Fatal(err)
		}
		changed := bytes.Clone(line)
		changed[len(ReportPrefix)+3] ^= 0x01
		others := map[string]func() ([]byte, error){
			"epoch":  func() ([]byte, error) { o := b; o.RoleEpoch = 8; return BoundReleaseFrame(o, line) },
			"intent": func() ([]byte, error) { o := b; o.Intent = strings.Repeat("1e", 16); return BoundReleaseFrame(o, line) },
			"digest": func() ([]byte, error) { o := b; o.Digest = strings.Repeat("cd", 32); return BoundReleaseFrame(o, line) },
			"report": func() ([]byte, error) { return BoundReleaseFrame(b, changed) },
		}
		for name, f := range others {
			got, err := f()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if bytes.Equal(got, base) {
				t.Errorf("another %s gives the same frame", name)
			}
		}
	})

	t.Run("VersionOneUnchanged", func(t *testing.T) {
		got, err := ReleaseFrame(digest, line)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 166 || ReleaseFrameBytes != 166 || !bytes.HasPrefix(got, []byte("ATANIQ-PROBE-RELEASE v1 ")) {
			t.Errorf("version 1 frame %q (%d bytes)", got, len(got))
		}
	})
}
