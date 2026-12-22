// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {FounderRemoval, FounderRemovalCancel, VaultHashes} from "../src/lib/VaultTypes.sol";

contract FoundersTest is VaultTestBase {
    function _remove(uint64 nonce, uint256 r, uint256[] memory by) internal {
        FounderRemoval memory m = FounderRemoval(nonce, keyOf(r));
        vault.requestFounderRemoval(m, _sigs(VaultHashes.hash(m), by));
    }

    function _cancel(uint64 nonce, uint256 r, uint256[] memory by) internal {
        FounderRemovalCancel memory m = FounderRemovalCancel(nonce, keyOf(r));
        vault.cancelFounderRemoval(m, _sigs(VaultHashes.hash(m), by));
    }

    function test_FounderRemoval_selfSignedIsImmediate() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        assertEq(vault.foundersInSet(), 3);
        vm.expectEmit(true, false, false, false);
        emit IUsdcVault.FounderRemoved(keyOf(3));
        _remove(1, 3, _r(3));
        assertFalse(vault.isFounder(keyOf(3)));
        assertEq(vault.foundersInSet(), 2);
        assertTrue(vault.isSigner(keyOf(3)));
        assertEq(vault.founders().length, 2);
        assertEq(vault.foundersBelowTwoSince(), 0);
    }

    function test_FounderRemoval_selfSignedBelowTwoStartsClock() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        _remove(1, 3, _r(3));
        _remove(2, 2, _r(2));
        assertEq(vault.foundersInSet(), 1);
        assertEq(vault.foundersBelowTwoSince(), block.timestamp);
    }

    function test_FounderRemoval_thresholdTakes30Days() public {
        _setupSeven();
        uint64 t0 = uint64(block.timestamp);
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.FounderRemovalRequested(keyOf(1), t0 + 30 days);
        _remove(1, 1, _r(4, 5, 6, 7));
        assertEq(vault.pendingFounderRemoval(keyOf(1)), t0 + 30 days);
        assertTrue(vault.isFounder(keyOf(1)));

        vm.warp(t0 + 30 days - 1);
        vm.expectRevert(IUsdcVault.RemovalNotMature.selector);
        vault.finalizeFounderRemoval(keyOf(1));

        vm.warp(t0 + 30 days);
        vault.finalizeFounderRemoval(keyOf(1));
        assertFalse(vault.isFounder(keyOf(1)));
        assertEq(vault.foundersInSet(), 2);
        assertEq(vault.pendingFounderRemoval(keyOf(1)), 0);
        assertTrue(vault.isSigner(keyOf(1)));

        vm.expectRevert(IUsdcVault.RemovalNotPending.selector);
        vault.finalizeFounderRemoval(keyOf(1));
    }

    function test_FounderRemoval_cancelledByFounderMajority() public {
        _setupSeven();
        _remove(1, 1, _r(4, 5, 6, 7));
        vm.expectEmit(true, false, false, false);
        emit IUsdcVault.FounderRemovalCancelled(keyOf(1));
        _cancel(1, 1, _r(2, 3));
        assertEq(vault.pendingFounderRemoval(keyOf(1)), 0);
        assertTrue(vault.isFounder(keyOf(1)));
        vm.warp(block.timestamp + 31 days);
        vm.expectRevert(IUsdcVault.RemovalNotPending.selector);
        vault.finalizeFounderRemoval(keyOf(1));
    }

    function test_FounderRemoval_cancelNeedsFounderSigs() public {
        _setupSeven();
        _remove(1, 1, _r(4, 5, 6, 7));
        FounderRemovalCancel memory m = FounderRemovalCancel(1, keyOf(1));
        bytes[] memory sigs = _sigs(VaultHashes.hash(m), _r(4, 5, 6, 7));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 0, 2));
        vault.cancelFounderRemoval(m, sigs);
    }

    function test_FounderRemoval_cancelWithoutPendingReverts() public {
        _setupSeven();
        FounderRemovalCancel memory m = FounderRemovalCancel(1, keyOf(1));
        bytes[] memory sigs = _sigs(VaultHashes.hash(m), _r(2, 3));
        vm.expectRevert(IUsdcVault.RemovalNotPending.selector);
        vault.cancelFounderRemoval(m, sigs);
    }

    function test_FounderRemoval_selfSignedClearsPending() public {
        _setupSeven();
        _remove(1, 1, _r(4, 5, 6, 7));
        _remove(2, 1, _r(1));
        assertEq(vault.pendingFounderRemoval(keyOf(1)), 0);
        assertFalse(vault.isFounder(keyOf(1)));
        assertEq(vault.foundersInSet(), 2);
    }

    function test_FounderRemoval_nonFounderReverts() public {
        _setupSeven();
        FounderRemoval memory m = FounderRemoval(1, keyOf(4));
        bytes[] memory sigs = _sigs(VaultHashes.hash(m), _r(4, 5, 6, 7));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotFounder.selector, keyOf(4)));
        vault.requestFounderRemoval(m, sigs);
    }

    function test_FounderRemoval_otherSingleSignatureReverts() public {
        _setupSeven();
        FounderRemoval memory m = FounderRemoval(1, keyOf(1));
        bytes[] memory sigs = _sigs(VaultHashes.hash(m), _r(2));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 1, 4));
        vault.requestFounderRemoval(m, sigs);
    }

    function test_FounderRemoval_cancelHasOwnNonce() public {
        _setupSeven();
        IUsdcVault.MsgKind rk = IUsdcVault.MsgKind.FounderRemoval;
        IUsdcVault.MsgKind ck = IUsdcVault.MsgKind.FounderRemovalCancel;
        _remove(1, 1, _r(4, 5, 6, 7));
        assertEq(vault.nonces(rk), 1);
        assertEq(vault.nonces(ck), 0);
        // a cancel signed at the cancel counter (1) is not invalidated by the request at removal nonce 1
        _cancel(1, 1, _r(2, 3));
        assertEq(vault.nonces(rk), 1);
        assertEq(vault.nonces(ck), 1);
        _remove(2, 2, _r(2));
        assertEq(vault.nonces(rk), 2);
        assertEq(vault.nonces(ck), 1);

        FounderRemoval memory m = FounderRemoval(2, keyOf(3));
        bytes[] memory sigs = _sigs(VaultHashes.hash(m), _r(3));
        vm.expectRevert(IUsdcVault.BadNonce.selector);
        vault.requestFounderRemoval(m, sigs);
    }
}
