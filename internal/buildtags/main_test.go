package buildtags_test

import (
	"os"
	"testing"

	"ataniq/internal/buildtags/buildtagstest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	buildtagstest.Cleanup()
	os.Exit(code)
}
