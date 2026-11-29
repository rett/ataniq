package sandboxfilter

import (
	"bytes"
	"encoding/binary"
	"errors"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

// n4Cases are the subtests that need the native ABI; their files register them.
var n4Cases []struct {
	name string
	fn   func(*testing.T)
}

func n4Case(name string, fn func(*testing.T)) {
	n4Cases = append(n4Cases, struct {
		name string
		fn   func(*testing.T)
	}{name, fn})
}

func TestN4(t *testing.T) {
	for _, c := range n4Cases {
		t.Run(c.name, c.fn)
	}
	t.Run("OtherArchRefused", func(t *testing.T) {
		for _, arch := range []string{"386", "arm", "arm64", "loong64", "ppc64le", "riscv64", "s390x", "mips64", ""} {
			if err := RequireArch(arch); !errors.Is(err, ErrUnsupportedArch) {
				t.Fatalf("%q: %v", arch, err)
			}
		}
		if err := RequireArch("amd64"); err != nil {
			t.Fatal(err)
		}
		if runtime.GOARCH != "amd64" {
			// Native refusal: no filter, no digest of a program for another ABI.
			if err := Install([]unix.SockFilter{{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW}}); !errors.Is(err, ErrUnsupportedArch) {
				t.Fatalf("Install on %s: %v", runtime.GOARCH, err)
			}
			if _, err := RendererProgram(1); !errors.Is(err, ErrUnsupportedArch) {
				t.Fatalf("RendererProgram on %s: %v", runtime.GOARCH, err)
			}
			if _, err := RestrictFiles(1); !errors.Is(err, ErrUnsupportedArch) {
				t.Fatalf("RestrictFiles on %s: %v", runtime.GOARCH, err)
			}
		}
	})
	t.Run("EncodingAndDigest", func(t *testing.T) {
		program := []unix.SockFilter{
			{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 4},
			{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.AUDIT_ARCH_X86_64, Jt: 1, Jf: 2},
			{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
		}
		var want bytes.Buffer
		if err := binary.Write(&want, binary.LittleEndian, program); err != nil {
			t.Fatal(err)
		}
		got, err := Encode(program)
		if err != nil || !bytes.Equal(got, want.Bytes()) || len(got) != 8*len(program) {
			t.Fatalf("encoding differs from the kernel layout: %v %x", err, got)
		}
		d1, err := Digest(program)
		if err != nil {
			t.Fatal(err)
		}
		program[2].K = unix.SECCOMP_RET_KILL_PROCESS
		d2, err := Digest(program)
		if err != nil || d1 == d2 {
			t.Fatalf("one changed instruction left the digest unchanged: %v", err)
		}
	})
	t.Run("EmptyProgramRefused", func(t *testing.T) {
		if runtime.GOARCH != "amd64" {
			t.Skip("other architectures are refused first")
		}
		if err := Install(nil); err == nil {
			t.Fatal("an empty program was accepted")
		}
	})
}
