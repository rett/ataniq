package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The import guard keeps the command small: it reads the direct imports of
// each non-test file and refuses a process package, any network package, cgo
// and every package of this module except the ones the file's rule allows.
// golang.org/x/sys/unix is the one module outside the standard library any
// file may use.
//
// Every file may import assert, profile and safefile. safefile is allowed
// because the pass-through mode walks each bind source by handle (rule B1) and
// must not have a second walker of its own: it imports only the standard
// library and golang.org/x/sys/unix, starts no process and uses no network.
// The package mountpoints, which holds the holder's check of the same walks,
// stays out: it is the holder's side (it resolves real paths, makes mount
// points and reads the tree's git files), and the probe needs none of that.
//
// Only inside_linux.go wires deliverywire into the final probe. It needs the
// existing one-shot strict receiver and measurement checks on the inherited
// gate. No other mode needs them or direct access to the underlying transport.
//
// Only forward_linux.go may import sandboxforward, the parent of the agent
// under a network policy without a network device. It brings net and os/exec in,
// which no file of the command may import itself.
//
// The pass-through file, passfds_linux.go, may also import sockpin and
// startwire: two leaves over the standard library and golang.org/x/sys/unix
// that start no process and use no net. sockpin is the one way a managed
// process reaches a holder's socket, and startwire gives the one admission
// byte of the gate connection.
//
// The managed file, managed_linux.go, may import those two and
// sandboxstart. The inside and pass-through modes reach none of sandboxstart.
// The managed modes need it: the start mode is the sequence's workload half
// and the prepare mode its provisioning half, and the launcher's command line
// fixes the starter as this probe (internal/launcher/spec.go). The
// alternative, a separate starter executable, was N7's lead question 10 (b),
// and the ruling is the per-file guard. The price is that sandboxstart brings
// mountpoints, plan, managedprovision, unitid and os/exec into the binary,
// though no file of the command imports them directly: this guard refuses
// every one of them, in every file, and TestProbeClosure holds what must stay
// out of the binary altogether. No other file of the command may import
// sockpin, startwire or sandboxstart.
const (
	passThroughFile = "passfds_linux.go"
	managedFile     = "managed_linux.go"
	insideFile      = "inside_linux.go"
	deliveryWire    = "ataniq/internal/leadsandbox/deliverywire"
	forwardFile     = "forward_linux.go"
	forwardPackage  = "ataniq/internal/sandboxforward"
)

// importAllowed is the one rule: whether the file named may import p.
func importAllowed(file, p string) bool {
	first, _, _ := strings.Cut(p, "/")
	switch {
	case p == "C" || p == "unsafe" || p == "os/exec" || p == "plugin":
		return false
	case p == "net" || strings.HasPrefix(p, "net/"):
		return false // includes net/http
	case strings.HasPrefix(p, "ataniq/"):
		switch p {
		case "ataniq/internal/leadsandbox/assert", "ataniq/internal/leadsandbox/profile", "ataniq/internal/leadsandbox/safefile":
			return true
		case "ataniq/internal/sockpin", "ataniq/internal/leadsandbox/startwire":
			return file == passThroughFile || file == managedFile
		case "ataniq/internal/leadholder/sandboxstart":
			return file == managedFile
		case deliveryWire:
			return file == insideFile
		case forwardPackage:
			return file == forwardFile
		}
		return false
	case strings.Contains(first, "."):
		return p == "golang.org/x/sys/unix"
	}
	return true
}

