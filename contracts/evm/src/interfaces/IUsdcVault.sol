// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

/// @notice Events and errors of the Credits USDC vault (spec 6). Later tasks add theirs here.
interface IUsdcVault {
    /// @notice A claim waiting in the FIFO queue (spec 6.1). `delayed`: held 24 h for lack of a whitelist majority
    ///         (H3); otherwise queued by the rolling daily cap (M4) with `unlockTime` = time queued. `unlockTime` =
    ///         2^64 - 1 and not `paid`: set aside after a failed payout, paid only by `executeQueuedFrom(index, ..)`.
    struct QueuedClaim {
        uint64 withdrawalId;
        uint8 kind;
        bool delayed;
        bool paid;
        uint64 unlockTime;
        uint64 firstSeen;
        address to;
        address fallbackTo;
        uint256 amount;
        bytes32 creditsTo;
    }

    enum ClaimOutcome {
        Paid,
        Queued
    }

    event Deposit(uint64 indexed id, address indexed from, uint256 amount, bytes32 creditsTo, uint64 maxCsPrice);

    event SignersUpdated(uint64 indexed nonce, address[] signers);
    event FounderRemovalRequested(address indexed founder, uint64 effectiveAt);
    event FounderRemovalCancelled(address indexed founder);
    event FounderRemoved(address indexed founder);
    event CapSet(uint64 indexed nonce, uint256 cap, uint256 dailyCap, uint64 effectiveAt);
    event WhitelistSet(uint64 indexed nonce, uint64 effectiveAt);
    event Claimed(uint64 indexed withdrawalId, uint8 kind, address indexed to, uint256 amount);
    event ClaimQueued(uint64 indexed withdrawalId, uint256 index, uint64 unlockTime, bool delayed);
    event QueuedClaimPaid(uint256 indexed index, uint64 indexed withdrawalId);
    /// @notice The payout of entry `index` failed: it is set aside, or stays so (spec 6.3).
    event QueuedClaimFailed(uint256 indexed index, uint64 indexed withdrawalId);
    /// @notice `fullLevel`: this pause made or renewed the full level, until `fullPauseUntil` (0 for a single pause).
    event PauseApplied(address indexed signer, bool fullLevel, uint64 fullPauseUntil);
    event Unpaused(uint64 indexed nonce, bool unfounded);
    event GasParamsSet(
        uint64 indexed nonce,
        uint256 gasFee,
        uint256 gasPoolTarget,
        uint256 maxRefundPerTx,
        uint256 maxRefundGasPrice,
        uint256 maxRefundPerHour
    );
    event MinDepositSet(uint256 amount);
    event SubmitterSet(address indexed wallet, address indexed account);
    /// @notice A gas refund of `amount` POL to `to`; `ok` false: the transfer failed and the amount stayed in the pool.
    event Refunded(address indexed to, uint256 amount, bool ok);
    event VaultBlocked(uint64 blockedDepositId);
    event MigrationSet(address indexed target, uint64 effectiveAt);
    event MigratedToTarget(uint64 indexed withdrawalId, address indexed target, uint256 amount, bytes32 creditsTo);
    event MigrationFallbackPaid(uint64 indexed withdrawalId, address indexed fallbackTo, uint256 amount);

    /// @dev Message kinds with their own replay nonce (spec 6.2). `FounderRemovalCancel` has its own counter so a removal request cannot front-run a cancel.
    enum MsgKind {
        FounderRemoval,
        Whitelist,
        Cap,
        Unpause,
        Block,
        Migration,
        GasParams,
        MinDeposit,
        FounderRemovalCancel
    }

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
    /// @dev 1 zero value, 2 dailyCap > cap/5, 3 cap > MAX_CAP, 4 founder rule, 5 more than x2.
    error CapRule(uint8 code);
    error GasFeeOutOfRange();
    error DepositsClosed();
    error TooFewSigners();
    error BadAmount();
    error BelowMinDeposit();
    error ZeroCreditsTo();
    error MaxPriceTooHigh();
    error CapExceeded();
    error TransferMismatch();
    error NotFounder(address founder);
    error RemovalNotPending();
    error RemovalNotMature();
    error BadWhitelist();
    error AlreadyClaimed();
    error BadClaim();
    error VaultPaused();
    error InsufficientUserFunds();
    error NotPaused();
    error FullyPaused();
    error PausedClaimRefused();
    error PauseDeadline();
    error PauseCooldown();
    error AlreadyPausedInEpisode();
    /// @dev `field` is the index in `GasParams`: 1 gasFee, 2 gasPoolTarget, 3 maxRefundPerTx, 4 maxRefundGasPrice,
    ///      5 maxRefundPerHour.
    error GasParamAboveCap(uint8 field);
    error NotEvmWallet();
    error SubmitterTaken();
    error BadAddress();
    error AlreadyBlocked();
    error NotWithdrawOnly();
    error BadMigrationTarget();
    error MigrationPartialPull();
    /// @dev A function only the vault itself may call (the queued migration payout).
    error OnlyVault();
    /// @dev Less than PAYOUT_GAS left when a queued payout was to be tried, or less than 1,500,000 for a kind 1
    ///      payout (direct or queued).
    error LowGas();
    /// @dev A queued payout failed and the token also refuses a transfer of 0 from the vault to itself: it is paused,
    ///      or the vault is blacklisted. Nothing is set aside.
    error TokenRefusesAll();
}

/// @notice The new vault registered as migration target (spec 6.3, H7, M9). It MUST accept calls only from its
///         predecessor and pull exactly `amount` USDC with `transferFrom`, measuring the balance delta.
interface IUsdcVaultSuccessor {
    function depositFromMigration(uint256 amount, bytes32 creditsTo) external;
}
