//go:build linux && !ataniq_canary && !ataniq_devlaunch

package main

// guardListFlags are the flags of go list for this build: none.
var guardListFlags []string

// localRepoDeps are the packages of this repository that local mode
// (local_linux.go) adds. Only the release build has them. The start sequence,
// the profile and the checks are on the shared list already.
var localRepoDeps = []string{
	"ataniq/internal/localagent",                // local mode takes the agent's folders, inputs, client and profile from its name through it, and it judges the user's folder.
	"ataniq/internal/holderctl",                 // localagent opens its lock file through it; the holder calls nothing of it.
	"ataniq/internal/leadsandbox/seccompfilter", // localagent compares the agent's filter file with the bytes that Ataniq builds.
}

// guardRepoDeps is the dependency list for the release build, which has
// neither the canary tag nor the dev launch tag.
func guardRepoDeps() []string {
	return append(append([]string(nil), scratchRepoDeps...), localRepoDeps...)
}
