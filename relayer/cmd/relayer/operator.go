// Command relayer: the operator's setup commands (spec 5.14). They run in this process, not through the control
// socket, and only while the relayer does not: each first takes the store's lock.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	nodeTimeout = 30 * time.Second
	// maxLag is how far the node's last block may be from this machine's clock for genesis-sign.
	maxLag      = time.Minute
	bondPayment = "bond/payment"
)

// link is what the commands talk to.
type link struct {
	chain     credits.Chain
	ten       contracts.Ten
	node      *credits.Node // nil: none to configure
	vault     evm.VaultReader
	finalized func(context.Context) (uint64, error) // the finalized Polygon block
	pol       func(context.Context, common.Address) (*big.Int, error)
}

type operator struct {
	in      io.Reader
	out     io.Writer
	now     func() time.Time
	load    func(path string) (config.Config, error)
	connect func(ctx context.Context, cfg config.Config, node *keys.NodeKey) (link, error)
	version func() (string, error)

	loadSetup func(path string) (config.Config, error) // of setup and keys: see loadSetupConfig
	terminal  func() bool                              // whether in is a terminal
	confirm   func() error                             // when set, asked before anything is spent
}

// session is a command's configuration, keys and locked store.
type session struct {
	cfg    config.Config
	node   *keys.NodeKey
	signer *keys.ECKey
	bridge [32]byte // Registry's key
	store  *store.Store
}

const usage = "usage: relayer setup|keys|keygen|bind-typed-data|bond|apply|lock-bond|genesis-sign|submitter-calldata -config file ..."

func (o *operator) run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	commands := map[string]func(context.Context, *flag.FlagSet, []string) error{
		"keygen": o.keygen, "bind-typed-data": o.bindTypedDataCommand, "bond": o.bond, "apply": o.apply,
		"lock-bond": o.lockBond, "genesis-sign": o.genesisSign, "submitter-calldata": o.submitterCalldata,
		"setup": o.setup, "keys": o.keys,
	}
	cmd, ok := commands[args[0]]
	if !ok {
		return errors.New(usage)
	}
	fl := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fl.SetOutput(o.out)
	fl.String("config", "", "configuration file")
	return cmd(ctx, fl, args[1:])
}

func parse(fl *flag.FlagSet, args []string) error {
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() != 0 {
		return fmt.Errorf("%s: unexpected argument %q", fl.Name(), fl.Arg(0))
	}
	return nil
}

func (o *operator) loadConfig(fl *flag.FlagSet) (config.Config, error) {
	path := fl.Lookup("config").Value.String()
	if path == "" {
		return config.Config{}, errors.New("-config is needed")
	}
	return o.load(path)
}

var errRunning = errors.New("relayer running: use relayer ctl")

