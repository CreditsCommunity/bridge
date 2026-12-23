package contracts

import (
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// RelayCall is the method and arguments with which Relay sends s, for a replay that runs a refused one again.
func RelayCall(s cert.Signed) (string, []*general.Variant, error) {
	sigs, err := sigsText(s.Sigs)
	if err != nil {
		return "", nil, err
	}
	return "relay", []*general.Variant{credits.VString(s.Fact.Type.Name()), credits.VString(s.Fact.FieldsText()),
		credits.VString(s.Fact.Payload), credits.VString(sigs)}, nil
}
