package clientapi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// The decoder of a receipt holds a closed list of results and none of reasons,
// so both words of a removal decode with every result.
func TestSendRemovalReasons(t *testing.T) {
	if SendComposer != "composer" || SendEarlierRemoved != "earlier-removed" {
		t.Fatalf("words %q and %q", SendComposer, SendEarlierRemoved)
	}
	for _, reason := range []string{SendComposer, SendEarlierRemoved} {
		for _, result := range []string{"done", "not-done", "uncertain"} {
			want := LeadReceipt{Result: result, Reason: reason, Launch: sendLaunch}
			body, err := json.Marshal(Admitted{CommandID: sendID, Admission: "a", Receipt: want})
			if err != nil {
				t.Fatal(err)
			}
			if member := `"receipt":{"result":"` + result + `","reason":"` + reason + `","launch":"` + sendLaunch + `"}`; !strings.Contains(string(body), member) {
				t.Errorf("%s with %s encodes as %s", reason, result, body)
			}
			_, raw, err := deskCall(t, OpLeadSend, testSend(), `{"protocol":"ataniq.client/2","request_id":"c-1","ok":true,"result":`+string(body)+`}`)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := DecodeDeskReceipt(raw, sendID); err != nil || got != want {
				t.Errorf("receipt %s decoded as %+v, %v", raw, got, err)
			}
			// Neither word brings a member or a form with it.
			for name, bad := range map[string]string{
				"an uncertain ID":   strings.Replace(string(raw), `"result":`, `"uncertain_id":"earlier","result":`, 1),
				"a reason by case":  strings.Replace(string(raw), `"reason":`, `"Reason":`, 1),
				"a repeated reason": strings.Replace(string(raw), `"result":`, `"reason":"`+reason+`","result":`, 1),
				"another result":    strings.Replace(string(raw), `"result":"`+result+`"`, `"result":"`+reason+`"`, 1),
			} {
				if bad == string(raw) {
					t.Fatalf("%s: the receipt %s was not changed", name, raw)
				}
				if got, err := DecodeDeskReceipt([]byte(bad), sendID); !errors.Is(err, ErrBadResponse) {
					t.Errorf("%s with %s and %s: %+v, %v", reason, result, name, got, err)
				}
			}
		}
		// Neither word is a reason of a refusal before admission.
		if got, refused := SendRefusalReason(&Error{Code: CodeSendRefused, Message: reason}); !refused || got != "" {
			t.Errorf("%s as a refusal: %q, %v", reason, got, refused)
		}
	}
}
