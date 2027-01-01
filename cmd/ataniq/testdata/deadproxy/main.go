// Command deadproxy stands in the place of ataniq-egress in one case of the
// end-to-end test: its socket is there, and nothing behind it ever answers.
package main

import (
	"log"
	"net"
	"os"
	"path/filepath"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("give one argument, the agent's name")
	}
	ln, err := net.Listen("unix", filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "ataniq/egress", os.Args[1], "egress.sock"))
	if err != nil {
		log.Fatal(err)
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		conn.Close()
	}
}
