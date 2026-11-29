package homegate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/instanceid"
)

type signed struct {
	namespace string
	msg       []byte
	sig       string
}

// recorder is a Signer that remembers what it signed.
type recorder struct {
	inner Signer
	mu    sync.Mutex
	got   []signed
}

func (r *recorder) Sign(namespace string, msg []byte) (string, error) {
	sig, err := r.inner.Sign(namespace, msg)
	r.mu.Lock()
	r.got = append(r.got, signed{namespace, bytes.Clone(msg), sig})
	r.mu.Unlock()
	return sig, err
}

func (r *recorder) take(namespace string) []signed {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []signed
	for _, s := range r.got {
		if s.namespace == namespace {
			out = append(out, s)
		}
	}
	return out
}

func sshPublicLine(pub ed25519.PublicKey) string {
	str := func(b, data []byte) []byte {
		b = binary.BigEndian.AppendUint32(b, uint32(len(data)))
		return append(b, data...)
	}
	blob := str(str(nil, []byte("ssh-ed25519")), pub)
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob)
}

// A signature that instanceid's namespaced signer made verifies in the
// handshake of the home gate, and OpenSSH's own verifier accepts the
// signatures of both sides.
func TestSSHSIGInterop(t *testing.T) {
	// A real state root, with its key in a 0700 directory owned by the caller.
	path := filepath.Join(t.TempDir(), "state")
	root, err := instanceid.OpenRoot(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := instanceid.InitAt(root, "interop"); err != nil {
		t.Fatal(err)
	}
	view, err := instanceid.LoadPublicRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	daemonSigner := &recorder{inner: InstanceSigner(root)}

	r := newRig(t, nil)
	homeSigner := &recorder{inner: KeySigner(r.homeKey)}
	r.identity = Identity{Authority: view.Authority, Incarnation: view.Incarnation, Store: "ataniqd", PublicKey: view.PublicKey}
	r.cfg.Daemon = DaemonPin{UID: testUID, Authority: view.Authority, Incarnation: view.Incarnation, Store: "ataniqd", PublicKey: view.PublicKey}
	r.cfg.HomeSigner = homeSigner
	var err2 error
	if r.srv, err2 = NewServer(r.cfg); err2 != nil {
		t.Fatal(err2)
	}
	cl, err := NewClient(ClientConfig{Identity: r.identity, Signer: daemonSigner, Home: r.home})
	if err != nil {
		t.Fatal(err)
	}

	cs, _ := r.serve()
	conn, err := cl.Handshake(context.Background(), cs)
	if err != nil {
		t.Fatalf("a handshake signed by the instance signer: %v", err)
	}
	defer conn.Close()
	if err := conn.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Snapshot(context.Background(), Raw(`"all"`), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.BindLaunch(context.Background(), bindBody("interop")); err != nil {
		t.Fatal(err)
	}
	tr := conn.Transcript()
	// proofOf picks the proof of this connection from what the daemon signed
	// (the client's start-up self-check signs too).
	proofOf := func() signed {
		for _, s := range daemonSigner.take(NamespaceClient) {
			if bytes.Equal(s.msg, tr[:]) {
				return s
			}
		}
		t.Fatal("the daemon signed no proof of the transcript")
		return signed{}
	}

	t.Run("InstanceSignerVerifiesInHandshake", func(t *testing.T) {
		proof := proofOf()
		// The proof is the instance signer's, over T, in the client namespace.
		if err := wire.VerifyNamespace(view.PublicKey, NamespaceClient, tr[:], proof.sig); err != nil {
			t.Fatal(err)
		}
		for _, other := range []string{NamespaceHome, NamespaceReply} {
			if wire.VerifyNamespace(view.PublicKey, other, tr[:], proof.sig) == nil {
				t.Fatalf("the proof verifies in %s", other)
			}
		}
		// Signed by the key the pin names, not by another instance's.
		stranger := &recorder{inner: KeySigner(r.otherKey)}
		if _, err := NewClient(ClientConfig{Identity: r.identity, Signer: stranger, Home: r.home}); err == nil {
			t.Fatal("a client signer for another key was accepted")
		}
	})

	exe, lookErr := exec.LookPath("ssh-keygen")
	verify := func(t *testing.T, pub ed25519.PublicKey, namespace string, s signed) error {
		t.Helper()
		if errors.Is(lookErr, exec.ErrNotFound) {
			t.Skip("ssh-keygen is absent from PATH; OpenSSH interoperability requires it")
		}
		dir := t.TempDir()
		allowed := filepath.Join(dir, "allowed_signers")
		if err := os.WriteFile(allowed, []byte("gate "+sshPublicLine(pub)+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		sigFile := filepath.Join(dir, "msg.sig")
		if err := os.WriteFile(sigFile, []byte(s.sig), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "-Y", "verify", "-f", allowed, "-I", "gate", "-n", namespace, "-s", sigFile)
		cmd.Stdin = bytes.NewReader(s.msg)
		out, err := cmd.CombinedOutput()
		if err != nil {
			var status *exec.ExitError
			if !errors.As(err, &status) {
				t.Fatalf("ssh-keygen did not run: %v, %s", err, out)
			}
		}
		return err
	}

	t.Run("OpenSSHVerifiesInstanceProof", func(t *testing.T) {
		proof := proofOf()
		if err := verify(t, view.PublicKey, NamespaceClient, proof); err != nil {
			t.Fatalf("ssh-keygen refused the instance signer's proof: %v", err)
		}
		if verify(t, view.PublicKey, NamespaceHome, proof) == nil {
			t.Fatal("ssh-keygen accepted the proof in another namespace")
		}
		tampered := proof
		tampered.msg = append(bytes.Clone(proof.msg), 0)
		if verify(t, view.PublicKey, NamespaceClient, tampered) == nil {
			t.Fatal("ssh-keygen accepted the proof for another message")
		}
	})

	t.Run("OpenSSHVerifiesHomeSignatures", func(t *testing.T) {
		home := pubOf(r.homeKey)
		// hello-home, ready, and the replies to the ping and the snapshot.
		hs := homeSigner.take(NamespaceHome)
		replies := homeSigner.take(NamespaceReply)
		if len(hs) < 3 || len(replies) < 2 { // the self-check, hello-home and ready; snapshot and bind-launch
			t.Fatalf("the home signed %d handshake and %d reply messages", len(hs), len(replies))
		}
		for i, s := range hs {
			if err := verify(t, home, NamespaceHome, s); err != nil {
				t.Fatalf("handshake signature %d: %v", i, err)
			}
		}
		for i, s := range replies {
			if err := verify(t, home, NamespaceReply, s); err != nil {
				t.Fatalf("reply signature %d: %v", i, err)
			}
			// What the client verifies in the package is what OpenSSH verifies.
			if err := wire.VerifyNamespace(home, NamespaceReply, s.msg, s.sig); err != nil {
				t.Fatalf("reply %d in the package: %v", i, err)
			}
		}
		if verify(t, home, NamespaceClient, hs[len(hs)-1]) == nil {
			t.Fatal("ssh-keygen accepted a home signature in the client namespace")
		}
	})
}
