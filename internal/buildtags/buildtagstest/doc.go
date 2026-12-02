// Package buildtagstest is test support for the packages that test a reader
// of build tags against real executables: it builds the fixture program of
// internal/buildtags/testdata/fixture once per test process, in each variant
// the checks of a release need. Only _test.go files import it.
package buildtagstest
