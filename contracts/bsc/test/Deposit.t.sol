// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {UsdtVaultHarness} from "./utils/UsdtVaultHarness.sol";
import {FeeOnTransferToken} from "./mocks/FeeOnTransferToken.sol";
import {IUsdtVault} from "../src/interfaces/IUsdtVault.sol";

contract DepositTest is VaultTestBase {
    address internal alice = makeAddr("alice");
    address internal carol = makeAddr("carol");
    bytes32 internal aliceCredits = bytes32(uint256(0xA11CE));
    bytes32 internal carolCredits = bytes32(uint256(0xCA401));

    function setUp() public {
        _deploy(3, 10_000 * USDT, 2_000 * USDT);
    }

    function _depositWith(address user, uint256 amount, bytes32 to, uint64 maxPrice, uint256 fee)
        internal
        returns (uint64 id)
    {
        usdt.mint(user, amount);
        vm.deal(user, fee);
        vm.startPrank(user);
        usdt.approve(address(vault), amount);
        id = vault.deposit{value: fee}(amount, to, maxPrice);
        vm.stopPrank();
    }

    function test_Deposit_16_1_aliceAndCarol() public {
        usdt.mint(alice, 100 * USDT);
        vm.deal(alice, 0.0001 ether);
        vm.startPrank(alice);
        usdt.approve(address(vault), 100 * USDT);
        vm.expectEmit(true, true, false, true, address(vault));
        emit IUsdtVault.Deposit(0, alice, 100 * USDT, aliceCredits, 3_000_000);
        uint64 id0 = vault.deposit{value: 0.0001 ether}(100 * USDT, aliceCredits, 3_000_000);
        vm.stopPrank();
        uint64 id1 = _depositWith(carol, 500 * USDT, carolCredits, 0, 0.0001 ether);
        assertEq(id0, 0);
        assertEq(id1, 1);
        assertEq(vault.nextDepositId(), 2);
        assertEq(vault.userUsdt(), 600 * USDT);
        assertEq(usdt.balanceOf(address(vault)), 600 * USDT);
        assertEq(vault.gasPool(), 0.0002 ether);
        assertEq(address(vault).balance, 0.0002 ether);
    }

    function test_Deposit_gasFeeMustEqualFeeBelowTarget() public {
        uint256[3] memory bad = [uint256(0), 1e14 - 1, 1e14 + 1];
        for (uint256 i = 0; i < 3; i++) {
            vm.expectRevert(IUsdtVault.GasFeeOutOfRange.selector);
            this.dep(alice, 5 * USDT, bad[i]);
        }
        _depositWith(alice, 5 * USDT, aliceCredits, 0, 1e14);
        assertEq(vault.gasPool(), 1e14);
    }

    function dep(address user, uint256 amount, uint256 fee) external {
        _depositWith(user, amount, aliceCredits, 0, fee);
    }

    function test_Deposit_gasFeeOptionalAtTarget() public {
        vm.deal(address(vault), 0.05 ether);
        vault.h_setGasPool(0.05 ether);
        assertEq(vault.currentGasFee(), 0);
        _depositWith(alice, 5 * USDT, aliceCredits, 0, 0);
        _depositWith(alice, 5 * USDT, aliceCredits, 0, 5e13);
        _depositWith(alice, 5 * USDT, aliceCredits, 0, 1e14);
        assertEq(vault.gasPool(), 0.05 ether + 5e13 + 1e14);
        vm.expectRevert(IUsdtVault.GasFeeOutOfRange.selector);
        this.dep(alice, 5 * USDT, 1e14 + 1);
    }

    function test_Deposit_revertsBadAmounts() public {
        vm.expectRevert(IUsdtVault.BadAmount.selector);
        this.dep(alice, 100 * USDT + 1, 1e14);
        vm.expectRevert(IUsdtVault.BelowMinDeposit.selector);
        this.dep(alice, 5 * USDT - 1e10, 1e14);
        _depositWith(alice, 5 * USDT, aliceCredits, 0, 1e14);
        vm.expectRevert(IUsdtVault.ZeroCreditsTo.selector);
        this.depZero(alice);
    }

    function depZero(address user) external {
        _depositWith(user, 5 * USDT, bytes32(0), 0, 1e14);
    }

    function test_Deposit_revertsAboveCap() public {
        for (uint256 i = 0; i < 100; i++) {
            _depositWith(alice, 100 * USDT, aliceCredits, 0, 1e14);
        }
        assertEq(vault.userUsdt(), 10_000 * USDT);
        vault.h_setCaps(10_000 * USDT, 2_000 * USDT);
        vm.expectRevert(IUsdtVault.CapExceeded.selector);
        this.dep(alice, 5 * USDT, 1e14);
    }

    function test_Deposit_atCapExactlyAndOneUnitOver() public {
        vault.h_setCaps(10 * USDT, 2 * USDT);
        _depositWith(alice, 10 * USDT, aliceCredits, 0, 1e14);
        vm.expectRevert(IUsdtVault.CapExceeded.selector);
        this.dep(alice, 5 * USDT, 1e14);
    }

    function test_Deposit_revertsWhenPausedOrWithdrawOnly() public {
        vault.h_setPaused(true);
        vm.expectRevert(IUsdtVault.DepositsClosed.selector);
        this.dep(alice, 5 * USDT, 1e14);
        vault.h_setPaused(false);
        vault.h_setWithdrawOnly();
        vm.expectRevert(IUsdtVault.DepositsClosed.selector);
        this.dep(alice, 5 * USDT, 1e14);
    }

    function test_Deposit_feeOnTransferTokenReverts() public {
        FeeOnTransferToken t = new FeeOnTransferToken();
        UsdtVaultHarness v = new UsdtVaultHarness(t, _founders(3), 10_000 * USDT, 2_000 * USDT, bytes32(0));
        t.mint(alice, 100 * USDT);
        vm.deal(alice, 1 ether);
        vm.startPrank(alice);
        t.approve(address(v), 100 * USDT);
        vm.expectRevert(IUsdtVault.TransferMismatch.selector);
        v.deposit{value: 1e14}(100 * USDT, aliceCredits, 0);
        vm.stopPrank();
    }

    function test_Deposit_helperUsesCurrentGasFee() public {
        assertEq(_deposit(alice, 7 * USDT), 0);
        assertEq(vault.gasPool(), 1e14);
    }

    function test_PlainBnbTransferRejected() public {
        (bool ok,) = address(vault).call{value: 1}("");
        assertFalse(ok);
    }
}
