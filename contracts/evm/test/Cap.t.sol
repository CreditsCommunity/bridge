// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {Cap, Claim, VaultHashes} from "../src/lib/VaultTypes.sol";

/// @notice Cap and daily cap changes (spec 6.3 `setCap`, D18, D20, H4).
///         Setup: `_setupSeven` (N = 7, T = 4; founders R1..R3; cap 10,000, dailyCap 2,000; whitelist R1..R3).
contract CapTest is VaultTestBase {
    address internal alice = makeAddr("alice");
    address internal bob = makeAddr("bob");

    /// @dev Constant start time; absolute warps only (via-IR may re-read `block.timestamp` after `vm.warp`).
    uint256 internal constant T0 = 1_000 days;

    function _setCap(uint256 cap_, uint256 daily_) internal {
        _setCapBy(cap_, daily_, _r(1, 2, 4, 5));
    }

    function _setCapBy(uint256 cap_, uint256 daily_, uint256[] memory by) internal {
        Cap memory c = Cap(vault.nonces(IUsdcVault.MsgKind.Cap) + 1, cap_, daily_);
        vault.setCap(c, _sigs(VaultHashes.hash(c), by));
    }

    function _expectRule(uint256 cap_, uint256 daily_, uint8 code) internal {
        Cap memory c = Cap(vault.nonces(IUsdcVault.MsgKind.Cap) + 1, cap_, daily_);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 5));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.CapRule.selector, code));
        vault.setCap(c, sigs);
    }

    function test_SetCap_decreaseImmediate() public {
        _setupSeven();
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.CapSet(1, 8_000 * USDC, 1_600 * USDC, uint64(block.timestamp));
        _setCap(8_000 * USDC, 1_600 * USDC);
        assertEq(vault.cap(), 8_000 * USDC);
        assertEq(vault.dailyCap(), 1_600 * USDC);
        (uint256 v, uint64 at) = vault.pendingCap();
        assertEq(v, 0);
        assertEq(at, 0);
        assertEq(vault.nonces(IUsdcVault.MsgKind.Cap), 1);
    }

    function test_SetCap_increaseAfter7Days() public {
        _setupSeven();
        vm.warp(T0);
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.CapSet(1, 20_000 * USDC, 4_000 * USDC, uint64(T0 + 7 days));
        _setCap(20_000 * USDC, 4_000 * USDC);
        assertEq(vault.cap(), 10_000 * USDC);
        assertEq(vault.dailyCap(), 2_000 * USDC);
        (uint256 v, uint64 at) = vault.pendingCap();
        assertEq(v, 20_000 * USDC);
        assertEq(at, uint64(T0 + 7 days));
        (v, at) = vault.pendingDailyCap();
        assertEq(v, 4_000 * USDC);
        assertEq(at, uint64(T0 + 7 days));

        vm.warp(T0 + 7 days - 1);
        vault.pokePending();
        assertEq(vault.cap(), 10_000 * USDC);
        assertEq(vault.dailyCap(), 2_000 * USDC);

        vm.warp(T0 + 7 days);
        vault.pokePending();
        assertEq(vault.cap(), 20_000 * USDC);
        assertEq(vault.dailyCap(), 4_000 * USDC);
        (v, at) = vault.pendingCap();
        assertEq(at, 0);
        (v, at) = vault.pendingDailyCap();
        assertEq(at, 0);
    }

    function test_SetCap_increaseAppliedLazilyByDeposit() public {
        _setupSeven();
        vm.warp(T0);
        _setCap(20_000 * USDC, 4_000 * USDC);
        vm.warp(T0 + 7 days);
        _deposit(alice, 15_000 * USDC); // above the old cap of 10,000
        assertEq(vault.cap(), 20_000 * USDC);
        assertEq(vault.userUsdc(), 15_000 * USDC);
    }

    function test_SetCap_atMostDouble() public {
        _setupSeven();
        _expectRule(20_000 * USDC + 1, 4_000 * USDC, 5);
        _expectRule(20_010 * USDC, 4_001 * USDC, 5); // dailyCap within cap/5 but cap itself above x2
        // x2 is against the applied value, not a pending one
        vm.warp(T0);
        _setCap(20_000 * USDC, 4_000 * USDC);
        _expectRule(40_000 * USDC, 8_000 * USDC, 5);
    }

    function test_SetCap_dailyCapAtMostFifth() public {
        _setupSeven();
        _expectRule(10_000 * USDC, 2_000 * USDC + 1, 2);
        _setCap(10_000 * USDC, 2_000 * USDC); // exactly cap/5 is fine (no change)
    }

    function test_SetCap_maxCap() public {
        _setupSeven();
        vault.h_setCaps(800_000 * USDC, 100_000 * USDC);
        _expectRule(1_000_000 * USDC + 1, 200_000 * USDC, 3);
        vm.warp(T0);
        _setCap(1_000_000 * USDC, 200_000 * USDC);
        (uint256 v, uint64 at) = vault.pendingCap();
        assertEq(v, 1_000_000 * USDC);
        assertEq(at, uint64(T0 + 7 days));
        vm.warp(T0 + 7 days);
        vault.pokePending();
        assertEq(vault.cap(), 1_000_000 * USDC);
        assertEq(vault.dailyCap(), 200_000 * USDC);
    }

    function test_SetCap_founderRuleWhileFoundersReachT() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC); // N = 3, T = 2, founders 3 >= 2
        Cap memory c = Cap(1, 20_000 * USDC + 1, 4_000 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.CapRule.selector, 4));
        vault.setCap(c, sigs);
        _setCapBy(20_000 * USDC, 4_000 * USDC, _r(1, 2));
        (uint256 v,) = vault.pendingCap();
        assertEq(v, 20_000 * USDC);
    }

    function test_SetCap_pendingAboveFounderLimitDroppedAtMaturity() public {
        _setupSeven(); // founders 3 < T 4: 40,000 is allowed
        vm.warp(T0);
        _setCap(20_000 * USDC, 4_000 * USDC);
        vm.warp(T0 + 7 days);
        _setCap(40_000 * USDC, 8_000 * USDC);
        // founders regain T before maturity: signers {R1,R2,R3,R4}, founders 3 >= T 3
        _setSigners(_r(1, 2, 3, 4), _r(1, 2, 4, 5), _none(), false);
        vm.warp(T0 + 14 days);
        vault.pokePending();
        assertEq(vault.cap(), 20_000 * USDC, "pending 40,000 dropped");
        assertEq(vault.dailyCap(), 4_000 * USDC, "daily min(pending, cap/5)");
        (, uint64 at) = vault.pendingCap();
        assertEq(at, 0);
    }

    function test_SetCap_effectiveCapWhenFoundersRegainT() public {
        _setupSeven();
        vm.warp(T0);
        _setCap(20_000 * USDC, 4_000 * USDC);
        vm.warp(T0 + 7 days);
        _setCap(40_000 * USDC, 8_000 * USDC);
        vm.warp(T0 + 14 days);
        vault.pokePending();
        assertEq(vault.cap(), 40_000 * USDC);
        assertEq(vault.effectiveCap(), 40_000 * USDC);

        _setSigners(_r(1, 2, 3, 4), _r(1, 2, 4, 5), _none(), false);
        assertEq(vault.foundersInSet(), 3);
        assertEq(vault.threshold(), 3);
        assertEq(vault.cap(), 40_000 * USDC);
        assertEq(vault.effectiveCap(), 20_000 * USDC);

        _deposit(alice, 20_000 * USDC); // exactly at the effective cap
        usdc.mint(bob, 5 * USDC);
        uint256 fee = vault.currentGasFee();
        vm.deal(bob, fee);
        vm.startPrank(bob);
        usdc.approve(address(vault), 5 * USDC);
        vm.expectRevert(IUsdcVault.CapExceeded.selector);
        vault.deposit{value: fee}(5 * USDC, bytes32(uint256(1)), 0);
        vm.stopPrank();
    }

    function test_SetCap_newCallClearsPending() public {
        _setupSeven();
        vm.warp(T0);
        _setCap(20_000 * USDC, 4_000 * USDC);
        _setCap(9_000 * USDC, 1_800 * USDC);
        assertEq(vault.cap(), 9_000 * USDC);
        assertEq(vault.dailyCap(), 1_800 * USDC);
        (uint256 v, uint64 at) = vault.pendingCap();
        assertEq(v, 0);
        assertEq(at, 0);
        (v, at) = vault.pendingDailyCap();
        assertEq(v, 0);
        assertEq(at, 0);
        vm.warp(T0 + 7 days);
        vault.pokePending();
        assertEq(vault.cap(), 9_000 * USDC);
    }

    function test_SetCap_capBelowUserUsdcBlocksDepositsOnly() public {
        _setupSeven();
        _deposit(alice, 5_000 * USDC);
        vm.warp(T0);
        _setCap(1_000 * USDC, 200 * USDC);
        assertEq(vault.userUsdc(), 5_000 * USDC);

        usdc.mint(bob, 5 * USDC);
        uint256 fee = vault.currentGasFee();
        vm.deal(bob, fee);
        vm.startPrank(bob);
        usdc.approve(address(vault), 5 * USDC);
        vm.expectRevert(IUsdcVault.CapExceeded.selector);
        vault.deposit{value: fee}(5 * USDC, bytes32(uint256(1)), 0);
        vm.stopPrank();

        // a whitelisted claim within the new daily cap is paid
        Claim memory c = Claim(1, 0, bob, 150 * USDC, bytes32(0), address(0));
        assertEq(uint8(vault.claim(c, _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6)))), uint8(IUsdcVault.ClaimOutcome.Paid));
        assertEq(usdc.balanceOf(bob), 155 * USDC);

        // a queued claim (above the undelayed allowance, no whitelist majority) still runs after its delay
        Claim memory q = Claim(2, 0, alice, 1_500 * USDC, bytes32(0), address(0));
        assertEq(
            uint8(vault.claim(q, _sigs(VaultHashes.hash(q), _r(4, 5, 6, 7)))), uint8(IUsdcVault.ClaimOutcome.Queued)
        );
        vm.warp(T0 + 2 days);
        vault.executeQueued(1);
        assertEq(usdc.balanceOf(alice), 1_500 * USDC);
    }

    function test_SetCap_needsThresholdAndNonce() public {
        _setupSeven();
        Cap memory c = Cap(1, 8_000 * USDC, 1_600 * USDC);
        bytes[] memory few = _sigs(VaultHashes.hash(c), _r(1, 2, 4));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 3, 4));
        vault.setCap(c, few);

        bytes[] memory ok = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 5));
        vault.setCap(c, ok);
        vm.expectRevert(IUsdcVault.BadNonce.selector);
        vault.setCap(c, ok);
    }

    function test_SetCap_zeroCapReverts() public {
        _setupSeven();
        _expectRule(0, 0, 1);
        _expectRule(10_000 * USDC, 0, 1);
        _expectRule(0, 1, 1);
    }
}
