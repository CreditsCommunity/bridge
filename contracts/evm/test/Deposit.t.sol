// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {UsdcVaultHarness} from "./utils/UsdcVaultHarness.sol";
import {FeeOnTransferToken} from "./mocks/FeeOnTransferToken.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";

contract DepositTest is VaultTestBase {
    address internal alice = makeAddr("alice");
    address internal carol = makeAddr("carol");
    bytes32 internal aliceCredits = bytes32(uint256(0xA11CE));
    bytes32 internal carolCredits = bytes32(uint256(0xCA401));

    function setUp() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
    }

    function _depositWith(address user, uint256 amount, bytes32 to, uint64 maxPrice, uint256 fee)
        internal
        returns (uint64 id)
    {
        usdc.mint(user, amount);
        vm.deal(user, fee);
        vm.startPrank(user);
        usdc.approve(address(vault), amount);
        id = vault.deposit{value: fee}(amount, to, maxPrice);
        vm.stopPrank();
    }

    function test_Deposit_16_1_aliceAndCarol() public {
        usdc.mint(alice, 100 * USDC);
        vm.deal(alice, 0.01 ether);
        vm.startPrank(alice);
        usdc.approve(address(vault), 100 * USDC);
        vm.expectEmit(true, true, false, true, address(vault));
        emit IUsdcVault.Deposit(0, alice, 100 * USDC, aliceCredits, 3_000_000);
        uint64 id0 = vault.deposit{value: 0.01 ether}(100 * USDC, aliceCredits, 3_000_000);
        vm.stopPrank();
        uint64 id1 = _depositWith(carol, 500 * USDC, carolCredits, 0, 0.01 ether);
        assertEq(id0, 0);
        assertEq(id1, 1);
        assertEq(vault.nextDepositId(), 2);
        assertEq(vault.userUsdc(), 600 * USDC);
        assertEq(usdc.balanceOf(address(vault)), 600 * USDC);
        assertEq(vault.gasPool(), 0.02 ether);
        assertEq(address(vault).balance, 0.02 ether);
    }

    /// C-1: Credits cannot represent a maxCsPrice above 10^12, and one such deposit would strand every later mint.
    function test_Deposit_refusesMaxCsPriceAboveCreditsMaximum_C1() public {
        uint64 cap = vault.MAX_CS_PRICE();
        assertEq(cap, 1e12);
        uint64[3] memory bad = [cap + 1, uint64(1) << 63, type(uint64).max];
        for (uint256 i = 0; i < 3; i++) {
            usdc.mint(alice, 5 * USDC);
            vm.deal(alice, 0.01 ether);
            vm.startPrank(alice);
            usdc.approve(address(vault), 5 * USDC);
            vm.expectRevert(IUsdcVault.MaxPriceTooHigh.selector);
            vault.deposit{value: 0.01 ether}(5 * USDC, aliceCredits, bad[i]);
            vm.stopPrank();
        }
        assertEq(vault.nextDepositId(), 0);
        assertEq(_depositWith(alice, 5 * USDC, aliceCredits, cap, 0.01 ether), 0);
        assertEq(_depositWith(alice, 5 * USDC, aliceCredits, 0, 0.01 ether), 1);
    }

    function test_Deposit_gasFeeMustEqualFeeBelowTarget() public {
        uint256[3] memory bad = [uint256(0), 0.01 ether - 1, 0.01 ether + 1];
        for (uint256 i = 0; i < 3; i++) {
            vm.expectRevert(IUsdcVault.GasFeeOutOfRange.selector);
            this.dep(alice, 5 * USDC, bad[i]);
        }
        _depositWith(alice, 5 * USDC, aliceCredits, 0, 0.01 ether);
        assertEq(vault.gasPool(), 0.01 ether);
    }

    function dep(address user, uint256 amount, uint256 fee) external {
        _depositWith(user, amount, aliceCredits, 0, fee);
    }

    function test_Deposit_gasFeeOptionalAtTarget() public {
        vm.deal(address(vault), 50 ether);
        vault.h_setGasPool(50 ether);
        assertEq(vault.currentGasFee(), 0);
        _depositWith(alice, 5 * USDC, aliceCredits, 0, 0);
        _depositWith(alice, 5 * USDC, aliceCredits, 0, 0.005 ether);
        _depositWith(alice, 5 * USDC, aliceCredits, 0, 0.01 ether);
        assertEq(vault.gasPool(), 50 ether + 0.005 ether + 0.01 ether);
        vm.expectRevert(IUsdcVault.GasFeeOutOfRange.selector);
        this.dep(alice, 5 * USDC, 0.01 ether + 1);
    }

    function test_Deposit_revertsBadAmounts() public {
        vm.expectRevert(IUsdcVault.BadAmount.selector);
        this.dep(alice, 0, 0.01 ether);
        vm.expectRevert(IUsdcVault.BelowMinDeposit.selector);
        this.dep(alice, 5 * USDC - 1, 0.01 ether);
        _depositWith(alice, 5 * USDC, aliceCredits, 0, 0.01 ether);
        vm.expectRevert(IUsdcVault.ZeroCreditsTo.selector);
        this.depZero(alice);
    }

    function depZero(address user) external {
        _depositWith(user, 5 * USDC, bytes32(0), 0, 0.01 ether);
    }

    function test_Deposit_revertsAboveCap() public {
        for (uint256 i = 0; i < 100; i++) {
            _depositWith(alice, 100 * USDC, aliceCredits, 0, 0.01 ether);
        }
        assertEq(vault.userUsdc(), 10_000 * USDC);
        vault.h_setCaps(10_000 * USDC, 2_000 * USDC);
        vm.expectRevert(IUsdcVault.CapExceeded.selector);
        this.dep(alice, 5 * USDC, 0.01 ether);
    }

    function test_Deposit_atCapExactlyAndOneUnitOver() public {
        vault.h_setCaps(10 * USDC, 2 * USDC);
        _depositWith(alice, 10 * USDC, aliceCredits, 0, 0.01 ether);
        vm.expectRevert(IUsdcVault.CapExceeded.selector);
        this.dep(alice, 5 * USDC, 0.01 ether);
    }

    function test_Deposit_revertsWhenPausedOrWithdrawOnly() public {
        vault.h_setPaused(true);
        vm.expectRevert(IUsdcVault.DepositsClosed.selector);
        this.dep(alice, 5 * USDC, 0.01 ether);
        vault.h_setPaused(false);
        vault.h_setWithdrawOnly();
        vm.expectRevert(IUsdcVault.DepositsClosed.selector);
        this.dep(alice, 5 * USDC, 0.01 ether);
    }

    function test_Deposit_feeOnTransferTokenReverts() public {
        FeeOnTransferToken t = new FeeOnTransferToken();
        UsdcVaultHarness v = new UsdcVaultHarness(t, _founders(3), 10_000 * USDC, 2_000 * USDC, bytes32(0));
        t.mint(alice, 100 * USDC);
        vm.deal(alice, 1 ether);
        vm.startPrank(alice);
        t.approve(address(v), 100 * USDC);
        vm.expectRevert(IUsdcVault.TransferMismatch.selector);
        v.deposit{value: 0.01 ether}(100 * USDC, aliceCredits, 0);
        vm.stopPrank();
    }

    function test_Deposit_helperUsesCurrentGasFee() public {
        assertEq(_deposit(alice, 7 * USDC), 0);
        assertEq(vault.gasPool(), 0.01 ether);
    }

    function test_PlainPolTransferRejected() public {
        (bool ok,) = address(vault).call{value: 1}("");
        assertFalse(ok);
    }
}
