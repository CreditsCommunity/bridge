package contracts

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
)

// getPause, which Token's pause needs, waits neither for the paid reads that hold the only place nor for a hold.
func TestPauseReadDoesNotWaitForASlowPaidRead(t *testing.T) {
	for _, held := range []bool{false, true} {
		h, n := newStub(t)
		if err := n.SetWallet(credits.WalletOptions{MaxInFlight: 1}); err != nil {
			t.Fatal(err)
		}
		slow := make(chan struct{})
		in := make(chan struct{})
		h.setFlow(func(tx *api.Transaction) *api.TransactionFlowResult_ {
			if tx.SmartContract.Method == "getMarket" {
				close(in)
				<-slow
			}
			return success(str("1|0|0|0|0|0"))
		})
		tr := NewTimedReader(n, signer, maxFee(), &memStore{}, 500, nil)
		done := make(chan struct{}, 2)
		go func() {
			_, _ = tr.read(ctx, address0, "getMarket", false)
			done <- struct{}{}
		}()
		<-in
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		if held {
			go func() {
				_, _, _ = n.Holder(signer.Public()).Hold(ctx, time.Minute)
				done <- struct{}{}
			}()
			for _, on := n.Holder(signer.Public()).Held(); !on; _, on = n.Holder(signer.Public()).Held() {
				time.Sleep(time.Millisecond)
			}
		}
		if _, err := tr.read(c, address0, "getPause", true); err != nil {
			t.Fatal(held, err)
		}
		cancel()
		close(slow)
		<-done
		if held {
			<-done
		}
	}
}
