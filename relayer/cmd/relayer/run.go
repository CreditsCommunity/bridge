package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
	"github.com/CreditsCommunity/bridge/relayer/internal/version"
)

func maxFeeOf(cfg config.Config) (uint16, error) {
	fee, err := strconv.ParseFloat(cfg.Credits.MaxFeeCS, 64)
	if err != nil {
		return 0, fmt.Errorf("credits.max_fee_cs: %w", err)
	}
	encoded := credits.EncodeMaxFee(fee)
	if err := credits.CheckMaxFee(encoded); err != nil {
		return 0, fmt.Errorf("credits.max_fee_cs: %w", err)
	}
	return encoded, nil
}

// buildTen is the adapters of the configured contracts; the others are nil.
func buildTen(cfg config.Config, n *credits.Node, key credits.Signer, maxFee uint16,
	opts ...contracts.Option) (ten contracts.Ten, err error) {
	c := cfg.Contracts
	for _, x := range []struct {
		name, text string
		set        func([32]byte)
	}{
		{"registry", c.Registry, func(a [32]byte) { ten.Registry = contracts.NewRegistry(n, key, a, maxFee, opts...) }},
		{"bonds", c.Bonds, func(a [32]byte) { ten.Bonds = contracts.NewBonds(n, key, a, maxFee, opts...) }},
		{"token", c.Token, func(a [32]byte) { ten.Token = contracts.NewToken(n, key, a, maxFee, opts...) }},
		{"mint", c.Mint, func(a [32]byte) { ten.Mint = contracts.NewMint(n, key, a, maxFee, opts...) }},
		{"custody", c.Custody, func(a [32]byte) { ten.Custody = contracts.NewCustody(n, key, a, maxFee, opts...) }},
		{"exchange", c.Exchange, func(a [32]byte) { ten.Exchange = contracts.NewExchange(n, key, a, maxFee, opts...) }},
		{"attest", c.Attest, func(a [32]byte) { ten.Attest = contracts.NewAttest(n, key, a, maxFee, opts...) }},
		{"tally", c.Tally, func(a [32]byte) { ten.Tally = contracts.NewTally(n, key, a, maxFee, opts...) }},
		{"rewards", c.Rewards, func(a [32]byte) { ten.Rewards = contracts.NewRewards(n, key, a, maxFee, opts...) }},
		{"gov", c.Gov, func(a [32]byte) { ten.Gov = contracts.NewGov(n, key, a, maxFee, opts...) }},
	} {
		if x.text == "" {
			continue
		}
		a, err := contractKey("contracts."+x.name, x.text)
		if err != nil {
			return ten, err
		}
		x.set(a)
	}
	return ten, nil
}

// mutedReads is the store of the paid reads; while mute holds, the budget reads as spent, so that a relayer that
// only watches pays for no read but the essential one.
type mutedReads struct {
	*store.Store
	budget int
	mute   func() bool
}

func (m mutedReads) TimedReads(day uint64) (int, units.CS, error) {
	if m.mute() {
		return m.budget, 0, nil
	}
	return m.Store.TimedReads(day)
}

// startChecks are the checks of `run` that need no key and no network, after the isolation of the keys.
func startChecks(cfg config.Config, log *slog.Logger, checkKernel func() error, faultsBuilt bool,
	faultsText string) error {
	if cfg.Replay.ExecutorJar != "" && !cfg.Replay.AllowUnconfined {
		if err := checkKernel(); err != nil {
			return fmt.Errorf("%w (replay.allow_unconfined = true runs it all the same)", err)
		}
	}
	if !faultsBuilt && faultsText != "" {
		log.Warn("RELAYER_FAULTS is set and this build has no faults: it is ignored")
	}
	return nil
}

func isolation(cfg config.Config) func() error {
	files := []string{cfg.Credits.NodeKeyFile, cfg.Polygon.SignerKeyFile, cfg.Polygon.SubmitterKeyFile}
	files = slices.DeleteFunc(files, func(p string) bool { return p == "" })
	return func() error { return keys.CheckIsolation(cfg.Keys, files, os.Getuid(), lookupUser) }
}

func runCommand(ctx context.Context, args []string, out io.Writer) error {
	fl := flag.NewFlagSet("run", flag.ContinueOnError)
	fl.SetOutput(out)
	path := fl.String("config", "", "configuration file")
	lost := fl.Bool("store-lost", false, "mark the store as lost or older: every new signature is first compared with "+
		"what this relayer published")
	found := fl.Bool("clear-store-lost", false, "remove that mark; if the store does lack a signature, this relayer "+
		"may then sign a second, different one and lose its bond")
	if err := parse(fl, args); err != nil {
		return err
	}
	if *path == "" {
		return errors.New("-config is needed")
	}
	cfg, err := loadConfig(*path)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(out, nil))
	mark := func(set bool) func(*store.Store) error {
		return func(st *store.Store) error {
			log.Warn("the operator changes the mark store-lost", "set", set)
			return st.SetFlag(relayer.FlagStoreLost, set)
		}
	}
	switch {
	case *lost && *found:
		return errors.New("-store-lost and -clear-store-lost exclude each other")
	case *lost || *found:
		return run(ctx, cfg, log, mark(*lost))
	}
	return run(ctx, cfg, log)
}

