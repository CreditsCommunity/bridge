// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {IUsdcVaultSuccessor} from "../../src/interfaces/IUsdcVault.sol";

/// @notice A migration target that refuses every deposit (e.g. paused).
contract RevertingSuccessor is IUsdcVaultSuccessor {
    function depositFromMigration(uint256, bytes32) external pure {
        revert("successor: refused");
    }
}
