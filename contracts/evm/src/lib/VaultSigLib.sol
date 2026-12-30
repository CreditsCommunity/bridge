// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {ECDSA} from "@openzeppelin/contracts/utils/cryptography/ECDSA.sol";
import {IUsdcVault} from "../interfaces/IUsdcVault.sol";
import {Claim, SignerSet} from "./VaultTypes.sol";

/// @notice Signature checks, signer-set validation and application of `UsdcVault`, kept out of the vault to stay under the EIP-170
///         size limit. External functions, linked at deploy and reached by DELEGATECALL from the vault only: the
///         code is fixed like the vault's, holds no state and touches only the storage the vault passes in.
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

    /// @dev Kind 0: no `creditsTo` and no fallback. Kind 1 (migration): both set, the fallback neither the vault nor
    ///      the token. Other kinds are refused. Here `address(this)` is the vault (DELEGATECALL).
    function validateClaim(Claim calldata c, address token) external view {
        if (c.amount == 0 || c.to == address(0) || c.to == address(this) || c.to == token) {
            revert IUsdcVault.BadClaim();
        }
        address fb = c.fallbackTo;
        bool bad = c.kind == 0
            ? c.creditsTo != bytes32(0) || fb != address(0)
            : c.kind != 1 || c.creditsTo == bytes32(0) || fb == address(0) || fb == address(this) || fb == token;
        if (bad) revert IUsdcVault.BadClaim();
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

    /// @dev Replaces the signer set with `s`, already validated and signed (spec 6.3 `updateSigners`): unbinds every
    ///      old key and node wallet (marking `removedAt`), binds the new ones (clearing `removedAt` of a re-added node
    ///      wallet), adds `foundersToAdd` not yet founders, and emits `SignersUpdated`. Returns the founders in the new
    ///      set.
    function applySet(
        SignerSet calldata s,
        address[] storage signers,
        address[] storage founders,
        mapping(address => bool) storage isSigner,
        mapping(address => bool) storage isFounder,
        mapping(address => bytes32) storage nodeWalletOf,
        mapping(bytes32 => address) storage signerOf,
        mapping(bytes32 => address) storage evmWalletOf,
        mapping(bytes32 => uint64) storage removedAt,
        mapping(address => bytes32) storage nodeWalletOfEvmWallet
    ) external returns (uint256 founderCount) {
        uint64 nowTs = uint64(block.timestamp);
        uint256 oldLen = signers.length;
        for (uint256 i = 0; i < oldLen; i++) {
            address old = signers[i];
            bytes32 nw = nodeWalletOf[old];
            isSigner[old] = false;
            signerOf[nw] = address(0);
            delete nodeWalletOfEvmWallet[evmWalletOf[nw]];
            evmWalletOf[nw] = address(0);
            removedAt[nw] = nowTs;
        }
        // `delete` cannot take a storage pointer: popping clears the same slots
        for (uint256 i = 0; i < oldLen; i++) {
            signers.pop();
        }
        uint256 n = s.signers.length;
        for (uint256 i = 0; i < n; i++) {
            address key = s.signers[i];
            bytes32 nw = s.nodeWallets[i];
            nodeWalletOf[key] = nw;
            signerOf[nw] = key;
            evmWalletOf[nw] = s.evmWallets[i];
            nodeWalletOfEvmWallet[s.evmWallets[i]] = nw;
            removedAt[nw] = 0;
            isSigner[key] = true;
            signers.push(key);
            if (isFounder[key]) founderCount++;
        }
        for (uint256 i = 0; i < s.foundersToAdd.length; i++) {
            address cand = s.foundersToAdd[i];
            if (!isFounder[cand]) {
                isFounder[cand] = true;
                founders.push(cand);
                founderCount++;
            }
        }
        emit IUsdcVault.SignersUpdated(s.nonce, s.signers);
    }

    function _tryRecover(bytes32 digest, bytes calldata sig) private pure returns (address signer, bool ok) {
        if (sig.length != 65) return (address(0), false);
        ECDSA.RecoverError err;
        (signer, err,) = ECDSA.tryRecover(digest, uint8(sig[64]), bytes32(sig[0:32]), bytes32(sig[32:64]));
        ok = err == ECDSA.RecoverError.NoError;
    }
}
