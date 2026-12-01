// Command fixture is the small program the buildtags tests build with each
// tag and with the mark (see package buildtagstest). It prints a text the
// build may set and the length of the mark, so that it links the package and
// keeps both live.
package main

import (
	"fmt"

	"ataniq/internal/buildtags"
)

// mark is set by the tests' build with -ldflags=-X.
var mark string

func main() {
	fmt.Println(mark, len(buildtags.Mark()))
}
