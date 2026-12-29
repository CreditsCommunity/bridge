// Package attest builds the relayer's attestations of spec 5.9: the payloads of Attest's conditions and participation
// reports and of Tally's voters, and the rules that give their values (delegations, the full-node check, the bond).
// It reads the chain only through credits.Chain.
package attest

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

const (
	chunkWallets = 64  // of a chunk of a report or of voters
	maxReport    = 128 // wallets of a day's report (spec 5.9.1)
)

// ConditionEntry is a relayer's four conditions: D delegations, T trusted, F full node, B bond. The zero value of each
// is unknown, which is also the submitter's own entry.
type ConditionEntry struct {
	RelayerID  uint64
	D, T, F, B cert.Tri
}

func triText(t cert.Tri) string {
	switch t {
	case cert.True:
		return "1"
	case cert.False:
		return "0"
	}
	return "u"
}

// ConditionsPayload is relayerId:DTFB,... by id.
func ConditionsPayload(entries []ConditionEntry) string {
	sorted := slices.Clone(entries)
	slices.SortFunc(sorted, func(a, b ConditionEntry) int { return cmp.Compare(a.RelayerID, b.RelayerID) })
	rows := make([]string, len(sorted))
	for i, e := range sorted {
		rows[i] = strconv.FormatUint(e.RelayerID, 10) + ":" + triText(e.D) + triText(e.T) + triText(e.F) + triText(e.B)
	}
	return strings.Join(rows, ",")
}

func compareKeys(a, b [32]byte) int { return bytes.Compare(a[:], b[:]) }

func listHash(sorted [][32]byte) [32]byte {
	var all []byte
	for _, w := range sorted {
		all = append(all, w[:]...)
	}
	return crypto.Keccak256Hash(all)
}

// ParticipationChunks are the payloads of the report of day, day|chunkIndex|chunkCount|listHash|w1,... (plan Decision
// 11), and the hash of the whole sorted list. More than 128 wallets are no report.
func ParticipationChunks(day uint64, wallets [][32]byte) ([]string, [32]byte, error) {
	sorted := slices.Clone(wallets)
	slices.SortFunc(sorted, compareKeys)
	sorted = slices.Compact(sorted)
	if len(sorted) > maxReport {
		return nil, [32]byte{}, fmt.Errorf("attest: %d wallets in a day, a report holds %d", len(sorted), maxReport)
	}
	hash := listHash(sorted)
	count := max(1, (len(sorted)+chunkWallets-1)/chunkWallets)
	chunks := make([]string, count)
	for i := range chunks {
		part := sorted[min(i*chunkWallets, len(sorted)):min((i+1)*chunkWallets, len(sorted))]
		ws := make([]string, len(part))
		for k, w := range part {
			ws[k] = base58.Encode(w[:])
		}
		chunks[i] = fmt.Sprintf("%d|%d|%d|%s|%s", day, i, count, hexutil.Encode(hash[:]), strings.Join(ws, ","))
	}
	return chunks, hash, nil
}

// VoterVerdict is whether a registered voter's delegations make it eligible.
type VoterVerdict struct {
	Wallet   [32]byte
	Eligible cert.Tri
}

// VotersChunks are the payloads of Tally's submitVoters, chunkIndex|chunkCount|wallet:E,..., by wallet; none without
// voters.
func VotersChunks(v []VoterVerdict) []string {
	sorted := slices.Clone(v)
	slices.SortFunc(sorted, func(a, b VoterVerdict) int { return compareKeys(a.Wallet, b.Wallet) })
	sorted = slices.CompactFunc(sorted, func(a, b VoterVerdict) bool { return a.Wallet == b.Wallet })
	if len(sorted) == 0 {
		return nil
	}
	count := (len(sorted) + chunkWallets - 1) / chunkWallets
	chunks := make([]string, count)
	for i := range chunks {
		part := sorted[i*chunkWallets : min((i+1)*chunkWallets, len(sorted))]
		rows := make([]string, len(part))
		for k, x := range part {
			rows[k] = base58.Encode(x.Wallet[:]) + ":" + triText(x.Eligible)
		}
		chunks[i] = fmt.Sprintf("%d|%d|%s", i, count, strings.Join(rows, ","))
	}
	return chunks
}
