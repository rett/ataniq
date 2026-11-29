package main

import (
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"ataniq/internal/instanceid"
	"ataniq/internal/leaddaemon"
)

const identityUsage = "ataniqd identity export [--state-dir DIR]"

// daemonStore is the fixed holder store of the daemon in the home's pin.
const daemonStore = "ataniqd"

// daemonPin is what "identity export" prints: the public identity of this
// daemon's state root, in the form the home's enrollment reads. It has no
// field that could hold a private byte.
type daemonPin struct {
	Version     int    `json:"version"`
	Authority   string `json:"authority"`
	Incarnation string `json:"incarnation"`
	Store       string `json:"store"`
	PublicKey   string `json:"public_key"`
}

// identityCmd runs "ataniqd identity export".
func (a *app) identityCmd(args []string) int {
	if len(args) == 0 || args[0] != "export" {
		fmt.Fprintln(a.stderr, "usage:", identityUsage)
		return leaddaemon.ExitUsage
	}
	var stateDir string
	fs := flag.NewFlagSet("ataniqd identity export", flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	fs.Usage = func() { fmt.Fprintln(a.stderr, "usage:", identityUsage) }
	fs.StringVar(&stateDir, "state-dir", "", "state folder")
	if err := fs.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return leaddaemon.ExitOK
		}
		return leaddaemon.ExitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(a.stderr, "ataniqd identity export: unexpected argument %q\n", leaddaemon.SafeText(fs.Arg(0)))
		fs.Usage()
		return leaddaemon.ExitUsage
	}
	if os.Geteuid() == 0 {
		fmt.Fprintln(a.stderr, "ataniqd identity export: refusing to read the identity as root")
		return leaddaemon.ExitConfig
	}
	if stateDir == "" {
		var err error
		if stateDir, err = leaddaemon.DefaultStateDir(a.getenv); err != nil {
			fmt.Fprintln(a.stderr, "ataniqd identity export:", err)
			return leaddaemon.ExitConfig
		}
	}
	view, err := instanceid.LoadPublic(stateDir)
	if err != nil {
		fmt.Fprintln(a.stderr, "ataniqd identity export:", leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitState
	}
	line, err := json.Marshal(daemonPin{
		Version:     1,
		Authority:   view.Authority,
		Incarnation: view.Incarnation,
		Store:       daemonStore,
		PublicKey:   hex.EncodeToString(view.PublicKey),
	})
	if err == nil {
		_, err = fmt.Fprintf(a.stdout, "%s\n", line)
	}
	if err != nil {
		fmt.Fprintln(a.stderr, "ataniqd identity export:", leaddaemon.SafeText(err.Error()))
		return leaddaemon.ExitFailure
	}
	return leaddaemon.ExitOK
}
