package seccompfilter

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"testing"

	"golang.org/x/sys/unix"
)

// A new digest is a new filter: review the change, then record it here.
const goldenDigest = "1bf3e1438dff5570b49c93d79e259b6fba635a422f76583967bc2b99268d5172"

func TestBytesAreStable(t *testing.T) {
	b, err := Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 8*len(Program()) {
		t.Fatalf("%d bytes for %d instructions", len(b), len(Program()))
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != goldenDigest {
		t.Fatalf("digest %s, want %s", got, goldenDigest)
	}
	Program()[0].K = 0
	if again, err := Bytes(); err != nil || string(again) != string(b) {
		t.Fatalf("a caller changed the program: %v", err)
	}
}

// call is struct seccomp_data without the instruction pointer.
type call struct {
	arch, nr uint32
	args     [6]uint64
}

// interpret runs the encoded program on c as the kernel does and marks each
// instruction it reaches. The numbers are those of linux/bpf_common.h.
func interpret(t *testing.T, prog []byte, c call, reached []bool) uint32 {
	t.Helper()
	var data [64]byte
	binary.LittleEndian.PutUint32(data[0:], c.nr)
	binary.LittleEndian.PutUint32(data[4:], c.arch)
	for i, a := range c.args {
		binary.LittleEndian.PutUint64(data[16+8*i:], a)
	}
	var acc uint32
	for pc := 0; pc < len(prog)/8; pc++ {
		in := prog[8*pc:]
		code, jt, jf, k := binary.LittleEndian.Uint16(in), int(in[2]), int(in[3]), binary.LittleEndian.Uint32(in[4:])
		reached[pc] = true
		jump := func(yes bool) {
			if yes {
				pc += jt
			} else {
				pc += jf
			}
		}
		switch code {
		case 0x20: // load a word
			if k%4 != 0 || k > 60 {
				t.Fatalf("instruction %d loads offset %d", pc, k)
			}
			acc = binary.LittleEndian.Uint32(data[k:])
		case 0x54:
			acc &= k
		case 0x15:
			jump(acc == k)
		case 0x25:
			jump(acc > k)
		case 0x35:
			jump(acc >= k)
		case 0x45:
			jump(acc&k != 0)
		case 0x06:
			return k
		default:
			t.Fatalf("instruction %d has the unknown code %#x", pc, code)
		}
	}
	t.Fatalf("the program ran past its end for %+v", c)
	return 0
}

const (
	archAMD64 = 0xc000003e
	archI386  = 0x40000003
	archARM64 = 0xc00000b7

	retAllow = 0x7fff0000
	retKill  = 0x80000000
	retErrno = 0x00050000

	noFamily = retErrno | uint32(unix.EAFNOSUPPORT)
	noCall   = retErrno | uint32(unix.ENOSYS)
	noPerm   = retErrno | uint32(unix.EPERM)

	high = 0xdeadbeef00000000 // the half of an argument the kernel drops
)

func TestDecisions(t *testing.T) {
	prog, err := Bytes()
	if err != nil {
		t.Fatal(err)
	}
	reached := make([]bool, len(prog)/8)
	check := func(name string, c call, want uint32) {
		t.Helper()
		if got := interpret(t, prog, c, reached); got != want {
			t.Errorf("%s: %+v gives %#x, want %#x", name, c, got, want)
		}
	}
	native := func(nr uint32, args ...uint64) call {
		c := call{arch: archAMD64, nr: nr}
		copy(c.args[:], args)
		return c
	}

	for nr := uint32(0); nr < 1024; nr++ {
		want := uint32(retAllow)
		switch {
		case nr == 41 || nr == 53: // socket and socketpair, here of family 0
			want = noFamily
		case nr >= 248 && nr <= 250, nr >= 425 && nr <= 427, nr >= 512 && nr <= 547:
			want = noCall
		}
		check("native call", native(nr), want)
		check("x32 call", native(0x40000000|nr), noCall)
		check("32-bit call", call{arch: archI386, nr: nr}, retKill)
		check("call of another architecture", call{arch: archARM64, nr: nr}, retKill)
	}
	check("call -1", native(0xffffffff), noCall)
	// socketcall, and the ioctl and socket calls of the 32-bit table.
	check("socketcall", call{arch: archI386, nr: 102, args: [6]uint64{1}}, retKill)
	check("32-bit ioctl", call{arch: archI386, nr: 54, args: [6]uint64{0, 0x5412}}, retKill)
	check("32-bit socket", call{arch: archI386, nr: 359, args: [6]uint64{40, 1}}, retKill)
	check("x32 ioctl", native(0x40000000|514, 0, 0x5412), noCall)
	check("x32 ioctl without the bit", native(514, 0, 0x5412), noCall)

	const cloexecNonblock = 0x80800
	for _, nr := range []uint32{41, 53} {
		for family := uint64(0); family < 256; family++ {
			for _, top := range []uint64{0, high} {
				for typ := uint64(0); typ < 16; typ++ {
					for _, proto := range []uint64{0, 1, 15, 16} {
						want := noFamily
						switch family {
						case 1, 10:
							want = retAllow
						case 2:
							if typ != 10 {
								want = retAllow
							}
						case 16:
							if proto == 0 {
								want = retAllow
							}
						}
						check("socket", native(nr, top|family, top|typ, top|proto), want)
						check("socket with flags", native(nr, top|family, top|typ|cloexecNonblock, top|proto), want)
					}
				}
			}
		}
		check("family with a bit above the byte", native(nr, 0x101, 1), noFamily)
		check("negative family", native(nr, 0xffffffffffffffff, 1), noFamily)
	}

	for _, top := range []uint64{0, 1 << 32, high} {
		check("TIOCSTI", native(16, 0, top|0x5412), noPerm)
		check("TIOCLINUX", native(16, 0, top|0x541c), noPerm)
		for _, request := range []uint64{0x5401, 0x5411, 0x5413, 0x541b, 0x541d, 0x5421, 0x15412} {
			check("another ioctl", native(16, 0, top|request), retAllow)
		}
	}
	check("TIOCSTI as the descriptor", native(16, 0x5412, 0x5401, 0x5412), retAllow)

	const newUser = 0x10000000
	for name, c := range map[string]call{
		"clone":       native(56, newUser|17),
		"clone3":      native(435, 1, 88),
		"unshare":     native(272, newUser),
		"setns":       native(308, 3, newUser),
		"mount":       native(165),
		"umount2":     native(166),
		"pivot_root":  native(155),
		"prctl":       native(157, 22, 2),
		"seccomp":     native(317, 1),
		"open_tree":   native(428),
		"move_mount":  native(429),
		"sethostname": native(170),
	} {
		check(name, c, retAllow)
	}

	for i, ok := range reached {
		if !ok {
			t.Errorf("no case reaches instruction %d", i)
		}
	}
}
