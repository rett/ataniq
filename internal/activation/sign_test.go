package activation

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/hostlayout"
)

// principal is the principal of the golden pin.
const principal = "activation-signer"

func seedKey(t *testing.T, name string) ed25519.PrivateKey {
	t.Helper()
	seed, err := hex.DecodeString(strings.TrimSpace(string(readFixture(t, name))))
	if err != nil || len(seed) != ed25519.SeedSize {
		t.Fatal("invalid test seed", err)
	}
	return ed25519.NewKeyFromSeed(seed)
}

func signerKey(t *testing.T) ed25519.PrivateKey { return seedKey(t, "test-key.seed") }

func sshString(b []byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(b))), b...)
}

// keyBase64 is the base64 of the OpenSSH public key blob of pub.
func keyBase64(pub ed25519.PublicKey) string {
	blob := append(sshString([]byte("ssh-ed25519")), sshString(pub)...)
	return base64.StdEncoding.EncodeToString(blob)
}

// pinFor is the pin file of the required form for pub.
func pinFor(pub ed25519.PublicKey) []byte {
	return []byte(principal + " " + pinOption + " ssh-ed25519 " + keyBase64(pub) + "\n")
}

func signRecord(t *testing.T, key ed25519.PrivateKey, namespace string, file []byte) string {
	t.Helper()
	sig, err := wire.SignNamespace(key, namespace, file)
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func wantRefused(t *testing.T, err error, reason Reason) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Reason != reason {
		t.Fatalf("got %v, want a refusal with reason %s", err, reason)
	}
}

func init() {
	register("WrongNamespaceRefused", func(t *testing.T) {
		key := signerKey(t)
		pin := pinFor(key.Public().(ed25519.PublicKey))
		file := fixtureFile(t)
		if _, err := Verify(file, signRecord(t, key, Namespace, file), pin); err != nil {
			t.Fatal(err)
		}
		for _, ns := range []string{"ataniq-witness-activation", "ataniq.homegate.v1", "ataniq.managed.activation.v2", "ataniq.managed.activation", "x"} {
			_, err := Verify(file, signRecord(t, key, ns, file), pin)
			wantRefused(t, err, ReasonInvalid)
		}
	})

	register("WrongSignerRefused", func(t *testing.T) {
		key := signerKey(t)
		pub := key.Public().(ed25519.PublicKey)
		other := seedKey(t, "witness-key.seed")
		otherPub := other.Public().(ed25519.PublicKey)
		file := fixtureFile(t)
		good := signRecord(t, key, Namespace, file)
		// A signature by another key.
		_, err := Verify(file, signRecord(t, other, Namespace, file), pinFor(pub))
		wantRefused(t, err, ReasonInvalid)
		// The right signature against a pin that names another key.
		_, err = Verify(file, good, pinFor(otherPub))
		wantRefused(t, err, ReasonInvalid)
		// A signature over other bytes, a damaged armor, an empty one.
		_, err = Verify(append(bytes.Clone(file[:len(file)-2]), '\n', '\n'), good, pinFor(pub))
		wantRefused(t, err, ReasonInvalid)
		for _, sig := range []string{"", strings.ReplaceAll(good, "\n", "\r\n"), good + "extra\n", "x" + good, strings.Replace(good, "SSH SIGNATURE", "SSH SIGNATURF", 1)} {
			_, err = Verify(file, sig, pinFor(pub))
			wantRefused(t, err, ReasonInvalid)
		}
		// The good signature passes, with the signer's fingerprint.
		v, err := Verify(file, good, pinFor(pub))
		if err != nil || v.KeyID != wire.KeyID(pub) || v.Digest != Digest(file) {
			t.Fatalf("verify: %v %+v", err, v)
		}
		// An oversized file is refused before the signature is read.
		_, err = Verify(bytes.Repeat([]byte("x"), MaxRecordBytes+1), good, pinFor(pub))
		wantRefused(t, err, ReasonInvalid)
		// A signed file that is not a valid record is refused as one.
		bad := []byte("{}\n")
		_, err = Verify(bad, signRecord(t, key, Namespace, bad), pinFor(pub))
		wantRefused(t, err, ReasonInvalid)
	})

	register("SignerPinRules", func(t *testing.T) {
		pub := signerKey(t).Public().(ed25519.PublicKey)
		b64 := keyBase64(pub)
		line := principal + " " + pinOption + " ssh-ed25519 " + b64
		for name, pin := range map[string]string{
			"plain":             line + "\n",
			"no final newline":  line,
			"comment field":     line + " owner laptop\n",
			"comment lines":     "# the signer\n" + line + "\n# end\n",
			"blank lines":       "\n\n" + line + "\n \t\n",
			"tab separators":    principal + "\t" + pinOption + "\tssh-ed25519\t" + b64 + "\n",
			"principal pattern": "a*,b " + pinOption + " ssh-ed25519 " + b64 + "\n",
		} {
			got, id, err := ParseSigners([]byte(pin))
			if err != nil || !got.Equal(pub) || id != wire.KeyID(pub) {
				t.Errorf("%s: %v", name, err)
			}
		}
		other := seedKey(t, "witness-key.seed").Public().(ed25519.PublicKey)
		sk := append(sshString([]byte("sk-ssh-ed25519@openssh.com")), sshString(pub)...)
		sk = append(sk, sshString([]byte("ssh:"))...)
		rsa := sshString([]byte("ssh-rsa"))
		for name, pin := range map[string]string{
			"empty":                 "",
			"only comments":         "# a\n\n",
			"no key line":           "\n\n",
			"two key lines":         line + "\n" + line + "\n",
			"two keys":              line + "\n" + principal + " " + pinOption + " ssh-ed25519 " + keyBase64(other) + "\n",
			"no option":             principal + " ssh-ed25519 " + b64 + "\n",
			"namespace list":        principal + ` namespaces="a,b" ssh-ed25519 ` + b64 + "\n",
			"list with ours":        principal + ` namespaces="` + Namespace + `,x" ssh-ed25519 ` + b64 + "\n",
			"other namespace":       principal + ` namespaces="ataniq-witness-activation" ssh-ed25519 ` + b64 + "\n",
			"v2 namespace":          principal + ` namespaces="ataniq.managed.activation.v2" ssh-ed25519 ` + b64 + "\n",
			"cert-authority":        principal + " cert-authority " + pinOption + " ssh-ed25519 " + b64 + "\n",
			"cert-authority joined": principal + " " + pinOption + ",cert-authority ssh-ed25519 " + b64 + "\n",
			"valid-before":          principal + " " + pinOption + ` valid-before="20990101" ssh-ed25519 ` + b64 + "\n",
			"valid-after":           principal + " " + pinOption + `,valid-after="20200101" ssh-ed25519 ` + b64 + "\n",
			"rsa type":              principal + " " + pinOption + " ssh-rsa " + base64.StdEncoding.EncodeToString(rsa) + "\n",
			"security key type":     principal + " " + pinOption + " sk-ssh-ed25519@openssh.com " + base64.StdEncoding.EncodeToString(sk) + "\n",
			"type and blob differ":  principal + " " + pinOption + " ssh-ed25519 " + base64.StdEncoding.EncodeToString(sk) + "\n",
			"bad blob":              principal + " " + pinOption + " ssh-ed25519 " + b64[:len(b64)-8] + "\n",
			"not base64":            principal + " " + pinOption + " ssh-ed25519 !!!!\n",
			"short key":             principal + " " + pinOption + " ssh-ed25519\n",
			"no principal":          pinOption + " ssh-ed25519 " + b64 + "\n",
			"leading space":         " " + line + "\n",
			"quote in principal":    `a"b ` + pinOption + " ssh-ed25519 " + b64 + "\n",
			"comment principal":     "#" + principal + " " + pinOption + " ssh-ed25519 " + b64 + "\n",
			"NUL":                   line + "\x00\n",
			"CR":                    line + "\r\n",
			"invalid UTF-8":         line + " \xff\n",
			"over 4 KiB":            line + " " + strings.Repeat("c", maxPinBytes) + "\n",
		} {
			if _, _, err := ParseSigners([]byte(pin)); err == nil {
				t.Errorf("%s: accepted", name)
			} else {
				wantRefused(t, err, ReasonInvalid)
			}
		}
		// A pin of exactly 4 KiB is accepted.
		pad := maxPinBytes - len(line) - 2
		exact := line + " " + strings.Repeat("c", pad) + "\n"
		if len(exact) != maxPinBytes {
			t.Fatalf("pin of %d bytes", len(exact))
		}
		if _, _, err := ParseSigners([]byte(exact)); err != nil {
			t.Fatal(err)
		}
	})
}

