package sim

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// Registry as an identity calls it.

type registryView struct{ contractView }

var _ contracts.Registry = (*registryView)(nil)

// Registry is CsUsdcRegistry as identity i calls it; its node wallet is the caller.
func (w *World) Registry(i int) contracts.Registry {
	return &registryView{contractView{w, i, cert.TargetRegistry}}
}

func (v *registryView) read(fn func(m *registryModel)) {
	defer v.lock()()
	fn(v.w.registry())
}

// call runs one state-changing method of Registry: its lazy work, its gate, the method and the end of the call.
func (v *registryView) call(method string, params []*general.Variant, fn func(c *callCtx, m *registryModel) (force bool)) error {
	defer v.lock()()
	return v.send(method, params, func(c *callCtx, x model) {
		x.begin(c)
		m := x.(*registryModel)
		m.gate(method)
		m.fin(c, fn(c, m))
	})
}

func relayerView(r *relayerRec) contracts.Relayer {
	return contracts.Relayer{ID: r.id, NodeWallet: r.node, EvmWallet: r.wallet, EvmSigner: r.signer(), CsReturn: r.cs,
		SignatureURL: r.url, NodeAPI: r.api, Status: r.status, AppliedAtMs: r.appliedAt, BindNonce: r.nonce,
		InactiveReasons: r.reasons, Version: r.ver, ExitAtMs: r.exitAt, ExitNonce: r.exitNonce, VoteStartMs: r.voteStart,
		VoteEndMs: r.voteEnd, InactiveSinceMs: r.inactiveSince, Keys: len(r.binds), SlashID: r.slashID, HasListed: true,
		Listed: r.listed}
}

func (v *registryView) Relayers(context.Context) (out []contracts.Relayer, err error) {
	v.read(func(m *registryModel) {
		out = []contracts.Relayer{}
		for _, id := range m.ids() {
			if len(out) < maxRelayerList {
				out = append(out, relayerView(m.relayers[id]))
			}
		}
	})
	return out, nil
}

func (v *registryView) Relayer(_ context.Context, id uint64) (out contracts.Relayer, err error) {
	v.read(func(m *registryModel) {
		r := m.relayers[id]
		if r == nil {
			err = fmt.Errorf("%w: relayer %d", contracts.ErrNoRecord, id)
			return
		}
		out = relayerView(r)
	})
	return out, err
}

func (v *registryView) RelayerStatus(_ context.Context, node [32]byte) (out cert.StatusValues, ok bool, err error) {
	v.read(func(m *registryModel) { out, ok = m.status(node) })
	return out, ok, nil
}

func (v *registryView) Bind(_ context.Context, id uint64, k int) (out contracts.BindRec, ok bool, err error) {
	v.read(func(m *registryModel) {
		r := m.relayers[id]
		if r == nil || k < 0 || k >= len(r.binds) {
			return
		}
		b := r.binds[k]
		out = contracts.BindRec{NodeWallet: r.node, EvmWallet: r.wallet, EvmSigner: b.signer, CsReturn: b.cs, Nonce: b.nonce,
			WalletSig: b.walletSig, SignerSig: b.signerSig, HasSignerSig: b.hasSignerSig}
		if r.retSig != nil && k == len(r.binds)-1 {
			out.Update = &contracts.BindUpdate{CsReturn: r.cs, Nonce: r.retNonce, WalletSig: *r.retSig}
		}
		ok = true
	})
	return out, ok, nil
}

func (v *registryView) SignerSetRecord(_ context.Context, nonce int64) (out contracts.SetRecord, ok bool, err error) {
	v.read(func(m *registryModel) {
		for _, s := range m.sets {
			if nonce == -1 && s != m.lastSet() || nonce != -1 && s.nonce != uint64(nonce) {
				continue
			}
			out, ok = contracts.SetRecord{Nonce: s.nonce, Hash: s.hash}, true
			if s.members != nil {
				out.Kept, out.FreezeFounders, out.RecordedAtMs, out.Members = true, s.freeze, s.at, slices.Clone(s.members)
			}
			return
		}
	})
	return out, ok, nil
}

// CopySet implements contracts.Common: Registry is the source of the sets.
func (v *registryView) CopySet(ctx context.Context, nonce int64) (contracts.CopySet, error) {
	s, ok, err := v.SignerSetRecord(ctx, nonce)
	if err != nil || !ok {
		return contracts.CopySet{}, err
	}
	if !s.Kept {
		return contracts.CopySet{}, fmt.Errorf("%w: only the hash of set %d is kept", contracts.ErrNoRecord, s.Nonce)
	}
	return contracts.CopySet{Nonce: s.Nonce, AppliedAtMs: s.RecordedAtMs, Members: s.Members}, nil
}

// Params implements contracts.Common: Registry has no getParams.
func (v *registryView) Params(context.Context) (map[string]string, error) {
	return nil, contracts.ErrNoGetter
}

func (v *registryView) Versions(context.Context) (out []string, err error) {
	v.read(func(m *registryModel) { out = append([]string{}, sortedKeys(m.versions)...) })
	return out, nil
}

