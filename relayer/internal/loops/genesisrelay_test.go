package loops_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// scriptedRelay is a contract whose relay answers err, without the call landing, while err is set.
type scriptedRelay struct {
	calls  int
	err    error
	during func()
}

func (s *scriptedRelay) relay(ctx context.Context, x cert.Signed,
	inner func(context.Context, cert.Signed) (contracts.RelayResult, error)) (contracts.RelayResult, error) {
	s.calls++
	if s.during != nil {
		s.during()
	}
	if s.err != nil {
		return contracts.RelayResult{}, s.err
	}
	return inner(ctx, x)
}

type tokenRelay struct {
	contracts.Token
	s *scriptedRelay
}

func (t tokenRelay) Relay(ctx context.Context, x cert.Signed) (contracts.RelayResult, error) {
	return t.s.relay(ctx, x, t.Token.Relay)
}

type custodyRelay struct {
	contracts.Custody
	s *scriptedRelay
}

func (c custodyRelay) Relay(ctx context.Context, x cert.Signed) (contracts.RelayResult, error) {
	return c.s.relay(ctx, x, c.Custody.Relay)
}

// scripted is three founders who signed the genesis, with relayer 0's Token and Custody under the test's hand.
func scripted(t *testing.T) (c *cluster, token, custody *scriptedRelay) {
	t.Helper()
	c = awaiting(t)
	for i := range 3 {
		c.signGenesis(t, i)
	}
	token, custody = &scriptedRelay{}, &scriptedRelay{}
	e := c.Envs[0]
	e.L.Ten.Token = tokenRelay{e.L.Ten.Token, token}
	e.L.Ten.Custody = custodyRelay{e.L.Ten.Custody, custody}
	return c, token, custody
}

// The step's time ends while it relays one target: that one was sent and counts as tried, the ones after it were not
// and go out at the next step.
func TestGenesisRelayCutByItsDeadline(t *testing.T) {
	t.Parallel()
	c, token, custody := scripted(t)
	e := c.Envs[0]
	e.refresh(t)
	cut, cancel := context.WithCancel(ctx)
	defer cancel()
	token.during = cancel
	token.err = &credits.OutcomeUnknownError{InnerID: 1, Err: context.Canceled}
	must(t, e.L.GenesisStep(cut))
	if custody.calls != 0 {
		t.Fatalf("Custody was asked %d times after the step's time had ended", custody.calls)
	}
	token.during, token.err = nil, nil
	c.W.Advance(time.Minute + time.Second)
	c.genesisStep(t, 0)
	c.wantGenesis(t, cert.TargetToken)
	if token.calls != 1 {
		t.Fatalf("Token, whose outcome is unknown, was relayed again at once: %d", token.calls)
	}
	c.W.Advance(10 * time.Minute)
	c.genesisStep(t, 0)
	c.wantGenesis(t)
}

// An error from before anything was sent is not a try.
func TestGenesisRelayNotSentIsNotATry(t *testing.T) {
	t.Parallel()
	for name, err := range map[string]error{
		"no connection": fmt.Errorf("%w: %w", credits.ErrUnreachable, errors.New("connection refused")),
		"deadline":      context.DeadlineExceeded,
	} {
		t.Run(name, func(t *testing.T) {
			c, _, custody := scripted(t)
			custody.err = err
			c.genesisStep(t, 0)
			c.wantGenesis(t, cert.TargetCustody)
			custody.err = nil
			c.W.Advance(time.Minute + time.Second)
			c.genesisStep(t, 0)
			c.wantGenesis(t)
		})
	}
}

// A refusal by the contract is a try, with its back-off.
func TestGenesisRelayRefusedBacksOff(t *testing.T) {
	t.Parallel()
	c, _, custody := scripted(t)
	custody.err = fmt.Errorf("%w: thrown", contracts.ErrRefused)
	c.genesisStep(t, 0)
	custody.err = nil
	c.W.Advance(time.Minute + time.Second)
	c.genesisStep(t, 0)
	c.wantGenesis(t, cert.TargetCustody)
	c.W.Advance(10 * time.Minute)
	c.genesisStep(t, 0)
	c.wantGenesis(t)
}
