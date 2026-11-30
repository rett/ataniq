package noaicheck

import (
	"testing"
)

// A folder a home's user gives XDG_CONFIG_HOME is that user's value: when the
// check cannot match a source below it (a glob character or white space in
// its name), the incomplete result is the user's file's ("env-xdg"), never
// the root file's that sources below it, and the file below a usable folder
// is read for its key.
func TestUserXDGFolderIsTheUsersResult(t *testing.T) {
	const rootFile = unresolvableSource + ". \"$XDG_CONFIG_HOME/extra.sh\"\n"
	rootHit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/etc/profile.d/x.sh"}
	for _, startup := range []string{"home/user/.bash_profile", "home/user/.bashrc"} {
		for _, folder := range []string{"ab", "a[b]", "a*b", "a?b", "a b", "a\tb"} {
			t.Run(startup+" "+folder, func(t *testing.T) {
				f := cleanFixture(t)
				f.file("etc/profile.d/x.sh", rootFile)
				f.file(startup, "export XDG_CONFIG_HOME=\"$HOME/"+folder+"\"\n. /etc/profile.d/x.sh\n")
				f.file("home/user/"+folder+"/extra.sh", "export SEAT_API_KEY=x\n")
				var r Report
				within(t, func() { r = newChecker(f).RunAll(nil) })
				hasHit(t, r, rootHit)
				var want Hit
				if folder == "ab" {
					want = Hit{Kind: KindEnv, Path: "/home/user/ab/extra.sh", Detail: "SEAT_API_KEY"}
				} else {
					want = Hit{Kind: KindIncomplete, Path: PathEnvXDG, Detail: "/" + startup}
				}
				hasHit(t, r, want)
				if r.ExitStatus() != ExitAIFinding {
					t.Errorf("exit %d, hits %v", r.ExitStatus(), r.Hits)
				}
			})
		}
	}
}
