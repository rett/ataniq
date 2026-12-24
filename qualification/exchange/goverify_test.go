package exchange

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/exchange/safefs"
	"ataniq/internal/exchange/sandboxplan"
)

// The template of this repository, ataniq-intake.json, is checked for form
// only, as exchange-intake.json is: these tests load it as the intake command
// does and compare it with the other two templates. None of them starts a
// launcher, runs bubblewrap or runs Go inside a view. Whether the gates pass
// in the view is shown on the dev server.

const goTemplateFile = "ataniq-intake.json"

// The two read-only folders the view adds and where the build writes. The
// toolchain is the one .go-version pins and the module cache holds the
// modules of go.sum; root makes both on the dev server.
const (
	goToolchain = "/usr/lib/ataniq-devlaunch-go"
	goModCache  = "/var/lib/ataniq-devlaunch-exchange/modcache"
	goCache     = "/ataniq/scratch/go-cache"
	goWork      = "/ataniq/scratch"
)

// goVerifyAddedEnv is every variable the view sets beyond the canary's, with
// its value. PATH is the canary's own, with the toolchain's bin in front.
var goVerifyAddedEnv = map[string]string{
	"GOMODCACHE":  goModCache,
	"GOCACHE":     goCache,
	"GOTMPDIR":    goWork,
	"CGO_ENABLED": "0",
}

// goVerifyAddedBinds are the read-only binds the view adds, each a folder
// shown at its own path.
var goVerifyAddedBinds = []string{goToolchain, goModCache}

// loadFile reads a template of this folder as load does for
// exchange-intake.json: through safefs, at most sandboxplan.MaxTemplateBytes,
// with the intake's own parser.
func loadFile(t *testing.T, name string) *sandboxplan.Template {
	t.Helper()
	abs, err := filepath.Abs(name)
	if err != nil {
		t.Fatal(err)
	}
	root, err := safefs.OpenRoot(filepath.Dir(abs))
	if err != nil {
		t.Fatalf("cannot open the template's folder: %v", err)
	}
	defer root.Close()
	data, err := root.ReadFile(filepath.Base(abs), sandboxplan.MaxTemplateBytes)
	if err != nil {
		t.Fatalf("cannot read %s: %v", name, err)
	}
	tpl, err := sandboxplan.ParseTemplate(data)
	if err != nil {
		t.Fatalf("the intake's template parser refuses %s: %v", name, err)
	}
	return tpl
}

// verifyPrefix returns the verify section's prefix of a decoded template as
// strings.
func verifyPrefix(t *testing.T, name string) []string {
	t.Helper()
	v, ok := decode(t, name)["verify"].(map[string]any)
	if !ok {
		t.Fatalf("%s has no verify section", name)
	}
	raw, ok := v["prefix"].([]any)
	if !ok {
		t.Fatalf("%s: verify.prefix is not a list", name)
	}
	out := make([]string, len(raw))
	for i, x := range raw {
		s, ok := x.(string)
		if !ok {
			t.Fatalf("%s: verify.prefix[%d] is not a string", name, i)
		}
		out[i] = s
	}
	return out
}

func TestGoVerifyTemplateCompiles(t *testing.T) {
	tpl := loadFile(t, goTemplateFile)
	serve, err := tpl.Serve(sandboxplan.ServeRequest{Role: sampleRole, Project: sampleProject, Tree: sampleTree(t)})
	if err != nil {
		t.Fatalf("serve section: %v", err)
	}
	if err := serve.Validate(); err != nil {
		t.Errorf("serve plan: %v", err)
	}
	verify, err := tpl.Verify(sandboxplan.VerifyRequest{
		Project: sampleProject, Mirror: "/sample/mirror", Scratch: "/sample/scratch", Home: "/sample/verify-home",
	})
	if err != nil {
		t.Fatalf("verify section: %v", err)
	}
	if err := verify.Validate(); err != nil {
		t.Errorf("verify plan: %v", err)
	}
	if _, err := verify.Command([]string{"/bin/sh", "-c", "exit 0"}); err != nil {
		t.Errorf("verify command: %v", err)
	}
	// The build cache and the work folder lie in the scratch folder as the
	// view shows it, and outside the tree the script checks out there.
	tree := verify.Scratch + "/tree"
	for _, p := range []string{goCache, goWork} {
		if p != verify.Scratch && !strings.HasPrefix(p, verify.Scratch+"/") {
			t.Errorf("%s is not in the scratch folder %s", p, verify.Scratch)
		}
		if p == tree || strings.HasPrefix(p, tree+"/") {
			t.Errorf("%s is in the checked-out tree %s", p, tree)
		}
	}
}

