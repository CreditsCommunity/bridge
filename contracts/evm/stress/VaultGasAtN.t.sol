// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {console} from "forge-std/Test.sol";
import {VaultTestBase} from "../test/utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {Claim, SignerSet, VaultHashes} from "../src/lib/VaultTypes.sol";

/// @notice Gas of the signed calls at the largest signer sets (N = 16 and N = 64, the vault's MAX_SIGNERS), not part of the
///         green suite. Signatures: claim and most calls need `threshold()` (capped at 7); `updateSigners` needs a majority
///         (N/2 + 1), the heaviest. One block on Polygon PoS was 45M gas when this was written.
contract VaultGasAtN is VaultTestBase {
    address internal alice = makeAddr("alice");
    uint64 internal nextId;
    uint256 internal constant BLOCK_GAS = 45_000_000;

    /// @dev Storage read as in a new transaction. The figures leave out the 21,000 of a transaction and its calldata.
    function _cool() internal {
        (bool ok,) = address(vm).call(abi.encodeWithSignature("cool(address)", address(vault)));
        (bool ok2,) = address(vm).call(abi.encodeWithSignature("cool(address)", address(usdc)));
        require(ok && ok2, "cool");
    }

    function _rangeBy(uint256 a, uint256 b) internal pure returns (uint256[] memory v) {
        v = new uint256[](b - a + 1);
        for (uint256 i = 0; i < v.length; i++) {
            v[i] = a + i;
        }
    }

    /// @dev Deploys 3 founders, then a signer set of N (R1..RN), all founders frozen out so a majority is plain keys.
    function _deployN(uint256 n) internal {
        _deploy(3, 20_000 * 1e6, 4_000 * 1e6); // constructor caps cap at FOUNDER_CAP
        _setSigners(_range(n > 7 ? 7 : n), _r(1, 2), _none(), false); // grow in steps the majority rule allows
        if (n > 7) _setSigners(_range(n), _r(1, 2, 3, 4), _none(), false);
        assertEq(vault.signerCount(), n);
        vault.h_setCaps(1_000_000 * 1e6, 200_000 * 1e6); // room for the deposits below (harness, not a rule check)
    }

    function _claimGas(uint256 n) internal returns (uint256 g) {
        _deployN(n);
        _deposit(alice, 500_000 * 1e6);
        uint256 t = vault.threshold();
        Claim memory c = Claim(nextId++, 0, alice, 100 * 1e6, bytes32(0), address(0));
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _rangeBy(1, t));
        _cool();
        uint256 g0 = gasleft();
        vault.claim(c, sigs);
        g = g0 - gasleft();
    }

    function _updateSignersGas(uint256 n) internal returns (uint256 g, uint256 sigsN) {
        _deployN(n);
        uint256 maj = n / 2 + 1;
        sigsN = maj;
        // rotate every key to its alt key, signed by a majority of the current set
        uint256[] memory rs = _range(n);
        uint256[] memory pks = new uint256[](n);
        for (uint256 i = 0; i < n; i++) {
            pks[i] = altPkOf(i + 1);
        }
        SignerSet memory s = _mkSetKeys(pks, rs, _pksOfNone(), false);
        bytes[] memory sigs = _sigs(VaultHashes.hash(s), _rangeBy(1, maj));
        _cool();
        uint256 g0 = gasleft();
        vault.updateSigners(s, sigs);
        g = g0 - gasleft();
    }

    function _pksOfNone() internal pure returns (uint256[] memory) {
        return new uint256[](0);
    }

    function test_gas_claim_at_16_and_64() public {
        uint256 g16 = _claimGas(16);
        console.log("claim threshold sigs, N=16, gas", g16);
        uint256 g64 = _claimGas(64);
        console.log("claim threshold sigs, N=64, gas", g64);
        assertLt(g64, BLOCK_GAS);
    }

    function test_gas_updateSigners_at_16_and_64() public {
        (uint256 g16, uint256 s16) = _updateSignersGas(16);
        console.log("updateSigners N=16, majority sigs", s16);
        console.log("updateSigners N=16, gas", g16);
        (uint256 g64, uint256 s64) = _updateSignersGas(64);
        console.log("updateSigners N=64, majority sigs", s64);
        console.log("updateSigners N=64, gas", g64);
        assertLt(g64, BLOCK_GAS);
    }

    function test_gas_executeQueued_batch_at_64() public {
        _deployN(64);
        _deposit(alice, 500_000 * 1e6);
        // queue 50 small claims over the daily cap, then one executeQueued for all
        uint256 t = vault.threshold();
        vault.h_setCaps(1_000_000 * 1e6, 3 * 1e6); // daily cap 3: after a few paid, the rest exceed it and queue (unlocked)
        uint256 queuedN;
        for (uint256 i = 0; i < 50; i++) {
            Claim memory c = Claim(nextId++, 0, alice, 1 * 1e6, bytes32(0), address(0));
            if (vault.claim(c, _sigs(VaultHashes.hash(c), _rangeBy(1, t))) == IUsdcVault.ClaimOutcome.Queued) {
                queuedN++;
            }
        }
        vault.h_setCaps(1_000_000 * 1e6, 200_000 * 1e6);
        console.log("queued entries", queuedN);
        _cool();
        uint256 g0 = gasleft();
        uint256 paid = vault.executeQueued(50);
        uint256 g = g0 - gasleft();
        console.log("executeQueued 50 entries paid", paid);
        console.log("executeQueued 50 entries gas", g);
        console.log("gas per paid entry", g / (paid == 0 ? 1 : paid));
    }
}
