package seatlink

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/seatapp"
)

// CF01 slice 7, the seat's side. The daemon answers a card of another
// principal exactly as a card that is not there (approval-void), and the
// link, which sees only the gate's code, must not make a difference of its
// own: the same error, the same operations asked of the gate, and nothing
// remembered of a card the gate would not show.
func TestCF01(t *testing.T) {
	const (
		foreign = "ap-20261120-0098" // a card the daemon holds for another principal
		absent  = "ap-20261120-0099" // a card nobody holds
	)
	t.Run("ForeignCard", func(t *testing.T) {
		probe := func(id string) (errs []error, ops []string, kept bool) {
			f, d, _ := readGate(t, []string{"read"})
			// The daemon holds a card under the foreign id, for another
			// principal, and answers it approval-void; under the absent id it
			// holds none. So the two probes take different paths in the
			// daemon, and only the answer is the same.
			f.holdForAnother(foreign)
			ctx := context.Background()
			_, e1 := d.Show(ctx, id)
			_, e2 := d.Pages(ctx, id, 0)
			errs = []error{e1, e2}
			f.mu.Lock()
			ops = append([]string(nil), f.ops...)
			f.mu.Unlock()
			_, shown := d.shown.get(id)
			// The held card was reached by both calls for the foreign id, and
			// by none for the absent one: the probes are two cases.
			wantAsked := 0
			if id == foreign {
				wantAsked = 2
			}
			if asked := f.foreignAsked(); len(asked) != wantAsked {
				t.Fatalf("the daemon's held card was asked for %d times for %s, want %d", len(asked), id, wantAsked)
			}
			return errs, ops, shown || d.reviews.get(id) != ""
		}
		fe, fo, fk := probe(foreign)
		ae, ao, ak := probe(absent)
		for i := range fe {
			if !errors.Is(fe[i], seatapp.ErrNoCard) || !errors.Is(ae[i], seatapp.ErrNoCard) {
				t.Fatalf("call %d: foreign %v, absent %v, want ErrNoCard for both", i, fe[i], ae[i])
			}
			if fe[i].Error() != ae[i].Error() {
				t.Fatalf("call %d: foreign %q, absent %q", i, fe[i], ae[i])
			}
		}
		if !reflect.DeepEqual(fo, ao) {
			t.Fatalf("the gate was asked %v for a foreign card and %v for an absent one", fo, ao)
		}
		if fk || ak {
			t.Fatal("the link kept something of a card the gate would not show")
		}
	})

	// The phone's listing is the gate's rows and the number left out, as the
	// gate scoped them to the principal of this seat. The link adds no row,
	// and the daemon's request count, which is scoped the same way, is not
	// carried to the phone at all.
	t.Run("HiddenCounts", func(t *testing.T) {
		raw, err := ownerwire.EncodeListing(ownerwire.Listing{
			Pending: []ownerwire.PendingItem{}, Recent: []ownerwire.RecentItem{}, Rules: []ownerwire.Rule{},
			NotListed: 2, Count: ownerwire.Count{Requests: 5, WouldMeet: 1},
		})
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := ownerwire.DecodeListing(raw)
		if err != nil {
			t.Fatal(err)
		}
		l, err := listingOf(decoded)
		if err != nil {
			t.Fatal(err)
		}
		if len(l.Pending) != 0 || len(l.Recent) != 0 || l.NotListed != 2 {
			t.Fatalf("the seat's listing: %+v", l)
		}
	})
}
