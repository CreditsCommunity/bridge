// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Test} from "forge-std/Test.sol";
import {VaultHandler} from "../test/invariant/VaultHandler.sol";
import {UsdcVaultHarness} from "../test/utils/UsdcVaultHarness.sol";
import {MockUsdc} from "../src/mocks/MockUsdc.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {Claim, VaultHashes} from "../src/lib/VaultTypes.sol";

/// @notice The campaign's handler with claims of 1,000 USDC and more that no majority of the whitelist signed. The campaign of
///         test/invariant never makes one (mutant `head-passes-locked` survived 270,000 calls), so the 24-hour delay (H3) was
///         outside every invariant.
contract DelayedHandler is VaultHandler {
    uint256[] public delayedAt; // queue indices of the delayed entries
    uint256 public delayedPaid;
    uint256 public walksOnLockedHead;
    bool public paidEarly;
    mapping(uint256 => uint256) internal _seen; // index => time of acceptance
    mapping(uint256 => bool) internal _done;

    constructor(uint8 mode) VaultHandler(mode) {}

    function bigClaim(uint256 seed, uint256 mask) external step("bigClaim") {
        uint256 limit = vault.dailyCap() < modelSupply ? vault.dailyCap() : modelSupply;
        uint256 min = vault.DELAY_THRESHOLD() + 1;
        if (limit < min) return;
        uint256 amount = _bound(seed, min, limit);
        address user = _users[(seed >> 128) % 4];
        Claim memory c;
        c.withdrawalId = uint64(_ws.length);
        c.amount = amount;
        c.to = user;
        modelSupply -= amount;
        unpaidNet += amount;
        _ws.push(W(amount, 0, user, address(0), false, false, 0, false));
        W storage w = _ws[_ws.length - 1];
        try vault.claim(c, _sigsBy(VaultHashes.hash(c), _pick(mask, vault.threshold(), false))) returns (
            IUsdcVault.ClaimOutcome o
        ) {
            _ok("bigClaim");
            w.submitted = true;
            w.claimTo = user;
            w.acceptedAt = now_;
            uint256 i = vault.queueTail() - (o == IUsdcVault.ClaimOutcome.Queued ? 1 : 0);
            if (o == IUsdcVault.ClaimOutcome.Queued && vault.queued(i).delayed) {
                delayedAt.push(i);
                _seen[i] = now_;
            }
        } catch {}
    }

    /// @notice A walk with no time in between, by anybody: from the head or from a delayed entry.
    function walk(uint256 seed) external step("walk") {
        uint256 head = vault.queueHead();
        if (head < vault.queueTail()) {
            uint256 u = vault.queued(head).unlockTime;
            if (u > now_ && u != type(uint64).max) walksOnLockedHead++;
        }
        uint256 from = delayedAt.length > 0 && seed % 2 == 0 ? delayedAt[(seed >> 8) % delayedAt.length] : head;
        try vault.executeQueuedFrom(from, 1 + (seed >> 64) % 32) {
            _ok("walk");
        } catch {}
    }

    /// @notice Hours, not days: the time around the end of a delay.
    function hoursOn(uint256 seed) external step("hoursOn") {
        now_ += _bound(seed, 1, 13 hours);
        vm.warp(now_);
    }

    /// @dev Called by the invariant after every call: when a delayed entry is first seen paid, its 24 hours have passed.
    function look() external {
        for (uint256 k = 0; k < delayedAt.length; k++) {
            uint256 i = delayedAt[k];
            if (_done[i] || !vault.queued(i).paid) continue;
            _done[i] = true;
            delayedPaid++;
            if (now_ < _seen[i] + 24 hours) paidEarly = true;
        }
    }
}

