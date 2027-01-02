// Command systemctl stands in the place of the real one for the command "ataniq" in
// the end-to-end test, and only for calls about the units that the package installs
// for a user: that user can be the one who runs the test. It says that they are
// there, and writes down who was turned on or off in the file "turned" beside itself.
// It also says that the user's systemd has the HOME of the command, so that the timer
// is the one of the test's agents. Every other call goes to the real program, which
// E2E_SYSTEMCTL names.
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

func main() {
	args := os.Args[1:]
	if slices.Contains(args, "show-environment") {
		fmt.Println("HOME=" + os.Getenv("HOME"))
		return
	}
	i := slices.IndexFunc(args, func(a string) bool {
		return strings.HasPrefix(a, "ataniq-jobs.") || strings.HasPrefix(a, "ataniq-phone.")
	})
	if i < 0 {
		real := os.Getenv("E2E_SYSTEMCTL")
		log.Fatalf("%q: %v", real, unix.Exec(real, os.Args, os.Environ()))
	}
	self, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	record := filepath.Join(filepath.Dir(self), "turned")
	asked := func(word string) bool { return slices.Contains(args, word) }
	switch {
	case asked("--property=LoadState"):
		fmt.Println("loaded")
	case asked("--property=ActiveState"):
		b, _ := os.ReadFile(record) // there is none before the first change
		state := "inactive"
		for line := range strings.Lines(string(b)) {
			switch line {
			case "enable " + args[i] + "\n":
				state = "active"
			case "disable " + args[i] + "\n":
				state = "inactive"
			}
		}
		fmt.Println(state)
	case asked("enable"), asked("disable"):
		verb := "disable"
		if asked("enable") {
			verb = "enable"
		}
		f, err := os.OpenFile(record, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil {
			log.Fatal(err)
		}
		if _, err := fmt.Fprintln(f, verb, args[i]); err != nil {
			log.Fatal(err)
		}
	default:
		log.Fatalf("there is no answer here to %q", args)
	}
}