// open checks the keys, loads the node and signing keys and takes the store's lock.
func (o *operator) open(cfg config.Config) (*session, error) {
	s := &session{cfg: cfg}
	var err error
	if s.bridge, err = contractKey("contracts.registry", cfg.Contracts.Registry); err != nil {
		return nil, err
	}
	files := []string{cfg.Credits.NodeKeyFile, cfg.Polygon.SignerKeyFile, cfg.Polygon.SubmitterKeyFile}
	files = slices.DeleteFunc(files, func(p string) bool { return p == "" })
	if err := keys.CheckIsolation(cfg.Keys, files, os.Getuid(), lookupUser); err != nil {
		return nil, err
	}
	if s.node, err = keys.LoadNodeKey(cfg.Credits.NodeKeyFile); err != nil {
		return nil, err
	}
	if s.signer, err = keys.LoadECKey(cfg.Polygon.SignerKeyFile); err != nil {
		return nil, err
	}
	s.store, err = store.Open(cfg.Store.Path, store.Identity{ChainID: cfg.Polygon.ChainID, Registry: s.bridge,
		NodeWallet: s.node.Public()})
	if errors.Is(err, store.ErrLocked) {
		return nil, errRunning
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

func lookupUser(name string) (int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(u.Uid)
}

// session parses the flags, then opens.
func (o *operator) session(fl *flag.FlagSet, args []string) (*session, error) {
	if err := parse(fl, args); err != nil {
		return nil, err
	}
	cfg, err := o.loadConfig(fl)
	if err != nil {
		return nil, err
	}
	return o.open(cfg)
}

func contractKey(name, s string) (out [32]byte, err error) {
	b, err := base58.Decode(s)
	if err != nil || len(b) != 32 {
		return out, fmt.Errorf("%s: not a contract address in base58", name)
	}
	out = [32]byte(b)
	if out == ([32]byte{}) {
		return out, fmt.Errorf("%s: zero address", name)
	}
	return out, nil
}

func address(name, s string) (common.Address, error) {
	if !common.IsHexAddress(s) || !strings.HasPrefix(s, "0x") || common.HexToAddress(s) == (common.Address{}) {
		return common.Address{}, fmt.Errorf("%s: not a 0x address", name)
	}
	return common.HexToAddress(s), nil
}

func signature65(name, s string) (out [65]byte, err error) {
	b, err := hexutil.Decode(s)
	if err != nil || len(b) != 65 {
		return out, fmt.Errorf("%s: not a 65-byte signature in 0x hex", name)
	}
	return [65]byte(b), nil
}

// ---- keygen -----------------------------------------------------------------------------------

func (o *operator) keygen(_ context.Context, fl *flag.FlagSet, args []string) error {
	out := fl.String("out", "", "new key file")
	if err := parse(fl, args); err != nil {
		return err
	}
	if *out == "" {
		return errors.New("keygen: -out is needed")
	}
	if fl.Lookup("config").Value.String() != "" {
		cfg, err := o.loadConfig(fl)
		if err != nil {
			return err
		}
		// a relayer that never ran has no store to lock
		if _, err := os.Stat(cfg.Store.Path); !errors.Is(err, fs.ErrNotExist) {
			s, err := o.open(cfg)
			if err != nil {
				return err
			}
			defer s.store.Close()
		}
	}
	k, err := keys.GenerateECKey(*out)
	if err != nil {
		return err
	}
	fmt.Fprintln(o.out, k.Address().Hex())
	return nil
}

// ---- bind-typed-data --------------------------------------------------------------------------

type bindOutput struct {
	TypedData       json.RawMessage `json:"typedData"`
	Digest          string          `json:"digest"`
	SignerSignature string          `json:"signerSignature"`
}

// bindTypedData is the Bind message for the Polygon wallet to sign (eth_signTypedData_v4), with the signing key's own
// signature of it. Bonds has no digest getter: it is computed here, as testvectors/bind.json has it.
func bindTypedData(signer *keys.ECKey, m eip712.Bind) (bindOutput, error) {
	d := eip712.BindDomain(m.ChainID)
	typed, err := eip712.TypedDataJSON(d, m)
	if err != nil {
		return bindOutput{}, err
	}
	digest := eip712.Digest(d, m)
	sig, err := signer.SignDigest(digest)
	if err != nil {
		return bindOutput{}, err
	}
	return bindOutput{TypedData: typed, Digest: hexutil.Encode(digest[:]),
		SignerSignature: hexutil.Encode(sig[:])}, nil
}

// bindMessage is the Bind of this relayer's node wallet and signing key.
func (s *session) bindMessage(wallet common.Address, csReturn [32]byte, nonce uint64) eip712.Bind {
	return eip712.Bind{NodeWallet: s.node.Public(), EvmWallet: wallet, EvmSigner: s.signer.Address(), CsReturn: csReturn,
		ChainID: new(big.Int).SetUint64(s.cfg.Polygon.ChainID), CreditsContract: s.bridge, Nonce: nonce}
}

// wallet parses -evm-wallet: never the signing key.
func (s *session) wallet(text string) (common.Address, error) {
	a, err := address("-evm-wallet", text)
	if err == nil && a == s.signer.Address() {
		err = errors.New("-evm-wallet: the Polygon wallet must not be the signing key")
	}
	return a, err
}

// checkWalletSig refuses a signature that is not the wallet's over m, before anything is spent on it.
func (s *session) checkWalletSig(m eip712.Bind, sig [65]byte) error {
	who, err := eip712.Recover(eip712.Digest(eip712.BindDomain(m.ChainID), m), sig)
	if err != nil || who != m.EvmWallet {
		return fmt.Errorf("-wallet-sig: not the signature of %s over the Bind with nonce %d (see bind-typed-data)",
			m.EvmWallet, m.Nonce)
	}
	return nil
}

func (o *operator) bindTypedDataCommand(ctx context.Context, fl *flag.FlagSet, args []string) error {
	walletText := fl.String("evm-wallet", "", "the Polygon wallet of the bond")
	retText := fl.String("cs-return", "", "Credits wallet the bond returns to")
	nonceText := fl.String("nonce", "", "Bind nonce (default: Registry's getApplyNonce)")
	s, err := o.session(fl, args)
	if err != nil {
		return err
	}
	defer s.store.Close()
	wallet, err := s.wallet(*walletText)
	if err != nil {
		return err
	}
	csReturn, err := contractKey("-cs-return", *retText)
	if err != nil {
		return err
	}
	var nonce uint64
	if *nonceText != "" {
		if nonce, err = strconv.ParseUint(*nonceText, 10, 63); err != nil {
			return errors.New("-nonce: not a number")
		}
	} else {
		l, err := o.dial(ctx, s.cfg, s)
		if err != nil {
			return err
		}
		if nonce, err = applyNonce(ctx, l, s.node.Public()); err != nil {
			return err
		}
	}
	out, err := bindTypedData(s.signer, s.bindMessage(wallet, csReturn, nonce))
	if err != nil {
		return err
	}
	return o.printJSON(out)
}

func (o *operator) printJSON(v any) error {
	enc := json.NewEncoder(o.out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func applyNonce(ctx context.Context, l link, node [32]byte) (uint64, error) {
	if l.ten.Registry == nil {
		return 0, errors.New("contracts.registry is not configured")
	}
	n, err := l.ten.Registry.ApplyNonce(ctx, node)
	if err != nil {
		return 0, fmt.Errorf("getApplyNonce: %w", err)
	}
	return n, nil
}

// ---- spending ----------------------------------------------------------------------------------

// spending prints what is about to be sent, and refuses when the wallet cannot pay it with the fee.
func (o *operator) spending(ctx context.Context, s *session, l link, what string, amount units.CS, target string) error {
	fee, err := units.ParseCS(s.cfg.Credits.MaxFeeCS)
	if err != nil {
		return fmt.Errorf("credits.max_fee_cs: %w", err)
	}
	fmt.Fprintf(o.out, "%s: %s CS (and a fee of at most %s CS) from %s to %s\nnetwork: Credits node %s, Polygon chain %d\n",
		what, amount, fee, base58.Encode(pub(s.node)), target, s.cfg.Credits.NodeAPI, s.cfg.Polygon.ChainID)
	balance, err := l.chain.Balance(ctx, s.node.Public())
	if err != nil {
		return fmt.Errorf("balance: %w", err)
	}
	if balance < amount+fee {
		return fmt.Errorf("balance %s CS is less than %s CS with the fee", balance, amount+fee)
	}
	if o.confirm != nil {
		return o.confirm()
	}
	return nil
}

// dial is connect for a command that holds the store: what it sends goes through the wallet's allocator, with its
// inner ids recorded.
func (o *operator) dial(ctx context.Context, cfg config.Config, s *session) (link, error) {
	l, err := o.connect(ctx, cfg, s.node)
	if err != nil || l.node == nil {
		return l, err
	}
	return l, l.node.SetWallet(credits.WalletOptions{Store: s.store})
}

func pub(k *keys.NodeKey) []byte { p := k.Public(); return p[:] }

// bondsLink connects and needs Bonds (and Registry) of the first wave.
func (o *operator) bondsLink(ctx context.Context, s *session) (link, error) {
	if _, err := contractKey("contracts.bonds", s.cfg.Contracts.Bonds); err != nil {
		return link{}, err
	}
	l, err := o.dial(ctx, s.cfg, s)
	if err != nil {
		return link{}, err
	}
	if l.ten.Bonds == nil || l.ten.Registry == nil || l.chain == nil {
		return link{}, errors.New("Registry and Bonds are needed")
	}
	return l, nil
}

// bondsGenesis is the check of loops.BondsGenesis before a command puts CS into Bonds or locks a bond.
func (o *operator) bondsGenesis(ctx context.Context, s *session, l link, published *[32]byte, lock bool) error {
	p, err := publish.New(s.cfg.Publish.Dir, s.cfg.Polygon.ChainID, s.bridge)
	if err != nil {
		return err
	}
	return loops.BondsGenesis{Bonds: l.ten.Bonds, Registry: l.ten.Registry, Store: s.store, Pub: p, Bridge: s.bridge,
		Published: published}.Check(ctx, lock)
}

// bondDeposit is what Bonds holds of node that is not yet a bond.
func bondDeposit(ctx context.Context, l link, node [32]byte) (units.CS, error) {
	deposits, ok := l.ten.Bonds.(contracts.BondDeposits)
	if !ok {
		return 0, errors.New("Bonds gives no deposit")
	}
	deposit, err := deposits.BondDeposit(ctx, node)
	if err != nil {
		return 0, fmt.Errorf("getBondDeposit: %w", err)
	}
	return deposit, nil
}

// payment is a payment to Bonds that was sent and not yet seen in getBondDeposit.
type payment struct{ Before, Amount units.CS }

func (o *operator) bond(ctx context.Context, fl *flag.FlagSet, args []string) error {
	walletText := fl.String("evm-wallet", "", "the Polygon wallet of the bond")
	retText := fl.String("cs-return", "", "Credits wallet the bond returns to")
	sigText := fl.String("wallet-sig", "", "the Polygon wallet's Bind signature")
	nonceText := fl.String("nonce", "", "Bind nonce of -wallet-sig (default: Registry's getApplyNonce)")
	failed := fl.Bool("previous-payment-failed", false,
		"the earlier payment of unknown outcome did not happen (check the wallet's history first)")
	s, err := o.session(fl, args)
	if err != nil {
		return err
	}
	defer s.store.Close()
	wallet, err := s.wallet(*walletText)
	if err != nil {
		return err
	}
	csReturn, err := contractKey("-cs-return", *retText)
	if err != nil {
		return err
	}
	sig, err := signature65("-wallet-sig", *sigText)
	if err != nil {
		return err
	}
	l, err := o.bondsLink(ctx, s)
	if err != nil {
		return err
	}
	node := s.node.Public()
	var nonce uint64
	if *nonceText != "" {
		if nonce, err = strconv.ParseUint(*nonceText, 10, 63); err != nil {
			return errors.New("-nonce: not a number")
		}
	} else if nonce, err = applyNonce(ctx, l, node); err != nil {
		return err
	}
	return o.payAndBind(ctx, s, l, s.bindMessage(wallet, csReturn, nonce), sig, *failed)
}

// payAndBind pays the missing part of the bond and binds it to the Bind m, which the wallet signed with sig.
// previousFailed is the operator's word that an earlier payment of unknown outcome did not happen.
func (o *operator) payAndBind(ctx context.Context, s *session, l link, m eip712.Bind, sig [65]byte,
	previousFailed bool) error {
	node, wallet, csReturn, nonce := s.node.Public(), m.EvmWallet, m.CsReturn, m.Nonce
	if err := s.checkWalletSig(m, sig); err != nil {
		return err
	}

	// what Bonds already holds
	bound, has, err := l.ten.Bonds.Bond(ctx, node)
	if err != nil {
		return fmt.Errorf("getBond: %w", err)
	}
	key, keyed, err := l.ten.Bonds.Key(ctx, s.signer.Address())
	if err != nil {
		return fmt.Errorf("getKey: %w", err)
	}
	if keyed && key.NodeWallet != node {
		return errors.New("the signing key is bound to another node wallet")
	}
	if has {
		if bound.EvmWallet == wallet && bound.CsReturn == csReturn && keyed {
			fmt.Fprintf(o.out, "already bonded: %s CS\n", bound.BondCS)
			return s.store.DeleteReport(bondPayment)
		}
		return fmt.Errorf("Bonds already has a bond of this node wallet, for %s: it is not this one", bound.EvmWallet)
	}

	// pay only the missing part
	params, err := l.ten.Bonds.Params(ctx)
	if err != nil {
		return fmt.Errorf("Bonds' params: %w", err)
	}
	want, err := units.ParseCS(params["bondAmount"])
	if err != nil || want <= 0 {
		return errors.New("Bonds' bondAmount is not readable")
	}
	deposit, err := bondDeposit(ctx, l, node)
	if err != nil {
		return err
	}
	if data, found, err := s.store.Report(bondPayment); err != nil {
		return err
	} else if found {
		var p payment
		if err := json.Unmarshal(data, &p); err != nil {
			return fmt.Errorf("bond: the recorded payment: %w", store.ErrCorrupt)
		}
		if deposit < p.Before+p.Amount && !previousFailed {
			return fmt.Errorf("the outcome of an earlier payment of %s CS to Bonds is unknown, and getBondDeposit shows "+
				"%s CS: wait, or check the wallet's history; only if it did not happen, run again with "+
				"-previous-payment-failed", p.Amount, deposit)
		}
		if err := s.store.DeleteReport(bondPayment); err != nil {
			return err
		}
	}
	if missing := want - deposit; missing > 0 {
		if err := o.spending(ctx, s, l, "paying the bond", missing, "Bonds "+s.cfg.Contracts.Bonds); err != nil {
			return err
		}
		if err := o.bondsGenesis(ctx, s, l, nil, false); err != nil {
			return err
		}
		data, err := json.Marshal(payment{deposit, missing})
		if err != nil {
			return err
		}
		// kept before the money leaves: a run cut here does not pay twice
		if err := s.store.PutReport(bondPayment, data); err != nil {
			return err
		}
		if err := l.ten.Bonds.PayBond(ctx, missing); err != nil {
			if !errors.Is(err, credits.ErrOutcomeUnknown) {
				return errors.Join(fmt.Errorf("paying the bond: %w", err), s.store.DeleteReport(bondPayment))
			}
			return fmt.Errorf("paying the bond: %w; run again later", err)
		}
		if deposit, err = bondDeposit(ctx, l, node); err != nil {
			return fmt.Errorf("the payment was sent; %w; run again later", err)
		}
		if deposit < want {
			return fmt.Errorf("the payment was sent and Bonds shows %s of %s CS: run again later", deposit, want)
		}
		if err := s.store.DeleteReport(bondPayment); err != nil {
			return err
		}
	}

	signerSig, err := s.signer.SignDigest(eip712.Digest(eip712.BindDomain(m.ChainID), m))
	if err != nil {
		return err
	}
	if err := o.spending(ctx, s, l, "bindBond", 0, "Bonds "+s.cfg.Contracts.Bonds); err != nil {
		return err
	}
	if err := o.bondsGenesis(ctx, s, l, nil, false); err != nil {
		return err
	}
	if err := l.ten.Bonds.BindBond(ctx, contracts.BindArgs{NodeWallet: node, EvmWallet: wallet,
		EvmSigner: s.signer.Address(), CsReturn: csReturn, Nonce: nonce, WalletSig: sig,
		SignerSig: signerSig[:]}); err != nil {
		return fmt.Errorf("bindBond: %w", err)
	}
	if bound, has, err = l.ten.Bonds.Bond(ctx, node); err != nil || !has {
		return fmt.Errorf("bindBond was sent and getBond shows no bond yet (%v): run again later", err)
	}
	fmt.Fprintf(o.out, "bonded: %s CS\n", bound.BondCS)
	return nil
}

func (o *operator) apply(ctx context.Context, fl *flag.FlagSet, args []string) error {
	url := fl.String("signature-url", "", "https address of this relayer's published files")
	api := fl.String("node-api", "", "host:port of this relayer's node API, for the full-node check")
	sigText := fl.String("wallet-sig", "", "the Polygon wallet's Bind signature with Registry's getApplyNonce")
	s, err := o.session(fl, args)
	if err != nil {
		return err
	}
	defer s.store.Close()
	if !strings.HasPrefix(*url, "https://") {
		return errors.New("-signature-url: an https URL is needed")
	}
	if host, port, ok := strings.Cut(*api, ":"); !ok || host == "" || port == "" {
		return errors.New("-node-api: host:port is needed")
	}
	sig, err := signature65("-wallet-sig", *sigText)
	if err != nil {
		return err
	}
	l, err := o.bondsLink(ctx, s)
	if err != nil {
		return err
	}
	return o.sendApplication(ctx, s, l, *url, *api, sig)
}

// hasApplied reports whether Registry holds this node wallet as an applicant or an active relayer.
func hasApplied(ctx context.Context, l link, node [32]byte) (bool, error) {
	list, err := l.ten.Registry.Relayers(ctx)
	if err != nil {
		return false, fmt.Errorf("getRelayers: %w", err)
	}
	return slices.ContainsFunc(list, func(r contracts.Relayer) bool {
		return r.NodeWallet == node && (r.Status == contracts.RelayerApplied || r.Status == contracts.RelayerActive)
	}), nil
}

// sendApplication is applyRelayer with the bond's wallet and return address.
func (o *operator) sendApplication(ctx context.Context, s *session, l link, url, api string, sig [65]byte) error {
	node := s.node.Public()
	applied := func() (bool, error) { return hasApplied(ctx, l, node) }
	if done, err := applied(); err != nil || done {
		if done {
			fmt.Fprintln(o.out, "already applied")
		}
		return err
	}
	b, has, err := l.ten.Bonds.Bond(ctx, node)
	if err != nil {
		return fmt.Errorf("getBond: %w", err)
	}
	if !has {
		return errors.New("no bond of this node wallet: run bond first")
	}
	nonce, err := applyNonce(ctx, l, node)
	if err != nil {
		return err
	}
	m := s.bindMessage(b.EvmWallet, b.CsReturn, nonce)
	if err := s.checkWalletSig(m, sig); err != nil {
		return err
	}
	signerSig, err := s.signer.SignDigest(eip712.Digest(eip712.BindDomain(m.ChainID), m))
	if err != nil {
		return err
	}
	version, err := o.version()
	if err != nil {
		return fmt.Errorf("version: %w", err)
	}
	fmt.Fprintf(o.out, "applying as %s, version %s\n", s.signer.Address(), version)
	if err := o.spending(ctx, s, l, "applyRelayer", 0, "Registry "+s.cfg.Contracts.Registry); err != nil {
		return err
	}
	if _, err := l.ten.Registry.ApplyRelayer(ctx, contracts.Application{EvmWallet: b.EvmWallet,
		EvmSigner: s.signer.Address(), CsReturn: b.CsReturn, SignatureURL: url, NodeAPI: api, Version: version,
		WalletSig: sig, SignerSig: signerSig}); err != nil {
		return fmt.Errorf("applyRelayer: %w", err)
	}
	if done, err := applied(); err != nil || !done {
		return fmt.Errorf("applyRelayer was sent and Registry does not show the applicant yet (%v): run again later", err)
	}
	fmt.Fprintln(o.out, "applied")
	return nil
}

func (o *operator) lockBond(ctx context.Context, fl *flag.FlagSet, args []string) error {
	hashText := fl.String("genesis-hash", "", "the published genesis hash, 0x hex")
	s, err := o.session(fl, args)
	if err != nil {
		return err
	}
	defer s.store.Close()
	want, err := hexutil.Decode(*hashText)
	if err != nil || len(want) != 32 {
		return errors.New("-genesis-hash: a 32-byte hash in 0x hex is needed")
	}
	l, err := o.bondsLink(ctx, s)
	if err != nil {
		return err
	}
	published := [32]byte(want)
	if err := o.bondsGenesis(ctx, s, l, &published, true); err != nil {
		return err
	}
	node := s.node.Public()
	b, ok, err := l.ten.Bonds.Bond(ctx, node)
	if err != nil {
		return fmt.Errorf("getBond: %w", err)
	}
	if !ok {
		return errors.New("no bond of this node wallet")
	}
	if b.Locked {
		fmt.Fprintln(o.out, "already locked")
		return nil
	}
	if err := o.spending(ctx, s, l, "lockBond of the "+b.BondCS.String()+" CS bond", 0,
		"Bonds "+s.cfg.Contracts.Bonds); err != nil {
		return err
	}
	// asked again right before sending
	if err := o.bondsGenesis(ctx, s, l, &published, true); err != nil {
		return err
	}
	if err := l.ten.Bonds.LockBond(ctx); err != nil {
		return fmt.Errorf("lockBond: %w", err)
	}
	if b, ok, err = l.ten.Bonds.Bond(ctx, node); err != nil || !ok || !b.Locked {
		return fmt.Errorf("lockBond was sent and getBond does not show it yet (%v): run again later", err)
	}
	fmt.Fprintln(o.out, "locked")
	return nil
}

// ---- genesis-sign ------------------------------------------------------------------------------

func (o *operator) genesisSign(ctx context.Context, fl *flag.FlagSet, args []string) error {
	names := []string{"token", "mint", "custody", "bonds", "exchange", "attest", "tally", "rewards", "gov"}
	flags := map[string]*string{}
	for _, n := range names {
		flags[n] = fl.String(n, "", "contract address")
	}
	vaultText := fl.String("vault", "", "the Polygon vault")
	priceText := fl.String("conservative-price", "", "USDC for one CS")
	t0Text := fl.String("t0", "", "t0 in ms, as another founder's genesis-sign showed it (default: that of the "+
		"genesis the other founders published, else the current hour)")
	yes := fl.Bool("yes", false, "sign without asking; only with -t0")
	byHand := fl.Bool(loops.ByHandFlag, false, "with a new or lost store whose public URL cannot be read, sign all "+
		"the same: this may make a second, different genesis signature")
	namedText := fl.String(namedGenesis, "", "sign the genesis of this hash although another founder published another one")
	if err := parse(fl, args); err != nil {
		return err
	}
	var named [32]byte
	if *namedText != "" {
		h, err := hexutil.Decode(*namedText)
		if err != nil || len(h) != 32 {
			return fmt.Errorf("-%s: not a genesis hash in 0x hex", namedGenesis)
		}
		named = [32]byte(h)
	}
	cfg, err := o.loadConfig(fl)
	if err != nil {
		return err
	}
	// the flags are the addresses; a configured one must agree
	c := &cfg.Contracts
	configured := map[string]*string{"token": &c.Token, "mint": &c.Mint, "custody": &c.Custody, "bonds": &c.Bonds,
		"exchange": &c.Exchange, "attest": &c.Attest, "tally": &c.Tally, "rewards": &c.Rewards, "gov": &c.Gov}
	keyOf := map[string][32]byte{}
	for _, n := range names {
		if keyOf[n], err = contractKey("-"+n, *flags[n]); err != nil {
			return err
		}
		if have := *configured[n]; have != "" && have != *flags[n] {
			return fmt.Errorf("-%s differs from contracts.%s of the configuration", n, n)
		}
		*configured[n] = *flags[n]
	}
	vault, err := address("-vault", *vaultText)
	if err != nil {
		return err
	}
	if cfg.Polygon.Vault != "" && common.HexToAddress(cfg.Polygon.Vault) != vault {
		return errors.New("-vault differs from polygon.vault of the configuration")
	}
	cfg.Polygon.Vault = vault.Hex()
	price, err := units.ParseCsUSDC(*priceText)
	if err != nil || price <= 0 {
		return errors.New("-conservative-price: a positive USDC amount is needed")
	}
	var t0 uint64
	// with nobody to stop it, a t0 taken from the clock: another founder's may be of the hour before or after
	if *yes && *t0Text == "" {
		return errors.New("-yes needs -t0: two founders who sign on the two sides of an hour would sign two geneses " +
			"that differ in t0 alone, and a genesis is signed once. The founders agree on one t0 (a full hour, in ms) " +
			"and each gives it with -t0")
	}
	if *t0Text != "" {
		if t0, err = strconv.ParseUint(*t0Text, 10, 63); err != nil || t0 == 0 {
			return errors.New("-t0: not a time in ms")
		}
	}

	s, err := o.open(cfg)
	if err != nil {
		return err
	}
	defer s.store.Close()
	l, err := o.dial(ctx, cfg, s)
	if err != nil {
		return err
	}
	if l.chain == nil || l.finalized == nil {
		return errors.New("the node and Polygon are needed")
	}
	if err := o.inSync(ctx, l.chain); err != nil {
		return err
	}
	block, err := l.finalized(ctx)
	if err != nil {
		return fmt.Errorf("Polygon's finalized block: %w", err)
	}
	// a genesis already signed keeps its t0
	signed, _, have, err := loops.SignedGenesis(s.store, s.bridge)
	if err != nil {
		return err
	}
	if have && t0 == 0 {
		v, _, err := loops.DecodeGenesis(signed)
		if err != nil {
			return err
		}
		t0 = v.T0
	}
	founders := loops.GenesisPeers{Registry: l.ten.Registry, ChainID: cfg.Polygon.ChainID, Bridge: s.bridge,
		Self: s.node.Public(), Founders: cfg.Relayer.Founders,
		Peers: publish.NewPeers(cfg.Polygon.ChainID, s.bridge, cfg.Relayer.AllowHTTPPeers)}
	published, err := loops.ReadGenesisPeers(ctx, founders)
	if err != nil {
		return err
	}
	if t0 == 0 {
		if from, ok := loops.PeerT0(published, named, o.now()); ok {
			t0 = from.Values.T0
			fmt.Fprintf(o.out, "t0 %d is taken from the genesis of founder %s\n", t0, base58.Encode(from.NodeWallet[:]))
		}
	}
	doc, err := loops.BuildGenesis(ctx, loops.GenesisSources{Ten: l.ten, Chain: l.chain, Vault: l.vault, Block: block,
		Bridge: s.bridge, Values: cert.GenesisValues{Token: keyOf["token"], Mint: keyOf["mint"],
			Custody: keyOf["custody"], Bonds: keyOf["bonds"], Exchange: keyOf["exchange"], Attest: keyOf["attest"],
			Tally: keyOf["tally"], Rewards: keyOf["rewards"], Gov: keyOf["gov"], Vault: vault,
			ConservativePrice: price, T0: t0}})
	if err != nil {
		return err
	}
	hash := doc.Fact.StructHash(s.bridge)
	if have && signed.StructHash(s.bridge) != hash {
		h := signed.StructHash(s.bridge)
		return fmt.Errorf("this relayer already signed another genesis, %s: a genesis is signed once",
			hexutil.Encode(h[:]))
	}
	o.show(s, doc, hash)
	self := s.signer.Address()
	if !slices.ContainsFunc(doc.Set0, func(m cert.Member) bool { return m.Signer == self && m.NodeWallet == s.node.Public() }) {
		return errors.New("this relayer (its signing key and node wallet) is not in set 0")
	}
	if named != ([32]byte{}) && named != hash {
		return fmt.Errorf("the genesis %s is not the one named with -%s, %s: nothing was signed", hexutil.Encode(hash[:]),
			namedGenesis, hexutil.Encode(named[:]))
	}
	differing := o.compare(published, doc, hash)
	if differing != nil && named != hash && !have {
		return differing
	}
	if !*yes {
		fmt.Fprint(o.out, "Compare the genesis hash above with the other founders before you sign.\n"+
			"A genesis is signed once and for ever. Type \"sign\" to sign: ")
		line, _ := bufio.NewReader(o.in).ReadString('\n')
		if strings.TrimSpace(line) != "sign" {
			return errors.New("not confirmed: nothing was signed")
		}
		// the question may have been open for long
		if named != hash && !have {
			if published, err = loops.ReadGenesisPeers(ctx, founders); err != nil {
				return err
			}
			if err := o.compare(published, doc, hash); err != nil {
				return err
			}
		}
	}
	p, err := publish.New(cfg.Publish.Dir, cfg.Polygon.ChainID, s.bridge)
	if err != nil {
		return err
	}
	if *byHand {
		fmt.Fprintf(o.out, "-%s: if a genesis of this relayer was signed and is lost, this makes a second, different "+
			"genesis signature\n", loops.ByHandFlag)
	}
	if err := loops.SignGenesis(loops.GenesisKeys{Store: s.store, Pub: p, Signer: s.signer, ChainID: cfg.Polygon.ChainID,
		Bridge: s.bridge, Own: ownGenesis(ctx, cfg, s.bridge), ByHand: *byHand}, doc); err != nil {
		return err
	}
	fmt.Fprintf(o.out, "signed and published: certs/Genesis/0.json, genesis %s\n", hexutil.Encode(hash[:]))
	return nil
}

// namedGenesis is the flag that goes past another founder's differing genesis.
const namedGenesis = "sign-genesis"

// compare prints what each other founder has published beside the genesis doc of hash, and refuses doc when one of them
// signed another: a genesis is signed once, so two that differ may never be brought together.
func (o *operator) compare(published []loops.FounderGenesis, doc loops.GenesisDoc, hash [32]byte) error {
	var differing []string
	fmt.Fprintln(o.out, "the other founders:")
	for _, g := range published {
		said := ""
		switch {
		case errors.Is(g.Err, publish.ErrPeerNotFound):
			said = "has published none yet"
		case errors.Is(g.Err, loops.ErrNotItsGenesis):
			said = "not a genesis signed by it, at " + g.URL
		case g.Err != nil:
			said = "could not be read: " + g.Err.Error()
		case g.Hash == hash:
			said = "signed the same genesis"
		default:
			said = fmt.Sprintf("signed another genesis, %s: %s", hexutil.Encode(g.Hash[:]),
				strings.Join(g.Differences(doc), "; "))
			differing = append(differing, "founder "+base58.Encode(g.NodeWallet[:])+" "+said)
		}
		fmt.Fprintln(o.out, clean("  "+base58.Encode(g.NodeWallet[:])+": "+said))
	}
	if differing == nil {
		return nil
	}
	mine := hexutil.Encode(hash[:])
	return errors.New(clean(fmt.Sprintf("this genesis is %s, and %s. Nothing was signed: a genesis is signed once, so "+
		"agree on one with the other founders first. -%s <hash> signs the genesis of that hash all the same",
		mine, strings.Join(differing, "; "), namedGenesis)))
}

// ownGenesis reads the genesis file of this relayer's public URL; nil when there is none to ask.
func ownGenesis(ctx context.Context, cfg config.Config, bridge [32]byte) func() (publish.CertFile, bool, error) {
	url := cfg.Publish.PublicURL
	if url == "" || cfg.Relayer.OwnURLUnreachable {
		return nil
	}
	return func() (publish.CertFile, bool, error) {
		ctx, cancel := context.WithTimeout(ctx, ownGenesisTimeout)
		defer cancel()
		peers := publish.NewSelfPeers(cfg.Polygon.ChainID, bridge, cfg.Relayer.AllowHTTPPeers)
		file, err := peers.Cert(ctx, url, cert.Genesis, "0")
		if errors.Is(err, publish.ErrPeerNotFound) {
			return file, false, nil
		}
		return file, err == nil, err
	}
}

const ownGenesisTimeout = 10 * time.Second

// inSync refuses a node whose last block is not of now: t0 is the chain's hour.
func (o *operator) inSync(ctx context.Context, c credits.Chain) error {
	st, err := c.Sync(ctx)
	if err != nil {
		return fmt.Errorf("node: %w", err)
	}
	b, err := c.Block(ctx, st.LastBlock)
	if err != nil {
		return fmt.Errorf("node: %w", err)
	}
	if lag := o.now().Sub(time.UnixMilli(b.TimeMs)); lag > maxLag || lag < -maxLag {
		return fmt.Errorf("the node's last block is %s from this clock: not in sync", lag.Round(time.Second))
	}
	return nil
}

func (o *operator) show(s *session, doc loops.GenesisDoc, hash [32]byte) {
	v := doc.Values
	b := func(k [32]byte) string { return base58.Encode(k[:]) }
	fmt.Fprintf(o.out, "GENESIS\nnetwork: Credits node %s, Polygon chain %d\ncontracts:\n", s.cfg.Credits.NodeAPI,
		s.cfg.Polygon.ChainID)
	for _, x := range []struct {
		name string
		key  [32]byte
	}{{"Token", v.Token}, {"Mint", v.Mint}, {"Custody", v.Custody}, {"Bonds", v.Bonds}, {"Exchange", v.Exchange},
		{"Registry", s.bridge}, {"Attest", v.Attest}, {"Tally", v.Tally}, {"Rewards", v.Rewards}, {"Gov", v.Gov}} {
		fmt.Fprintf(o.out, "  %-9s %s\n", x.name, b(x.key))
	}
	fmt.Fprintf(o.out, "vault: %s\nset 0 (%d members, %d signatures needed): signer, node wallet, Polygon wallet\n",
		v.Vault.Hex(), len(doc.Set0), len(doc.Set0)/2+1)
	for _, m := range doc.Set0 {
		fmt.Fprintf(o.out, "  %s %s %s\n", m.Signer.Hex(), b(m.NodeWallet), m.EvmWallet.Hex())
	}
	fmt.Fprintf(o.out, "cap: %s USDC\ndaily cap: %s USDC\nconservative price: %s USDC\nversions: %s\n",
		v.Cap, v.DailyCap, v.ConservativePrice, strings.Join(doc.Versions, ", "))
	fmt.Fprintf(o.out, "t0: %d (%s)\ngenesis hash: %s\n", v.T0,
		time.UnixMilli(int64(v.T0)).UTC().Format(time.RFC3339), hexutil.Encode(hash[:]))
}

// ---- submitter-calldata ------------------------------------------------------------------------

func (o *operator) submitterCalldata(_ context.Context, fl *flag.FlagSet, args []string) error {
	vaultText := fl.String("vault", "", "the Polygon vault (default: polygon.vault)")
	s, err := o.session(fl, args)
	if err != nil {
		return err
	}
	defer s.store.Close()
	text := *vaultText
	if text == "" {
		text = s.cfg.Polygon.Vault
	}
	vault, err := address("-vault", text)
	if err != nil {
		return err
	}
	k, err := keys.LoadECKey(s.cfg.Polygon.SubmitterKeyFile)
	if err != nil {
		return err
	}
	return o.printJSON(struct {
		To   string `json:"to"`
		Data string `json:"data"`
	}{vault.Hex(), hexutil.Encode(evm.SetSubmitterCalldata(k.Address()))})
}

// ---- the real world ----------------------------------------------------------------------------

func loadConfig(path string) (config.Config, error) {
	c, err := config.Load(path)
	if err != nil {
		return c, err
	}
	return c, c.Validate()
}

// connect builds the adapters of the configured contracts, and the vault's reader when a vault is known.
func connect(_ context.Context, cfg config.Config, node *keys.NodeKey) (link, error) {
	maxFee, err := maxFeeOf(cfg)
	if err != nil {
		return link{}, err
	}
	n := credits.Dial(cfg.Credits.NodeAPI, nodeTimeout)
	l := link{chain: n, node: n, pol: polOf(cfg.Polygon.RPC)}
	if l.ten, err = buildTen(cfg, n, node, maxFee); err != nil {
		return link{}, err
	}
	if cfg.Polygon.Vault == "" {
		return l, nil
	}
	var sources []evm.Source
	for _, url := range cfg.Polygon.RPC {
		src, err := evm.DialSource(url)
		if err != nil {
			return link{}, err
		}
		sources = append(sources, src)
	}
	m, err := evm.NewMulti(sources)
	if err != nil {
		return link{}, err
	}
	l.vault = evm.NewVaultReader(m, common.HexToAddress(cfg.Polygon.Vault))
	l.finalized = func(ctx context.Context) (uint64, error) {
		h, err := m.CommonFinalized(ctx)
		if err != nil {
			return 0, err
		}
		return h.Number.Uint64(), nil
	}
	return l, nil
}

// polOf reads a POL balance at the block all RPC sources hold as final; they are dialed when it is first asked.
func polOf(urls []string) func(context.Context, common.Address) (*big.Int, error) {
	return func(ctx context.Context, a common.Address) (*big.Int, error) {
		var sources []evm.Source
		for _, url := range urls {
			src, err := evm.DialSource(url)
			if err != nil {
				return nil, err
			}
			sources = append(sources, src)
		}
		m, err := evm.NewMulti(sources)
		if err != nil {
			return nil, err
		}
		h, err := m.CommonFinalized(ctx)
		if err != nil {
			return nil, err
		}
		return m.BalanceAt(ctx, a, h.Number)
	}
}

// executableHash is the running build, as Registry lists versions.
