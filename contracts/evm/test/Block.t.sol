// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {Block, Cap, Claim, Pause, Unpause, VaultHashes} from "../src/lib/VaultTypes.sol";

/// @notice permanentBlock and withdraw-only (spec 6.3, 8.10). Setup: `_setupSeven` (threshold 4).
contract BlockTest is VaultTestBase {
    address internal alice = makeAddr("alice");
    address internal bob = makeAddr("bob");

    uint256 internal constant T0 = 1_000 hours;

    function setUp() public {
        _setupSeven();
        vm.warp(T0);
    }

    function _block(uint64 nonce) internal {
        Block memory b = Block(nonce);
        vault.permanentBlock(b, _sigs(VaultHashes.hash(b), _r(1, 2, 3, 4)));
    }

    function _claim(uint64 id, address to, uint256 amount) internal pure returns (Claim memory) {
        return Claim(id, 0, to, amount, bytes32(0), address(0));
    }

    function test_Block_setsWithdrawOnlyAndBlockedDepositId() public {
        _deposit(alice, 100 * USDC);
        _deposit(alice, 100 * USDC);
        _deposit(alice, 100 * USDC);
        assertFalse(vault.withdrawOnly());

        Block memory b = Block(1);
        bytes[] memory sigs = _sigs(VaultHashes.hash(b), _r(1, 2, 3, 4));
        vm.expectEmit(false, false, false, true);
        emit IUsdcVault.VaultBlocked(3);
        vault.permanentBlock(b, sigs);
        assertTrue(vault.withdrawOnly());
        assertEq(vault.blockedDepositId(), 3);
        assertEq(vault.nonces(IUsdcVault.MsgKind.Block), 1);

        usdc.mint(alice, 100 * USDC);
        uint256 fee = vault.currentGasFee();
        vm.deal(alice, fee);
        vm.startPrank(alice);
        usdc.approve(address(vault), 100 * USDC);
        vm.expectRevert(IUsdcVault.DepositsClosed.selector);
        vault.deposit{value: fee}(100 * USDC, bytes32(uint256(1)), 0);
        vm.stopPrank();

        Claim memory c = _claim(0, bob, 50 * USDC);
        assertEq(uint8(vault.claim(c, _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6)))), uint8(IUsdcVault.ClaimOutcome.Paid));
        assertEq(usdc.balanceOf(bob), 50 * USDC);

        Block memory b2 = Block(2);
        bytes[] memory sigs2 = _sigs(VaultHashes.hash(b2), _r(1, 2, 3, 4));
        vm.expectRevert(IUsdcVault.AlreadyBlocked.selector);
        vault.permanentBlock(b2, sigs2);
        vm.expectRevert(IUsdcVault.AlreadyBlocked.selector);
        vault.permanentBlock(b, sigs);
    }

    function test_Block_needsThresholdAndNonce() public {
        Block memory b = Block(1);
        bytes[] memory few = _sigs(VaultHashes.hash(b), _r(1, 2, 3));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 3, 4));
        vault.permanentBlock(b, few);
        Block memory b2 = Block(2);
        bytes[] memory sigs2 = _sigs(VaultHashes.hash(b2), _r(1, 2, 3, 4));
        vm.expectRevert(IUsdcVault.BadNonce.selector);
        vault.permanentBlock(b2, sigs2);
        assertFalse(vault.withdrawOnly());
    }

    function test_Block_pauseAndCapsStillWork() public {
        _deposit(alice, 1_000 * USDC);
        _block(1);

        // pause by R1, unpause by 5 (unpauseThreshold for 7)
        Pause memory p = Pause(1, uint64(T0 + 1 hours));
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(pkOf(1), vault.hashTypedData(VaultHashes.hash(p)));
        vault.pause(p, abi.encodePacked(r, s, v));
        assertTrue(vault.paused());
        Unpause memory u = Unpause(1, false);
        vault.unpause(u, _sigs(VaultHashes.hash(u), _r(1, 2, 3, 4, 5)));
        assertFalse(vault.paused());

        Cap memory c = Cap(1, 5_000 * USDC, 1_000 * USDC);
        vault.setCap(c, _sigs(VaultHashes.hash(c), _r(1, 2, 3, 4)));
        assertEq(vault.cap(), 5_000 * USDC);
        assertEq(vault.dailyCap(), 1_000 * USDC);
        assertTrue(vault.withdrawOnly());
    }
}
