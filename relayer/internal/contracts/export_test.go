package contracts

import "github.com/CreditsCommunity/bridge/relayer/internal/cert"

// For channels_real_test.go, which imports internal/loops and so is in package contracts_test.

// ParseChannels reads a getChannels answer of target.
func ParseChannels(target cert.Target, s string) ([]ChannelEnd, error) {
	return channels(s, (&conn{target: target}).isJSON())
}
