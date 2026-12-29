package review

import (
	"encoding/hex"
	"testing"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

func sample() ports.Review {
	basis := ports.Basis{AgentActive: true, Epoch: 1, OwnerID: uuid.New(), PolicyRevision: 2, IntegrationRevision: 1}
	return ports.Review{State: model.ApprovalPending, Version: 1, Bound: basis, Current: basis}
}

func TestLapse(t *testing.T) {
	cases := map[string]struct {
		change func(*ports.Review)
		want   Cause
	}{
		"unchanged":            {func(*ports.Review) {}, ""},
		"overdue":              {func(r *ports.Review) { r.Overdue = true }, Overdue},
		"overdue and disabled": {func(r *ports.Review) { r.Overdue, r.Current.AgentActive = true, false }, Overdue},
		"disabled":             {func(r *ports.Review) { r.Current.AgentActive = false }, AgentChanged},
		"rotated":              {func(r *ports.Review) { r.Current.Epoch++ }, AgentChanged},
		"new owner":            {func(r *ports.Review) { r.Current.OwnerID = uuid.New() }, OwnerChanged},
		"new policy":           {func(r *ports.Review) { r.Current.PolicyRevision++ }, PolicyChanged},
		"older policy":         {func(r *ports.Review) { r.Current.PolicyRevision-- }, PolicyChanged},
		"voter still stands":   {func(r *ports.Review) { r.ReviewerID, r.VoteStands = new(uuid.New()), true }, ""},
		"voter was revoked":    {func(r *ports.Review) { r.ReviewerID = new(uuid.New()) }, ReviewerChanged},
		"new integration":      {func(r *ports.Review) { r.Current.IntegrationRevision++ }, IntegrationChanged},
	}
	for name, c := range cases {
		r := sample()
		c.change(&r)
		got := Lapse(r)
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if end := got.End(); got != "" && (end.Approval == model.ApprovalExpired) != (got == Overdue) {
			t.Errorf("%s ends as %+v", name, end)
		}
	}
}

func TestIneligible(t *testing.T) {
	r := sample()
	publisher := uuid.New()
	r.PublisherID = &publisher
	next := uuid.New()
	r.Current.OwnerID = next
	other := uuid.New()
	for name, c := range map[string]struct {
		voter Voter
		want  model.Reason
	}{
		"reviewer":              {Voter{other, true, []string{"reviewer", "analyst"}}, ""},
		"inactive":              {Voter{other, false, []string{"reviewer"}}, model.ReasonForbidden},
		"no role":               {Voter{other, true, nil}, model.ReasonForbidden},
		"analyst":               {Voter{other, true, []string{"analyst"}}, model.ReasonForbidden},
		"operator":              {Voter{other, true, []string{"operator"}}, OperatorCannotReview},
		"operator and reviewer": {Voter{other, true, []string{"reviewer", "operator"}}, OperatorCannotReview},
		"owner at request time": {Voter{r.Bound.OwnerID, true, []string{"reviewer"}}, OwnerCannotReview},
		"owner now":             {Voter{next, true, []string{"reviewer"}}, OwnerCannotReview},
		"publisher":             {Voter{publisher, true, []string{"reviewer"}}, PublisherCannotReview},
	} {
		if got := Ineligible(c.voter, r); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestVote(t *testing.T) {
	for _, c := range []struct {
		vote, reason string
		want         model.ApprovalState
	}{
		{"approve", "matches_ticket", model.ApprovalApproved}, {"approve", "verified_with_requester", model.ApprovalApproved},
		{"reject", "wrong_target", model.ApprovalRejected}, {"reject", "suspicious_request", model.ApprovalRejected},
		{"approve", "wrong_target", ""}, {"reject", "matches_ticket", ""}, {"", "", ""}, {"Approve", "matches_ticket", ""}, {"approve", "", ""},
	} {
		if got, ok := Vote(c.vote, c.reason); got != c.want || ok != (c.want != "") {
			t.Errorf("%s/%s: %q %v", c.vote, c.reason, got, ok)
		}
	}
}

func TestBindingCoversEverything(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	base := func() Binding {
		return Binding{TenantID: uuid.MustParse("11111111-1111-4111-8111-111111111111"), CallID: uuid.MustParse("22222222-2222-4222-8222-222222222222"),
			AgentID: uuid.MustParse("33333333-3333-4333-8333-333333333333"), OwnerID: uuid.MustParse("44444444-4444-4444-8444-444444444444"), CredentialEpoch: 1,
			IntegrationID: uuid.MustParse("55555555-5555-4555-8555-555555555555"), IntegrationRevision: 1, CatalogDigest: "sha256:a", Tool: "incident.close", PolicyRevision: 2,
			Arguments: map[string]any{"incident_id": "INC-1", "expected_version": 7, "resolution": "resolved"}}
	}
	seal, err := base().Seal(key)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := base().Matches(key, seal); !ok || err != nil {
		t.Fatal("the same binding does not match")
	}
	// Captured from v1 with the same synthetic key and base fields.
	legacy, err := hex.DecodeString("da0deda53e18200423354b37f35a72712983bdd85dc52ed66f204f2dcefbbd1d")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := base().Matches(key, legacy); ok || err != nil {
		t.Fatal("a legacy grant must lapse on resume")
	}
	for name, change := range map[string]func(*Binding){
		"connector":       func(b *Binding) { b.Connector = "tickets@1" },
		"destination":     func(b *Binding) { b.TargetRef = "alternate" },
		"read reference":  func(b *Binding) { b.ReadCredentialRef = "reader" },
		"write reference": func(b *Binding) { b.WriteCredentialRef = "closer" },
		"tenant":          func(b *Binding) { b.TenantID = uuid.New() }, "call": func(b *Binding) { b.CallID = uuid.New() }, "agent": func(b *Binding) { b.AgentID = uuid.New() },
		"owner": func(b *Binding) { b.OwnerID = uuid.New() }, "epoch": func(b *Binding) { b.CredentialEpoch++ }, "integration": func(b *Binding) { b.IntegrationID = uuid.New() },
		"integration revision": func(b *Binding) { b.IntegrationRevision++ }, "catalog": func(b *Binding) { b.CatalogDigest = "sha256:b" }, "tool": func(b *Binding) { b.Tool = "incident.get" },
		"policy": func(b *Binding) { b.PolicyRevision++ }, "resource": func(b *Binding) { b.Arguments["incident_id"] = "INC-2" },
		"version": func(b *Binding) { b.Arguments["expected_version"] = 8 }, "resolution": func(b *Binding) { b.Arguments["resolution"] = "duplicate" },
		"extra argument": func(b *Binding) { b.Arguments["force"] = true },
	} {
		b := base()
		change(&b)
		if ok, _ := b.Matches(key, seal); ok {
			t.Errorf("a changed %s still matches", name)
		}
	}
	if ok, _ := base().Matches([]byte("another key another key another "), seal); ok {
		t.Error("another key matches")
	}
}
