// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {UsdcVault} from "../../src/UsdcVault.sol";
import {Founder} from "../../src/lib/VaultTypes.sol";

/// @notice Test-only setters. Used for setup, never to assert rules.
contract UsdcVaultHarness is UsdcVault {
    constructor(IERC20 usdc_, Founder[] memory founders_, uint256 cap_, uint256 dailyCap_, bytes32 creditsContract_)
        UsdcVault(usdc_, founders_, cap_, dailyCap_, creditsContract_)
    {}

    function h_setGasPool(uint256 v) external {
        require(address(this).balance >= v, "harness: balance below gasPool");
        _gas.pool = v;
    }

    function h_setCaps(uint256 cap_, uint256 dailyCap_) external {
        cap = cap_;
        dailyCap = dailyCap_;
    }

    function h_setPaused(bool v) external {
        _ps.paused = v;
    }

    function h_setWithdrawOnly() external {
        withdrawOnly = true;
    }
}
