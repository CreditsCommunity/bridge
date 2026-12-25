// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {Claim, Pause, Unpause, VaultHashes} from "../src/lib/VaultTypes.sol";

/// @notice Pause, full pause with 72 h expiry, unpause and paused-mode claims (spec 6.3, 8.9, D2, D9, D16, N2).
///         Setup: `_setupSeven` (N = 7, T = 4, U = 5; cap 10,000, dailyCap 2,000; whitelist R1..R3).
contract PauseTest is VaultTestBase {
    address internal alice = makeAddr("alice");
    address internal frank = makeAddr("frank");

    uint64 internal nextId;

    /// @dev Constant start time; absolute warps only (via-IR may re-read `block.timestamp` after `vm.warp`).
    uint256 internal constant T0 = 1_000 hours;

    function setUp() public {
        _setupSeven();
        _deposit(alice, 5_000 * USDC);
        vm.warp(T0);
    }

    // ---------------------------------------------------------------- helpers

    function _now() internal view returns (uint256) {
        return vm.getBlockTimestamp();
    }

    function _signPause(uint256 pk, uint64 nonce, uint64 deadline)
        internal
        view
        returns (Pause memory p, bytes memory sig)
    {
        p = Pause(nonce, deadline);
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(pk, vault.hashTypedData(VaultHashes.hash(p)));
        sig = abi.encodePacked(r, s, v);
    }

    /// @dev Relayer `r` pauses with its next nonce and a deadline one hour ahead.
    function _pause(uint256 r) internal {
        (Pause memory p, bytes memory sig) =
            _signPause(pkOf(r), vault.pauseNonces(keyOf(r)) + 1, uint64(_now() + 1 hours));
        vault.pause(p, sig);
    }

    function _expectPauseRevert(uint256 r, bytes4 sel) internal {
        (Pause memory p, bytes memory sig) =
            _signPause(pkOf(r), vault.pauseNonces(keyOf(r)) + 1, uint64(_now() + 1 hours));
        vm.expectRevert(sel);
        vault.pause(p, sig);
    }

    function _unpauseMsg(bool unfounded) internal view returns (Unpause memory) {
        return Unpause(vault.nonces(IUsdcVault.MsgKind.Unpause) + 1, unfounded);
    }

    function _unpause(uint256[] memory by, bool unfounded) internal {
        Unpause memory u = _unpauseMsg(unfounded);
        vault.unpause(u, _sigs(VaultHashes.hash(u), by));
    }

    function _claim(uint64 id, address to, uint256 amount) internal pure returns (Claim memory) {
        return Claim(id, 0, to, amount, bytes32(0), address(0));
    }

    function _wlSigs(Claim memory c) internal view returns (bytes[] memory) {
        return _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6));
    }

    function _nonWlSigs(Claim memory c) internal view returns (bytes[] memory) {
        return _sigs(VaultHashes.hash(c), _r(4, 5, 6, 7));
    }

    function _wl(address to, uint256 amount) internal returns (IUsdcVault.ClaimOutcome) {
        Claim memory c = _claim(nextId++, to, amount);
        return vault.claim(c, _wlSigs(c));
    }

    function _nonWl(address to, uint256 amount) internal returns (IUsdcVault.ClaimOutcome) {
        Claim memory c = _claim(nextId++, to, amount);
        return vault.claim(c, _nonWlSigs(c));
    }

    /// @dev Expects the next claim (id `nextId`, consumed) to revert with `sel`, and checks nothing changed.
    function _expectRefused(address to, uint256 amount, bool wl, bytes4 sel) internal {
        Claim memory c = _claim(nextId++, to, amount);
        bytes[] memory sigs = wl ? _wlSigs(c) : _nonWlSigs(c);
        uint256 tail = vault.queueTail();
        uint256 window = vault.windowTotal();
        uint256 undelayed = vault.undelayedWindowTotal();
        uint256 user = vault.userUsdc();
        vm.expectRevert(sel);
        vault.claim(c, sigs);
        assertFalse(vault.claimed(c.withdrawalId), "marked claimed");
        assertEq(vault.queueTail(), tail, "queued");
        assertEq(vault.windowTotal(), window, "window changed");
        assertEq(vault.undelayedWindowTotal(), undelayed, "undelayed window changed");
        assertEq(vault.userUsdc(), user, "userUsdc changed");
    }

    function _paid(IUsdcVault.ClaimOutcome o) internal pure {
        assertEq(uint8(o), uint8(IUsdcVault.ClaimOutcome.Paid), "expected Paid");
    }

    function _queued(IUsdcVault.ClaimOutcome o) internal pure {
        assertEq(uint8(o), uint8(IUsdcVault.ClaimOutcome.Queued), "expected Queued");
    }

    // ------------------------------------------------------------- brief cases

    function test_Pause_16_2_D_singlePauseLetsSmallClaimsThrough() public {
        (Pause memory p, bytes memory sig) = _signPause(pkOf(1), 1, uint64(T0 + 1 hours));
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.PauseApplied(keyOf(1), false, 0);
        vault.pause(p, sig);
        assertTrue(vault.paused());
        assertFalse(vault.isFullyPaused());
        assertEq(vault.pausedBy(), keyOf(1));
        assertEq(vault.secondPauser(), address(0));
        assertEq(vault.pauseNonces(keyOf(1)), 1);
        assertEq(vault.lastPauseBy(keyOf(1)), T0);

        // deposits stop
        usdc.mint(alice, 100 * USDC);
        uint256 fee = vault.currentGasFee();
        vm.deal(alice, fee);
        vm.startPrank(alice);
        usdc.approve(address(vault), 100 * USDC);
        vm.expectRevert(IUsdcVault.DepositsClosed.selector);
        vault.deposit{value: fee}(100 * USDC, bytes32(uint256(1)), 0);
        vm.stopPrank();

        // Frank's 300 without a whitelist majority is paid
        _paid(_nonWl(frank, 300 * USDC));
        assertEq(usdc.balanceOf(frank), 300 * USDC);
        assertEq(vault.undelayedWindowTotal(), 300 * USDC);
        assertEq(vault.windowTotal(), 300 * USDC);

        // 1,000 (not below delayThreshold) is refused, even with a whitelist majority
        _expectRefused(frank, 1_000 * USDC, true, IUsdcVault.PausedClaimRefused.selector);
        _expectRefused(frank, 1_000 * USDC, false, IUsdcVault.PausedClaimRefused.selector);

        // queued claims stop
        vm.expectRevert(IUsdcVault.VaultPaused.selector);
        vault.executeQueued(10);

        // kind 1 claims stop
        Claim memory k1 = Claim(nextId++, 1, frank, 300 * USDC, bytes32(uint256(7)), frank);
        bytes[] memory sigs = _wlSigs(k1);
        vm.expectRevert(IUsdcVault.PausedClaimRefused.selector);
        vault.claim(k1, sigs);
        assertFalse(vault.claimed(k1.withdrawalId));
    }

    function test_Pause_smallClaimBeyondUndelayedWindowReverts() public {
        _pause(1);
        _paid(_nonWl(frank, 900 * USDC));
        _expectRefused(frank, 200 * USDC, false, IUsdcVault.PausedClaimRefused.selector);
        // exactly up to delayThreshold is still allowed
        _paid(_nonWl(frank, 100 * USDC));
        assertEq(vault.undelayedWindowTotal(), 1_000 * USDC);
        // a whitelist majority is not bound by the undelayed allowance
        _paid(_wl(frank, 200 * USDC));
        assertEq(usdc.balanceOf(frank), 1_200 * USDC);
    }

    function test_Pause_smallClaimBeyondDailyCapReverts() public {
        _pause(1);
        _paid(_wl(frank, 950 * USDC));
        _paid(_wl(frank, 950 * USDC));
        assertEq(vault.windowTotal(), 1_900 * USDC);
        _expectRefused(frank, 200 * USDC, true, IUsdcVault.PausedClaimRefused.selector);
        _expectRefused(frank, 101 * USDC, false, IUsdcVault.PausedClaimRefused.selector);
        _paid(_wl(frank, 100 * USDC));
        assertEq(vault.windowTotal(), 2_000 * USDC);
    }

    function test_Pause_16_2_D3_secondDistinctSignerMakesFullPause() public {
        _pause(1);
        (Pause memory p, bytes memory sig) = _signPause(pkOf(3), 1, uint64(T0 + 1 hours));
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.PauseApplied(keyOf(3), true, uint64(T0 + 72 hours));
        vault.pause(p, sig);
        assertTrue(vault.isFullyPaused());
        assertEq(vault.fullPauseUntil(), T0 + 72 hours);
        assertEq(vault.pausedBy(), keyOf(1));
        assertEq(vault.secondPauser(), keyOf(3));
        _expectRefused(frank, 300 * USDC, true, IUsdcVault.FullyPaused.selector);

        vm.warp(T0 + 72 hours - 1);
        assertTrue(vault.isFullyPaused());
        _expectRefused(frank, 300 * USDC, false, IUsdcVault.FullyPaused.selector);

        vm.warp(T0 + 72 hours);
        assertFalse(vault.isFullyPaused());
        assertTrue(vault.paused());
        _paid(_nonWl(frank, 300 * USDC));
        assertEq(usdc.balanceOf(frank), 300 * USDC);
    }

    function test_Pause_thirdDistinctSignerRenews() public {
        _pause(1);
        _pause(3);
        vm.warp(T0 + 72 hours);
        assertFalse(vault.isFullyPaused());
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.PauseApplied(keyOf(5), true, uint64(T0 + 144 hours));
        _pause(5);
        assertTrue(vault.isFullyPaused());
        assertEq(vault.fullPauseUntil(), T0 + 144 hours);
        assertEq(vault.secondPauser(), keyOf(3));
        _expectPauseRevert(1, IUsdcVault.AlreadyPausedInEpisode.selector);
        _expectPauseRevert(3, IUsdcVault.AlreadyPausedInEpisode.selector);
        _expectPauseRevert(5, IUsdcVault.AlreadyPausedInEpisode.selector);
        address[] memory ep = vault.episodePausers();
        assertEq(ep.length, 3);
        assertEq(ep[0], keyOf(1));
        assertEq(ep[1], keyOf(3));
        assertEq(ep[2], keyOf(5));
    }

    function test_Pause_renewalBeforeExpiryRestarts72h() public {
        _pause(1);
        _pause(3);
        vm.warp(T0 + 10 hours);
        _pause(5);
        assertEq(vault.fullPauseUntil(), T0 + 82 hours);
    }

    function test_Pause_concurrentSignaturesFromTwoSignersBothApply() public {
        (Pause memory p1, bytes memory s1) = _signPause(pkOf(1), 1, uint64(T0 + 1 hours));
        (Pause memory p3, bytes memory s3) = _signPause(pkOf(3), 1, uint64(T0 + 1 hours));
        vault.pause(p3, s3);
        vault.pause(p1, s1);
        assertTrue(vault.isFullyPaused());
        assertEq(vault.pausedBy(), keyOf(3));
        assertEq(vault.secondPauser(), keyOf(1));
    }

    function test_Pause_deadlineRules() public {
        (Pause memory p, bytes memory sig) = _signPause(pkOf(1), 1, uint64(T0 - 1));
        vm.expectRevert(IUsdcVault.PauseDeadline.selector);
        vault.pause(p, sig);
        (p, sig) = _signPause(pkOf(1), 1, uint64(T0 + 1 hours + 1));
        vm.expectRevert(IUsdcVault.PauseDeadline.selector);
        vault.pause(p, sig);
        // a deadline exactly now, or exactly one hour ahead, is accepted
        (p, sig) = _signPause(pkOf(1), 1, uint64(T0));
        vault.pause(p, sig);
        (p, sig) = _signPause(pkOf(3), 1, uint64(T0 + 1 hours));
        vault.pause(p, sig);
        assertTrue(vault.isFullyPaused());
    }

    function test_Pause_cooldown7Days() public {
        _pause(1);
        _unpause(_r(1, 2, 3, 4, 5), false);
        assertEq(vault.pauseBannedUntil(keyOf(1)), 0);
        vm.warp(T0 + 7 days - 1);
        _expectPauseRevert(1, IUsdcVault.PauseCooldown.selector);
        vm.warp(T0 + 7 days);
        _pause(1);
        assertTrue(vault.paused());
        assertEq(vault.pauseNonces(keyOf(1)), 2);
        assertEq(vault.lastPauseBy(keyOf(1)), T0 + 7 days);
    }

    function test_Pause_nonSignerOrReplayReverts() public {
        (Pause memory p, bytes memory sig) = _signPause(pkOf(9), 1, uint64(T0 + 1 hours));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotSigner.selector, keyOf(9)));
        vault.pause(p, sig);

        (p, sig) = _signPause(pkOf(1), 2, uint64(T0 + 1 hours)); // skips nonce 1
        vm.expectRevert(IUsdcVault.BadNonce.selector);
        vault.pause(p, sig);

        (p, sig) = _signPause(pkOf(1), 1, uint64(T0 + 1 hours));
        vault.pause(p, sig);
        _unpause(_r(1, 2, 3, 4, 5), false);
        // replay of the used nonce 1, after the cooldown, with a fresh signature over a valid deadline
        vm.warp(T0 + 7 days);
        (p, sig) = _signPause(pkOf(1), 1, uint64(T0 + 7 days));
        vm.expectRevert(IUsdcVault.BadNonce.selector);
        vault.pause(p, sig);

        // malformed signature
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.BadSignature.selector, 0));
        vault.pause(Pause(2, uint64(T0 + 7 days)), hex"1234");
    }

    function test_Unpause_needsU() public {
        _pause(1);
        _pause(3);
        assertEq(vault.unpauseThreshold(), 5);
        Unpause memory u = _unpauseMsg(false);
        bytes[] memory four = _sigs(VaultHashes.hash(u), _r(1, 2, 3, 4));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 4, 5));
        vault.unpause(u, four);

        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.Unpaused(1, false);
        vault.unpause(u, _sigs(VaultHashes.hash(u), _r(2, 4, 5, 6, 7)));
        assertFalse(vault.paused());
        assertFalse(vault.isFullyPaused());
        assertEq(vault.pausedBy(), address(0));
        assertEq(vault.secondPauser(), address(0));
        assertEq(vault.fullPauseUntil(), 0);
        assertEq(vault.episodePausers().length, 0);
        assertEq(vault.nonces(IUsdcVault.MsgKind.Unpause), 1);
        assertEq(vault.pauseBannedUntil(keyOf(1)), 0);
        assertEq(vault.pauseBannedUntil(keyOf(3)), 0);

        // normal mode again: queued claims run, deposits open, large claims queue
        assertEq(vault.executeQueued(10), 0);
        _queued(_nonWl(frank, 1_500 * USDC));
        _deposit(alice, 10 * USDC);
    }

    function test_Unpause_unfoundedBansPausersFor30Days() public {
        _pause(1);
        _pause(3);
        _unpause(_r(1, 2, 4, 5, 6), true);
        assertEq(vault.pauseBannedUntil(keyOf(1)), T0 + 30 days);
        assertEq(vault.pauseBannedUntil(keyOf(3)), T0 + 30 days);
        assertEq(vault.pauseBannedUntil(keyOf(2)), 0);
        vm.warp(T0 + 29 days);
        _expectPauseRevert(1, IUsdcVault.PauseCooldown.selector);
        _expectPauseRevert(3, IUsdcVault.PauseCooldown.selector);
        vm.warp(T0 + 30 days);
        _pause(1);
        assertTrue(vault.paused());
        assertEq(vault.pausedBy(), keyOf(1));
    }

    function test_Unpause_revertsWhenNotPaused() public {
        Unpause memory u = _unpauseMsg(false);
        bytes[] memory sigs = _sigs(VaultHashes.hash(u), _r(1, 2, 3, 4, 5));
        vm.expectRevert(IUsdcVault.NotPaused.selector);
        vault.unpause(u, sigs);
    }

    // ------------------------------------------------------------ extra cases

    function test_Pause_pausedClaimIgnoresTheReservedHead() public {
        // normal mode: fill the window, queue a 500 claim behind the cap
        _paid(_wl(frank, 2_000 * USDC));
        _queued(_wl(frank, 500 * USDC));
        vm.warp(T0 + 24 hours);
        _pause(1);
        // window empty; the head of 500 cannot be paid while paused and reserves nothing (D2): 999 + 600 fit the cap
        _paid(_wl(frank, 999 * USDC));
        _paid(_wl(frank, 600 * USDC));
        // the daily cap itself still holds: 999 + 600 + 402 > 2,000
        _expectRefused(frank, 402 * USDC, true, IUsdcVault.PausedClaimRefused.selector);
        _paid(_wl(frank, 401 * USDC));
    }

    /// @dev A queued claim of the whole daily cap does not stop small claims for the time of the pause (D2), and
    ///      after the unpause it reserves again.
    function test_Pause_queuedClaimOfTheDailyCapDoesNotStopSmallClaims() public {
        _paid(_wl(frank, 100 * USDC));
        _queued(_wl(frank, 2_000 * USDC));
        _pause(1);
        vm.warp(T0 + 30 days);
        _paid(_wl(frank, 5 * USDC));
        vault.h_setPaused(false);
        _queued(_wl(frank, 5 * USDC));
    }

    function test_Pause_pausedClaimAlreadyClaimed() public {
        _pause(1);
        Claim memory c = _claim(nextId++, frank, 10 * USDC);
        bytes[] memory sigs = _wlSigs(c);
        vault.claim(c, sigs);
        vm.expectRevert(IUsdcVault.AlreadyClaimed.selector);
        vault.claim(c, sigs);
    }

    function test_Pause_secondPauseBySamePauserReverts() public {
        _pause(1);
        _expectPauseRevert(1, IUsdcVault.AlreadyPausedInEpisode.selector);
        assertFalse(vault.isFullyPaused());
    }

    // ------------------------------------------- limits per node wallet, not per key

    /// @dev Signs a pause with private key `pk` (its next nonce, deadline one hour ahead) and submits it.
    function _pauseWithKey(uint256 pk) internal {
        (Pause memory p, bytes memory sig) =
            _signPause(pk, vault.pauseNonces(vm.addr(pk)) + 1, uint64(_now() + 1 hours));
        vault.pause(p, sig);
    }

    function _expectPauseWithKeyRevert(uint256 pk, bytes4 sel) internal {
        (Pause memory p, bytes memory sig) =
            _signPause(pk, vault.pauseNonces(vm.addr(pk)) + 1, uint64(_now() + 1 hours));
        vm.expectRevert(sel);
        vault.pause(p, sig);
    }

    /// @dev Rotates R1 to its alternate key (same node wallet), signed by R4..R7 (not R1: its old key goes away).
    function _rotateR1() internal {
        uint256[] memory pks = _pksOf(_range(7));
        pks[0] = altPkOf(1);
        _setSignersKeys(pks, _range(7), _r(4, 5, 6, 7), _none(), false);
        assertTrue(vault.isSigner(altKeyOf(1)));
        assertFalse(vault.isSigner(keyOf(1)));
        assertEq(vault.nodeWalletOf(altKeyOf(1)), nodeWalletOfR(1));
    }

    function test_Pause_keyRotationCannotEscalateToFull() public {
        _pause(1);
        _rotateR1();
        // the same relayer with a fresh key is not a second distinct pauser
        _expectPauseWithKeyRevert(altPkOf(1), IUsdcVault.AlreadyPausedInEpisode.selector);
        assertTrue(vault.paused());
        assertFalse(vault.isFullyPaused());
        assertEq(vault.episodePausers().length, 1);
        // a really distinct relayer still escalates
        _pause(3);
        assertTrue(vault.isFullyPaused());
    }

    function test_Pause_keyRotationCannotRenewFull() public {
        _pause(1);
        _pause(3);
        _rotateR1();
        vm.warp(T0 + 72 hours);
        assertFalse(vault.isFullyPaused());
        _expectPauseWithKeyRevert(altPkOf(1), IUsdcVault.AlreadyPausedInEpisode.selector);
        assertFalse(vault.isFullyPaused());
        // the third distinct relayer renews
        _pause(5);
        assertEq(vault.fullPauseUntil(), T0 + 144 hours);
    }

    function test_Pause_cooldownSurvivesKeyRotation() public {
        _pause(1);
        _unpause(_r(2, 3, 4, 5, 6), false);
        _rotateR1();
        assertEq(vault.lastPauseBy(altKeyOf(1)), T0);
        assertEq(vault.lastPauseByNodeWallet(nodeWalletOfR(1)), T0);
        vm.warp(T0 + 7 days - 1);
        _expectPauseWithKeyRevert(altPkOf(1), IUsdcVault.PauseCooldown.selector);
        vm.warp(T0 + 7 days);
        _pauseWithKey(altPkOf(1));
        assertEq(vault.pausedBy(), altKeyOf(1));
        assertEq(vault.lastPauseByNodeWallet(nodeWalletOfR(1)), T0 + 7 days);
    }

    function test_Unpause_unfoundedBanSurvivesKeyRotation() public {
        _pause(1);
        _pause(3);
        _unpause(_r(2, 4, 5, 6, 7), true);
        _rotateR1();
        assertEq(vault.pauseBannedUntil(altKeyOf(1)), T0 + 30 days);
        assertEq(vault.pauseBannedUntilNodeWallet(nodeWalletOfR(1)), T0 + 30 days);
        vm.warp(T0 + 30 days - 1);
        _expectPauseWithKeyRevert(altPkOf(1), IUsdcVault.PauseCooldown.selector);
        vm.warp(T0 + 30 days);
        _pauseWithKey(altPkOf(1));
        assertTrue(vault.paused());
    }

    function test_Pause_highSSignatureRejected() public {
        (Pause memory p, bytes memory sig) = _signPause(pkOf(1), 1, uint64(T0 + 1 hours));
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(pkOf(1), vault.hashTypedData(VaultHashes.hash(p)));
        uint256 n = 0xFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141;
        bytes memory high = abi.encodePacked(r, bytes32(n - uint256(s)), v == 27 ? uint8(28) : uint8(27));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.BadSignature.selector, 0));
        vault.pause(p, high);
        vault.pause(p, sig);
    }
}
