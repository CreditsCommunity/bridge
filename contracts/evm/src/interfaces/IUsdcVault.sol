// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

/// @notice Events and errors of the Credits USDC vault (spec 6). Later tasks add theirs here.
interface IUsdcVault {
    event Deposit(uint64 indexed id, address indexed from, uint256 amount, bytes32 creditsTo, uint64 maxCsPrice);

    event SignersUpdated(uint64 indexed nonce, address[] signers);

    error BadSignature(uint256 index);
    error SignaturesNotSorted(uint256 index);
    error NotSigner(address signer);
    error NotEnoughSignatures(uint256 have, uint256 need);
    error TooManySignatures(uint256 have, uint256 max);
    error BadNonce();
    error BadSignerSet();
    error KeyBoundElsewhere(address key);
    error FoundersFrozen();
    error FounderNotInSet(address founder);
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
