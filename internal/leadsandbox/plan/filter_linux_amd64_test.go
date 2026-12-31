package plan

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"ataniq/internal/leadsandbox/seccompfilter"
)

// The filter has one platform, so this file has it too.
func TestFilterDigestIsTheFilters(t *testing.T) {
	b, err := seccompfilter.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != FilterSHA256 {
		t.Errorf("the filter's digest is %s, FilterSHA256 is %s", got, FilterSHA256)
	}
}
