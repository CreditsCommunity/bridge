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
		return "", err
	}
	if v.State == nil {
		return "", badAnswer("getState without state")
	}
	name, ok := registryStates[*v.State]
	if !ok {
		return "", badAnswer("state %d", *v.State)
	}
	return name, nil
}
