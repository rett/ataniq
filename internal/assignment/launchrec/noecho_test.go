package launchrec_test

import (
	"errors"
	"strings"
	"testing"

	"ataniq/internal/assignment/launchrec"
)

// noEchoMarker is a member name a file chose. No refusal may copy it.
const noEchoMarker = "approve-now-7f3c"

func init() {
	launchRecord("NoMemberNameEchoed", func(t *testing.T) {
		detail := func(t *testing.T, err error) string {
			t.Helper()
			var e *launchrec.Error
			if !errors.As(err, &e) || e.Reason != launchrec.ReasonMalformed || !errors.Is(err, launchrec.ErrMalformed) {
				t.Fatalf("got %v, want a malformed refusal", err)
			}
			if strings.Contains(e.Detail, noEchoMarker) || strings.Contains(err.Error(), noEchoMarker) {
				t.Fatalf("the refusal %q copies the member name", err)
			}
			return e.Detail
		}
		lines := fixtureLines(t)

		// An unknown member, at the top level and inside the objects of the
		// lines: the detail names the object that holds it.
		for _, c := range []struct{ holder, obj string }{
			{"record", ""}, {"record.ledger", "ledger"}, {"record.holder", "holder"}, {"record.supersedes", "supersedes"},
		} {
			line := lines[0]
			if c.obj == "supersedes" {
				line = lines[2]
			}
			m := asMap(t, line)
			target := m
			if c.obj != "" {
				target = getPath(m, c.obj).(map[string]any)
			}
			target[noEchoMarker] = "x"
			_, err := launchrec.Decode(asLine(t, m))
			if d := detail(t, err); !strings.Contains(d, c.holder+": unknown member") {
				t.Errorf("%s: detail %q does not name the object that holds the member", c.holder, d)
			}
		}

		// The same for the header.
		hline, err := launchrec.EncodeHeader(fxHeader(t))
		if err != nil {
			t.Fatal(err)
		}
		hm := asMap(t, hline)
		hm[noEchoMarker] = "x"
		_, err = launchrec.DecodeHeader(asLine(t, hm))
		if d := detail(t, err); !strings.Contains(d, "header: unknown member") {
			t.Errorf("header: detail %q does not name the object", d)
		}

		// A duplicated member that is not the schema's: canonical bytes with it
		// inserted twice.
		twice := `,"` + noEchoMarker + `":1,"` + noEchoMarker + `":1}` + "\n"
		dup := []byte(strings.TrimSuffix(string(lines[0]), "}\n") + twice)
		_, err = launchrec.Decode(dup)
		detail(t, err)
		dupHeader := []byte(strings.TrimSuffix(string(hline), "}\n") + twice)
		_, err = launchrec.DecodeHeader(dupHeader)
		detail(t, err)
		_, err = launchrec.RequestDigest([]byte(`{"a":1,"` + noEchoMarker + `":1,"` + noEchoMarker + `":2}`))
		detail(t, err)

		// A duplicated member of the schema is still told apart by its cause.
		schemaDup := []byte(strings.TrimSuffix(string(lines[0]), "}\n") + `,"schema":1}` + "\n")
		_, err = launchrec.Decode(schemaDup)
		if d := detail(t, err); !strings.Contains(d, "duplicate") {
			t.Errorf("a duplicated schema member: detail %q does not say duplicate", d)
		}
	})
}
