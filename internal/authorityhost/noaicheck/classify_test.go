package noaicheck

import (
	"slices"
	"testing"
)

// allKinds is every kind of a hit the check writes. A new kind must be added
// here and to the rows below: a kind nobody decided on is a finding (see
// TestAIFindingKinds), never a quiet pass at boot.
var allKinds = []string{
	KindBinary, KindTool, KindCredential, KindEnv, KindProcess, KindUnit,
	KindPort, KindPackage, KindNFT, KindUnreadable, KindPolicy,
	KindIncomplete, KindUnitLink, KindProxy, KindTaggedBinary,
}

// TestAIFindingKinds pins which hits are AI findings, the only ones that
// stop decisions at boot (Hit.Class). The direct
// AI tests (agent names, install and credential paths, AI key variables in
// profiles and units, running agent processes, forbidden packages) and the
// host's own allowlist findings are findings. So is every incomplete result,
// the check not finishing or not seeing a place, whoever owns the place and
// wherever it lies. The one thing that is no finding is an installed package
// that is not in a filled packages.allow, a note.
func TestAIFindingKinds(t *testing.T) {
	for _, tc := range []struct {
		hit  Hit
		want Class
	}{
		{Hit{Kind: KindBinary, Path: "/usr/bin/agentx"}, ClassFinding},
		{Hit{Kind: KindTool, Path: "/usr/bin/npm"}, ClassFinding},
		{Hit{Kind: KindCredential, Path: "/home/x/.agentx"}, ClassFinding},
		{Hit{Kind: KindEnv, Path: "/etc/environment", Detail: "GEMINI_API_KEY"}, ClassFinding},
		{Hit{Kind: KindProcess, Path: "agentx"}, ClassFinding},
		{Hit{Kind: KindUnit, Path: "/etc/systemd/system/multi-user.target.wants/x.service"}, ClassFinding},
		{Hit{Kind: KindPort, Path: "tcp:0.0.0.0:8080"}, ClassFinding},
		{Hit{Kind: KindNFT, Path: "ruleset", Detail: DetailDigestDiffers}, ClassFinding},
		{Hit{Kind: KindProxy, Path: "x", Detail: DetailOutbound}, ClassFinding},
		{Hit{Kind: KindPackage, Path: "nodejs", Detail: DetailForbidden}, ClassFinding},
		{Hit{Kind: KindTaggedBinary, Path: "/opt/rel/bin/app", Detail: "ataniq_canary"}, ClassFinding},
		{Hit{Kind: KindTaggedBinary, Path: "/opt/rel/bin/app", Detail: "unreadable"}, ClassFinding},

		// The check did not finish or could not see a place: a finding, in
		// a home, in /etc or under /usr/share alike.
		{Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetEntries}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetBytes}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetTime}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetMemory}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetNesting}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "/usr/local/deep", Detail: DetailDepth}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathInput, Detail: "nft-listing"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathProc, Detail: "missing"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathProcAccess, Detail: "3"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathProcIdentity, Detail: "1"}, ClassFinding},
		{Hit{Kind: KindUnreadable, Path: "/home/x/.profile", Detail: "permission denied"}, ClassFinding},
		{Hit{Kind: KindUnreadable, Path: "/usr/share/x/y", Detail: "permission denied"}, ClassFinding},
		{Hit{Kind: KindUnreadable, Path: "/etc/passwd", Detail: "missing"}, ClassFinding},
		{Hit{Kind: KindUnitLink, Path: "/etc/systemd/system/x", Detail: DetailLoop}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/home/x/.bashrc"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/etc/profile"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathEnvXDG, Detail: "/home/x/.bashrc"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/etc/systemd/system/x.service"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathEnvFile, Detail: "/etc/app/env"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathPATH, Detail: "/etc/profile"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/opt/rel/etc/caddy/Caddyfile"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathCaddyImport, Detail: "/tmp/site.caddy"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathPackages, Detail: DetailMissing}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathPackages, Detail: DetailDB}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "/var/lib/pacman/local/x-1", Detail: DetailNoName}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "/usr/share/odd", Detail: DetailType}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "/proc/net/tcp", Detail: DetailHeader}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "/opt/rel/etc/x", Detail: "release-symlink"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathNFT, Detail: DetailListingMissing}, ClassFinding},
		{Hit{Kind: KindPolicy, Path: FileUnitsAllow, Detail: DetailEmpty}, ClassFinding},

		// The one note: an unlisted package.
		{Hit{Kind: KindPackage, Path: "ghostty", Detail: DetailNotAllowed}, ClassNote},

		// A kind or a name nobody classified is a finding: unknown inhibits.
		{Hit{Kind: "a-later-kind", Path: "x"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "a-later-name", Detail: "x"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "/x", Detail: "a-later-detail"}, ClassFinding},
	} {
		if got := tc.hit.Class(); got != tc.want {
			t.Errorf("%+v: class %q, want %q", tc.hit, got, tc.want)
		}
		if got := tc.hit.AIFinding(); got != (tc.want == ClassFinding) {
			t.Errorf("%+v: AIFinding %v", tc.hit, got)
		}
	}
}

// Every kind is decided: kindIsFinding holds each of allKinds and nothing
// else, and a hit of any kind is a finding (what is found, and what the
// check could not cover), whoever owns its place.
func TestEveryKindIsClassified(t *testing.T) {
	for _, k := range allKinds {
		if _, ok := kindIsFinding[k]; !ok {
			t.Errorf("kind %q is in no entry of kindIsFinding", k)
			continue
		}
		if !(Hit{Kind: k, Path: "/x", Detail: DetailForbidden}).AIFinding() {
			t.Errorf("a hit of kind %q is not a finding", k)
		}
	}
	for k := range kindIsFinding {
		if !slices.Contains(allKinds, k) {
			t.Errorf("kindIsFinding names %q, which allKinds lacks", k)
		}
	}
}

func TestReportExitStatus(t *testing.T) {
	ai := Hit{Kind: KindBinary, Path: "/usr/bin/agentx"}
	budget := Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetEntries}
	source := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/etc/profile"}
	unlisted := Hit{Kind: KindPackage, Path: "ghostty", Detail: DetailNotAllowed}
	for _, tc := range []struct {
		name string
		hits []Hit
		want int
	}{
		{"no hit", nil, ExitClean},
		{"an AI finding", []Hit{ai}, ExitAIFinding},
		{"only an unlisted package", []Hit{unlisted}, ExitClean},
		{"an unlisted package and an AI finding", []Hit{unlisted, ai}, ExitAIFinding},
		{"the budget spent", []Hit{budget}, ExitAIFinding},
		{"an unresolved source", []Hit{source}, ExitAIFinding},
		{"an incomplete result with a note", []Hit{unlisted, source}, ExitAIFinding},
	} {
		r := Report{Hits: tc.hits}
		if got := r.ExitStatus(); got != tc.want {
			t.Errorf("%s: exit status %d, want %d", tc.name, got, tc.want)
		}
	}
	r := Report{Hits: []Hit{ai, unlisted, budget, source}}
	if got := r.AIFindings(); !slices.Equal(got, []Hit{ai, budget, source}) {
		t.Errorf("AIFindings %v", got)
	}
}
