package viewdrain

import (
	"testing"
	"time"
)

const (
	idA = "11111111111111111111111111111111"
	idB = "22222222222222222222222222222222"
	idC = "33333333333333333333333333333333"

	hashA1 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashA2 = "abababababababababababababababababababababababababababababababab"
	hashB1 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func receiptFor(rev Revocation, t Target) Receipt {
	return Receipt{RevokeID: rev.ID, Revision: rev.Revision, Incarnation: t.Incarnation, Viewers: 1, Tickets: 0}
}

func revA(rev uint64, incs ...string) Revocation {
	r := Revocation{ID: idA, Revision: rev, Subject: "device-a"}
	for _, inc := range incs {
		r.Targets = append(r.Targets, Target{Incarnation: inc, DeskConns: []string{hashA1, hashA2}})
	}
	return r
}

func emptyLog(t *testing.T) *Log {
	t.Helper()
	l, err := Replay(nil, Options{DrainTimeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func replay(t *testing.T, recs []Record) *Log {
	t.Helper()
	l, err := Replay(recs, Options{DrainTimeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func kindsEqual(got []Kind, want ...Kind) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
