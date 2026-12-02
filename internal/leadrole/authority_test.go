package leadrole

import "testing"

func TestAuthorityTagEnv(t *testing.T) {
	if AuthorityTagEnv != "ATANIQ_AUTHORITY_TAG" {
		t.Fatalf("AuthorityTagEnv = %q", AuthorityTagEnv)
	}
	if AuthorityTagEnv == "" || AuthorityTagEnv[0] >= '0' && AuthorityTagEnv[0] <= '9' {
		t.Fatalf("AuthorityTagEnv %q is empty or starts with a digit", AuthorityTagEnv)
	}
	for i := 0; i < len(AuthorityTagEnv); i++ {
		c := AuthorityTagEnv[i]
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			t.Fatalf("AuthorityTagEnv %q holds %q, not an upper-case letter, digit or _", AuthorityTagEnv, c)
		}
	}
}
