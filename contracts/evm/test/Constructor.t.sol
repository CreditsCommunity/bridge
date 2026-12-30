// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {UsdcVaultHarness} from "./utils/UsdcVaultHarness.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {Founder, VaultHashes} from "../src/lib/VaultTypes.sol";

contract ConstructorTest is VaultTestBase {
    function _try(Founder[] memory f, uint256 cap_, uint256 daily_) internal {
        new UsdcVaultHarness(IERC20(address(1)), f, cap_, daily_, bytes32(0));
    }

    function _n(uint256 n) internal pure returns (Founder[] memory f) {
        f = new Founder[](n);
        for (uint256 i = 0; i < n; i++) {
            f[i] = Founder(address(uint160(0x1000 + i)), bytes32(0xC0DE00 + i + 1), address(uint160(0x2000 + i)));
        }
    }

    function test_Constructor_setsFoundersSignersWhitelist() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        assertEq(vault.signerCount(), 3);
        assertEq(vault.foundersInSet(), 3);
        for (uint256 r = 1; r <= 3; r++) {
            assertTrue(vault.isSigner(keyOf(r)) && vault.isFounder(keyOf(r)) && vault.isWhitelisted(keyOf(r)));
            assertEq(vault.nodeWalletOf(keyOf(r)), nodeWalletOfR(r));
            assertEq(vault.signerOf(nodeWalletOfR(r)), keyOf(r));
            assertEq(vault.evmWalletOf(nodeWalletOfR(r)), evmWalletOfR(r));
        }
        assertEq(vault.signerNonce(), 0);
        assertFalse(vault.foundersFrozen());
        assertEq(vault.gasFee(), 0.1 ether);
        assertEq(vault.gasPoolTarget(), 20 ether);
        assertEq(vault.founders().length, 3);
        assertEq(vault.whitelist().length, 3);
        assertEq(vault.minDeposit(), 5 * USDC);
    }

    function test_Constructor_revertsOnBadFounders() public {
        vm.expectRevert(IUsdcVault.BadFounders.selector);
        this.tryDeploy(_n(2));
        vm.expectRevert(IUsdcVault.BadFounders.selector);
        this.tryDeploy(_n(65));

        Founder[] memory f = _n(3);
        (f[0], f[1]) = (f[1], f[0]); // unsorted
        vm.expectRevert(IUsdcVault.BadFounders.selector);
        this.tryDeploy(f);

        f = _n(3);
        f[1].signer = f[0].signer; // duplicate key
        vm.expectRevert(IUsdcVault.BadFounders.selector);
        this.tryDeploy(f);

        f = _n(3);
        f[1].nodeWallet = bytes32(0);
        vm.expectRevert(IUsdcVault.BadFounders.selector);
        this.tryDeploy(f);

        f = _n(3);
        f[2].nodeWallet = f[0].nodeWallet; // duplicate node wallet
        vm.expectRevert(IUsdcVault.BadFounders.selector);
        this.tryDeploy(f);

        f = _n(3);
        f[1].evmWallet = address(0);
        vm.expectRevert(IUsdcVault.BadFounders.selector);
        this.tryDeploy(f);
    }

    function tryDeploy(Founder[] memory f) external {
        _try(f, 10_000 * USDC, 2_000 * USDC);
    }

    function tryDeployCaps(uint256 cap_, uint256 daily_) external {
        _try(_n(3), cap_, daily_);
    }

    function test_Constructor_revertsOnBadCaps() public {
        vm.expectRevert(IUsdcVault.BadCapValues.selector);
        this.tryDeployCaps(20_000 * USDC + 1, 1_000 * USDC); // founder rule
        vm.expectRevert(IUsdcVault.BadCapValues.selector);
        this.tryDeployCaps(10_000 * USDC, 2_000 * USDC + 1); // dailyCap > cap/5
        this.tryDeployCaps(20_000 * USDC, 4_000 * USDC); // boundary ok
    }

    function test_Constructor_domainSeparatorMatchesLibrary() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        assertEq(vault.domainSeparator(), VaultHashes.domainSeparator(block.chainid, address(vault)));
    }

    function test_Constructor_thresholdsForThreeFounders() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        assertEq(vault.threshold(), 2);
        assertEq(vault.unpauseThreshold(), 2);
    }

    function test_Constructor_thresholdsForLargerSets() public {
        _deploy(10, 10_000 * USDC, 2_000 * USDC);
        assertEq(vault.threshold(), 6);
        assertEq(vault.unpauseThreshold(), 7); // ceil(20/3)
        _deploy(64, 10_000 * USDC, 2_000 * USDC);
        assertEq(vault.threshold(), 7);
        assertEq(vault.unpauseThreshold(), 43); // ceil(128/3)
    }
}
