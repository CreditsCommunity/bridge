// What the attack suite (plan Task 39) does with a coalition's own keys: the harness made them, so it can sign and send
// by hand what the coalition's software would not. Test keys only, read into memory and written nowhere.

package harness

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

// signerKeys are the signing keys of the founders ids, in the ascending order of their addresses, which every contract
// wants of the signatures.
func (e *Env) signerKeys(ctx context.Context, ids []int) ([]*ecdsa.PrivateKey, error) {
	var keys []*ecdsa.PrivateKey
	for _, i := range ids {
		f := e.founders[i]
		raw, err := run(ctx, f.user, nil, nil, "cat", filepath.Join(f.dir, "keys", "signer.key"))
		if err != nil {
			return nil, fmt.Errorf("the signing key of relayer %d cannot be read", i+1)
		}
		k, err := crypto.HexToECDSA(strings.TrimSpace(string(raw)))
		if err != nil {
			return nil, fmt.Errorf("the signing key of relayer %d does not parse", i+1)
		}
		keys = append(keys, k)
	}
	sortKeys(keys)
	return keys, nil
}

func sortKeys(keys []*ecdsa.PrivateKey) {
	slices.SortFunc(keys, func(a, b *ecdsa.PrivateKey) int {
		x, y := crypto.PubkeyToAddress(a.PublicKey), crypto.PubkeyToAddress(b.PublicKey)
		return bytes.Compare(x[:], y[:])
	})
}

func signAll(keys []*ecdsa.PrivateKey, digest [32]byte) ([][65]byte, error) {
	var sigs [][65]byte
	for _, k := range keys {
		sig, err := crypto.Sign(digest[:], k)
		if err != nil {
			return nil, err
		}
		sig[64] += 27
		sigs = append(sigs, [65]byte(sig))
	}
	return sigs, nil
}

// ForgeCert has the founders ids sign f and relays it to the contract to, as anyone may.
func (e *Env) ForgeCert(ctx context.Context, to contracts.Common, f cert.Fact, ids ...int) (contracts.RelayResult, error) {
	sigs, err := e.certSigs(ctx, f, ids)
	if err != nil {
		return contracts.RelayResult{}, err
	}
	return to.Relay(ctx, cert.Signed{Fact: f, Sigs: sigs})
}

// ReportMint has the founders ids sign f, a Mint, and reports the signatures to Mint, as anyone may.
func (e *Env) ReportMint(ctx context.Context, f cert.Fact, ids ...int) (string, error) {
	sigs, err := e.certSigs(ctx, f, ids)
	if err != nil {
		return "", err
	}
	return e.Ten.Mint.ReportMintSigs(ctx, f, sigs)
}

// certSigs are the signatures of the founders ids of a certificate.
func (e *Env) certSigs(ctx context.Context, f cert.Fact, ids []int) ([][65]byte, error) {
	keys, err := e.signerKeys(ctx, ids)
	if err != nil {
		return nil, err
	}
	bridge, err := Key(e.Contracts.Registry)
	if err != nil {
		return nil, err
	}
	return signAll(keys, cert.Digest(chainID, f, bridge, e.Vault))
}

// vaultSigs are the signatures of the founders ids of a message of the vault.
func (e *Env) vaultSigs(ctx context.Context, m eip712.Message, ids []int) ([][]byte, error) {
	keys, err := e.signerKeys(ctx, ids)
	if err != nil {
		return nil, err
	}
	sigs, err := signAll(keys, eip712.Digest(eip712.VaultDomain(big.NewInt(chainID), e.Vault), m))
	if err != nil {
		return nil, err
	}
	out := make([][]byte, len(sigs))
	for i := range sigs {
		out[i] = sigs[i][:]
	}
	return out, nil
}

type claimTuple struct {
	WithdrawalId uint64
	Kind         uint8
	To           common.Address
	Amount       *big.Int
	CreditsTo    [32]byte
	FallbackTo   common.Address
}

type unpauseTuple struct {
	Nonce     uint64
	Unfounded bool
}

// VaultClaim has the founders ids sign the claim and sends it to the vault. The refusal is the name of the vault's
// error when the vault would not take it, and then nothing is sent.
func (e *Env) VaultClaim(ctx context.Context, c eip712.Claim, ids ...int) (refusal string, err error) {
	sigs, err := e.vaultSigs(ctx, c, ids)
	if err != nil {
		return "", err
	}
	return e.vaultTry(ctx, "claim", claimTuple{c.WithdrawalID, c.Kind, c.To, c.Amount, c.CreditsTo, c.Fallback}, sigs)
}

// VaultUnpause has the founders ids sign an unpause and sends it to the vault, as VaultClaim does.
func (e *Env) VaultUnpause(ctx context.Context, nonce uint64, ids ...int) (refusal string, err error) {
	m := eip712.Unpause{Nonce: nonce, Unfounded: true}
	sigs, err := e.vaultSigs(ctx, m, ids)
	if err != nil {
		return "", err
	}
	return e.vaultTry(ctx, "unpause", unpauseTuple{m.Nonce, m.Unfounded}, sigs)
}

func (e *Env) vaultTry(ctx context.Context, method string, args ...any) (string, error) {
	data, err := e.vaultABI.Pack(method, args...)
	if err != nil {
		return "", err
	}
	from := TestUser("coalition").Address
	if err := e.Anvil.fund(ctx, from); err != nil {
		return "", err
	}
	var out hexutil.Bytes
	err = e.Anvil.call(ctx, &out, "eth_call",
		map[string]any{"from": from, "to": e.Vault, "data": hexutil.Bytes(data)}, "latest")
	if err != nil {
		if name, ok := revertName(e.vaultABI, err); ok {
			return name, nil
		}
		return "", err
	}
	_, err = e.Anvil.send(ctx, from, &e.Vault, data, nil)
	return "", err
}

// revertName is the name of the contract's error that a call was reverted with.
func revertName(contract abi.ABI, err error) (string, bool) {
	var data rpc.DataError
	if !errors.As(err, &data) {
		return "", false
	}
	text, ok := data.ErrorData().(string)
	if !ok {
		return "", false
	}
	raw, derr := hexutil.Decode(text)
	if derr != nil || len(raw) < 4 {
		return "", false
	}
	for name, e := range contract.Errors {
		if bytes.Equal(e.ID[:4], raw[:4]) {
			return name, true
		}
	}
	return "", false
}

// VaultPauseLevels says whether the vault is paused, and whether in full.
func (e *Env) VaultPauseLevels(ctx context.Context) (paused, full bool, err error) {
	if err = e.Anvil.view(ctx, e.vaultABI, e.Vault, &paused, "paused"); err != nil {
		return
	}
	err = e.Anvil.view(ctx, e.vaultABI, e.Vault, &full, "isFullyPaused")
	return
}

// ApproveUnpauseAs has the node wallet of founder i approve the unpause of Token.
func (e *Env) ApproveUnpauseAs(ctx context.Context, i int, nonce uint64) error {
	token, err := Key(e.Contracts.Token)
	if err != nil {
		return err
	}
	return contracts.NewToken(e.Credits.Node, e.founders[i].node, token, maxFee).ApproveUnpause(ctx, nonce, true)
}
