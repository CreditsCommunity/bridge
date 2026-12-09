// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {Claim, Whitelist, VaultHashes} from "../src/lib/VaultTypes.sol";

contract ClaimTest is VaultTestBase {
    address internal alice = makeAddr("alice");
    address internal bob = makeAddr("bob");
    address internal erin = makeAddr("erin");

    function _claim(uint64 id, address to, uint256 amount) internal pure returns (Claim memory) {
        return Claim(id, 0, to, amount, bytes32(0), address(0));
    }

    function _do(Claim memory c, uint256[] memory by) internal returns (IUsdcVault.ClaimOutcome) {
        return vault.claim(c, _sigs(VaultHashes.hash(c), by));
    }

    /// @dev Signs with explicit private keys, ordered by signer address.
    function _sigsPks(bytes32 structHash, uint256[] memory pks) internal view returns (bytes[] memory out) {
        bytes32 digest = vault.hashTypedData(structHash);
        pks = _copy(pks);
        uint256 n = pks.length;
        for (uint256 i = 1; i < n; i++) {
            for (uint256 j = i; j > 0 && vm.addr(pks[j - 1]) > vm.addr(pks[j]); j--) {
                (pks[j - 1], pks[j]) = (pks[j], pks[j - 1]);
            }
        }
        out = new bytes[](n);
        for (uint256 i = 0; i < n; i++) {
            (uint8 v, bytes32 r, bytes32 s) = vm.sign(pks[i], digest);
            out[i] = abi.encodePacked(r, s, v);
        }
    }

    function _wl() internal pure returns (uint256[] memory) {
        return _r(1, 2, 4, 6); // 2 of the 3 whitelisted signers R1..R3
    }

    function _nonWl() internal pure returns (uint256[] memory) {
        return _r(4, 5, 6, 7);
    }

    function _paid(IUsdcVault.ClaimOutcome o) internal pure {
        assertEq(uint8(o), uint8(IUsdcVault.ClaimOutcome.Paid), "expected Paid");
    }

    function _queuedOutcome(IUsdcVault.ClaimOutcome o) internal pure {
        assertEq(uint8(o), uint8(IUsdcVault.ClaimOutcome.Queued), "expected Queued");
    }

    // ---------------------------------------------------------------- basic

    function test_Claim_16_1_step10_bobPaidAtOnce() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        _deposit(alice, 100 * USDC);
        _deposit(alice, 500 * USDC);
        Claim memory c = _claim(0, bob, 199_950_000);
        vm.expectEmit(true, true, false, true);
        emit IUsdcVault.Claimed(0, 0, bob, 199_950_000);
        _paid(vault.claim(c, _sigs(VaultHashes.hash(c), _r(1, 3))));
        assertEq(usdc.balanceOf(bob), 199_950_000);
        assertEq(vault.userUsdc(), 400_050_000);
        assertEq(usdc.balanceOf(address(vault)), 400_050_000);
        assertTrue(vault.claimed(0));
        assertEq(vault.windowTotal(), 199_950_000);
        assertEq(vault.queueTail(), 0);
    }

    function test_Claim_revertsReplay() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        _deposit(alice, 600 * USDC);
        Claim memory c = _claim(0, bob, 100 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2));
        vault.claim(c, sigs);
        vm.expectRevert(IUsdcVault.AlreadyClaimed.selector);
        vault.claim(c, sigs);
        // a different message with the same id is also refused
        Claim memory c2 = _claim(0, alice, 1 * USDC);
        bytes[] memory sigs2 = _sigs(VaultHashes.hash(c2), _r(1, 2));
        vm.expectRevert(IUsdcVault.AlreadyClaimed.selector);
        vault.claim(c2, sigs2);
        assertEq(usdc.balanceOf(bob), 100 * USDC);
    }

    function test_Claim_revertsReplayOfQueuedClaim() public {
        _setupSeven();
        _deposit(alice, 2_000 * USDC);
        Claim memory c = _claim(3, erin, 1_100 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _nonWl());
        _queuedOutcome(vault.claim(c, sigs));
        vm.expectRevert(IUsdcVault.AlreadyClaimed.selector);
        vault.claim(c, sigs);
        assertEq(vault.queueTail(), 1);
    }

    function test_Claim_revertsBelowThreshold() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        _deposit(alice, 600 * USDC);
        Claim memory c = _claim(0, bob, 100 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 1, 2));
        vault.claim(c, sigs);
        assertFalse(vault.claimed(0));
    }

    function test_Claim_revertsBadFields() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        _deposit(alice, 600 * USDC);
        Claim[] memory bad = new Claim[](6);
        bad[0] = Claim(0, 0, bob, 0, bytes32(0), address(0)); // amount 0
        bad[1] = Claim(0, 0, address(0), 1 * USDC, bytes32(0), address(0)); // to 0
        bad[2] = Claim(0, 2, bob, 1 * USDC, bytes32(0), address(0)); // unknown kind
        bad[3] = Claim(0, 0, bob, 1 * USDC, bytes32(uint256(1)), address(0)); // kind 0 with creditsTo
        bad[4] = Claim(0, 0, bob, 1 * USDC, bytes32(0), alice); // kind 0 with fallback
        bad[5] = Claim(0, 255, bob, 1 * USDC, bytes32(0), address(0)); // unknown kind
        for (uint256 i = 0; i < bad.length; i++) {
            bytes[] memory sigs = _sigs(VaultHashes.hash(bad[i]), _r(1, 2));
            vm.expectRevert(IUsdcVault.BadClaim.selector);
            vault.claim(bad[i], sigs);
        }
        assertFalse(vault.claimed(0));
    }

    function test_Claim_revertsToVaultOrToken() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        _deposit(alice, 600 * USDC);
        address[2] memory bad = [address(vault), address(usdc)];
        for (uint256 i = 0; i < 2; i++) {
            Claim memory c = _claim(0, bad[i], 1 * USDC);
            bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2));
            vm.expectRevert(IUsdcVault.BadClaim.selector);
            vault.claim(c, sigs);
        }
        assertFalse(vault.claimed(0));
        assertEq(vault.userUsdc(), 600 * USDC);
    }

    function test_Claim_revertsWithSignatureOfRotatedOutKey() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        _deposit(alice, 600 * USDC);
        Claim memory c = _claim(4, bob, 50 * USDC);
        bytes[] memory old = _sigs(VaultHashes.hash(c), _r(1, 2));
        // R2 rotates to altKeyOf(2)
        uint256[] memory pks = new uint256[](3);
        (pks[0], pks[1], pks[2]) = (pkOf(1), altPkOf(2), pkOf(3));
        _setSignersKeys(pks, _r(1, 2, 3), _r(1, 2), new uint256[](0), false);
        assertFalse(vault.isSigner(keyOf(2)));

        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotSigner.selector, keyOf(2)));
        vault.claim(c, old);
        assertFalse(vault.claimed(4));

        uint256[] memory by = new uint256[](2);
        (by[0], by[1]) = (pkOf(1), altPkOf(2));
        _paid(vault.claim(c, _sigsPks(VaultHashes.hash(c), by)));
        assertEq(usdc.balanceOf(bob), 50 * USDC);
        assertTrue(vault.claimed(4));
    }

    /// @dev Paused mode in detail: Pause.t.sol. Here: a claim not below DELAY_THRESHOLD is refused, not queued.
    function test_Claim_largeClaimRefusedWhilePaused() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        _deposit(alice, 1_000 * USDC);
        vault.h_setPaused(true);
        Claim memory c = _claim(0, bob, 1_000 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2));
        vm.expectRevert(IUsdcVault.PausedClaimRefused.selector);
        vault.claim(c, sigs);
        assertFalse(vault.claimed(0));
        assertEq(vault.queueTail(), 0);
    }

    function test_Claim_allowedWhileWithdrawOnly() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        _deposit(alice, 600 * USDC);
        vault.h_setWithdrawOnly();
        _paid(_do(_claim(0, bob, 10 * USDC), _r(1, 2)));
        assertEq(usdc.balanceOf(bob), 10 * USDC);
    }

    function test_Claim_revertsAboveUserUsdc() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        _deposit(alice, 100 * USDC);
        Claim memory c = _claim(0, bob, 100 * USDC + 1);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2));
        vm.expectRevert(IUsdcVault.InsufficientUserFunds.selector);
        vault.claim(c, sigs);
        assertFalse(vault.claimed(0));
    }

    // ---------------------------------------------------- whitelist majority (H3)

    function test_Claim_16_2_B2_whitelistMajorityPaidAtOnce() public {
        _setupSeven();
        _deposit(alice, 1_500 * USDC);
        _paid(_do(_claim(0, erin, 1_199_950_000), _wl()));
        assertEq(usdc.balanceOf(erin), 1_199_950_000);
        assertEq(vault.undelayedWindowTotal(), 0);
        assertEq(vault.windowTotal(), 1_199_950_000);
        assertEq(vault.userUsdc(), 300_050_000);
    }

    function test_Claim_16_2_B3_withoutWhitelistQueued24h() public {
        _setupSeven();
        _deposit(alice, 1_500 * USDC);
        Claim memory c = _claim(0, erin, 1_199_950_000);
        uint64 unlock = uint64(block.timestamp + 24 hours);
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.ClaimQueued(0, 0, unlock, true);
        _queuedOutcome(_do(c, _nonWl()));
        IUsdcVault.QueuedClaim memory q = vault.queued(0);
        assertEq(q.withdrawalId, 0);
        assertEq(q.kind, 0);
        assertTrue(q.delayed);
        assertFalse(q.paid);
        assertEq(q.unlockTime, unlock);
        assertEq(q.firstSeen, uint64(block.timestamp));
        assertEq(q.to, erin);
        assertEq(q.fallbackTo, address(0));
        assertEq(q.amount, 1_199_950_000);
        assertEq(q.creditsTo, bytes32(0));
        assertTrue(vault.claimed(0));
        assertEq(vault.queueHead(), 0);
        assertEq(vault.queueTail(), 1);
        // nothing moved, no window used
        assertEq(usdc.balanceOf(erin), 0);
        assertEq(vault.userUsdc(), 1_500 * USDC);
        assertEq(vault.windowTotal(), 0);
        assertEq(vault.undelayedWindowTotal(), 0);
    }

    function test_Claim_oneWhitelistedOfThreeIsNotAMajority() public {
        _setupSeven();
        _deposit(alice, 1_500 * USDC);
        _queuedOutcome(_do(_claim(0, erin, 1_000 * USDC + 1), _r(1, 4, 5, 6)));
        assertTrue(vault.queued(0).delayed);
    }

    function test_Claim_whitelistedNonSignerDoesNotCountInW() public {
        // whitelist R1 and R8 (not a signer): W = 1, so R1 alone is a majority
        _setupSeven();
        _deposit(alice, 3_000 * USDC);
        address[] memory l = new address[](2);
        (l[0], l[1]) = keyOf(1) < keyOf(8) ? (keyOf(1), keyOf(8)) : (keyOf(8), keyOf(1));
        Whitelist memory w = Whitelist(1, l);
        vault.setWhitelist(w, _sigs(VaultHashes.hash(w), _r(1, 2)));
        _paid(_do(_claim(0, erin, 1_001 * USDC), _r(1, 4, 5, 6)));
        _queuedOutcome(_do(_claim(1, erin, 1_001 * USDC), _r(2, 4, 5, 6)));
        assertTrue(vault.queued(0).delayed);
    }

    function test_Claim_undelayedWindowIsCumulative() public {
        _setupSeven();
        _deposit(alice, 2_000 * USDC);
        _paid(_do(_claim(0, erin, 600 * USDC), _nonWl()));
        assertEq(vault.undelayedWindowTotal(), 600 * USDC);
        _paid(_do(_claim(1, erin, 400 * USDC), _nonWl())); // exactly 1,000
        assertEq(vault.undelayedWindowTotal(), 1_000 * USDC);
        _queuedOutcome(_do(_claim(2, erin, 1), _nonWl()));
        assertTrue(vault.queued(0).delayed);
        assertEq(vault.queued(0).unlockTime, uint64(block.timestamp + 24 hours));
        assertEq(vault.undelayedWindowTotal(), 1_000 * USDC); // a delayed claim does not use the window
        vm.warp(block.timestamp + 24 hours);
        assertEq(vault.undelayedWindowTotal(), 0);
        _paid(_do(_claim(3, erin, 600 * USDC), _nonWl()));
        assertEq(usdc.balanceOf(erin), 1_600 * USDC);
    }

    function test_Claim_whitelistMajorityDoesNotUseUndelayedWindow() public {
        _setupSeven();
        _deposit(alice, 2_000 * USDC);
        _paid(_do(_claim(0, erin, 1_000 * USDC), _nonWl()));
        // the undelayed window is full, but a whitelist majority is not subject to it
        _paid(_do(_claim(1, erin, 500 * USDC), _wl()));
        assertEq(vault.undelayedWindowTotal(), 1_000 * USDC);
        assertEq(vault.windowTotal(), 1_500 * USDC);
    }

    function test_Claim_W0CountsAsFewer() public {
        _setupSeven();
        _deposit(alice, 2_000 * USDC);
        Whitelist memory w = Whitelist(1, new address[](0));
        vault.setWhitelist(w, _sigs(VaultHashes.hash(w), _r(1, 2)));
        assertEq(vault.whitelist().length, 0);
        _queuedOutcome(_do(_claim(0, erin, 1_000 * USDC + 1), _r(1, 2, 3, 4)));
        assertTrue(vault.queued(0).delayed);
        // at or below the threshold it is still paid at once
        _paid(_do(_claim(1, erin, 1_000 * USDC), _r(1, 2, 3, 4)));
    }

    // ------------------------------------------------------------- daily cap

    function test_Claim_dailyCapQueuesInsteadOfReverting() public {
        _setupSeven();
        _deposit(alice, 2_500 * USDC);
        _paid(_do(_claim(0, erin, 1_500 * USDC), _wl()));
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.ClaimQueued(1, 0, uint64(block.timestamp), false);
        _queuedOutcome(_do(_claim(1, erin, 600 * USDC), _wl()));
        IUsdcVault.QueuedClaim memory q = vault.queued(0);
        assertFalse(q.delayed);
        assertEq(q.unlockTime, uint64(block.timestamp));
        assertEq(q.amount, 600 * USDC);
        assertEq(vault.windowTotal(), 1_500 * USDC);
        assertEq(usdc.balanceOf(erin), 1_500 * USDC);
        assertTrue(vault.claimed(1));
    }

    function test_Claim_exactlyDailyCapIsPaid() public {
        _setupSeven();
        _deposit(alice, 2_500 * USDC);
        _paid(_do(_claim(0, erin, 1_500 * USDC), _wl()));
        _paid(_do(_claim(1, erin, 500 * USDC), _wl()));
        assertEq(vault.windowTotal(), 2_000 * USDC);
    }

    function test_Claim_capQueuedClaimStillUsesUndelayedWindow() public {
        // spec 6.3: without a whitelist majority the undelayed window grows even if the cap then queues the claim
        _setupSeven();
        _deposit(alice, 3_000 * USDC);
        _paid(_do(_claim(0, erin, 1_800 * USDC), _wl()));
        _queuedOutcome(_do(_claim(1, erin, 300 * USDC), _nonWl()));
        assertFalse(vault.queued(0).delayed);
        assertEq(vault.undelayedWindowTotal(), 300 * USDC);
        assertEq(vault.windowTotal(), 1_800 * USDC);
    }

    function test_Claim_windowRollsAfter24h() public {
        _setupSeven();
        _deposit(alice, 4_000 * USDC);
        _paid(_do(_claim(0, erin, 2_000 * USDC), _wl()));
        vm.warp(block.timestamp + 24 hours);
        assertEq(vault.windowTotal(), 0);
        _paid(_do(_claim(1, erin, 2_000 * USDC), _wl()));
    }

    function test_Claim_directClaimCannotStarveOldestUnlocked() public {
        _setupSeven();
        _deposit(alice, 4_000 * USDC);
        _paid(_do(_claim(0, erin, 1_500 * USDC), _wl()));
        _queuedOutcome(_do(_claim(1, erin, 1_500 * USDC), _wl()));
        vm.warp(block.timestamp + 1 hours);
        // 1,500 + 400 fits the cap, but not with the 1,500 the oldest unlocked queued claim reserves
        _queuedOutcome(_do(_claim(2, bob, 400 * USDC), _wl()));
        assertEq(vault.queueTail(), 2);
        IUsdcVault.QueuedClaim memory q = vault.queued(1);
        assertEq(q.withdrawalId, 2);
        assertEq(q.amount, 400 * USDC);
        assertFalse(q.delayed);
        assertEq(usdc.balanceOf(bob), 0);
    }

    function test_Claim_lockedQueuedClaimReservesNothing() public {
        _setupSeven();
        _deposit(alice, 4_000 * USDC);
        _queuedOutcome(_do(_claim(0, erin, 1_500 * USDC), _nonWl())); // delayed 24 h
        _paid(_do(_claim(1, bob, 1_900 * USDC), _wl()));
        assertEq(usdc.balanceOf(bob), 1_900 * USDC);
    }

    function test_Claim_delayedClaimReservesOnceUnlocked() public {
        _setupSeven();
        _deposit(alice, 4_000 * USDC);
        _queuedOutcome(_do(_claim(0, erin, 1_500 * USDC), _nonWl())); // delayed 24 h
        vm.warp(block.timestamp + 24 hours);
        _queuedOutcome(_do(_claim(1, bob, 600 * USDC), _wl())); // 600 + 1,500 > 2,000
        _paid(_do(_claim(2, bob, 500 * USDC), _wl())); // 500 + 1,500 == 2,000
    }
}