func TestGoVerifyTemplateServeEqualsExchange(t *testing.T) {
	ours, exchange := decode(t, goTemplateFile), decode(t, templateFile)
	if ours["serve"] == nil {
		t.Fatalf("%s has no serve section", goTemplateFile)
	}
	if !reflect.DeepEqual(ours["serve"], exchange["serve"]) {
		t.Errorf("the serve section of %s differs from %s's", goTemplateFile, templateFile)
	}
	if !reflect.DeepEqual(ours["version"], exchange["version"]) {
		t.Errorf("version %v, %s has %v", ours["version"], templateFile, exchange["version"])
	}
}

// bindOps are bubblewrap's options that put a host path into the view, each
// followed by its source and its destination, with whether the view may
// write the source through it.
var bindOps = map[string]bool{
	"--bind": true, "--bind-try": true, "--dev-bind": true, "--dev-bind-try": true,
	"--ro-bind": false, "--ro-bind-try": false,
}

// forbiddenSource reports why a fixed host path may not be bound into the
// view: a home folder, /etc, /run, or a lead's state.
func forbiddenSource(p string) string {
	for _, top := range []string{"/home", "/root", "/etc", "/run"} {
		if p == top || strings.HasPrefix(p, top+"/") {
			return "lies in " + top
		}
	}
	if strings.Contains(p, "state/leads") {
		return `holds "state/leads"`
	}
	return ""
}

