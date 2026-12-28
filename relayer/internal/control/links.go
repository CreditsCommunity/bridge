package control

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/links"
)

// Links implements API. It holds up no cycle: it reads apart from the loops, within the limits of its Cache.
func (s *Service) Links(ctx context.Context, target string) (links.Report, error) {
	if s.opts.Links == nil {
		return links.Report{}, errors.New("control: no wallet history is read here")
	}
	id, err := strconv.ParseUint(target, 10, 64)
	var wallet [32]byte
	if err != nil {
		raw, err := base58.Decode(target)
		if err != nil || len(raw) != 32 {
			return links.Report{}, fmt.Errorf("control: %q is no relayer id and no wallet", target)
		}
		id, wallet = 0, [32]byte(raw)
	} else if id == 0 {
		return links.Report{}, errors.New("control: no relayer 0")
	}
	e, err := s.env()
	if err != nil {
		return links.Report{}, err
	}
	var list []contracts.Relayer
	// without the list, what was read would lack the other relayers and be kept as if it were whole
	if e.Ten.Registry != nil {
		if list, err = e.Ten.Registry.Relayers(ctx); err != nil {
			return links.Report{}, fmt.Errorf("control: %w", err)
		}
	}
	subject, others, _, err := links.Select(list, id, wallet)
	if err != nil {
		return links.Report{}, err
	}
	out, err := s.opts.Links.Report(ctx, subject, others)
	if err != nil {
		return out, fmt.Errorf("control: %w", err)
	}
	return out, nil
}
