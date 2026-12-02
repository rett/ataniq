package hostlayout

import (
	"errors"
	"testing"
)

// TestAdminSocket holds the path of an instance's root admin socket to the
// build's table. The file has no build constraint, so it runs in the release
// build and in the dev build alike.
func TestAdminSocket(t *testing.T) {
	const inst = "0123456789abcdef"

	t.Run("UnderInstanceRun", func(t *testing.T) {
		l := Current()
		got, err := l.AdminSocket(inst)
		if err != nil {
			t.Fatal(err)
		}
		if want := l.InstanceRun + "/" + inst + "/admin.sock"; got != want {
			t.Fatalf("AdminSocket = %q, want %q", got, want)
		}
		switch Mode {
		case "release":
			if got != "/run/ataniq/"+inst+"/admin.sock" {
				t.Fatalf("release AdminSocket = %q", got)
			}
		case "devlaunch":
			if got == production.InstanceRun+"/"+inst+"/admin.sock" || l.InstanceRun == production.InstanceRun {
				t.Fatalf("dev AdminSocket = %q is the production path", got)
			}
		default:
			t.Fatalf("unknown layout mode %q", Mode)
		}
		// Another instance is another path.
		other, err := l.AdminSocket("fedcba9876543210")
		if err != nil || other == got {
			t.Fatalf("another instance: %q, %v", other, err)
		}
	})

	t.Run("RefusesBadInstance", func(t *testing.T) {
		for _, bad := range []string{
			"", "0123456789abcde", "0123456789abcdef0", "0123456789ABCDEF", "0123456789abcdeF",
			"01234567/9abcdef", "0123456789abcd..", "..", "../0123456789abc", "0123456789abcdeg",
			"0123456789abcde\n", " 123456789abcdef",
		} {
			got, err := Current().AdminSocket(bad)
			if !errors.Is(err, ErrInvalid) || got != "" {
				t.Errorf("AdminSocket(%q) = %q, %v; want ErrInvalid", bad, got, err)
			}
		}
	})
}
