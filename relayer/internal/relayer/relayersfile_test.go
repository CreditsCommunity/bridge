package relayer_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

var strangerKey = common.HexToAddress("0x5555555555555555555555555555555555555555")

// listed is the URLs of relayers.json of x, by relayer id order.
func listed(t *testing.T, x *node) (f publish.RelayersFile, urls []string) {
	t.Helper()
	f, ok, err := x.pub.GetRelayers()
	must(t, err)
	if !ok {
		t.Fatal("no relayers.json", x.logs.String()[max(0, len(x.logs.String())-2000):])
	}
	for _, r := range f.Relayers {
		urls = append(urls, r.URL)
	}
	return f, urls
}

// records changes what Registry says: its relayers, and the set recorded after the vault's.
type records struct {
	contracts.Registry
	edit func([]contracts.Relayer) []contracts.Relayer
	next *[]cert.Member
}

func (r records) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	list, err := r.Registry.Relayers(ctx)
	if err == nil && r.edit != nil {
		list = r.edit(list)
	}
	return list, err
}

func (r records) SignerSetRecord(ctx context.Context, nonce int64) (contracts.SetRecord, bool, error) {
	if r.next != nil && *r.next != nil {
		return contracts.SetRecord{Nonce: uint64(nonce), Kept: true, Members: *r.next}, true, nil
	}
	return r.Registry.SignerSetRecord(ctx, nonce)
}

func withRecords(g *rig, i int, t *testing.T, edit func([]contracts.Relayer) []contracts.Relayer,
	next *[]cert.Member) *node {
	t.Helper()
	x := g.Nodes[i]
	x.change = func(d *relayer.Deps) {
		d.Ten.Registry = records{d.Ten.Registry, edit, next}
		d.GuardTen.Registry = d.Ten.Registry
	}
	x.restart(t)
	must(t, x.r.Recover(ctx))
	return x
}

func TestRelayersFileListsTheVaultsSigners(t *testing.T) {
	t.Parallel()
	g := three(t)
	applicant := contracts.Relayer{ID: 9, NodeWallet: user(9), EvmSigner: strangerKey,
		SignatureURL: "https://stranger.example/x", Status: contracts.RelayerApplied}
	x := withRecords(g, 0, t, func(l []contracts.Relayer) []contracts.Relayer { return append(l, applicant) }, nil)
	x.cycle(t)
	f, urls := listed(t, x)
	if !slices.Equal(urls, []string{url(0), url(1), url(2)}) || f.T != 2 || f.U != 2 {
		t.Fatalf("%+v", f)
	}
	for i, r := range f.Relayers {
		if r.ID != uint64(i) || common.HexToAddress(r.Signer) != g.W.Identities[i].Signer.Address() {
			t.Fatalf("%+v", r)
		}
	}
}

func TestRelayersFileDuringASetChange(t *testing.T) {
	t.Parallel()
	g := three(t)
	newcomer := contracts.Relayer{ID: 3, NodeWallet: user(3), EvmSigner: strangerKey,
		SignatureURL: "https://newcomer.example/", Status: contracts.RelayerActive}
	next := []cert.Member{{Signer: strangerKey, NodeWallet: user(3)}}
	x := withRecords(g, 0, t, func(l []contracts.Relayer) []contracts.Relayer { return append(l, newcomer) }, &next)
	x.cycle(t)
	if _, urls := listed(t, x); !slices.Equal(urls, []string{url(0), url(1), url(2), "https://newcomer.example/"}) {
		t.Fatal(urls)
	}
}

// A member with no URL, or one the rule for peers refuses, is left out.
func TestRelayersFileLeavesOutBadURLs(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "http://plain.example/", "https://user@relayer1.example/", "https://127.0.0.1/",
		"https://10.0.0.1:8443/", "https://localhost/", "https://relayer1.example/?q=1", "ftp://relayer1.example/"} {
		g := three(t)
		x := withRecords(g, 0, t, func(l []contracts.Relayer) []contracts.Relayer {
			l[1].SignatureURL = bad
			return l
		}, nil)
		x.cycle(t)
		if _, urls := listed(t, x); !slices.Equal(urls, []string{url(0), url(2)}) {
			t.Fatal(bad, urls)
		}
	}
}

type deafVault struct {
	evm.VaultReader
	evm.VaultMembers
	deaf *bool
}

func (v deafVault) Signers(ctx context.Context, block uint64) (uint64, []common.Address, error) {
	if *v.deaf {
		return 0, nil, errors.New("no answer")
	}
	return v.VaultReader.Signers(ctx, block)
}

// Written only when the content changes; what cannot be read leaves the last file.
func TestRelayersFileIsKept(t *testing.T) {
	t.Parallel()
	g := three(t)
	x, deaf := g.Nodes[0], new(bool)
	var edit []contracts.Relayer
	x.change = func(d *relayer.Deps) {
		d.Vault = deafVault{d.Vault, d.Vault.(evm.VaultMembers), deaf}
		d.Ten.Registry = records{d.Ten.Registry, func(l []contracts.Relayer) []contracts.Relayer {
			if edit != nil {
				return edit
			}
			return l
		}, nil}
		d.GuardTen.Registry = d.Ten.Registry
	}
	x.restart(t)
	must(t, x.r.Recover(ctx))
	x.cycle(t)
	path := filepath.Join(x.tree(), "relayers.json")
	old := time.Unix(1_000_000, 0)
	must(t, os.Chtimes(path, old, old))
	g.jump(t, 10*time.Minute)
	x.cycle(t)
	if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(old) {
		t.Fatal("written again with the same content", err)
	}
	*deaf = true
	edit = []contracts.Relayer{}
	g.jump(t, 10*time.Minute)
	x.cycle(t)
	if _, urls := listed(t, x); len(urls) != 3 {
		t.Fatal(urls)
	}
}
