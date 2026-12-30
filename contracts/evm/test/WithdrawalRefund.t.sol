// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Vm} from "forge-std/Vm.sol";
import {console} from "forge-std/Test.sol";
import {ReentrancyGuard} from "@openzeppelin/contracts/utils/ReentrancyGuard.sol";
import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {Block, Claim, GasParams, Migration, Pause, VaultHashes} from "../src/lib/VaultTypes.sol";
import {RevertingSubmitter} from "./mocks/RevertingSubmitter.sol";
import {GasBurningSubmitter} from "./mocks/GasBurningSubmitter.sol";
import {ReentrantSubmitter} from "./mocks/ReentrantSubmitter.sol";
import {ReentrantSuccessor} from "./mocks/ReentrantSuccessor.sol";
import {MockSuccessorVault} from "./mocks/MockSuccessorVault.sol";

/// @notice The gas pool refunds the gas of withdrawals too (spec 6.3 gas pool, revision 9.36): `claim`, and
///         `executeQueued`/`executeQueuedFrom` that paid at least one entry, from an eligible sender; never above 0.1 POL
///         a claim or paid entry, never below half the pool's target, never above half the hourly limit.
///         Setup: `_setupSeven` (cap 10,000, dailyCap 2,000, whitelist R1..R3), 2,000 USDC deposited, `sub` registered
///         by R1's wallet, the pool at 30 POL (reserve 25 POL), tx.gasprice 5,000 gwei with the vault's price cap raised
///         to it, so that a withdrawal's gas is worth far more than 0.1 POL unless a test lowers the price.
contract WithdrawalRefundTest is VaultTestBase {
    uint256 internal constant T0 = 1_000 hours;
    uint256 internal constant POOL = 30 ether;
    uint256 internal constant RESERVE = 25 ether;
    uint256 internal constant ONE = 0.1 ether;
    uint256 internal constant HIGH = 5_000 gwei;
    bytes32 internal constant REFUNDED_TOPIC = keccak256("Refunded(address,uint256,bool)");

    address internal alice = makeAddr("alice");
    address internal erin = makeAddr("erin");
    address internal stranger = makeAddr("stranger");
    address internal sub = makeAddr("submitter");
    uint64 internal nextId;

    function _start() internal {
        _setupSeven();
        vm.warp(T0);
        _deposit(alice, 2_000 * USDC);
        _setPool(POOL);
        _register(sub);
        _params(1 ether, HIGH, 2.5 ether);
        vm.txGasPrice(HIGH);
        nextId = 0;
    }

    function _setPool(uint256 v) internal {
        vm.deal(address(vault), v);
        vault.h_setGasPool(v);
    }

    function _register(address account) internal {
        vm.prank(evmWalletOfR(1));
        vault.setSubmitter(account);
    }

    /// @dev Signed gas parameters, submitted by this contract, which is never refunded.
    function _params(uint256 perTx, uint256 price, uint256 perHour) internal {
        GasParams memory g =
            GasParams(vault.nonces(IUsdcVault.MsgKind.GasParams) + 1, ONE, 50 ether, perTx, price, perHour);
        vault.setGasParams(g, _sigs(VaultHashes.hash(g), _r(1, 2, 4, 5)));
    }

    function _claimData(Claim memory c) internal view returns (bytes memory) {
        return abi.encodeCall(vault.claim, (c, _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6))));
    }

    function _next(address to, uint256 amount) internal returns (Claim memory) {
        return Claim(nextId++, 0, to, amount, bytes32(0), address(0));
    }

    /// @dev Calls the vault from `from` and returns the POL `from` received. A contract `from` forwards the call itself.
    function _refundOf(address from, bytes memory data) internal returns (uint256) {
        uint256 before = from.balance;
        if (from.code.length > 0) {
            RevertingSubmitter(payable(from)).exec(address(vault), data);
        } else {
            vm.prank(from);
            (bool ok, bytes memory ret) = address(vault).call(data);
            if (!ok) {
                assembly {
                    revert(add(ret, 32), mload(ret))
                }
            }
        }
        return from.balance - before;
    }

    function _claimRefund(address to, uint256 amount) internal returns (uint256) {
        return _refundOf(sub, _claimData(_next(to, amount)));
    }

    function _walk(uint256 count) internal returns (uint256) {
        return _refundOf(sub, abi.encodeCall(vault.executeQueued, (count)));
    }

    /// @dev `n` claims of `amount` to erin, queued over a daily cap of 1 unit, not refunded (this contract sends them).
    function _queueClaims(uint256 n, uint256 amount) internal {
        vault.h_setCaps(10_000 * USDC, 1);
        for (uint256 i = 0; i < n; i++) {
            (bool ok,) = address(vault).call(_claimData(_next(erin, amount)));
            require(ok, "queue");
        }
        vault.h_setCaps(10_000 * USDC, 2_000 * USDC);
    }

    function _pauseData(uint256 r) internal view returns (bytes memory) {
        Pause memory p = Pause(vault.pauseNonces(keyOf(r)) + 1, uint64(vm.getBlockTimestamp() + 1 hours));
        (uint8 v, bytes32 rr, bytes32 s) = vm.sign(pkOf(r), vault.hashTypedData(VaultHashes.hash(p)));
        return abi.encodeCall(vault.pause, (p, abi.encodePacked(rr, s, v)));
    }

    function _refundLogs() internal returns (uint256 n) {
        Vm.Log[] memory logs = vm.getRecordedLogs();
        for (uint256 i = 0; i < logs.length; i++) {
            if (logs[i].emitter == address(vault) && logs[i].topics[0] == REFUNDED_TOPIC) n++;
        }
    }

    // ------------------------------------------------------------ who and what is refunded

    function test_Claim_eligibleSenderRefunded_paid() public {
        _start();
        vm.recordLogs();
        uint256 refund = _claimRefund(erin, 100 * USDC);
        assertEq(_refundLogs(), 1);
        assertEq(refund, ONE);
        assertEq(usdc.balanceOf(erin), 100 * USDC);
        assertEq(vault.gasPool(), POOL - ONE);
        assertEq(address(vault).balance, vault.gasPool());
        assertEq(vault.refundedWindow(), ONE);
    }

    function test_Claim_evmWalletItselfRefunded() public {
        _start();
        assertEq(_refundOf(evmWalletOfR(2), _claimData(_next(erin, 5 * USDC))), ONE);
    }

    function test_Claim_eligibleSenderRefunded_queued() public {
        _start();
        vault.h_setCaps(10_000 * USDC, 1);
        assertEq(_claimRefund(erin, 100 * USDC), ONE);
        assertEq(vault.queueTail(), 1);
        assertEq(usdc.balanceOf(erin), 0);
    }

    function test_Claim_atALowPriceRefundsTheGasUsed() public {
        _start();
        vm.txGasPrice(1 gwei);
        bytes memory data = _claimData(_next(erin, 100 * USDC));
        uint256 g0 = gasleft();
        uint256 refund = _refundOf(sub, data);
        uint256 used = g0 - gasleft();
        assertEq(refund % 1 gwei, 0);
        assertGt(refund, 100_000 gwei);
        assertLe(refund, (used + 21_000 + 16 * data.length) * 1 gwei);
    }

    function test_Claim_otherSenderNotRefunded() public {
        _start();
        vm.recordLogs();
        assertEq(_refundOf(stranger, _claimData(_next(erin, 100 * USDC))), 0);
        assertEq(_refundLogs(), 0);
        assertEq(usdc.balanceOf(erin), 100 * USDC);
        assertEq(vault.gasPool(), POOL);
        assertEq(vault.refundedWindow(), 0);
    }

    function test_Claim_failedNotRefunded() public {
        _start();
        Claim memory c = _next(erin, 100 * USDC);
        bytes memory data = _claimData(c);
        _refundOf(stranger, data);
        vm.prank(sub);
        (bool ok, bytes memory ret) = address(vault).call(data);
        assertFalse(ok);
        assertEq(bytes4(ret), IUsdcVault.AlreadyClaimed.selector);
        assertEq(sub.balance, 0);
        assertEq(vault.gasPool(), POOL);
    }

    // ------------------------------------------------------------ the queue

    function test_Queue_refundIsCappedPerPaidEntry() public {
        _start();
        _queueClaims(3, 5 * USDC);
        uint256 snap = vm.snapshotState();
        assertEq(_walk(1), ONE, "one paid");
        assertEq(vault.queueHead(), 1);
        vm.revertToState(snap);
        assertEq(_walk(10), 3 * ONE, "three paid");
        assertEq(usdc.balanceOf(erin), 15 * USDC);
        assertEq(vault.gasPool(), POOL - 3 * ONE);
    }

    function test_Queue_executeQueuedFromRefunded() public {
        _start();
        _queueClaims(2, 5 * USDC);
        assertEq(_refundOf(sub, abi.encodeCall(vault.executeQueuedFrom, (1, 1))), ONE);
        assertTrue(vault.queued(1).paid);
    }

    function test_Queue_otherSenderNotRefunded() public {
        _start();
        _queueClaims(2, 5 * USDC);
        assertEq(_refundOf(stranger, abi.encodeCall(vault.executeQueued, (10))), 0);
        assertEq(usdc.balanceOf(erin), 10 * USDC);
        assertEq(vault.gasPool(), POOL);
    }

    function test_Queue_payingNothingNotRefunded() public {
        _start();
        vm.recordLogs();
        assertEq(_walk(10), 0, "empty queue");
        assertEq(_claimRefundQueuedForLater(), ONE);
        assertEq(_walk(10), 0, "locked entry");
        assertEq(_refundLogs(), 1); // the claim's
        assertEq(vault.gasPool(), POOL - ONE);
    }

    /// @dev A claim above 1,000 USDC without a whitelist majority: queued for 24 hours.
    function _claimRefundQueuedForLater() internal returns (uint256) {
        Claim memory c = _next(erin, 1_100 * USDC);
        return _refundOf(sub, abi.encodeCall(vault.claim, (c, _sigs(VaultHashes.hash(c), _r(4, 5, 6, 7)))));
    }

    function test_Queue_setAsideRetriedIsNeverRefunded() public {
        _start();
        _queueClaims(1, 5 * USDC);
        vm.mockCallRevert(address(usdc), abi.encodeWithSelector(IERC20.transfer.selector, erin), "blacklisted");
        for (uint256 i = 0; i < 4; i++) {
            assertEq(_refundOf(sub, abi.encodeCall(vault.executeQueuedFrom, (0, 1))), 0);
        }
        assertEq(vault.queued(0).unlockTime, type(uint64).max);
        assertEq(vault.gasPool(), POOL);
        // paid at last: refunded
        vm.clearMockedCalls();
        assertEq(_refundOf(sub, abi.encodeCall(vault.executeQueuedFrom, (0, 1))), ONE);
    }

    // ------------------------------------------------------------ the limits

    function test_Limit_oneClaimNeverAboveMaxGasFee_paddedCalldataAndExtraSignatures() public {
        _start();
        Claim memory c = _next(erin, 5 * USDC);
        bytes memory data = abi.encodeCall(vault.claim, (c, _sigs(VaultHashes.hash(c), _range(7))));
        bytes memory padded = bytes.concat(data, new bytes(50_000));
        assertEq(_refundOf(sub, padded), vault.MAX_GAS_FEE());
    }

    function test_Limit_maxRefundPerTx() public {
        _start();
        _params(0.04 ether, HIGH, 2.5 ether);
        assertEq(_claimRefund(erin, 5 * USDC), 0.04 ether);
        _queueClaims(3, 5 * USDC);
        assertEq(_walk(10), 0.04 ether);
    }

    function test_Limit_gasPriceCapped() public {
        _start();
        _params(1 ether, 1 gwei, 2.5 ether);
        uint256 refund = _claimRefund(erin, 5 * USDC);
        assertGt(refund, 0);
        assertEq(refund % 1 gwei, 0);
        assertLt(refund, 0.001 ether);
    }

    function test_Limit_reserveOfHalfTheTarget() public {
        _start();
        _setPool(RESERVE + 0.03 ether);
        assertEq(_claimRefund(erin, 5 * USDC), 0.03 ether);
        assertEq(vault.gasPool(), RESERVE);

        vm.recordLogs();
        assertEq(_claimRefund(erin, 5 * USDC), 0);
        assertEq(_refundLogs(), 0);
        assertEq(usdc.balanceOf(erin), 10 * USDC, "paid all the same");
        _queueClaims(1, 5 * USDC);
        assertEq(_walk(10), 0);
        assertEq(usdc.balanceOf(erin), 15 * USDC);
        assertEq(vault.gasPool(), RESERVE);

        // a signed update keeps today's rule and uses the reserve
        uint256 refund = _refundOf(sub, _pauseData(2));
        assertGt(refund, 0);
        assertEq(vault.gasPool(), RESERVE - refund);
        assertEq(_claimRefund(erin, 5 * USDC), 0, "below the reserve");
        assertEq(vault.gasPool(), RESERVE - refund);
    }

    function test_Limit_halfTheHourlyRoom() public {
        _start();
        _params(1 ether, HIGH, 0.25 ether);
        assertEq(_claimRefund(erin, 5 * USDC), ONE);
        assertEq(_claimRefund(erin, 5 * USDC), 0.025 ether);
        assertEq(_claimRefund(erin, 5 * USDC), 0);
        assertEq(vault.refundedWindow(), 0.125 ether);
        assertEq(usdc.balanceOf(erin), 15 * USDC);
        assertEq(_refundOf(sub, _pauseData(2)), 0.125 ether, "the other half is the updates'");

        vm.warp(T0 + 1 hours);
        assertEq(_claimRefund(erin, 5 * USDC), ONE);
    }

    function test_Limit_updatesRefundsCountAgainstTheWithdrawalHalf() public {
        _start();
        _params(1 ether, HIGH, 0.25 ether);
        vm.txGasPrice(200 gwei);
        uint256 update = _refundOf(sub, _pauseData(2));
        assertGt(update, 0.025 ether);
        assertLt(update, 0.125 ether);
        vm.txGasPrice(HIGH);
        assertEq(_claimRefund(erin, 5 * USDC), 0.125 ether - update);
        assertEq(vault.refundedWindow(), 0.125 ether);
    }

    function test_Limit_manySmallestWithdrawalsNeverReachTheReserveNorThePausesRoom() public {
        _start();
        uint256 total;
        for (uint256 i = 0; i < 20; i++) {
            total += _claimRefund(erin, 5 * USDC);
        }
        assertEq(total, 1.25 ether, "half of 2.5 POL in the hour");
        assertEq(usdc.balanceOf(erin), 100 * USDC);
        // the hour drained by withdrawals: the pause right after is still refunded
        assertGt(_refundOf(sub, _pauseData(2)), 0);

        // hour after hour, down to the reserve and no further
        for (uint256 h = 1; h <= 4; h++) {
            vm.warp(T0 + h * 1 hours);
            for (uint256 i = 0; i < 14; i++) {
                _claimRefund(erin, 5 * USDC);
            }
        }
        assertEq(vault.gasPool(), RESERVE);
        assertEq(usdc.balanceOf(erin), 380 * USDC);
    }

    // ------------------------------------------------------------ the calldata a withdrawal is credited

    /// @dev The refund `from` gets for `data` at 1 gwei, where no limit binds, with the state put back after it.
    function _refundThenRevert(bytes memory data) internal returns (uint256 refund) {
        uint256 snap = vm.snapshotState();
        refund = _refundOf(sub, data);
        vm.revertToState(snap);
    }

    /// @dev Equal up to 1,000 gas of accounting noise at 1 gwei: the junk below is worth 800,000 gas.
    function _assertNoMore(bytes memory junk, bytes memory clean) internal {
        uint256 withJunk = _refundThenRevert(junk);
        uint256 without = _refundThenRevert(clean);
        assertGt(without, 0);
        assertLe(withJunk, without + 1_000 gwei);
    }

    function test_Credit_claimWithAJunkTail() public {
        _start();
        vm.txGasPrice(1 gwei);
        bytes memory data = _claimData(_next(erin, 5 * USDC));
        assertEq(data.length, 260 + 160 * 4, "the canonical size of a claim");
        _assertNoMore(bytes.concat(data, new bytes(50_000)), data);
    }

    function test_Credit_claimWithJunkBetweenTheSignatures() public {
        _start();
        vm.txGasPrice(1 gwei);
        Claim memory c = _next(erin, 5 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6));
        // the same arguments, with each signature 12,512 bytes after the one before it
        bytes memory offsets;
        bytes memory elements;
        for (uint256 i = 0; i < 4; i++) {
            offsets = bytes.concat(offsets, abi.encode(4 * 32 + elements.length));
            elements = bytes.concat(elements, abi.encode(uint256(65)), sigs[i], new bytes(31 + 12_384));
        }
        bytes memory spread = bytes.concat(
            abi.encodePacked(vault.claim.selector, abi.encode(c), abi.encode(uint256(7 * 32), uint256(4))),
            offsets,
            elements
        );
        _assertNoMore(spread, abi.encodeCall(vault.claim, (c, sigs)));
    }

    function test_Credit_queueCallsWithAJunkTail() public {
        _start();
        _queueClaims(2, 5 * USDC);
        vm.txGasPrice(1 gwei);
        bytes memory walk = abi.encodeCall(vault.executeQueued, (1));
        _assertNoMore(bytes.concat(walk, new bytes(50_000)), walk);
        bytes memory from = abi.encodeCall(vault.executeQueuedFrom, (1, 1));
        _assertNoMore(bytes.concat(from, new bytes(50_000)), from);
    }

    function test_Credit_overLongSignatureBytesAreRefused() public {
        _start();
        Claim memory c = _next(erin, 5 * USDC);
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), _r(1, 2, 4, 6));
        sigs[2] = bytes.concat(sigs[2], new bytes(1_000));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.BadSignature.selector, 2));
        vault.claim(c, sigs);
    }

    /// @dev Signed updates keep their rule: every byte of the calldata is credited.
    function test_Credit_signedUpdateStillCountsAllItsCalldata() public {
        _start();
        vm.txGasPrice(1 gwei);
        bytes memory data = _pauseData(2);
        uint256 junk = _refundThenRevert(bytes.concat(data, new bytes(1_000)));
        assertGt(junk, _refundThenRevert(data) + 15_000 gwei);
    }

    // ------------------------------------------------------------ receivers, re-entry, migration, pause

    function test_Claim_receiverRefusingOrBurningChangesNothingForTheUser() public {
        _start();
        address[2] memory bad = [address(new RevertingSubmitter()), address(new GasBurningSubmitter())];
        for (uint256 i = 0; i < 2; i++) {
            _register(bad[i]);
            vm.recordLogs();
            assertEq(_refundOf(bad[i], _claimData(_next(erin, 5 * USDC))), 0);
            assertEq(_refundLogs(), 1);
            assertEq(usdc.balanceOf(erin), (i + 1) * 5 * USDC);
            assertEq(vault.gasPool(), POOL);
            assertEq(vault.refundedWindow(), 0);
        }
    }

    function test_Refund_reentryFromTheRefundIsRefused() public {
        _start();
        ReentrantSubmitter re = new ReentrantSubmitter();
        _register(address(re));
        _queueClaims(1, 5 * USDC);
        // no signatures: the guard comes first, and `receive` reads its payload from storage within the stipend
        bytes[2] memory inner = [
            abi.encodeCall(vault.executeQueued, (10)),
            abi.encodeCall(vault.claim, (Claim(99, 0, erin, 1, bytes32(0), address(0)), new bytes[](0)))
        ];
        for (uint256 i = 0; i < 2; i++) {
            re.arm(address(vault), inner[i]);
            assertEq(_refundOf(address(re), _claimData(_next(erin, 5 * USDC))), ONE);
            assertEq(re.answer(), ReentrancyGuard.ReentrancyGuardReentrantCall.selector);
        }
        assertFalse(vault.queued(0).paid);
        assertFalse(vault.claimed(99));
    }

    function _migrationTo(address target) internal returns (Claim memory c) {
        Block memory b = Block(1);
        vault.permanentBlock(b, _sigs(VaultHashes.hash(b), _r(1, 2, 4, 6)));
        Migration memory m = Migration(1, target);
        vault.setMigration(m, _sigs(VaultHashes.hash(m), _r(1, 2, 4, 6)));
        vm.warp(T0 + 7 days);
        c = Claim(nextId++, 1, target, 100 * USDC, bytes32(uint256(1)), erin);
    }

    function test_Kind1_paidAndRefunded() public {
        _start();
        MockSuccessorVault good = new MockSuccessorVault(usdc, address(vault));
        Claim memory c = _migrationTo(address(good));
        assertEq(_refundOf(sub, _claimData(c)), ONE);
        assertEq(good.received(), 100 * USDC);
    }

    /// @dev The target re-enters while it is called: the guard refuses it, so it pulls nothing and the fallback is paid.
    function test_Kind1_targetReentersDuringARefundedClaim() public {
        _start();
        ReentrantSuccessor target = new ReentrantSuccessor(usdc, address(vault));
        Claim memory c = _migrationTo(address(target));
        assertEq(_refundOf(sub, _claimData(c)), ONE, "refunded once");
        assertEq(usdc.balanceOf(address(target)), 0);
        assertEq(usdc.balanceOf(erin), 100 * USDC);
        assertEq(vault.gasPool(), POOL - ONE);
    }

    function test_Paused_smallClaimRefundedQueueRefused() public {
        _start();
        vault.h_setPaused(true);
        assertEq(_claimRefund(erin, 5 * USDC), ONE);
        assertEq(usdc.balanceOf(erin), 5 * USDC);
        vm.prank(sub);
        vm.expectRevert(IUsdcVault.VaultPaused.selector);
        vault.executeQueued(10);
    }

    // ------------------------------------------------------------ gas figures

    /// @dev Execution gas of a kind 0 claim paid at once by the registered submitter, storage cold as in a new
    ///      transaction (the 21,000 and the calldata are not counted). Logged, for the hand-back and the spec.
    function _claimGas(uint256 n) internal returns (uint256 g) {
        if (n == 3) {
            _deploy(3, 10_000 * USDC, 2_000 * USDC);
        } else {
            _setupSeven();
        }
        vm.warp(T0);
        _deposit(alice, 2_000 * USDC);
        _setPool(POOL);
        _register(sub);
        vm.txGasPrice(40 gwei);
        Claim memory c = Claim(1, 0, erin, 100 * USDC, bytes32(0), address(0));
        bytes[] memory sigs = _sigs(VaultHashes.hash(c), n == 3 ? _r(1, 2) : _r(1, 2, 4, 6));
        (bool ok,) = address(vm).call(abi.encodeWithSignature("cool(address)", address(vault)));
        (bool ok2,) = address(vm).call(abi.encodeWithSignature("cool(address)", address(usdc)));
        require(ok && ok2, "cool");
        vm.prank(sub);
        uint256 g0 = gasleft();
        vault.claim(c, sigs);
        g = g0 - gasleft();
        console.log("claim gas, N, refund wei", g, n, sub.balance);
    }

    function test_Gas_claimN3() public {
        _claimGas(3);
    }

    function test_Gas_claimN7() public {
        _claimGas(7);
    }
}
