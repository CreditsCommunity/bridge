// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {IUsdcVaultSuccessor} from "../../src/interfaces/IUsdcVault.sol";

/// @notice A broken migration target that pulls only half of `amount`.
contract PartialSuccessor is IUsdcVaultSuccessor {
    IERC20 public immutable usdc;

    constructor(IERC20 usdc_) {
        usdc = usdc_;
    }

    function depositFromMigration(uint256 amount, bytes32) external {
        usdc.transferFrom(msg.sender, address(this), amount / 2);
    }
}
