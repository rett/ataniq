package ownerchannel

import (
	"context"
	"errors"

	"ataniq/internal/approval/door"
	"ataniq/internal/approval/ownerjournal"
	"ataniq/internal/approval/record"
)

// This file is how the service keeps a card, and the seat credential that
// decides it, to the enrolled control principal they belong to (CF01, slice
// 7). The rules are few and every read, challenge and decision goes through
// them:
//
//   - A card has one principal, the one its request was collected for
//     ([Collected].Principal). It is journaled with the request's count, so it
//     survives a restart and is never taken from what a connection says. A card
//     with no principal is a legacy card, bound to none, the scratch owner
//     channel's.
//   - A connection has one principal ([Source].Principal, or the principal a
//     read is made as), or none: the scratch owner channel. It meets the cards
//     of its principal and no others. The scratch owner channel meets the legacy
//     cards only, so it shows no row, no count and no verb of a managed card.
//   - A seat credential has one principal, the one the owner confirmed its
//     pairing for ([ownerjournal.StoredKey].Principal), fixed for good. A
//     credential logs in, is asked for a challenge and decides for the cards of
//     its own principal only. A legacy credential is bound to none and serves the
//     scratch owner channel only: it is not made a principal's by saying so, the
//     phone is paired again for that principal.
//   - A card or a credential that is not the connection's is answered exactly
//     as one that is not there: the same refusal, the same detail, no count
//     that moves, no notice that is written and no line in the journal that
//     the absent one would not have. So a guess of a card's id tells nothing.

// ErrPrincipal says a principal the caller gave is not of its form
// ([record.ValidPrincipalID], or empty). It is a mistake of the caller, never
// of a seat, and is answered as a failure and never as a refusal.
var ErrPrincipal = errors.New("ownerchannel: the principal is not 1 to 64 lower-case letters, digits and dashes")

// ErrNoPrincipalOf says a request names a principal and the service has no
// [Config].PrincipalOf. A managed card whose count is lost (the daemon stopped
// between the plan and the count) is named by the host's word alone, and
// without it the card would fall back to a legacy one, the scratch owner
// channel's. So a service that takes a request of a principal needs the host's
// word, and refuses the request without it. It is a mistake of the host's
// setup, never of a seat.
var ErrNoPrincipalOf = errors.New("ownerchannel: a request of a principal needs Config.PrincipalOf")

// checkPrincipal holds a principal the caller gave to its form: empty (the
// scratch owner channel) or one a record can hold.
func checkPrincipal(principal string) error {
	if principal != "" && !record.ValidPrincipalID(principal) {
		return ErrPrincipal
	}
	return nil
}

// voidRefusal is the answer for a card that is not there, which is also the
// answer for a card that is not the connection's: one refusal with one
// detail, so that no difference of text tells the two apart.
func voidRefusal() *record.Error {
	return refuse(record.CodeApprovalVoid, "no pending record has this id")
}

// principalOfCard says whose a pending record is. known is false for a card
// the service cannot say that of, which is shown to no one: the journal has no
// count for it and the host's [Config].PrincipalOf cannot tell.
func (s *Service) principalOfCard(p record.Pending) (principal string, known bool) {
	s.mu.Lock()
	principal, ok := s.idx.principals[p.ID]
	s.mu.Unlock()
	if ok {
		return principal, true
	}
	if s.cfg.PrincipalOf != nil {
		principal, known = s.cfg.PrincipalOf(p.Binding.Project, p.RequestID)
		if known && principal != "" && !record.ValidPrincipalID(principal) {
			return "", false
		}
		return principal, known
	}
	return "", true
}

// cardOf reports whether a pending record belongs to the principal.
func (s *Service) cardOf(p record.Pending, principal string) bool {
	owner, known := s.principalOfCard(p)
	return known && owner == principal
}

// lookupAs is lookup for a connection of a principal: a card that is not the
// principal's, and one that is not there, are the same refusal, and the answer
// of a card that is there is the lookup's. Every read and every decision of a
// connection takes its card through it.
func (s *Service) lookupAs(ctx context.Context, principal, id string) (door.Shown, record.Pending, error) {
	shown, p, err := s.lookup(ctx, id)
	switch {
	case err == nil:
		if !s.cardOf(p, principal) {
			return door.Shown{}, record.Pending{}, voidRefusal()
		}
		return shown, p, nil
	case isVoid(err):
		return door.Shown{}, record.Pending{}, voidRefusal()
	}
	return door.Shown{}, record.Pending{}, err
}

// keyOf reports whether a credential on the list belongs to the principal:
// bound to it, or, for the scratch owner channel, bound to none.
func keyOf(k ownerjournal.StoredKey, principal string) bool {
	return k.Principal == principal
}

// noticeAbout tells the operator one line, and the notices of a principal when
// the line is about that principal's card, request or credential. A line that
// is about the host and no principal is [Service.notice].
func (s *Service) noticeAbout(principal, line string) {
	s.notice(line)
	if s.cfg.NoticeFor != nil {
		s.cfg.NoticeFor(principal, line)
	}
}

// noticeAboutCard is noticeAbout for a card the service knows by its id: the
// card's principal, which the journal's count names. A card with no count is no
// one's yet, so its line is the operator's only: it must not reach the notices
// of the scratch owner channel (principal ""), which is the legacy cards' and
// not the home of a card that has not been named.
func (s *Service) noticeAboutCard(id, line string) {
	s.mu.Lock()
	principal, counted := s.idx.principals[id]
	s.mu.Unlock()
	if !counted {
		s.notice(line)
		return
	}
	s.noticeAbout(principal, line)
}
