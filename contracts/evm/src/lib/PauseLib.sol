// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {IUsdcVault} from "../interfaces/IUsdcVault.sol";

/// @notice Pause state of the vault (spec 6.1, 8.9; D2, D9, D16). An episode runs from the first pause to the unpause.
///         A pause is signed by a current signer key, but its limits (one pause per episode, cooldown, unfounded ban)
///         belong to the relayer, identified by its node wallet: a key rotation (`updateSigners`) does not give a
///         relayer a fresh pauser identity, as on Credits, where the same limits are kept per relayer.
struct PauseState {
    bool paused;
    address pausedBy; // signer key of the first pause of the episode
    address secondPauser; // signer key of the pause that first made the full level
    uint64 fullPauseUntil; // the full level counts only while block.timestamp < fullPauseUntil
    uint64 episode; // incremented when a new episode starts
    address[] episodePausers; // signer keys, one per distinct node wallet, in order
    bytes32[] episodeNodeWallets; // node wallets of `episodePausers`, same order
    mapping(bytes32 => uint64) pausedInEpisode; // node wallet => episode it last paused in
    mapping(address => uint64) nonces; // per signer key: replay protection of the signature only
    mapping(bytes32 => uint64) lastPauseBy; // node wallet => time of its last pause
    mapping(bytes32 => uint64) bannedUntil; // node wallet => end of its unfounded-pause ban
}

/// @notice Pause and unpause logic of `UsdcVault`, kept out of the vault to stay under the EIP-170 size limit.
///         External functions, linked at deploy and reached by DELEGATECALL from the vault only: the code is fixed
///         like the vault's, holds no state, and touches only the `PauseState` the vault passes in.
library PauseLib {
    uint256 internal constant FULL_PAUSE_MAX = 72 hours;
    uint256 internal constant PAUSE_COOLDOWN = 7 days;
    uint256 internal constant UNFOUNDED_PAUSE_BAN = 30 days;

    /// @dev Applies a pause by `signer` (recovered by the vault from a valid signature) of the relayer with node wallet
    ///      `nodeWallet` (the vault's `nodeWalletOf[signer]`, fixed per relayer): nonce per key; one pause per node
    ///      wallet per episode, PAUSE_COOLDOWN since its last pause and no unfounded-pause ban (H2, C1). The first pause
    ///      opens an episode; a later one sets or renews the full level until now + FULL_PAUSE_MAX (D9, D16).
    function pause(PauseState storage ps, address signer, bytes32 nodeWallet, uint64 nonce) external {
        if (nonce != ps.nonces[signer] + 1) revert IUsdcVault.BadNonce();
        bool open = ps.paused;
        uint64 episode = ps.episode;
        if (open && ps.pausedInEpisode[nodeWallet] == episode) revert IUsdcVault.AlreadyPausedInEpisode();
        uint64 last = ps.lastPauseBy[nodeWallet];
        if ((last != 0 && block.timestamp < last + PAUSE_COOLDOWN) || block.timestamp < ps.bannedUntil[nodeWallet]) {
            revert IUsdcVault.PauseCooldown();
        }

        uint64 nowTs = uint64(block.timestamp);
        ps.nonces[signer] = nonce;
        ps.lastPauseBy[nodeWallet] = nowTs;
        uint64 until;
        if (!open) {
            episode = ++ps.episode;
            ps.paused = true;
            ps.pausedBy = signer;
        } else {
            if (ps.secondPauser == address(0)) ps.secondPauser = signer;
            until = nowTs + uint64(FULL_PAUSE_MAX);
            ps.fullPauseUntil = until;
        }
        ps.pausedInEpisode[nodeWallet] = episode;
        ps.episodePausers.push(signer);
        ps.episodeNodeWallets.push(nodeWallet);
        emit IUsdcVault.PauseApplied(signer, open, until);
    }

    /// @dev Clears both levels (the vault checks the state, nonce and signatures first). `unfounded` bans every pauser
    ///      node wallet of the episode from pausing for UNFOUNDED_PAUSE_BAN (H2, D9), whatever key it signs with later.
    function unpause(PauseState storage ps, uint64 nonce, bool unfounded) external {
        if (unfounded) {
            uint256 len = ps.episodeNodeWallets.length;
            uint64 bannedUntil = uint64(block.timestamp + UNFOUNDED_PAUSE_BAN);
            for (uint256 i = 0; i < len; i++) {
                ps.bannedUntil[ps.episodeNodeWallets[i]] = bannedUntil;
            }
        }
        ps.paused = false;
        ps.pausedBy = address(0);
        ps.secondPauser = address(0);
        ps.fullPauseUntil = 0;
        delete ps.episodePausers;
        delete ps.episodeNodeWallets;
        emit IUsdcVault.Unpaused(nonce, unfounded);
    }
}