func (v *registryView) ApplyNonce(_ context.Context, node [32]byte) (out uint64, err error) {
	v.read(func(m *registryModel) {
		if r := m.byNode(node); r != nil {
			out = r.nonce
			return
		}
		out = m.applyNonce(node)
	})
	return out, nil
}

func (v *registryView) Bootstrap(_ context.Context, day uint64) (out []contracts.BootValue, err error) {
	v.read(func(m *registryModel) {
		out = []contracts.BootValue{}
		for _, r := range m.applicants() {
			s := m.values(day, r.id)
			tri := func(c byte) cert.Tri {
				switch c {
				case '1':
					return cert.True
				case '0':
					return cert.False
				}
				return cert.Unknown
			}
			out = append(out, contracts.BootValue{RelayerID: r.id, D: tri(s[0]), T: tri(s[1]), F: tri(s[2]), B: tri(s[3])})
		}
	})
	return out, nil
}

func sigParam(s []byte) *general.Variant {
	if len(s) == 0 {
		return credits.VString("")
	}
	return credits.VString("0x" + hex.EncodeToString(s))
}

func addrParam(a common.Address) *general.Variant { return credits.VString(hexAddrText(a)) }

func (v *registryView) ApplyRelayer(_ context.Context, a contracts.Application) (id uint64, err error) {
	params := []*general.Variant{addrParam(a.EvmWallet), addrParam(a.EvmSigner), credits.VString(b58(a.CsReturn)),
		credits.VString(a.SignatureURL), credits.VString(a.NodeAPI), credits.VString(a.Version), sigParam(a.WalletSig[:]),
		sigParam(a.SignerSig[:])}
	// applyRelayer ends the call itself
	defer v.lock()()
	err = v.send("applyRelayer", params, func(c *callCtx, x model) {
		x.begin(c)
		m := x.(*registryModel)
		m.gate("applyRelayer")
		id = m.applyRelayer(c, a)
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (v *registryView) CancelApplication(context.Context) error {
	return v.call("cancelApplication", nil, func(c *callCtx, m *registryModel) bool { m.cancel(c); return false })
}

func (v *registryView) SetSignatureURL(_ context.Context, url string) error {
	return v.call("setSignatureUrl", []*general.Variant{credits.VString(url)}, func(c *callCtx, m *registryModel) bool {
		r := m.caller(c)
		checkURL(url)
		r.url = url
		return false
	})
}

func (v *registryView) SetRelayerReturn(_ context.Context, cs [32]byte, sig [65]byte) error {
	params := []*general.Variant{credits.VString(b58(cs)), sigParam(sig[:])}
	return v.call("setRelayerReturn", params, func(c *callCtx, m *registryModel) bool { m.setReturn(c, cs, sig); return false })
}

func (v *registryView) RotateSigner(_ context.Context, signer common.Address, walletSig, signerSig [65]byte) error {
	params := []*general.Variant{addrParam(signer), sigParam(walletSig[:]), sigParam(signerSig[:])}
	return v.call("rotateSigner", params, func(c *callCtx, m *registryModel) bool {
		return m.rotate(c, signer, walletSig, signerSig)
	})
}

func (v *registryView) Leave(_ context.Context, sig []byte) error {
	return v.call("leave", []*general.Variant{sigParam(sig)}, func(c *callCtx, m *registryModel) bool {
		m.leave(c, sig)
		return false
	})
}

func (v *registryView) Activate(_ context.Context, id uint64) (out string, err error) {
	p, err := longArg(id)
	if err != nil {
		return "", err
	}
	err = v.call("activate", []*general.Variant{p}, func(c *callCtx, m *registryModel) bool {
		out = m.activate(c, id)
		return false
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

func (v *registryView) ActivateBootstrap(context.Context) error {
	return v.call("activateBootstrap", nil, func(c *callCtx, m *registryModel) bool { m.activateBootstrap(c); return false })
}

func (v *registryView) UpdateStatus(_ context.Context, id uint64) (out string, err error) {
	p, err := longArg(id)
	if err != nil {
		return "", err
	}
	err = v.call("updateStatus", []*general.Variant{p}, func(c *callCtx, m *registryModel) bool {
		out = m.updateStatus(c, id)
		return false
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

func (v *registryView) Post(_ context.Context, t cert.Type, key string, sig [65]byte) error {
	if t < 0 || int(t) >= len(cert.TypeStrings) {
		return fmt.Errorf("sim: certificate type %s", strconv.Itoa(int(t)))
	}
	return v.post(t.Name(), key, sig)
}

// PostRaw is relayer i's call of Registry's post with any type name, as anybody can make it.
func (w *World) PostRaw(i int, typ, key string, sig [65]byte) error {
	return (&registryView{contractView{w, i, cert.TargetRegistry}}).post(typ, key, sig)
}

func (v *registryView) post(typ, key string, sig [65]byte) error {
	params := []*general.Variant{credits.VString(typ), credits.VString(key), sigParam(sig[:])}
	defer v.lock()()
	// post does no lazy work and records nothing: the call in the history carries the signature
	return v.send("post", params, func(_ *callCtx, x model) { x.(*registryModel).post(typ, key) })
}
