// The private test network that stays up (relayer/e2e/live.sh): the network mode's genesis and first deposit, a
// withdrawal left to be claimed, an empty book, and then the network is held.

package scenarios

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
)

// liveRecipient is where the test withdrawal pays: an address nobody here has the key of. The claim needs none.
const liveRecipient = "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"

func networkLive(e *harness.Env) []Scenario {
	m := &measures{e: e}
	list := networkStart(m, "deposit-and-conversion")
	var left *harness.LiveWithdrawal
	return append(list,
		Scenario{"a-withdrawal-to-claim", func(ctx context.Context) (string, error) {
			to := common.HexToAddress(liveRecipient)
			id, err := e.BurnForEvm(ctx, harness.TestWallet("user"), burnAmount, to)
			if err != nil {
				return "", err
			}
			if err := e.WaitRecorded(ctx, id); err != nil {
				return "", err
			}
			left = &harness.LiveWithdrawal{ID: id, To: liveRecipient}
			return fmt.Sprintf("withdrawal %d of %s csUSDC to %s recorded: the relayers claim it", id, burnAmount, liveRecipient), nil
		}},
		Scenario{"an-empty-book", func(ctx context.Context) (string, error) {
			// what the first deposit's conversion did not buy is still offered: the network starts with no offer
			n, err := e.EmptyBook(ctx, harness.TestWallet("seller"))
			return fmt.Sprintf("%d offers cancelled; the book holds none", n), err
		}},
		Scenario{"live", func(ctx context.Context) (string, error) { return hold(ctx, e, left) }},
	)
}

// hold makes the network live and holds it until it is stopped or its time is over.
func hold(ctx context.Context, e *harness.Env, left *harness.LiveWithdrawal) (string, error) {
	dir := os.Getenv("E2E_LIVE_DIR")
	if !filepath.IsAbs(dir) {
		return "", errors.New("E2E_LIVE_DIR must be set (live.sh does)")
	}
	hours, err := harness.LiveHours(os.Getenv("E2E_LIVE_HOURS"))
	if err != nil {
		return "", err
	}
	port, err := strconv.Atoi(os.Getenv("E2E_CLAIM_PORT"))
	if err != nil {
		return "", fmt.Errorf("E2E_CLAIM_PORT: %w", err)
	}
	ends := time.Now().Add(hours)
	info, err := e.GoLive(ctx, dir, port, ends, left)
	if err != nil {
		return "", err
	}
	defer harness.RemoveLiveFiles(dir)
	e.Logf("the network is live until %s; claim page %s", info.Ends.Format(time.RFC3339), info.ClaimPage)
	why, err := harness.Hold(ctx, filepath.Join(dir, "stop"), ends, func() error {
		c, err := net.DialTimeout("tcp", info.Nodes[0].API, 5*time.Second)
		if err != nil {
			return err
		}
		return c.Close()
	})
	if err != nil {
		return "", err
	}
	if down := len(e.Relayers) - len(e.RunningRelayers()); down > 0 {
		return "", fmt.Errorf("held until the %s, with %d relayers down", why, down)
	}
	return fmt.Sprintf("held until the %s; network %s, relayers %v", why, info.NetworkUUID,
		slices.Clip(info.Relayers)), nil
}
