package pushrequest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ataniq/internal/exchange/boundedexec"
	"ataniq/internal/intake"
	"ataniq/internal/intake/strictjson"
)

const (
	scanTimeout = 15 * time.Minute
	maxReport   = 4 << 20
)

// scan is check e. It writes everything that a push of id would publish into
// one file and gives it to both scanners: the branch name, every new commit
// object as it is stored (the message, the names and the addresses), every path
// that a new commit touches, and every new file, also one that a later commit
// removes again. New is what the commits of known do not hold.
func (s *session) scan(ctx context.Context, branch, id string, known ...string) error {
	commits, err := s.w.newCommits(ctx, id, known...)
	if err != nil {
		return err
	}
	name := filepath.Join(s.w.dir, "material")
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		f.Close()
		os.Remove(name)
	}()
	if err := s.material(ctx, f, branch, id, commits, known); err != nil {
		var ge *gitError
		if errors.As(err, &ge) && errors.Is(ge.why, boundedexec.ErrOutputLimit) {
			return refuse(ScanRefused, scanTooMuch)
		}
		return err
	}
	for _, c := range []struct {
		Scanner
		found, broke string
	}{{s.p.s.SecretScan, scanSecret, scanSecretBroke}, {s.p.s.NameScan, scanName, scanNameBroke}} {
		n, err := runScanner(ctx, c.Scanner, f)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return refuse(ScanRefused, c.broke)
		}
		if n > 0 {
			return refuse(ScanRefused, c.found)
		}
	}
	return nil
}

func (s *session) material(ctx context.Context, f *os.File, branch, id string, commits, known []string) error {
	raw, err := s.commitObjects(ctx, commits)
	if err != nil {
		return err
	}
	paths, err := s.w.changedPaths(ctx, commits)
	if err != nil {
		return err
	}
	head := "branch " + branch + "\n"
	for _, part := range []string{head, string(raw), strings.Join(paths, "\n"), "\n"} {
		if _, err := io.WriteString(f, part); err != nil {
			return err
		}
	}
	blobs, err := s.w.newBlobs(ctx, id, known...)
	if err != nil || len(blobs) == 0 {
		return err
	}
	_, err = s.w.run(ctx, strings.NewReader(strings.Join(blobs, "\n")+"\n"), maxMaterial, f, "cat-file", "--batch")
	return err
}

// commitObjects returns the raw objects of the commits, each after a line with
// its id, and refuses a commit whose text a scanner would read wrongly.
func (s *session) commitObjects(ctx context.Context, commits []string) ([]byte, error) {
	objs, err := s.w.objects(ctx, commits)
	if err != nil || len(objs) == 0 {
		return nil, err
	}
	total := int64(0)
	for _, o := range objs {
		total += o.size + 128
	}
	if total > maxCommitBytes {
		return nil, refuse(ScanRefused, scanTooMuch)
	}
	out, err := s.w.run(ctx, strings.NewReader(strings.Join(commits, "\n")+"\n"), total, nil, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	rest := out
	for i, id := range commits {
		body, ok := bytes.CutPrefix(rest, fmt.Appendf(nil, "%s commit %d\n", id, objs[i].size))
		if !ok || int64(len(body)) <= objs[i].size {
			return nil, errOutput
		}
		if _, err := intake.ParseCommit(id, body[:objs[i].size]); err != nil {
			// The one thing it refuses besides an encoding is an object that is
			// too long or not in git's form, which no scanner reads for sure.
			return nil, refuse(ScanRefused, scanEncoding)
		}
		rest = body[objs[i].size+1:]
	}
	return out, nil
}

// runScanner gives the file to one scanner on standard input and returns the
// number of its findings. An error means that the scanner gave no result that
// can be trusted: it did not start, did not end with status 0, did not read
// everything, or printed something other than its form. What it printed is
// never shown, because a report can hold the secret that it found.
func runScanner(ctx context.Context, sc Scanner, f *os.File) (int, error) {
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	res, runErr := boundedexec.Run(ctx, boundedexec.Cmd{
		Argv: sc.Command, Stdin: f, Timeout: scanTimeout, MaxStdout: maxReport, MaxStderr: maxStderr,
		Env: []string{"HOME=/dev/null", "LC_ALL=C", "PATH=/usr/bin:/bin"},
	})
	var exit *boundedexec.ExitError
	if runErr != nil && !errors.As(runErr, &exit) {
		return 0, errors.New("the scanner did not run to its end")
	}
	n, err := findings(sc.Report, res.Stdout)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		return n, nil
	}
	if runErr != nil {
		return 0, errors.New("the scanner failed")
	}
	// The scanner had this very file, so its place in the file says how much of
	// it was read.
	if at, err := f.Seek(0, io.SeekCurrent); err != nil || at != size {
		return 0, errors.New("the scanner did not read everything")
	}
	return 0, nil
}

// findings reads the report of a scanner.
func findings(form string, out []byte) (int, error) {
	bad := errors.New("the scanner's report is not in its form")
	if form == reportFindings {
		var r struct {
			Findings *int `json:"findings"`
		}
		shape := strictjson.Shape{Keys: map[string][]string{"": {"findings"}}, MaxDepth: 1}
		if err := shape.Decode(out, &r); err != nil || *r.Findings < 0 {
			return 0, bad
		}
		return *r.Findings, nil
	}
	var list []json.RawMessage
	if err := json.Unmarshal(out, &list); err != nil || list == nil {
		return 0, bad
	}
	return len(list), nil
}
