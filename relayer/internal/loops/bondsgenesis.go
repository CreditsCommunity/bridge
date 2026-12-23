package loops

import (
	"context"
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// BondsGenesis is what the check before CS goes into Bonds, or a bond is locked, reads.
type BondsGenesis struct {
	Bonds, Registry contracts.Common
	Store           interface {
		Cert(t cert.Type, key string) (store.CertRecord, bool, error)
		Report(key string) ([]byte, bool, error)
	}
	Pub    *publish.Publisher // nil: no genesis file
	Bridge [32]byte
	// Published is the hash the operator gives (relayer lock-bond -genesis-hash); nil: Registry's is the anchor.
	Published *[32]byte
}

// Check refuses unless Bonds' genesis is the published one (spec 5.6.3 item 3): a genesis anyone links on a first-wave
// Bonds reaches every locked bond. Every value this relayer knows must agree with Bonds': the operator's, Registry's
// (anchored by SET0_HASH), the one this relayer signed and its genesis file; a value that cannot be read refuses.
// Without a genesis in Bonds nothing can be locked or reached: lock refuses, a payment (lock false) passes.
func (b BondsGenesis) Check(ctx context.Context, lock bool) error {
	got, has, err := b.Bonds.Genesis(ctx)
	if err != nil {
		return fmt.Errorf("Bonds' genesis could not be read: %w", err)
	}
	if !has {
		if lock {
			return errors.New("Bonds has no genesis yet: do not lock")
		}
		return nil
	}
	differs := func(whose string, want [32]byte) error {
		if got != want {
			return fmt.Errorf("Bonds' genesis %s is not %s (%s): do not lock, do not pay", hexutil.Encode(got[:]), whose,
				hexutil.Encode(want[:]))
		}
		return nil
	}
	if b.Published != nil {
		if err := differs("the published one", *b.Published); err != nil {
			return err
		}
	}
	registry, known, err := b.Registry.Genesis(ctx)
	if err != nil {
		return fmt.Errorf("Registry's genesis could not be read: %w", err)
	}
	if known {
		if err := differs("Registry's", registry); err != nil {
			return err
		}
	}
	signed, _, ok, err := SignedGenesis(b.Store, b.Bridge)
	if err != nil {
		return err
	}
	if ok {
		if err := differs("the one this relayer signed", signed.StructHash(b.Bridge)); err != nil {
			return err
		}
	}
	if b.Pub != nil {
		file, found, err := b.Pub.GetCert(cert.Genesis, "0")
		if err != nil {
			return fmt.Errorf("the genesis file could not be read: %w", err)
		}
		if found {
			f, err := cert.Parse(cert.Genesis, file.Fields, file.Payload)
			if err != nil {
				return fmt.Errorf("the genesis file is not readable: %w", err)
			}
			if err := differs("the genesis file's", f.StructHash(b.Bridge)); err != nil {
				return err
			}
		}
	}
	if b.Published == nil && !known {
		return errors.New("Registry has no genesis yet, so Bonds' cannot be checked against it: with the relayer " +
			"stopped, run `relayer lock-bond -genesis-hash <the published hash>`")
	}
	return nil
}
