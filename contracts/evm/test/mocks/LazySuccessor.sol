// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {IUsdcVaultSuccessor} from "../../src/interfaces/IUsdcVault.sol";

/// @notice A migration target that returns successfully but pulls nothing.
contract LazySuccessor is IUsdcVaultSuccessor {
    function depositFromMigration(uint256, bytes32) external {}
}
