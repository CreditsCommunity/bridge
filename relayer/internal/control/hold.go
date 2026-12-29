package control

// The operator's hold of the node wallet (task 38c): while it stands the relayer starts no transaction from the wallet
// but Token's emergency pause, so that the operator can use it with a wallet program.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	kindHold    = "wallet-hold"
	kindRelease = "wallet-release"

	defaultHold = 30 * time.Minute
	maxHold     = 4 * time.Hour // credits.MaxHold
)

// Holder is the hold of the node wallet; credits.Holder is one.
type Holder interface {
	Hold(ctx context.Context, d time.Duration) (until time.Time, unknown []store.InFlight, err error)
	Release() error
	Held() (until time.Time, held bool)
}

// holds reports the operations of the hold. They run without waiting for the cycle: a hold must stop new sends at
// once, also while one is running.
func holds(kind string) bool { return kind == kindHold || kind == kindRelease }

func clockTime(t time.Time) string { return t.UTC().Format("15:04 MST") }

// refuseHeld refuses, during a hold, a plan that sends from the node wallet anything but Token's pause.
func (s *Service) refuseHeld(p *prepared) error {
	h := s.host.Wallet()
	if h == nil {
		return nil
	}
	until, held := h.Held()
	if !held {
		return nil
	}
	for _, c := range p.plan.Calls {
		if c.Chain == onCredits && !(c.Contract == "Token" && c.Method == "pause") {
			return fmt.Errorf("control: the node wallet is held until %s: nothing is sent from it (%s.%s); end the hold "+
				"with relayer ctl wallet-release", clockTime(until), c.Contract, c.Method)
		}
	}
	return nil
}

func (s *Service) walletHold(ctx context.Context, e *loops.Env, p *prepared) error {
	h := s.host.Wallet()
	if h == nil {
		return errors.New("control: this relayer has no hold of the node wallet")
	}
	d := defaultHold
	if v := p.plan.Op.Value; v != "" {
		var err error
		if d, err = time.ParseDuration(v); err != nil {
			return fmt.Errorf("control: --for %q: a duration such as 30m or 2h", v)
		}
	}
	if d <= 0 || d > maxHold {
		return fmt.Errorf("control: a hold of %s: more than 0 and at most %s", d, maxHold)
	}
	p.plan.Summary = fmt.Sprintf("hold the node wallet for %s: no new transaction is sent from it except Token's "+
		"emergency pause; reading, the watchdog, signing, publishing and everything on Polygon go on", d)
	s.obligations(ctx, e, p)
	p.run = func(ctx context.Context, x *exec) error {
		until, unknown, err := h.Hold(ctx, d)
		switch {
		case until.IsZero():
			return fmt.Errorf("control: %w", err)
		case err != nil:
			x.res.Note = fmt.Sprintf("the hold stands until %s, but waiting for the calls in flight was interrupted "+
				"(%v): do not use the wallet before they are over", clockTime(until), err)
		case len(unknown) != 0:
			list := make([]string, len(unknown))
			for i, u := range unknown {
				list[i] = fmt.Sprintf("%s (inner id %d)", u.Method, u.ID)
			}
			x.res.Note = fmt.Sprintf("the wallet is held until %s, but the outcome is not known and it may still land: "+
				"%s. The hold stands", clockTime(until), strings.Join(list, ", "))
		default:
			x.res.Note = "the wallet is free until " + clockTime(until)
		}
		return nil
	}
	return nil
}

func (s *Service) walletRelease(_ context.Context, _ *loops.Env, p *prepared) error {
	h := s.host.Wallet()
	if h == nil {
		return errors.New("control: this relayer has no hold of the node wallet")
	}
	p.plan.Summary = "end the hold of the node wallet: the relayer sends again"
	p.run = func(_ context.Context, x *exec) error {
		if err := h.Release(); err != nil {
			return fmt.Errorf("control: %w", err)
		}
		x.res.Note = "the hold is over"
		return nil
	}
	return nil
}

// obligations warns of what this relayer alone has to send, with its deadline.
func (s *Service) obligations(ctx context.Context, e *loops.Env, p *prepared) {
	now := e.Clock.Now()
	pending := s.pendingOf(ctx, e)
	for _, a := range pending.Applications {
		if a.OwnVote == "" && a.VoteEndMs > now.UnixMilli() {
			p.warn("not voted: application %d, voting ends %s", a.ID, when(a.VoteEndMs))
		}
	}
	for _, x := range pending.Proposals {
		if x.OwnVote == "" && x.VotingEndMs > now.UnixMilli() {
			p.warn("not voted: proposal %d, voting ends %s", x.ID, when(x.VotingEndMs))
		}
	}
	if _, member := e.Self.MemberIndex[cert.TargetAttest]; member && e.Ten.Attest != nil {
		p.warn("today's participation report and conditions, if not sent yet: by %s",
			when(now.UTC().Truncate(24*time.Hour).Add(24*time.Hour).UnixMilli()))
	}
	if _, member := e.Self.MemberIndex[cert.TargetTally]; member && e.Ten.Tally != nil {
		p.warn("this hour's digest of the hour before, if not sent yet: by %s",
			when(now.UTC().Truncate(time.Hour).Add(time.Hour).UnixMilli()))
	}
	for _, u := range pending.Unread {
		p.warn("not read: %s", u)
	}
}
