// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {BlacklistUsdc, CostlyUsdc} from "./mocks/BlacklistUsdc.sol";
import {Block, Claim, Migration, VaultHashes} from "../src/lib/VaultTypes.sol";
import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {GasCheckingSuccessor, MockSuccessorVault} from "./mocks/MockSuccessorVault.sol";
import {PartialSuccessor} from "./mocks/PartialSuccessor.sol";

/// @notice A queued claim whose payout fails is set aside, and `executeQueuedFrom` reaches any entry (spec 6.3;
///         stress findings S1-2 and S1-3). Setup: `_setupSeven` (cap 10,000, dailyCap 2,000, whitelist R1..R3), a token
///         that refuses `refused` as Circle's blacklist does, 9,000 USDC of user funds.
contract QueueAsideTest is VaultTestBase {
    address internal alice = makeAddr("alice");
    address internal bob = makeAddr("bob");
    address internal mallory = makeAddr("mallory");
    address internal refused = makeAddr("on Circle's blacklist");

    uint64 internal nextId;
    uint256 internal constant T0 = 1_000 hours;
    uint64 internal constant SET_ASIDE = type(uint64).max;

    function _start() internal {
        _setupSeven();
        nextId = 0;
        vm.warp(T0);
        vm.etch(address(usdc), address(new CostlyUsdc()).code); // the same storage, two variables more
        _deposit(alice, 9_000 * USDC);
        _refuse(true);
    }

    function _refuse(bool v) internal {
        BlacklistUsdc(address(usdc)).setBlacklisted(refused, v);
    }

    /// @dev Storage read as in a new transaction (the cheatcode is missing in the interface of forge-std 1.9.4).
    function _cool() internal {
        (bool ok,) = address(vm).call(abi.encodeWithSignature("cool(address)", address(vault)));
        (bool ok2,) = address(vm).call(abi.encodeWithSignature("cool(address)", address(usdc)));
        require(ok && ok2, "cool");
    }

    function _claimAs(address to, uint256 amount, uint256[] memory by) internal returns (IUsdcVault.ClaimOutcome) {
        Claim memory c = Claim(nextId++, 0, to, amount, bytes32(0), address(0));
        return vault.claim(c, _sigs(VaultHashes.hash(c), by));
    }

    /// @dev Signed by a whitelist majority (not delayed by H3).
    function _wl(address to, uint256 amount) internal returns (IUsdcVault.ClaimOutcome) {
        return _claimAs(to, amount, _r(1, 2, 4, 6));
    }

    /// @dev Signed without a whitelist majority.
    function _nonWl(address to, uint256 amount) internal returns (IUsdcVault.ClaimOutcome) {
        return _claimAs(to, amount, _r(4, 5, 6, 7));
    }

    function _paid(IUsdcVault.ClaimOutcome o) internal pure {
        assertEq(uint8(o), uint8(IUsdcVault.ClaimOutcome.Paid), "expected Paid");
    }

    function _queued(IUsdcVault.ClaimOutcome o) internal pure {
        assertEq(uint8(o), uint8(IUsdcVault.ClaimOutcome.Queued), "expected Queued");
    }

    /// @dev Queues a claim whatever the window holds, by a daily cap of 1 unit for the time of the call.
    function _queueOverCap(address to, uint256 amount) internal {
        vault.h_setCaps(10_000 * USDC, 1);
        _queued(_wl(to, amount));
        vault.h_setCaps(10_000 * USDC, 2_000 * USDC);
    }

    /// @dev Entry 0 (withdrawal 1) of `amount` to the refused address, tried once at T0 + 24 h and set aside; the
    ///      window is empty then.
    function _oneAside(uint256 amount) internal {
        _start();
        _paid(_wl(mallory, 2_000 * USDC));
        _queued(_wl(refused, amount));
        vm.warp(T0 + 24 hours);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimFailed(0, 1);
        assertEq(vault.executeQueued(10), 0);
        assertEq(vault.queued(0).unlockTime, SET_ASIDE);
        assertFalse(vault.queued(0).paid);
        assertEq(vault.queueHead(), 1);
        assertEq(vault.windowTotal(), 0);
        assertEq(vault.userUsdc(), 7_000 * USDC);
    }

    // ------------------------------------------------ S1-2: a refused entry reserves nothing

    /// @dev One withdrawal of `dailyCap` to an address the token refuses, queued and tried once.
    function _refusedHead() internal {
        _start();
        _queued(_nonWl(refused, 2_000 * USDC));
        vm.warp(T0 + 400 days);
        assertEq(vault.executeQueued(10), 0);
        assertEq(vault.windowTotal(), 0);
    }

    function test_S1_2_refusedHeadDoesNotReserveTheDailyCap() public {
        _refusedHead();
        _paid(_wl(alice, 5 * USDC));
    }

    function test_S1_2_refusedHeadDoesNotStopSmallClaimsWhilePaused() public {
        _refusedHead();
        vault.h_setPaused(true);
        _paid(_wl(alice, 5 * USDC));
    }

    /// @dev The same at the launch set, where every signature is whitelisted and no claim is delayed: the day's cap is
    ///      used up first and the refused withdrawal is queued behind it.
    function test_S1_2_refusedHeadWithTheWhitelistToo() public {
        _start();
        _paid(_wl(mallory, 2_000 * USDC));
        _queued(_wl(refused, 2_000 * USDC));
        vm.warp(T0 + 400 days);
        assertEq(vault.executeQueued(10), 0);
        _paid(_wl(alice, 5 * USDC));
    }

    /// @dev Control: with the recipient accepted the same claim is paid from the queue.
    function test_S1_2_controlTheSameQueueIsPaidWhenNobodyIsRefused() public {
        _start();
        _queued(_nonWl(refused, 2_000 * USDC));
        _refuse(false);
        vm.warp(T0 + 400 days);
        assertEq(vault.executeQueued(10), 1);
        vm.warp(T0 + 402 days);
        _paid(_wl(alice, 5 * USDC));
    }

    // ------------------------------------------------ set aside: skipped, passed, kept, paid once

    function test_Aside_failedPayoutIsSetAsideAndPassedByTheHead() public {
        _start();
        _paid(_wl(mallory, 2_000 * USDC));
        _queued(_wl(refused, 1_900 * USDC)); // index 0, withdrawal 1
        _queued(_wl(bob, 100 * USDC)); // index 1, withdrawal 2
        _queued(_wl(bob, 100 * USDC)); // index 2, withdrawal 3
        vm.warp(T0 + 24 hours);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimFailed(0, 1);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(1, 2);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(2, 3);
        assertEq(vault.executeQueued(10), 2);
        IUsdcVault.QueuedClaim memory q = vault.queued(0);
        assertFalse(q.paid);
        assertEq(q.unlockTime, SET_ASIDE);
        assertEq(q.amount, 1_900 * USDC);
        assertEq(q.to, refused);
        assertTrue(vault.claimed(1));
        assertEq(vault.queueHead(), 3);
        assertEq(vault.userUsdc(), 6_800 * USDC);
        assertEq(vault.windowTotal(), 200 * USDC); // the failed attempt left no trace in the window
        // a walk leaves it alone, even when the token would accept it now
        _refuse(false);
        vm.recordLogs();
        assertEq(vault.executeQueued(10), 0);
        assertEq(vault.executeQueuedFrom(1, 10), 0);
        assertEq(vm.getRecordedLogs().length, 0);
        assertEq(usdc.balanceOf(refused), 0);
        // and it reserves nothing: 200 + 1,800 fills the day
        _paid(_wl(bob, 1_800 * USDC));
    }

    function test_Aside_paidOnceByIndexWhenTheTokenAcceptsIt() public {
        _oneAside(500 * USDC);
        // still refused: tried again, it stays as it is
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimFailed(0, 1);
        assertEq(vault.executeQueuedFrom(0, 1), 0);
        assertEq(vault.queued(0).unlockTime, SET_ASIDE);
        assertEq(vault.userUsdc(), 7_000 * USDC);
        assertEq(vault.windowTotal(), 0);

        _refuse(false);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(0, 1);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.Claimed(1, 0, refused, 500 * USDC);
        assertEq(vault.executeQueuedFrom(0, 1), 1);
        assertEq(usdc.balanceOf(refused), 500 * USDC);
        assertTrue(vault.queued(0).paid);
        assertEq(vault.userUsdc(), 6_500 * USDC);
        assertEq(vault.windowTotal(), 500 * USDC);
        // never twice
        assertEq(vault.executeQueuedFrom(0, 1), 0);
        assertEq(vault.executeQueued(10), 0);
        assertEq(usdc.balanceOf(refused), 500 * USDC);
        Claim memory c = Claim(1, 0, refused, 500 * USDC, bytes32(0), address(0));
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6));
        vm.expectRevert(IUsdcVault.AlreadyClaimed.selector);
        vault.claim(c, sigs);
    }

    function test_Aside_retryKeepsTheDailyCapAndTheReservedHead() public {
        _oneAside(500 * USDC);
        _refuse(false);
        _paid(_wl(mallory, 1_600 * USDC));
        assertEq(vault.executeQueuedFrom(0, 1), 0); // 1,600 + 500 > 2,000
        _queued(_wl(bob, 500 * USDC)); // index 1, the oldest unlocked entry from the head
        vm.warp(T0 + 48 hours); // window empty
        vault.h_setCaps(10_000 * USDC, 900 * USDC);
        assertEq(vault.executeQueuedFrom(0, 1), 0); // 500 + the 500 reserved for index 1 > 900
        assertEq(usdc.balanceOf(refused), 0);
        // a walk that reaches index 1 pays it; the entry set aside then no longer fits
        assertEq(vault.executeQueuedFrom(0, 10), 1);
        assertEq(usdc.balanceOf(bob), 500 * USDC);
        assertEq(vault.executeQueuedFrom(0, 1), 0);
        vault.h_setCaps(10_000 * USDC, 2_000 * USDC);
        assertEq(vault.executeQueuedFrom(0, 1), 1);
        assertEq(usdc.balanceOf(refused), 500 * USDC);
    }

    function test_Aside_refusedWhilePaused() public {
        _oneAside(500 * USDC);
        _refuse(false);
        vault.h_setPaused(true);
        vm.expectRevert(IUsdcVault.VaultPaused.selector);
        vault.executeQueuedFrom(0, 1);
    }

    /// @dev An entry set aside that does not fit when it is tried again reserves nothing, in that call as well.
    function test_Aside_retryThatDoesNotFitReservesNothing() public {
        _start();
        _paid(_nonWl(mallory, 1_000 * USDC));
        _paid(_wl(mallory, 1_000 * USDC));
        _queued(_wl(refused, 1_900 * USDC)); // index 0
        vm.warp(T0 + 24 hours);
        assertEq(vault.executeQueued(1), 0);
        assertEq(vault.queueHead(), 1);
        _refuse(false);
        _paid(_nonWl(mallory, 1_000 * USDC)); // window 1,000
        for (uint256 i = 0; i < 16; i++) {
            _queued(_nonWl(bob, 1 * USDC)); // indexes 1..16, locked: nothing is reserved from the head
        }
        _queueOverCap(bob, 200 * USDC); // index 17
        assertEq(vault.executeQueuedFrom(0, 100), 1); // 1,000 + 1,900 does not fit; 1,000 + 200 does
        assertEq(usdc.balanceOf(bob), 200 * USDC);
        assertEq(usdc.balanceOf(refused), 0);
    }

    /// @dev Sixteen refused entries do not hide the claim behind them from the reserve of `claim` (RESERVE_SCAN).
    function test_Aside_headPassesEntriesSetAsideSoTheReserveSeesBehindThem() public {
        _start();
        _paid(_wl(mallory, 2_000 * USDC));
        for (uint256 i = 0; i < 16; i++) {
            _queued(_wl(refused, 5 * USDC));
        }
        _queued(_wl(bob, 1_500 * USDC)); // index 16
        vm.warp(T0 + 24 hours);
        assertEq(vault.executeQueued(16), 0);
        assertEq(vault.queueHead(), 16);
        _queued(_wl(alice, 501 * USDC)); // 501 + the 1,500 reserved > 2,000
        _paid(_wl(alice, 500 * USDC));
    }

    /// @dev After the token accepts them again (Circle lifts a pause of all transfers), one call that starts behind the
    ///      head pays the entries set aside there, leaving the room of the reserved claim.
    function test_Aside_entriesBehindTheHeadArePaidByOneCallThatStartsThere() public {
        _start();
        _paid(_wl(mallory, 2_000 * USDC));
        for (uint256 i = 0; i < 16; i++) {
            _queued(_wl(refused, 5 * USDC));
        }
        _queued(_wl(bob, 1_950 * USDC)); // index 16
        vm.warp(T0 + 24 hours);
        assertEq(vault.executeQueued(16), 0);
        assertEq(vault.queueHead(), 16);
        _refuse(false);
        assertEq(vault.executeQueuedFrom(3, 13), 10); // 10 x 5 + the 1,950 reserved fill the day
        assertEq(usdc.balanceOf(refused), 50 * USDC);
        assertEq(vault.executeQueued(10), 1);
        assertEq(usdc.balanceOf(bob), 1_950 * USDC);
        vm.warp(T0 + 48 hours);
        assertEq(vault.executeQueuedFrom(0, 100), 6);
        assertEq(usdc.balanceOf(refused), 80 * USDC);
    }

    // ------------------------------------------------ executeQueuedFrom: any entry within bounded gas

    function test_From_paysAnEntryBehindLockedOnes() public {
        _start();
        _paid(_nonWl(mallory, 1_000 * USDC));
        for (uint256 i = 0; i < 20; i++) {
            _queued(_nonWl(bob, 1 * USDC)); // indexes 0..19, locked for 24 h
        }
        _queueOverCap(alice, 300 * USDC); // index 20, unlocked
        uint256 before = usdc.balanceOf(alice);
        assertEq(vault.executeQueuedFrom(20, 1), 1);
        assertEq(usdc.balanceOf(alice) - before, 300 * USDC);
        assertEq(vault.queueHead(), 0); // the locked entries keep their place
        assertEq(vault.executeQueuedFrom(20, 1), 0);
        assertEq(vault.executeQueuedFrom(0, 20), 0);
        assertEq(usdc.balanceOf(bob), 0);
        vm.warp(T0 + 24 hours);
        assertEq(vault.executeQueued(100), 20);
        assertEq(vault.queueHead(), 21);
    }

    /// @dev F10 for a call that starts behind the head: the oldest unlocked entry keeps its room.
    function test_From_leavesRoomForTheOldestUnlockedEntry() public {
        _start();
        _paid(_wl(mallory, 2_000 * USDC));
        _queued(_wl(bob, 1_500 * USDC)); // index 0
        _queued(_wl(alice, 600 * USDC)); // index 1
        _queued(_wl(mallory, 400 * USDC)); // index 2
        vm.warp(T0 + 24 hours);
        assertEq(vault.executeQueuedFrom(1, 1), 0); // 600 + 1,500 > 2,000
        assertEq(vault.executeQueuedFrom(2, 1), 1); // 400 + 1,500 fills the day
        assertEq(usdc.balanceOf(mallory), 2_400 * USDC);
        assertEq(vault.queueHead(), 0);
        assertEq(vault.executeQueued(10), 1); // index 0; then 600 does not fit
        assertEq(usdc.balanceOf(bob), 1_500 * USDC);
        assertEq(vault.queueHead(), 1);
    }

    /// @dev The reserve taken before the walk ends where the walk reaches that entry: it is not counted against itself.
    function test_From_reserveEndsWhereTheWalkReachesIt() public {
        _oneAside(100 * USDC);
        _queueOverCap(bob, 1_200 * USDC); // index 1, at the head
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimFailed(0, 1);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.QueuedClaimPaid(1, 2);
        assertEq(vault.executeQueuedFrom(0, 10), 1);
        assertEq(usdc.balanceOf(bob), 1_200 * USDC);
        assertEq(vault.queueHead(), 2);
    }

    function test_From_headMovesOnlyWhenTheWalkStartsAtOrBeforeIt() public {
        _start();
        _paid(_wl(mallory, 2_000 * USDC));
        _queued(_wl(bob, 100 * USDC));
        _queued(_wl(bob, 100 * USDC));
        _queued(_wl(bob, 100 * USDC));
        vm.warp(T0 + 24 hours);
        assertEq(vault.executeQueuedFrom(1, 1), 1);
        assertEq(vault.executeQueuedFrom(2, 1), 1);
        assertEq(vault.queueHead(), 0);
        assertEq(vault.executeQueued(1), 1);
        assertEq(vault.queueHead(), 1); // only the examined entry is passed
        assertEq(vault.executeQueuedFrom(2, 5), 0);
        assertEq(vault.queueHead(), 1);
        assertEq(vault.executeQueuedFrom(0, 2), 0);
        assertEq(vault.queueHead(), 2);
        assertEq(vault.executeQueued(type(uint256).max), 0);
        assertEq(vault.queueHead(), 3);
        // beyond the tail, or nothing to examine: no effect
        assertEq(vault.executeQueuedFrom(99, 5), 0);
        assertEq(vault.executeQueuedFrom(type(uint256).max, type(uint256).max), 0);
        assertEq(vault.executeQueuedFrom(3, 0), 0);
        assertEq(vault.queueHead(), 3);
        assertEq(usdc.balanceOf(bob), 300 * USDC);
    }

    /// @dev `n` withdrawals of 5 USDC to the refused address, delayed, then the user's delayed claim at index `n`;
    ///      30 days later. Returns the gas of paying the user's claim by its index, in a transaction of its own.
    function _gasBehindRefused(uint256 n) internal returns (uint256 gasUsed) {
        _start();
        vault.h_setCaps(1_000_000 * USDC, 200_000 * USDC);
        _paid(_nonWl(mallory, 1_000 * USDC));
        for (uint256 i = 0; i < n; i++) {
            _queued(_nonWl(refused, 5 * USDC));
        }
        _queued(_nonWl(alice, 1_001 * USDC));
        vm.warp(T0 + 30 days);
        _cool();
        uint256 g = gasleft();
        assertEq(vault.executeQueuedFrom{gas: 1_000_000}(n, 1), 1);
        gasUsed = g - gasleft();
        assertEq(usdc.balanceOf(alice), 1_001 * USDC);
        assertEq(vault.queueHead(), 0);
    }

    /// @dev S1-3: what a stranger queued before a claim does not change the gas of paying it, and the entries set
    ///      aside or paid out of order are not walked by a call that starts behind the head.
    function test_S1_3_gasOfPayingAClaimDoesNotDependOnTheEntriesBeforeIt() public {
        uint256 few = _gasBehindRefused(3);
        uint256 many = _gasBehindRefused(300);
        assertLt(many, few + 5_000, "gas grows with the entries before the claim");
        assertLt(many, 400_000);

        // every refused entry set aside from behind the head, which stays at 0, then entry 0: the head passes one
        for (uint256 i = 299; i > 0; i--) {
            assertEq(vault.executeQueuedFrom(i, 1), 0);
        }
        assertEq(vault.queueHead(), 0);
        assertEq(vault.executeQueuedFrom(0, 1), 0);
        assertEq(vault.queueHead(), 1);
        _queued(_nonWl(bob, 1_001 * USDC)); // index 301
        vm.warp(T0 + 32 days);
        _cool();
        uint256 g = gasleft();
        assertEq(vault.executeQueuedFrom{gas: 1_000_000}(301, 1), 1);
        // RESERVE_SCAN entries are read from the head, and no more
        assertLt(g - gasleft(), few + 60_000, "the call walked the entries at the head");
        assertEq(usdc.balanceOf(bob), 1_001 * USDC);
        // a walk from the head tries only the entry it starts at, even when the token would accept the others
        _refuse(false);
        assertEq(vault.executeQueued(200), 1);
        assertEq(vault.queueHead(), 201);
        assertEq(vault.executeQueued(200), 1);
        assertEq(vault.queueHead(), 302);
        assertEq(usdc.balanceOf(refused), 10 * USDC);
        // behind the head, one call pays the rest
        assertEq(vault.executeQueuedFrom(0, 302), 298);
        assertEq(usdc.balanceOf(refused), 1_500 * USDC);
    }

    /// @dev From the head: a walk in parts sets the refused entries aside and reaches the claim behind them.
    function test_S1_3_walkFromTheHeadGetsThroughRefusedEntries() public {
        _start();
        vault.h_setCaps(1_000_000 * USDC, 200_000 * USDC);
        _paid(_nonWl(mallory, 1_000 * USDC));
        for (uint256 i = 0; i < 120; i++) {
            _queued(_nonWl(refused, 5 * USDC));
        }
        _queued(_nonWl(alice, 1_001 * USDC));
        vm.warp(T0 + 30 days);
        assertEq(vault.executeQueued(50), 0);
        assertEq(vault.queueHead(), 50);
        assertEq(vault.executeQueued(50), 0);
        assertEq(vault.executeQueued(50), 1);
        assertEq(vault.queueHead(), 121);
        assertEq(usdc.balanceOf(alice), 1_001 * USDC);
        assertEq(vault.userUsdc(), 9_000 * USDC - 2_001 * USDC);
        for (uint256 i = 0; i < 120; i++) {
            assertEq(vault.queued(i).unlockTime, SET_ASIDE);
        }
    }

    // ------------------------------------------------ a payout short of gas is not a refusal

    /// @dev With a token whose transfer costs about 400,000 gas, no gas limit of the caller makes the vault take an
    ///      out-of-gas transfer for a refusal and set a good entry aside. The call starts behind the head, where the
    ///      vault has the least left to do after a failed payout.
    function test_LowGas_payoutShortOfGasIsNotSetAside() public {
        _start();
        CostlyUsdc(address(usdc)).setTransferWork(400_000);
        _paid(_nonWl(mallory, 1_000 * USDC));
        _queued(_nonWl(mallory, 1 * USDC)); // index 0, locked: the head stays
        _queueOverCap(bob, 100 * USDC); // index 1
        uint256 paidAt;
        for (uint256 g = 100_000; g <= 1_500_000; g += 5_000) {
            try vault.executeQueuedFrom{gas: g}(1, 1) returns (uint256 p) {
                assertEq(p, 1, "a payout short of gas was taken for a refusal");
                paidAt = g;
                break;
            } catch {}
            assertEq(vault.queued(1).unlockTime, T0);
        }
        assertGt(paidAt, vault.PAYOUT_GAS());
        assertEq(usdc.balanceOf(bob), 100 * USDC);
    }

    function test_LowGas_reverts() public {
        _start();
        _paid(_wl(mallory, 2_000 * USDC));
        _queued(_wl(bob, 100 * USDC));
        vm.warp(T0 + 24 hours);
        vm.expectRevert(IUsdcVault.LowGas.selector);
        vault.executeQueued{gas: 450_000}(1);
        // nothing to pay: no gas is asked for
        assertEq(vault.executeQueued{gas: 2_000_000}(1), 1);
        assertEq(vault.executeQueued{gas: 200_000}(1), 0);
    }

    // ------------------------------------------------ the token refuses everything: nothing is set aside (F1-1)

    /// @dev Four entries of 1,500 at a daily cap of 2,000, unlocked, the window empty.
    function _fourQueued() internal {
        _start();
        _refuse(false);
        _paid(_wl(mallory, 2_000 * USDC));
        for (uint256 i = 0; i < 4; i++) {
            _queued(_wl(i % 2 == 0 ? alice : bob, 1_500 * USDC));
        }
        vm.warp(T0 + 24 hours);
    }

    /// @dev While the token refuses every transfer the walk reverts; afterwards the queue is as it was: the plain call
    ///      pays the head, and the next entry still reserves.
    function _refusesAllThenPaysInOrder() internal {
        vm.prank(mallory);
        vm.expectRevert(IUsdcVault.TokenRefusesAll.selector);
        vault.executeQueued(10);
        vm.expectRevert(IUsdcVault.TokenRefusesAll.selector);
        vault.executeQueuedFrom(0, 1);
        for (uint256 i = 0; i < 4; i++) {
            assertEq(vault.queued(i).unlockTime, uint64(T0), "set aside");
        }
        assertEq(vault.queueHead(), 0);
    }

    function test_RefusesAll_tokenPausedSetsNothingAside() public {
        _fourQueued();
        BlacklistUsdc(address(usdc)).setPaused(true);
        _refusesAllThenPaysInOrder();
        BlacklistUsdc(address(usdc)).setPaused(false);
        assertEq(vault.executeQueued(10), 1);
        assertEq(vault.queueHead(), 1);
        // entry 1 is still in the line: a later claim that would take its room is queued behind it
        vm.warp(T0 + 36 hours);
        _queued(_wl(mallory, 600 * USDC));
        vm.warp(T0 + 48 hours);
        assertEq(vault.executeQueued(10), 1);
        assertTrue(vault.queued(1).paid);
    }

    function test_RefusesAll_vaultBlacklistedSetsNothingAside() public {
        _fourQueued();
        BlacklistUsdc(address(usdc)).setBlacklisted(address(vault), true);
        _refusesAllThenPaysInOrder();
        BlacklistUsdc(address(usdc)).setBlacklisted(address(vault), false);
        assertEq(vault.executeQueued(10), 1);
        assertEq(vault.queueHead(), 1);
    }

    /// @dev One blacklisted recipient is still set aside, and the walk goes on to the next entry.
    function test_RefusesAll_oneRecipientIsStillSetAside() public {
        _start();
        _paid(_wl(mallory, 2_000 * USDC));
        _queued(_wl(refused, 1_500 * USDC));
        _queued(_wl(bob, 1_500 * USDC));
        vm.warp(T0 + 24 hours);
        assertEq(vault.executeQueued(10), 1);
        assertEq(vault.queued(0).unlockTime, SET_ASIDE);
        assertTrue(vault.queued(1).paid);
        assertEq(vault.queueHead(), 2);
    }

    /// @dev At the edge of LowGas a refused payout has enough gas left for the probe: for every gas limit the call
    ///      either reverts (LowGas, or out of gas) and changes nothing, or sets the refused entry aside. Never
    ///      `TokenRefusesAll` for one blacklisted recipient.
    function test_RefusesAll_probeAtTheLowGasEdge() public {
        _start();
        _paid(_wl(mallory, 2_000 * USDC));
        _queued(_wl(refused, 100 * USDC));
        vm.warp(T0 + 24 hours);
        uint256 snap = vm.snapshotState();
        uint256 asideAt;
        for (uint256 g = 400_000; g <= 700_000; g += 2_000) {
            vm.revertToState(snap);
            _cool();
            try vault.executeQueued{gas: g}(1) returns (uint256 p) {
                assertEq(p, 0);
                assertEq(vault.queued(0).unlockTime, SET_ASIDE);
                if (asideAt == 0) asideAt = g;
            } catch (bytes memory err) {
                assertTrue(err.length == 0 || bytes4(err) == IUsdcVault.LowGas.selector, "TokenRefusesAll at the edge");
                assertEq(vault.queued(0).unlockTime, uint64(T0));
            }
        }
        assertGt(asideAt, vault.PAYOUT_GAS());
    }

    /// @dev A token whose transfer needs more gas than is left after a failed one: the probe fails too, so an
    ///      out-of-gas payout is never taken for a refusal, whatever the caller sends.
    function test_RefusesAll_outOfGasIsNotARefusal() public {
        _start();
        CostlyUsdc(address(usdc)).setTransferWork(460_000);
        _paid(_nonWl(mallory, 1_000 * USDC));
        _queueOverCap(bob, 100 * USDC);
        for (uint256 g = 500_000; g <= 640_000; g += 2_000) {
            try vault.executeQueued{gas: g}(1) returns (uint256 p) {
                assertEq(p, 1, "an out-of-gas payout was taken for a refusal");
                break;
            } catch {}
            assertEq(vault.queued(0).unlockTime, uint64(T0));
        }
    }

    // ------------------------------------------------ the same for a kind 1 (migration) entry

    /// @dev The vault blocked, `target` registered and effective, one kind 1 entry of 1,500 to it queued (index 0,
    ///      fallback bob), at T0 + 8 days.
    function _queuedMigration(address target) internal {
        Block memory b = Block(vault.nonces(IUsdcVault.MsgKind.Block) + 1);
        vault.permanentBlock(b, _sigs(VaultHashes.hash(b), _r(1, 2, 3, 4)));
        Migration memory m = Migration(vault.nonces(IUsdcVault.MsgKind.Migration) + 1, target);
        vault.setMigration(m, _sigs(VaultHashes.hash(m), _r(1, 2, 3, 4)));
        vm.warp(T0 + 8 days);
        Claim memory c = Claim(nextId++, 1, target, 1_500 * USDC, bytes32(uint256(7)), bob);
        vault.h_setCaps(10_000 * USDC, 1);
        _queued(vault.claim(c, _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6))));
        vault.h_setCaps(10_000 * USDC, 2_000 * USDC);
    }

    function _migrationKeepsItsPlace(MockSuccessorVault successor) internal {
        vm.expectRevert(IUsdcVault.TokenRefusesAll.selector);
        vault.executeQueued(10);
        assertEq(vault.queued(0).unlockTime, uint64(T0 + 8 days), "set aside");
        assertEq(vault.queueHead(), 0);
        assertEq(successor.received(), 0);
    }

    function test_RefusesAll_migrationWhileTheTokenIsPaused() public {
        _start();
        MockSuccessorVault successor = new MockSuccessorVault(IERC20(address(usdc)), address(vault));
        _queuedMigration(address(successor));
        BlacklistUsdc(address(usdc)).setPaused(true);
        _migrationKeepsItsPlace(successor);
        BlacklistUsdc(address(usdc)).setPaused(false);
        assertEq(vault.executeQueued(10), 1);
        assertEq(successor.received(), 1_500 * USDC);
        assertEq(usdc.balanceOf(bob), 0);
    }

    function test_RefusesAll_migrationWhileTheVaultIsBlacklisted() public {
        _start();
        MockSuccessorVault successor = new MockSuccessorVault(IERC20(address(usdc)), address(vault));
        _queuedMigration(address(successor));
        BlacklistUsdc(address(usdc)).setBlacklisted(address(vault), true);
        _migrationKeepsItsPlace(successor);
        BlacklistUsdc(address(usdc)).setBlacklisted(address(vault), false);
        assertEq(vault.executeQueued(10), 1);
        assertEq(successor.received(), 1_500 * USDC);
    }

    /// @dev A successor that alone fails (a partial pull) is not the token refusing everything: set aside as before.
    function test_RefusesAll_migrationToABrokenSuccessorIsStillSetAside() public {
        _start();
        _queuedMigration(address(new PartialSuccessor(IERC20(address(usdc)))));
        assertEq(vault.executeQueued(10), 0);
        assertEq(vault.queued(0).unlockTime, SET_ASIDE);
        assertEq(vault.queueHead(), 1);
    }

    /// @dev A direct kind 1 claim while the token is paused is queued, not set aside: it keeps a place and reserves.
    function test_RefusesAll_directMigrationWhilePausedIsQueued() public {
        _start();
        MockSuccessorVault successor = new MockSuccessorVault(IERC20(address(usdc)), address(vault));
        Block memory b = Block(vault.nonces(IUsdcVault.MsgKind.Block) + 1);
        vault.permanentBlock(b, _sigs(VaultHashes.hash(b), _r(1, 2, 3, 4)));
        Migration memory m = Migration(vault.nonces(IUsdcVault.MsgKind.Migration) + 1, address(successor));
        vault.setMigration(m, _sigs(VaultHashes.hash(m), _r(1, 2, 3, 4)));
        vm.warp(T0 + 8 days);
        BlacklistUsdc(address(usdc)).setPaused(true);
        Claim memory c = Claim(nextId++, 1, address(successor), 1_500 * USDC, bytes32(uint256(7)), bob);
        _queued(vault.claim(c, _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6))));
        assertEq(vault.queued(0).unlockTime, uint64(T0 + 8 days));
        BlacklistUsdc(address(usdc)).setPaused(false);
        assertEq(vault.executeQueued(10), 1);
        assertEq(successor.received(), 1_500 * USDC);
    }

    // ------------------------------------------------ the gas of a migration payout is not the caller's (F1-4)

    /// @dev A successor that refuses below 900,000 gas. Whatever gas the caller of `executeQueued` sends, the entry
    ///      is paid to the successor or the call reverts: never the fallback, never set aside.
    function test_MigrationGas_queuedPayoutDoesNotDependOnTheCaller() public {
        _start();
        GasCheckingSuccessor successor = new GasCheckingSuccessor(IERC20(address(usdc)), address(vault), 900_000);
        _queuedMigration(address(successor));
        uint256 snap = vm.snapshotState();
        uint256 paidAt;
        for (uint256 g = 300_000; g <= 2_400_000; g += 25_000) {
            vm.revertToState(snap);
            _cool();
            try vault.executeQueued{gas: g}(1) returns (uint256 p) {
                assertEq(p, 1, "a migration payout short of gas was set aside");
                assertEq(successor.received(), 1_500 * USDC, "paid to the fallback");
                if (paidAt == 0) paidAt = g;
            } catch (bytes memory err) {
                assertTrue(err.length == 0 || bytes4(err) == IUsdcVault.LowGas.selector);
            }
            assertEq(usdc.balanceOf(bob), 0, "paid to the fallback");
        }
        assertGt(paidAt, 1_500_000);
        assertLt(paidAt, 2_400_000);
    }

    /// @dev The same for a direct claim: paid to the successor or reverted, never the fallback, never queued.
    function test_MigrationGas_directClaimDoesNotDependOnTheCaller() public {
        _start();
        GasCheckingSuccessor successor = new GasCheckingSuccessor(IERC20(address(usdc)), address(vault), 900_000);
        Block memory b = Block(vault.nonces(IUsdcVault.MsgKind.Block) + 1);
        vault.permanentBlock(b, _sigs(VaultHashes.hash(b), _r(1, 2, 3, 4)));
        Migration memory m = Migration(vault.nonces(IUsdcVault.MsgKind.Migration) + 1, address(successor));
        vault.setMigration(m, _sigs(VaultHashes.hash(m), _r(1, 2, 3, 4)));
        vm.warp(T0 + 8 days);
        Claim memory c = Claim(nextId++, 1, address(successor), 1_500 * USDC, bytes32(uint256(7)), bob);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6));
        uint256 snap = vm.snapshotState();
        uint256 paidAt;
        for (uint256 g = 300_000; g <= 2_600_000; g += 25_000) {
            vm.revertToState(snap);
            _cool();
            try vault.claim{gas: g}(c, sigs) returns (IUsdcVault.ClaimOutcome o) {
                assertTrue(o == IUsdcVault.ClaimOutcome.Paid, "queued by a caller short of gas");
                assertEq(successor.received(), 1_500 * USDC, "paid to the fallback");
                if (paidAt == 0) paidAt = g;
            } catch (bytes memory err) {
                assertTrue(err.length == 0 || bytes4(err) == IUsdcVault.LowGas.selector);
            }
            assertEq(usdc.balanceOf(bob), 0, "paid to the fallback");
        }
        assertGt(paidAt, 1_500_000);
        assertLt(paidAt, 2_600_000);
    }

    /// @dev A successor that needs more than the fixed 1,000,000 gas never gets the payout, whatever the caller
    ///      sends: the claim goes to the fallback address, as for any refusing target (spec 6.3).
    function test_MigrationGas_aSuccessorAboveTheFixedGasGetsNothing() public {
        _start();
        GasCheckingSuccessor successor = new GasCheckingSuccessor(IERC20(address(usdc)), address(vault), 1_000_001);
        _queuedMigration(address(successor));
        assertEq(vault.executeQueued{gas: 20_000_000}(1), 1);
        assertEq(successor.received(), 0);
        assertEq(usdc.balanceOf(bob), 1_500 * USDC);
    }
}
