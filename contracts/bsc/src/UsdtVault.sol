// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {SafeERC20} from "@openzeppelin/contracts/token/ERC20/utils/SafeERC20.sol";
import {EIP712} from "@openzeppelin/contracts/utils/cryptography/EIP712.sol";
import {ReentrancyGuard} from "@openzeppelin/contracts/utils/ReentrancyGuard.sol";
import {IUsdtVault} from "./interfaces/IUsdtVault.sol";
import {ECDSA} from "@openzeppelin/contracts/utils/cryptography/ECDSA.sol";
import {Founder, SignerSet, VaultHashes} from "./lib/VaultTypes.sol";

/// @notice Credits USDT vault on BSC (spec 6). No owner, no proxy, no admin function.
contract UsdtVault is IUsdtVault, EIP712, ReentrancyGuard {
    using SafeERC20 for IERC20;

    uint256 public constant MIN_SIGNERS_FOR_DEPOSIT = 3;
    uint256 public constant MAX_SIGNERS = 64;
    uint256 public constant MAX_CAP = 1_000_000e18;
    uint256 public constant FOUNDER_CAP = 20_000e18;
    uint256 public constant DELAY_THRESHOLD = 1_000e18;
    uint256 public constant CLAIM_DELAY = 24 hours;
    uint256 public constant CHANGE_DELAY = 7 days;
    uint256 public constant FOUNDER_REMOVAL_DELAY = 30 days;
    uint256 public constant WHITELIST_FALLBACK_AFTER = 30 days;
    uint256 public constant MIGRATION_FALLBACK = 30 days;
    uint256 public constant FULL_PAUSE_MAX = 72 hours;
    uint256 public constant PAUSE_COOLDOWN = 7 days;
    uint256 public constant UNFOUNDED_PAUSE_BAN = 30 days;
    uint256 public constant MAX_PAUSE_DEADLINE = 1 hours;
    uint256 public constant MIN_DEPOSIT_INITIAL = 5e18;
    uint256 public constant MIN_DEPOSIT_FLOOR = 1e18;
    uint256 public constant MIN_DEPOSIT_CEIL = 1_000e18;
    uint256 public constant REFUND_STIPEND = 50_000;
    uint256 internal constant UNIT = 1e10;

    uint256 public constant MAX_GAS_FEE = 0.001 ether;
    uint256 public constant MAX_GAS_POOL_TARGET = 1 ether;
    uint256 public constant MAX_REFUND_PER_TX = 0.01 ether;
    uint256 public constant MAX_REFUND_GAS_PRICE = 20 gwei;
    uint256 public constant MAX_REFUND_PER_HOUR = 0.05 ether;

    IERC20 public immutable usdt;
    bytes32 public immutable creditsContract;

    address[] internal _signers;
    mapping(address => bool) public isSigner;
    uint64 public signerNonce;
    mapping(address => bytes32) public nodeWalletOf;
    mapping(bytes32 => address) public signerOf;
    mapping(bytes32 => address) public bscWalletOf;
    mapping(bytes32 => uint64) public removedAt;

    address[] internal _founders;
    mapping(address => bool) public isFounder;
    bool public foundersFrozen;
    uint256 public foundersInSet;
    uint64 public foundersBelowTwoSince;

    address[] internal _whitelist;
    mapping(address => bool) public isWhitelisted;

    uint64 public nextDepositId;
    uint256 public userUsdt;
    uint256 public cap;
    uint256 public dailyCap;
    uint256 public minDeposit = MIN_DEPOSIT_INITIAL;

    bool public paused;
    bool public withdrawOnly;

    uint256 public gasPool;
    uint256 public gasFee = 0.0001 ether;
    uint256 public gasPoolTarget = 0.05 ether;
    uint256 public maxRefundPerTx = 0.002 ether;
    uint256 public maxRefundGasPrice = 3 gwei;
    uint256 public maxRefundPerHour = 0.01 ether;

    constructor(IERC20 usdt_, Founder[] memory founders_, uint256 cap_, uint256 dailyCap_, bytes32 creditsContract_)
        EIP712(VaultHashes.NAME, VaultHashes.VERSION)
    {
        uint256 n = founders_.length;
        if (n < MIN_SIGNERS_FOR_DEPOSIT || n > MAX_SIGNERS) revert BadFounders();
        usdt = usdt_;
        creditsContract = creditsContract_;
        for (uint256 i = 0; i < n; i++) {
            Founder memory f = founders_[i];
            if (f.signer == address(0) || f.nodeWallet == bytes32(0) || f.bscWallet == address(0)) {
                revert BadFounders();
            }
            if (i > 0 && f.signer <= founders_[i - 1].signer) revert BadFounders(); // sorted, no duplicate
            if (signerOf[f.nodeWallet] != address(0)) revert BadFounders(); // duplicate node wallet
            _signers.push(f.signer);
            isSigner[f.signer] = true;
            nodeWalletOf[f.signer] = f.nodeWallet;
            signerOf[f.nodeWallet] = f.signer;
            bscWalletOf[f.nodeWallet] = f.bscWallet;
            _founders.push(f.signer);
            isFounder[f.signer] = true;
            _whitelist.push(f.signer);
            isWhitelisted[f.signer] = true;
        }
        foundersInSet = n;
        if (
            cap_ > MAX_CAP || cap_ > FOUNDER_CAP || cap_ % UNIT != 0 || dailyCap_ % UNIT != 0 || dailyCap_ > cap_ / 5
        ) revert BadCapValues();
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

    /// @notice Cap applied to deposits. Pending cap values are applied by `_applyPending` (Task 9).
    function effectiveCap() public view returns (uint256) {
        return cap;
    }

    /// @notice Fee a depositor must send: `gasFee`, or 0 while the pool holds at least the target.
    function currentGasFee() public view returns (uint256) {
        return gasPool >= gasPoolTarget ? 0 : gasFee;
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
        if (msg.value < currentGasFee() || msg.value > gasFee) revert GasFeeOutOfRange();
        gasPool += msg.value;
        if (paused || withdrawOnly) revert DepositsClosed();
        if (_signers.length < MIN_SIGNERS_FOR_DEPOSIT) revert TooFewSigners();
        if (amount % UNIT != 0) revert BadAmount();
        if (amount < minDeposit) revert BelowMinDeposit();
        if (creditsTo == bytes32(0)) revert ZeroCreditsTo();
        if (userUsdt + amount > effectiveCap()) revert CapExceeded();

        id = nextDepositId++;
        userUsdt += amount;

        uint256 before = usdt.balanceOf(address(this));
        usdt.safeTransferFrom(msg.sender, address(this), amount);
        if (usdt.balanceOf(address(this)) - before != amount) revert TransferMismatch();

        emit Deposit(id, msg.sender, amount, creditsTo, maxCsPrice);
    }

    /// @dev Applies matured pending cap and whitelist values. Filled in Task 9.
    function _applyPending() internal {}

    // ----------------------------------------------------------- signatures

    /// @dev Checks 65-byte low-s signatures over the EIP-712 digest of `structHash`: strictly ascending
    ///      recovered signers, all in the current set. Returns how many are whitelisted and how many are founders.
    function _verifySigs(bytes32 structHash, bytes[] calldata sigs, uint256 required)
        internal
        view
        returns (uint256 whitelisted, uint256 founderSigs)
    {
        uint256 have = sigs.length;
        if (have < required) revert NotEnoughSignatures(have, required);
        if (have > _signers.length) revert TooManySignatures(have, _signers.length);
        bytes32 digest = _hashTypedDataV4(structHash);
        address prev;
        for (uint256 i = 0; i < have; i++) {
            bytes calldata sig = sigs[i];
            if (sig.length != 65) revert BadSignature(i);
            (address signer, ECDSA.RecoverError err,) =
                ECDSA.tryRecover(digest, uint8(sig[64]), bytes32(sig[0:32]), bytes32(sig[32:64]));
            if (err != ECDSA.RecoverError.NoError) revert BadSignature(i);
            if (signer <= prev) revert SignaturesNotSorted(i);
            if (!isSigner[signer]) revert NotSigner(signer);
            prev = signer;
            if (isWhitelisted[signer]) whitelisted++;
            if (isFounder[signer]) founderSigs++;
        }
    }

    // ------------------------------------------------------- signer updates

    function updateSigners(SignerSet calldata s, bytes[] calldata sigs) external nonReentrant {
        if (s.nonce != signerNonce + 1) revert BadNonce();
        _validateSet(s);
        _verifySigs(VaultHashes.hash(s), sigs, threshold());
        _applySet(s);
    }

    function _validateSet(SignerSet calldata s) internal view {
        uint256 n = s.signers.length;
        if (n == 0 || n > MAX_SIGNERS || s.nodeWallets.length != n || s.bscWallets.length != n) {
            revert BadSignerSet();
        }
        for (uint256 i = 0; i < n; i++) {
            address key = s.signers[i];
            bytes32 nw = s.nodeWallets[i];
            if (key == address(0) || nw == bytes32(0) || s.bscWallets[i] == address(0)) revert BadSignerSet();
            if (i > 0 && key <= s.signers[i - 1]) revert BadSignerSet(); // sorted, no duplicate
            for (uint256 j = 0; j < i; j++) {
                if (s.nodeWallets[j] == nw) revert BadSignerSet();
            }
        }
        for (uint256 i = 0; i < n; i++) {
            bytes32 bound = nodeWalletOf[s.signers[i]];
            if (bound != bytes32(0) && bound != s.nodeWallets[i]) revert KeyBoundElsewhere(s.signers[i]);
        }
        uint256 f = s.foundersToAdd.length;
        if (f > 0 && foundersFrozen) revert FoundersFrozen();
        for (uint256 i = 0; i < f; i++) {
            address cand = s.foundersToAdd[i];
            bool found;
            for (uint256 j = 0; j < n && !found; j++) {
                found = s.signers[j] == cand;
            }
            if (!found) revert FounderNotInSet(cand);
        }
    }

    function _applySet(SignerSet calldata s) internal {
        uint64 nowTs = uint64(block.timestamp);
        address[] memory old = _signers;
        for (uint256 i = 0; i < old.length; i++) {
            bytes32 nw = nodeWalletOf[old[i]];
            isSigner[old[i]] = false;
            signerOf[nw] = address(0);
            bscWalletOf[nw] = address(0);
            removedAt[nw] = nowTs;
        }
        delete _signers;
        uint256 founderCount;
        for (uint256 i = 0; i < s.signers.length; i++) {
            address key = s.signers[i];
            bytes32 nw = s.nodeWallets[i];
            nodeWalletOf[key] = nw;
            signerOf[nw] = key;
            bscWalletOf[nw] = s.bscWallets[i];
            removedAt[nw] = 0;
            isSigner[key] = true;
            _signers.push(key);
            if (isFounder[key]) founderCount++;
        }
        for (uint256 i = 0; i < s.foundersToAdd.length; i++) {
            address cand = s.foundersToAdd[i];
            if (!isFounder[cand]) {
                isFounder[cand] = true;
                _founders.push(cand);
                founderCount++;
            }
        }
        if (s.freezeFounders) foundersFrozen = true;
        foundersInSet = founderCount;
        signerNonce = s.nonce;
        _updateFoundersBelowTwo();
        emit SignersUpdated(s.nonce, s.signers);
    }

    function _updateFoundersBelowTwo() internal {
        if (foundersInSet < 2) {
            if (foundersBelowTwoSince == 0) foundersBelowTwoSince = uint64(block.timestamp);
        } else {
            foundersBelowTwoSince = 0;
        }
    }
}
