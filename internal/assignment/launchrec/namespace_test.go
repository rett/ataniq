package launchrec_test

import (
	"strings"
	"testing"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
)

// TestSSHSIGNamespaces: the two signature namespaces cannot be confused. An
// event signature never verifies as a launch signature and the reverse.
func TestSSHSIGNamespaces(t *testing.T) {
	key := fxKey(t)
	pub := fxPub(t)
	prefix := launchrec.Namespace + "\x00"

	// eventLike returns the sealed record's line with each signature that a
	// confusion could produce in its place.
	t.Run("EventNotLaunch", func(t *testing.T) {
		r, err := launchrec.Decode(fixtureLines(t)[0])
		if err != nil {
			t.Fatal(err)
		}
		msg, err := launchrec.SigningBytes(r)
		if err != nil {
			t.Fatal(err)
		}
		body := msg[len(prefix):]
		sign := map[string]func() (string, error){
			"event signature over the body":           func() (string, error) { return wire.Sign(key, body) },
			"event signature over the launch message": func() (string, error) { return wire.Sign(key, msg) },
			"event namespace over the launch message": func() (string, error) { return wire.SignNamespace(key, wire.Namespace, msg) },
			"event namespace over the body":           func() (string, error) { return wire.SignNamespace(key, wire.Namespace, body) },
			"event namespace over the body and prefix": func() (string, error) {
				return wire.SignNamespace(key, wire.Namespace, []byte(wire.Namespace+"\x00"+string(body)))
			},
			"launch namespace over the body alone": func() (string, error) { return wire.SignNamespace(key, launchrec.Namespace, body) },
		}
		for name, signer := range sign {
			sig, err := signer()
			if err != nil {
				t.Fatal(err)
			}
			c := cloneRecord(r)
			c.Signature = sig
			line, err := launchrec.Encode(c)
			if err != nil {
				t.Fatal(err)
			}
			_, err = launchrec.VerifySignature(pub, line)
			if err == nil {
				t.Errorf("%s: VerifySignature accepts it", name)
				continue
			}
			refused(t, err, launchrec.ReasonBadSignature)
			e := fxExpect(t)
			refused(t, stop(t, line, e), launchrec.ReasonBadSignature)
			refused(t, start(t, line, e, inWindow(0)), launchrec.ReasonBadSignature)
		}
		// The right signature over the same message passes.
		sig, err := wire.SignNamespace(key, launchrec.Namespace, msg)
		if err != nil {
			t.Fatal(err)
		}
		c := cloneRecord(r)
		c.Signature = sig
		line, err := launchrec.Encode(c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := launchrec.VerifySignature(pub, line); err != nil {
			t.Fatal(err)
		}
		if err := stop(t, line, fxExpect(t)); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("LaunchNotEvent", func(t *testing.T) {
		line := fixtureLines(t)[0]
		r, err := launchrec.Decode(line)
		if err != nil {
			t.Fatal(err)
		}
		msg, err := launchrec.SigningBytes(r)
		if err != nil {
			t.Fatal(err)
		}
		body := msg[len(prefix):]
		for name, in := range map[string][]byte{
			"the signing bytes": msg, "the body": body, "the line": line, "the line without LF": line[:len(line)-1],
			"the event prefix and the body": []byte(wire.Namespace + "\x00" + string(body)),
		} {
			if err := wire.Verify(pub, in, r.Signature); err == nil {
				t.Errorf("wire.Verify accepts a launch signature over %s", name)
			}
			if err := wire.VerifyNamespace(pub, wire.Namespace, in, r.Signature); err == nil {
				t.Errorf("wire.VerifyNamespace in the event namespace accepts a launch signature over %s", name)
			}
		}
		if err := wire.VerifyNamespace(pub, launchrec.Namespace, msg, r.Signature); err != nil {
			t.Errorf("the control: the launch namespace does not verify: %v", err)
		}
		if strings.Contains(launchrec.Namespace, wire.Namespace) || launchrec.Namespace == wire.Namespace {
			t.Error("the namespaces are not distinct")
		}
	})
}
