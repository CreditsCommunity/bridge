// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Vm} from "forge-std/Vm.sol";
import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {VaultTestBase} from "../utils/VaultTestBase.sol";
import {UsdcVaultHarness} from "../utils/UsdcVaultHarness.sol";
import {MockUsdc} from "../../src/mocks/MockUsdc.sol";
import {IUsdcVault} from "../../src/interfaces/IUsdcVault.sol";
import {
    Claim,
    Cap,
    SignerSet,
    FounderRemoval,
    Pause,
    Unpause,
    Whitelist,
    Block,
    Migration,
    GasParams,
    VaultHashes
} from "../../src/lib/VaultTypes.sol";
import {MockSuccessorVault} from "../mocks/MockSuccessorVault.sol";
import {PartialSuccessor} from "../mocks/PartialSuccessor.sol";
import {RevertingSuccessor} from "../mocks/RevertingSuccessor.sol";
import {RevertingSubmitter} from "../mocks/RevertingSubmitter.sol";

/// @notice Invariant handler for `UsdcVault` with a model of the Credits side (spec 10). Credits is reduced to the
///         csUSDC supply (`modelSupply`: minted at once on every vault deposit, burned by `burn`) and the list of
///         burned withdrawals, each claimable on the vault with its recorded data. Every action bounds its inputs and
///         wraps vault calls in `try`, so the campaign never reverts; refused calls are counted in `fails`.
///         Payouts are read from the vault's `Claimed` events (one event per payout on every path: kind 0 direct
///         and queued, kind 1 to the target or to the fallback), never from `MigratedToTarget` /
///         `MigrationFallbackPaid` as well, which would count kind 1 payouts twice.
///         Time is kept in the ghost clock `now_`: with via-IR, `block.timestamp` read here can be stale after
///         `vm.warp`.
contract VaultHandler is VaultTestBase {
    uint256 internal constant NR = 10; // relayer pool R1..R10, each with two keys (pkOf, altPkOf)
    uint256 internal constant T0 = 1_000 hours;
    uint256 internal constant POOL0 = 25.3 ether; // just above half the target, the reserve of I20

    struct W {
        uint256 amount;
        uint8 kind;
        address user; // kind 0 recipient, kind 1 fallback
        address claimTo; // `to` of the accepted claim (kind 1: the target or another contract)
        bool submitted; // accepted by `claim` (paid or queued)
        bool paid;
        uint256 acceptedAt; // ghost time of acceptance (= the vault's `firstSeen`)
        bool toEffectiveTarget; // kind 1: `to` was the registered target, already effective, at acceptance
    }

    W[] internal _ws;
    uint256[] internal _delayedAt; // queue indices of the claims that wait 24 hours (spec 6.3, H3)
    mapping(uint256 => uint256) internal _delayedSince; // index => ghost time of acceptance
    mapping(uint256 => bool) internal _delayedDone;
    address[4] internal _users;
    mapping(address => uint256) internal _pkByAddr;
    mapping(address => uint256) internal _rByAddr;
    mapping(address => bool) internal _isUser;

    MockSuccessorVault public good;
    PartialSuccessor public partialTarget;
    RevertingSuccessor public revertingTarget;
    RevertingSubmitter public refuser; // a submitter contract that refuses POL

    uint256 public now_;

    // ------------------------------------------------------------- ghosts
    uint256 public ghostDeposited;
    uint256 public ghostPaidOut;
    uint256 public modelSupply;
    uint256 public unpaidNet;
    uint256 public ghostPolIn;
    uint256 public ghostRefunded;
    uint256 public maxRefundSeen;
    uint256 public foundersAtFreeze;
    mapping(address => bool) public founderAtFreeze;
    mapping(bytes32 => bool) public everInSet; // node wallet => has been in a signer set

    // cap model (I17): the applied values last seen and the pending increases requested through setCap
    uint256 public appliedCap;
    uint256 public appliedDaily;
    uint256 public capIncreaseValue;
    uint256 public capIncreaseRequestedAt; // 0 = none
    uint256 public dailyIncreaseValue;
    uint256 public dailyIncreaseRequestedAt; // 0 = none

    bool public violationCapTooEarly; // an applied increase without a matured request of that value
    bool public violationCapRule; // an accepted setCap above x2 of the applied value
    bool public violationPayout; // I3: a payout of an unknown, already paid or different withdrawal
    bool public violationPaused; // a payout while paused other than a small kind 0 claim outside the full level
    bool public violationDeposit; // a deposit accepted while closed or above the effective cap
    bool public violationDelay; // a delayed entry paid before its 24 hours
    bool public violationRefund; // a refund to a non-eligible sender or above the limits in force
    string public violationNote;

    // refund context, set by `refundedUpdate` before its call
    address internal _ctxSender;
    bool internal _ctxEligible; // from the handler's own model, never from the vault's views
    bool internal _ctxCallOk; // the refunded call succeeded
    uint256 internal _ctxRefunds; // Refunded events seen in this step
    uint256 internal _ctxRefundedOk; // POL refunded (ok) in this step
    uint64 internal _ctxQueuedPaidId; // withdrawal id + 1 of the last QueuedClaimPaid in this step

    // independent refund model (I20): current set, submitters, gas params and the hourly bucket
    mapping(uint256 => bool) internal _inSet; // relayer r => its node wallet is in the current set
    address[11] internal _walletOf; // r => Polygon wallet evmWalletOfR(r)
    mapping(address => address) internal _subOwner; // submitter account => wallet that registered it
    mapping(address => address) internal _subOfWallet; // wallet => its current submitter
    uint256 internal _gMaxPerTx = 1 ether;
    uint256 internal _gPerHour = 2.5 ether;
    uint256 internal _gRefundHour; // now_ / 1 hours of `_gRefundInHour`
    uint256 internal _gRefundInHour;
    address internal _stranger;
    bool internal _ctxPaused;
    bool internal _ctxFull;
    bool internal _ctxWithdrawal; // the refunded call is a claim or a queue walk, not a signed update
    uint256 internal _ctxPayments; // 1 for a claim; for a walk, the queued entries it paid
    bool internal _ctxClaim;
    uint256 internal _gTarget = 50 ether;

    // ------------------------------------------------------------- stats
    mapping(bytes32 => uint256) public calls;
    mapping(bytes32 => uint256) public oks;
    mapping(bytes32 => uint256) public events_;
    mapping(bytes4 => uint256) public claimErrors; // revert selector of refused claims

    /// @param mode 0: open vault. 1 and 2: end of life, i.e. blocked with deposits made and a migration target
    ///        registered (effective after 7 days): the well-behaved successor (1), so that sequences reach payouts
    ///        to the target, or the partially pulling one (2), so that direct kind 1 claims to the target fail, are
    ///        queued, and reach the 30-day fallback (MIGRATION_FALLBACK).
    constructor(uint8 mode) {
        vm.warp(T0);
        now_ = T0;
        _setupSeven(); // founders R1..R3, signers R1..R7, cap 10,000, dailyCap 2,000
        for (uint256 r = 1; r <= NR; r++) {
            _pkByAddr[keyOf(r)] = pkOf(r);
            _pkByAddr[altKeyOf(r)] = altPkOf(r);
            _rByAddr[keyOf(r)] = r;
            _rByAddr[altKeyOf(r)] = r;
        }
        for (uint256 r = 1; r <= 7; r++) {
            everInSet[nodeWalletOfR(r)] = true;
            _inSet[r] = true;
        }
        for (uint256 r = 1; r <= NR; r++) {
            _walletOf[r] = evmWalletOfR(r);
        }
        _stranger = makeAddr("stranger");
        for (uint256 i = 0; i < 4; i++) {
            _users[i] = makeAddr(string.concat("user", vm.toString(i)));
            _isUser[_users[i]] = true;
        }
        good = new MockSuccessorVault(usdc, address(vault));
        partialTarget = new PartialSuccessor(usdc);
        revertingTarget = new RevertingSuccessor();
        refuser = new RevertingSubmitter();
        // POL in the pool, so that refunds reach their caps (counted as POL in)
        vm.deal(address(vault), POOL0);
        vault.h_setGasPool(POOL0);
        ghostPolIn = POOL0;
        if (mode != 0) {
            for (uint256 i = 0; i < 4; i++) {
                uint256 fee = vault.currentGasFee();
                _deposit(_users[i], 2_000 * USDC);
                ghostDeposited += 2_000 * USDC;
                modelSupply += 2_000 * USDC;
                ghostPolIn += fee;
            }
            Block memory b = Block(1);
            vault.permanentBlock(b, _sigsBy(VaultHashes.hash(b), _pick(0, vault.threshold(), true)));
            Migration memory m = Migration(1, mode == 2 ? address(partialTarget) : address(good));
            vault.setMigration(m, _sigsBy(VaultHashes.hash(m), _pick(0, vault.threshold(), true)));
        }
        appliedCap = vault.cap();
        appliedDaily = vault.dailyCap();
    }

    // ------------------------------------------------------------- views for the invariants

    function v() external view returns (UsdcVaultHarness) {
        return vault;
    }

    function token() external view returns (MockUsdc) {
        return usdc;
    }

    function nodeWalletOfRelayer(uint256 r) external pure returns (bytes32) {
        return nodeWalletOfR(r);
    }

    function relayers() external pure returns (uint256) {
        return NR;
    }

    function withdrawals() external view returns (uint256) {
        return _ws.length;
    }

    // ------------------------------------------------------------- step bookkeeping

    modifier step(bytes32 name) {
        vm.warp(now_);
        vm.recordLogs();
        calls[name]++;
        _ctxPaused = vault.paused();
        _ctxFull = vault.isFullyPaused();
        _ctxSender = address(0);
        _ctxCallOk = false;
        _ctxRefunds = 0;
        _ctxRefundedOk = 0;
        _ctxQueuedPaidId = 0;
        _ctxWithdrawal = false;
        _ctxClaim = false;
        _ctxPayments = 0;
        _;
        _processLogs();
        _checkDelayed();
        _checkRefundExpected();
        _checkCaps();
    }

    function _ok(bytes32 name) internal {
        oks[name]++;
    }

    function _violate(string memory note) internal {
        if (bytes(violationNote).length == 0) violationNote = note;
    }

    // ------------------------------------------------------------- Credits side

    /// @notice A user deposits on the vault; Credits mints the same amount of csUSDC at once.
    function deposit(uint256 userSeed, uint256 amountSeed) external step("deposit") {
        address u = _users[userSeed % 4];
        uint256 minDep = vault.minDeposit();
        uint256 eff = vault.effectiveCap();
        uint256 used = vault.userUsdc();
        uint256 room = eff > used ? eff - used : 0;
        uint256 amount = amountSeed % 8 == 0
            ? _bound(amountSeed >> 8, 1, 2 * vault.cap() + 1)  // often refused
            : _bound(amountSeed >> 8, minDep, room / 4 > minDep ? room / 4 : minDep);
        uint256 fee = vault.currentGasFee();
        bool closed = vault.paused() || vault.withdrawOnly();
        usdc.mint(u, amount);
        vm.deal(u, u.balance + fee);
        vm.prank(u);
        usdc.approve(address(vault), amount);
        vm.prank(u);
        try vault.deposit{value: fee}(amount, bytes32(uint256(uint160(u)) + 1), 0) {
            _ok("deposit");
            ghostDeposited += amount;
            modelSupply += amount;
            ghostPolIn += fee;
            if (closed) {
                violationDeposit = true;
                _violate("deposit while closed");
            }
            if (vault.userUsdc() > vault.effectiveCap()) {
                violationDeposit = true;
                _violate("deposit above effective cap");
            }
        } catch {}
    }

    /// @notice A holder burns csUSDC on Credits: kind 0 (to a Polygon address) or kind 1 (migration, with a
    ///         fallback). Credits refuses a burn above the vault's `dailyCap` and above the supply.
    function burn(uint256 amountSeed, bool kind1) external step("burn") {
        uint256 limit = vault.dailyCap();
        if (modelSupply < limit) limit = modelSupply;
        if (limit == 0) return;
        // mostly small burns, so that a sequence holds many withdrawals; sometimes up to the limit
        if ((amountSeed >> 120) % 4 != 0 && limit / 8 > 0) limit = limit / 8;
        uint256 amount = _bound(amountSeed, 1, limit);
        modelSupply -= amount;
        unpaidNet += amount;
        _ws.push(W(amount, kind1 ? 1 : 0, _users[(amountSeed >> 128) % 4], address(0), false, false, 0, false));
        _ok("burn");
    }

    // ------------------------------------------------------------- claims

    /// @notice Submits a recorded withdrawal, signed by a subset of at least `threshold()` current keys,
    ///         whitelisted keys first when `withWhitelist`.
    function claim(uint256 wSeed, uint256 signerMask, bool withWhitelist) external step("claim") {
        uint256 len = _ws.length;
        if (len == 0) {
            events_["claimNothingBurned"]++;
            return;
        }
        uint256 idx = wSeed % len;
        for (uint256 i = 0; i < len; i++) {
            uint256 j = (idx + i) % len;
            if (!_ws[j].submitted) {
                idx = j;
                break;
            }
        }
        W storage w = _ws[idx];
        Claim memory c;
        c.withdrawalId = uint64(idx);
        c.kind = w.kind;
        c.amount = w.amount;
        if (w.kind == 0) {
            c.to = w.user;
        } else {
            address target = vault.migrationTarget();
            c.to = (target != address(0) && (signerMask >> 200) % 4 != 0) ? target : address(good);
            c.creditsTo = bytes32(uint256(uint160(w.user)) + 1);
            c.fallbackTo = w.user;
        }
        bytes[] memory sigs = _sigsBy(VaultHashes.hash(c), _pick(signerMask, vault.threshold(), withWhitelist));
        _asRelayer(wSeed >> 128);
        _ctxClaim = true;
        try vault.claim(c, sigs) returns (IUsdcVault.ClaimOutcome o) {
            _ok("claim");
            _ctxCallOk = true;
            if (w.submitted) {
                violationPayout = true;
                _violate("withdrawal accepted twice");
            }
            w.submitted = true;
            w.claimTo = c.to;
            w.acceptedAt = now_;
            w.toEffectiveTarget = w.kind == 1 && c.to == vault.migrationTarget() && now_ >= vault.migrationTime();
            if (o == IUsdcVault.ClaimOutcome.Queued) events_["claimOutcomeQueued"]++;
            else events_["claimOutcomePaid"]++;
        } catch (bytes memory err) {
            claimErrors[bytes4(err)]++;
        }
        vm.txGasPrice(0);
    }

    /// @notice A burn above DELAY_THRESHOLD and its claim, which no majority of the whitelist signed: it waits 24 hours.
    function bigClaim(uint256 seed, uint256 mask) external step("bigClaim") {
        uint256 limit = vault.dailyCap() < modelSupply ? vault.dailyCap() : modelSupply;
        uint256 min = vault.DELAY_THRESHOLD() + 1;
        if (limit < min) return;
        uint256 amount = _bound(seed, min, limit);
        address user = _users[(seed >> 128) % 4];
        Claim memory c;
        c.withdrawalId = uint64(_ws.length);
        c.amount = amount;
        c.to = user;
        modelSupply -= amount;
        unpaidNet += amount;
        _ws.push(W(amount, 0, user, address(0), false, false, 0, false));
        W storage w = _ws[_ws.length - 1];
        try vault.claim(c, _sigsBy(VaultHashes.hash(c), _pick(mask, vault.threshold(), false))) returns (
            IUsdcVault.ClaimOutcome o
        ) {
            _ok("bigClaim");
            w.submitted = true;
            w.claimTo = user;
            w.acceptedAt = now_;
            if (o != IUsdcVault.ClaimOutcome.Queued) return;
            uint256 i = vault.queueTail() - 1;
            if (vault.queued(i).delayed) {
                _delayedAt.push(i);
                _delayedSince[i] = now_;
                events_["delayedClaim"]++;
            }
        } catch {}
    }

    /// @notice A walk with no time in between, by anybody: from the head or from a delayed entry.
    function walk(uint256 seed) external step("walk") {
        uint256 head = vault.queueHead();
        if (head < vault.queueTail()) {
            uint256 u = vault.queued(head).unlockTime;
            if (u > now_ && u != type(uint64).max) events_["walkOnLockedHead"]++;
        }
        uint256 from = _delayedAt.length > 0 && seed % 2 == 0 ? _delayedAt[(seed >> 8) % _delayedAt.length] : head;
        _asRelayer(seed >> 128);
        try vault.executeQueuedFrom(from, 1 + (seed >> 64) % 32) {
            _ok("walk");
            _ctxCallOk = true;
        } catch {}
        vm.txGasPrice(0);
    }

    /// @dev One time in two the next vault call of this step is sent by the Polygon wallet of a current relayer, at a
    ///      random gas price: a claim or a walk then refunded (spec 6.3 gas pool).
    function _asRelayer(uint256 seed) internal {
        if (seed % 2 != 0) return;
        address[] memory cur = vault.signers();
        address wallet = evmWalletOfR(_rByAddr[cur[(seed >> 8) % cur.length]]);
        _ctxSender = wallet;
        _ctxEligible = _eligible(wallet);
        _ctxWithdrawal = true;
        vm.txGasPrice(_bound(seed >> 16, 1 gwei, 2_000 gwei));
        vm.prank(wallet);
    }

    /// @dev After every call: when a delayed entry is first seen paid, its 24 hours have passed.
    function _checkDelayed() internal {
        for (uint256 k = 0; k < _delayedAt.length; k++) {
            uint256 i = _delayedAt[k];
            if (_delayedDone[i] || !vault.queued(i).paid) continue;
            _delayedDone[i] = true;
            events_["delayedPaid"]++;
            if (now_ < _delayedSince[i] + 24 hours) {
                violationDelay = true;
                _violate("delayed entry paid before its 24 hours");
            }
        }
    }

    /// @notice A walk from the head; then, one time in two, a call from an index somebody names: an entry set aside when
    ///         there is one, or index 0 with the whole queue to examine, which tries every entry set aside behind the head.
    function executeQueued(uint256 count) external step("executeQueued") {
        uint256 n = _bound(count, 1, 32);
        try vault.executeQueued(n) returns (uint256) {
            _ok("executeQueued");
        } catch {}
        uint256 tail = vault.queueTail();
        if (tail == 0 || (count >> 128) % 2 != 0) return;
        uint256 from;
        bool aside;
        if ((count >> 132) % 2 == 0) {
            n = tail;
        } else {
            from = (count >> 136) % tail;
            for (uint256 i = 0; i < tail; i++) {
                IUsdcVault.QueuedClaim memory q = vault.queued((from + i) % tail);
                if (!q.paid && q.unlockTime == type(uint64).max) {
                    (from, aside) = ((from + i) % tail, true);
                    break;
                }
            }
        }
        try vault.executeQueuedFrom(from, n) returns (uint256) {
            events_["executeQueuedFrom"]++;
            if (aside && vault.queued(from).paid) events_["setAsidePaid"]++;
        } catch {}
    }

    // ------------------------------------------------------------- time and token

    function warp(uint256 secs) external step("warp") {
        // 1 in 8 warps of 30 to 31 days, so the 30-day paths (migration fallback, founder removal, whitelist
        // fallback) are reached; the rest up to 3 days
        now_ += (secs >> 128) % 8 == 0 ? _bound(secs, 30 days, 31 days) : _bound(secs, 1, 3 days);
        vm.warp(now_);
        _ok("warp");
    }

    /// @notice Hours, not days: the time around the end of a delay.
    function hoursOn(uint256 secs) external step("hoursOn") {
        now_ += _bound(secs, 1, 13 hours);
        vm.warp(now_);
        _ok("hoursOn");
    }

    /// @notice Blacklists a user for `transfer` (as Circle can), or clears every blacklist.
    function blacklist(uint256 seed) external step("blacklist") {
        if (seed % 3 == 0) {
            vm.clearMockedCalls();
        } else {
            vm.mockCallRevert(
                address(usdc), abi.encodeWithSelector(IERC20.transfer.selector, _users[seed % 4]), "blacklisted"
            );
        }
        _ok("blacklist");
    }

    // ------------------------------------------------------------- pause

    /// @notice One signer's pause (throttled: a vault paused most of the time pays almost nothing).
    function pause(uint256 rSeed) external step("pause") {
        if ((rSeed >> 200) % 4 != 0) return;
        address[] memory s = vault.signers();
        address a = s[rSeed % s.length];
        Pause memory p = Pause(vault.pauseNonces(a) + 1, uint64(now_ + (rSeed >> 8) % (1 hours + 1)));
        (uint8 v_, bytes32 r_, bytes32 s_) = vm.sign(_pkByAddr[a], vault.hashTypedData(VaultHashes.hash(p)));
        try vault.pause(p, abi.encodePacked(r_, s_, v_)) {
            _ok("pause");
        } catch {}
    }

    function unpause(bool unfounded) external step("unpause") {
        Unpause memory u = Unpause(vault.nonces(IUsdcVault.MsgKind.Unpause) + 1, unfounded);
        bytes[] memory sigs = _sigsBy(
            VaultHashes.hash(u), _pick(uint256(keccak256(abi.encode(now_, unfounded))), vault.unpauseThreshold(), true)
        );
        try vault.unpause(u, sigs) {
            _ok("unpause");
        } catch {}
    }

    // ------------------------------------------------------------- cap

    /// @notice Mostly valid requests (cap within [cur/2, 2 cur], dailyCap within cap/5), sometimes out of the rules.
    function setCap(uint256 capSeed, uint256 dailySeed) external step("setCap") {
        vault.pokePending();
        _checkCaps();
        uint256 curCap = vault.cap();
        uint256 curDaily = vault.dailyCap();
        uint256 newCap;
        uint256 newDaily;
        if (capSeed % 8 == 0) {
            newCap = _bound(capSeed >> 8, 0, 3 * curCap + 1);
            newDaily = _bound(dailySeed, 0, newCap / 4 + 1);
        } else {
            uint256 hi = 2 * curCap;
            if (hi > vault.MAX_CAP()) hi = vault.MAX_CAP();
            newCap = _bound(capSeed >> 8, curCap / 2 + 1, hi);
            uint256 dHi = newCap / 5;
            if (dHi > 2 * curDaily) dHi = 2 * curDaily;
            newDaily = _bound(dailySeed, 1, dHi == 0 ? 1 : dHi);
        }
        Cap memory c = Cap(vault.nonces(IUsdcVault.MsgKind.Cap) + 1, newCap, newDaily);
        bytes[] memory sigs = _sigsBy(VaultHashes.hash(c), _pick(dailySeed >> 128, vault.threshold(), true));
        try vault.setCap(c, sigs) {
            _ok("setCap");
            if (newCap > 2 * curCap || newDaily > 2 * curDaily || newDaily > newCap / 5) {
                violationCapRule = true;
                _violate("setCap above x2 or dailyCap above cap/5");
            }
            // the vault clears both pending values and records the new increases
            (capIncreaseValue, capIncreaseRequestedAt) = newCap > curCap ? (newCap, now_) : (0, 0);
            (dailyIncreaseValue, dailyIncreaseRequestedAt) = newDaily > curDaily ? (newDaily, now_) : (0, 0);
        } catch {}
    }

    /// @dev I17: an applied increase of `cap` / `dailyCap` must be the value requested at least CHANGE_DELAY ago
    ///      (`dailyCap` may be clamped to cap/5 when applied). Decreases are free.
    function _checkCaps() internal {
        uint256 c = vault.cap();
        uint256 d = vault.dailyCap();
        if (c > appliedCap) {
            if (capIncreaseRequestedAt == 0 || now_ < capIncreaseRequestedAt + 7 days || c != capIncreaseValue) {
                violationCapTooEarly = true;
                _violate("cap increase too early or not requested");
            }
        }
        if (d > appliedDaily) {
            if (dailyIncreaseRequestedAt == 0 || now_ < dailyIncreaseRequestedAt + 7 days || d > dailyIncreaseValue) {
                violationCapTooEarly = true;
                _violate("dailyCap increase too early or not requested");
            }
        }
        (, uint64 capAt) = vault.pendingCap();
        if (capAt == 0) (capIncreaseValue, capIncreaseRequestedAt) = (0, 0);
        (, uint64 dailyAt) = vault.pendingDailyCap();
        if (dailyAt == 0) (dailyIncreaseValue, dailyIncreaseRequestedAt) = (0, 0);
        appliedCap = c;
        appliedDaily = d;
    }

    // ------------------------------------------------------------- signer set

    /// @notice A new set from R1..R10 (bits of `rSeed`), each relayer with its main or alternate key, sometimes
    ///         adding a founder.
    function rotate(uint256 rSeed) external step("rotate") {
        uint256[] memory rs = new uint256[](NR);
        uint256[] memory pks = new uint256[](NR);
        uint256 m;
        for (uint256 r = 1; r <= NR; r++) {
            if ((rSeed >> (r - 1)) & 1 == 1) {
                rs[m] = r;
                pks[m] = (rSeed >> (16 + r)) & 1 == 1 ? altPkOf(r) : pkOf(r);
                m++;
            }
        }
        if (m < 2) {
            (rs[0], pks[0], rs[1], pks[1]) = (1, pkOf(1), 2, pkOf(2));
            m = 2;
        }
        assembly {
            mstore(rs, m)
            mstore(pks, m)
        }
        uint256[] memory add;
        if ((rSeed >> 40) % 4 == 0 && (!vault.foundersFrozen() || (rSeed >> 44) % 8 == 0)) {
            add = new uint256[](1);
            add[0] = pks[(rSeed >> 48) % m];
        }
        if (_submitSet(_mkSetKeys(pks, rs, add, false), rSeed >> 64)) _ok("rotate");
    }

    /// @notice Adds one relayer not in the set, or removes one member.
    function addOrRemove(uint256 rSeed) external step("addOrRemove") {
        address[] memory cur = vault.signers();
        uint256 n = cur.length;
        uint256[] memory rs;
        uint256[] memory pks;
        if (rSeed % 2 == 0) {
            uint256 pick;
            for (uint256 i = 0; i < NR && pick == 0; i++) {
                uint256 r = 1 + ((rSeed >> 8) + i) % NR;
                if (vault.signerOf(nodeWalletOfR(r)) == address(0)) pick = r;
            }
            if (pick == 0) return;
            rs = new uint256[](n + 1);
            pks = new uint256[](n + 1);
            for (uint256 i = 0; i < n; i++) {
                (rs[i], pks[i]) = (_rByAddr[cur[i]], _pkByAddr[cur[i]]);
            }
            (rs[n], pks[n]) = (pick, (rSeed >> 16) % 2 == 0 ? pkOf(pick) : altPkOf(pick));
        } else {
            if (n <= 2) return;
            uint256 drop = (rSeed >> 8) % n;
            rs = new uint256[](n - 1);
            pks = new uint256[](n - 1);
            uint256 k;
            for (uint256 i = 0; i < n; i++) {
                if (i == drop) continue;
                (rs[k], pks[k]) = (_rByAddr[cur[i]], _pkByAddr[cur[i]]);
                k++;
            }
        }
        if (_submitSet(_mkSetKeys(pks, rs, _none(), false), rSeed >> 64)) _ok("addOrRemove");
    }

    /// @notice The same set with `freezeFounders` (throttled: a frozen set early would stop founder growth).
    function freeze(uint256 seed) external step("freeze") {
        if (seed % 4 != 0) return;
        (uint256[] memory rs, uint256[] memory pks) = _currentSet();
        bool already = vault.foundersFrozen();
        if (_submitSet(_mkSetKeys(pks, rs, _none(), true), seed >> 8)) {
            _ok("freeze");
            if (!already) {
                address[] memory f = vault.founders();
                foundersAtFreeze = f.length;
                for (uint256 i = 0; i < f.length; i++) {
                    founderAtFreeze[f[i]] = true;
                }
            }
        }
    }

    /// @notice Self-removal (one signature of the founder), a threshold request, or finalisation of a pending one.
    function removeFounder(uint256 rSeed) external step("removeFounder") {
        address[] memory f = vault.founders();
        if (f.length == 0) return;
        address a = f[rSeed % f.length];
        uint256 mode = (rSeed >> 8) % 3;
        if (mode == 2) {
            try vault.finalizeFounderRemoval(a) {
                _ok("removeFounder");
                events_["founderRemovalFinalized"]++;
            } catch {}
            return;
        }
        FounderRemoval memory fr = FounderRemoval(vault.nonces(IUsdcVault.MsgKind.FounderRemoval) + 1, a);
        uint256[] memory pks;
        if (mode == 0) {
            pks = new uint256[](1);
            pks[0] = _pkByAddr[a];
        } else {
            pks = _pick(rSeed >> 16, vault.threshold(), true);
        }
        bytes[] memory sigs = _sigsBy(VaultHashes.hash(fr), pks);
        try vault.requestFounderRemoval(fr, sigs) {
            _ok("removeFounder");
        } catch {}
    }

    // ------------------------------------------------------------- gas pool

    /// @notice A refunded call (the same signer set again) at a random gas price, from a current relayer's Polygon
    ///         wallet, from a submitter it registers (an EOA, or a contract refusing POL), or from a stranger.
    function refundedUpdate(uint256 seed) external step("refundedUpdate") {
        address[] memory cur = vault.signers();
        uint256 r = _rByAddr[cur[seed % cur.length]];
        address wallet = evmWalletOfR(r);
        address sender = wallet;
        uint256 kind = (seed >> 8) % 5;
        if (kind <= 1 || kind == 3) {
            address sub =
                kind == 3 ? address(refuser) : makeAddr(string.concat("submitter", vm.toString((seed >> 12) % 3)));
            _setSubmitter(r, wallet, sub);
            sender = sub;
        } else if (kind == 2) {
            sender = _stranger;
        }
        (uint256[] memory rs, uint256[] memory pks) = _currentSet();
        SignerSet memory s = _mkSetKeys(pks, rs, _none(), false);
        bytes[] memory sigs = _sigsBy(VaultHashes.hash(s), _pick(seed >> 32, vault.threshold(), true));
        _ctxSender = sender;
        _ctxEligible = _eligible(sender);
        vm.txGasPrice(_bound(seed >> 16, 1 gwei, 2_000 gwei));
        if (sender == address(refuser)) {
            try refuser.exec(address(vault), abi.encodeCall(vault.updateSigners, (s, sigs))) {
                _ok("refundedUpdate");
                _ctxCallOk = true;
            } catch {}
        } else {
            vm.prank(sender);
            try vault.updateSigners(s, sigs) {
                _ok("refundedUpdate");
                _ctxCallOk = true;
            } catch {}
        }
        // eligibility is judged on the set before the call (the vault refunds at the end of the call, but the set
        // is the same one again here)
        if (_ctxCallOk) _markInSet(s);
        vm.txGasPrice(0);
    }

    /// @notice Signed gas parameters, mostly within the hard caps.
    function gasParams(uint256 seed) external step("gasParams") {
        bool over = seed % 8 == 0;
        GasParams memory g = GasParams(
            vault.nonces(IUsdcVault.MsgKind.GasParams) + 1,
            _bound(seed >> 8, 0, over ? 1 ether : 0.1 ether),
            _bound(seed >> 40, 0, 500 ether),
            _bound(seed >> 72, 0.001 ether, 5 ether),
            _bound(seed >> 104, 1 gwei, 5_000 gwei),
            _bound(seed >> 136, 0.01 ether, 25 ether)
        );
        bytes[] memory sigs = _sigsBy(VaultHashes.hash(g), _pick(seed >> 168, vault.threshold(), true));
        try vault.setGasParams(g, sigs) {
            _ok("gasParams");
            (_gMaxPerTx, _gPerHour) = (g.maxRefundPerTx, g.maxRefundPerHour);
            _gTarget = g.gasPoolTarget;
        } catch {}
    }

    /// @dev `wallet` (relayer r's Polygon wallet) registers `sub`. Expected outcome from the model (F6): only the
    ///      wallet of a node wallet in the current set, `sub` non-zero and not taken by another wallet; on success
    ///      the wallet's previous submitter is released.
    function _setSubmitter(uint256 r, address wallet, address sub) internal {
        address owner = _subOwner[sub];
        bool expect = _inSet[r] && sub != address(0) && (owner == address(0) || owner == wallet);
        vm.prank(wallet);
        bool ok;
        try vault.setSubmitter(sub) {
            ok = true;
        } catch {}
        if (ok != expect) {
            violationRefund = true;
            _violate("setSubmitter outcome differs from the model");
        }
        if (ok) {
            delete _subOwner[_subOfWallet[wallet]];
            _subOwner[sub] = wallet;
            _subOfWallet[wallet] = sub;
        }
    }

    /// @dev Refund eligibility from the handler's own model: the Polygon wallet of a relayer whose node wallet is
    ///      in the current set, or the submitter such a wallet registered.
    function _eligible(address a) internal view returns (bool) {
        for (uint256 r = 1; r <= NR; r++) {
            if (_inSet[r] && (a == _walletOf[r] || _subOwner[a] == _walletOf[r])) return true;
        }
        return false;
    }

    /// @dev After a successful refunded call: an eligible sender, with POL in the pool (ghost: POL in − refunds),
    ///      room in the hourly bucket and a non-zero gas price, must have been refunded; anyone else never.
    function _checkRefundExpected() internal {
        if (_ctxSender == address(0)) {
            if (_ctxRefunds != 0) {
                violationRefund = true;
                _violate("refund outside a refunded call of an eligible sender");
            }
            return;
        }
        // pool and hourly bucket as they were before this step's refund
        uint256 hour = now_ / 1 hours;
        uint256 used = (hour == _gRefundHour ? _gRefundInHour : 0) - _ctxRefundedOk;
        uint256 poolBefore = ghostPolIn - (ghostRefunded - _ctxRefundedOk);
        // a withdrawal's refund stops at half the target and at half the hourly limit, and pays nothing for a walk
        // that paid no entry; a signed update's may use all of both
        (uint256 floor, uint256 perHour) = _ctxWithdrawal ? (_gTarget / 2, _gPerHour / 2) : (0, _gPerHour);
        bool expect = _ctxCallOk && _ctxEligible && poolBefore > floor && perHour > used && _gMaxPerTx > 0
            && (!_ctxWithdrawal || _payments() > 0);
        if (expect != (_ctxRefunds > 0)) {
            violationRefund = true;
            _violate(expect ? "eligible sender not refunded" : "non-eligible sender refunded");
        }
    }

    function _payments() internal view returns (uint256) {
        return _ctxClaim ? 1 : _ctxPayments;
    }

    /// @notice A whitelist from a subset of the current signers, signed by every founder in the set plus other
    ///         signers up to a majority of the set: valid in normal mode (founder majority, at once) and in the
    ///         fallback mode (fewer than 2 founders for 30 days: majority of signers, after 7 days).
    function setWhitelist(uint256 seed) external step("setWhitelist") {
        address[] memory cur = vault.signers();
        uint256 n = cur.length;
        address[] memory list = new address[](n);
        uint256 m;
        for (uint256 i = 0; i < n; i++) {
            if ((seed >> i) & 1 == 1) list[m++] = cur[i];
        }
        if (m == 0) list[m++] = cur[seed % n];
        for (uint256 i = 1; i < m; i++) {
            for (uint256 j = i; j > 0 && list[j - 1] > list[j]; j--) {
                (list[j - 1], list[j]) = (list[j], list[j - 1]);
            }
        }
        assembly {
            mstore(list, m)
        }
        uint256 need = n / 2 + 1;
        uint256[] memory pks = new uint256[](n);
        uint256 k;
        for (uint256 i = 0; i < n; i++) {
            if (vault.isFounder(cur[i])) pks[k++] = _pkByAddr[cur[i]];
        }
        uint256 off = (seed >> 64) % n;
        for (uint256 i = 0; i < n && k < need; i++) {
            address a = cur[(i + off) % n];
            if (!vault.isFounder(a)) pks[k++] = _pkByAddr[a];
        }
        assembly {
            mstore(pks, k)
        }
        Whitelist memory w = Whitelist(vault.nonces(IUsdcVault.MsgKind.Whitelist) + 1, list);
        bytes[] memory sigs = _sigsBy(VaultHashes.hash(w), pks);
        try vault.setWhitelist(w, sigs) {
            _ok("setWhitelist");
            (, uint64 at) = vault.pendingWhitelist();
            if (at != 0) events_["whitelistFallbackSet"]++;
        } catch {}
    }

    // ------------------------------------------------------------- block and migration

    /// @notice Permanent block (throttled: most of a run should accept deposits).
    function blockVault(uint256 seed) external step("blockVault") {
        if (seed % 6 != 0) return;
        Block memory b = Block(vault.nonces(IUsdcVault.MsgKind.Block) + 1);
        bytes[] memory sigs = _sigsBy(VaultHashes.hash(b), _pick(seed >> 8, vault.threshold(), true));
        try vault.permanentBlock(b, sigs) {
            _ok("blockVault");
        } catch {}
    }

    /// @notice Registers a well-behaved (half of the time), a partially pulling or a refusing migration target.
    ///         Throttled once a target is set: each new registration restarts the 7-day delay.
    function migrate(uint256 seed) external step("migrate") {
        if (vault.migrationTarget() != address(0) && (seed >> 200) % 16 != 0) return;
        uint256 k = seed % 4;
        address target = k < 2 ? address(good) : k == 2 ? address(partialTarget) : address(revertingTarget);
        Migration memory m = Migration(vault.nonces(IUsdcVault.MsgKind.Migration) + 1, target);
        bytes[] memory sigs = _sigsBy(VaultHashes.hash(m), _pick(seed >> 8, vault.threshold(), true));
        try vault.setMigration(m, sigs) {
            _ok("migrate");
        } catch {}
    }

    // ------------------------------------------------------------- logs

    function _processLogs() internal {
        Vm.Log[] memory logs = vm.getRecordedLogs();
        for (uint256 i = 0; i < logs.length; i++) {
            Vm.Log memory l = logs[i];
            if (l.emitter != address(vault)) continue;
            bytes32 t0 = l.topics[0];
            if (t0 == IUsdcVault.Claimed.selector) {
                _onClaimed(uint64(uint256(l.topics[1])), address(uint160(uint256(l.topics[2]))), l.data);
            } else if (t0 == IUsdcVault.Refunded.selector) {
                _onRefunded(address(uint160(uint256(l.topics[1]))), l.data);
            } else if (t0 == IUsdcVault.ClaimQueued.selector) {
                events_["ClaimQueued"]++;
            } else if (t0 == IUsdcVault.QueuedClaimPaid.selector) {
                events_["QueuedClaimPaid"]++;
                _ctxQueuedPaidId = uint64(uint256(l.topics[2])) + 1;
                _ctxPayments++;
            } else if (t0 == IUsdcVault.QueuedClaimFailed.selector) {
                events_["QueuedClaimFailed"]++;
            } else if (t0 == IUsdcVault.MigratedToTarget.selector) {
                events_["MigratedToTarget"]++;
            } else if (t0 == IUsdcVault.MigrationFallbackPaid.selector) {
                events_["MigrationFallbackPaid"]++;
                _onFallback(uint64(uint256(l.topics[1])));
            } else if (t0 == IUsdcVault.FounderRemoved.selector) {
                events_["FounderRemoved"]++;
            } else if (t0 == IUsdcVault.PauseApplied.selector) {
                events_["PauseApplied"]++;
            }
        }
    }

    /// @dev One payout: counted once in `ghostPaidOut`, checked against the Credits record (I3) and the pause rules.
    function _onClaimed(uint64 id, address to, bytes memory data) internal {
        (uint8 kind, uint256 amount) = abi.decode(data, (uint8, uint256));
        events_["Claimed"]++;
        ghostPaidOut += amount;
        if (id >= _ws.length) {
            violationPayout = true;
            _violate("payout of an unknown withdrawal");
            return;
        }
        W storage w = _ws[id];
        bool toOk = kind == 0 ? to == w.user : (to == w.user || to == w.claimTo);
        if (w.paid || amount != w.amount || kind != w.kind || !toOk) {
            violationPayout = true;
            _violate("payout differs from the Credits record or repeated");
        }
        w.paid = true;
        if (unpaidNet >= amount) unpaidNet -= amount;
        else _violate("unpaidNet underflow");
        if (_ctxPaused && (_ctxFull || kind != 0 || amount >= vault.DELAY_THRESHOLD())) {
            violationPaused = true;
            _violate("payout while paused outside the small-claim rule");
        }
    }

    /// @dev Counts a fallback payout of a queued kind 1 entry whose `to` was the effective target, paid 30 days
    ///      or more after it was first seen (MIGRATION_FALLBACK).
    function _onFallback(uint64 id) internal {
        if (id >= _ws.length || _ctxQueuedPaidId != id + 1) return;
        W storage w = _ws[id];
        if (w.toEffectiveTarget && w.claimTo == vault.migrationTarget() && now_ >= w.acceptedAt + 30 days) {
            events_["queuedFallbackAfter30d"]++;
        }
    }

    /// @dev I20, all from the handler's own model: refunds only to the sender of a refunded call that is eligible
    ///      (`_eligible`), never to a stranger, each within the `maxRefundPerTx` in force (ghost gas params), and the
    ///      paid refunds of the fixed hourly bucket `now_ / 1 hours` within `maxRefundPerHour`.
    function _onRefunded(address to, bytes memory data) internal {
        (uint256 amount, bool ok) = abi.decode(data, (uint256, bool));
        events_[ok ? bytes32("RefundedOk") : bytes32("RefundedFailed")]++;
        _ctxRefunds++;
        if (amount > maxRefundSeen) maxRefundSeen = amount;
        uint256 hour = now_ / 1 hours;
        if (hour != _gRefundHour) (_gRefundHour, _gRefundInHour) = (hour, 0);
        if (_ctxWithdrawal) {
            events_["RefundedWithdrawal"]++;
            if (amount > _payments() * 0.1 ether || _gRefundInHour + amount > _gPerHour / 2) {
                violationRefund = true;
                _violate("withdrawal refund above 0.1 POL a payment or half the hourly limit");
            }
            if (ghostPolIn - ghostRefunded < _gTarget / 2 + amount) {
                violationRefund = true;
                _violate("withdrawal refund below half the target");
            }
        }
        if (to == _stranger) {
            violationRefund = true;
            _violate("stranger refunded");
        }
        if (
            to != _ctxSender || !_ctxEligible || amount == 0 || amount > _gMaxPerTx
                || _gRefundInHour + amount > _gPerHour
        ) {
            violationRefund = true;
            _violate("refund outside the rules");
        }
        if (ok) {
            ghostRefunded += amount;
            _gRefundInHour += amount;
            _ctxRefundedOk += amount;
        }
    }

    // ------------------------------------------------------------- signing helpers

    /// @dev Keys of the current set: `k` of them, k in [need, n], preferred group (whitelisted or not) first,
    ///      starting at an offset from `seed`. With need > n all n keys (the call then fails).
    function _pick(uint256 seed, uint256 need, bool preferWl) internal view returns (uint256[] memory pks) {
        address[] memory s = vault.signers();
        uint256 n = s.length;
        uint256 k = need >= n ? n : need + seed % (n - need + 1);
        address[] memory ord = new address[](n);
        uint256 j;
        uint256 off = (seed >> 8) % n;
        for (uint256 pass = 0; pass < 2; pass++) {
            for (uint256 i = 0; i < n; i++) {
                address a = s[(i + off) % n];
                if ((pass == 0) == (vault.isWhitelisted(a) == preferWl)) ord[j++] = a;
            }
        }
        pks = new uint256[](k);
        for (uint256 i = 0; i < k; i++) {
            pks[i] = _pkByAddr[ord[i]];
        }
    }

    /// @dev Signatures of `pks` over the vault digest of `structHash`, sorted by signer address.
    function _sigsBy(bytes32 structHash, uint256[] memory pks) internal view returns (bytes[] memory out) {
        bytes32 digest = vault.hashTypedData(structHash);
        uint256 n = pks.length;
        for (uint256 i = 1; i < n; i++) {
            for (uint256 j = i; j > 0 && vm.addr(pks[j - 1]) > vm.addr(pks[j]); j--) {
                (pks[j - 1], pks[j]) = (pks[j], pks[j - 1]);
            }
        }
        out = new bytes[](n);
        for (uint256 i = 0; i < n; i++) {
            (uint8 v_, bytes32 r_, bytes32 s_) = vm.sign(pks[i], digest);
            out[i] = abi.encodePacked(r_, s_, v_);
        }
    }

    function _currentSet() internal view returns (uint256[] memory rs, uint256[] memory pks) {
        address[] memory cur = vault.signers();
        rs = new uint256[](cur.length);
        pks = new uint256[](cur.length);
        for (uint256 i = 0; i < cur.length; i++) {
            (rs[i], pks[i]) = (_rByAddr[cur[i]], _pkByAddr[cur[i]]);
        }
    }

    function _submitSet(SignerSet memory s, uint256 sigSeed) internal returns (bool) {
        bytes[] memory sigs = _sigsBy(VaultHashes.hash(s), _pick(sigSeed, vault.threshold(), true));
        try vault.updateSigners(s, sigs) {
            _markInSet(s);
            return true;
        } catch {
            return false;
        }
    }

    function _markInSet(SignerSet memory s) internal {
        for (uint256 r = 1; r <= NR; r++) {
            _inSet[r] = false;
        }
        for (uint256 i = 0; i < s.nodeWallets.length; i++) {
            everInSet[s.nodeWallets[i]] = true;
            _inSet[uint256(s.nodeWallets[i]) - 0xC0DE00] = true;
        }
    }
}
