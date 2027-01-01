//go:build linux && !amd64

package localagent

func filterBytes() ([]byte, error) {
	return nil, refuse(nil, "Ataniq can lock an agent in on 64-bit x86 machines only")
}
