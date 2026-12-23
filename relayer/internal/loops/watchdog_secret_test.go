package loops_test

// status.json is public: of a check that waits it holds the name and since when, never the reason, which may quote a
// source. The log's reason holds a source's host only.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

const urlKey = "SECRETAPIKEY0123456789"

// sourceMint is a Mint whose records cannot be read because a source behind them does not answer.
type sourceMint struct {
	wdMint
	err error
}

func (m sourceMint) Window(ctx context.Context) (contracts.Window, error) {
	w, err := m.wdMint.Window(ctx)
	w.MintedAbove++ // one id to read
	return w, err
}

func (m sourceMint) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	if calledBy(".checkMints") {
		return contracts.MintRecord{}, errors.Join(errors.New("other"), fmt.Errorf("%w: %w", loops.ErrNotYet, m.err))
	}
	return m.wdMint.MintRecord(ctx, id)
}

func TestSourceKeyIsNotPublished(t *testing.T) {
	t.Parallel()
	src, err := evm.DialSource("http://127.0.0.1:1/v2/" + urlKey + "?key=" + urlKey)
	must(t, err)
	_, unreachable := src.FinalizedHeader(ctx)
	if unreachable == nil {
		t.Fatal("something answers on port 1")
	}
	// the reason as the source says it, and as the HTTP client would
	raw := fmt.Errorf(`Post "http://127.0.0.1:1/v2/%s": connection refused`, urlKey)
	for name, c := range map[string]struct {
		why    error
		inOurs bool // whether the reason itself is ours to keep clean
	}{"source": {unreachable, true}, "raw": {raw, false}} {
		t.Run(name, func(t *testing.T) {
			w := funded(t, 3)
			w.W.Deposit(user(1), 10*usd, 0)
			w.finalize()
			e := w.Envs[0]
			e.L.Ten.Mint = sourceMint{e.L.Ten.Mint, c.why}
			var out bytes.Buffer
			e.L.Log = slog.New(slog.NewTextHandler(&out, nil))
			watch(t, e)
			if len(e.L.Waits) != 1 {
				t.Fatal(e.L.Waits)
			}
			st, ok, err := e.Pub.GetStatus()
			must(t, err)
			published, err := json.Marshal(st)
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			if !strings.Contains(string(published), `"waits"`) || strings.Contains(string(published), urlKey) ||
				strings.Contains(string(published), `"why"`) || strings.Contains(string(published), "connection refused") {
				t.Fatal(string(published))
			}
			if c.inOurs && (strings.Contains(out.String(), urlKey) || strings.Contains(e.L.Waits[0].Why, urlKey)) {
				t.Fatal(out.String())
			}
		})
	}
}
