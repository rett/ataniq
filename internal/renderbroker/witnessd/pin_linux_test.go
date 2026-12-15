package witnessd

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"ataniq/internal/renderbroker/rbstate"
)

func requireLatched(t *testing.T, c *Client) {
	t.Helper()
	if _, err := c.LoadWitness(); !errors.Is(err, ErrForeign) {
		t.Fatalf("latched load: %v", err)
	}
	if err := c.SaveWitness(nil, rbstate.Evidence{}); !errors.Is(err, ErrForeign) {
		t.Fatalf("latched save: %v", err)
	}
}

func TestWitnessClientPin(t *testing.T) {
	for _, change := range []string{"unchanged", "amended", "replaced"} {
		t.Run(change, func(t *testing.T) {
			dir, broker := newState(t), brokerDir(t)
			s := serve(t, dir, Config{})
			c := s.client(t, broker)
			doc := genesis().wire(t)
			if err := c.SaveWitness(doc, rbstate.Evidence{BrokerKey: fixtureKey.public()}); err != nil {
				t.Fatal(err)
			}
			if _, err := c.LoadWitness(); err != nil {
				t.Fatal(err)
			}
			s.stop()
			clean := filepath.Join(t.TempDir(), "clean")
			copyTree(t, dir, clean)
			switch change {
			case "amended":
				if err := Amend(dir, doc); err != nil { // same document, new mark
					t.Fatal(err)
				}
			case "replaced":
				other := filepath.Join(t.TempDir(), "other")
				copyTree(t, dir, other)
				for i := int64(1); i <= 3; i++ {
					d := genesis()
					d.audit = i
					if err := Amend(other, d.wire(t)); err != nil {
						t.Fatal(err)
					}
				}
				replaceTree(t, other, dir)
			}
			s.start(Config{})
			got, err := c.LoadWitness()
			if change == "unchanged" {
				if err != nil || !bytes.Equal(got, doc) {
					t.Fatalf("clean restart: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrForeign) {
				t.Fatalf("running client: %v", err)
			}
			if _, err := s.client(t, broker).LoadWitness(); !errors.Is(err, ErrAhead) {
				t.Fatalf("fresh client: %v", err)
			}
			s.stop()
			replaceTree(t, clean, dir)
			s.start(Config{})
			requireLatched(t, c)
			if _, err := s.client(t, broker).LoadWitness(); err != nil {
				t.Fatalf("original matched pair: %v", err)
			}
		})
	}
}

// Use the real witness, anchor and state codec with an in-process exchange.
func diskClient(a Anchor, w *Witness) *Client {
	server := Server{cfg: Config{Witness: w}}
	return &Client{anchor: a, exchange: func(r request) (State, error) {
		s, err := server.run(r)
		if err != nil {
			return State{}, err
		}
		raw, err := encodeState(s)
		if err != nil {
			return State{}, err
		}
		return decodeReply(raw)
	}}
}

func TestWitnessPinSurvivesReadError(t *testing.T) {
	for _, field := range []string{"sequence", "head", "document"} {
		t.Run(field, func(t *testing.T) {
			w := openWitness(t, newState(t))
			a, err := OpenAnchor(brokerDir(t))
			if err != nil {
				t.Fatal(err)
			}
			c := diskClient(a, w)
			if err := c.SaveWitness(genesis().wire(t), rbstate.Evidence{BrokerKey: fixtureKey.public()}); err != nil {
				t.Fatal(err)
			}
			disconnected := errors.New("connection closed")
			c.exchange = func(request) (State, error) { return State{}, disconnected }
			if _, err := c.LoadWitness(); !errors.Is(err, disconnected) {
				t.Fatalf("interrupted read: %v", err)
			}
			s, err := w.Read(1)
			if err != nil {
				t.Fatal(err)
			}
			switch field {
			case "sequence":
				s.Seq++
			case "head":
				s.Head = hash("other mark")
			case "document":
				d := genesis()
				d.audit = 1
				s.Witness = d.wire(t)
				s.Digest = digest(s.Witness)
			}
			c.exchange = func(request) (State, error) { return s, nil }
			requireLatched(t, c)
		})
	}
}

func TestWitnessPendingGenesis(t *testing.T) {
	w := openWitness(t, newState(t))
	a, err := OpenAnchor(brokerDir(t))
	if err != nil {
		t.Fatal(err)
	}
	c := diskClient(a, w)
	if _, err := c.LoadWitness(); !errors.Is(err, ErrEmpty) {
		t.Fatal(err)
	}
	c.exchange = func(request) (State, error) { return State{}, errors.New("disconnected") }
	if err := c.SaveWitness(genesis().wire(t), rbstate.Evidence{BrokerKey: fixtureKey.public()}); err == nil {
		t.Fatal("missing save error")
	}
	fresh := diskClient(a, w)
	if _, err := fresh.LoadWitness(); !errors.Is(err, ErrEmpty) {
		t.Fatal(err)
	}
	// Once recovery found the empty journal, the old pending digest no
	// longer authorizes a later genesis at the next restart.
	if _, err := w.Genesis(0, genesis().wire(t), fixtureKey.public()); err != nil {
		t.Fatal(err)
	}
	if _, err := diskClient(a, w).LoadWitness(); !errors.Is(err, ErrAhead) {
		t.Fatalf("genesis after the intent was cleared: %v", err)
	}
}

func TestWitnessPendingRecovery(t *testing.T) {
	for _, outcome := range []string{"acknowledged", "unsent", "written", "abandoned", "different write", "different abandon", "two writes"} {
		t.Run(outcome, func(t *testing.T) {
			dir, broker := newState(t), brokerDir(t)
			w := openWitness(t, dir)
			g := genesis().wire(t)
			start, err := w.Genesis(0, g, fixtureKey.public())
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(broker, AnchorName)
			legacy := []byte(fmt.Sprintf(`{"format":"render-witness-anchor/1","head":%q,"seq":1}`, start.Head))
			if err := os.WriteFile(path, legacy, 0o600); err != nil {
				t.Fatal(err)
			}
			a, err := OpenAnchor(broker)
			if err != nil {
				t.Fatal(err)
			}
			c := diskClient(a, w)
			if _, err := c.LoadWitness(); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, legacy) {
				t.Fatalf("load changed legacy anchor: %s, %v", b, err)
			}
			d := genesis()
			d.audit = 1
			pending := d.wire(t)
			intent := Mark{Seq: 1, Head: start.Head, Pending: digest(pending)}
			if outcome == "abandoned" || outcome == "different abandon" {
				w.step = func(point string) error {
					if point == "document" {
						return errors.New("interrupted document save")
					}
					return nil
				}
			}
			exchange := c.exchange
			lost := errors.New("lost exchange")
			c.exchange = func(r request) (State, error) {
				if got, err := a.Load(); err != nil || got != intent {
					t.Fatalf("anchor before send: %+v, %v", got, err)
				}
				if outcome == "unsent" {
					return State{}, lost
				}
				if outcome == "different write" || outcome == "different abandon" {
					d.audit = 2
					r.Witness = d.wire(t)
				}
				s, err := exchange(r)
				if err != nil || outcome == "acknowledged" {
					return s, err
				}
				return State{}, lost
			}
			err = c.SaveWitness(pending, rbstate.Evidence{})
			if outcome == "acknowledged" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				if !errors.Is(err, lost) && !errors.Is(err, ErrBroken) {
					t.Fatalf("interrupted save: %v", err)
				}
				requireLatched(t, c)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if outcome == "two writes" {
				if err := Amend(dir, g); err != nil { // original bytes, no abandon
					t.Fatal(err)
				}
			}
			w = openWitness(t, dir)
			fresh := diskClient(a, w)
			got, err := fresh.LoadWitness()
			m, loadErr := a.Load()
			if loadErr != nil {
				t.Fatal(loadErr)
			}
			switch outcome {
			case "different write", "different abandon", "two writes":
				if !errors.Is(err, ErrAhead) || m != intent {
					t.Fatalf("unexpected history: %v, anchor %+v", err, m)
				}
			default:
				state, readErr := w.Read(0)
				if err != nil || readErr != nil || m != (Mark{Seq: state.Seq, Head: state.Head}) {
					t.Fatalf("recovery: %v, witness %v, anchor %+v", err, readErr, m)
				}
				want := g
				if outcome == "written" || outcome == "acknowledged" {
					want = pending
				}
				if !bytes.Equal(got, want) {
					t.Fatal("recovered another document")
				}
			}
		})
	}
}
