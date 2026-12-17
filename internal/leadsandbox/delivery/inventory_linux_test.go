package delivery

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/pack"
)

type inventoryPin struct {
	version, golden, declaration string
	counts                       Evidence
}

func TestInventoryDelivery(t *testing.T) {
	for _, pin := range []inventoryPin{
		{
			version:     "2.1.332",
			golden:      "b8ab1ac952624d365ce652dab697c7b820083082ec66865226477b85a41af91b",
			declaration: "c78cee3a4cb9fa3476b47caa19784edce0203a82b9a9ac971ff47e80b5d8213e",
			counts:      Evidence{Files: 7, Folders: 3, Stores: 1, Bytes: 9198},
		},
		{
			version:     "0.172.0",
			golden:      "b5b672fc33b447b403fd14a35f653a954ac83571a977a1a16326c3997bc33b66",
			declaration: "bea377e58e41ad2f5930be8c0655b75fafc6bf4c2b50975985810c24e85db5f3",
			counts:      Evidence{Files: 5, Folders: 1, Stores: 1, Bytes: 6799},
		},
	} {
		t.Run(pin.version, func(t *testing.T) {
			f, session := pin.materialize(t)
			check := func() {
				t.Helper()
				got, err := verify(f.root, f, f.id, f.binds, f.want)
				if err != nil || got != pin.counts {
					t.Fatalf("want %+v, got %+v, %v", pin.counts, got, err)
				}
			}
			check()

			// Keep the pins and mount metadata fixed. Change only the
			// temporary filesystem, restoring each object before the next.
			refuse := func(change string) {
				t.Helper()
				got, err := verify(f.root, f, f.id, f.binds, f.want)
				if err != ErrDelivery || got != (Evidence{}) {
					t.Fatalf("%s: want only ErrDelivery, got %+v, %v", change, got, err)
				}
			}
			for _, row := range f.want.Rows {
				dest := f.dir + row.Dest
				f.must(os.Rename(dest, f.dir+"/away"))
				refuse("missing " + row.Dest)
				f.must(os.Rename(f.dir+"/away", dest))
				if row.Kind == "folder" {
					f.write(row.Dest+"/extra", "extra")
					refuse("extra entry under " + row.Dest)
					f.must(os.Remove(dest + "/extra"))
					continue
				}
				body, err := os.ReadFile(dest)
				f.must(err)
				body[0] ^= 1
				f.must(os.WriteFile(dest, body, 0600))
				refuse("changed " + row.Dest)
				body[0] ^= 1
				f.must(os.WriteFile(dest, body, 0600))
			}
			f.must(os.Chmod(f.dir+helper, 0600))
			refuse("non-executable helper")
			f.must(os.Chmod(f.dir+helper, 0700))
			f.must(os.Rename(f.dir+session, f.dir+"/away"))
			refuse("missing store")
			f.write(session, "not a folder")
			refuse("regular file as store")
			f.must(os.Remove(f.dir + session))
			f.must(os.Rename(f.dir+"/away", f.dir+session))
			check()
		})
	}
}

