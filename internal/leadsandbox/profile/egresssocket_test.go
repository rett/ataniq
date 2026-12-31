package profile

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/sandboxnet"
)

// sampleEgress is an invented folder of an egress socket, outside the
// fixture's state root and apart from every other source of the fixture.
const sampleEgress = "/run/user/1000/ataniq/egress/sample"

// goldenSocket is the digest of the fixture under the policy with the socket.
const goldenSocket = "9db397bbfc2ec3fd4cfaa7bb937ec3889494a4431f9c2ee2791808b1e77fb2d2"

// socketFixture is the inputs under the policy without a network device.
func socketFixture(in Inputs) Inputs {
	in.Network = sandboxnet.PolicyProviderSocket
	in.EgressSocketDir = sampleEgress
	return in
}

// devicePolicies are the policies with a network device.
var devicePolicies = []sandboxnet.PolicyName{"", sandboxnet.PolicyOpen, sandboxnet.PolicyDropLocal, sandboxnet.PolicyProviderOnly1, sandboxnet.PolicyProviderOnly}

// Only --share-net goes, and only under this policy, in every identity mode.
func TestSocketFlags(t *testing.T) {
	owner := func(in Inputs) Inputs {
		in.Identity, in.OwnerUID, in.OwnerGID, in.OwnerUser = IdentityOwner, 1234, 5678, "owner"
		return in
	}
	for _, mode := range []func(Inputs) Inputs{func(in Inputs) Inputs { return in }, userMode, owner} {
		in := mode(fixture(firstRuntime))
		var before []string
		for _, name := range devicePolicies {
			in.Network = name
			got, err := in.Flags()
			if err != nil || !slices.Contains(got, "--share-net") {
				t.Fatalf("%s: %q: flags %q, %v", in.Identity, name, got, err)
			}
			before = got
		}
		in = socketFixture(in)
		got, err := in.Flags()
		want := slices.DeleteFunc(before, func(f string) bool { return f == "--share-net" })
		if err != nil || !slices.Equal(got, want) || !slices.Contains(got, "--unshare-all") {
			t.Errorf("%s: flags %q, %v, want %q", in.Identity, got, err, want)
		}
		if slices.Contains(in.definition().Flags, "--share-net") {
			t.Errorf("%s: the digest names --share-net", in.Identity)
		}
	}
}

// The policy adds one row to the table of either kind of workspace: a read-only
// bind of the folder at the policy's place.
func TestSocketRow(t *testing.T) {
	p, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		t.Fatal(err)
	}
	want := Bind{Kind: KindRoBind, Inside: p.ProxySocketDir(), Source: sampleEgress, SourceRole: RoleEgressSocket, IsDir: true}
	for _, rt := range Runtimes() {
		for _, in := range []Inputs{fixture(rt), userMode(fixture(rt)), plainFixture(rt), plainGitFixture(rt)} {
			with := mustBinds(t, socketFixture(in))
			i := slices.Index(with, want)
			if i < 0 {
				t.Fatalf("%s: no row %+v in %v", rt, want, rows(with))
			}
			if rest := slices.Delete(slices.Clone(with), i, i+1); !slices.Equal(rest, mustBinds(t, in)) {
				t.Errorf("%s: the policy changes more than one row", rt)
			}
		}
	}
}

// HTTPS_PROXY names the port where the forwarder inside listens.
func TestSocketProxyVariables(t *testing.T) {
	env := envMap(t, socketFixture(fixture(firstRuntime)))
	want := fmt.Sprintf("http://127.0.0.1:%d", sandboxnet.EgressNSPort)
	for _, n := range []string{"HTTPS_PROXY", "https_proxy"} {
		if env[n] != want {
			t.Errorf("%s = %q, want %q", n, env[n], want)
		}
	}
}

func TestSocketDigest(t *testing.T) {
	in := socketFixture(fixture(firstRuntime))
	if got := mustDigest(t, in); got != goldenSocket {
		t.Errorf("digest = %s, want %s", got, goldenSocket)
	}
	other := in
	other.EgressSocketDir = "/run/user/7/ataniq/egress/other"
	if mustDigest(t, other) != goldenSocket {
		t.Error("the folder's host path is in the digest")
	}
	seen := map[string]string{goldenSocket: "the base"}
	for name, mutate := range map[string]func(*definition){
		"a network device":     func(d *definition) { d.NoDevice = false },
		"another folder":       func(d *definition) { d.SocketDir = "/ataniq/other" },
		"another socket name":  func(d *definition) { d.SocketName = "other.sock" },
		"no socket, no device": func(d *definition) { d.SocketDir, d.SocketName = "", "" },
		"none of the three":    func(d *definition) { d.NoDevice, d.SocketDir, d.SocketName = false, "", "" },
		"a moved boundary":     func(d *definition) { d.SocketDir, d.SocketName = d.SocketDir+"/", d.SocketName[1:] },
		"--share-net":          func(d *definition) { d.Flags = append(d.Flags, "--share-net") },
		"another proxy port": func(d *definition) {
			i := slices.IndexFunc(d.EnvValues, func(e EnvVar) bool { return e.Name == "HTTPS_PROXY" })
			d.EnvValues[i].Value = "http://127.0.0.1:1"
		},
		"a writable socket folder": func(d *definition) {
			i := slices.IndexFunc(d.Binds, func(b Bind) bool { return b.SourceRole == RoleEgressSocket })
			d.Binds[i].Kind = KindRwBind
		},
	} {
		d := in.definition()
		mutate(&d)
		if prev, dup := seen[d.digest()]; dup {
			t.Errorf("%s gives the digest of %s", name, prev)
		}
		seen[d.digest()] = name
	}
}

