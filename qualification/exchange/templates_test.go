package exchange

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/exchange/safefs"
	"ataniq/internal/exchange/sandboxplan"
	"ataniq/internal/mirror"
)

// The template is checked for form only. These tests load it as the intake
// command does, look at the argument lists it renders and compare its verify
// section with the canary template's. None of them starts a launcher,
// connects to a socket or runs bubblewrap.

const (
	templateFile = "exchange-intake.json"
	canaryFile   = "../canary/templates/canary-intake.json"
	launcher     = "/usr/lib/ataniq-devlaunch/ataniq-intake"
)

// Sample values for the placeholders. They are neutral and never reach a
// process.
const (
	sampleProject = "sample-project"
	sampleRole    = "sample-role"
	sampleState   = "/sample/state"
)

// load reads the template as the intake command's loadTemplate does: the file
// is opened through safefs, at most sandboxplan.MaxTemplateBytes are read, and
// the intake's own parser compiles it.
func load(t *testing.T) *sandboxplan.Template {
	t.Helper()
	abs, err := filepath.Abs(templateFile)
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
		t.Fatalf("cannot read %s: %v", templateFile, err)
	}
	tpl, err := sandboxplan.ParseTemplate(data)
	if err != nil {
		t.Fatalf("the intake's template parser refuses %s: %v", templateFile, err)
	}
	return tpl
}

// sampleTree is the lead's tree under the sample state root, the one lead
// path owner-side code may name.
func sampleTree(t *testing.T) string {
	t.Helper()
	tree, err := mirror.LeadTree(sampleState, sampleRole)
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func servePlan(t *testing.T) sandboxplan.ServePlan {
	t.Helper()
	plan, err := load(t).Serve(sandboxplan.ServeRequest{
		Role: sampleRole, Project: sampleProject, Tree: sampleTree(t),
	})
	if err != nil {
		t.Fatalf("serve section: %v", err)
	}
	return plan
}

func TestExchangeTemplateCompiles(t *testing.T) {
	tpl := load(t)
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
}

func TestExchangeTemplateLauncherWords(t *testing.T) {
	plan := servePlan(t)
	want := []string{
		launcher, "connect",
		"--socket", "/run/ataniq-devlaunch-exchange/" + sampleProject + "/" + sampleRole + ".sock",
		"--project", sampleProject,
		"--role", sampleRole,
	}
	if !reflect.DeepEqual(plan.UploadPack, want) {
		t.Errorf("upload_pack is %q, want %q", plan.UploadPack, want)
	}
	wantMeasure := append(append([]string(nil), want...), "--measure")
	if !reflect.DeepEqual(plan.Measure.Argv, wantMeasure) {
		t.Errorf("measure is %q, want %q", plan.Measure.Argv, wantMeasure)
	}
	if got, w := plan.Measure.Env, []string{"PATH=/usr/bin:/bin"}; !reflect.DeepEqual(got, w) {
		t.Errorf("measure_env is %q, want %q", got, w)
	}
	if got, w := plan.Repository, "/ataniq/clone/"+sampleProject; got != w {
		t.Errorf("repository is %q, want %q", got, w)
	}
}

// decode reads a template file as plain JSON values, not through the
// intake's parser, so the comparison sees exactly what each file says.
func decode(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return v
}

func TestExchangeTemplateVerifyEqualsCanary(t *testing.T) {
	ours, canary := decode(t, templateFile), decode(t, canaryFile)
	if ours["verify"] == nil {
		t.Fatalf("%s has no verify section", templateFile)
	}
	if !reflect.DeepEqual(ours["verify"], canary["verify"]) {
		t.Errorf("the verify section of %s differs from the canary template's", templateFile)
	}
	if !reflect.DeepEqual(ours["version"], canary["version"]) {
		t.Errorf("version %v, the canary template's is %v", ours["version"], canary["version"])
	}
}

func TestExchangeTemplateNamesNoLocalTree(t *testing.T) {
	tree := sampleTree(t)
	plan := servePlan(t)
	check := func(what, s string) {
		if s == tree || strings.Contains(s, tree) {
			t.Errorf("%s %q names the lead's tree %s", what, s, tree)
		}
	}
	for _, s := range plan.UploadPack {
		check("upload_pack element", s)
	}
	for _, s := range plan.Measure.Argv {
		check("measure element", s)
	}
	for _, s := range plan.Measure.Env {
		check("measure_env entry", s)
	}
	check("repository", plan.Repository)
	data, err := os.ReadFile(templateFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "{tree}") {
		t.Errorf("%s holds {tree}: the collecting side never names the lead's tree", templateFile)
	}
}