// run wires the relayer of cfg and runs it until ctx ends.
func run(ctx context.Context, cfg config.Config, log *slog.Logger, onStore ...func(*store.Store) error) error {
	text := os.Getenv("RELAYER_FAULTS")
	set, err := faults.Parse(text)
	if err != nil {
		return err
	}
	if err := startChecks(cfg, log, archive.CheckKernel, faults.Built, text); err != nil {
		return err
	}
	isolated := isolation(cfg)
	if err := isolated(); err != nil { // before a key is read
		return err
	}
	maxFee, err := maxFeeOf(cfg)
	if err != nil {
		return err
	}
	bridge, err := contractKey("contracts.registry", cfg.Contracts.Registry)
	if err != nil {
		return err
	}
	nodeKey, err := keys.LoadNodeKey(cfg.Credits.NodeKeyFile)
	if err != nil {
		return err
	}
	signer, err := keys.LoadECKey(cfg.Polygon.SignerKeyFile)
	if err != nil {
		return err
	}
	if err := cfg.ValidateSigner(signer.Address()); err != nil {
		return err
	}
	if err := cfg.ValidateFounders(nodeKey.Public()); err != nil {
		return err
	}
	var vault common.Address
	if cfg.Polygon.Vault != "" {
		if vault, err = address("polygon.vault", cfg.Polygon.Vault); err != nil {
			return err
		}
	}
	st, err := store.Open(cfg.Store.Path, store.Identity{ChainID: cfg.Polygon.ChainID, Vault: vault, Registry: bridge,
		NodeWallet: nodeKey.Public()})
	if errors.Is(err, store.ErrLocked) {
		return errRunning
	}
	if err != nil {
		return err
	}
	defer st.Close()
	for _, f := range onStore {
		if err := f(st); err != nil {
			return err
		}
	}
	hash, err := version.Hash()
	if err != nil {
		return err
	}

	var sources []evm.Source
	for _, url := range cfg.Polygon.RPC {
		src, err := evm.DialSource(url)
		if err != nil {
			return err
		}
		sources = append(sources, src)
	}
	polygon, err := evm.NewMulti(sources)
	if err != nil {
		return err
	}
	var reader evm.VaultReader
	var submitter evm.Submitter
	if vault != (common.Address{}) {
		reader = evm.NewVaultReader(polygon, vault)
		if cfg.Polygon.SubmitterKeyFile != "" {
			key, err := keys.LoadECKey(cfg.Polygon.SubmitterKeyFile)
			if err != nil {
				return err
			}
			if submitter, err = evm.NewSubmitterWithLog(sources, cfg.Polygon.ChainID, vault, key,
				loops.NewSentLog(st)); err != nil {
				return err
			}
		}
	}

	node := ownNode(cfg)
	if err := node.SetWallet(credits.WalletOptions{MaxInFlight: cfg.Credits.MaxInFlight, Store: st}); err != nil {
		return err
	}
	var started atomic.Pointer[relayer.Relayer]
	reads := mutedReads{Store: st, budget: cfg.Relayer.TimedReadsPerDay, mute: func() bool {
		r := started.Load()
		return r != nil && r.WatchOnly()
	}}
	raise := func(name string) {
		if r := started.Load(); r != nil {
			r.Raise(name)
		}
	}
	// two readers of the paid getters: the watchdog and the pause wait for no loop's read
	tenOf := func() (contracts.Ten, error) {
		timed := contracts.NewTimedReader(node, nodeKey, maxFee, reads, cfg.Relayer.TimedReadsPerDay, raise)
		return buildTen(cfg, node, nodeKey, maxFee, contracts.WithTimed(timed), contracts.WithLog(log))
	}
	ten, err := tenOf()
	if err != nil {
		return err
	}
	guardTen, err := tenOf()
	if err != nil {
		return err
	}

	pub, err := publish.New(cfg.Publish.Dir, cfg.Polygon.ChainID, bridge)
	if err != nil {
		return err
	}
	allowHTTP := cfg.Relayer.AllowHTTPPeers
	var replayer *archive.Replayer
	if cfg.Replay.ExecutorJar != "" {
		replayer = archive.NewReplayer(cfg.Replay, node, archive.WithProtected(archive.ProtectedPaths(cfg)))
	}
	r, err := relayer.New(relayer.Deps{Cfg: cfg, Store: st, Pub: pub,
		Peers: publish.NewPeers(cfg.Polygon.ChainID, bridge, allowHTTP),
		Own:   publish.NewSelfPeers(cfg.Polygon.ChainID, bridge, allowHTTP),
		Ten:   ten, GuardTen: guardTen, Chain: node, Polygon: polygon, Vault: reader, Submitter: submitter,
		NodeWallet: nodeKey.Public(), Wallet: node.Holder(nodeKey.Public()), Signer: signer, Replayer: replayer, Traces: evm.NewTracer(sources, vault, cfg.Polygon.TrustOneTraceSource, log),
		Clock: runClock(),
		Seed:  time.Now().UnixNano(), Faults: set, Version: hash, Log: log, Isolated: isolated})
	if err != nil {
		return err
	}
	started.Store(r)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	served := make(chan error, 1)
	go func() {
		err := pub.Serve(ctx, cfg)
		if err != nil {
			cancel() // a relayer whose files nobody reads does not run
		}
		served <- err
	}()
	log.Info("relayer running", "tag", version.Tag, "version", hash)
	err = r.Run(ctx)
	cancel()
	return errors.Join(err, <-served)
}

// ownNode is the client of the operator's own node that the running relayer reads and sends through.
func ownNode(cfg config.Config) *credits.Node {
	n := credits.Dial(cfg.Credits.NodeAPI, nodeTimeout)
	if cfg.Credits.ReadCache {
		n.EnableReadCache(max(cfg.Credits.Confirmations, contracts.RolledBackBlocks))
	}
	return n
}
