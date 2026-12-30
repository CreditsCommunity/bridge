// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Test, console} from "forge-std/Test.sol";
import {VaultHandler} from "./VaultHandler.sol";
import {UsdcVaultHarness} from "../utils/UsdcVaultHarness.sol";
import {MockUsdc} from "../../src/mocks/MockUsdc.sol";
import {IUsdcVault} from "../../src/interfaces/IUsdcVault.sol";

/// @notice Invariants of spec 10 that concern the vault (I1, I3, I6, I7, I8, I9, I12, I14, I17, I20), checked after
///         every call of `VaultHandler`, which also models the Credits side (csUSDC supply and burned withdrawals).
abstract contract VaultInvariantsBase is Test {
    VaultHandler internal h;
    UsdcVaultHarness internal vault;
    MockUsdc internal usdc;

    function _mode() internal pure virtual returns (uint8);

    function setUp() public {
        h = new VaultHandler(_mode());
        vault = h.v();
        usdc = h.token();
        targetContract(address(h));
        bytes4[] memory sel = new bytes4[](21);
        sel[0] = VaultHandler.deposit.selector;
        sel[1] = VaultHandler.burn.selector;
        sel[2] = VaultHandler.claim.selector;
        sel[3] = VaultHandler.executeQueued.selector;
        sel[4] = VaultHandler.warp.selector;
        sel[5] = VaultHandler.pause.selector;
        sel[6] = VaultHandler.unpause.selector;
        sel[7] = VaultHandler.setCap.selector;
        sel[8] = VaultHandler.rotate.selector;
        sel[9] = VaultHandler.addOrRemove.selector;
        sel[10] = VaultHandler.removeFounder.selector;
        sel[11] = VaultHandler.freeze.selector;
        sel[12] = VaultHandler.refundedUpdate.selector;
        sel[13] = VaultHandler.blockVault.selector;
        sel[14] = VaultHandler.gasParams.selector;
        sel[15] = VaultHandler.migrate.selector;
        sel[16] = VaultHandler.blacklist.selector;
        sel[17] = VaultHandler.setWhitelist.selector;
        sel[18] = VaultHandler.bigClaim.selector;
        sel[19] = VaultHandler.walk.selector;
        sel[20] = VaultHandler.hoursOn.selector;
        targetSelector(FuzzSelector(address(h), sel));
    }

    /// @dev I1: csUSDC supply plus unpaid burned withdrawals is covered by the vault's user funds. The model mints
    ///      at once, so there are no deposits in flight and equality holds (spec: "equality minus deposits in flight").
    function invariant_I1_supplyPlusUnpaidWithinUserUsdc() public view {
        assertLe(h.modelSupply() + h.unpaidNet(), vault.userUsdc(), "I1");
        assertEq(h.modelSupply() + h.unpaidNet(), vault.userUsdc(), "I1 equality without deposits in flight");
    }

    /// @dev I3: every payout matches a recorded withdrawal (id, kind, amount, recipient) and happens once.
    function invariant_I3_payoutsMatchCreditsRecords() public view {
        assertFalse(h.violationPayout(), h.violationNote());
    }

    /// @dev I6: the USDC balance covers `userUsdc`; with no other USDC sent to the vault, both equal deposits minus
    ///      payouts.
    function invariant_I6_balanceCoversUserUsdc() public view {
        assertGe(usdc.balanceOf(address(vault)), vault.userUsdc(), "I6");
        assertEq(usdc.balanceOf(address(vault)), h.ghostDeposited() - h.ghostPaidOut(), "I6 balance accounting");
        assertEq(vault.userUsdc(), h.ghostDeposited() - h.ghostPaidOut(), "I6 userUsdc accounting");
    }

    /// @dev I7: USDC leaves the vault only as claim payouts (`Claimed`, one per payout on every path).
    function invariant_I7_usdcLeavesOnlyThroughClaims() public view {
        assertEq(usdc.outflowOf(address(vault)), h.ghostPaidOut(), "I7");
    }

    /// @dev I8: T >= 2, at most 64 signers, every governable parameter within its hard cap.
    function invariant_I8_thresholdAndHardCaps() public view {
        assertGe(vault.threshold(), 2, "I8 threshold");
        assertLe(vault.signerCount(), 64, "I8 signers");
        assertLe(vault.cap(), vault.MAX_CAP(), "I8 cap");
        assertLe(vault.gasFee(), vault.MAX_GAS_FEE(), "I8 gasFee");
        assertLe(vault.gasPoolTarget(), vault.MAX_GAS_POOL_TARGET(), "I8 gasPoolTarget");
        assertLe(vault.maxRefundPerTx(), vault.MAX_REFUND_PER_TX(), "I8 maxRefundPerTx");
        assertLe(vault.maxRefundGasPrice(), vault.MAX_REFUND_GAS_PRICE(), "I8 maxRefundGasPrice");
        assertLe(vault.maxRefundPerHour(), vault.MAX_REFUND_PER_HOUR(), "I8 maxRefundPerHour");
        assertGe(vault.minDeposit(), vault.MIN_DEPOSIT_FLOOR(), "I8 minDeposit floor");
        assertLe(vault.minDeposit(), vault.MIN_DEPOSIT_CEIL(), "I8 minDeposit ceil");
    }

    /// @dev I9: once frozen, the founder set only shrinks (no founder that was not one at the freeze).
    function invariant_I9_foundersOnlyShrinkOnceFrozen() public view {
        if (!vault.foundersFrozen()) return;
        address[] memory f = vault.founders();
        assertLe(f.length, h.foundersAtFreeze(), "I9 length");
        for (uint256 i = 0; i < f.length; i++) {
            assertTrue(h.founderAtFreeze(f[i]), "I9 new founder");
        }
    }

    /// @dev I12: no deposit after the block; deposits are refused while paused too.
    function invariant_I12_noDepositAfterBlock() public view {
        if (vault.withdrawOnly()) assertEq(vault.nextDepositId(), vault.blockedDepositId(), "I12");
        assertFalse(h.violationDeposit(), h.violationNote());
    }

    /// @dev I14 (vault side): for every node wallet that has been in a set, `signerOf == 0` iff `removedAt != 0`;
    ///      a bound key is a current signer bound back to that node wallet; every signer is bound.
    function invariant_I14_removedAtConsistent() public view {
        uint256 n = h.relayers();
        for (uint256 r = 1; r <= n; r++) {
            bytes32 nw = h.nodeWalletOfRelayer(r);
            address key = vault.signerOf(nw);
            if (h.everInSet(nw)) assertEq(key == address(0), vault.removedAt(nw) != 0, "I14 removedAt");
            if (key != address(0)) {
                assertTrue(vault.isSigner(key), "I14 isSigner");
                assertEq(vault.nodeWalletOf(key), nw, "I14 nodeWalletOf");
            }
        }
        address[] memory s = vault.signers();
        for (uint256 i = 0; i < s.length; i++) {
            assertEq(vault.signerOf(vault.nodeWalletOf(s[i])), s[i], "I14 signer bound");
        }
    }

    /// @dev I17: dailyCap <= cap/5, cap <= MAX_CAP, increases only after 7 days and at most x2; founder cap.
    function invariant_I17_capRules() public view {
        assertLe(vault.dailyCap(), vault.cap() / 5, "I17 dailyCap");
        assertLe(vault.cap(), vault.MAX_CAP(), "I17 MAX_CAP");
        assertFalse(h.violationCapTooEarly(), h.violationNote());
        assertFalse(h.violationCapRule(), h.violationNote());
        if (vault.foundersInSet() >= vault.threshold()) {
            assertLe(vault.effectiveCap(), vault.FOUNDER_CAP(), "I17 founder cap");
        }
    }

    /// @dev I20: balance >= gasPool; POL leaves only as refunds to eligible senders within the limits in force; a
    ///      withdrawal's refund never takes the pool below half the target.
    function invariant_I20_gasPool() public view {
        assertGe(address(vault).balance, vault.gasPool(), "I20 pool");
        assertEq(address(vault).balance, h.ghostPolIn() - h.ghostRefunded(), "I20 POL accounting");
        assertLe(h.maxRefundSeen(), vault.MAX_REFUND_PER_TX(), "I20 hard cap");
        assertFalse(h.violationRefund(), h.violationNote());
    }

    /// @dev Claims while paused: only kind 0 below DELAY_THRESHOLD, never during the full level (D2, D9).
    function invariant_pausedPaysOnlySmallClaims() public view {
        assertFalse(h.violationPaused(), h.violationNote());
    }

    /// @dev H3: a claim above DELAY_THRESHOLD that no majority of the whitelist signed is paid no sooner than 24 hours
    ///      after it, and the claims paid at once without one stay within the threshold a day.
    function invariant_delayedClaimsWait() public view {
        assertFalse(h.violationDelay(), h.violationNote());
        assertLe(vault.undelayedWindowTotal(), vault.DELAY_THRESHOLD(), "H3: undelayed total");
    }

    /// @dev The head passes only entries that are paid or set aside, and never the tail (spec 6.3).
    function invariant_queueHeadPassesOnlyPaidOrSetAside() public view {
        uint256 head = vault.queueHead();
        assertLe(head, vault.queueTail(), "head beyond the tail");
        for (uint256 i = 0; i < head; i++) {
            IUsdcVault.QueuedClaim memory q = vault.queued(i);
            assertTrue(q.paid || q.unlockTime == type(uint64).max, "an entry behind the head is neither");
        }
    }

    function _checkAll() internal view {
        invariant_queueHeadPassesOnlyPaidOrSetAside();
        invariant_I1_supplyPlusUnpaidWithinUserUsdc();
        invariant_I3_payoutsMatchCreditsRecords();
        invariant_I6_balanceCoversUserUsdc();
        invariant_I7_usdcLeavesOnlyThroughClaims();
        invariant_I8_thresholdAndHardCaps();
        invariant_I9_foundersOnlyShrinkOnceFrozen();
        invariant_I12_noDepositAfterBlock();
        invariant_I14_removedAtConsistent();
        invariant_I17_capRules();
        invariant_I20_gasPool();
        invariant_pausedPaysOnlySmallClaims();
        invariant_delayedClaimsWait();
    }
}