// sshKeygen finds ssh-keygen, or skips as the wire package's helper does.
func sshKeygen(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("ssh-keygen")
	if errors.Is(err, exec.ErrNotFound) {
		t.Skip("ssh-keygen is absent from PATH; OpenSSH interoperability requires it")
	}
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestActivationOpenSSH(t *testing.T) {
	if hostlayout.Mode != "release" {
		t.Skip("the dev profile has no signature")
	}
	t.Run("KeygenSignatureVerifies", func(t *testing.T) {
		exe := sshKeygen(t)
		dir := t.TempDir()
		keyfile := filepath.Join(dir, "key")
		if out, err := exec.Command(exe, "-q", "-t", "ed25519", "-N", "", "-C", "fixture", "-f", keyfile).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		pub, err := os.ReadFile(keyfile + ".pub")
		if err != nil {
			t.Fatal(err)
		}
		pin := []byte(principal + " " + pinOption + " " + string(pub))
		file := fixtureFile(t)
		for _, c := range []struct {
			namespace string
			accept    bool
		}{{Namespace, true}, {"ataniq-witness-activation", false}} {
			record := filepath.Join(dir, "managed-activation.json")
			os.Remove(record + ".sig")
			if err := os.WriteFile(record, file, 0o600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command(exe, "-Y", "sign", "-n", c.namespace, "-f", keyfile, record).CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
			sig, err := os.ReadFile(record + ".sig")
			if err != nil {
				t.Fatal(err)
			}
			v, err := Verify(file, string(sig), pin)
			if c.accept && (err != nil || v.Digest != Digest(file)) {
				t.Fatalf("%s: %v", c.namespace, err)
			}
			if !c.accept {
				wantRefused(t, err, ReasonInvalid)
			}
		}
	})

	t.Run("KeygenAcceptsGoldenPin", func(t *testing.T) {
		exe := sshKeygen(t)
		verify := func(namespace string) error {
			cmd := exec.Command(exe, "-Y", "verify", "-f", "testdata/activation-signers", "-I", principal, "-n", namespace, "-s", "testdata/record.json.sig")
			cmd.Stdin = bytes.NewReader(readFixture(t, "record.json"))
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Logf("%s: %s", namespace, out)
			}
			return err
		}
		if err := verify(Namespace); err != nil {
			t.Fatal(err)
		}
		for _, ns := range []string{"ataniq-witness-activation", "ataniq.managed.activation.v2", "other"} {
			if err := verify(ns); err == nil {
				t.Fatalf("OpenSSH accepted namespace %s against the golden pin", ns)
			}
		}
	})
}
