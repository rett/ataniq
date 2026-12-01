package enrollment

import (
	"errors"
	"path/filepath"

	"ataniq/internal/checkpoint"
)

// ReadLaunchHead reads the launch log's head file in the installation binding
// directory, with the trust checks the store makes of it, and parses it. It
// takes no lock, writes nothing and never opens the state root: the home's
// pins command reads the log's ID from it while the store may be open in
// another process. found is false when there is no head file, which is a home
// that has not opened its launch log yet. A head file that is not exactly what
// the store writes is a LaunchLogFork refusal.
func ReadLaunchHead(bindingDir string) (head checkpoint.LaunchHead, found bool, err error) {
	if !filepath.IsAbs(bindingDir) || bindingDir != filepath.Clean(bindingDir) || bindingDir == "/" {
		return head, false, refuse(Insecure, errors.New("the binding directory must be absolute and clean"))
	}
	dir, err := documentParent(filepath.Join(bindingDir, launchHeadName))
	if err != nil {
		return head, false, err
	}
	raw, found, err := dir.readLaunchHeadFile()
	if closeErr := dir.close(); err == nil {
		err = closeErr
	}
	if err != nil || !found {
		return checkpoint.LaunchHead{}, false, err
	}
	head, ok := parseLaunchHead(raw)
	if !ok {
		return checkpoint.LaunchHead{}, false, refuse(LaunchLogFork, errors.New("the head file is not a head file"))
	}
	return head, true, nil
}
