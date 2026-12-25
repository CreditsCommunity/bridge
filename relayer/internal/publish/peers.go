package publish

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// A peer is hostile until proven otherwise: its base URL is what an applicant wrote in Registry.
const (
	peerTimeout  = 5 * time.Second // a whole request, the wait for a slot included
	maxPeerBody  = 64 << 10        // decompressed
	maxRedirects = 3
	perPeer      = 4 // fetches at once from one host
)

// The errors of a fetch. None of them repeats what the peer answered.
var (
	ErrBadURL         = errors.New("publish: peer URL not allowed")
	ErrBlockedAddress = errors.New("publish: peer address not allowed")
	ErrPeer           = errors.New("publish: peer unreachable")
	ErrPeerNotFound   = errors.New("publish: peer has no such file")
	ErrTooLarge       = errors.New("publish: peer answer too large")
	ErrBadAnswer      = errors.New("publish: malformed peer answer")
)

// PeerFetcher reads the published files of a peer under base, its signatureUrl in Registry. An answer has the
// right format and is what was asked for; its signature is not verified.
type PeerFetcher interface {
	Cert(ctx context.Context, base string, t cert.Type, key string) (CertFile, error)
	// Open reads the file of many signatures of one type; its entries that have the format are returned.
	Open(ctx context.Context, base string, t cert.Type) ([]OpenSig, error)
	Claim(ctx context.Context, base string, id uint64) (ClaimFile, error)
	ClaimIndex(ctx context.Context, base string) ([]uint64, error)
	Archive(ctx context.Context, base, source string, id uint64) (ArchiveFile, error)
	Update(ctx context.Context, base, kind string, nonce uint64) (UpdateFile, error)
}

// Peers is the PeerFetcher over HTTP.
type Peers struct {
	chain, registry string
	bridge          [32]byte
	allowHTTP       bool
	allowed         func(netip.AddrPort) bool // of an address about to be dialled
	transport       *http.Transport
	client          *http.Client

	mu    sync.Mutex
	slots map[string]chan struct{} // by host
}

var _ PeerFetcher = (*Peers)(nil)

// NewPeers fetches from the peers of the bridge. Unless allowHTTP (tests and private networks) it takes only
// https URLs and dials only public addresses.
func NewPeers(chainID uint64, registry [32]byte, allowHTTP bool) PeerFetcher {
	p := &Peers{chain: strconv.FormatUint(chainID, 10), bridge: registry, allowHTTP: allowHTTP,
		slots: map[string]chan struct{}{}, allowed: outside}
	p.registry = base58.Encode(registry[:])
	dialer := &net.Dialer{}
	if !allowHTTP {
		dialer.Control = control(func(a netip.AddrPort) bool { return p.allowed(a) })
	}
	p.transport = &http.Transport{
		// No proxy: it would resolve and dial on our behalf, past the check above.
		DialContext:            dialer.DialContext,
		MaxResponseHeaderBytes: 16 << 10,
		// An idle connection lets net/http log bytes a peer sends unasked.
		DisableKeepAlives: true,
	}
	p.client = &http.Client{Transport: p.transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects || !p.scheme(r.URL) {
			return ErrBadURL
		}
		return nil
	}}
	return p
}

// control is a net.Dialer.Control that dials only what allowed says. It sees the address after the name is resolved,
// so a name cannot answer one thing to a check and another to the dial.
func control(allowed func(netip.AddrPort) bool) func(string, string, syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if err != nil || !allowed(a) {
			return ErrBlockedAddress
		}
		return nil
	}
}

// ControlOutside is the net.Dialer.Control for an address a stranger chose, the policy of the peers: an address of the
// public internet that is not this machine's.
var ControlOutside = control(outside)

// NewSelfPeers fetches a relayer's own published files through its public URL, to tell whether others can read them:
// as NewPeers, but this machine's own public address may be dialled.
func NewSelfPeers(chainID uint64, registry [32]byte, allowHTTP bool) PeerFetcher {
	p := NewPeers(chainID, registry, allowHTTP).(*Peers)
	p.allowed = func(a netip.AddrPort) bool { return publicAddr(a.Addr()) }
	return p
}

// reserved are the ranges, besides those netip knows, that are not a public host.
var reserved = func() (out []netip.Prefix) {
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "168.63.129.16/32", "192.0.0.0/24", "192.0.2.0/24",
		"192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

var globalV6 = netip.MustParsePrefix("2000::/3")

// publicAddr reports whether a is an address of the public internet: not loopback, private, link-local (the
// cloud metadata address among them), multicast or otherwise reserved.
func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.Is6() && !globalV6.Contains(a) {
		return false
	}
	for _, r := range reserved {
		if r.Contains(a) {
			return false
		}
	}
	return true
}

// outside is publicAddr, and not an address of this machine: its own public address reaches services that a
// firewall hides from others.
func outside(a netip.AddrPort) bool {
	addr := a.Addr().Unmap()
	if !publicAddr(addr) {
		return false
	}
	own, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, o := range own {
		if n, ok := o.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(n.IP); ok && ip.Unmap() == addr {
				return false
			}
		}
	}
	return true
}

func (p *Peers) scheme(u *url.URL) bool {
	return u.Host != "" && u.User == nil && (u.Scheme == "https" || p.allowHTTP && u.Scheme == "http")
}

