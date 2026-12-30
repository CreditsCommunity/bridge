// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {SafeERC20} from "@openzeppelin/contracts/token/ERC20/utils/SafeERC20.sol";
import {EIP712} from "@openzeppelin/contracts/utils/cryptography/EIP712.sol";
import {ReentrancyGuard} from "@openzeppelin/contracts/utils/ReentrancyGuard.sol";
import {IUsdcVault} from "./interfaces/IUsdcVault.sol";
import {
    Claim,
    Cap,
    Founder,
    SignerSet,
    FounderRemoval,
    FounderRemovalCancel,
    Whitelist,
    Pause,
    Unpause,
    GasParams,
    MinDeposit,
    Block,
    Migration,
    VaultHashes
} from "./lib/VaultTypes.sol";
import {HourlyWindow} from "./lib/HourlyWindow.sol";
import {VaultSigLib} from "./lib/VaultSigLib.sol";
import {GasPoolLib, GasPoolState} from "./lib/GasPoolLib.sol";
import {PauseLib, PauseState} from "./lib/PauseLib.sol";
import {MigrationLib} from "./lib/MigrationLib.sol";

/// @notice Credits USDC vault on Polygon PoS (spec 6). No owner, no proxy, no admin function.
contract UsdcVault is IUsdcVault, EIP712, ReentrancyGuard {
    using SafeERC20 for IERC20;
    using HourlyWindow for HourlyWindow.Window;

    uint256 public constant MIN_SIGNERS_FOR_DEPOSIT = 3;
    uint256 public constant MAX_SIGNERS = 64;
    uint64 public constant MAX_CS_PRICE = 1e12; // csUSDC units per CS, Credits Amt.MAX_PRICE (C-1)
    uint256 public constant MAX_CAP = 1_000_000e6;
    uint256 public constant FOUNDER_CAP = 20_000e6;
    uint256 public constant DELAY_THRESHOLD = 1_000e6;
    uint256 public constant CLAIM_DELAY = 24 hours;
    uint256 public constant CHANGE_DELAY = 7 days;
    uint256 public constant FOUNDER_REMOVAL_DELAY = 30 days;
    uint256 public constant WHITELIST_FALLBACK_AFTER = 30 days;
    uint256 public constant MIGRATION_FALLBACK = MigrationLib.MIGRATION_FALLBACK;
    uint256 public constant FULL_PAUSE_MAX = PauseLib.FULL_PAUSE_MAX;
    uint256 public constant PAUSE_COOLDOWN = PauseLib.PAUSE_COOLDOWN;
    uint256 public constant UNFOUNDED_PAUSE_BAN = PauseLib.UNFOUNDED_PAUSE_BAN;
    uint256 public constant MAX_PAUSE_DEADLINE = 1 hours;
    uint256 public constant MIN_DEPOSIT_INITIAL = 5e6;
    uint256 public constant MIN_DEPOSIT_FLOOR = 1e6;
    uint256 public constant MIN_DEPOSIT_CEIL = 1_000e6;
    uint256 public constant REFUND_STIPEND = GasPoolLib.REFUND_STIPEND;
    /// @dev Queue entries from `queueHead` searched for the oldest unlocked unpaid claim (F10).
    uint256 public constant RESERVE_SCAN = 16;
    /// @dev `unlockTime` of a queued claim set aside after a failed payout (spec 6.3): out of the FIFO order.
    uint64 internal constant SET_ASIDE = type(uint64).max;
    /// @dev Least gas left when a queued payout is tried: running out of gas is not taken for a refusal.
    uint256 public constant PAYOUT_GAS = 500_000;
    /// @dev The same for a kind 1 payout, direct or queued: its target is called with a fixed 1,000,000 gas
    ///      (MigrationLib), so a caller chooses neither the fallback nor a set-aside by the gas it sends.
    uint256 internal constant MIGRATION_GAS = 1_500_000;

    uint256 public constant MAX_GAS_FEE = GasPoolLib.MAX_GAS_FEE;
    uint256 public constant MAX_GAS_POOL_TARGET = GasPoolLib.MAX_GAS_POOL_TARGET;
    uint256 public constant MAX_REFUND_PER_TX = GasPoolLib.MAX_REFUND_PER_TX;
    uint256 public constant MAX_REFUND_GAS_PRICE = GasPoolLib.MAX_REFUND_GAS_PRICE;
    uint256 public constant MAX_REFUND_PER_HOUR = GasPoolLib.MAX_REFUND_PER_HOUR;

    IERC20 public immutable usdc;
    bytes32 public immutable creditsContract;

    address[] internal _signers;
    mapping(address => bool) public isSigner;
    uint64 public signerNonce;
    mapping(address => bytes32) public nodeWalletOf;
    mapping(bytes32 => address) public signerOf;
    mapping(bytes32 => address) public evmWalletOf;
    mapping(bytes32 => uint64) public removedAt;

    address[] internal _founders;
    mapping(address => bool) public isFounder;
    bool public foundersFrozen;
    uint256 public foundersInSet;
    uint64 public foundersBelowTwoSince;

    address[] internal _whitelist;
    mapping(address => bool) public isWhitelisted;
    address[] internal _pendingWhitelist;
    uint64 internal _pendingWhitelistAt; // 0 = none

    mapping(MsgKind => uint64) public nonces;
    mapping(address => uint64) internal _pendingRemoval; // 0 = none

    uint64 public nextDepositId;
    uint256 public userUsdc;
    uint256 public cap;
    uint256 public dailyCap;
    uint256 internal _pendingCap;
    uint64 internal _pendingCapAt; // 0 = none
    uint256 internal _pendingDailyCap;
    uint64 internal _pendingDailyCapAt; // 0 = none
    uint256 public minDeposit = MIN_DEPOSIT_INITIAL;

    bool public withdrawOnly;
    /// @dev `nextDepositId` when the vault was blocked (spec 8.10, H6).
    uint64 public blockedDepositId;
    /// @dev Migration target registered after the block and the time it becomes effective (spec 6.3, H7).
    address public migrationTarget;
    uint64 public migrationTime;

    /// @dev Pause state (spec 6.1, 8.9; D9, D16); logic in PauseLib.
    PauseState internal _ps;

    /// @dev Gas pool, its parameters, submitters and the refund bucket (D13, F6); logic in GasPoolLib.
    GasPoolState internal _gas;

    mapping(uint64 => bool) public claimed;
    HourlyWindow.Window internal _window;
    HourlyWindow.Window internal _undelayedWindow;
    mapping(uint256 => QueuedClaim) internal _queue;
    uint256 public queueHead;
    uint256 public queueTail;

    constructor(IERC20 usdc_, Founder[] memory founders_, uint256 cap_, uint256 dailyCap_, bytes32 creditsContract_)
        EIP712(VaultHashes.NAME, VaultHashes.VERSION)
    {
        uint256 n = founders_.length;
        if (n < MIN_SIGNERS_FOR_DEPOSIT || n > MAX_SIGNERS) revert BadFounders();
        usdc = usdc_;
        creditsContract = creditsContract_;
        for (uint256 i = 0; i < n; i++) {
            Founder memory f = founders_[i];
            if (f.signer == address(0) || f.nodeWallet == bytes32(0) || f.evmWallet == address(0)) {
                revert BadFounders();
            }
            if (i > 0 && f.signer <= founders_[i - 1].signer) revert BadFounders(); // sorted, no duplicate
            if (signerOf[f.nodeWallet] != address(0)) revert BadFounders(); // duplicate node wallet
            _signers.push(f.signer);
            isSigner[f.signer] = true;
            nodeWalletOf[f.signer] = f.nodeWallet;
            signerOf[f.nodeWallet] = f.signer;
            evmWalletOf[f.nodeWallet] = f.evmWallet;
            _gas.nodeWalletOfEvmWallet[f.evmWallet] = f.nodeWallet;
            _founders.push(f.signer);
            isFounder[f.signer] = true;
            _whitelist.push(f.signer);
            isWhitelisted[f.signer] = true;
        }
        foundersInSet = n;
        _gas.gasFee = 0.1 ether; // MAX_GAS_FEE: a vote can only lower it (D13, 2026-12-24)
        _gas.gasPoolTarget = 20 ether;
        _gas.maxRefundPerTx = 1 ether;
        _gas.maxRefundGasPrice = 500 gwei;
        _gas.maxRefundPerHour = 2.5 ether;
        if (cap_ > MAX_CAP || cap_ > FOUNDER_CAP || dailyCap_ > cap_ / 5) revert BadCapValues();
        cap = cap_;
        dailyCap = dailyCap_;
        _updateFoundersBelowTwo();
    }

    // ---------------------------------------------------------------- views

    function signers() external view returns (address[] memory) {
        return _signers;
    }

    function signerCount() public view returns (uint256) {
        return _signers.length;
    }

    function founders() external view returns (address[] memory) {
        return _founders;
    }

    function whitelist() external view returns (address[] memory) {
        return _whitelist;
    }

    function threshold() public view returns (uint256) {
        uint256 t = _signers.length / 2 + 1;
        if (t > 7) t = 7;
        return t < 2 ? 2 : t;
    }

    function unpauseThreshold() public view returns (uint256) {
        uint256 t = threshold();
        uint256 u = (2 * _signers.length + 2) / 3; // ceil(2n/3)
        return u > t ? u : t;
    }

    /// @notice Cap applied to deposits: `cap`, or at most FOUNDER_CAP while the founders alone reach the threshold (H4).
    function effectiveCap() public view returns (uint256) {
        uint256 c = cap;
        return (foundersInSet >= threshold() && c > FOUNDER_CAP) ? FOUNDER_CAP : c;
    }

    /// @notice Fee a depositor must send: `gasFee`, or 0 while the pool holds at least the target.
    function currentGasFee() public view returns (uint256) {
        return _gas.pool >= _gas.gasPoolTarget ? 0 : _gas.gasFee;
    }

    /// @notice Paused with the full level still running (D9, D16): small claims stop too.
    function isFullyPaused() public view returns (bool) {
        return _ps.paused && block.timestamp < _ps.fullPauseUntil;
    }

    /// @notice Signer keys that paused in the current episode, one per distinct node wallet, in order (empty when not
    ///         paused).
    function episodePausers() external view returns (address[] memory) {
        return _ps.episodePausers;
    }

    /// @notice Node wallets that paused in the current episode, in the order of `episodePausers()`.
    function episodePauserNodeWallets() external view returns (bytes32[] memory) {
        return _ps.episodeNodeWallets;
    }

    function paused() external view returns (bool) {
        return _ps.paused;
    }

    function pausedBy() external view returns (address) {
        return _ps.pausedBy;
    }

    function secondPauser() external view returns (address) {
        return _ps.secondPauser;
    }

    /// @notice The full level counts only while block.timestamp < fullPauseUntil.
    function fullPauseUntil() external view returns (uint64) {
        return _ps.fullPauseUntil;
    }

    function pauseNonces(address signer) external view returns (uint64) {
        return _ps.nonces[signer];
    }

    /// @notice Last pause of the relayer behind key `signer` (limits are per node wallet: see `lastPauseByNodeWallet`).
    function lastPauseBy(address signer) external view returns (uint64) {
        return _ps.lastPauseBy[nodeWalletOf[signer]];
    }

    /// @notice Unfounded-pause ban of the relayer behind key `signer` (per node wallet).
    function pauseBannedUntil(address signer) external view returns (uint64) {
        return _ps.bannedUntil[nodeWalletOf[signer]];
    }

    function lastPauseByNodeWallet(bytes32 nodeWallet) external view returns (uint64) {
        return _ps.lastPauseBy[nodeWallet];
    }

    function pauseBannedUntilNodeWallet(bytes32 nodeWallet) external view returns (uint64) {
        return _ps.bannedUntil[nodeWallet];
    }

    function domainSeparator() external view returns (bytes32) {
        return _domainSeparatorV4();
    }

    function hashTypedData(bytes32 structHash) external view returns (bytes32) {
        return _hashTypedDataV4(structHash);
    }

    // -------------------------------------------------------------- deposit

    function deposit(uint256 amount, bytes32 creditsTo, uint64 maxCsPrice)
        external
        payable
        nonReentrant
        returns (uint64 id)
    {
        _applyPending();
        if (msg.value < currentGasFee() || msg.value > _gas.gasFee) revert GasFeeOutOfRange();
        _gas.pool += msg.value;
        if (_ps.paused || withdrawOnly) revert DepositsClosed();
        if (_signers.length < MIN_SIGNERS_FOR_DEPOSIT) revert TooFewSigners();
        if (amount == 0) revert BadAmount();
        if (amount < minDeposit) revert BelowMinDeposit();
        if (creditsTo == bytes32(0)) revert ZeroCreditsTo();
        if (maxCsPrice > MAX_CS_PRICE) revert MaxPriceTooHigh(); // C-1
        if (userUsdc + amount > effectiveCap()) revert CapExceeded();

        id = nextDepositId++;
        userUsdc += amount;

        uint256 before = usdc.balanceOf(address(this));
        usdc.safeTransferFrom(msg.sender, address(this), amount);
        if (usdc.balanceOf(address(this)) - before != amount) revert TransferMismatch();

        emit Deposit(id, msg.sender, amount, creditsTo, maxCsPrice);
    }

    /// @dev Applies matured pending cap, dailyCap and whitelist values.
    function _applyPending() internal {
        uint64 capAt = _pendingCapAt;
        if (capAt != 0 && block.timestamp >= capAt) {
            uint256 pc = _pendingCap;
            // dropped when the founder rule applies now and the value is above it
            if (pc <= MAX_CAP && !(foundersInSet >= threshold() && pc > FOUNDER_CAP)) cap = pc;
            _pendingCap = 0;
            _pendingCapAt = 0;
        }
        uint64 dailyAt = _pendingDailyCapAt;
        if (dailyAt != 0 && block.timestamp >= dailyAt) {
            uint256 pd = _pendingDailyCap;
            uint256 limit = cap / 5;
            dailyCap = pd < limit ? pd : limit;
            _pendingDailyCap = 0;
            _pendingDailyCapAt = 0;
        }
        uint64 at = _pendingWhitelistAt;
        if (at != 0 && block.timestamp >= at) {
            _replaceWhitelist(_pendingWhitelist);
            delete _pendingWhitelist;
            _pendingWhitelistAt = 0;
        }
    }

    /// @notice Applies pending values whose delay has passed (also done at the start of state-changing calls).
    function pokePending() external {
        _applyPending();
    }

    function _useNonce(MsgKind kind, uint64 nonce) internal {
        if (nonce != nonces[kind] + 1) revert BadNonce();
        nonces[kind] = nonce;
    }

    // ----------------------------------------------------------- signatures

    /// @dev Checks 65-byte low-s signatures over the EIP-712 digest of `structHash`: strictly ascending
    ///      recovered signers, all in the current set. Returns how many are whitelisted and how many are founders.
    function _verifySigs(bytes32 structHash, bytes[] calldata sigs, uint256 required)
        internal
        view
        returns (uint256 whitelisted, uint256 founderSigs)
    {
        return VaultSigLib.verify(
            _hashTypedDataV4(structHash), sigs, required, _signers.length, isSigner, isWhitelisted, isFounder
        );
    }

    // ---------------------------------------------------------------- claims

    function windowTotal() external view returns (uint256) {
        return _window.total(block.timestamp);
    }

    function undelayedWindowTotal() external view returns (uint256) {
        return _undelayedWindow.total(block.timestamp);
    }

    function queued(uint256 index) external view returns (QueuedClaim memory) {
        return _queue[index];
    }

    /// @notice Pays a withdrawal burned on Credits, or queues it (spec 6.3). While fully paused: refused
    ///         (`FullyPaused`). While paused (D2, N2): paid only when it would be paid at once in normal mode and
    ///         is kind 0 below DELAY_THRESHOLD; otherwise `PausedClaimRefused`, with nothing marked or queued.
    ///         An eligible submitter is refunded, as one payment of the queue (spec 6.3 gas pool). `c.kind | 1` is 1
    ///         for both kinds: it is read from the claim so that the compiler does not make a second copy of the
    ///         refund for a literal 1, which would take the vault over the EIP-170 size limit.
    function claim(Claim calldata c, bytes[] calldata sigs)
        external
        nonReentrant
        refunded(c.kind | 1)
        returns (ClaimOutcome)
    {
        _applyPending();
        bool isPaused = _ps.paused;
        if (isPaused) {
            if (block.timestamp < _ps.fullPauseUntil) revert FullyPaused();
            if (c.kind != 0 || c.amount >= DELAY_THRESHOLD) revert PausedClaimRefused();
        }
        VaultSigLib.validateClaim(c, address(usdc));
        if (claimed[c.withdrawalId]) revert AlreadyClaimed();
        (uint256 wl,) = _verifySigs(VaultHashes.hash(c), sigs, threshold());
        uint256 w = _whitelistedSigners();
        bool wlMajority = w > 0 && wl >= w / 2 + 1;
        // H3: no whitelist majority above the undelayed allowance
        bool overUndelayed = !wlMajority && _undelayedWindow.total(block.timestamp) + c.amount > DELAY_THRESHOLD;
        // M4/F10: over the rolling daily cap, or would eat the oldest unlocked claim's room
        // while paused the queue cannot be paid, so its head reserves nothing against a small claim (D2, F1-2)
        uint256 reserve;
        if (!isPaused) (reserve,) = _reservedHead();
        bool overCap = _window.total(block.timestamp) + c.amount + reserve > dailyCap;
        if (isPaused && (overUndelayed || overCap)) revert PausedClaimRefused();
        claimed[c.withdrawalId] = true;

        if (overUndelayed) {
            _enqueue(c, true);
            return ClaimOutcome.Queued;
        }
        if (!wlMajority) _undelayedWindow.add(block.timestamp, c.amount);
        if (overCap) {
            _enqueue(c, false);
            return ClaimOutcome.Queued;
        }
        if (c.kind == 0) {
            _pay(c.withdrawalId, c.to, c.amount);
            return ClaimOutcome.Paid;
        }
        if (c.amount > userUsdc) revert InsufficientUserFunds();
        // the fields MigrationLib reads; a direct claim is first seen now
        QueuedClaim memory q;
        q.withdrawalId = c.withdrawalId;
        q.kind = 1;
        q.firstSeen = uint64(block.timestamp);
        q.to = c.to;
        q.fallbackTo = c.fallbackTo;
        q.amount = c.amount;
        q.creditsTo = c.creditsTo;
        // A failed migration payout (partial pull, refused fallback) is undone by its own frame and the claim is
        // queued: the 30-day fallback then counts from now (spec 6.3).
        if (_tryMigrate(DIRECT, q)) return ClaimOutcome.Paid;
        _enqueue(c, false);
        return ClaimOutcome.Queued;
    }

    /// @notice `executeQueuedFrom(queueHead, count)`.
    function executeQueued(uint256 count) external nonReentrant returns (uint256 paid) {
        uint256 gasAtEntry = gasleft();
        paid = _executeQueued(queueHead, count);
        if (paid != 0) _refund(gasAtEntry, paid);
    }

    /// @notice Pays queued claims in FIFO order, examining at most `count` entries from index `from` (spec 6.3,
    ///         F10), so that no entry has to be reached through those before it. Skips paid and locked entries, and
    ///         entries above `userUsdc` (invariant I1 already broken: they keep their place and reserve nothing).
    ///         The oldest unlocked unpaid entry among the first RESERVE_SCAN from `queueHead` reserves its amount,
    ///         as in `claim`, until the walk reaches it; then the first entry that does not fit the rolling daily
    ///         cap keeps its place and reserves its amount: a later entry is paid only if
    ///         `window + amount + reserve <= dailyCap`. An entry above `dailyCap` is paid only when the window is
    ///         empty and nothing is reserved. A failed payout (e.g. a blacklisted recipient) is undone, emits
    ///         `QueuedClaimFailed` and sets the entry aside (`unlockTime` = 2^64 - 1): it reserves nothing, a
    ///         walk skips it and `queueHead` passes it; it is tried again, under the same cap rule, only as the
    ///         entry `from` of a call or behind `queueHead`. One entry never makes the call revert, but a payout is
    ///         tried only with PAYOUT_GAS left (`LowGas` otherwise). When `from <= queueHead`, `queueHead` then
    ///         advances over the leading paid and set-aside entries among those examined. A call that paid at least one
    ///         entry refunds an eligible submitter (spec 6.3 gas pool).
    function executeQueuedFrom(uint256 from, uint256 count) external nonReentrant returns (uint256 paid) {
        uint256 gasAtEntry = gasleft();
        paid = _executeQueued(from, count);
        if (paid != 0) _refund(gasAtEntry, paid);
    }

    function _executeQueued(uint256 from, uint256 count) internal returns (uint256 paid) {
        _applyPending();
        if (_ps.paused) revert VaultPaused();
        uint256 end = queueTail;
        if (from < end && count < end - from) end = from + count;
        uint256 window = _window.total(block.timestamp);
        (uint256 reserve, uint256 reservedAt) = _reservedHead();
        uint256 head = queueHead;
        for (uint256 i = from; i < end; i++) {
            if (i == reservedAt) reserve = 0; // reached: it is paid or reserves below, as any entry
            QueuedClaim storage q = _queue[i];
            if (q.paid) continue;
            uint256 unlockTime = q.unlockTime;
            bool aside = unlockTime == SET_ASIDE;
            // set aside: tried again only where the call starts, or behind the head
            if (aside ? i != from && i >= head : unlockTime > block.timestamp) continue;
            uint256 amount = q.amount;
            if (amount > userUsdc) continue;
            bool fits = amount <= dailyCap ? window + amount + reserve <= dailyCap : window == 0 && reserve == 0;
            if (fits) {
                if (_tryPayQueued(i, q)) {
                    window += amount;
                    paid++;
                }
            } else if (reserve == 0 && !aside) {
                reserve = amount;
            }
        }
        // Written after the transfers above; safe because every function that reads or moves the queue or
        // USDC is nonReentrant, and the token is native USDC.
        if (from <= head) {
            uint256 h = head;
            while (h < end && (_queue[h].paid || _queue[h].unlockTime == SET_ASIDE)) h++;
            if (h != head) queueHead = h;
        }
    }

    /// @dev W of spec 6.3: whitelisted keys that are in the current signer set.
    function _whitelistedSigners() internal view returns (uint256 w) {
        uint256 len = _whitelist.length;
        for (uint256 i = 0; i < len; i++) {
            if (isSigner[_whitelist[i]]) w++;
        }
    }

    /// @dev Pays a kind 0 claim: effects (user funds, rolling window) before the transfer.
    function _pay(uint64 withdrawalId, address to, uint256 amount) internal {
        _spend(amount);
        emit Claimed(withdrawalId, 0, to, amount);
        usdc.safeTransfer(to, amount);
    }

    function _spend(uint256 amount) internal {
        if (amount > userUsdc) revert InsufficientUserFunds();
        userUsdc -= amount;
        _window.add(block.timestamp, amount);
    }

    /// @dev `index` of `payMigration` for a direct claim (not in the queue).
    uint256 internal constant DIRECT = type(uint256).max;

    /// @notice Internal step of `claim` and `executeQueued`, callable only by the vault itself: pays the kind 1 claim
    ///         `q` (the queued entry `index`, or a direct claim with `index` = type(uint256).max) in its own call
    ///         frame, so that any failure (partial pull, refused fallback) reverts all of its effects, including a
    ///         partial pull, while the caller goes on.
    function payMigration(uint256 index, QueuedClaim calldata q) external {
        if (msg.sender != address(this)) revert OnlyVault();
        if (index != DIRECT) {
            _queue[index].paid = true;
            emit QueuedClaimPaid(index, q.withdrawalId);
        }
        // effects, then MigrationLib (Decision 15): to the migration target, or to the fallback; reverts on a
        // partial pull
        _spend(q.amount);
        MigrationLib.pay(usdc, migrationTarget, migrationTime, q);
    }

    /// @dev `payMigration` in its own frame: false when it reverted, with all of its effects undone.
    function _tryMigrate(uint256 index, QueuedClaim memory q) internal returns (bool) {
        if (gasleft() < MIGRATION_GAS) revert LowGas();
        try this.payMigration(index, q) {
            return true;
        } catch {
            return false;
        }
    }

    /// @dev Pays a queued entry without reverting on a refused transfer: effects first, then the transfer; on
    ///      failure the effects are undone exactly, the entry is set aside and `QueuedClaimFailed` is emitted, unless
    ///      the token refuses every transfer of the vault (`TokenRefusesAll`: the call reverts). A kind 1 entry is
    ///      paid by a call to `payMigration`, whose revert undoes its effects.
    function _tryPayQueued(uint256 index, QueuedClaim storage q) internal returns (bool ok) {
        // a caller cannot have a good entry set aside by sending too little gas for its payout
        if (gasleft() < PAYOUT_GAS) revert LowGas();
        if (q.kind != 0) {
            if (_tryMigrate(index, q)) return true;
            _setAside(index, q);
            return false;
        }
        uint256 amount = q.amount;
        address to = q.to;
        q.paid = true;
        userUsdc -= amount;
        _window.add(block.timestamp, amount);
        (bool success, bytes memory ret) = address(usdc).call(abi.encodeCall(IERC20.transfer, (to, amount)));
        // as OZ 5.2 trySafeTransfer: no return data only from a contract, else a single word equal to 1
        ok = success
            && (ret.length == 0 ? address(usdc).code.length > 0 : ret.length >= 32 && abi.decode(ret, (uint256)) == 1);
        if (ok) {
            emit QueuedClaimPaid(index, q.withdrawalId);
            emit Claimed(q.withdrawalId, q.kind, to, amount);
        } else {
            q.paid = false;
            userUsdc += amount;
            _window.sub(block.timestamp, amount);
            _setAside(index, q);
        }
    }

    /// @dev Sets aside a queued entry whose payout failed, of either kind. The failure must be about this entry: when
    ///      the token refuses even a transfer of 0 from the vault to itself (all transfers paused, the vault
    ///      blacklisted, or no gas left) the call reverts `TokenRefusesAll` and nothing is set aside.
    function _setAside(uint256 index, QueuedClaim storage q) internal {
        (bool any,) = address(usdc).call(abi.encodeCall(IERC20.transfer, (address(this), 0)));
        if (!any) revert TokenRefusesAll();
        q.unlockTime = SET_ASIDE;
        emit QueuedClaimFailed(index, q.withdrawalId);
    }

    function _enqueue(Claim calldata c, bool delayed) internal {
        uint256 index = queueTail++;
        uint64 unlockTime = uint64(delayed ? block.timestamp + CLAIM_DELAY : block.timestamp);
        _queue[index] = QueuedClaim({
            withdrawalId: c.withdrawalId,
            kind: c.kind,
            delayed: delayed,
            paid: false,
            unlockTime: unlockTime,
            firstSeen: uint64(block.timestamp),
            to: c.to,
            fallbackTo: c.fallbackTo,
            amount: c.amount,
            creditsTo: c.creditsTo
        });
        emit ClaimQueued(c.withdrawalId, index, unlockTime, delayed);
    }

    /// @dev Amount and index of the oldest unlocked unpaid queued claim within `userUsdc` among the first
    ///      RESERVE_SCAN from the head, else 0 and 2^256 - 1 (F10). An entry set aside is locked for ever here.
    function _reservedHead() internal view returns (uint256, uint256) {
        uint256 end = queueHead + RESERVE_SCAN;
        if (end > queueTail) end = queueTail;
        for (uint256 i = queueHead; i < end; i++) {
            QueuedClaim storage q = _queue[i];
            // an entry above userUsdc (I1 already broken) reserves nothing, as in executeQueued
            if (!q.paid && q.unlockTime <= block.timestamp && q.amount <= userUsdc) return (q.amount, i);
        }
        return (0, type(uint256).max);
    }

    // ------------------------------------------------------- signer updates

    /// @notice A majority of the current signers (not `threshold()`, which is 7 from 14 signers: C-3 of the final review).
    function updateSigners(SignerSet calldata s, bytes[] calldata sigs) external nonReentrant refunded(0) {
        _applyPending();
        if (s.nonce != signerNonce + 1) revert BadNonce();
        _validateSet(s);
        _verifySigs(VaultHashes.hash(s), sigs, _signers.length / 2 + 1); // C-3: a majority, not T
        _applySet(s);
    }

    function _validateSet(SignerSet calldata s) internal view {
        VaultSigLib.validateSet(s, nodeWalletOf, foundersFrozen);
    }

    function _applySet(SignerSet calldata s) internal {
        foundersInSet = VaultSigLib.applySet(
            s,
            _signers,
            _founders,
            isSigner,
            isFounder,
            nodeWalletOf,
            signerOf,
            evmWalletOf,
            removedAt,
            _gas.nodeWalletOfEvmWallet
        );
        if (s.freezeFounders) foundersFrozen = true;
        signerNonce = s.nonce;
        _updateFoundersBelowTwo();
    }

    function _updateFoundersBelowTwo() internal {
        if (foundersInSet < 2) {
            if (foundersBelowTwoSince == 0) foundersBelowTwoSince = uint64(block.timestamp);
        } else {
            foundersBelowTwoSince = 0;
        }
    }

    // ------------------------------------------------------------- founders

    function pendingFounderRemoval(address founder) external view returns (uint64 effectiveAt) {
        return _pendingRemoval[founder];
    }

    /// @notice One signature of the founder itself: removed at once. Otherwise `threshold()` signatures:
    ///         removed after FOUNDER_REMOVAL_DELAY unless cancelled.
    function requestFounderRemoval(FounderRemoval calldata r, bytes[] calldata sigs) external nonReentrant refunded(0) {
        _applyPending();
        _useNonce(MsgKind.FounderRemoval, r.nonce);
        if (!isFounder[r.founder]) revert NotFounder(r.founder);
        bytes32 structHash = VaultHashes.hash(r);
        if (sigs.length == 1 && _recoverOrZero(structHash, sigs[0]) == r.founder) {
            _verifySigs(structHash, sigs, 1); // the founder must be a current signer
            _removeFounder(r.founder);
            return;
        }
        _verifySigs(structHash, sigs, threshold());
        uint64 effectiveAt = uint64(block.timestamp + FOUNDER_REMOVAL_DELAY);
        _pendingRemoval[r.founder] = effectiveAt;
        emit FounderRemovalRequested(r.founder, effectiveAt);
    }

    /// @notice A majority of the founders in the set cancels a pending threshold removal.
    function cancelFounderRemoval(FounderRemovalCancel calldata c, bytes[] calldata sigs)
        external
        nonReentrant
        refunded(0)
    {
        _applyPending();
        _useNonce(MsgKind.FounderRemovalCancel, c.nonce);
        if (_pendingRemoval[c.founder] == 0) revert RemovalNotPending();
        uint256 required = foundersInSet / 2 + 1;
        (, uint256 founderSigs) = _verifySigs(VaultHashes.hash(c), sigs, required);
        if (founderSigs < required) revert NotEnoughSignatures(founderSigs, required);
        delete _pendingRemoval[c.founder];
        emit FounderRemovalCancelled(c.founder);
    }

    function finalizeFounderRemoval(address founder) external {
        _applyPending();
        uint64 at = _pendingRemoval[founder];
        if (at == 0) revert RemovalNotPending();
        if (block.timestamp < at) revert RemovalNotMature();
        _removeFounder(founder);
    }

    function _removeFounder(address founder) internal {
        isFounder[founder] = false;
        uint256 len = _founders.length;
        for (uint256 i = 0; i < len; i++) {
            if (_founders[i] == founder) {
                _founders[i] = _founders[len - 1];
                _founders.pop();
                break;
            }
        }
        if (isSigner[founder]) foundersInSet--;
        delete _pendingRemoval[founder];
        _updateFoundersBelowTwo();
        emit FounderRemoved(founder);
    }

    function _recoverOrZero(bytes32 structHash, bytes calldata sig) internal view returns (address) {
        return VaultSigLib.recoverOrZero(_hashTypedDataV4(structHash), sig);
    }

    // ---------------------------------------------------------------- pause

    /// @notice One signer's `Pause` signature, submitted by anyone (spec 6.3, 8.9). The first pause opens an
    ///         episode (single level, D2). A later pause by a signer distinct from all earlier pausers of the episode
    ///         sets or renews the full level until now + FULL_PAUSE_MAX (D9, D16). Limits: `deadline` within
    ///         [now, now + MAX_PAUSE_DEADLINE] (L6); one pause per relayer per episode; PAUSE_COOLDOWN since the
    ///         relayer's last pause and no unfounded-pause ban (H2, C1). "Signer" and "relayer" here are the signer's
    ///         node wallet (`nodeWalletOf`), not its key, so a key rotation does not reset any of these limits.
    function pause(Pause calldata p, bytes calldata sig) external nonReentrant refunded(0) {
        _applyPending();
        if (p.deadline < block.timestamp || p.deadline > block.timestamp + MAX_PAUSE_DEADLINE) revert PauseDeadline();
        address signer = _recoverSigner(VaultHashes.hash(p), sig);
        PauseLib.pause(_ps, signer, nodeWalletOf[signer], p.nonce);
    }

    /// @notice `unpauseThreshold()` signatures clear both levels. `unfounded` bans every pausing node wallet of the
    ///         episode from pausing for UNFOUNDED_PAUSE_BAN (H2, D9).
    function unpause(Unpause calldata u, bytes[] calldata sigs) external nonReentrant refunded(0) {
        _applyPending();
        if (!_ps.paused) revert NotPaused();
        _useNonce(MsgKind.Unpause, u.nonce);
        _verifySigs(VaultHashes.hash(u), sigs, unpauseThreshold());
        PauseLib.unpause(_ps, u.nonce, u.unfounded);
    }

    /// @dev One 65-byte low-s signature over the EIP-712 digest of `structHash`, from a current signer.
    function _recoverSigner(bytes32 structHash, bytes calldata sig) internal view returns (address signer) {
        signer = _recoverOrZero(structHash, sig);
        if (signer == address(0)) revert BadSignature(0);
        if (!isSigner[signer]) revert NotSigner(signer);
    }

    // ------------------------------------------------------------------ cap

    function pendingCap() external view returns (uint256 value, uint64 effectiveAt) {
        return (_pendingCap, _pendingCapAt);
    }

    function pendingDailyCap() external view returns (uint256 value, uint64 effectiveAt) {
        return (_pendingDailyCap, _pendingDailyCapAt);
    }

    /// @notice `threshold()` signatures (Decision 18, D20). Decreases apply at once, increases after CHANGE_DELAY;
    ///         at most x2 the currently applied value. A new call clears both pending values. Lowering below
    ///         `userUsdc` only blocks deposits.
    function setCap(Cap calldata c, bytes[] calldata sigs) external nonReentrant refunded(0) {
        _applyPending();
        _useNonce(MsgKind.Cap, c.nonce);
        _verifySigs(VaultHashes.hash(c), sigs, threshold());
        if (c.cap == 0 || c.dailyCap == 0) revert CapRule(1);
        if (c.dailyCap > c.cap / 5) revert CapRule(2);
        if (c.cap > MAX_CAP) revert CapRule(3);
        if (foundersInSet >= threshold() && c.cap > FOUNDER_CAP) revert CapRule(4);
        uint256 curCap = cap;
        uint256 curDaily = dailyCap;
        if (c.cap > 2 * curCap || c.dailyCap > 2 * curDaily) revert CapRule(5);

        delete _pendingCap;
        delete _pendingCapAt;
        delete _pendingDailyCap;
        delete _pendingDailyCapAt;
        uint64 effectiveAt = uint64(block.timestamp);
        uint64 later = uint64(block.timestamp + CHANGE_DELAY);
        if (c.cap > curCap) {
            _pendingCap = c.cap;
            _pendingCapAt = later;
            effectiveAt = later;
        } else {
            cap = c.cap;
        }
        if (c.dailyCap > curDaily) {
            _pendingDailyCap = c.dailyCap;
            _pendingDailyCapAt = later;
            effectiveAt = later;
        } else {
            dailyCap = c.dailyCap;
        }
        emit CapSet(c.nonce, c.cap, c.dailyCap, effectiveAt);
    }

    // ------------------------------------------------------------ whitelist

    function pendingWhitelist() external view returns (address[] memory list, uint64 effectiveAt) {
        return (_pendingWhitelist, _pendingWhitelistAt);
    }

    /// @notice Normal mode: a majority of the founders in the set, at once. Fallback mode (fewer than 2 founders
    ///         for WHITELIST_FALLBACK_AFTER): more than half of all signers, effective after CHANGE_DELAY.
    function setWhitelist(Whitelist calldata w, bytes[] calldata sigs) external nonReentrant refunded(0) {
        _applyPending();
        _useNonce(MsgKind.Whitelist, w.nonce);
        uint256 len = w.whitelist.length;
        if (len > MAX_SIGNERS) revert BadWhitelist();
        address prev;
        for (uint256 i = 0; i < len; i++) {
            address a = w.whitelist[i];
            if (a <= prev) revert BadWhitelist(); // zero, unsorted or duplicate
            prev = a;
        }
        bytes32 structHash = VaultHashes.hash(w);
        uint64 since = foundersBelowTwoSince;
        if (since != 0 && block.timestamp >= since + WHITELIST_FALLBACK_AFTER) {
            _verifySigs(structHash, sigs, _signers.length / 2 + 1);
            uint64 effectiveAt = uint64(block.timestamp + CHANGE_DELAY);
            _pendingWhitelist = w.whitelist;
            _pendingWhitelistAt = effectiveAt;
            emit WhitelistSet(w.nonce, effectiveAt);
        } else {
            uint256 required = foundersInSet / 2 + 1;
            (, uint256 founderSigs) = _verifySigs(structHash, sigs, required);
            if (founderSigs < required) revert NotEnoughSignatures(founderSigs, required);
            delete _pendingWhitelist; // a later normal change supersedes a pending fallback one
            _pendingWhitelistAt = 0;
            _replaceWhitelist(w.whitelist);
            emit WhitelistSet(w.nonce, uint64(block.timestamp));
        }
    }

    function _replaceWhitelist(address[] memory list) internal {
        uint256 oldLen = _whitelist.length;
        for (uint256 i = 0; i < oldLen; i++) {
            isWhitelisted[_whitelist[i]] = false;
        }
        delete _whitelist;
        for (uint256 i = 0; i < list.length; i++) {
            _whitelist.push(list[i]);
            isWhitelisted[list[i]] = true;
        }
    }

    // ------------------------------------------------------------ gas pool

    /// @dev Refunds an eligible submitter at the end of the call (spec 6.3 gas pool, D13, F6). Inside `nonReentrant`.
    ///      `payments`: 0 for a signed update; 1 for a claim, a withdrawal, whose refund GasPoolLib limits further.
    modifier refunded(uint256 payments) {
        uint256 g0 = gasleft();
        _;
        _refund(g0, payments);
    }

    /// @dev Gas measured here, before the refund; the rest in GasPoolLib.refund. A queue walk calls this itself,
    ///      with the entries it paid, and not at all when it paid none. A withdrawal is credited the calldata of its
    ///      canonical encoding at most: a contract submitter adds bytes to an internal call at almost no cost.
    ///      Canonical: executeQueued 36, executeQueuedFrom 68, claim 260 + 160 x sigs.length, the length read where
    ///      the decoder read it (the offset word after the six of `Claim`); every one of them was verified.
    function _refund(uint256 g0, uint256 payments) internal {
        uint256 size = msg.data.length;
        if (payments != 0) {
            uint256 canonical = msg.sig == this.executeQueued.selector ? 36 : 68;
            if (msg.sig == this.claim.selector) {
                assembly ("memory-safe") {
                    canonical := add(260, mul(160, calldataload(add(4, calldataload(196)))))
                }
            }
            if (size > canonical) size = canonical;
        }
        GasPoolLib.refund(_gas, g0 - gasleft() + 21_000 + 16 * size, payments);
    }

    function gasPool() external view returns (uint256) {
        return _gas.pool;
    }

    function gasFee() external view returns (uint256) {
        return _gas.gasFee;
    }

    function gasPoolTarget() external view returns (uint256) {
        return _gas.gasPoolTarget;
    }

    function maxRefundPerTx() external view returns (uint256) {
        return _gas.maxRefundPerTx;
    }

    function maxRefundGasPrice() external view returns (uint256) {
        return _gas.maxRefundGasPrice;
    }

    function maxRefundPerHour() external view returns (uint256) {
        return _gas.maxRefundPerHour;
    }

    /// @notice Submitter account => the Polygon wallet that registered it (F6).
    function submitterOf(address account) external view returns (address wallet) {
        return _gas.submitterOf[account];
    }

    /// @notice Refunds paid in the current hour.
    function refundedWindow() external view returns (uint256) {
        return GasPoolLib.refundedWindow(_gas);
    }

    /// @notice `account` is the Polygon wallet of a node wallet in the current signer set, or the submitter such a
    ///         wallet registered.
    function isRefundEligible(address account) external view returns (bool) {
        return GasPoolLib.isEligible(_gas, account);
    }

    /// @notice The caller, the Polygon wallet of a node wallet in the current signer set, registers `account` as its
    ///         submitter, replacing its previous one (F6). Not refunded.
    function setSubmitter(address account) external {
        _applyPending();
        GasPoolLib.setSubmitter(_gas, account);
    }

    /// @notice `threshold()` signatures, applied at once, within the hard caps (D13).
    function setGasParams(GasParams calldata g, bytes[] calldata sigs) external nonReentrant refunded(0) {
        _applyPending();
        _useNonce(MsgKind.GasParams, g.nonce);
        _verifySigs(VaultHashes.hash(g), sigs, threshold());
        GasPoolLib.setParams(_gas, g);
    }

    // ---------------------------------------------------- block and migration

    /// @notice The spec's `block` (spec 6.3, 8.10): `threshold()` signatures set `withdrawOnly` forever and record
    ///         `blockedDepositId = nextDepositId`. Claims, pause, unpause and cap changes keep working.
    function permanentBlock(Block calldata b, bytes[] calldata sigs) external nonReentrant refunded(0) {
        _applyPending();
        if (withdrawOnly) revert AlreadyBlocked();
        _useNonce(MsgKind.Block, b.nonce);
        _verifySigs(VaultHashes.hash(b), sigs, threshold());
        withdrawOnly = true;
        uint64 id = nextDepositId;
        blockedDepositId = id;
        emit VaultBlocked(id);
    }

    /// @notice `threshold()` signatures, only while `withdrawOnly`; `target` a contract other than the vault;
    ///         effective after CHANGE_DELAY. A later call replaces the target with a new delay.
    function setMigration(Migration calldata m, bytes[] calldata sigs) external nonReentrant refunded(0) {
        _applyPending();
        if (!withdrawOnly) revert NotWithdrawOnly();
        _useNonce(MsgKind.Migration, m.nonce);
        address target = m.target;
        if (target.code.length == 0 || target == address(this)) revert BadMigrationTarget();
        _verifySigs(VaultHashes.hash(m), sigs, threshold());
        uint64 effectiveAt = uint64(block.timestamp + CHANGE_DELAY);
        migrationTarget = target;
        migrationTime = effectiveAt;
        emit MigrationSet(target, effectiveAt);
    }

    /// @notice `threshold()` signatures after the two-thirds vote on Credits, applied at once (D22).
    function setMinDeposit(MinDeposit calldata m, bytes[] calldata sigs) external nonReentrant refunded(0) {
        _applyPending();
        _useNonce(MsgKind.MinDeposit, m.nonce);
        if (m.amount < MIN_DEPOSIT_FLOOR || m.amount > MIN_DEPOSIT_CEIL) revert BadAmount();
        _verifySigs(VaultHashes.hash(m), sigs, threshold());
        minDeposit = m.amount;
        emit MinDepositSet(m.amount);
    }
}
