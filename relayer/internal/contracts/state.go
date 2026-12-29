package contracts

// The parts of getState the relayer's cycle reads.

// MintState is Mint's getState: state|blocked|blockedAt|copyNonce|blockDepositLimit|mismatch|t0.
type MintState struct {
	Blocked bool
	// BlockedAtMs is when Gov executed the block (0 while not blocked).
	BlockedAtMs int64
	// BlockDepositLimit is the first deposit id never minted while blocked, nil until a vault view set it.
	BlockDepositLimit *uint64
}

// ParseMintState reads Mint's StateRaw.
func ParseMintState(s string) (MintState, error) {
	return parseOne(s, 7, func(r *record, v *MintState) {
		r.small(3)
		v.Blocked = r.bit()
		v.BlockedAtMs = int64(r.u64())
		r.i64()
		if limit := r.i64(); limit >= 0 {
			u := uint64(limit)
			v.BlockDepositLimit = &u
		}
		r.bit()
		r.i64()
	})
}

var registryStates = map[int]string{0: "Unlinked", 1: "Bootstrap", 2: "AwaitingVault", 3: "Normal"}

// ParseRegistryState reads the phase of Registry's StateRaw: Unlinked, Bootstrap, AwaitingVault or Normal.
func ParseRegistryState(s string) (string, error) {
	name, _, err := ParseRegistryKeys(s)
	return name, err
}

// ParseRegistryKeys is ParseRegistryState with the number of keys that were ever in a signer set.
func ParseRegistryKeys(s string) (state string, signerKeys int, err error) {
	var v struct {
		State      *int   `json:"state"`
		Blocked    bool   `json:"blocked"`
		StatusSeq  uint64 `json:"statusSeq"`
		SetNonce   int64  `json:"setNonce"`
		Relayers   int    `json:"relayers"`
		Active     int    `json:"active"`
		SignerKeys int    `json:"signerKeys"`
	}
	if err := strictJSON(s, &v); err != nil {
		return "", 0, err
	}
	if v.State == nil {
		return "", 0, badAnswer("getState without state")
	}
	name, ok := registryStates[*v.State]
	if !ok {
		return "", 0, badAnswer("state %d", *v.State)
	}
	return name, v.SignerKeys, nil
}

// GovState is what the loops read of Gov's getState.
type GovState struct {
	Blocked bool
	// Records is the number of proposals Gov holds; below NextID once it evicted one.
	Records uint64
	// NextID is the id the next proposal takes.
	NextID uint64
}

// ParseGovState reads Gov's StateRaw.
func ParseGovState(s string) (GovState, error) {
	var v struct {
		State     int     `json:"state"`
		CopyNonce int64   `json:"copyNonce"`
		N         int     `json:"n"`
		T         int     `json:"t"`
		Blocked   bool    `json:"blocked"`
		Records   uint64  `json:"records"`
		NextID    *uint64 `json:"nextId"`
	}
	if err := strictJSON(s, &v); err != nil {
		return GovState{}, err
	}
	if v.NextID == nil {
		return GovState{}, badAnswer("getState without nextId")
	}
	return GovState{Blocked: v.Blocked, Records: v.Records, NextID: *v.NextID}, nil
}

// TokenState is what the loops read of Token's getState: state|blocked|blockedAt|copyNonce|holders|t0|migrationAt.
type TokenState struct{ Blocked bool }

// ParseTokenState reads Token's StateRaw.
func ParseTokenState(s string) (TokenState, error) {
	return parseOne(s, 7, func(r *record, v *TokenState) {
		r.small(3)
		v.Blocked = r.bit()
		r.u64()
		r.i64()
		r.u64()
		r.i64()
		r.i64()
	})
}
