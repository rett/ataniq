package mailboxserve

import (
	"strings"

	"ataniq/internal/exchange/mailboxwire"
)

// leftoverName is the name under which a file is written before it gets its
// own. Only the delivery that holds the lock makes it, so one that is there
// when a delivery gets the lock was left by one that died.
const leftoverName = ".incoming"

// fileName is what the name of a delivered file says.
type fileName struct {
	number int
	kind   mailboxwire.Kind
	nonce  string
}

// String is the name: NUMBER-KIND-NONCE.txt.
func (n fileName) String() string {
	return mailboxwire.FormatNumber(n.number) + "-" + string(n.kind) + "-" + n.nonce + ".txt"
}

// parseName reads a name that String wrote.
func parseName(s string) (fileName, bool) {
	base, ok := strings.CutSuffix(s, ".txt")
	if !ok {
		return fileName{}, false
	}
	f := strings.Split(base, "-")
	if len(f) != 3 {
		return fileName{}, false
	}
	n := fileName{kind: mailboxwire.Kind(f[1]), nonce: f[2]}
	n.number, ok = mailboxwire.ParseNumber(f[0])
	return n, ok && mailboxwire.ValidKind(n.kind) && mailboxwire.ValidNonce(n.nonce)
}