// importsOf reads the direct imports of a source file.
func importsOf(t *testing.T, name string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func TestImportGuard(t *testing.T) {
	t.Run("EveryFileKeepsItsRule", func(t *testing.T) {
		entries, err := os.ReadDir(".")
		if err != nil {
			t.Fatal(err)
		}
		files := 0
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			files++
			for _, p := range importsOf(t, name) {
				if !importAllowed(name, p) {
					t.Errorf("%s imports %s", name, p)
				}
			}
		}
		if files == 0 {
			t.Fatal("no Go files checked")
		}
	})

	t.Run("PassThroughFileMayImportTwoMore", func(t *testing.T) {
		const sockpin, startwire = "ataniq/internal/sockpin", "ataniq/internal/leadsandbox/startwire"
		for _, c := range []struct {
			file, imp string
			want      bool
		}{
			{passThroughFile, sockpin, true}, {passThroughFile, startwire, true},
			{passThroughFile, "ataniq/internal/leadsandbox/safefile", true},
			{passThroughFile, "ataniq/internal/leadsandbox/mountpoints", false},
			{passThroughFile, "ataniq/internal/leadholder/sandboxstart", false},
			{passThroughFile, "ataniq/internal/hostlayout", false},
			{passThroughFile, "net", false}, {passThroughFile, "os/exec", false},
			{"inside_linux.go", sockpin, false}, {"inside_linux.go", startwire, false},
			{"args.go", sockpin, false}, {"args.go", startwire, false},
			{"release_linux.go", sockpin, false}, {"release_linux.go", startwire, false},
			{"other_linux.go", sockpin, false}, {"other_linux.go", startwire, false},
		} {
			if got := importAllowed(c.file, c.imp); got != c.want {
				t.Errorf("%s importing %s: allowed %v, want %v", c.file, c.imp, got, c.want)
			}
		}
		// The allowance is not dead text: the file really imports both.
		got := importsOf(t, passThroughFile)
		for _, p := range []string{sockpin, startwire} {
			if !slices.Contains(got, p) {
				t.Errorf("%s does not import %s", passThroughFile, p)
			}
		}
	})

	t.Run("InsideKeepsThreePackagesPlusStrictReceiver", func(t *testing.T) {
		const assert, profile, safefile = "ataniq/internal/leadsandbox/assert", "ataniq/internal/leadsandbox/profile", "ataniq/internal/leadsandbox/safefile"
		for _, file := range []string{"inside_linux.go", "release_linux.go", "session_linux.go", "args.go", "main_linux.go"} {
			for _, p := range []string{assert, profile, safefile} {
				if !importAllowed(file, p) {
					t.Errorf("%s importing %s: refused, want allowed", file, p)
				}
			}
			for _, p := range []string{
				"ataniq/internal/sockpin", "ataniq/internal/leadsandbox/startwire", "ataniq/internal/leadholder/sandboxstart",
				"ataniq/internal/managedprovision", "ataniq/internal/unitid", "ataniq/internal/hostlayout", "ataniq/internal/leadsandbox/mountpoints",
			} {
				if importAllowed(file, p) {
					t.Errorf("%s importing %s: allowed, want refused", file, p)
				}
			}
		}
		// Check the real imports independently of importAllowed.
		entries, err := os.ReadDir(".")
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == passThroughFile || name == managedFile {
				continue
			}
			checked++
			for _, p := range importsOf(t, name) {
				if name == insideFile && p == deliveryWire {
					continue
				}
				if name == forwardFile && p == forwardPackage {
					continue
				}
				if strings.HasPrefix(p, "ataniq/") && !slices.Contains([]string{assert, profile, safefile}, p) {
					t.Errorf("%s imports %s outside its inside-mode allowance", name, p)
				}
			}
		}
		if checked == 0 {
			t.Fatal("no file of the inside mode checked")
		}
	})

	t.Run("ManagedFileMayImportThreeMore", func(t *testing.T) {
		const sockpin, startwire, sandboxstart = "ataniq/internal/sockpin", "ataniq/internal/leadsandbox/startwire", "ataniq/internal/leadholder/sandboxstart"
		for _, c := range []struct {
			file, imp string
			want      bool
		}{
			{managedFile, sockpin, true}, {managedFile, startwire, true}, {managedFile, sandboxstart, true},
			{managedFile, "ataniq/internal/leadsandbox/safefile", true}, {managedFile, "ataniq/internal/leadsandbox/assert", true},
			{managedFile, "ataniq/internal/managedprovision", false}, {managedFile, "ataniq/internal/unitid", false},
			{managedFile, "ataniq/internal/hostlayout", false}, {managedFile, "ataniq/internal/launcher", false},
			{managedFile, "ataniq/internal/leaddaemon", false}, {managedFile, "ataniq/internal/leadcanary", false},
			{managedFile, "ataniq/internal/leadsandbox/mountpoints", false}, {managedFile, "ataniq/internal/leadsandbox/plan", false},
			{managedFile, "net", false}, {managedFile, "net/http", false}, {managedFile, "os/exec", false},
			{passThroughFile, sandboxstart, false}, {passThroughFile, sockpin, true},
			{"inside_linux.go", sandboxstart, false}, {"args.go", sandboxstart, false}, {"other_linux.go", sandboxstart, false},
		} {
			if got := importAllowed(c.file, c.imp); got != c.want {
				t.Errorf("%s importing %s: allowed %v, want %v", c.file, c.imp, got, c.want)
			}
		}
		// The allowance is not dead text: the file really imports all three.
		got := importsOf(t, managedFile)
		for _, p := range []string{sockpin, startwire, sandboxstart} {
			if !slices.Contains(got, p) {
				t.Errorf("%s does not import %s", managedFile, p)
			}
		}
	})
}

func TestStrictProbeImports(t *testing.T) {
	const wire = "ataniq/internal/leadsandbox/deliverywire"
	if !importAllowed("inside_linux.go", wire) || !slices.Contains(importsOf(t, "inside_linux.go"), wire) {
		t.Fatal("the final probe must use deliverywire")
	}
	for _, file := range []string{managedFile, passThroughFile, "release_linux.go", "args.go", "other_linux.go"} {
		if importAllowed(file, wire) {
			t.Errorf("%s may import deliverywire", file)
		}
	}
	for _, p := range []string{wire + "/other", "ataniq/internal/leadsandbox/delivery", "ataniq/internal/leadsandbox/evidencelink"} {
		if importAllowed("inside_linux.go", p) {
			t.Errorf("inside_linux.go may import %s", p)
		}
	}
}

