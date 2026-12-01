package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"ataniq/internal/activation"
	"ataniq/internal/leaddaemon"
)

// This file is the owner's read-only command of the managed activation
// record: activation check, which reads the installed record and prints one
// line the owner compares with the hash noted when signing. It writes no
// file, takes no lock, opens no socket and starts nothing.

const activationUsage = `ataniqd activation check`

// The exit codes of activation check beyond 0 (a valid record) and 2 (usage).
const (
	exitActivationOff     = 3
	exitActivationInvalid = 4
)

// activationReader is the reader of the installed record: the seam of app, or
// the production reader, which is activation.Load and nothing else.
func (a *app) activationReader() func() activation.State {
	if a.loadActivation != nil {
		return a.loadActivation
	}
	return activation.Load
}

// activationCmd runs "ataniqd activation check".
func (a *app) activationCmd(args []string) int {
	if len(args) > 0 && args[0] == "check" {
		return a.activationCheck(args[1:])
	}
	fmt.Fprintln(a.stderr, "usage:", activationUsage)
	return leaddaemon.ExitUsage
}

// activationCheck runs "ataniqd activation check": it reads the installed
// record once and prints one line.
func (a *app) activationCheck(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(a.stderr, "usage:", activationUsage)
		return leaddaemon.ExitUsage
	}
	line, code := activationLine(a.activationReader()())
	fmt.Fprintln(a.stdout, line)
	return code
}

// activationLine is what activation check prints for st, and its exit code.
// Only a complete Valid state prints ok: its sha256 is the hash of the
// record's file bytes, which Encode of the verified record makes again (the
// reader proved the file equal to them), never of a re-read of the file.
func activationLine(st activation.State) (string, int) {
	switch st.Status {
	case activation.Valid:
		if st.Verified == nil {
			return invalidLine("the reader returned no verified record")
		}
		file, err := activation.Encode(st.Verified.Record)
		if err != nil {
			return invalidLine(err.Error())
		}
		words, err := digestWords(st.Verified.Digest)
		if err != nil {
			return invalidLine(err.Error())
		}
		return fmt.Sprintf("activation ok epoch %d sha256 %x digest %s",
			st.Verified.Record.ActivationEpoch, sha256.Sum256(file), words), leaddaemon.ExitOK
	case activation.Off:
		return "activation off reason absent", exitActivationOff
	}
	detail := "no reason given"
	if st.Reason != nil {
		detail = st.Reason.Detail
		if detail == "" {
			detail = string(st.Reason.Reason)
		}
	}
	return invalidLine(detail)
}

func invalidLine(detail string) (string, int) {
	return "activation invalid reason " + leaddaemon.SafeText(detail), exitActivationInvalid
}

// digestWordCount is the number of words of the digest, as of the seat
// fingerprint.
const digestWordCount = 8

// digestWords is the activation digest as the owner reads it: the words of the
// seat's word list for the first eight bytes of the digest, lower case, one
// space apart, the rule of the seat fingerprint.
func digestWords(digest string) (string, error) {
	b, err := hex.DecodeString(digest)
	if err != nil || len(b) != sha256.Size || hex.EncodeToString(b) != digest {
		return "", errors.New("the activation digest is not 64 lower hex")
	}
	words := make([]string, digestWordCount)
	for i := range words {
		words[i] = strings.ToLower(digestWordList[b[i]])
	}
	return strings.Join(words, " "), nil
}

// digestWordList is the seat fingerprint's 256 words (seatpair.WordList), the
// word of byte b at index b. It is a copy: no file of this command that is
// built without the owner channel's tag may import a package under
// internal/approval (owner_imports_test.go), so the command cannot read the
// list from seatpair. TestActivationCmd/DigestWordsRule holds the copy equal
// to the list of seatpair's source, word for word.
var digestWordList = [256]string{
	"acorn", "almond", "anchor", "anvil", "apple", "arrow", "aspen", "atlas",
	"aurora", "badge", "baker", "bamboo", "banjo", "banner", "barley", "barn",
	"basil", "basket", "beach", "beaver", "beetle", "bell", "berry", "birch",
	"bison", "blade", "boat", "bottle", "breeze", "brick", "bridge", "bronze",
	"brook", "bubble", "bucket", "cabin", "cactus", "camel", "candle",
	"canoe", "canyon", "carpet", "cashew", "castle", "cavern", "cedar",
	"celery", "cello", "chair", "chalk", "cherry", "chisel", "citrus",
	"cliff", "clock", "cloud", "clover", "coast", "cobalt", "cocoa", "comet",
	"condor", "copper", "coral", "cotton", "cougar", "crane", "crayon",
	"creek", "daisy", "delta", "desert", "dragon", "drift", "dune", "dusk",
	"eagle", "easel", "elbow", "ember", "fabric", "falcon", "fern", "fiddle",
	"field", "finch", "flame", "flask", "fleet", "flint", "flute", "forest",
	"fossil", "frost", "fudge", "galaxy", "garden", "garlic", "gecko",
	"geyser", "globe", "goblet", "gopher", "gravel", "guitar", "harbor",
	"harp", "hawk", "hazel", "hedge", "heron", "hippo", "honey", "horse",
	"iguana", "island", "ivory", "jacket", "jaguar", "jester", "jigsaw",
	"jungle", "kayak", "kettle", "kite", "kiwi", "koala", "ladder", "lagoon",
	"lake", "lark", "latte", "leaf", "lemon", "lentil", "lily", "lizard",
	"llama", "lotus", "magnet", "magpie", "mallet", "mango", "maple",
	"marble", "marsh", "mason", "meadow", "mint", "mirror", "mocha", "monkey",
	"moose", "mosaic", "nectar", "needle", "nickel", "nugget", "nutmeg",
	"oasis", "ocean", "olive", "onion", "onyx", "opal", "orange", "orbit",
	"orchid", "otter", "oyster", "paddle", "pagoda", "palm", "panda",
	"pebble", "pencil", "pepper", "petal", "piano", "pickle", "pigeon",
	"pine", "pixel", "planet", "plaza", "plum", "pond", "poppy", "prism",
	"pulley", "puma", "puzzle", "quail", "quartz", "quiver", "rabbit",
	"radish", "ranch", "raven", "reef", "rhino", "ribbon", "ripple", "river",
	"robin", "rocket", "ruby", "rudder", "sailor", "salmon", "sand", "scarf",
	"sesame", "shadow", "shark", "sheep", "shovel", "silver", "skate",
	"snail", "sponge", "sprout", "spruce", "squid", "stamp", "summit",
	"sunset", "swan", "tackle", "tiger", "timber", "tomato", "torch", "tower",
	"trail", "trout", "tulip", "tundra", "tunnel", "turtle", "valley",
	"vault", "velvet", "violet", "wagon", "walnut", "walrus", "whale",
	"wheat", "whisk", "window", "winter", "wolf", "yogurt", "zebra", "zipper",
}
