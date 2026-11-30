package homegate

import (
	"os"

	"ataniq/internal/instanceid"
)

// InstanceSigner signs with the instance key of a pinned state root, through
// instanceid.Sign: the key is read for each signature and cleared before the
// call returns, so the daemon never holds it. Pair it with the public key of
// instanceid.LoadPublicRoot in [Identity].
func InstanceSigner(root *os.File) Signer {
	return SignerFunc(func(namespace string, msg []byte) (string, error) {
		return instanceid.Sign(root, namespace, msg)
	})
}
