package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"ataniq/internal/approval/record"
)

const journalCheckUsage = "Usage: ataniq-seat journal-check --seat-journal DIR [--card-sha256 HEX]\n" +
	"Reads the seat journal in DIR, an absolute folder, and changes nothing: it takes no lock and cuts no torn tail. " +
	"It prints the record count, the approve, deny and act counts, the decisions with no outcome, whether the file ends in a torn tail, and \"chain ok\". " +
	"With --card-sha256 (64 lower-case hex digits) it prints each decision on that card digest. " +
	"Exit 0 when the journal is whole, 1 when it is damaged or no decision has the digest, 2 for usage."

// journalCheck is the subcommand journal-check: a read-only look at the seat
// journal, for the owner to compare a start card's digest with the home's
// launch record. It never prints the bytes of a card or a credential id.
func journalCheck(args []string, out, errout io.Writer) int {
	fs := flag.NewFlagSet("ataniq-seat journal-check", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("seat-journal", "", "absolute folder of the seat journal")
	sha := fs.String("card-sha256", "", "a card digest, to list its decisions")
	fail := func(msg string) int {
		fmt.Fprintf(errout, "ataniq-seat journal-check: %s\n%s", msg, journalCheckUsage+"\n")
		return 2
	}
	if err := fs.Parse(args); err != nil {
		return fail("bad flags")
	}
	if fs.NArg() != 0 {
		return fail("no arguments are taken")
	}
	if *dir == "" || !filepath.IsAbs(*dir) || filepath.Clean(*dir) != *dir {
		return fail("--seat-journal must be an absolute folder path, in its clean form")
	}
	if *sha != "" && !record.IsLowerHex(*sha, 64) {
		return fail("--card-sha256 is not 64 lower-case hexadecimal digits")
	}
	res, err := readJournalOnly(*dir)
	if err != nil {
		var d *damageError
		if errors.As(err, &d) {
			line := ""
			if d.line > 0 {
				line = fmt.Sprintf(" at line %d", d.line)
			}
			fmt.Fprintf(errout, "ataniq-seat journal-check: damaged: %s%s\n", d.why, line)
		} else {
			fmt.Fprintf(errout, "ataniq-seat journal-check: the journal cannot be read\n")
		}
		return 1
	}
	fmt.Fprintf(out, "records: %d\napprove: %d\ndeny: %d\nact: %d\n", res.records, res.approves, res.denies, res.acts)
	if u := res.uncertain(); len(u) == 0 {
		fmt.Fprintf(out, "uncertain: none\n")
	} else {
		strs := make([]string, len(u))
		for i, s := range u {
			strs[i] = fmt.Sprint(s)
		}
		fmt.Fprintf(out, "uncertain: %s\n", strings.Join(strs, " "))
	}
	if res.torn > 0 {
		fmt.Fprintf(out, "torn tail: yes, %d bytes\n", res.torn)
	} else {
		fmt.Fprintf(out, "torn tail: no\n")
	}
	fmt.Fprintf(out, "chain ok\n")
	if *sha == "" {
		return 0
	}
	found := 0
	for _, d := range res.list {
		if d.sha != *sha {
			continue
		}
		found++
		outcome := d.outcome
		if outcome == "" {
			outcome = "none (uncertain)"
		}
		fmt.Fprintf(out, "decision: seq %d at %s gate %s card %s kind %s decision %s outcome %s key %s\n",
			d.seq, d.at, shortGate(d.gate), d.cardID, d.cardKind, d.decision, outcome, d.key)
	}
	if found == 0 {
		fmt.Fprintf(out, "no decision has that card digest\n")
		return 1
	}
	return 0
}

const rollbackUsage = "ataniq-seat check-journal-rollback --seat-journal DIR"

// checkJournalRollback reads the stopped seat's journal without creating
// the marker, repairing the tail or taking the writer's lock.
func checkJournalRollback(args []string, out, errout io.Writer) int {
	if len(args) != 2 || args[0] != "--seat-journal" || !filepath.IsAbs(args[1]) || filepath.Clean(args[1]) != args[1] {
		fmt.Fprintln(errout, "Usage: "+rollbackUsage)
		return 2
	}
	dir := args[1]
	res, err := readJournalOnly(dir)
	if err != nil || res.torn != 0 {
		fmt.Fprintln(errout, "ataniq-seat check-journal-rollback: the journal cannot be read in full")
		return 1
	}
	_, err = os.Lstat(filepath.Join(dir, keyAddMarker))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(errout, "ataniq-seat check-journal-rollback: the marker cannot be checked")
		return 1
	}
	if err == nil || res.keyAddUsed {
		fmt.Fprintln(errout, "refused: legacy-rollback the seat journal holds key-add words")
		return 1
	}
	fmt.Fprintln(out, "journal rollback check passed: no key-add marker or words")
	return 0
}

// shortGate writes a gate's fingerprint as the card draws it: the first 6
// digits and the last 2.
func shortGate(g string) string {
	if len(g) < 12 {
		return g
	}
	return g[:6] + ".." + g[len(g)-2:]
}

// readJournalOnly replays the journal in dir for reading only: the folder and
// the file are opened without following a link, nothing is locked, written or
// cut, and a torn tail is reported, not repaired.
func readJournalOnly(dir string) (*replay, error) {
	dfd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, errOpenFolder
	}
	df := os.NewFile(uintptr(dfd), "folder")
	defer df.Close()
	fd, err := syscall.Openat(dfd, journalFileName, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errOpenFile
	}
	f := os.NewFile(uintptr(fd), "journal")
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil, errOpenFile
	}
	return replayJournal(f, fi.Size(), journalMaxFile, true)
}