// PeerURLAllowed reports whether raw, a relayer's published base URL, is one the rule for peers takes, as far as it
// can be told without resolving its name: allowHTTP lifts the https and the address rules.
func PeerURLAllowed(raw string, allowHTTP bool) bool {
	u, err := url.Parse(raw)
	if err != nil || !(&Peers{allowHTTP: allowHTTP}).scheme(u) || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		u.Opaque != "" {
		return false
	}
	if allowHTTP {
		return true
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if a, err := netip.ParseAddr(host); err == nil {
		return publicAddr(a)
	}
	return publicName(host)
}

// publicName reports whether host is a name a browser can only look up: letters, digits, dots and hyphens, a dot at
// least, and a last label that is no number, else a browser reads the host as an IPv4 address (127.1, 0x7f.1).
func publicName(host string) bool {
	if strings.Trim(host, "abcdefghijklmnopqrstuvwxyz0123456789.-") != "" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	dot := strings.LastIndexByte(host, '.')
	last := host[dot+1:]
	return dot > 0 && last != "" && !strings.HasPrefix(last, "0x") && strings.Trim(last, "0123456789") != ""
}

func (p *Peers) slot(host string) chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.slots[host]
	if s == nil {
		s = make(chan struct{}, perPeer)
		p.slots[host] = s
	}
	return s
}

// failure describes a request that gave no answer, without any of what the peer sent.
func failure(ctx context.Context, host string, err error) error {
	var op *net.OpError
	switch {
	case errors.Is(err, ErrBlockedAddress):
		return fmt.Errorf("%w: %q", ErrBlockedAddress, host)
	case errors.Is(err, ErrBadURL):
		return fmt.Errorf("%w: redirect from %q", ErrBadURL, host)
	case ctx.Err() != nil:
		return fmt.Errorf("%w: %q: %w", ErrPeer, host, ctx.Err())
	case errors.As(err, &op) && op.Op == "dial":
		return fmt.Errorf("%w: %q: %v", ErrPeer, host, op)
	}
	return fmt.Errorf("%w: %q", ErrPeer, host)
}

// fetch reads the file at rel of the peer's published tree.
func (p *Peers) fetch(ctx context.Context, base string, rel ...string) ([]byte, error) {
	if !publishedShape(rel) {
		return nil, errName
	}
	u, err := url.Parse(base)
	if err != nil || !p.scheme(u) || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return nil, ErrBadURL
	}
	ctx, cancel := context.WithTimeout(ctx, peerTimeout)
	defer cancel()
	host := strings.ToLower(u.Host)
	slot := p.slot(host)
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	case <-ctx.Done():
		return nil, failure(ctx, host, ctx.Err())
	}
	target := u.JoinPath(append([]string{p.chain, p.registry}, rel...)...)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, ErrBadURL
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, failure(ctx, host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %q", ErrPeerNotFound, host)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: %q: status %d", ErrPeer, host, resp.StatusCode)
	}
	// resp.Body is what the transport has decompressed.
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPeerBody+1))
	if err != nil {
		return nil, failure(ctx, host, err)
	}
	if len(data) > maxPeerBody {
		return nil, fmt.Errorf("%w: %q", ErrTooLarge, host)
	}
	return data, nil
}

// peerFile fetches rel and decodes it strictly; check is the format of its values and that it is what was asked.
func peerFile[T any](ctx context.Context, p *Peers, base string, check func(T) error, rel ...string) (T, error) {
	var v, zero T
	data, err := p.fetch(ctx, base, rel...)
	if err != nil {
		return zero, err
	}
	err = strictDecode(data, &v)
	if err == nil {
		err = check(v)
	}
	if err != nil {
		return zero, fmt.Errorf("%w: %s: %v", ErrBadAnswer, rel[0], err)
	}
	return v, nil
}

var errOther = errors.New("not the file asked for")

// Cert implements PeerFetcher.
func (p *Peers) Cert(ctx context.Context, base string, t cert.Type, key string) (CertFile, error) {
	if !ValidKey(t, key) {
		return CertFile{}, errName
	}
	return peerFile(ctx, p, base, func(f CertFile) error {
		if f.Type != t.Name() || f.Key != key {
			return errOther
		}
		return f.check(p.bridge)
	}, certPath(t, key)...)
}

// Claim implements PeerFetcher.
func (p *Peers) Claim(ctx context.Context, base string, n uint64) (ClaimFile, error) {
	return peerFile(ctx, p, base, func(f ClaimFile) error {
		if f.WithdrawalID != strconv.FormatUint(n, 10) {
			return errOther
		}
		return f.check(p.chain)
	}, "claims", id(n))
}

// ClaimIndex implements PeerFetcher.
func (p *Peers) ClaimIndex(ctx context.Context, base string) ([]uint64, error) {
	var ids []uint64
	_, err := peerFile(ctx, p, base, func(f indexFile) (err error) {
		ids, err = f.parse()
		return err
	}, "claims", "index.json")
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// Archive implements PeerFetcher. The record is only a claim of the peer: the replay of its source decides.
func (p *Peers) Archive(ctx context.Context, base, source string, n uint64) (ArchiveFile, error) {
	return peerFile(ctx, p, base, func(f ArchiveFile) error {
		if f.Source != source || f.ID != n {
			return errOther
		}
		return f.check()
	}, "archive", source, id(n))
}

// Update implements PeerFetcher.
func (p *Peers) Update(ctx context.Context, base, kind string, nonce uint64) (UpdateFile, error) {
	return peerFile(ctx, p, base, func(f UpdateFile) error {
		if f.Kind != kind || f.Nonce != nonce {
			return errOther
		}
		return f.check()
	}, updatePath(kind, nonce)...)
}