// Read both the rendered bytes and the declaration as data. The latter
// supplies bind roots (including empty config folders) and the mutable store.
// Pin all three declaration files together just as the holder does.
func (pin inventoryPin) materialize(t *testing.T) (*fixture, string) {
	t.Helper()
	packs, err := os.OpenRoot("../../../packs")
	if err != nil {
		t.Fatal(err)
	}
	defer packs.Close()
	matches, err := fs.Glob(packs.FS(), "*/sandbox/testdata/"+pin.version+"/files.golden")
	if err != nil || len(matches) != 1 {
		t.Fatalf("want one inventory, got %v, %v", matches, err)
	}
	read := func(name string) []byte {
		t.Helper()
		info, err := packs.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() > pack.MaxDeclarationBytes {
			t.Fatalf("expected a small regular fixture at %s, %v", name, err)
		}
		data, err := packs.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	raw := string(read(matches[0]))
	if sum(raw) != pin.golden {
		t.Fatal("unreviewed inventory")
	}
	name, _, _ := strings.Cut(matches[0], "/")
	files := make(map[string][]byte)
	for _, file := range []string{pack.ManifestPath, pack.HooksPath, pack.SandboxPath} {
		files[file] = read(name + "/" + file)
	}
	if digest, err := pack.DeclarationDigest(files); err != nil || digest != pin.declaration {
		t.Fatalf("unreviewed declaration %s, %v", digest, err)
	}

	f := &fixture{t: t, dir: t.TempDir(), descriptors: make(map[string]mount)}
	var manifest pack.Manifest
	f.must(json.Unmarshal(files[pack.ManifestPath], &manifest))
	var sandbox struct{ Builds map[string]pack.Sandbox }
	f.must(json.Unmarshal(files[pack.SandboxPath], &sandbox))
	f.binds.Declared = sandbox.Builds[pin.version].Binds
	var session string
	for _, b := range f.binds.Declared {
		if b.Role == pack.SessionStore {
			session = b.Inside
		}
	}
	if string(manifest.Name) != name || !validPath(session) || session == "/" {
		t.Fatal("missing pack or store for exact build")
	}
	// The project matches the trust key in both goldens. Launch labels
	// are synthetic. There is no approved profile or encoded launch spec.
	f.id = lp.DeliveryIdentity{
		Pack: manifest.Name, Version: pin.version, Transport: pack.Terminal,
		Builtin: name + "@fixture+offline", DeclarationDigest: pin.declaration,
		ProfileDigest: sum("profile"), SpecDigest: sum("spec"),
		Epoch: 1, RegistryID: "sample/lead", IntentID: "launch-1",
		Config: path.Dir(session), Tree: "/work/sample",
	}
	f.binds.Layout = pack.BindLayout{Config: f.id.Config, Tree: f.id.Tree, CoreRows: []string{helperDir}}
	f.want.Identity = f.id
	f.root, err = unix.Open(f.dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	f.must(err)
	t.Cleanup(func() { unix.Close(f.root) })
	f.addMount("/", 0, true)
	f.addMount(f.id.Config, 1, false)
	f.addMount(f.id.Tree, 1, false)
	f.addInventory(raw)
	f.write(session+"/private", "opaque")
	return f, session
}

func (f *fixture) addInventory(raw string) {
	f.t.Helper()
	docs, table, ok := strings.Cut(raw, "=== helper table ===\n")
	if !ok || !strings.HasSuffix(table, "\n") {
		f.t.Fatal("missing helper table")
	}
	docs, tree, ok := strings.Cut(docs, "=== empty tree overlays ===\n")
	if !ok {
		f.t.Fatal("missing overlay inventory")
	}
	file := func(dest, role, body string, bind pack.BindRole) {
		if !validPath(dest) || body == "" {
			f.t.Fatal("invalid fixture document")
		}
		f.write(dest, body)
		f.want.Rows = append(f.want.Rows, lp.Measurement{
			Dest: dest, Kind: "file", ReadOnly: true, Role: role, BindRole: bind, SHA256: sum(body),
		})
	}
	for _, doc := range strings.Split(strings.TrimPrefix(docs, "=== "), "=== ") {
		header, body, ok := strings.Cut(doc, " ===\n")
		role, dest, found := strings.Cut(header, " ")
		if !ok || !found {
			f.t.Fatal("invalid fixture header")
		}
		bind := pack.ConfigOverlay
		switch role {
		case "provider-policy", "managed-hooks":
			bind = pack.ProviderPolicy
		case "trust-entry":
			bind = ""
			f.addMount(dest, 2, true)
		}
		file(dest, role, body, bind)
	}
	// Only the helper table has an extra LF from the golden formatter.
	file(helperDir+"/table.json", "helper-table", strings.TrimSuffix(table, "\n"), "")
	// Use the pack tests' independent pin for the inert executable.
	f.write(helper, "synthetic hook helper\n")
	f.want.Rows = append(f.want.Rows, lp.Measurement{
		Dest: helper, Kind: "file", ReadOnly: true, Role: "helper-binary",
		SHA256: "b6a57e19988c06dec1f6482c6eb6c1014ce66a99b456e0f3fcb0bbc510fd35ff",
	})
	f.must(os.Chmod(f.dir+helper, 0700))
	f.addMount(helperDir+"/table.json", 1, true)
	f.addMount(helper, 1, true)

	for _, b := range f.binds.Declared {
		dest, parent := b.Inside, 2 // config
		switch b.Role {
		case pack.ProviderPolicy:
			parent = 1 // root
		case pack.TreeOverlay:
			parent = 3 // tree
			dest = f.id.Tree + "/" + b.Inside
			tree, ok = strings.CutPrefix(tree, b.Kind+" "+b.Inside+"\n")
			if !ok {
				f.t.Fatal("missing declared tree overlay")
			}
		}
		if !validPath(dest) {
			f.t.Fatal("invalid bind destination")
		}
		f.addMount(dest, parent, b.Role != pack.SessionStore)
		if b.Kind == "folder" && b.Role != pack.SessionStore {
			f.must(os.MkdirAll(f.dir+dest, 0700))
			f.want.Rows = append(f.want.Rows, lp.Measurement{
				Dest: dest, Kind: b.Kind, ReadOnly: true, BindRole: b.Role, SHA256: lp.FolderDigest(dest, f.want.Rows),
			})
		}
	}
	if tree != "" {
		f.t.Fatal("unexpected tree overlay")
	}
}
