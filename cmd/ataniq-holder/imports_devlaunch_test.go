//go:build linux && ataniq_devlaunch

package main

// guardListFlags are the flags of go list for this build: the dev launch tag.
var guardListFlags = []string{"-tags", "ataniq_devlaunch"}

// devLaunchRepoDeps are the packages of this repository that the dev launch
// build adds to the release dependencies. None yet: the dev launch build's own
// files import only packages that the release build has too.
var devLaunchRepoDeps = []string{}

// guardRepoDeps combines the release dependencies with the additions of the
// dev launch build.
func guardRepoDeps() []string {
	return append(append([]string(nil), scratchRepoDeps...), devLaunchRepoDeps...)
}