func TestSocketFolderRefusals(t *testing.T) {
	const field = "egress socket folder"
	for _, tt := range []struct{ name, dir, field, reason string }{
		{"none", "", field, "empty"},
		{"relative", "run/egress", field, "absolute"},
		{"not clean", sampleEgress + "/", field, "clean"},
		{"the root", "/", field, "file system root"},
		{"the state root", "/srv/state", field, "outside the state root"},
		{"in the state root", "/srv/state/egress", field, "outside the state root"},
		{"above the state root", "/srv", field, "outside the state root"},
		{"the runtime folder", "/run/user/1000/ataniq", field, "above the Ataniq runtime folder"},
		{"above the runtime folder", "/run/user/1000", field, "above the Ataniq runtime folder"},
		{"the settings folder", sampleHome + "/.config/ataniq", field, "above the Ataniq settings folder"},
		{"the home", sampleHome, field, "above the home folder"},
		{"in the workspace", sampleFolder + "/egress", "bind /work/ataniq", field},
		{"a never-mounted path", sampleHome + "/.ssh", "bind " + sandboxnet.EgressSocketDirInside, "never"},
		{"another row's source", "/srv/owned/qargi", "bind " + QargiInside, field},
	} {
		in := socketFixture(plainFixture(firstRuntime))
		in.EgressSocketDir = tt.dir
		if r := refusalOf(t, in.Validate()); r.Field != tt.field || !strings.Contains(r.Reason, tt.reason) {
			t.Errorf("%s: refused at %q with %q, want %q with %q", tt.name, r.Field, r.Reason, tt.field, tt.reason)
		}
	}
	in := socketFixture(fixture(firstRuntime))
	in.RenderGateDir = sampleGate
	if r := refusalOf(t, in.Validate()); r.Field != "render gate folder" {
		t.Errorf("a render gate: refused at %q", r.Field)
	}
	_, err := Inputs{Network: "provider-socket/2"}.NetworkPolicy()
	if r := refusalOf(t, err); !strings.Contains(r.Reason, `"provider-socket/1"`) {
		t.Errorf("the refusal of an unknown policy does not name the policy: %q", r.Reason)
	}
}

// Every other policy refuses the folder, has no such row, and leaves the place
// as free as it was.
func TestSocketFolderOfAnotherPolicy(t *testing.T) {
	for _, name := range devicePolicies {
		in := withPolicy(firstRuntime, name)
		for _, b := range mustBinds(t, in) {
			if b.SourceRole == RoleEgressSocket || b.Inside == sandboxnet.EgressSocketDirInside {
				t.Errorf("%q: the row %+v", name, b)
			}
		}
		in.QargiRecordsInside = sandboxnet.EgressSocketDirInside
		if err := in.Validate(); err != nil {
			t.Errorf("%q: the place is refused to the records: %v", name, err)
		}
		in = withPolicy(firstRuntime, name)
		in.EgressSocketDir = sampleEgress
		if r := refusalOf(t, in.Validate()); r.Field != "egress socket folder" || !strings.Contains(r.Reason, "no egress proxy behind a socket") {
			t.Errorf("%q: refused at %q with %q", name, r.Field, r.Reason)
		}
	}
	in := socketFixture(fixture(firstRuntime))
	in.QargiRecordsInside = sandboxnet.EgressSocketDirInside
	if in.Validate() == nil {
		t.Error("the records may take the place of the socket")
	}
}

func TestValidateTableRefusesAChangedSocketRow(t *testing.T) {
	good := mustBinds(t, socketFixture(fixture(firstRuntime)))
	at := slices.IndexFunc(good, func(b Bind) bool { return b.SourceRole == RoleEgressSocket })
	change := func(edit func(*Bind)) []Bind {
		c := slices.Clone(good)
		edit(&c[at])
		return c
	}
	insert := func(b Bind) []Bind { return slices.Insert(slices.Clone(good), at+1, b) }
	for _, tt := range []struct {
		name   string
		table  []Bind
		reason string
	}{
		{"writable", change(func(b *Bind) { b.Kind = KindRwBind }), "read-only bind"},
		{"another place", change(func(b *Bind) { b.Inside = "/ataniq/egress2" }), "must bind at"},
		{"a file", change(func(b *Bind) { b.IsDir = false }), "not a file"},
		{"a second row", insert(Bind{Kind: KindRoBind, Inside: "/ataniq/egress2", Source: "/run/second", SourceRole: RoleEgressSocket, IsDir: true}), "second egress socket row"},
		{"another row from its folder", insert(Bind{Kind: KindRoBind, Inside: "/ataniq/x", Source: sampleEgress, SourceRole: RoleExtra, IsDir: true}), "the egress proxy's socket alone"},
	} {
		if r := refusalOf(t, ValidateTable(tt.table)); !strings.Contains(r.Reason, tt.reason) {
			t.Errorf("%s: %q does not say %q", tt.name, r.Reason, tt.reason)
		}
	}
}
