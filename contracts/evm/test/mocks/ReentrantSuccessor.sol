// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {IUsdcVaultSuccessor} from "../../src/interfaces/IUsdcVault.sol";

interface IExecuteQueued {
    function executeQueued(uint256 count) external returns (uint256);
}

/// @notice A migration target that re-enters the vault before pulling: the inner call must revert on the guard.
contract ReentrantSuccessor is IUsdcVaultSuccessor {
    IERC20 public immutable usdc;
    address public immutable vault;

    constructor(IERC20 usdc_, address vault_) {
        usdc = usdc_;
        vault = vault_;
    }

    function depositFromMigration(uint256 amount, bytes32) external {
        IExecuteQueued(vault).executeQueued(1);
        usdc.transferFrom(msg.sender, address(this), amount);
    }
}
