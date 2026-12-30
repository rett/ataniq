package delivery

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/pack"
)

const (
	policy = "/etc/sample/settings"
	agents = "/config/agents"
	doc    = agents + "/team/review"
	helper = "/ataniq/hook/ataniq-hook"
	store  = "/config/sessions"
)

func sum(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

type fixture struct {
	t           *testing.T
	dir         string
	root        int
	id          lp.DeliveryIdentity
	binds       lp.DeliveryBinds
	want        lp.DeliveryEvidence
	tableRows   []assert.Mount
	descriptors map[string]mount
	onLookup    func(string)
}

func (f *fixture) table() ([]assert.Mount, error) {
	return slices.Clone(f.tableRows), nil
}

func (f *fixture) mount(fd int, p string) (mount, error) {
	if f.onLookup != nil {
		f.onLookup(p)
	}
	for {
		if m, ok := f.descriptors[p]; ok {
			return m, nil
		}
		if p == "/" {
			return mount{}, ErrDelivery
		}
		p = path.Dir(p)
	}
}

func (f *fixture) addMount(p string, parent int, ro bool) {
	opts := "rw"
	if ro {
		opts = "ro"
	}
	id := len(f.tableRows) + 1
	f.tableRows = append(f.tableRows, assert.Mount{ID: id, ParentID: parent, Point: p, Options: opts, SuperOptions: "rw"})
	f.descriptors[p] = mount{id: uint64(id), readOnly: ro}
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) write(p, data string) {
	f.must(os.MkdirAll(path.Dir(f.dir+p), 0700))
	f.must(os.WriteFile(f.dir+p, []byte(data), 0600))
}

func sample(t *testing.T) *fixture {
	f := &fixture{t: t, dir: t.TempDir(), descriptors: make(map[string]mount)}
	fd, err := unix.Open(f.dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	f.must(err)
	f.root = fd
	t.Cleanup(func() { unix.Close(fd) })
	f.id = lp.DeliveryIdentity{
		Pack: "sample", Builtin: "sample@2.0+build+r1", Version: "1.0", Transport: pack.Terminal,
		DeclarationDigest: sum("declaration"), ProfileDigest: sum("profile"), SpecDigest: sum("spec"),
		Epoch: 7, RegistryID: "sample/lead", IntentID: "launch-1", Config: "/config", Tree: "/tree",
	}
	f.binds = lp.DeliveryBinds{
		Layout: pack.BindLayout{Config: "/config", Tree: "/tree", CoreRows: []string{"/config/skills", "/etc/hosts", helperDir}},
		Declared: []pack.Bind{
			{Role: pack.ProviderPolicy, Kind: "file", Inside: policy},
			{Role: pack.ConfigOverlay, Kind: "folder", Inside: agents},
			{Role: pack.TreeOverlay, Kind: "folder", Inside: "local"},
			{Role: pack.TreeOverlay, Kind: "file", Inside: "hidden", Optional: true},
			{Role: pack.SessionStore, Kind: "folder", Inside: store},
			{Role: pack.SessionStore, Kind: "folder", Inside: "/config/archive", Optional: true},
		},
		Optional: map[string]bool{"/config/archive": false, "/tree/hidden": true},
	}
	f.want.Identity = f.id
	file := func(dest string, bind pack.BindRole, role, body string) {
		f.write(dest, body)
		f.want.Rows = append(f.want.Rows, lp.Measurement{Dest: dest, Kind: "file", ReadOnly: true, BindRole: bind, Role: role, SHA256: sum(body)})
	}
	file(policy, pack.ProviderPolicy, "settings", "policy")
	file(doc, pack.ConfigOverlay, "review", "nested")
	file(agents+"/a", pack.ConfigOverlay, "agent", "a")
	file("/tree/hidden", pack.TreeOverlay, "", "")
	file(helper, "", "helper-binary", "helper")
	file(helperDir+"/table.json", "", "helper-table", "table")
	file("/config/trust", "", "trust-entry", "trust")
	f.must(os.Chmod(f.dir+helper, 0700))
	f.must(os.MkdirAll(f.dir+"/tree/local", 0700))
	f.want.Rows = append(f.want.Rows,
		lp.Measurement{Dest: agents, Kind: "folder", ReadOnly: true, BindRole: pack.ConfigOverlay, SHA256: sum("a " + sum("a") + "\nteam/review " + sum("nested") + "\n")},
		lp.Measurement{Dest: "/tree/local", Kind: "folder", ReadOnly: true, BindRole: pack.TreeOverlay, SHA256: sum("")},
	)

	// The writable session tree is opaque. Even a FIFO here is irrelevant.
	f.must(os.Mkdir(f.dir+store, 0700))
	f.must(unix.Mkfifo(f.dir+store+"/private", 0600))
	f.addMount("/", 0, true)
	f.addMount("/config", 1, false)
	f.addMount("/tree", 1, false)
	f.addMount("/config/skills", 2, true)
	f.addMount("/etc/hosts", 1, true)
	f.addMount(policy, 1, true)
	f.addMount(agents, 2, true)
	f.addMount("/tree/local", 3, true)
	f.addMount("/tree/hidden", 3, true)
	f.addMount("/config/trust", 2, true)
	f.addMount(helperDir+"/table.json", 1, true)
	f.addMount(helper, 1, true)
	f.addMount(store, 2, false)
	return f
}

func (f *fixture) check(success bool) {
	f.t.Helper()
	got, err := verify(f.root, f, f.id, f.binds, f.want)
	if success {
		if err != nil || got != (Evidence{Files: 7, Folders: 2, Stores: 1, Bytes: 29}) {
			f.t.Fatalf("got %+v, %v", got, err)
		}
	} else if got != (Evidence{}) || err != ErrDelivery {
		f.t.Fatalf("want only fixed refusal, got %+v, %v", got, err)
	}
}

func TestDelivery(t *testing.T) {
	f := sample(t)
	slices.Reverse(f.want.Rows)
	slices.Reverse(f.tableRows)
	f.check(true)
	f.binds.Optional["/config/archive"] = true
	f.check(false)
	f.must(os.Mkdir(f.dir+"/config/archive", 0700))
	f.check(false) // A writable ordinary folder is not an independent store.
	f.addMount("/config/archive", 2, false)
	got, err := verify(f.root, f, f.id, f.binds, f.want)
	if err != nil || got.Stores != 2 {
		t.Fatal(got, err)
	}
}

func TestStoreAccess(t *testing.T) {
	f := sample(t)
	for _, mode := range []os.FileMode{0500, 0600} {
		f.must(os.Chmod(f.dir+store, mode))
		// A privileged test process may bypass discretionary access
		// controls. Compare against its actual effective permissions.
		err := unix.Faccessat2(f.root, store[1:], unix.W_OK|unix.X_OK, unix.AT_EACCESS)
		f.check(err == nil)
	}
	f.must(os.Chmod(f.dir+store, 0700))
}

func TestReadLimits(t *testing.T) {
	f := sample(t)
	for _, tc := range []struct {
		name       string
		used, size int64
		pass       bool
	}{
		{"last bytes", MaxTotalBytes - 6, 6, true},
		{"aggregate overflow", MaxTotalBytes - 5, 6, false},
		{"short read", 0, 7, false},
		{"growth", 0, 5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in, err := os.Open(f.dir + policy)
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			w := walk{result: Evidence{Bytes: tc.used}}
			hash, err := w.digest(in, tc.size)
			if tc.pass {
				if err != nil || hash != sum("policy") || w.result.Bytes != MaxTotalBytes {
					t.Fatal(hash, err, w.result)
				}
			} else if err != ErrDelivery || hash != "" || w.result.Bytes != tc.used {
				t.Fatal("unexpected digest or count", hash, err, w.result)
			}
		})
	}
}

func TestFilesystem(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*fixture)
	}{
		{"policy bytes", func(f *fixture) { f.write(policy, "POLICY") }},
		{"helper bytes", func(f *fixture) { f.write(helper, "other") }},
		{"table bytes", func(f *fixture) { f.write(helperDir+"/table.json", "other") }},
		{"nested bytes", func(f *fixture) { f.write(doc, "secret contents") }},
		{"tree file", func(f *fixture) { f.write("/tree/hidden", "extra") }},
		{"tree folder", func(f *fixture) { f.write("/tree/local/extra", "extra") }},
		{"extra document", func(f *fixture) { f.write(agents+"/extra", "private") }},
		{"extra empty directory", func(f *fixture) { f.must(os.Mkdir(f.dir+agents+"/extra", 0700)) }},
		{"missing document", func(f *fixture) { f.must(os.Remove(f.dir + agents + "/a")) }},
		{"missing store", func(f *fixture) { f.must(os.Rename(f.dir+store, f.dir+"/other")) }},
		{"store file", func(f *fixture) { f.must(os.Rename(f.dir+store, f.dir+"/other")); f.write(store, "file") }},
		{"unselected store", func(f *fixture) { f.must(os.Mkdir(f.dir+"/config/archive", 0700)) }},
		{"wrong kind", func(f *fixture) { f.must(os.Remove(f.dir + "/tree/local")); f.write("/tree/local", "") }},
		{"helper permission", func(f *fixture) { f.must(os.Chmod(f.dir+helper, 0600)) }},
		{"hardlink", func(f *fixture) { f.must(os.Link(f.dir+doc, f.dir+"/alias")) }},
		{"fifo", func(f *fixture) { f.must(os.Remove(f.dir + doc)); f.must(unix.Mkfifo(f.dir+doc, 0600)) }},
		{"symlink", func(f *fixture) {
			f.must(os.Rename(f.dir+doc, f.dir+"/copy"))
			f.must(os.Symlink(f.dir+"/copy", f.dir+doc))
		}},
		{"ancestor symlink", func(f *fixture) {
			f.must(os.Rename(f.dir+"/etc", f.dir+"/copy"))
			f.must(os.Symlink("copy", f.dir+"/etc"))
		}},
		{"store symlink", func(f *fixture) {
			f.must(os.Rename(f.dir+store, f.dir+"/copy"))
			f.must(os.Symlink("../copy", f.dir+store))
		}},
		{"oversized file", func(f *fixture) { f.must(os.Truncate(f.dir+policy, MaxFileBytes+1)) }},
		{"same contents replacement", func(f *fixture) {
			f.onLookup = func(p string) {
				if p == agents {
					f.onLookup = nil
					f.write("/replacement", "policy")
					f.must(os.Rename(f.dir+"/replacement", f.dir+policy))
				}
			}
		}},
		{"change while open", func(f *fixture) {
			f.onLookup = func(p string) {
				if p == policy {
					f.onLookup = nil
					f.must(os.Chmod(f.dir+policy, 0400))
				}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { f := sample(t); tc.change(f); f.check(false) })
	}
}

func TestMountsAndPins(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*fixture)
	}{
		{"launch", func(f *fixture) { f.id.Epoch++ }},
		{"unselected", func(f *fixture) { f.binds.Optional["/tree/hidden"] = false }},
		{"undeclared", func(f *fixture) { f.binds.Declared = f.binds.Declared[1:] }},
		{"unsafe destination", func(f *fixture) { f.want.Rows[0].Dest = "/etc/../settings" }},
		{"wrong folder hash", func(f *fixture) { f.want.Rows[7].SHA256 = sum("other") }},
		{"missing selected bind", func(f *fixture) { f.want.Rows = f.want.Rows[:8]; f.tableRows = slices.Delete(f.tableRows, 7, 8) }},
		{"missing mount", func(f *fixture) { f.tableRows = slices.Delete(f.tableRows, 5, 6) }},
		{"store not mounted", func(f *fixture) { f.tableRows = f.tableRows[:len(f.tableRows)-1] }},
		{"duplicate mount ID", func(f *fixture) { f.tableRows[5].ID = 1 }},
		{"wrong parent", func(f *fixture) { f.tableRows[6].ParentID = 1 }},
		{"hidden mount", func(f *fixture) { f.addMount(policy, 6, true) }},
		{"ancestor mount", func(f *fixture) { f.addMount("/etc/sample", 1, true) }},
		{"nested file mount", func(f *fixture) { f.addMount(doc, 7, true) }},
		{"nested store mount", func(f *fixture) { f.addMount(store+"/child", 13, false) }},
		{"undeclared store mount", func(f *fixture) { f.addMount("/config/other", 2, false) }},
		{"extra policy", func(f *fixture) { f.addMount("/etc/extra", 1, true) }},
		{"writable mountinfo", func(f *fixture) { f.tableRows[5].Options = "rw" }},
		{"wrong descriptor ID", func(f *fixture) { f.descriptors[doc] = mount{id: 6, readOnly: true} }},
		{"writable child", func(f *fixture) { f.descriptors[doc] = mount{id: 7} }},
		{"writable policy", func(f *fixture) { f.descriptors[policy] = mount{id: 6}; f.tableRows[5].Options = "rw" }},
		{"read only store", func(f *fixture) { f.descriptors[store] = mount{id: 13, readOnly: true}; f.tableRows[12].Options = "ro" }},
		{"noexec", func(f *fixture) { f.descriptors[helper] = mount{id: 12, readOnly: true, noExec: true} }},
		{"noexec option", func(f *fixture) { f.tableRows[11].Options = "ro,noexec" }},
		{"remount", func(f *fixture) { f.onLookup = func(string) { f.tableRows[5].Options = "rw" } }},
		{"role bound", func(f *fixture) { f.want.Rows[0].Role = strings.Repeat("r", MaxRoleBytes+1) }},
		{"entry bound", func(f *fixture) { f.want.Rows = make([]lp.Measurement, MaxEntries+1) }},
		{"depth bound", func(f *fixture) { f.binds.Layout.CoreRows = []string{strings.Repeat("/d", MaxDepth+1)} }},
		{"path bound", func(f *fixture) { f.binds.Layout.CoreRows = []string{"/" + strings.Repeat("p", MaxPathBytes)} }},
	} {
		t.Run(tc.name, func(t *testing.T) { f := sample(t); tc.change(f); f.check(false) })
	}
}

func TestWritableFilesystem(t *testing.T) {
	f := sample(t)
	f.must(os.Chmod(f.dir+policy, 0400))
	fd, err := pin(f.root, policy[1:], false)
	f.must(err)
	defer unix.Close(fd)
	k := kernel{}
	m, err := k.mount(fd, policy)
	if err != nil || m.readOnly || m.id == 0 {
		t.Fatal("need a real writable fixture mount", err)
	}
	rows, err := k.table()
	f.must(err)
	if !slices.ContainsFunc(rows, func(r assert.Mount) bool { return uint64(r.ID) == m.id && !r.ReadOnly() }) {
		t.Fatal("descriptor not found on writable mount")
	}
	// Give the real descriptor a matching mount ID but a false ro claim.
	w := newWalk(f.root, k, f.want.Rows)
	if w.visit(f.root, policy[1:], policy, assert.Mount{ID: int(m.id), Point: policy, Options: "ro"}) != ErrDelivery {
		t.Fatal("mode 0400 on a writable mount passed")
	}
}
