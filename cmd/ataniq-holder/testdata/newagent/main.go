// Command newagent makes the agent NAME for the tests of local mode and prints
// it as JSON. The tests link it with the pin of a stand-in for the client.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"ataniq/internal/localagent"
)

func main() {
	if err := run(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(name, bwrap, probe string) error {
	s, err := localagent.Open(os.Getenv)
	if err != nil {
		return err
	}
	if _, err := s.New(name, "", localagent.Tools{Bwrap: bwrap, Probe: probe}); err != nil {
		return err
	}
	a, err := s.Load(name)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(a)
}
