// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {Block, Claim, Migration, Pause, Unpause, VaultHashes} from "../src/lib/VaultTypes.sol";
import {MockSuccessorVault} from "./mocks/MockSuccessorVault.sol";
import {RevertingSuccessor} from "./mocks/RevertingSuccessor.sol";
import {PartialSuccessor} from "./mocks/PartialSuccessor.sol";
import {LazySuccessor} from "./mocks/LazySuccessor.sol";
import {ReentrantSuccessor} from "./mocks/ReentrantSuccessor.sol";

/// @notice setMigration and kind 1 claims (spec 6.3, 8.10, H7, M9). Setup: `_setupSeven` (threshold 4, cap 10,000,
///         dailyCap 2,000, whitelist R1..R3), 5,000 USDC deposited, then the vault is blocked at T0.
contract MigrationTest is VaultTestBase {
    address internal alice = makeAddr("alice");
    address internal user = makeAddr("user"); // fallback address of the migrating user
    bytes32 internal constant NEW_CS = bytes32(uint256(0xC5C5));

    uint256 internal constant T0 = 1_000 hours;
    uint256 internal constant EFFECTIVE = T0 + 7 days;

    MockSuccessorVault internal successor;

    function setUp() public {
        _setupSeven();
        _deposit(alice, 5_000 * USDC);
        vm.warp(T0);
        successor = new MockSuccessorVault(usdc, address(vault));
    }

    // ---------------------------------------------------------------- helpers

    function _block() internal {
        Block memory b = Block(vault.nonces(IUsdcVault.MsgKind.Block) + 1);
        vault.permanentBlock(b, _sigs(VaultHashes.hash(b), _r(1, 2, 3, 4)));
    }

    function _migration(address target) internal view returns (Migration memory m, bytes[] memory sigs) {
        m = Migration(vault.nonces(IUsdcVault.MsgKind.Migration) + 1, target);
        sigs = _sigs(VaultHashes.hash(m), _r(1, 2, 3, 4));
    }

    function _setMigration(address target) internal {
        (Migration memory m, bytes[] memory sigs) = _migration(target);
        vault.setMigration(m, sigs);
    }

    function _k1(uint64 id, address to, uint256 amount) internal view returns (Claim memory) {
        return Claim(id, 1, to, amount, NEW_CS, user);
    }

    function _wl(Claim memory c) internal returns (IUsdcVault.ClaimOutcome) {
        return vault.claim(c, _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6)));
    }

    function _nonWl(Claim memory c) internal returns (IUsdcVault.ClaimOutcome) {
        return vault.claim(c, _sigs(VaultHashes.hash(c), _r(4, 5, 6, 7)));
    }

    function _assertNoAllowance(address target) internal view {
        assertEq(usdc.allowance(address(vault), target), 0, "allowance left");
    }

    /// @dev Blocked, `target` registered at T0, now at its effective time.
    function _readyAt(address target) internal {
        _block();
        _setMigration(target);
        vm.warp(EFFECTIVE);
    }

    /// @dev A direct kind 1 claim of 300 USDC to `target` that must end at the fallback.
    function _expectFallback(address target) internal {
        Claim memory c = _k1(0, target, 300 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6));
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.MigrationFallbackPaid(0, user, 300 * USDC);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.Claimed(0, 1, user, 300 * USDC);
        assertEq(uint8(vault.claim(c, sigs)), uint8(IUsdcVault.ClaimOutcome.Paid));
        assertEq(usdc.balanceOf(user), 300 * USDC);
        assertEq(usdc.balanceOf(target), 0);
        assertEq(vault.userUsdc(), 4_700 * USDC);
        assertEq(usdc.balanceOf(address(vault)), 4_700 * USDC);
        assertTrue(vault.claimed(0));
        _assertNoAllowance(target);
    }

    // ------------------------------------------------------------ setMigration

    function test_Migration_onlyWhileWithdrawOnly() public {
        (Migration memory m, bytes[] memory sigs) = _migration(address(successor));
        vm.expectRevert(IUsdcVault.NotWithdrawOnly.selector);
        vault.setMigration(m, sigs);
        assertEq(vault.migrationTarget(), address(0));
    }

    function test_Migration_targetMustBeContract() public {
        _block();
        address[3] memory bad = [makeAddr("eoa"), address(vault), address(0)];
        for (uint256 i = 0; i < 3; i++) {
            (Migration memory m, bytes[] memory sigs) = _migration(bad[i]);
            vm.expectRevert(IUsdcVault.BadMigrationTarget.selector);
            vault.setMigration(m, sigs);
        }
        assertEq(vault.migrationTarget(), address(0));
    }

    function test_Migration_setNeedsThresholdAndNonce() public {
        _block();
        Migration memory m = Migration(1, address(successor));
        bytes[] memory few = _sigs(VaultHashes.hash(m), _r(1, 2, 3));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 3, 4));
        vault.setMigration(m, few);
        Migration memory m2 = Migration(2, address(successor));
        bytes[] memory sigs2 = _sigs(VaultHashes.hash(m2), _r(1, 2, 3, 4));
        vm.expectRevert(IUsdcVault.BadNonce.selector);
        vault.setMigration(m2, sigs2);
    }

    function test_Migration_setRecordsTargetAndTime() public {
        _block();
        (Migration memory m, bytes[] memory sigs) = _migration(address(successor));
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.MigrationSet(address(successor), uint64(EFFECTIVE));
        vault.setMigration(m, sigs);
        assertEq(vault.migrationTarget(), address(successor));
        assertEq(vault.migrationTime(), EFFECTIVE);
        assertEq(vault.nonces(IUsdcVault.MsgKind.Migration), 1);
    }

    // ------------------------------------------------------------ kind 1 claims

    function test_Migration_kind1PaidToTargetAfter7Days() public {
        _readyAt(address(successor));
        Claim memory c = _k1(0, address(successor), 300 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6));
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.MigratedToTarget(0, address(successor), 300 * USDC, NEW_CS);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.Claimed(0, 1, address(successor), 300 * USDC);
        assertEq(uint8(vault.claim(c, sigs)), uint8(IUsdcVault.ClaimOutcome.Paid));
        assertEq(usdc.balanceOf(address(successor)), 300 * USDC);
        assertEq(successor.lastCreditsTo(), NEW_CS);
        assertEq(usdc.balanceOf(user), 0);
        assertEq(vault.userUsdc(), 4_700 * USDC);
        assertEq(vault.windowTotal(), 300 * USDC);
        assertTrue(vault.claimed(0));
        _assertNoAllowance(address(successor));
    }

    function test_Migration_beforeEffectiveTimePaysFallback() public {
        _block();
        _setMigration(address(successor));
        vm.warp(EFFECTIVE - 1);
        _expectFallback(address(successor));
    }

    function test_Migration_unsetTargetPaysFallback() public {
        _block();
        vm.warp(EFFECTIVE);
        _expectFallback(address(successor));
    }

    function test_Migration_notBlockedPaysFallback() public {
        vm.warp(EFFECTIVE);
        _expectFallback(address(successor));
    }

    function test_Migration_otherRecipientPaysFallback() public {
        _readyAt(address(successor));
        MockSuccessorVault other = new MockSuccessorVault(usdc, address(vault));
        _expectFallback(address(other));
        _assertNoAllowance(address(successor));
    }

    function test_Migration_revertingTargetPaysFallback() public {
        RevertingSuccessor t = new RevertingSuccessor();
        _readyAt(address(t));
        _expectFallback(address(t));
    }

    function test_Migration_noPullPaysFallback() public {
        LazySuccessor t = new LazySuccessor();
        _readyAt(address(t));
        _expectFallback(address(t));
    }

    function test_Migration_directPartialPullQueuesThenFallback() public {
        PartialSuccessor t = new PartialSuccessor(usdc);
        _readyAt(address(t));
        Claim memory c = _k1(0, address(t), 300 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6));
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.ClaimQueued(0, 0, uint64(EFFECTIVE), false);
        assertEq(uint8(vault.claim(c, sigs)), uint8(IUsdcVault.ClaimOutcome.Queued));
        assertTrue(vault.claimed(0));
        assertEq(vault.userUsdc(), 5_000 * USDC);
        assertEq(usdc.balanceOf(address(vault)), 5_000 * USDC);
        assertEq(usdc.balanceOf(address(t)), 0); // the partial pull was undone
        assertEq(vault.windowTotal(), 0);
        _assertNoAllowance(address(t));
        IUsdcVault.QueuedClaim memory q = vault.queued(0);
        assertEq(q.firstSeen, EFFECTIVE);
        assertEq(q.unlockTime, EFFECTIVE);
        assertFalse(q.delayed);
        assertFalse(q.paid);
        assertEq(q.kind, 1);
        assertEq(q.fallbackTo, user);

        // before 30 days: the target is tried again and fails, the entry stays queued
        vm.warp(EFFECTIVE + 1 days);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimFailed(0, 0);
        assertEq(vault.executeQueued(10), 0);
        assertFalse(vault.queued(0).paid);
        assertEq(vault.queued(0).unlockTime, type(uint64).max); // set aside
        assertEq(vault.queueHead(), 1);
        assertEq(vault.userUsdc(), 5_000 * USDC);
        assertEq(usdc.balanceOf(address(t)), 0);
        _assertNoAllowance(address(t));

        // 30 days after it was queued: the fallback is paid, to whoever names the entry
        vm.warp(EFFECTIVE + 30 days);
        assertEq(vault.executeQueued(10), 0);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.MigrationFallbackPaid(0, user, 300 * USDC);
        assertEq(vault.executeQueuedFrom(0, 1), 1);
        assertEq(usdc.balanceOf(user), 300 * USDC);
        assertEq(usdc.balanceOf(address(t)), 0);
        assertEq(vault.userUsdc(), 4_700 * USDC);
        assertTrue(vault.queued(0).paid);
        _assertNoAllowance(address(t));
    }

    function test_Migration_reentrantSuccessorFails() public {
        ReentrantSuccessor t = new ReentrantSuccessor(usdc, address(vault));
        _readyAt(address(t));
        _expectFallback(address(t));
    }

    function test_Migration_directRefusedFallbackQueuesAndRetries() public {
        _block(); // no target set: the fallback is the only route
        vm.warp(EFFECTIVE);
        vm.mockCallRevert(address(usdc), abi.encodeCall(IERC20.transfer, (user, 300 * USDC)), "blacklisted");
        Claim memory c = _k1(0, address(successor), 300 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6));
        assertEq(uint8(vault.claim(c, sigs)), uint8(IUsdcVault.ClaimOutcome.Queued));
        assertTrue(vault.claimed(0));
        assertEq(usdc.balanceOf(user), 0);
        assertEq(vault.userUsdc(), 5_000 * USDC);
        assertEq(vault.windowTotal(), 0);
        assertFalse(vault.queued(0).paid);

        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimFailed(0, 0);
        assertEq(vault.executeQueued(10), 0);
        assertEq(usdc.balanceOf(user), 0);

        vm.clearMockedCalls();
        vm.warp(EFFECTIVE + 1 hours);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.MigrationFallbackPaid(0, user, 300 * USDC);
        assertEq(vault.executeQueuedFrom(0, 1), 1);
        assertEq(usdc.balanceOf(user), 300 * USDC);
        assertEq(vault.userUsdc(), 4_700 * USDC);
    }

    function test_Migration_kind1RefusedWhilePaused() public {
        _readyAt(address(successor));
        Pause memory p = Pause(1, uint64(EFFECTIVE + 1 hours));
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(pkOf(1), vault.hashTypedData(VaultHashes.hash(p)));
        vault.pause(p, abi.encodePacked(r, s, v));
        Claim memory c = _k1(0, address(successor), 300 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6));
        vm.expectRevert(IUsdcVault.PausedClaimRefused.selector);
        vault.claim(c, sigs);
        assertFalse(vault.claimed(0));
    }

    function test_Migration_kind1FieldsRequired() public {
        _readyAt(address(successor));
        Claim[] memory bad = new Claim[](4);
        bad[0] = Claim(0, 1, address(successor), 300 * USDC, bytes32(0), user); // creditsTo 0
        bad[1] = Claim(0, 1, address(successor), 300 * USDC, NEW_CS, address(0)); // fallback 0
        bad[2] = Claim(0, 1, address(successor), 300 * USDC, NEW_CS, address(vault)); // fallback the vault
        bad[3] = Claim(0, 1, address(successor), 300 * USDC, NEW_CS, address(usdc)); // fallback the token
        for (uint256 i = 0; i < bad.length; i++) {
            bytes[] memory sigs = _sigs(VaultHashes.hash(bad[i]), _r(1, 2, 4, 6));
            vm.expectRevert(IUsdcVault.BadClaim.selector);
            vault.claim(bad[i], sigs);
        }
        assertFalse(vault.claimed(0));
    }

    // ------------------------------------------------------------ queued kind 1

    function _pauseAt(uint256 ts) internal {
        Pause memory p = Pause(vault.pauseNonces(keyOf(1)) + 1, uint64(ts + 1 hours));
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(pkOf(1), vault.hashTypedData(VaultHashes.hash(p)));
        vault.pause(p, abi.encodePacked(r, s, v));
    }

    function _unpause() internal {
        Unpause memory u = Unpause(vault.nonces(IUsdcVault.MsgKind.Unpause) + 1, false);
        vault.unpause(u, _sigs(VaultHashes.hash(u), _r(1, 2, 3, 4, 5)));
    }

    function test_Migration_queuedPaidToTarget() public {
        _readyAt(address(successor));
        Claim memory c = _k1(0, address(successor), 1_100 * USDC);
        assertEq(uint8(_nonWl(c)), uint8(IUsdcVault.ClaimOutcome.Queued)); // H3: delayed 24 h
        IUsdcVault.QueuedClaim memory q = vault.queued(0);
        assertEq(q.kind, 1);
        assertEq(q.creditsTo, NEW_CS);
        assertEq(q.fallbackTo, user);
        vm.warp(EFFECTIVE + 24 hours);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(0, 0);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.MigratedToTarget(0, address(successor), 1_100 * USDC, NEW_CS);
        assertEq(vault.executeQueued(10), 1);
        assertEq(usdc.balanceOf(address(successor)), 1_100 * USDC);
        assertEq(vault.userUsdc(), 3_900 * USDC);
        assertTrue(vault.queued(0).paid);
        assertEq(vault.queueHead(), 1);
        _assertNoAllowance(address(successor));
    }

    function test_Migration_queuedMoreThan30DaysPaysFallback() public {
        _readyAt(address(successor));
        Claim memory c = _k1(0, address(successor), 1_100 * USDC);
        assertEq(uint8(_nonWl(c)), uint8(IUsdcVault.ClaimOutcome.Queued));
        vm.warp(EFFECTIVE + 1 hours);
        _pauseAt(EFFECTIVE + 1 hours);
        vm.warp(EFFECTIVE + 31 days);
        _unpause();
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(0, 0);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.MigrationFallbackPaid(0, user, 1_100 * USDC);
        assertEq(vault.executeQueued(10), 1);
        assertEq(usdc.balanceOf(user), 1_100 * USDC);
        assertEq(usdc.balanceOf(address(successor)), 0);
        assertEq(vault.userUsdc(), 3_900 * USDC);
        _assertNoAllowance(address(successor));
    }

    function test_Migration_queuedJustBefore30DaysPaysTarget() public {
        _readyAt(address(successor));
        assertEq(uint8(_nonWl(_k1(0, address(successor), 1_100 * USDC))), uint8(IUsdcVault.ClaimOutcome.Queued));
        vm.warp(EFFECTIVE + 30 days - 1);
        assertEq(vault.executeQueued(10), 1);
        assertEq(usdc.balanceOf(address(successor)), 1_100 * USDC);
        assertEq(usdc.balanceOf(user), 0);
    }

    function test_Migration_queuedPartialPullFailsAndRetries() public {
        PartialSuccessor t = new PartialSuccessor(usdc);
        _readyAt(address(t));
        assertEq(uint8(_nonWl(_k1(0, address(t), 1_100 * USDC))), uint8(IUsdcVault.ClaimOutcome.Queued));
        vm.warp(EFFECTIVE + 24 hours);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimFailed(0, 0);
        assertEq(vault.executeQueued(10), 0);
        assertFalse(vault.queued(0).paid);
        assertEq(vault.userUsdc(), 5_000 * USDC);
        assertEq(usdc.balanceOf(address(vault)), 5_000 * USDC);
        assertEq(usdc.balanceOf(address(t)), 0);
        assertEq(vault.windowTotal(), 0);
        assertEq(vault.queued(0).unlockTime, type(uint64).max); // set aside
        assertEq(vault.queueHead(), 1);
        _assertNoAllowance(address(t));
        // 30 days after it was queued, the fallback is paid
        vm.warp(EFFECTIVE + 30 days);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.MigrationFallbackPaid(0, user, 1_100 * USDC);
        assertEq(vault.executeQueuedFrom(0, 1), 1);
        assertEq(usdc.balanceOf(user), 1_100 * USDC);
        assertEq(vault.queueHead(), 1);
        _assertNoAllowance(address(t));
    }

    function test_Migration_queuedRefusedFallbackFailsAndRetries() public {
        _block();
        vm.warp(EFFECTIVE);
        assertEq(uint8(_nonWl(_k1(0, address(successor), 1_100 * USDC))), uint8(IUsdcVault.ClaimOutcome.Queued));
        vm.warp(EFFECTIVE + 24 hours);
        vm.mockCallRevert(address(usdc), abi.encodeCall(IERC20.transfer, (user, 1_100 * USDC)), "blacklisted");
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimFailed(0, 0);
        assertEq(vault.executeQueued(10), 0);
        assertFalse(vault.queued(0).paid);
        assertEq(vault.userUsdc(), 5_000 * USDC);
        assertEq(vault.windowTotal(), 0);
        vm.clearMockedCalls();
        assertEq(vault.executeQueued(10), 0);
        assertEq(vault.executeQueuedFrom(0, 1), 1);
        assertEq(usdc.balanceOf(user), 1_100 * USDC);
    }

    function test_Migration_queuedReentrantSuccessorPaysFallback() public {
        ReentrantSuccessor t = new ReentrantSuccessor(usdc, address(vault));
        _readyAt(address(t));
        assertEq(uint8(_nonWl(_k1(0, address(t), 1_100 * USDC))), uint8(IUsdcVault.ClaimOutcome.Queued));
        vm.warp(EFFECTIVE + 24 hours);
        assertEq(vault.executeQueued(10), 1);
        assertEq(usdc.balanceOf(user), 1_100 * USDC);
        assertEq(usdc.balanceOf(address(t)), 0);
        _assertNoAllowance(address(t));
    }

    function test_Migration_selfPayoutOnlyFromVault() public {
        IUsdcVault.QueuedClaim memory q;
        vm.expectRevert(IUsdcVault.OnlyVault.selector);
        vault.payMigration(0, q);
        vm.expectRevert(IUsdcVault.OnlyVault.selector);
        vault.payMigration(type(uint256).max, q);
    }

    function test_Migration_allowanceAlwaysZeroAfter() public {
        _block();
        address[5] memory targets = [
            address(new MockSuccessorVault(usdc, address(vault))),
            address(new RevertingSuccessor()),
            address(new LazySuccessor()),
            address(new ReentrantSuccessor(usdc, address(vault))),
            address(new PartialSuccessor(usdc))
        ];
        uint256 ts = T0;
        for (uint256 i = 0; i < targets.length; i++) {
            _setMigration(targets[i]);
            ts += 7 days;
            vm.warp(ts);
            Claim memory c = _k1(uint64(i), targets[i], 100 * USDC);
            bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6));
            IUsdcVault.ClaimOutcome o = vault.claim(c, sigs);
            // the partial pull is undone and the claim queued
            assertEq(uint8(o), uint8(i == 4 ? IUsdcVault.ClaimOutcome.Queued : IUsdcVault.ClaimOutcome.Paid));
            _assertNoAllowance(targets[i]);
        }
        assertEq(usdc.balanceOf(targets[4]), 0);
        assertEq(usdc.balanceOf(targets[0]), 100 * USDC);
        assertEq(usdc.balanceOf(user), 300 * USDC);
        assertEq(vault.userUsdc(), 4_600 * USDC);
    }
}
