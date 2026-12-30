package wire_test

import (
	"errors"
	"fmt"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// keyRows are the rows of validRows that may have keys above 0. This is the
// test's own copy of the last column of the table of the result: every row but
// the refusals and "composer".
var keyRows = map[[3]string]bool{
	{"not-now", "not-ready", "nothing"}:       true,
	{"not-now", "blocked", "nothing"}:         true,
	{"uncertain", "not-submitted", "partial"}: true,
	{"submitted", "", "whole"}:                true,
	{"uncertain", "died", "nothing"}:          true,
	{"uncertain", "died", "partial"}:          true,
	{"uncertain", "died", "whole"}:            true,
	{"uncertain", "died", "unknown"}:          true,
}

// resultBody is the payload of an ok response with an inject result of the
// three words, the reason left out when it is empty, as the encoder writes it,
// and the extra members after them.
func resultBody(o, r, w, extra string) string {
	reason := ""
	if r != "" {
		reason = fmt.Sprintf(`"reason":%q,`, r)
	}
	return fmt.Sprintf(`{"ok":true,"inject":{"outcome":%q,%s"written":%q%s}}`, o, reason, w, extra)
}

func TestInjectResultKeys(t *testing.T) {
	if wire.MaxInjectKeys != 24 {
		t.Fatalf("cap %d, want 24", wire.MaxInjectKeys)
	}
	valid := 0
	for _, o := range allOutcomes {
		for _, r := range allReasons {
			for _, w := range allWritten {
				row := [3]string{string(o), string(r), string(w)}
				for _, keys := range []int{0, 1, 24, 25, -1} {
					name := fmt.Sprintf("%s/%s/%s with %d keys", o, r, w, keys)
					res := wire.InjectResult{Outcome: o, Reason: r, Written: w, Keys: keys}
					want := isValidRow(row[0], row[1], row[2]) && (keys == 0 || keys > 0 && keys <= 24 && keyRows[row])
					extra := ""
					if keys != 0 {
						extra = fmt.Sprintf(`,"keys":%d`, keys)
					}
					body := resultBody(row[0], row[1], row[2], extra)
					verr := res.Validate()
					p, eerr := wire.EncodeResponse(wire.Response{OK: true, Inject: &res})
					got, derr := wire.DecodeResponse([]byte(body))
					if !want {
						if !errors.Is(verr, wire.ErrInvalid) || !errors.Is(eerr, wire.ErrInvalid) || !errors.Is(derr, wire.ErrInvalid) {
							t.Errorf("%s: validate %v, encode %v, decode %v", name, verr, eerr, derr)
						}
						continue
					}
					valid++
					// Without keys the bytes are those of the three words alone.
					if verr != nil || eerr != nil || string(p) != body {
						t.Errorf("%s: validate %v, encode %s %v, want %s", name, verr, p, eerr, body)
					}
					if derr != nil || got.Inject == nil || *got.Inject != res {
						t.Errorf("%s: decode %+v %v", name, got.Inject, derr)
					}
				}
				// A present 0 is refused, also where the result without the
				// member is valid.
				if _, err := wire.DecodeResponse([]byte(resultBody(row[0], row[1], row[2], `,"keys":0`))); !errors.Is(err, wire.ErrInvalid) {
					t.Errorf("%v with a present 0: %v", row, err)
				}
			}
		}
	}
	// Each row without keys, and each row that takes them with 1 and with 24.
	if want := len(validRows) + 2*len(keyRows); valid != want {
		t.Fatalf("%d valid results seen, want %d", valid, want)
	}

	for name, extra := range map[string]string{
		"a present 0":          `,"keys":0`,
		"a minus zero":         `,"keys":-0`,
		"a null":               `,"keys":null`,
		"a string":             `,"keys":"1"`,
		"a fraction":           `,"keys":1.5`,
		"a whole fraction":     `,"keys":1.0`,
		"an exponent":          `,"keys":1e1`,
		"a boolean":            `,"keys":true`,
		"an array":             `,"keys":[1]`,
		"a very large number":  `,"keys":99999999999999999999`,
		"a repeated member":    `,"keys":1,"keys":1`,
		"a name by case":       `,"Keys":1`,
		"an unknown member":    `,"removed":1`,
		"an unknown one added": `,"keys":1,"removed":1`,
	} {
		body := resultBody("submitted", "", "whole", extra)
		if _, err := wire.DecodeResponse([]byte(body)); !errors.Is(err, wire.ErrInvalid) {
			t.Errorf("%s: %s: %v", name, body, err)
		}
	}
	// The member is one of the result and of nothing around it.
	for _, p := range []string{
		`{"ok":true,"keys":1,"inject":{"outcome":"submitted","written":"whole"}}`,
		`{"ok":true,"keys":1}`,
	} {
		if _, err := wire.DecodeResponse([]byte(p)); !errors.Is(err, wire.ErrInvalid) {
			t.Errorf("%s: %v", p, err)
		}
	}

	// The bytes of results without keys, as earlier builds wrote them, and the
	// place of the member when there are keys.
	for _, c := range []struct {
		res  wire.InjectResult
		want string
	}{
		{wire.InjectResult{Outcome: wire.InjectOutcomeSubmitted, Written: wire.InjectWrittenWhole},
			`{"ok":true,"inject":{"outcome":"submitted","written":"whole"}}`},
		{wire.InjectResult{Outcome: wire.InjectOutcomeNotNow, Reason: wire.InjectReasonBlocked, Written: wire.InjectWrittenNothing, Detail: "a | b"},
			`{"ok":true,"inject":{"outcome":"not-now","reason":"blocked","written":"nothing","detail":"a | b"}}`},
		{wire.InjectResult{Outcome: wire.InjectOutcomeNotNow, Reason: wire.InjectReasonComposer, Written: wire.InjectWrittenNothing},
			`{"ok":true,"inject":{"outcome":"not-now","reason":"composer","written":"nothing"}}`},
		{wire.InjectResult{Outcome: wire.InjectOutcomeSubmitted, Written: wire.InjectWrittenWhole, Keys: 3, Detail: "d"},
			`{"ok":true,"inject":{"outcome":"submitted","written":"whole","keys":3,"detail":"d"}}`},
	} {
		p, err := wire.EncodeResponse(wire.Response{OK: true, Inject: &c.res})
		if err != nil || string(p) != c.want {
			t.Errorf("%+v: %s %v, want %s", c.res, p, err, c.want)
		}
	}
}
