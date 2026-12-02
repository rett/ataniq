package wire_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
)

func TestEnrolledPeer(t *testing.T) {
	good := wire.EnrolledPeer{Version: 1, UID: 991, GID: 991, Cgroup: "/system.slice/ataniqd.service"}
	const goodText = `{"version":1,"uid":991,"gid":991,"cgroup":"/system.slice/ataniqd.service"}`

	t.Run("PeerFileGolden", func(t *testing.T) {
		golden, err := os.ReadFile(filepath.Join("testdata", "peer", "peer-v1"))
		if err != nil {
			t.Fatal(err)
		}
		if string(golden) != goodText+"\n" {
			t.Fatalf("the golden file is %q", golden)
		}
		got, err := wire.DecodeEnrolledPeer(golden)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if got != good {
			t.Fatalf("decoded %+v, want %+v", got, good)
		}
		enc, err := wire.EncodeEnrolledPeer(good)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		if !bytes.Equal(enc, golden) {
			t.Fatalf("encoded %q, want %q", enc, golden)
		}
	})

	t.Run("PeerFileStrict", func(t *testing.T) {
		with := func(f func(*wire.EnrolledPeer)) wire.EnrolledPeer {
			p := good
			f(&p)
			return p
		}
		elem := func(n int) string { return strings.Repeat("a", n-len(".service")) + ".service" }
		cases := []struct {
			name  string
			bytes string
			value *wire.EnrolledPeer // set when the case is a value as well
		}{
			{name: "no final newline", bytes: goodText},
			{name: "two newlines", bytes: goodText + "\n\n"},
			{name: "crlf", bytes: goodText + "\r\n"},
			{name: "leading space", bytes: " " + goodText + "\n"},
			{name: "leading newline", bytes: "\n" + goodText + "\n"},
			{name: "space after a colon", bytes: `{"version": 1,"uid":991,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "space before the newline", bytes: goodText + " \n"},
			{name: "keys in another order", bytes: `{"uid":991,"version":1,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "unknown key", bytes: `{"version":1,"uid":991,"gid":991,"cgroup":"/system.slice/ataniqd.service","x":1}` + "\n"},
			{name: "repeated key", bytes: `{"version":1,"uid":991,"uid":991,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "missing version", bytes: `{"uid":991,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "missing uid", bytes: `{"version":1,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "missing gid", bytes: `{"version":1,"uid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "missing cgroup", bytes: `{"version":1,"uid":991,"gid":991}` + "\n"},
			{name: "null", bytes: "null\n"},
			{name: "null member", bytes: `{"version":1,"uid":null,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "empty", bytes: ""},
			{name: "only a newline", bytes: "\n"},
			{name: "version 0", bytes: `{"version":0,"uid":991,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n", value: ptr(with(func(p *wire.EnrolledPeer) { p.Version = 0 }))},
			{name: "version 2", bytes: `{"version":2,"uid":991,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n", value: ptr(with(func(p *wire.EnrolledPeer) { p.Version = 2 }))},
			{name: "uid 0", bytes: `{"version":1,"uid":0,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n", value: ptr(with(func(p *wire.EnrolledPeer) { p.UID = 0 }))},
			{name: "gid 0", bytes: `{"version":1,"uid":991,"gid":0,"cgroup":"/system.slice/ataniqd.service"}` + "\n", value: ptr(with(func(p *wire.EnrolledPeer) { p.GID = 0 }))},
			{name: "uid as a string", bytes: `{"version":1,"uid":"991","gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "negative uid", bytes: `{"version":1,"uid":-991,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "uid 991.0", bytes: `{"version":1,"uid":991.0,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "uid 9.91e2", bytes: `{"version":1,"uid":9.91e2,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "uid over 2^32-1", bytes: `{"version":1,"uid":4294967296,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "gid over 2^32-1", bytes: `{"version":1,"uid":991,"gid":4294967296,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "version as a string", bytes: `{"version":"1","uid":991,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "uid with a leading zero", bytes: `{"version":1,"uid":0991,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "escaped key", bytes: `{"versio\u006e":1,"uid":991,"gid":991,"cgroup":"/system.slice/ataniqd.service"}` + "\n"},
			{name: "escaped slash", bytes: `{"version":1,"uid":991,"gid":991,"cgroup":"\/system.slice/ataniqd.service"}` + "\n"},
			{name: "cgroup relative", bytes: cg("system.slice/ataniqd.service"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "system.slice/ataniqd.service" }))},
			{name: "cgroup empty", bytes: cg(""), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "" }))},
			{name: "cgroup root", bytes: cg("/"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/" }))},
			{name: "cgroup double slash", bytes: cg("//system.slice/ataniqd.service"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "//system.slice/ataniqd.service" }))},
			{name: "cgroup inner double slash", bytes: cg("/system.slice//ataniqd.service"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system.slice//ataniqd.service" }))},
			{name: "cgroup dot", bytes: cg("/system.slice/./ataniqd.service"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system.slice/./ataniqd.service" }))},
			{name: "cgroup dot dot", bytes: cg("/system.slice/../ataniqd.service"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system.slice/../ataniqd.service" }))},
			{name: "cgroup trailing slash", bytes: cg("/system.slice/ataniqd.service/"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system.slice/ataniqd.service/" }))},
			{name: "cgroup NUL", bytes: cg(`/system.slice/ata\u0000niqd.service`), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system.slice/ata\x00niqd.service" }))},
			{name: "cgroup newline", bytes: cg(`/system.slice/ata\nniqd.service`), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system.slice/ata\nniqd.service" }))},
			{name: "cgroup space", bytes: cg("/system.slice/ata niqd.service"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system.slice/ata niqd.service" }))},
			{name: "cgroup element of 256 bytes", bytes: cg("/system.slice/" + elem(256)), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system.slice/" + elem(256) }))},
			{name: "cgroup over 1024 bytes", bytes: cg(strings.Repeat("/"+strings.Repeat("a", 247)+".slice", 4) + "/ataniqd.service"), value: ptr(with(func(p *wire.EnrolledPeer) {
				p.Cgroup = strings.Repeat("/"+strings.Repeat("a", 247)+".slice", 4) + "/ataniqd.service"
			}))},
			{name: "cgroup last element not a service", bytes: cg("/system.slice/ataniqd.scope"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system.slice/ataniqd.scope" }))},
			{name: "cgroup only a slice", bytes: cg("/system.slice"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system.slice" }))},
			{name: "cgroup parent not a slice", bytes: cg("/system/ataniqd.service"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system/ataniqd.service" }))},
			{name: "cgroup parent a service", bytes: cg("/a.service/ataniqd.service"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/a.service/ataniqd.service" }))},
			{name: "cgroup deleted", bytes: cg("/system.slice/ataniqd.service (deleted)"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system.slice/ataniqd.service (deleted)" }))},
			{name: "cgroup invalid UTF-8", bytes: "{\"version\":1,\"uid\":991,\"gid\":991,\"cgroup\":\"/system.slice/ata\xffniqd.service\"}\n"},
			{name: "cgroup lone surrogate", bytes: cg(`/system.slice/ata\ud800niqd.service`)},
			{name: "cgroup non-ASCII", bytes: cg("/system.slice/ataniç.service"), value: ptr(with(func(p *wire.EnrolledPeer) { p.Cgroup = "/system.slice/ataniç.service" }))},
			{name: "over the cap by one byte", bytes: goodText[:len(goodText)-1] + strings.Repeat(" ", wire.MaxPeerFile-len(goodText)) + "}\n"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				if _, err := wire.DecodeEnrolledPeer([]byte(c.bytes)); !errors.Is(err, wire.ErrInvalid) {
					t.Fatalf("decode: %v, want ErrInvalid", err)
				}
				if c.value != nil {
					if _, err := wire.EncodeEnrolledPeer(*c.value); !errors.Is(err, wire.ErrInvalid) {
						t.Fatalf("encode: %v, want ErrInvalid", err)
					}
				}
			})
		}

		t.Run("a file of MaxPeerFile+1 bytes", func(t *testing.T) {
			b := bytes.Repeat([]byte{'a'}, wire.MaxPeerFile)
			b = append(b, '\n')
			if len(b) != wire.MaxPeerFile+1 {
				t.Fatal("setup")
			}
			if _, err := wire.DecodeEnrolledPeer(b); !errors.Is(err, wire.ErrInvalid) {
				t.Fatalf("decode: %v, want ErrInvalid", err)
			}
		})

		// What is allowed stays allowed, so the table above is not refusing
		// everything: a backslash escape of systemd, a nested slice, an
		// at-sign and a colon.
		for _, cgroup := range []string{
			"/system.slice/ataniqd.service",
			"/system.slice/system-ataniq\\x2dd.slice/ataniqd.service",
			"/a.slice/b.slice/c.slice/ataniqd@x:y_z-1.service",
			"/" + strings.Repeat("a", 247) + ".slice/" + strings.Repeat("b", 247) + ".service",
		} {
			p := wire.EnrolledPeer{Version: 1, UID: 1, GID: 4294967295, Cgroup: cgroup}
			b, err := wire.EncodeEnrolledPeer(p)
			if err != nil {
				t.Errorf("encode %q: %v", cgroup, err)
				continue
			}
			got, err := wire.DecodeEnrolledPeer(b)
			if err != nil || got != p {
				t.Errorf("decode %q: %+v, %v", cgroup, got, err)
			}
		}
	})
}

func ptr[T any](v T) *T { return &v }

// cg is a peer file whose cgroup member holds the JSON string text, as it is.
func cg(text string) string {
	return `{"version":1,"uid":991,"gid":991,"cgroup":"` + text + `"}` + "\n"
}
