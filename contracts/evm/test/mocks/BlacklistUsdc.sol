// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {MockUsdc} from "../../src/mocks/MockUsdc.sol";

/// @notice Refuses transfers to or from a blacklisted address, and every transfer while paused, as Circle's USDC does.
contract BlacklistUsdc is MockUsdc {
    mapping(address => bool) public blacklisted;
    bool public paused;

    function setBlacklisted(address a, bool v) external {
        blacklisted[a] = v;
    }

    function setPaused(bool v) external {
        paused = v;
    }

    function transfer(address to, uint256 value) public virtual override returns (bool) {
        require(!paused, "Pausable: paused");
        require(!blacklisted[msg.sender] && !blacklisted[to], "Blacklistable: account is blacklisted");
        return super.transfer(to, value);
    }

    function transferFrom(address from, address to, uint256 value) public virtual override returns (bool) {
        require(!paused, "Pausable: paused");
        require(
            !blacklisted[msg.sender] && !blacklisted[from] && !blacklisted[to], "Blacklistable: account is blacklisted"
        );
        return super.transferFrom(from, to, value);
    }

    function approve(address spender, uint256 value) public virtual override returns (bool) {
        require(!paused, "Pausable: paused");
        require(!blacklisted[msg.sender] && !blacklisted[spender], "Blacklistable: account is blacklisted");
        return super.approve(spender, value);
    }
}

/// @notice A token whose transfer first uses up `transferWork` gas.
contract CostlyUsdc is BlacklistUsdc {
    uint256 public transferWork;

    function setTransferWork(uint256 gas_) external {
        transferWork = gas_;
    }

    function transfer(address to, uint256 value) public override returns (bool) {
        uint256 stop = gasleft() - transferWork;
        while (gasleft() > stop) {}
        return super.transfer(to, value);
    }
}