abstract contract DelayedBase is Test {
    DelayedHandler internal h;
    UsdcVaultHarness internal vault;
    MockUsdc internal usdc;

    function _mode() internal pure virtual returns (uint8);

    function setUp() public {
        h = new DelayedHandler(_mode());
        vault = h.v();
        usdc = h.token();
        targetContract(address(h));
        bytes4[] memory sel = new bytes4[](12);
        sel[0] = VaultHandler.deposit.selector;
        sel[1] = VaultHandler.burn.selector;
        sel[2] = VaultHandler.claim.selector;
        sel[3] = VaultHandler.executeQueued.selector;
        sel[4] = VaultHandler.warp.selector;
        sel[5] = VaultHandler.pause.selector;
        sel[6] = VaultHandler.unpause.selector;
        sel[7] = VaultHandler.migrate.selector;
        sel[8] = VaultHandler.blacklist.selector;
        sel[9] = DelayedHandler.bigClaim.selector;
        sel[10] = DelayedHandler.walk.selector;
        sel[11] = DelayedHandler.hoursOn.selector;
        targetSelector(FuzzSelector(address(h), sel));
    }

    function invariant_delayedClaims() public {
        h.look();
        assertFalse(h.paidEarly(), "a delayed entry paid before its 24 hours");
        uint256 head = vault.queueHead();
        assertLe(head, vault.queueTail(), "head beyond the tail");
        for (uint256 i = 0; i < head; i++) {
            IUsdcVault.QueuedClaim memory q = vault.queued(i);
            assertTrue(
                q.paid || q.unlockTime == type(uint64).max, "an entry behind the head is neither paid nor set aside"
            );
        }
        assertEq(h.modelSupply() + h.unpaidNet(), vault.userUsdc(), "I1");
        assertFalse(h.violationPayout(), h.violationNote());
        assertFalse(h.violationPaused(), h.violationNote());
        assertEq(usdc.balanceOf(address(vault)), vault.userUsdc(), "I6");
        assertLe(vault.undelayedWindowTotal(), vault.DELAY_THRESHOLD(), "H3: undelayed total");
    }
}

/// forge-config: default.invariant.fail-on-revert = true
/// forge-config: ci.invariant.fail-on-revert = true
contract VaultDelayedOpenTest is DelayedBase {
    function _mode() internal pure override returns (uint8) {
        return 0;
    }

    /// @dev The campaign must reach what it is for: 64 sequences, then the delayed entries, walks on a locked head and payouts.
    function test_theCampaignReachesDelayedClaims() public {
        uint256 made;
        uint256 locked;
        uint256 paid;
        for (uint256 s = 0; s < 64; s++) {
            h = new DelayedHandler(uint8(s % 3));
            uint256 x = s;
            for (uint256 k = 0; k < 128; k++) {
                x = uint256(keccak256(abi.encode(x, k)));
                uint256 a = x % 7;
                uint256 y = uint256(keccak256(abi.encode(x)));
                if (a == 0) h.deposit(x >> 8, y);
                else if (a == 1 || a == 2) h.bigClaim(x >> 8, y);
                else if (a == 3 || a == 4) h.walk(x >> 8);
                else if (a == 5) h.hoursOn(x >> 8);
                else h.claim(x >> 8, y, y % 2 == 0);
                h.look();
            }
            assertFalse(h.paidEarly(), "paid early");
            for (uint256 k = 0;; k++) {
                try h.delayedAt(k) {
                    made++;
                } catch {
                    break;
                }
            }
            locked += h.walksOnLockedHead();
            paid += h.delayedPaid();
        }
        emit log_named_uint("delayed claims", made);
        emit log_named_uint("walks on a locked head", locked);
        emit log_named_uint("delayed entries paid", paid);
        assertGt(made, 50);
        assertGt(locked, 50);
        assertGt(paid, 20);
    }
}

/// forge-config: default.invariant.fail-on-revert = true
/// forge-config: ci.invariant.fail-on-revert = true
contract VaultDelayedEndOfLifeTest is DelayedBase {
    function _mode() internal pure override returns (uint8) {
        return 1;
    }
}
