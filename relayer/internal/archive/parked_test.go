package archive

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// The rows of a bucket Token no longer shows are read from a replay of its history, at the moment it was made.
func TestParkedRowsFromTheReplay(t *testing.T) {
	w := newWorld(cert.TargetToken)
	for range 7 {
		w.call("park")
	}
	a := New(openStore(t), nil, nil, func() contracts.Ten { return contracts.Ten{Token: liveToken{w: w}} },
		Options{Chain: w, Replayer: w.replayer(), Contracts: map[cert.Target][32]byte{cert.TargetToken: w.contract}})
	t.Cleanup(a.Close)
	get := func(bucket uint64) ([]contracts.ParkedRow, error) {
		for range 1000 {
			rows, err := a.ParkedRows(context.Background(), bucket)
			if !errors.Is(err, ErrReplaying) {
				return rows, err
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("the replay does not end")
		return nil, nil
	}
	for _, bucket := range []uint64{1, 0} {
		rows, err := get(bucket)
		must(t, err)
		if len(rows) != 256 || rows[255].Wallet != ([32]byte{0: byte(bucket), 31: 255}) || rows[0].Amount != 20_000 {
			t.Fatalf("bucket %d: %d rows", bucket, len(rows))
		}
	}
	if _, err := get(7); !errors.Is(err, ErrNotFound) {
		t.Fatal("a bucket that was never made", err)
	}
}
