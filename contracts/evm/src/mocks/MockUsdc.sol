// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {ERC20} from "@openzeppelin/contracts/token/ERC20/ERC20.sol";

/// @notice Test token, 6 decimals. Tracks the total sent out of each address.
contract MockUsdc is ERC20("Test USDC", "tUSDC") {
    mapping(address => uint256) public outflowOf;

    function decimals() public pure override returns (uint8) {
        return 6;
    }

    function mint(address to, uint256 amount) external {
        _mint(to, amount);
    }

    function _update(address from, address to, uint256 value) internal override {
        if (from != address(0)) outflowOf[from] += value;
        super._update(from, to, value);
    }
}
