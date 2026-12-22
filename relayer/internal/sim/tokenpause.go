package sim

import "github.com/CreditsCommunity/bridge/relayer/internal/contracts"

// Token's two-level pause (token/Pause.java).

// ---- pause ---------------------------------------------------------------------------------

func (t *tokenModel) member(k [32]byte) {
	if t.copy.indexOfNode(k) < 0 {
		throw("not relayer", "member")
	}
}

func (t *tokenModel) doPause(c *callCtx, reason string) {
	p := &t.pause
	t.member(c.caller)
	who := c.caller
	if len(reason) > 80 {
		throw("limit", "reason")
	}
	for i := 0; i < len(reason); i++ {
		if reason[i] < 0x20 || reason[i] > 0x7e {
			throw("mismatch", "reason")
		}
	}
	if p.on && p.pausers[who] {
		throw("state", "paused already")
	}
	if u, ok := p.until[who]; ok && c.now < u {
		throw("time", "cooldown")
	}
	for k, v := range p.until {
		if v <= c.now {
			delete(p.until, k)
		}
	}
	if _, ok := p.until[who]; !ok && len(p.until) >= 128 {
		throw("limit", "pausers")
	}
	if !p.on {
		*p = pauseEpisode{on: true, nonce: p.nonce + 1, since: c.now, by: who, hasBy: true, pausers: map[[32]byte]bool{},
			approvers: map[[32]byte]bool{}, unfounded: map[[32]byte]bool{}, until: p.until, flagged: p.flagged}
	} else {
		if !p.hasSecond {
			p.second, p.hasSecond = who, true
		}
		p.fullUntil = c.now + pauseFullMs
	}
	p.pausers[who] = true
	p.until[who] = c.now + pauseCooldownMs
}

// count is the number of current members in set.
func (t *tokenModel) count(set map[[32]byte]bool) (n int) {
	for _, m := range t.copy.members {
		if set[m.NodeWallet] {
			n++
		}
	}
	return n
}

func (t *tokenModel) approveUnpause(c *callCtx, nonce uint64, unfounded bool) {
	p := &t.pause
	t.member(c.caller)
	if nonce != p.nonce {
		throw("mismatch", "nonce")
	}
	if !p.on {
		return
	}
	if !p.approvers[c.caller] {
		p.approvers[c.caller] = true
		if unfounded {
			p.unfounded[c.caller] = true
		}
	}
	u := t.copy.th().U
	if t.count(p.approvers) < u {
		return
	}
	if t.count(p.unfounded) >= u {
		for k := range p.pausers {
			p.until[k] = c.now + pauseUnfoundMs
			p.flagged[k] = &flagWish{offAt: c.now + pauseUnfoundMs}
		}
	}
	p.on, p.hasBy, p.hasSecond, p.fullUntil = false, false, false, 0
	p.by, p.second = [32]byte{}, [32]byte{}
	p.pausers, p.approvers, p.unfounded = nil, nil, nil
}

func (t *tokenModel) flagWork(c *callCtx) {
	p := &t.pause
	for _, n := range sortedWords(p.flagged) {
		w := p.flagged[n]
		live := c.now < w.offAt
		if live && !w.raised && t.flags.room(n, pauseReason, c.now) || !live && w.raised {
			t.flags.set(t.end("flags.token"), c.w.bridge, n, pauseReason, live, c.now)
			w.raised = true
		}
		if !live {
			delete(p.flagged, n)
		}
	}
}

// state at a time (getPause).
func (t *tokenModel) pauseState(now int64) contracts.PauseState {
	p := &t.pause
	s := contracts.PauseState{Nonce: p.nonce, By: p.by, HasBy: p.hasBy, Second: p.second, HasSecond: p.hasSecond,
		SinceMs: -1, FullUntilMs: -1}
	if p.on {
		s.Kind, s.SinceMs = 1, p.since
		if t.full(now) {
			s.Kind = 2
		}
	}
	if p.fullUntil != 0 {
		s.FullUntilMs = p.fullUntil
	}
	return s
}