func TestGoVerifyTemplateBindsAreReadOnly(t *testing.T) {
	ours, canary := verifyPrefix(t, goTemplateFile), verifyPrefix(t, canaryFile)

	// bubblewrap applies its options in order: a --setenv before
	// --clearenv is wiped, and a bind before the bind of /usr is covered by
	// it. Each addition must therefore stand after both.
	clearAt, usrAt := -1, -1
	for i, a := range ours {
		if a == "--clearenv" && clearAt < 0 {
			clearAt = i
		}
		if a == "--ro-bind" && i+2 < len(ours) && ours[i+1] == "/usr" && ours[i+2] == "/usr" && usrAt < 0 {
			usrAt = i
		}
	}
	if clearAt < 0 || usrAt < 0 {
		t.Fatalf("the verify prefix has no --clearenv (at %d) or no read-only bind of /usr (at %d)", clearAt, usrAt)
	}

	// Take the additions out of our prefix. What is left must be the
	// canary's prefix with the toolchain's bin in front of its PATH.
	var rest []string
	seenBind := map[string]int{}
	seenEnv := map[string]int{}
	for i := 0; i < len(ours); i++ {
		a := ours[i]
		if a == "--ro-bind" && i+2 < len(ours) && ours[i+1] == ours[i+2] && slices.Contains(goVerifyAddedBinds, ours[i+1]) {
			if i < clearAt || i < usrAt {
				t.Errorf("the read-only bind of %s stands at %d, before --clearenv (%d) or the bind of /usr (%d)", ours[i+1], i, clearAt, usrAt)
			}
			seenBind[ours[i+1]]++
			i += 2
			continue
		}
		if a == "--setenv" && i+2 < len(ours) {
			if want, ok := goVerifyAddedEnv[ours[i+1]]; ok {
				if ours[i+2] != want {
					t.Errorf("%s is set to %q, want %q", ours[i+1], ours[i+2], want)
				}
				if i < clearAt {
					t.Errorf("%s is set at %d, before --clearenv (%d), which wipes it", ours[i+1], i, clearAt)
				}
				seenEnv[ours[i+1]]++
				i += 2
				continue
			}
		}
		rest = append(rest, a)
	}
	for _, p := range goVerifyAddedBinds {
		if seenBind[p] != 1 {
			t.Errorf("the read-only bind of %s appears %d times, want once", p, seenBind[p])
		}
	}
	for name := range goVerifyAddedEnv {
		if seenEnv[name] != 1 {
			t.Errorf("%s is set %d times, want once", name, seenEnv[name])
		}
	}
	want := slices.Clone(canary)
	pathSet := 0
	for i := 0; i+2 < len(want); i++ {
		if want[i] == "--setenv" && want[i+1] == "PATH" {
			want[i+2] = goToolchain + "/bin:" + want[i+2]
			pathSet++
		}
	}
	if pathSet != 1 {
		t.Fatalf("the canary's prefix sets PATH %d times, want once", pathSet)
	}
	if !reflect.DeepEqual(rest, want) {
		t.Errorf("without the two read-only binds and the Go variables, the verify prefix is\n%q\nwant the canary's, with the toolchain first on PATH:\n%q", rest, want)
	}

	// The fields beside the prefix are the canary's.
	ov := decode(t, goTemplateFile)["verify"].(map[string]any)
	cv := decode(t, canaryFile)["verify"].(map[string]any)
	for _, k := range []string{"env", "mirror", "scratch", "home"} {
		if !reflect.DeepEqual(ov[k], cv[k]) {
			t.Errorf("verify.%s is %v, the canary's is %v", k, ov[k], cv[k])
		}
	}
	if len(ov) != len(cv) {
		t.Errorf("verify has %d fields, the canary's has %d", len(ov), len(cv))
	}

	// Every bind: no fixed source in a home folder, /etc, /run or a lead's
	// state, and the only writable ones are the scratch and the home folder
	// that the intake makes for each run.
	var writable []string
	for i := 0; i < len(ours); i++ {
		w, ok := bindOps[ours[i]]
		if !ok {
			continue
		}
		if i+2 >= len(ours) {
			t.Fatalf("%s at %d has no source and destination", ours[i], i)
		}
		src, dst := ours[i+1], ours[i+2]
		if !strings.HasPrefix(src, "{") {
			if why := forbiddenSource(src); why != "" {
				t.Errorf("%s %s %s: the source %s", ours[i], src, dst, why)
			}
		}
		if why := forbiddenSource(dst); why != "" {
			t.Errorf("%s %s %s: the destination %s", ours[i], src, dst, why)
		}
		if w {
			writable = append(writable, src)
		}
		i += 2
	}
	if w := []string{"{scratch}", "{home}"}; !reflect.DeepEqual(writable, w) {
		t.Errorf("the writable binds are of %q, want %q", writable, w)
	}

	// No element, and no part of a list of paths such as PATH, names a home
	// folder.
	for _, s := range ours {
		for _, part := range strings.Split(s, ":") {
			for _, top := range []string{"/home", "/root"} {
				if part == top || strings.HasPrefix(part, top+"/") {
					t.Errorf("the verify prefix names the home folder path %q", s)
				}
			}
		}
	}

	// The network stays off as in the canary's view.
	for _, flag := range []string{"--unshare-net", "--share-net", "--unshare-all"} {
		if a, b := strings.Count("\x00"+strings.Join(ours, "\x00")+"\x00", "\x00"+flag+"\x00"),
			strings.Count("\x00"+strings.Join(canary, "\x00")+"\x00", "\x00"+flag+"\x00"); a != b {
			t.Errorf("%s appears %d times, in the canary's view %d", flag, a, b)
		}
	}
	if !slices.Contains(ours, "--unshare-net") || slices.Contains(ours, "--share-net") {
		t.Error("the verify view does not keep the network off")
	}
}
