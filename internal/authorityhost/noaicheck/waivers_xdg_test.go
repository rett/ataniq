package noaicheck

import (
	"testing"
)

// A waiver of a root file covers only what comes from the file's own bytes.
// A folder a home's user gives XDG_CONFIG_HOME is that user's value: when the
// check cannot match a source below it (a glob character in its name), the
// incomplete result is the user's file's, never the root file's that sources
// below it, which the owner may have waived for its own unresolvable line.
// Before, the root file's hit was a notice, the user's file was never read for
// its key, and the run exited 3 with a provider key exported at login.
func TestUserXDGFolderIsNeverTheWaivedRootFilesResult(t *testing.T) {
	const rootFile = unresolvableSource + ". \"$XDG_CONFIG_HOME/extra.sh\"\n"
	rootHit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/etc/profile.d/x.sh"}
	for _, startup := range []string{"home/user/.bash_profile", "home/user/.bashrc"} {
		for _, folder := range []string{"ab", "a[b]", "a*b", "a?b", "a b", "a\tb"} {
			t.Run(startup+" "+folder, func(t *testing.T) {
				f := cleanFixture(t)
				f.file("etc/profile.d/x.sh", rootFile)
				f.file(WaiverFolder+"/"+WaiverName, "env-source /etc/profile.d/x.sh "+sum(rootFile)+"\n")
				f.file(startup, "export XDG_CONFIG_HOME=\"$HOME/"+folder+"\"\n. /etc/profile.d/x.sh\n")
				f.file("home/user/"+folder+"/extra.sh", "export SEAT_API_KEY=x\n")
				r := runWaiver(t, f)
				hasHit(t, r, rootHit)
				if got := r.ClassOf(rootHit); got != ClassNotice {
					t.Errorf("the root file's own unresolvable line is waived: class %q", got)
				}
				var want Hit
				if folder == "ab" {
					want = Hit{Kind: KindEnv, Path: "/home/user/ab/extra.sh", Detail: "SEAT_API_KEY"}
				} else {
					want = Hit{Kind: KindIncomplete, Path: PathEnvXDG, Detail: "/" + startup}
				}
				hasHit(t, r, want)
				if got := r.ClassOf(want); got != ClassFinding || r.ExitStatus() != ExitAIFinding {
					t.Errorf("class %q, exit %d, hits %v", got, r.ExitStatus(), r.Hits)
				}
			})
		}
	}
}
