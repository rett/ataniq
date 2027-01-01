// Command deadproxy stands in the place of ataniq-egress in one case of the
// end-to-end test: its socket is there, and no host is reached through it. It
// refuses every request in the right form. So the start goes on to the checks
// inside the sandbox, which ask for the provider too.
package main

import (
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"time"

	"ataniq/internal/leadsandbox/sandboxnet"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("give two arguments, the agent's name and the digest of its access")
	}
	policy, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		log.Fatal(err)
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
		conn.SetDeadline(time.Now().Add(time.Second))
		if _, err := sandboxnet.ReadProxyHead(conn, 4096); err == nil {
			io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\nAtaniq-Egress: "+policy.EgressSignature()+"\r\n\r\n")
		}
		conn.Close()
	}
}
