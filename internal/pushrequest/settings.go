package pushrequest

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"ataniq/internal/intake/strictjson"
	"ataniq/internal/mirror"
)

// Neither host is a setting.
const (
	githubHost = "github.com"
	apiBase    = "https://api.github.com"
)

// Settings names everything that is fixed for one project. The file is written
// by the account that runs the program and lies outside the repository.
type Settings struct {
	Version int    `json:"version"`
	Project string `json:"project"`
	// Role is the lead whose collected branches are read.
	Role string `json:"role"`
	// Mirror is the bare repository that ataniq-intake collects into.
	Mirror string `json:"mirror"`
	// MirrorOwner is the number of the account that collects, when it is not
	// the running user. The mirror is then opened as one of its readers.
	MirrorOwner *uint32 `json:"mirror_owner"`
	GitHub      struct {
		Owner string `json:"owner"`
		Name  string `json:"name"`
	} `json:"github"`
	App App `json:"app"`
	// Journal is the folder of the journal, the lock and the review records.
	Journal string `json:"journal"`
	// Acceptance is the owner's file of accepted contents.
	Acceptance string `json:"acceptance"`
	// Policy is the intake policy of the project, a file of root.
	Policy string `json:"policy"`
	// JudgedPaths are those of the owner_first patterns of the policy whose files
	// wait for the owner. Like all of .github they are judged by content.
	JudgedPaths []string `json:"judged_paths"`
	// Workflow is the file name of the test workflow in .github/workflows.
	Workflow string `json:"workflow"`
	// Jobs are the names of the jobs that must have passed in it.
	Jobs []string `json:"jobs"`
	// DeleteMerged says whether the branch of a feature is deleted on GitHub
	// after the push of its merge to develop.
	DeleteMerged bool `json:"delete_merged"`

	SecretScan Scanner `json:"secret_scan"`
	NameScan   Scanner `json:"name_scan"`
}

// Scanner is one command that reads the new content on standard input.
type Scanner struct {
	Command []string `json:"command"`
	// Report is the form of what it prints: "findings" is one object
	// {"findings":N}, "list" is one JSON list with an element for each finding.
	Report string `json:"report"`
}

var settingsShape = strictjson.Shape{
	Keys: map[string][]string{
		"": {"version", "project", "role", "mirror", "mirror_owner?", "github", "app",
			"journal", "acceptance", "policy", "judged_paths", "workflow", "jobs", "delete_merged", "secret_scan", "name_scan"},
		"app":         {"id", "installation", "key_file"},
		"github":      {"owner", "name"},
		"secret_scan": {"command", "report"},
		"name_scan":   {"command", "report"},
	},
	MaxDepth: 3,
}

var (
	ownerForm    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
	repoForm     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	workflowForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}\.ya?ml$`)
	// pathForm keeps out what git would read as more than a path: a
	// blank, a quote, "%", "~" and "$".
	pathForm = regexp.MustCompile(`^/[A-Za-z0-9._/+=,-]+$`)
	// treeForm is a path in the repository that an acceptance can name.
	treeForm = regexp.MustCompile(`^[A-Za-z0-9._+=,-]+(/[A-Za-z0-9._+=,-]+)*$`)
)

// LoadSettings reads the settings file at path. Only the running user may be
// able to write it, and it is not a link.
func LoadSettings(path string) (Settings, error) {
	var s Settings
	data, err := readOwn(path, 64<<10)
	if err == nil {
		err = settingsShape.Decode(data, &s)
	}
	if err == nil {
		err = s.check()
	}
	if err != nil {
		return Settings{}, fmt.Errorf("the settings file: %w", err)
	}
	return s, nil
}

func (s *Settings) check() error {
	if s.Version != 1 {
		return errors.New("version is not 1")
	}
	if !mirror.ValidName(s.Project) || !mirror.ValidName(s.Role) || !mailText(s.Project) || !mailText(s.Role) {
		return errors.New("project or role is not a name")
	}
	for _, p := range [][2]string{
		{"mirror", s.Mirror}, {"app.key_file", s.App.KeyFile}, {"journal", s.Journal}, {"acceptance", s.Acceptance},
		{"policy", s.Policy},
	} {
		if !pathForm.MatchString(p[1]) || filepath.Clean(p[1]) != p[1] {
			return fmt.Errorf("%s is not an absolute, clean path of plain characters", p[0])
		}
	}
	if filepath.Base(s.Mirror) != s.Project+".git" {
		return errors.New("mirror is not the mirror of the project")
	}
	if !ownerForm.MatchString(s.GitHub.Owner) || !repoForm.MatchString(s.GitHub.Name) ||
		strings.HasSuffix(s.GitHub.Name, ".git") || strings.Contains(s.GitHub.Name, "..") {
		return errors.New("github does not name a repository")
	}
	if s.App.ID <= 0 || s.App.Installation <= 0 {
		return errors.New("app.id and app.installation must be positive whole numbers")
	}
	if !workflowForm.MatchString(s.Workflow) {
		return errors.New("workflow is not the name of a workflow file")
	}
	if len(s.Jobs) == 0 || len(s.Jobs) > 50 {
		return errors.New("jobs must name 1 to 50 jobs")
	}
	for i, j := range s.Jobs {
		if !mailText(j) {
			return errors.New("jobs holds a name the mailbox refuses")
		}
		if j == "" || len(j) > 200 || strings.TrimSpace(j) != j || slices.Contains(s.Jobs[:i], j) {
			return errors.New("jobs holds an empty, too long or repeated name")
		}
	}
	if len(s.JudgedPaths) > 200 {
		return errors.New("judged_paths has more than 200 patterns")
	}
	for i, p := range s.JudgedPaths {
		if slices.Contains(s.JudgedPaths[:i], p) {
			return errors.New("judged_paths holds a pattern twice")
		}
	}
	if _, err := judgedSet(s.JudgedPaths); err != nil {
		return fmt.Errorf("judged_paths: %w", err)
	}
	for _, sc := range []struct {
		name string
		Scanner
	}{{"secret_scan", s.SecretScan}, {"name_scan", s.NameScan}} {
		if len(sc.Command) == 0 || !filepath.IsAbs(sc.Command[0]) {
			return fmt.Errorf("%s has no command with an absolute path", sc.name)
		}
		if slices.ContainsFunc(sc.Command, func(a string) bool { return strings.ContainsRune(a, 0) }) {
			return fmt.Errorf("%s holds a NUL", sc.name)
		}
		if sc.Report != reportFindings && sc.Report != reportList {
			return fmt.Errorf("%s has a report that is not findings or list", sc.name)
		}
	}
	return nil
}

// The forms of a scanner's report.
const (
	reportFindings = "findings"
	reportList     = "list"
)

// readURL is the repository URL for both anonymous reads and pushes.
func (s *Settings) readURL() string {
	return "https://" + githubHost + "/" + s.GitHub.Owner + "/" + s.GitHub.Name + ".git"
}
