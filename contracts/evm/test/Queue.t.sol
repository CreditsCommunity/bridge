// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {Claim, VaultHashes} from "../src/lib/VaultTypes.sol";

/// @notice executeQueued (spec 6.3, F10). Setup: `_setupSeven` (cap 10,000, dailyCap 2,000, whitelist R1..R3).
contract QueueTest is VaultTestBase {
    address internal alice = makeAddr("alice");
    address internal bob = makeAddr("bob");
    address internal erin = makeAddr("erin");
    address internal carol = makeAddr("carol"); // a recipient the token refuses in some tests

    uint64 internal nextId;

    /// @dev Constant start time at an hour boundary. A local copy of `block.timestamp` is not used: with via-IR it
    ///      can be re-read after `vm.warp`.
    uint256 internal constant T0 = 1_000 hours;

    function _start() internal returns (uint256) {
        vm.warp(T0);
        return T0;
    }

    function _claim(uint64 id, address to, uint256 amount) internal pure returns (Claim memory) {
        return Claim(id, 0, to, amount, bytes32(0), address(0));
    }

    /// @dev Next withdrawal id, signed by a whitelist majority (not delayed by H3).
    function _wl(address to, uint256 amount) internal returns (IUsdcVault.ClaimOutcome) {
        Claim memory c = _claim(nextId++, to, amount);
        return vault.claim(c, _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6)));
    }

    /// @dev Next withdrawal id, signed without a whitelist majority.
    function _nonWl(address to, uint256 amount) internal returns (IUsdcVault.ClaimOutcome) {
        Claim memory c = _claim(nextId++, to, amount);
        return vault.claim(c, _sigs(VaultHashes.hash(c), _r(4, 5, 6, 7)));
    }

    function _paid(IUsdcVault.ClaimOutcome o) internal pure {
        assertEq(uint8(o), uint8(IUsdcVault.ClaimOutcome.Paid), "expected Paid");
    }

    function _queued(IUsdcVault.ClaimOutcome o) internal pure {
        assertEq(uint8(o), uint8(IUsdcVault.ClaimOutcome.Queued), "expected Queued");
    }

    // ------------------------------------------------------------- brief cases

    function test_ExecuteQueued_paysDelayedClaimAfter24h_16_2_B3() public {
        _setupSeven();
        _deposit(alice, 1_500 * USDC);
        uint256 t = _start();
        _queued(_nonWl(erin, 1_199_950_000));
        vm.warp(t + 24 hours - 1);
        assertEq(vault.executeQueued(10), 0);
        assertEq(usdc.balanceOf(erin), 0);
        vm.warp(t + 24 hours);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(0, 0);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.Claimed(0, 0, erin, 1_199_950_000);
        assertEq(vault.executeQueued(10), 1);
        assertEq(usdc.balanceOf(erin), 1_199_950_000);
        assertEq(vault.queueHead(), 1);
        assertTrue(vault.queued(0).paid);
        assertEq(vault.userUsdc(), 300_050_000);
        assertEq(vault.windowTotal(), 1_199_950_000);
    }

    function test_ExecuteQueued_16_2_B4_threeBurnsOverMoreThanADay() public {
        _setupSeven();
        _deposit(alice, 5_000 * USDC);
        uint256 t = _start();
        _paid(_wl(erin, 2_000 * USDC));
        _queued(_wl(erin, 2_000 * USDC));
        _queued(_wl(erin, 1_000 * USDC));
        assertEq(vault.executeQueued(10), 0);
        vm.warp(t + 24 hours);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(0, 1);
        assertEq(vault.executeQueued(10), 1);
        assertEq(usdc.balanceOf(erin), 4_000 * USDC);
        assertEq(vault.queueHead(), 1);
        assertFalse(vault.queued(1).paid);
        vm.warp(t + 48 hours);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(1, 2);
        assertEq(vault.executeQueued(10), 1);
        assertEq(usdc.balanceOf(erin), 5_000 * USDC);
        assertEq(vault.queueHead(), 2);
        assertEq(vault.userUsdc(), 0);
    }

    function test_ExecuteQueued_reservesHeadRoom() public {
        _setupSeven();
        _deposit(alice, 3_000 * USDC);
        uint256 t = _start();
        _paid(_wl(erin, 900 * USDC));
        _queued(_wl(erin, 1_500 * USDC)); // index 0, unlocked
        _queued(_wl(bob, 50 * USDC)); // index 1: 900 + 50 + 1,500 > 2,000
        assertEq(vault.executeQueued(10), 0); // 50 would leave no room for 1,500
        assertEq(usdc.balanceOf(bob), 0);
        vm.warp(t + 24 hours);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(0, 1);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(1, 2);
        assertEq(vault.executeQueued(10), 2);
        assertEq(usdc.balanceOf(erin), 2_400 * USDC);
        assertEq(usdc.balanceOf(bob), 50 * USDC);
        assertEq(vault.queueHead(), 2);
        assertEq(vault.windowTotal(), 1_550 * USDC);
    }

    function test_ExecuteQueued_laterSmallClaimPaidWhenRoomLeft() public {
        _setupSeven();
        _deposit(alice, 5_000 * USDC);
        uint256 t = _start(); // start of an hour
        _paid(_wl(erin, 1_600 * USDC));
        vm.warp(t + 1 hours);
        _paid(_wl(erin, 200 * USDC)); // window 1,800
        _queued(_nonWl(erin, 1_500 * USDC)); // index 0, delayed until t + 25h
        _queued(_wl(bob, 300 * USDC)); // index 1, unlocked: 1,800 + 300 > 2,000
        vm.warp(t + 24 hours); // the 1,600 has left the window, the 200 has not
        assertEq(vault.windowTotal(), 200 * USDC);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(1, 3);
        assertEq(vault.executeQueued(10), 1); // locked entries reserve nothing
        assertEq(usdc.balanceOf(bob), 300 * USDC);
        assertEq(vault.queueHead(), 0);
        assertFalse(vault.queued(0).paid);
        assertTrue(vault.queued(1).paid);
    }

    function test_ExecuteQueued_headAboveDailyCapPaidWhenWindowEmpty() public {
        _setupSeven();
        _deposit(alice, 5_000 * USDC);
        uint256 t = _start(); // start of an hour
        _paid(_wl(erin, 1_900 * USDC));
        vm.warp(t + 1 hours);
        _paid(_wl(erin, 100 * USDC));
        _queued(_wl(bob, 1_500 * USDC)); // index 0, unlocked
        vault.h_setCaps(10_000 * USDC, 1_000 * USDC);
        vm.warp(t + 24 hours);
        assertEq(vault.windowTotal(), 100 * USDC);
        assertEq(vault.executeQueued(10), 0);
        vm.warp(t + 25 hours);
        assertEq(vault.windowTotal(), 0);
        assertEq(vault.executeQueued(10), 1);
        assertEq(usdc.balanceOf(bob), 1_500 * USDC);
        assertEq(vault.windowTotal(), 1_500 * USDC);
        assertEq(vault.queueHead(), 1);
    }

    function test_ExecuteQueued_noopCasesReturnZero() public {
        _setupSeven();
        _deposit(alice, 5_000 * USDC);
        // empty queue
        assertEq(vault.executeQueued(10), 0);
        assertEq(vault.executeQueued(type(uint256).max), 0);
        // only locked entries
        _paid(_nonWl(erin, 1_000 * USDC));
        _queued(_nonWl(erin, 1 * USDC)); // index 0, delayed
        _queued(_nonWl(erin, 2 * USDC)); // index 1, delayed
        assertEq(vault.executeQueued(10), 0);
        assertEq(vault.executeQueued(type(uint256).max), 0); // count > queue length
        assertEq(vault.windowTotal(), 1_000 * USDC);
        // count 0 with payable entries
        vm.warp(block.timestamp + 24 hours);
        assertEq(vault.executeQueued(0), 0);
        assertEq(vault.queueHead(), 0);
        assertEq(vault.userUsdc(), 4_000 * USDC);
        assertEq(vault.windowTotal(), 0);
        // all paid
        assertEq(vault.executeQueued(type(uint256).max), 2);
        assertEq(vault.queueHead(), 2);
        uint256 balance = usdc.balanceOf(erin);
        assertEq(vault.executeQueued(10), 0);
        assertEq(vault.queueHead(), 2);
        assertEq(vault.queueTail(), 2);
        assertEq(usdc.balanceOf(erin), balance);
        assertEq(vault.userUsdc(), 4_000 * USDC - 3 * USDC);
        assertEq(vault.windowTotal(), 3 * USDC);
    }

    function test_ExecuteQueued_revertsWhilePaused() public {
        _setupSeven();
        _deposit(alice, 1_500 * USDC);
        _queued(_nonWl(erin, 1_100 * USDC));
        vm.warp(block.timestamp + 24 hours);
        vault.h_setPaused(true);
        vm.expectRevert(IUsdcVault.VaultPaused.selector);
        vault.executeQueued(10);
        vault.h_setPaused(false);
        assertEq(vault.executeQueued(10), 1);
    }

    function test_ExecuteQueued_respectsCount() public {
        _setupSeven();
        _deposit(alice, 3_000 * USDC);
        uint256 t = _start();
        _paid(_wl(erin, 2_000 * USDC));
        _queued(_wl(bob, 100 * USDC));
        _queued(_wl(bob, 100 * USDC));
        _queued(_wl(bob, 100 * USDC));
        vm.warp(t + 24 hours);
        assertEq(vault.executeQueued(2), 2);
        assertEq(vault.queueHead(), 2);
        assertEq(usdc.balanceOf(bob), 200 * USDC);
        assertFalse(vault.queued(2).paid);
        assertEq(vault.executeQueued(5), 1);
        assertEq(vault.queueHead(), 3);
    }

    // ----------------------------------------- never blocked by one entry (ruling 1)

    function test_ExecuteQueued_underfundedEntryKeepsPlaceReservesNothing() public {
        // an entry above userUsdc (I1 already broken) is skipped, keeps its place and reserves nothing
        _setupSeven();
        _deposit(alice, 1_000 * USDC);
        uint256 t = _start();
        _queued(_nonWl(erin, 1_500 * USDC)); // index 0, delayed, more than userUsdc
        vault.h_setCaps(10_000 * USDC, 50 * USDC);
        _queued(_wl(bob, 600 * USDC)); // index 1
        _queued(_wl(bob, 400 * USDC)); // index 2
        vault.h_setCaps(10_000 * USDC, 2_000 * USDC);
        vm.warp(t + 24 hours);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(1, 1);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(2, 2);
        assertEq(vault.executeQueued(10), 2);
        assertEq(usdc.balanceOf(bob), 1_000 * USDC);
        assertEq(vault.userUsdc(), 0);
        assertFalse(vault.queued(0).paid);
        assertEq(vault.queueHead(), 0);
        // funded later, the head is paid and the queue clears
        _deposit(alice, 2_000 * USDC);
        vm.warp(t + 48 hours);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(0, 0);
        assertEq(vault.executeQueued(10), 1);
        assertEq(usdc.balanceOf(erin), 1_500 * USDC);
        assertEq(vault.queueHead(), 3);
    }

    function test_ExecuteQueued_underfundedEntryAboveDailyCapBlocksNothing() public {
        _setupSeven();
        _deposit(alice, 1_100 * USDC);
        uint256 t = _start();
        _queued(_nonWl(erin, 1_200 * USDC)); // index 0, delayed, more than userUsdc
        vault.h_setCaps(10_000 * USDC, 50 * USDC);
        _queued(_wl(bob, 100 * USDC)); // index 1
        vault.h_setCaps(10_000 * USDC, 1_000 * USDC); // index 0 is now also above dailyCap
        vm.warp(t + 24 hours);
        assertEq(vault.executeQueued(10), 1);
        assertEq(usdc.balanceOf(bob), 100 * USDC);
        assertFalse(vault.queued(0).paid);
        assertEq(vault.queueHead(), 0);
        // direct claims are not blocked by it either: 100 + 900 <= 1,000 with nothing reserved
        _paid(_wl(bob, 900 * USDC));
        assertEq(usdc.balanceOf(bob), 1_000 * USDC);
    }

    function test_ExecuteQueued_onlyFirstUnpaidEntryReserves() public {
        // window 600, [1,500, 50, 100]: 1,500 reserves; 50 does not fit and does not replace the reserve,
        // so 100 + 1,500 + 600 > 2,000 is not paid either
        _setupSeven();
        _deposit(alice, 3_000 * USDC);
        _paid(_wl(erin, 600 * USDC));
        _queued(_wl(bob, 1_500 * USDC)); // index 0
        _queued(_wl(bob, 50 * USDC)); // index 1
        _queued(_wl(bob, 100 * USDC)); // index 2
        assertEq(vault.executeQueued(10), 0);
        assertEq(vault.userUsdc(), 2_400 * USDC);
    }

    // --------------------------------------------- a refused transfer blocks nothing (see also QueueAside.t.sol)

    function _refuse(address to, uint256 amount) internal {
        vm.mockCallRevert(address(usdc), abi.encodeCall(IERC20.transfer, (to, amount)), "blacklisted");
    }

    function test_ExecuteQueued_failedTransferSetAsideAndRetriedByIndex() public {
        _setupSeven();
        _deposit(alice, 5_000 * USDC);
        uint256 t = _start();
        _paid(_wl(erin, 2_000 * USDC));
        _queued(_wl(carol, 1_900 * USDC)); // index 0, withdrawal 1
        _queued(_wl(bob, 100 * USDC)); // index 1, withdrawal 2
        _queued(_wl(bob, 100 * USDC)); // index 2, withdrawal 3
        vm.warp(t + 24 hours);
        _refuse(carol, 1_900 * USDC);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimFailed(0, 1);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(1, 2);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(2, 3);
        // the failed entry reserves nothing: as a reserve, 100 + 1,900 + 100 would not fit
        assertEq(vault.executeQueued(10), 2);
        IUsdcVault.QueuedClaim memory q = vault.queued(0);
        assertFalse(q.paid);
        assertEq(q.amount, 1_900 * USDC);
        assertEq(usdc.balanceOf(carol), 0);
        assertEq(usdc.balanceOf(bob), 200 * USDC);
        assertEq(vault.userUsdc(), 2_800 * USDC); // only the two paid entries left
        assertEq(vault.windowTotal(), 200 * USDC); // the failed attempt left no trace in the window
        assertEq(q.unlockTime, type(uint64).max); // set aside
        assertEq(vault.queueHead(), 3);
        // the token accepts it again: tried by its index, and paid once it fits
        vm.clearMockedCalls();
        assertEq(vault.executeQueuedFrom(0, 1), 0); // 200 + 1,900 > 2,000
        assertEq(vault.userUsdc(), 2_800 * USDC);
        vm.warp(t + 48 hours);
        assertEq(vault.executeQueued(10), 0); // a walk from the head does not try it
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(0, 1);
        assertEq(vault.executeQueuedFrom(0, 1), 1);
        assertEq(usdc.balanceOf(carol), 1_900 * USDC);
        assertEq(vault.userUsdc(), 900 * USDC);
        assertEq(vault.windowTotal(), 1_900 * USDC);
        assertEq(vault.queueHead(), 3);
    }

    function test_ExecuteQueued_transferReturningFalseCountsAsFailed() public {
        _setupSeven();
        _deposit(alice, 1_500 * USDC);
        uint256 t = _start();
        _queued(_nonWl(carol, 1_100 * USDC)); // index 0, delayed
        vm.warp(t + 24 hours);
        vm.mockCall(address(usdc), abi.encodeCall(IERC20.transfer, (carol, 1_100 * USDC)), abi.encode(false));
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimFailed(0, 0);
        assertEq(vault.executeQueued(10), 0);
        assertFalse(vault.queued(0).paid);
        assertEq(vault.queued(0).unlockTime, type(uint64).max);
        assertEq(vault.userUsdc(), 1_500 * USDC);
        assertEq(vault.windowTotal(), 0);
    }

    function test_Claim_directClaimStillRevertsOnFailedTransfer() public {
        _setupSeven();
        _deposit(alice, 1_000 * USDC);
        _refuse(carol, 100 * USDC);
        Claim memory c = _claim(0, carol, 100 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6));
        vm.expectRevert(bytes("blacklisted"));
        vault.claim(c, sigs);
        assertFalse(vault.claimed(0));
    }

    function test_ExecuteQueued_aboveDailyCapEntryReservesUntilWindowEmpty() public {
        // a head above dailyCap is not paid while the window holds anything, and later entries wait behind it
        _setupSeven();
        _deposit(alice, 5_000 * USDC);
        uint256 t = _start();
        _paid(_wl(erin, 1_900 * USDC));
        vm.warp(t + 1 hours);
        _paid(_wl(erin, 100 * USDC));
        _queued(_wl(bob, 1_500 * USDC)); // index 0
        _queued(_wl(bob, 10 * USDC)); // index 1
        vault.h_setCaps(10_000 * USDC, 1_000 * USDC);
        vm.warp(t + 24 hours); // window 100
        assertEq(vault.executeQueued(10), 0);
        vm.warp(t + 25 hours); // window empty: index 0 paid, then index 1 no longer fits
        assertEq(vault.executeQueued(10), 1);
        assertEq(vault.queueHead(), 1);
        assertEq(usdc.balanceOf(bob), 1_500 * USDC);
    }

    // ---------------------------------------------- head advance and RESERVE_SCAN (ruling 2)

    function test_ExecuteQueued_headAdvancesOverPaidEntriesBehindLockedHead() public {
        _setupSeven();
        _deposit(alice, 5_000 * USDC);
        uint256 t = _start(); // start of an hour
        _paid(_wl(erin, 1_000 * USDC));
        vm.warp(t + 1 hours);
        _paid(_wl(erin, 950 * USDC)); // window 1,950
        _queued(_nonWl(erin, 1_500 * USDC)); // index 0, delayed until t + 25h
        _queued(_wl(bob, 100 * USDC)); // index 1
        _queued(_wl(bob, 100 * USDC)); // index 2
        _queued(_wl(bob, 100 * USDC)); // index 3
        vm.warp(t + 24 hours); // window 950
        assertEq(vault.executeQueued(10), 3);
        assertEq(vault.queueHead(), 0); // the locked head keeps its place
        vm.warp(t + 25 hours); // window 300: index 0 unlocked and fits
        assertEq(vault.executeQueued(1), 1);
        assertEq(vault.queueHead(), 1); // only the examined entry is passed
        assertEq(vault.executeQueued(10), 0);
        assertEq(vault.queueHead(), 4); // the paid entries behind it are passed too
    }

    function test_ReservedHead_skipsPaidEntriesBehindLockedHead() public {
        // paid branch of _reservedHead: [locked 1,500, paid 100, unlocked 1,200]: the unlocked one reserves
        _setupSeven();
        _deposit(alice, 6_000 * USDC);
        _queued(_nonWl(erin, 1_500 * USDC)); // index 0, delayed 24 h
        vault.h_setCaps(10_000 * USDC, 50 * USDC);
        _queued(_wl(bob, 100 * USDC)); // index 1
        vault.h_setCaps(10_000 * USDC, 2_000 * USDC);
        assertEq(vault.executeQueued(10), 1); // window 100
        assertTrue(vault.queued(1).paid);
        assertEq(vault.queueHead(), 0);
        vault.h_setCaps(10_000 * USDC, 50 * USDC);
        _queued(_wl(bob, 1_200 * USDC)); // index 2, unlocked
        vault.h_setCaps(10_000 * USDC, 2_000 * USDC);
        _queued(_wl(erin, 701 * USDC)); // 100 + 701 + 1,200 > 2,000
        _paid(_wl(erin, 700 * USDC)); // 100 + 700 + 1,200 == 2,000
    }

    function _fillLocked(uint256 n) internal {
        _paid(_nonWl(erin, 1_000 * USDC)); // undelayed window full: later non-whitelisted claims are delayed
        for (uint256 i = 0; i < n; i++) {
            _queued(_nonWl(erin, 1 * USDC));
        }
    }

    function test_ReservedHead_withinScanReserves() public {
        _setupSeven();
        _deposit(alice, 5_000 * USDC);
        _fillLocked(15); // indexes 0..14 locked, window 1,000
        _queued(_wl(bob, 1_500 * USDC)); // index 15, unlocked, the 16th entry from the head
        _queued(_wl(bob, 900 * USDC)); // 1,000 + 900 + 1,500 > 2,000
    }

    function test_ReservedHead_scanStopsAfter16Entries() public {
        // documents the bound: an unlocked entry 17th from the head reserves nothing for direct claims
        _setupSeven();
        _deposit(alice, 5_000 * USDC);
        _fillLocked(16); // indexes 0..15 locked, window 1,000
        _queued(_wl(bob, 1_500 * USDC)); // index 16, unlocked, outside RESERVE_SCAN
        assertEq(vault.RESERVE_SCAN(), 16);
        _paid(_wl(bob, 900 * USDC)); // 1,000 + 900 <= 2,000 and nothing reserved
        // executeQueued still reaches it
        vm.warp(block.timestamp + 24 hours);
        assertEq(vault.executeQueued(type(uint256).max), 17);
        assertEq(vault.queueHead(), 17);
    }
}
