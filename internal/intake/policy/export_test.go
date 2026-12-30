package policy

import "testing"

// wantedOwners returns the owners Load wants of the file and of its folder.
func wantedOwners() (file, folder uint32) { return wantFileOwner, wantFolderOwner }

// setWantedOwners makes Load want other owners of the file and of its folder
// for the rest of the test. It is the only way to reach owners other than
// root, and exists in the tests of this package only.
func setWantedOwners(t *testing.T, file, folder uint32) {
	t.Helper()
	oldFile, oldFolder := wantFileOwner, wantFolderOwner
	wantFileOwner, wantFolderOwner = file, folder
	t.Cleanup(func() { wantFileOwner, wantFolderOwner = oldFile, oldFolder })
}
