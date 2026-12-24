//go:build linux

package intake

import (
	"context"
	"errors"
	"strings"
	"testing"

	"ataniq/internal/intake/execconfig"
	"ataniq/internal/intake/verify"
)

// samplePolicyDigest stands for the digest of a project's policy.
var samplePolicyDigest = strings.Repeat("e", 64)

// policyRig is a rig whose lead branch holds the paths given, and the review
// of it under a policy: the list docsOnly and the strict review.
func policyRig(t *testing.T, paths ...string) (*rig, *Review) {
	t.Helper()
	s := newScene(t)
	for _, p := range paths {
		s.put(p, "text\n")
	}
	s.commit("work\n")
	s.finish()
	return newRig(t, s), s.inspectWith(docsOnly, samplePolicyDigest, true, execconfig.Set{})
}

// policyReq is the request for the review under the policy, signed with the
// paths given and no others.
func (g *rig) policyReq(r *Review, form string, paths ...string) IntegrateRequest {
	req := g.req(r)
	req.Review = Request{BaseRef: upstreamRef, TipRef: leadRef, Ordinary: docsOnly, OrdinaryID: samplePolicyDigest, Strict: true}
	req.SignOff.Paths = paths
	req.Form, req.PolicyDigest, req.PlanDigest = form, samplePolicyDigest, verify.PlanDigest(testGates)
	return req
}

// TestIntegrateOrdinaryFormHoldsTheReview: the ordinary form refuses a review
// that is not strict, a sign-off that names a path and a review that flags
// one, signed or not, and moves nothing. The owner's form moves the same
// flagged change with the path signed.
func TestIntegrateOrdinaryFormHoldsTheReview(t *testing.T) {
	g, r := policyRig(t, "docs/a.md")
	g.record(nil)
	if len(r.Flagged) != 0 {
		t.Fatalf("an ordinary change has flags %+v", r.Flagged)
	}
	loose := g.policyReq(r, FormOrdinary)
	loose.Review.Strict = false
	loose.SignOff.Digest = g.inspectWith(docsOnly, samplePolicyDigest, false, execconfig.Set{}).Digest()
	if err := g.refuse("a review that is not strict", loose); !errors.Is(err, ErrNotOrdinary) {
		t.Errorf("a review that is not strict: %v, want ErrNotOrdinary", err)
	}
	if err := g.refuse("a signed path", g.policyReq(r, FormOrdinary, "docs/a.md")); !errors.Is(err, ErrNotOrdinary) {
		t.Errorf("a signed path: %v, want ErrNotOrdinary", err)
	}

	g, r = policyRig(t, "docs/a.md", "src/off.go", "src/off2.go")
	g.record(nil)
	if len(r.Flagged) != 2 {
		t.Fatalf("flags %+v, want two", r.Flagged)
	}
	err := g.refuse("flagged paths", g.policyReq(r, FormOrdinary))
	if !errors.Is(err, ErrNotOrdinary) || !strings.Contains(err.Error(), "2 flag(s)") {
		t.Errorf("flagged paths: %v, want ErrNotOrdinary with the count", err)
	}
	if err := g.refuse("flagged and signed paths", g.policyReq(r, FormOrdinary, "src/off.go", "src/off2.go")); !errors.Is(err, ErrNotOrdinary) {
		t.Errorf("flagged and signed paths: %v, want ErrNotOrdinary", err)
	}
	rec, err := Integrate(context.Background(), g.source(), g.policyReq(r, FormOwner, "src/off.go", "src/off2.go"))
	if err != nil {
		t.Fatalf("the owner's form: %v", err)
	}
	if rec.Form != FormOwner || len(rec.SignedPaths) != 2 || g.id(upstreamRef) != g.tip {
		t.Errorf("the owner's form: record %+v, target at %s", rec, g.id(upstreamRef))
	}
}
