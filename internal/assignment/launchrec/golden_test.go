package launchrec_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
)

// The golden constants below were each checked once outside Go, so that the
// golden is not only Go agreeing with itself (testdata/README.md):
//
//	head -n1 testdata/launches.v1.jsonl | tr -d '\n' | sha256sum
//	{ printf 'ataniq.launch.chain.v1\000'; sed -n 2p testdata/launches.v1.jsonl | tr -d '\n'; } | sha256sum
//
// (and 3p, 4p). The tuple digests and the names come from
// testdata/check_golden.py, which builds the canonical tuple bytes from their
// written layout with hashlib alone, and prints these constants.
const goldenHeaderHash = "ec413feabd3013f518df927e0bc96ea43a0df287fa885aab32870e1a530d6fe4"

var goldenChain = [3]string{
	"4c8229864a02da5533fa3c89ad5c0aafc8406d038aa9043b8a0f95a4133d0712",
	"1977cfeba3ca272eb58f19d98642869a57414d69bb993a4684dd8e4b6e4e7bc4",
	"d8e5d02b163ca5e1f897eeb0f48e82370caff765bee654c391e726cff482f534",
}

var goldenDigests = [3]string{
	"612458bfd9323dafad585552286d0e3c9cce1c9a2f303805bccacd04ee64ee73",
	"43a29a23d06683ce2919a9d1ee2689eedb41c50111172755d957d006229e69c6",
	"333372251e06d9a24dc0bff134c66b4f3d5bc2e2afbf225582f274e5ae4f2164",
}

var goldenHolderNames = [3]string{
	"ataniq-m2-612458bfd9323dafad585552286d0e3c-holder.service",
	"ataniq-m2-43a29a23d06683ce2919a9d1ee2689ee-holder.service",
	"ataniq-m2-333372251e06d9a24dc0bff134c66b4f-holder.service",
}

var goldenWorkloadNames = [3]string{
	"ataniq-m2-612458bfd9323dafad585552286d0e3c-workload.service",
	"ataniq-m2-43a29a23d06683ce2919a9d1ee2689ee-workload.service",
	"ataniq-m2-333372251e06d9a24dc0bff134c66b4f-workload.service",
}

func init() {
	launchRecord("GoldenHeaderAndRecords", func(t *testing.T) {
		if *update {
			writeFixtures(t)
		}
		want, err := os.ReadFile("testdata/launches.v1.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		file, lines := sealedFixture(t)
		if !bytes.Equal(file, want) {
			t.Fatal("Seal of the fixture values is not testdata/launches.v1.jsonl byte for byte")
		}
		header, err := launchrec.EncodeHeader(fxHeader(t))
		if err != nil {
			t.Fatal(err)
		}
		if got := launchrec.HeaderHash(header); got != goldenHeaderHash {
			t.Errorf("HeaderHash is %s, want %s", got, goldenHeaderHash)
		}
		for i, line := range lines {
			if got := launchrec.ChainHash(line); got != goldenChain[i] {
				t.Errorf("ChainHash of record %d is %s, want %s", i+1, got, goldenChain[i])
			}
			r, err := launchrec.Decode(line)
			if err != nil {
				t.Fatalf("record %d: %v", i+1, err)
			}
			if r.Unit.TupleDigest != goldenDigests[i] || r.Unit.Name != goldenHolderNames[i] {
				t.Errorf("record %d: unit is %+v, want %s and %s", i+1, r.Unit, goldenDigests[i], goldenHolderNames[i])
			}
			if w, err := r.WorkloadName(); err != nil || w != goldenWorkloadNames[i] {
				t.Errorf("record %d: workload name is %q (%v), want %s", i+1, w, err, goldenWorkloadNames[i])
			}
			if u, err := launchrec.DeriveUnit(r); err != nil || u != r.Unit {
				t.Errorf("record %d: DeriveUnit is %+v (%v)", i+1, u, err)
			}
		}
		// The fixture parses and replays, and its head is the third record's.
		log, err := launchrec.Replay(want, fxPub(t), fxLedgerHeader(t), fxAt())
		if err != nil {
			t.Fatal(err)
		}
		seq, hash := log.Head()
		if seq != 3 || hash != goldenChain[2] {
			t.Errorf("Head is %d %s, want 3 %s", seq, hash, goldenChain[2])
		}
		// The pin file is the fixture key's.
		pin, err := os.ReadFile("testdata/allowed_signers")
		if err != nil {
			t.Fatal(err)
		}
		if string(pin) != allowedSigners(fxPub(t)) {
			t.Error("testdata/allowed_signers does not pin the fixture key")
		}
		if got, _, err := wire.LoadPublicKey(string(pin)); err != nil || !got.Equal(fxPub(t)) {
			t.Errorf("wire does not load the fixture pin: %v", err)
		}
	})

	launchRecord("OpenSSHVerifiesGolden", func(t *testing.T) {
		exe, err := exec.LookPath("ssh-keygen")
		if errors.Is(err, exec.ErrNotFound) {
			t.Skip("ssh-keygen is absent from PATH; OpenSSH interoperability requires it")
		}
		if err != nil {
			t.Fatal(err)
		}
		file, err := os.ReadFile("testdata/launches.v1.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		_, records, _ := strings.Cut(string(file), "\n")
		dir := t.TempDir()
		var checked int
		for i, line := range strings.SplitAfter(records, "\n") {
			if line == "" {
				continue
			}
			r, err := launchrec.Decode([]byte(line))
			if err != nil {
				t.Fatal(err)
			}
			msg, err := launchrec.SigningBytes(r)
			if err != nil {
				t.Fatal(err)
			}
			sigFile := filepath.Join(dir, "sig")
			if err := os.WriteFile(sigFile, []byte(r.Signature), 0o600); err != nil {
				t.Fatal(err)
			}
			verify := func(namespace string, input []byte, accept bool) {
				t.Helper()
				cmd := exec.Command(exe, "-Y", "verify", "-f", "testdata/allowed_signers", "-I", "fixture", "-n", namespace, "-s", sigFile)
				cmd.Stdin = bytes.NewReader(input)
				out, err := cmd.CombinedOutput()
				if (err == nil) != accept {
					t.Fatalf("record %d: verify in %s: %v, %s", i+1, namespace, err, out)
				}
				if err != nil {
					var status *exec.ExitError
					if !errors.As(err, &status) || status.ExitCode() <= 0 {
						t.Fatalf("unexpected OpenSSH failure: %v, %s", err, out)
					}
				}
			}
			verify(launchrec.Namespace, msg, true)
			verify(launchrec.Namespace, append(append([]byte{}, msg...), '!'), false)
			verify(wire.Namespace, msg, false)
			checked++
		}
		if checked != 3 {
			t.Fatalf("checked %d records, want 3", checked)
		}
	})
}
