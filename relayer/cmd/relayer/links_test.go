package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/control/controltest"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/links"
)

func TestCtlLinks(t *testing.T) {
	f := &controltest.Fake{LinksV: links.Report{Relayer: 5, Wallet: "WaLLet", Donors: 2,
		Links: []links.Link{{Kind: links.Direct, Source: "Sour\x1bce", Wallets: []string{"Donor1"}, ShareBps: 2500}}}}
	out, _, code := runCtl(t, f, "", "links", "5")
	if code != 0 || f.LinksAsked != "5" {
		t.Fatal(code, f.LinksAsked)
	}
	has(t, out, "relayer 5", "WaLLet", "possible link, direct", "Donor1", "25.00 %", links.NotProof, links.OneHop)
	if strings.Contains(out, "\x1b") {
		t.Fatalf("not escaped: %q", out)
	}
	out, _, code = runCtl(t, f, "", "--json", "links", "WaLLet")
	var got links.Report
	must(t, json.Unmarshal([]byte(out), &got))
	if code != 0 || got.Relayer != 5 || len(got.Links) != 1 {
		t.Fatalf("%d %s", code, out)
	}
	if _, _, code := runCtl(t, f, "", "links"); code != exitError {
		t.Fatal(code)
	}
}

func TestPendingShowsLinks(t *testing.T) {
	f := &controltest.Fake{PendingV: control.Pending{Applications: []control.Application{{ID: 4, Links: "possible links: 2"}}}}
	out, _, _ := runCtl(t, f, "", "pending")
	has(t, out, "possible links: 2", "relayer ctl links 4")
}

type noChain struct{}

func (noChain) Sync(context.Context) (credits.SyncInfo, error) { return credits.SyncInfo{}, nil }
func (noChain) Delegations(context.Context, [32]byte) ([]credits.Delegation, error) {
	return nil, nil
}
func (noChain) History(context.Context, [32]byte, int64, int64) (credits.WalletHistory, error) {
	return credits.WalletHistory{}, nil
}

// relayer links needs no configuration and no key; its answer is the word of the node it was given.
func TestLinksCommand(t *testing.T) {
	wallet, registry := [32]byte{1: 1}, [32]byte{2: 2}
	w58, r58 := base58.Encode(wallet[:]), base58.Encode(registry[:])
	var listed error
	source := func(api string, reg [32]byte) linksSource {
		if reg != registry {
			t.Errorf("registry %x", reg)
		}
		return linksSource{Chain: noChain{}, Relayers: func(context.Context) ([]contracts.Relayer, error) {
			return []contracts.Relayer{{ID: 3, NodeWallet: wallet, NodeAPI: "http://Node.example:9090"}}, listed
		}}
	}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := linksCommand(ctx, args, &out, source)
		return out.String(), err
	}
	out, err := run("-node-api", "192.0.2.1:9090", "-registry", r58, w58)
	must(t, err)
	has(t, out, "192.0.2.1:9090", "that node's word", "second node", "relayer 3", w58, links.NotProof)
	if strings.Contains(out, "own") {
		t.Fatalf("not the applicant's:\n%s", out)
	}
	out, err = run("-node-api", "node.example:9999", "-registry", r58, w58)
	must(t, err)
	has(t, out, "applicant's own")
	listed = errors.New("boom")
	out, err = run("-node-api", "192.0.2.1:9090", "-registry", r58, w58)
	must(t, err)
	has(t, out, "Registry cannot be read", "boom", "other relayers")
	for _, args := range [][]string{
		{w58}, {"-node-api", "a:1", w58}, {"-registry", r58, w58}, {"-node-api", "a:1", "-registry", r58},
		{"-node-api", "a:1", "-registry", r58, "junk"}, {"-node-api", "a:1", "-registry", "junk", w58},
	} {
		if _, err := run(args...); err == nil {
			t.Errorf("%q ran", args)
		}
	}
}