/// @notice Campaign from an open vault: three founders R1..R3, signers R1..R7, cap 10,000, dailyCap 2,000.
/// forge-config: default.invariant.fail-on-revert = true
/// forge-config: ci.invariant.fail-on-revert = true
contract VaultInvariantsTest is VaultInvariantsBase {
    function _mode() internal pure override returns (uint8) {
        return 0;
    }

    // ------------------------------------------------------------- handler coverage

    bytes32[21] internal ACTIONS = [
        bytes32("deposit"),
        "burn",
        "claim",
        "executeQueued",
        "warp",
        "pause",
        "unpause",
        "setCap",
        "rotate",
        "addOrRemove",
        "removeFounder",
        "freeze",
        "refundedUpdate",
        "blockVault",
        "gasParams",
        "migrate",
        "blacklist",
        "setWhitelist",
        "bigClaim",
        "walk",
        "hoursOn"
    ];

    bytes32[21] internal EVENTS = [
        bytes32("claimOutcomePaid"),
        "claimOutcomeQueued",
        "Claimed",
        "ClaimQueued",
        "QueuedClaimPaid",
        "QueuedClaimFailed",
        "MigratedToTarget",
        "MigrationFallbackPaid",
        "RefundedOk",
        "RefundedFailed",
        "FounderRemoved",
        "PauseApplied",
        "queuedFallbackAfter30d",
        "founderRemovalFinalized",
        "whitelistFallbackSet",
        "executeQueuedFrom",
        "setAsidePaid",
        "delayedClaim",
        "walkOnLockedHead",
        "delayedPaid",
        "RefundedWithdrawal"
    ];

    mapping(bytes32 => uint256) internal _calls;
    mapping(bytes32 => uint256) internal _oks;
    mapping(bytes32 => uint256) internal _events;
    mapping(bytes4 => uint256) internal _claimErrs;

    function _errs(bytes4 sel) internal view returns (uint256) {
        return _claimErrs[sel];
    }

    /// @dev Not an invariant: drives 32 sequences (start modes 0, 1, 2 in turn: open, end of life with the good target, with the partial target) of 160 pseudo-random handler calls (the campaign's shape), checks
    ///      the invariants after each call, and requires every action and every payout path to have succeeded at
    ///      least once, so that a handler whose calls all fail cannot pass silently. Logs the counts.
    function test_handlerCoverage() public {
        vm.pauseGasMetering(); // 5,120 calls exceed the block gas limit of a test
        for (uint256 run = 0; run < 32; run++) {
            h = new VaultHandler(uint8(run % 3));
            vault = h.v();
            usdc = h.token();
            for (uint256 i = 0; i < 160; i++) {
                uint256 s = uint256(keccak256(abi.encode(run, i)));
                _drive(s % 21, uint256(keccak256(abi.encode(s, 1))), uint256(keccak256(abi.encode(s, 2))));
                _checkAll();
            }
            for (uint256 k = 0; k < 21; k++) {
                _calls[ACTIONS[k]] += h.calls(ACTIONS[k]);
                _oks[ACTIONS[k]] += h.oks(ACTIONS[k]);
            }
            for (uint256 k = 0; k < 21; k++) {
                _events[EVENTS[k]] += h.events_(EVENTS[k]);
            }
            _events["claimNothingBurned"] += h.events_("claimNothingBurned");
            _claimErrs[IUsdcVault.FullyPaused.selector] += h.claimErrors(IUsdcVault.FullyPaused.selector);
            _claimErrs[IUsdcVault.PausedClaimRefused.selector] += h.claimErrors(IUsdcVault.PausedClaimRefused.selector);
            _claimErrs[IUsdcVault.AlreadyClaimed.selector] += h.claimErrors(IUsdcVault.AlreadyClaimed.selector);
            _claimErrs[
                IUsdcVault.InsufficientUserFunds.selector
            ] += h.claimErrors(IUsdcVault.InsufficientUserFunds.selector);
        }
        console.log("action          calls  ok");
        for (uint256 k = 0; k < 21; k++) {
            console.log(
                string.concat(
                    _name(ACTIONS[k]), " ", vm.toString(_calls[ACTIONS[k]]), " ", vm.toString(_oks[ACTIONS[k]])
                )
            );
            assertGt(_oks[ACTIONS[k]], 0, _name(ACTIONS[k]));
        }
        console.log(
            "claim errors (selector count): FullyPaused, PausedClaimRefused, AlreadyClaimed, InsufficientUserFunds"
        );
        console.log("claim calls with nothing burned yet", _events["claimNothingBurned"]);
        console.log(
            _errs(IUsdcVault.FullyPaused.selector),
            _errs(IUsdcVault.PausedClaimRefused.selector),
            _errs(IUsdcVault.AlreadyClaimed.selector),
            _errs(IUsdcVault.InsufficientUserFunds.selector)
        );
        console.log("events / outcomes");
        for (uint256 k = 0; k < 21; k++) {
            console.log(string.concat(_name(EVENTS[k]), " ", vm.toString(_events[EVENTS[k]])));
            assertGt(_events[EVENTS[k]], 0, _name(EVENTS[k]));
        }
    }

    function _drive(uint256 k, uint256 a, uint256 b) internal {
        if (k == 0) h.deposit(a, b);
        else if (k == 1) h.burn(a, b % 2 == 0);
        else if (k == 2) h.claim(a, b, b % 3 != 0);
        else if (k == 3) h.executeQueued(a);
        else if (k == 4) h.warp(a);
        else if (k == 5) h.pause(a);
        else if (k == 6) h.unpause(b % 2 == 0);
        else if (k == 7) h.setCap(a, b);
        else if (k == 8) h.rotate(a);
        else if (k == 9) h.addOrRemove(a);
        else if (k == 10) h.removeFounder(a);
        else if (k == 11) h.freeze(a);
        else if (k == 12) h.refundedUpdate(a);
        else if (k == 13) h.blockVault(a);
        else if (k == 14) h.gasParams(a);
        else if (k == 15) h.migrate(a);
        else if (k == 16) h.blacklist(a);
        else if (k == 17) h.setWhitelist(a);
        else if (k == 18) h.bigClaim(a, b);
        else if (k == 19) h.walk(a);
        else h.hoursOn(a);
    }

    function _name(bytes32 b) internal pure returns (string memory) {
        uint256 n;
        while (n < 32 && b[n] != 0) n++;
        bytes memory out = new bytes(n);
        for (uint256 i = 0; i < n; i++) {
            out[i] = b[i];
        }
        return string(out);
    }
}

/// @notice Campaign from the end of life: the same vault with 8,000 USDC deposited, blocked, and the well-behaved
///         successor registered as migration target (effective after 7 days), so that sequences reach migration
///         payouts to the target, the 30-day fallback and the partial-pull and refusing targets.
/// forge-config: default.invariant.fail-on-revert = true
/// forge-config: ci.invariant.fail-on-revert = true
contract VaultEndOfLifeInvariantsTest is VaultInvariantsBase {
    function _mode() internal pure override returns (uint8) {
        return 1;
    }
}

/// @notice Campaign from the end of life with a partially pulling target: direct kind 1 claims to the target fail
///         and are queued, queued retries fail, and after 30 days from enqueue the entry pays its fallback.
/// forge-config: default.invariant.fail-on-revert = true
/// forge-config: ci.invariant.fail-on-revert = true
contract VaultEndOfLifePartialTargetInvariantsTest is VaultInvariantsBase {
    function _mode() internal pure override returns (uint8) {
        return 2;
    }
}
