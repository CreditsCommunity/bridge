// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

/// @notice Events and errors of the Credits USDT vault (spec 6). Later tasks add theirs here.
interface IUsdtVault {
    event Deposit(uint64 indexed id, address indexed from, uint256 amount, bytes32 creditsTo, uint64 maxCsPrice);

    error BadFounders();
    error BadCapValues();
    error GasFeeOutOfRange();
    error DepositsClosed();
    error TooFewSigners();
    error BadAmount();
    error BelowMinDeposit();
    error ZeroCreditsTo();
    error CapExceeded();
    error TransferMismatch();
}