func TestForwarderImports(t *testing.T) {
	if !importAllowed(forwardFile, forwardPackage) || !slices.Contains(importsOf(t, forwardFile), forwardPackage) {
		t.Errorf("%s must use %s", forwardFile, forwardPackage)
	}
	for _, file := range []string{insideFile, managedFile, passThroughFile, "release_linux.go", "session_linux.go", "args.go", "other_linux.go"} {
		if importAllowed(file, forwardPackage) {
			t.Errorf("%s may import %s", file, forwardPackage)
		}
	}
	for _, p := range []string{deliveryWire, "ataniq/internal/sockpin", "ataniq/internal/leadholder/sandboxstart", "net", "os/exec"} {
		if importAllowed(forwardFile, p) {
			t.Errorf("%s may import %s", forwardFile, p)
		}
	}
}

// closureGoTool finds the Go executable the way scripts/go-tool.sh does: the
// one on PATH when it is the pinned version, else the one the bootstrap
// recorded.
func closureGoTool(t *testing.T) string {
	t.Helper()
	root := filepath.Join("..", "..")
	pin, err := os.ReadFile(filepath.Join(root, ".go-version"))
	if err != nil {
		t.Fatal(err)
	}
	version := strings.TrimSpace(string(pin))
	exact := func(tool string) bool {
		cmd := exec.Command(tool, "version")
		cmd.Env = closureGoEnv()
		out, err := cmd.Output()
		return err == nil && strings.HasPrefix(string(out), "go version go"+version+" ")
	}
	if tool, err := exec.LookPath("go"); err == nil && exact(tool) {
		return tool
	}
	if record, err := os.ReadFile(filepath.Join(root, "build", "go-toolchain")); err == nil {
		lines := strings.Split(strings.TrimRight(string(record), "\n"), "\n")
		if len(lines) == 2 && lines[0] == version && filepath.IsAbs(lines[1]) && strings.HasSuffix(lines[1], "/bin/go") && exact(lines[1]) {
			return lines[1]
		}
	}
	t.Fatalf("no Go %s: run make bootstrap", version)
	return ""
}

// closureGoEnv is the environment of the helper script: offline, and no flag
// of the caller's, so that no tag or setting comes in from outside. The cgo
// switch is set by each caller.
func closureGoEnv(extra ...string) []string {
	env := append(os.Environ(), "GOENV=off", "GOWORK=off", "GOFLAGS=", "GO111MODULE=on", "GOPRIVATE=", "GONOPROXY=none", "GONOSUMDB=none", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")
	return append(env, extra...)
}

// goList runs go list offline with the pinned Go in the command's folder.
func goList(t *testing.T, env []string, args ...string) []string {
	t.Helper()
	cmd := exec.Command(closureGoTool(t), append([]string{"list"}, args...)...)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.Fields(string(out))
}

// TestProbeClosure reads the dependency list of the whole command, not only
// its direct imports. The managed file brings sandboxstart in, and with it
// much of this module; what must stay out of the binary is held here.
func TestProbeClosure(t *testing.T) {
	t.Run("NoHostLayoutNoLauncherNoDaemon", func(t *testing.T) {
		for _, tags := range []string{"", "ataniq_canary"} {
			t.Run("tags="+tags, func(t *testing.T) {
				listArgs := func(format string) []string {
					args := []string{"-deps", "-f", format}
					if tags != "" {
						args = append([]string{"-tags", tags}, args...)
					}
					return append(args, "ataniq/cmd/ataniq-probe")
				}
				deps := goList(t, closureGoEnv("CGO_ENABLED=0"), listArgs("{{.ImportPath}}")...)
				for _, want := range []string{"ataniq/internal/leadholder/sandboxstart", "ataniq/internal/sockpin"} {
					if !slices.Contains(deps, want) {
						t.Errorf("the list does not hold %s: it is not the command's closure", want)
					}
				}
				for _, p := range deps {
					for _, banned := range []string{
						"ataniq/internal/hostlayout", "ataniq/internal/launcher", "ataniq/internal/leaddaemon", "ataniq/internal/leadcanary", "ataniq/internal/leadholder/recorder", "net/http",
					} {
						if p == banned || strings.HasPrefix(p, banned+"/") {
							t.Errorf("the command depends on %s", p)
						}
					}
					if p == "runtime/cgo" {
						t.Errorf("the command depends on runtime/cgo with CGO_ENABLED=0")
					}
				}
				// With cgo on, no package outside the standard library has a
				// cgo file.
				for _, line := range goList(t, closureGoEnv("CGO_ENABLED=1"), listArgs("{{.ImportPath}}={{.Standard}}={{len .CgoFiles}}")...) {
					parts := strings.Split(line, "=")
					if len(parts) != 3 {
						t.Fatalf("unexpected line %q", line)
					}
					if parts[1] != "true" && parts[2] != "0" {
						t.Errorf("%s has cgo files", parts[0])
					}
				}
			})
		}
	})
}
