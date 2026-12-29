package main

// relayer links: the possible links of a wallet's delegations, for a node that votes and runs no relayer. It takes no
// configuration, key or store, and sends nothing: it reads the node it is given.

import (
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/links"
)

const linksUsage = "usage: relayer links -node-api HOST:PORT -registry B58 <wallet>"

// linksSource is what relayer links reads.
type linksSource struct {
	links.Chain
	Relayers func(context.Context) ([]contracts.Relayer, error)
}

// reading is who calls Registry's getter: a getter needs no signature.
type reading [32]byte

func (r reading) Public() [32]byte { return r }
func (reading) Sign([]byte) []byte { return nil }

// nodeLinks reads a node's API.
func nodeLinks(api string, registry [32]byte) linksSource {
	node := credits.Dial(api, 30*time.Second)
	// the max fee is not used: nothing is sent
	r := contracts.NewRegistry(node, reading(registry), registry, credits.EncodeMaxFee(0.1))
	return linksSource{Chain: node, Relayers: r.Relayers}
}

// host is the host of HOST:PORT or of a URL.
func host(api string) string {
	if u, err := url.Parse(api); err == nil && u.Hostname() != "" {
		return strings.ToLower(u.Hostname())
	}
	h, _, err := net.SplitHostPort(api)
	if err != nil {
		h = api
	}
	return strings.ToLower(h)
}

func key(text, what string) ([32]byte, error) {
	raw, err := base58.Decode(text)
	if err != nil || len(raw) != 32 {
		return [32]byte{}, errors.New("links: " + what + " is 32 bytes in base58")
	}
	return [32]byte(raw), nil
}

func linksCommand(ctx context.Context, args []string, out io.Writer,
	source func(api string, registry [32]byte) linksSource) error {
	f := flag.NewFlagSet("links", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	api := f.String("node-api", "", "")
	registry := f.String("registry", "", "")
	if err := f.Parse(args); err != nil || *api == "" || *registry == "" || f.NArg() != 1 {
		return errors.New(linksUsage)
	}
	reg, err := key(*registry, "-registry")
	if err != nil {
		return err
	}
	wallet, err := key(f.Arg(0), "the wallet")
	if err != nil {
		return err
	}
	s := source(*api, reg)
	listCtx, cancel := context.WithTimeout(ctx, time.Minute)
	list, listErr := s.Relayers(listCtx)
	cancel()
	if listErr != nil {
		list = nil
	}
	subject, others, record, err := links.Select(list, 0, wallet)
	if err != nil {
		return err
	}
	report, err := links.Read(ctx, s.Chain, subject, others, links.DefaultLimits)
	if err != nil {
		return err
	}
	report.Notes = append(report.Notes, "read from "+*api+": this answer is that node's word; ask a second node too")
	if record != nil && record.NodeAPI != "" && host(record.NodeAPI) == host(*api) {
		report.Notes = append(report.Notes, "WARNING: this is the applicant's own declared node API: ask another node")
	}
	if listErr != nil {
		report.Notes = append(report.Notes, "Registry cannot be read ("+listErr.Error()+
			"): the csReturn wallet and the other relayers were not looked at")
	}
	p := printer{out}
	for _, l := range report.Lines() {
		p.line("%s", l)
	}
	return nil
}
