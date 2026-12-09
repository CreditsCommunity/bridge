// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {ECDSA} from "@openzeppelin/contracts/utils/cryptography/ECDSA.sol";
import {IUsdcVault} from "../interfaces/IUsdcVault.sol";
import {SignerSet} from "./VaultTypes.sol";

/// @notice Signature checks and signer-set validation of `UsdcVault`, kept out of the vault to stay under the EIP-170
///         size limit. External functions, linked at deploy and reached by DELEGATECALL from the vault only: the
///         code is fixed like the vault's, holds no state and reads only the mappings the vault passes in.
library VaultSigLib {
    /// @dev Checks 65-byte low-s signatures over `digest`: at least `required`, at most `signerCount`, strictly
    ///      ascending recovered signers, all in the current set. Returns how many are whitelisted and how many are
    ///      founders.
    function verify(
        bytes32 digest,
        bytes[] calldata sigs,
        uint256 required,
        uint256 signerCount,
        mapping(address => bool) storage isSigner,
        mapping(address => bool) storage isWhitelisted,
        mapping(address => bool) storage isFounder
    ) external view returns (uint256 whitelisted, uint256 founderSigs) {
        uint256 have = sigs.length;
        if (have < required) revert IUsdcVault.NotEnoughSignatures(have, required);
        if (have > signerCount) revert IUsdcVault.TooManySignatures(have, signerCount);
        address prev;
        for (uint256 i = 0; i < have; i++) {
            (address signer, bool ok) = _tryRecover(digest, sigs[i]);
            if (!ok) revert IUsdcVault.BadSignature(i);
            if (signer <= prev) revert IUsdcVault.SignaturesNotSorted(i);
            if (!isSigner[signer]) revert IUsdcVault.NotSigner(signer);
            prev = signer;
            if (isWhitelisted[signer]) whitelisted++;
            if (isFounder[signer]) founderSigs++;
        }
    }

    /// @dev Signer of one 65-byte low-s signature over `digest`, or address(0) when it is malformed or invalid.
    function recoverOrZero(bytes32 digest, bytes calldata sig) external pure returns (address signer) {
        (signer,) = _tryRecover(digest, sig);
    }

    /// @dev Shape rules of a `SignerSet` (spec 6.3 `updateSigners`); `nodeWalletOf` binds a key to its node wallet.
    function validateSet(SignerSet calldata s, mapping(address => bytes32) storage nodeWalletOf, bool foundersFrozen)
        external
        view
    {
        uint256 n = s.signers.length;
        if (n < 2 || n > 64 || s.nodeWallets.length != n || s.evmWallets.length != n) {
            revert IUsdcVault.BadSignerSet();
        }
        for (uint256 i = 0; i < n; i++) {
            address key = s.signers[i];
            bytes32 nw = s.nodeWallets[i];
            if (key == address(0) || nw == bytes32(0) || s.evmWallets[i] == address(0)) {
                revert IUsdcVault.BadSignerSet();
            }
            if (i > 0 && key <= s.signers[i - 1]) revert IUsdcVault.BadSignerSet(); // sorted, no duplicate
            for (uint256 j = 0; j < i; j++) {
                if (s.nodeWallets[j] == nw) revert IUsdcVault.BadSignerSet();
            }
        }
        for (uint256 i = 0; i < n; i++) {
            bytes32 bound = nodeWalletOf[s.signers[i]];
            if (bound != bytes32(0) && bound != s.nodeWallets[i]) revert IUsdcVault.KeyBoundElsewhere(s.signers[i]);
        }
        uint256 f = s.foundersToAdd.length;
        if (f > 0 && foundersFrozen) revert IUsdcVault.FoundersFrozen();
        for (uint256 i = 0; i < f; i++) {
            address cand = s.foundersToAdd[i];
            bool found;
            for (uint256 j = 0; j < n && !found; j++) {
                found = s.signers[j] == cand;
            }
            if (!found) revert IUsdcVault.FounderNotInSet(cand);
        }
    }

    function _tryRecover(bytes32 digest, bytes calldata sig) private pure returns (address signer, bool ok) {
        if (sig.length != 65) return (address(0), false);
        ECDSA.RecoverError err;
        (signer, err,) = ECDSA.tryRecover(digest, uint8(sig[64]), bytes32(sig[0:32]), bytes32(sig[32:64]));
        ok = err == ECDSA.RecoverError.NoError;
    }
}
