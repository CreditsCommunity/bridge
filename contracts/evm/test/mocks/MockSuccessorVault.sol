// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {IUsdcVaultSuccessor} from "../../src/interfaces/IUsdcVault.sol";

/// @notice A well-behaved migration target (M9): accepts only its predecessor, pulls `amount` with `transferFrom`
///         measuring the balance delta, and records the Credits recipient.
contract MockSuccessorVault is IUsdcVaultSuccessor {
    IERC20 public immutable usdc;
    address public immutable predecessor;
    bytes32 public lastCreditsTo;
    uint256 public received;

    constructor(IERC20 usdc_, address predecessor_) {
        usdc = usdc_;
        predecessor = predecessor_;
    }

    function depositFromMigration(uint256 amount, bytes32 creditsTo) external virtual {
        require(msg.sender == predecessor, "successor: not predecessor");
        uint256 before = usdc.balanceOf(address(this));
        usdc.transferFrom(msg.sender, address(this), amount);
        require(usdc.balanceOf(address(this)) - before == amount, "successor: delta");
        lastCreditsTo = creditsTo;
        received += amount;
    }
}

/// @notice A successor that refuses, at little cost, when it is given less gas than it wants (it reads `gasleft()`).
contract GasCheckingSuccessor is MockSuccessorVault {
    uint256 public immutable wanted;

    constructor(IERC20 usdc_, address predecessor_, uint256 wanted_) MockSuccessorVault(usdc_, predecessor_) {
        wanted = wanted_;
    }

    function depositFromMigration(uint256 amount, bytes32 creditsTo) external override {
        require(gasleft() >= wanted, "successor: low gas");
        require(msg.sender == predecessor, "successor: not predecessor");
        usdc.transferFrom(msg.sender, address(this), amount);
        lastCreditsTo = creditsTo;
        received += amount;
    }
}
