package cert

import (
	"bytes"
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

// Bounds of the contracts on the payload lists.
const (
	maxMembers      = 64 // signer set, participation, payout entries, conditions ids
	maxVersions     = 16
	maxVersionLen   = 80
	maxRange        = 64 // debit ids
	maxPayees       = 16
	maxCount        = 1_000_000_000_000 // participation counts and payee amounts
	maxDebit        = 999_999_999_999_999_999
	maxParts        = 64
	ppbWhole        = 1_000_000_000
	maxDecisionKey  = 80
	maxDecisionText = 1280
)

func wallet(k [32]byte) string { return base58.Encode(k[:]) }

// hashed is assemble for a type whose last field is the payloadHash.
func hashed(t Type, payload string, fields ...string) (Fact, error) {
	return assemble(t, payload, append(fields, b32(crypto.Keccak256Hash([]byte(payload))))...)
}

// membersText is the SignerSet payload: signer:nodeWallet:evmWallet,... sorted by signer.
func membersText(members []Member) (string, error) {
	sorted := slices.Clone(members)
	slices.SortFunc(sorted, func(a, b Member) int { return bytes.Compare(a.Signer[:], b.Signer[:]) })
	rows := make([]string, len(sorted))
	for i, m := range sorted {
		rows[i] = hexAddr(m.Signer) + ":" + wallet(m.NodeWallet) + ":" + hexAddr(m.EvmWallet)
	}
	text := strings.Join(rows, ",")
	_, err := parseMembers(text)
	return text, err
}

// parseMembers applies the vault's rules: 2 to 64 members, signers strictly ascending, nothing zero, node
// wallets distinct.
func parseMembers(payload string) ([]Member, error) {
	rows := strings.Split(payload, ",")
	if len(rows) < 2 || len(rows) > maxMembers {
		return nil, bad("set of %d members", len(rows))
	}
	out := make([]Member, len(rows))
	nodes := map[[32]byte]bool{}
	for i, row := range rows {
		p := strings.Split(row, ":")
		if len(p) != 3 || !lowerHex(p[0], 20) || !lowerHex(p[2], 20) {
			return nil, bad("member %d", i)
		}
		node, err := base58.Decode(p[1])
		if err != nil || len(node) != 32 || base58.Encode(node) != p[1] {
			return nil, bad("member %d: node wallet", i)
		}
		m := Member{common.HexToAddress(p[0]), [32]byte(node), common.HexToAddress(p[2])}
		if m.Signer == (common.Address{}) || m.EvmWallet == (common.Address{}) || m.NodeWallet == ([32]byte{}) ||
			i > 0 && bytes.Compare(out[i-1].Signer[:], m.Signer[:]) >= 0 || nodes[m.NodeWallet] {
			return nil, bad("member %d: zero, repeated or unsorted", i)
		}
		nodes[m.NodeWallet] = true
		out[i] = m
	}
	return out, nil
}

// vaultSet is the vault's SignerSet message of members; a relayed set adds no founder.
func vaultSet(members []Member, nonce uint64, freeze bool) eip712.SignerSet {
	s := eip712.SignerSet{Nonce: nonce, FreezeFounders: freeze}
	for _, m := range members {
		s.Signers = append(s.Signers, m.Signer)
		s.NodeWallets = append(s.NodeWallets, m.NodeWallet)
		s.EvmWallets = append(s.EvmWallets, m.EvmWallet)
	}
	return s
}

func (f Fact) signerSet() eip712.SignerSet {
	members, err := parseMembers(f.Payload)
	if err != nil || len(f.Fields) != 2 {
		panic("cert: malformed SignerSet")
	}
	return vaultSet(members, f.u64(0), f.Fields[1] == "1")
}

// NewSignerSet is signer set nonce.
func NewSignerSet(nonce uint64, members []Member, freeze bool) (Fact, error) {
	payload, err := membersText(members)
	if err != nil {
		return Fact{}, err
	}
	return assemble(SignerSet, payload, u(nonce), boolean(freeze))
}

func setZeroHash(members []Member) [32]byte { return eip712.HashStruct(vaultSet(members, 0, false)) }

// NewGenesis is the genesis of the bridge: its payload is set 0, then "|" and the versions, sorted.
// initialSetHash and versionsHash are derived from them.
func NewGenesis(g GenesisValues, set0 []Member, versions []string) (Fact, error) {
	set, err := membersText(set0)
	if err != nil {
		return Fact{}, err
	}
	members, err := parseMembers(set)
	if err != nil {
		return Fact{}, err
	}
	sorted := slices.Clone(versions)
	slices.Sort(sorted)
	vs := strings.Join(sorted, ",")
	// The list is checked by Parse; a comma inside a version would split it into others.
	for _, v := range sorted {
		if strings.Contains(v, ",") {
			return Fact{}, bad("Genesis: version %q", v)
		}
	}
	return assemble(Genesis, set+"|"+vs, b32(g.Token), b32(g.Custody), b32(g.Exchange), b32(g.Attest), b32(g.Tally),
		b32(g.Gov), b32(g.Bonds), b32(g.Mint), b32(g.Rewards), hexAddr(g.Vault), b32(setZeroHash(members)),
		amount(int64(g.Cap)), amount(int64(g.DailyCap)), amount(int64(g.ConservativePrice)), u(g.T0),
		b32(crypto.Keccak256Hash([]byte(vs))))
}

// checkGenesis is Genesis.verify's reading of the payload.
func checkGenesis(f Fact) error {
	set, vs, ok := strings.Cut(f.Payload, "|")
	if !ok {
		return bad("Genesis: payload without versions")
	}
	members, err := parseMembers(set)
	if err != nil {
		return err
	}
	versions := strings.Split(vs, ",")
	if len(versions) > maxVersions {
		return bad("Genesis: %d versions", len(versions))
	}
	for i, v := range versions {
		if v == "" || len(v) > maxVersionLen || i > 0 && v <= versions[i-1] {
			return bad("Genesis: version %q empty, too long, repeated or unsorted", v)
		}
	}
	if f.Fields[10] != b32(setZeroHash(members)) || f.Fields[15] != b32(crypto.Keccak256Hash([]byte(vs))) {
		return bad("Genesis: payload does not match its hashes")
	}
	return nil
}

// NewExchangeDebits is the debit records fromID to toID, one per id. A range whose payload is above 4,096
// bytes is refused: certify a shorter one.
func NewExchangeDebits(fromID, toID uint64, debits []Debit) (Fact, error) {
	if toID < fromID || toID-fromID >= maxRange || len(debits) != int(toID-fromID)+1 {
		return Fact{}, bad("ExchangeDebits: %d debits for %d to %d", len(debits), fromID, toID)
	}
	sorted := slices.Clone(debits)
	slices.SortFunc(sorted, func(a, b Debit) int { return cmp.Compare(a.ID, b.ID) })
	rows := make([]string, len(sorted))
	for i, d := range sorted {
		if d.ID != fromID+uint64(i) || !canonical("uint64", u(d.ID), false) || !canonical("uint64", u(d.CreditID), false) ||
			d.Kind > 2 || d.Amount < 0 || d.Amount > maxDebit {
			return Fact{}, bad("ExchangeDebits: debit %d", d.ID)
		}
		rows[i] = strings.Join([]string{u(d.ID), u(d.CreditID), u(uint64(d.Kind)), wallet(d.Wallet), d.Amount.String()}, ":")
	}
	return hashed(ExchangeDebits, strings.Join(rows, ","), u(fromID), u(toID))
}

// NewConditionsDay is the relayers with all four conditions on day.
func NewConditionsDay(day uint64, ids []uint64) (Fact, error) {
	sorted, ok := sortedDistinct(ids, cmp.Compare[uint64])
	if !ok || len(sorted) == 0 || len(sorted) > maxMembers {
		return Fact{}, bad("ConditionsDay: %d ids, empty, repeated or too many", len(ids))
	}
	rows := make([]string, len(sorted))
	for i, id := range sorted {
		if !canonical("uint64", u(id), false) {
			return Fact{}, bad("ConditionsDay: id %d", id)
		}
		rows[i] = u(id)
	}
	return hashed(ConditionsDay, strings.Join(rows, ","), u(day))
}

func (t Tri) text() (string, bool) {
	switch t {
	case Unknown:
		return "u", true
	case False:
		return "0", true
	case True:
		return "1", true
	}
	return "", false
}

// NewBootstrapConditions is an applicant's reading of the applicants on day.
func NewBootstrapConditions(day uint64, entries []BootEntry) (Fact, error) {
	sorted, ok := sortedDistinct(entries, func(a, b BootEntry) int { return cmp.Compare(a.RelayerID, b.RelayerID) })
	if !ok || len(sorted) == 0 || len(sorted) > maxMembers {
		return Fact{}, bad("BootstrapConditions: %d entries, empty, repeated or too many", len(entries))
	}
	rows := make([]string, len(sorted))
	for i, e := range sorted {
		rows[i] = u(e.RelayerID) + ":"
		for _, c := range []Tri{e.D, e.T, e.F, e.B} {
			s, ok := c.text()
			if !ok || !canonical("uint64", u(e.RelayerID), false) {
				return Fact{}, bad("BootstrapConditions: entry %d", e.RelayerID)
			}
			rows[i] += s
		}
	}
	return hashed(BootstrapConditions, strings.Join(rows, ","), u(day))
}

func participationSource(s Target) bool {
	return s == TargetAttest || s == TargetTally || s == TargetMint
}

// NewParticipation is the participation of an epoch as source counted it. The entries keep the order given,
// which must be the source's (getParticipation: the members of its copy first): its record and the channel
// accumulator cover that payload. done may be above expected, as Attest can count it: Rewards clamps it.
func NewParticipation(epoch uint64, source Target, entries []PartEntry) (Fact, error) {
	if !participationSource(source) || len(entries) == 0 || len(entries) > maxMembers {
		return Fact{}, bad("Participation: source %v with %d entries", source, len(entries))
	}
	seen := map[[32]byte]bool{}
	rows := make([]string, len(entries))
	for i, e := range entries {
		if seen[e.NodeWallet] || e.Done > maxCount || e.Expected > maxCount {
			return Fact{}, bad("Participation: entry %d repeated or out of range", i)
		}
		seen[e.NodeWallet] = true
		rows[i] = wallet(e.NodeWallet) + ":" + u(e.Done) + ":" + u(e.Expected)
	}
	return hashed(Participation, strings.Join(rows, ","), u(epoch), u(uint64(source)))
}

// NewPayees is the payees of a relayer for an epoch, by amount descending then key; none is a valid list.
func NewPayees(epoch uint64, nodeWallet [32]byte, payees []Payee) (Fact, error) {
	if len(payees) > maxPayees {
		return Fact{}, bad("Payees: %d payees", len(payees))
	}
	sorted := slices.Clone(payees)
	slices.SortFunc(sorted, func(a, b Payee) int {
		return cmp.Or(cmp.Compare(b.WholeCS, a.WholeCS), bytes.Compare(a.Wallet[:], b.Wallet[:]))
	})
	seen := map[[32]byte]bool{}
	rows := make([]string, len(sorted))
	for i, p := range sorted {
		if seen[p.Wallet] || p.WholeCS < 1 || p.WholeCS > maxCount {
			return Fact{}, bad("Payees: wallet repeated or amount %d", p.WholeCS)
		}
		seen[p.Wallet] = true
		rows[i] = wallet(p.Wallet) + ":" + strconv.FormatInt(p.WholeCS, 10)
	}
	return hashed(Payees, strings.Join(rows, ","), u(epoch), b32(nodeWallet))
}

// NewPayout is a part of an epoch's shares, by key.
func NewPayout(epoch uint64, part uint32, shares []Share) (Fact, error) {
	sorted, ok := sortedDistinct(shares, func(a, b Share) int { return bytes.Compare(a.Wallet[:], b.Wallet[:]) })
	if !ok || len(sorted) == 0 || len(sorted) > maxMembers || part >= maxParts {
		return Fact{}, bad("Payout: part %d with %d shares, empty, repeated or too many", part, len(shares))
	}
	var sum uint64
	rows := make([]string, len(sorted))
	for i, s := range sorted {
		if s.Ppb < 1 || s.Ppb > ppbWhole || sum+s.Ppb > ppbWhole {
			return Fact{}, bad("Payout: shares above 10^9 or a zero share")
		}
		sum += s.Ppb
		rows[i] = wallet(s.Wallet) + ":" + u(s.Ppb)
	}
	return hashed(Payout, strings.Join(rows, ","), u(epoch), u(uint64(part)))
}

func textHash(s string) string {
	h := crypto.Keccak256Hash([]byte(s))
	return hexutil.Encode(h[:])
}

// NewDecision is an executed proposal of Gov, for a kind and key that have a target.
func NewDecision(d DecisionValues, key, value string) (Fact, error) {
	want := decisionTargets(d.Kind, key)
	got := slices.Clone(d.Targets)
	slices.Sort(got)
	if len(want) == 0 || !slices.Equal(got, want) {
		return Fact{}, bad("Decision: kind %d key %q has targets %v, not %v", d.Kind, key, want, d.Targets)
	}
	if strings.Contains(key, "|") {
		return Fact{}, bad("Decision: key %q", key)
	}
	return assemble(Decision, key+"|"+value, u(d.ProposalID), u(uint64(d.Kind)), u(d.Seq), textHash(key), textHash(value),
		u(d.ExecutedAt))
}

// checkDecision is Decisions.receive's reading of the payload.
func checkDecision(f Fact) error {
	key, value, ok := strings.Cut(f.Payload, "|")
	if !ok || len(key) > maxDecisionKey || len(value) > maxDecisionText ||
		f.Fields[3] != textHash(key) || f.Fields[4] != textHash(value) {
		return bad("Decision: payload does not match its hashes")
	}
	return nil
}

// SignerSetMessage is the vault's message of a SignerSet certificate.
func (f Fact) SignerSetMessage() (eip712.SignerSet, error) {
	members, err := parseMembers(f.Payload)
	if err != nil || f.Type != SignerSet || len(f.Fields) != 2 {
		return eip712.SignerSet{}, bad("SignerSet: not a signer set")
	}
	return vaultSet(members, f.u64(0), f.Fields[1] == "1"), nil
}
