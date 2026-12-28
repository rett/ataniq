package pushrequest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// The work folders stand in a folder of their own in the journal folder. The
// place does not change with the environment, so each start finds what an
// earlier one left, nobody else can write there, and the lock of the journal
// covers it.
const (
	worksName  = "work"
	workPrefix = "ataniq-push-"
)

// workForm is the form of the names that os.MkdirTemp makes from workPrefix.
var workForm = regexp.MustCompile(`^` + workPrefix + `[0-9]{1,10}$`)

// worksFolder returns the folder of the work folders and makes it when it is
// missing.
func worksFolder(journal string) (string, error) {
	dir := filepath.Join(journal, worksName)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("the folder of the work folders: %w", err)
	}
	return dir, checkOwnFolder("the folder of the work folders", dir)
}

// makeWorkDir makes a new work folder and locks it for as long as this start
// lives: Check does not hold the lock of the journal, so another start could
// take its folder for one that was left.
func makeWorkDir(journal string) (dir string, unlock func(), err error) {
	works, err := worksFolder(journal)
	if err != nil {
		return "", nil, err
	}
	for range 10 {
		if dir, err = os.MkdirTemp(works, workPrefix); err != nil {
			break
		}
		if unlock, err = lockWorkDir(dir); err == nil {
			return dir, unlock, nil
		}
		// Another start may have taken it between the two steps.
		if !errors.Is(err, errBusy) && !errors.Is(err, fs.ErrNotExist) {
			os.Remove(dir)
			break
		}
	}
	return "", nil, fmt.Errorf("the work folder: %w", err)
}

// removeLeft removes the work folders that earlier starts left when they were
// killed: they hold commits that are not public yet. The caller holds the lock
// of the journal. It takes only what makeWorkDir makes, by its name, owner and
// mode, and nothing that a start which still lives has locked.
func removeLeft(journal string) error {
	works, err := worksFolder(journal)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(works)
	if err != nil {
		return fmt.Errorf("the folder of the work folders: %w", err)
	}
	for _, e := range entries {
		dir := filepath.Join(works, e.Name())
		if !workForm.MatchString(e.Name()) || checkOwnFolder("", dir) != nil {
			continue
		}
		unlock, err := lockWorkDir(dir)
		if errors.Is(err, errBusy) || errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			err = os.RemoveAll(dir)
			unlock()
		}
		if err != nil {
			return fmt.Errorf("a work folder that an earlier start left: %w", err)
		}
	}
	return nil
}
