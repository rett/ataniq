package pushrequest

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"time"

	"ataniq/internal/intake/strictjson"
)

// This file reads the two records that a person writes: the record of a
// review, and the owner's file of accepted contents. docs/push-request.md says
// who writes which.

// reviewsName is the folder of the review records in the journal folder.
const reviewsName = "reviews"

// review is the record that a review of a feature was made.
type review struct {
	Version int `json:"version"`
	// Old and Head are the two commits between which the change was read.
	Old  string `json:"old"`
	Head string `json:"head"`
	// New is the merge commit that was read, with its message.
	New string `json:"new"`
	// Verdict is reviewAccepts, or the merge does not go on.
	Verdict string `json:"verdict"`
	// Reviewer is a short plain name of who made the review.
	Reviewer string `json:"reviewer"`
	// HighOpen counts the findings of high weight that are still open.
	HighOpen int    `json:"high_open"`
	Date     string `json:"date"`
}

var reviewShape = strictjson.Shape{
	Keys:     map[string][]string{"": {"version", "old", "head", "new", "verdict", "reviewer", "high_open", "date"}},
	MaxDepth: 1,
}

const reviewAccepts = "accept"

var reviewerForm = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// checkReview is check k: a record for exactly this merge exists, it accepts
// it, and nothing of high weight is open. Its name is OLD-HEAD.json. Another
// merge commit of the same two can have another message, which no other check
// reads, so the record names the commit too.
func checkReview(journalDir string, m Request) error {
	data, err := readOwn(filepath.Join(journalDir, reviewsName, m.Old+"-"+m.Head+".json"), 4<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return refuse(ReviewOpen, "no-record")
	}
	var r review
	if err == nil {
		err = reviewShape.Decode(data, &r)
	}
	switch {
	case err != nil || r.Version != 1 || r.Old != m.Old || r.Head != m.Head || !isCommitID(r.New) ||
		!reviewerForm.MatchString(r.Reviewer) || r.HighOpen < 0 || !validDate(r.Date):
		return refuse(ReviewOpen, "bad-record")
	case r.New != m.New:
		return refuse(ReviewOpen, "other-merge")
	case r.Verdict != reviewAccepts:
		return refuse(ReviewOpen, "not-accepted")
	case r.HighOpen != 0:
		return refuse(ReviewOpen, "high-open")
	}
	return nil
}

func validDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

// acceptance is the owner's file of accepted contents.
type acceptance struct {
	Accepted []struct {
		Path string `json:"path"`
		Blob string `json:"blob"`
		Date string `json:"date"`
	} `json:"accepted"`
}

var acceptanceShape = strictjson.Shape{
	Keys:     map[string][]string{"": {"accepted"}, "accepted[]": {"path", "blob", "date"}},
	MaxDepth: 3,
}

// readAcceptance returns the accepted blob ids of each path. A missing file
// accepts nothing; a file that cannot be read as one is an error, and nothing
// goes on.
func readAcceptance(path string) (map[string][]string, error) {
	data, err := readOwn(path, 1<<20)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var a acceptance
	if err == nil {
		err = acceptanceShape.Decode(data, &a)
	}
	if err != nil {
		return nil, fmt.Errorf("the acceptance file: %w", err)
	}
	ids := map[string][]string{}
	for _, e := range a.Accepted {
		if !treeForm.MatchString(e.Path) || !isCommitID(e.Blob) || !validDate(e.Date) {
			return nil, errors.New("the acceptance file: an entry is not a plain path, a full blob id and a date")
		}
		ids[e.Path] = append(ids[e.Path], e.Blob)
	}
	return ids, nil
}
