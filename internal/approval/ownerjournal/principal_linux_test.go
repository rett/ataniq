package ownerjournal

import (
	"strings"
	"testing"
	"time"
)

// The count of a request names its principal, and the count of a request of
// none is the entry every earlier build wrote.
func TestACountNamesThePrincipalOfItsRequest(t *testing.T) {
	path := newPath(t)
	s := mustOpen(t, path)
	for name, c := range map[string]Count{
		"capitals":      {Project: "project-a", At: base, RequestID: "rq-one", Principal: "Desk"},
		"a space":       {Project: "project-a", At: base, RequestID: "rq-one", Principal: "desk one"},
		"over 64 bytes": {Project: "project-a", At: base, RequestID: "rq-one", Principal: strings.Repeat("d", 65)},
	} {
		if err := s.AppendCount(c); err == nil {
			t.Errorf("AppendCount took a principal with %s", name)
		}
	}
	for _, c := range []Count{
		{Project: "project-a", At: base, RequestID: "rq-one", PendingID: "ap-one", Met: true},
		{Project: "project-a", At: base.Add(time.Second), RequestID: "rq-two", PendingID: "ap-two", Principal: "desk-one"},
		{Project: "project-a", At: base.Add(2 * time.Second), RequestID: "rq-three", Principal: "desk-two", Reason: "no card: request-invalid"},
	} {
		if err := s.AppendCount(c); err != nil {
			t.Fatal(err)
		}
	}
	mustClose(t, s)
	s = mustOpen(t, path)
	entries := mustEntries(t, s)
	if len(entries) != 3 {
		t.Fatalf("entries %+v", entries)
	}
	if string(entries[0].Body) != `{"met":true,"reason":"","request_id":"rq-one"}` {
		t.Fatalf("the count of a request of none is not the earlier build's: %s", entries[0].Body)
	}
	if string(entries[1].Body) != `{"met":false,"principal":"desk-one","reason":"","request_id":"rq-two"}` {
		t.Fatalf("the count of a bound request: %s", entries[1].Body)
	}
	got, err := s.Counts("project-a")
	if err != nil || len(got) != 3 || got[0].Principal != "" || got[1].Principal != "desk-one" || got[2].Principal != "desk-two" {
		t.Fatalf("counts %+v, %v", got, err)
	}
}
