package pushrequest

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/exchange/mailboxwire"
	"ataniq/internal/intake/strictjson"
)

// The branches of the lead that are for this program. Neither name is ever one
// on GitHub.
const (
	// RequestsBranch is the branch on which the lead puts its request.
	RequestsBranch = "ataniq/requests"
	// DevelopNextBranch is the branch on which the lead makes a merge into
	// develop, so that its own develop can stay where it is until the push is
	// made.
	DevelopNextBranch = "ataniq/develop-next"
)

// The kinds of a request.
const (
	// KindFeature sends one collected feature branch to the same branch.
	KindFeature = "push-feature"
	// KindDevelop sends the merge of one pushed and tested feature to develop.
	KindDevelop = "push-develop"
	// kindLetter, alone or with a dash and a word after it, is a request for a
	// letter. Its form is not judged, as nothing here acts on it yet.
	kindLetter = "letter"
)

const (
	developBranch = "develop"
	// maxRequest and maxReviewText are the most bytes of the two files.
	maxRequest    = 4 << 10
	maxReviewText = 64 << 10
	maxMembers    = 2
)

// Request is the request of a lead, the file r/NONCE.json. Every value in it
// is a claim that the checks prove or refuse.
type Request struct {
	Version int `json:"version"`
	// Nonce names the request: 32 lower-case hex digits. The file has the same name.
	Nonce string `json:"nonce"`
	Kind  string `json:"kind"`
	// Branch is the branch on GitHub to push to: a feature branch, or develop.
	// Where the lead has the commit is what collected says.
	Branch string `json:"branch"`
	// Old is the commit that GitHub's branch holds, or "none" for a feature
	// branch that is not there yet. New is the commit to push.
	Old string `json:"old"`
	New string `json:"new"`
	// Head and Feature are for push-develop: the tested commit that New merges,
	// and the feature branch that it was pushed as.
	Head    string `json:"head"`
	Feature string `json:"feature"`
	// Members, for push-develop, are commits that Head must contain.
	Members []string `json:"members"`
}

var (
	featureKeys = strictjson.Shape{
		Keys:     map[string][]string{"": {"version", "nonce", "kind", "branch", "old", "new"}},
		MaxDepth: 1,
	}
	developKeys = strictjson.Shape{
		Keys:     map[string][]string{"": {"version", "nonce", "kind", "branch", "old", "new", "head", "feature", "members?"}},
		MaxDepth: 2,
	}

	// nonceForm is the form that the service takes which carries the answer back.
	nonceForm  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	letterForm = regexp.MustCompile(`^` + kindLetter + `(-[a-z]+)*$`)
	// featureForm is stricter than git: one level below feature/, lower-case
	// letters, digits, dots, dashes and underscores.
	featureForm = regexp.MustCompile(`^feature/([a-z0-9][a-z0-9._-]*)$`)
)

// featureFault returns the detail that says what is wrong with the name of a
// feature branch, or "". The most bytes of a name are those of the mailbox, so
// that every request can be answered with its branch.
func featureFault(s string) string {
	m := featureForm.FindStringSubmatch(s)
	switch {
	case m == nil || !mailText(s) || strings.Contains(s, "..") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, ".lock"):
		return "branch"
	case len(m[1]) > mailboxwire.MaxFeatureName:
		return "branch-too-long"
	}
	return ""
}

// collected is the branch of the lead that must stand at New.
func (r Request) collected() string {
	if r.Kind == KindDevelop {
		return DevelopNextBranch
	}
	return r.Branch
}

// isCommitID accepts a full SHA-1 id, the only kind that GitHub has.
func isCommitID(s string) bool { return len(s) == 40 && gitenv.IsObjectID(s) }

// parseRequest reads the request of the file r/NONCE.json. Every refusal is
// malformed, but for a letter.
func parseRequest(nonce string, data []byte) (Request, error) {
	bad := func(detail string) (Request, error) { return Request{}, refuse(Malformed, detail) }
	if len(data) > maxRequest {
		return bad("too-long")
	}
	// The kind says which form the rest must have. A decoder that takes the
	// last of two kinds does no harm here: the form refuses both.
	var peek struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(data, &peek); err != nil {
		return bad("form")
	}
	var shape strictjson.Shape
	switch {
	case peek.Kind == KindFeature:
		shape = featureKeys
	case peek.Kind == KindDevelop:
		shape = developKeys
	case letterForm.MatchString(peek.Kind):
		return Request{}, refuse(NotSupported, "letter")
	default:
		return bad("kind")
	}
	var r Request
	if err := shape.Decode(data, &r); err != nil {
		return bad("form")
	}
	switch {
	case r.Version != 1:
		return bad("version")
	case !nonceForm.MatchString(r.Nonce) || r.Nonce != nonce:
		return bad("nonce")
	case r.Kind != peek.Kind:
		return bad("kind")
	case !isCommitID(r.New) || r.New == r.Old:
		return bad("commit")
	}
	if r.Kind == KindFeature {
		if fault := featureFault(r.Branch); fault != "" {
			return bad(fault)
		}
		if r.Old != noneID && !isCommitID(r.Old) {
			return bad("commit")
		}
		return r, nil
	}
	if r.Branch != developBranch {
		return bad("branch")
	}
	if fault := featureFault(r.Feature); fault != "" {
		return bad(fault)
	}
	if !isCommitID(r.Old) || !isCommitID(r.Head) || r.Head == r.Old || r.Head == r.New {
		return bad("commit")
	}
	if len(r.Members) > maxMembers {
		return bad("members")
	}
	for i, m := range r.Members {
		if !isCommitID(m) || slices.Contains(r.Members[:i], m) {
			return bad("members")
		}
	}
	return r, nil
}
