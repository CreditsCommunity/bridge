// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Vm} from "forge-std/Vm.sol";
import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {
    Cap,
    Claim,
    FounderRemoval,
    FounderRemovalCancel,
    GasParams,
    MinDeposit,
    Pause,
    SignerSet,
    Unpause,
    VaultHashes,
    Whitelist
} from "../src/lib/VaultTypes.sol";
import {RevertingSubmitter} from "./mocks/RevertingSubmitter.sol";
import {GasBurningSubmitter} from "./mocks/GasBurningSubmitter.sol";

/// @notice Gas pool refunds, submitters, gas parameters and the minimum deposit (spec 6.3 gas pool, D13, D22, F6).
contract GasPoolTest is VaultTestBase {
    /// @dev Constant start time aligned to an hour; absolute warps only (via-IR caches `block.timestamp`).
    uint256 internal constant T0 = 1_000 hours;

    address internal alice = makeAddr("alice");
    address internal bob = makeAddr("bob");
    address internal stranger = makeAddr("stranger");
    address internal sub = makeAddr("submitter");

    bytes32 internal constant REFUNDED_TOPIC = keccak256("Refunded(address,uint256,bool)");

    // ---------------------------------------------------------------- helpers

    /// @dev `_setupSeven`, two deposits with the 0.1 POL fee (gasPool 0.2), `sub` registered by R1's wallet.
    function _setupPool() internal {
        _setupSeven();
        vm.warp(T0);
        _deposit(alice, 100 * USDC);
        _deposit(bob, 100 * USDC);
        assertEq(vault.gasPool(), 0.2 ether);
        _register(1, sub);
    }

    function _register(uint256 r, address account) internal {
        vm.prank(evmWalletOfR(r));
        vault.setSubmitter(account);
    }

    function _fundPool(uint256 amount) internal {
        vm.deal(address(vault), address(vault).balance + amount);
        vault.h_setGasPool(vault.gasPool() + amount);
    }

    /// @dev Calls the vault from `from` with `data`, bubbling a revert. A mock submitter forwards it itself.
    function _exec(address from, bytes memory data) internal {
        if (from != address(this) && from.code.length > 0) {
            RevertingSubmitter(payable(from)).exec(address(vault), data);
            return;
        }
        if (from != address(this)) vm.prank(from);
        (bool ok, bytes memory ret) = address(vault).call(data);
        if (!ok) {
            assembly {
                revert(add(ret, 32), mload(ret))
            }
        }
    }

    /// @dev Submits `data` from `from` and returns the POL `from` received.
    function _refundOf(address from, bytes memory data) internal returns (uint256) {
        uint256 before = from.balance;
        _exec(from, data);
        return from.balance - before;
    }

    function _signersData(uint256[] memory rs, uint256[] memory by) internal returns (bytes memory) {
        SignerSet memory s = _mkSet(rs, _none(), false);
        return abi.encodeCall(vault.updateSigners, (s, _sigs(VaultHashes.hash(s), by)));
    }

    /// @dev The same seven-signer set again with the next nonce, signed by R1..R4 (T = 4).
    function _sameSetData() internal returns (bytes memory) {
        return _signersData(_range(7), _r(1, 2, 3, 4));
    }

    function _capData(uint256 cap_, uint256 daily_) internal view returns (bytes memory) {
        Cap memory c = Cap(vault.nonces(IUsdcVault.MsgKind.Cap) + 1, cap_, daily_);
        return abi.encodeCall(vault.setCap, (c, _sigs(VaultHashes.hash(c), _r(1, 2, 4, 5))));
    }

    function _pauseData(uint256 r) internal view returns (bytes memory) {
        Pause memory p = Pause(vault.pauseNonces(keyOf(r)) + 1, uint64(vm.getBlockTimestamp() + 1 hours));
        (uint8 v, bytes32 rr, bytes32 s) = vm.sign(pkOf(r), vault.hashTypedData(VaultHashes.hash(p)));
        return abi.encodeCall(vault.pause, (p, abi.encodePacked(rr, s, v)));
    }

    function _unpauseData(uint256[] memory by) internal view returns (bytes memory) {
        Unpause memory u = Unpause(vault.nonces(IUsdcVault.MsgKind.Unpause) + 1, false);
        return abi.encodeCall(vault.unpause, (u, _sigs(VaultHashes.hash(u), by)));
    }

    function _removalData(uint256 r, uint256[] memory by) internal view returns (bytes memory) {
        FounderRemoval memory m = FounderRemoval(vault.nonces(IUsdcVault.MsgKind.FounderRemoval) + 1, keyOf(r));
        return abi.encodeCall(vault.requestFounderRemoval, (m, _sigs(VaultHashes.hash(m), by)));
    }

    function _cancelData(uint256 r, uint256[] memory by) internal view returns (bytes memory) {
        FounderRemovalCancel memory m =
            FounderRemovalCancel(vault.nonces(IUsdcVault.MsgKind.FounderRemovalCancel) + 1, keyOf(r));
        return abi.encodeCall(vault.cancelFounderRemoval, (m, _sigs(VaultHashes.hash(m), by)));
    }

    function _whitelistData(uint256[] memory rs, uint256[] memory by) internal view returns (bytes memory) {
        address[] memory l = new address[](rs.length);
        for (uint256 i = 0; i < rs.length; i++) {
            l[i] = keyOf(rs[i]);
        }
        for (uint256 i = 1; i < l.length; i++) {
            for (uint256 j = i; j > 0 && l[j - 1] > l[j]; j--) {
                (l[j - 1], l[j]) = (l[j], l[j - 1]);
            }
        }
        Whitelist memory w = Whitelist(vault.nonces(IUsdcVault.MsgKind.Whitelist) + 1, l);
        return abi.encodeCall(vault.setWhitelist, (w, _sigs(VaultHashes.hash(w), by)));
    }

    function _gp(uint256 fee, uint256 target, uint256 perTx, uint256 price, uint256 perHour)
        internal
        view
        returns (GasParams memory)
    {
        return GasParams(vault.nonces(IUsdcVault.MsgKind.GasParams) + 1, fee, target, perTx, price, perHour);
    }

    function _gasParamsData(GasParams memory g) internal view returns (bytes memory) {
        return abi.encodeCall(vault.setGasParams, (g, _sigs(VaultHashes.hash(g), _r(1, 2, 4, 5))));
    }

    function _defaultGp() internal view returns (GasParams memory) {
        return _gp(0.1 ether, 50 ether, 1 ether, 500 gwei, 2.5 ether);
    }

    function _minDepositData(uint64 nonce, uint256 amount, uint256[] memory by) internal view returns (bytes memory) {
        MinDeposit memory m = MinDeposit(nonce, amount);
        return abi.encodeCall(vault.setMinDeposit, (m, _sigs(VaultHashes.hash(m), by)));
    }

    function _depositWithFee(address user, uint256 amount, uint256 fee) internal {
        usdc.mint(user, amount);
        vm.deal(user, user.balance + fee);
        vm.startPrank(user);
        usdc.approve(address(vault), amount);
        vault.deposit{value: fee}(amount, bytes32(uint256(uint160(user)) + 1), 0);
        vm.stopPrank();
    }

    function _countRefundedLogs(Vm.Log[] memory logs) internal view returns (uint256 n, bool lastOk) {
        for (uint256 i = 0; i < logs.length; i++) {
            if (logs[i].emitter == address(vault) && logs[i].topics[0] == REFUNDED_TOPIC) {
                n++;
                (, lastOk) = abi.decode(logs[i].data, (uint256, bool));
            }
        }
    }

    function test_GasPool_launchParameters() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        assertEq(vault.maxRefundPerTx(), 1 ether);
        assertEq(vault.maxRefundPerHour(), 2.5 ether);
    }

    // ---------------------------------------------------------------- refunds

    function test_Refund_16_1_step11_rotationRefundsRegisteredSubmitter() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
        vm.warp(T0);
        _deposit(alice, 100 * USDC);
        _deposit(bob, 100 * USDC);
        assertEq(vault.gasPool(), 0.2 ether);
        address r1Submitter = makeAddr("r1Submitter");
        _register(1, r1Submitter);
        vm.txGasPrice(40 gwei);

        // R2 rotates its signing key; T = 2 with N = 3
        uint256[] memory pks = new uint256[](3);
        (pks[0], pks[1], pks[2]) = (pkOf(1), altPkOf(2), pkOf(3));
        SignerSet memory s = _mkSetKeys(pks, _r(1, 2, 3), _none(), false);
        bytes memory data = abi.encodeCall(vault.updateSigners, (s, _sigs(VaultHashes.hash(s), _r(1, 2))));

        uint256 before = r1Submitter.balance;
        _exec(r1Submitter, data);
        uint256 refund = r1Submitter.balance - before;

        assertTrue(vault.isSigner(altKeyOf(2)));
        assertFalse(vault.isSigner(keyOf(2)));
        assertGt(refund, 0);
        assertLe(refund, 1 ether);
        assertEq(vault.gasPool(), 0.2 ether - refund);
        assertEq(address(vault).balance, vault.gasPool());
        assertEq(vault.refundedWindow(), refund);
        emit log_named_uint("refund wei (16.1 step 11)", refund);
    }

    function test_Refund_evmWalletItselfRefunded() public {
        _setupPool();
        address w2 = evmWalletOfR(2);
        assertTrue(vault.isRefundEligible(w2));
        vm.txGasPrice(40 gwei);
        uint256 refund = _refundOf(w2, _pauseData(2));
        assertTrue(vault.paused());
        assertGt(refund, 0);
        assertEq(vault.gasPool(), 0.2 ether - refund);
        assertEq(address(vault).balance, vault.gasPool());
    }

    function test_Refund_frontRunnerNotRefunded() public {
        _setupPool();
        vm.txGasPrice(40 gwei);
        bytes memory data = _sameSetData();
        assertFalse(vault.isRefundEligible(stranger));

        assertEq(_refundOf(stranger, data), 0);
        assertEq(vault.signerNonce(), 2);
        assertEq(vault.gasPool(), 0.2 ether);

        vm.prank(sub);
        (bool ok, bytes memory ret) = address(vault).call(data);
        assertFalse(ok);
        assertEq(bytes4(ret), IUsdcVault.BadNonce.selector);
        assertEq(sub.balance, 0);
        assertEq(vault.gasPool(), 0.2 ether);
    }

    function test_Refund_gasPriceCapped() public {
        _setupPool();
        _fundPool(10 ether);
        vm.txGasPrice(800 gwei);
        bytes memory data = _capData(9_000 * USDC, 1_800 * USDC);
        uint256 g0 = gasleft();
        uint256 refund = _refundOf(sub, data);
        uint256 used = g0 - gasleft();
        uint256 gasUsedBound = used + 21_000 + 16 * data.length;
        assertGt(refund, 0);
        assertEq(refund % 500 gwei, 0); // priced at maxRefundGasPrice, not at 800 gwei
        assertLe(refund, gasUsedBound * 500 gwei);
        assertEq(vault.cap(), 9_000 * USDC);
    }

    function test_Refund_perTxAndPerHourCaps() public {
        _setupPool();
        _fundPool(1 ether);
        // submitted by this test contract, which is not eligible: no refund
        _exec(address(this), _gasParamsData(_gp(0.1 ether, 50 ether, 1e13, 500 gwei, 2e13)));
        assertEq(vault.maxRefundPerTx(), 1e13);
        assertEq(vault.maxRefundPerHour(), 2e13);
        vm.txGasPrice(40 gwei);

        assertEq(_refundOf(sub, _sameSetData()), 1e13);
        assertEq(_refundOf(sub, _sameSetData()), 1e13);
        assertEq(vault.refundedWindow(), 2e13);
        uint256 pool = vault.gasPool();
        assertEq(_refundOf(sub, _sameSetData()), 0);
        assertEq(vault.gasPool(), pool);

        vm.warp(T0 + 1 hours);
        assertEq(vault.refundedWindow(), 0);
        assertEq(_refundOf(sub, _sameSetData()), 1e13);
        assertEq(vault.refundedWindow(), 1e13);
        assertEq(address(vault).balance, vault.gasPool());
    }

    function test_Refund_emptyPoolStillApplies() public {
        _setupSeven();
        vm.warp(T0);
        _register(1, sub);
        assertEq(vault.gasPool(), 0);
        vm.txGasPrice(40 gwei);
        vm.recordLogs();
        assertEq(_refundOf(sub, _pauseData(3)), 0);
        (uint256 n,) = _countRefundedLogs(vm.getRecordedLogs());
        assertEq(n, 0);
        assertTrue(vault.paused());
        assertEq(vault.gasPool(), 0);
        assertEq(vault.refundedWindow(), 0);
    }

    function test_Refund_failingReceiverKeepsUpdate() public {
        _setupPool();
        vm.txGasPrice(40 gwei);
        RevertingSubmitter rev = new RevertingSubmitter();
        GasBurningSubmitter burn = new GasBurningSubmitter();
        bytes memory data = _sameSetData();
        uint256 snap = vm.snapshotState();

        // The burning receiver runs first: a call measured after `vm.revertToState` can pay a few hundred gas of
        // cold/warm accounting the first did not (seen once the signer-set code moved into VaultSigLib), which would
        // blur the stipend bound below.
        _register(1, address(burn));
        vm.recordLogs();
        uint256 g0 = gasleft();
        _exec(address(burn), data);
        uint256 gasBurn = g0 - gasleft();
        (uint256 n, bool ok) = _countRefundedLogs(vm.getRecordedLogs());
        assertEq(n, 1);
        assertFalse(ok);
        assertEq(vault.signerNonce(), 2);
        assertEq(vault.gasPool(), 0.2 ether);
        assertEq(vault.refundedWindow(), 0);
        assertEq(address(burn).balance, 0);

        vm.revertToState(snap);
        _register(1, address(rev));
        vm.recordLogs();
        g0 = gasleft();
        _exec(address(rev), data);
        uint256 gasRev = g0 - gasleft();
        (n, ok) = _countRefundedLogs(vm.getRecordedLogs());
        assertEq(n, 1);
        assertFalse(ok);
        assertEq(vault.signerNonce(), 2);
        assertEq(vault.gasPool(), 0.2 ether);
        assertEq(vault.refundedWindow(), 0);
        assertEq(address(rev).balance, 0);
        // the receiver burned the stipend (plus the 2,300 added to a value transfer) and no more
        assertGt(gasBurn, gasRev + vault.REFUND_STIPEND() - 5_000);
        assertLe(gasBurn - gasRev, vault.REFUND_STIPEND() + 2_300);
    }

    function test_Refund_noneForRemovedNodeWallet() public {
        _setupPool();
        address sub7 = makeAddr("sub7");
        _register(7, sub7);
        assertTrue(vault.isRefundEligible(sub7));
        _exec(address(this), _signersData(_range(6), _r(1, 2, 3, 4)));
        assertFalse(vault.isRefundEligible(sub7));
        assertFalse(vault.isRefundEligible(evmWalletOfR(7)));
        assertTrue(vault.isRefundEligible(sub));

        vm.txGasPrice(40 gwei);
        assertEq(_refundOf(sub7, _capData(9_000 * USDC, 1_800 * USDC)), 0);
        assertEq(_refundOf(evmWalletOfR(7), _capData(8_000 * USDC, 1_600 * USDC)), 0);
        assertEq(vault.cap(), 8_000 * USDC);
        assertEq(vault.gasPool(), 0.2 ether);
    }

    function test_Refund_appliesToEveryRefundedCall() public {
        _setupPool();
        _fundPool(1 ether);
        vm.txGasPrice(1 gwei);

        assertGt(_refundOf(sub, _sameSetData()), 0, "updateSigners");
        assertGt(_refundOf(sub, _removalData(3, _r(1, 2, 4, 5))), 0, "requestFounderRemoval");
        assertGt(_refundOf(sub, _cancelData(3, _r(1, 2))), 0, "cancelFounderRemoval");
        assertGt(_refundOf(sub, _whitelistData(_r(1, 2, 3, 4), _r(1, 2))), 0, "setWhitelist");
        assertGt(_refundOf(sub, _capData(9_000 * USDC, 1_800 * USDC)), 0, "setCap");
        assertGt(_refundOf(sub, _pauseData(3)), 0, "pause");
        assertGt(_refundOf(sub, _unpauseData(_r(1, 2, 3, 4, 5))), 0, "unpause");
        assertGt(_refundOf(sub, _gasParamsData(_defaultGp())), 0, "setGasParams");
        uint64 n = vault.nonces(IUsdcVault.MsgKind.MinDeposit) + 1;
        assertGt(_refundOf(sub, _minDepositData(n, 10e6, _r(1, 2, 4, 5))), 0, "setMinDeposit");
        assertEq(address(vault).balance, vault.gasPool());
    }

    function test_Refund_userCallsNotRefunded() public {
        _setupPool();
        vm.txGasPrice(40 gwei);
        // deposit: the fee is added to the pool, nothing comes back
        _depositWithFee(sub, 100 * USDC, 0.1 ether);
        assertEq(sub.balance, 0);
        assertEq(vault.gasPool(), 0.3 ether);
        // claim and queue walk: the pool is below half the target, the reserve a withdrawal never touches
        // (WithdrawalRefund.t.sol)
        Claim memory c = Claim(1, 0, alice, 10 * USDC, bytes32(0), address(0));
        _exec(sub, abi.encodeCall(vault.claim, (c, _sigs(VaultHashes.hash(c), _r(1, 2, 3, 4)))));
        assertTrue(vault.claimed(1));
        _exec(sub, abi.encodeCall(vault.executeQueued, (10)));
        assertEq(sub.balance, 0);
        // setSubmitter by an eligible wallet
        address w1 = evmWalletOfR(1);
        uint256 w1Before = w1.balance;
        _exec(w1, abi.encodeCall(vault.setSubmitter, (makeAddr("other"))));
        assertEq(w1.balance, w1Before);
        assertEq(vault.gasPool(), 0.3 ether);
        assertEq(address(vault).balance, 0.3 ether);
    }

    // ------------------------------------------------------------- submitters

    function test_SetSubmitter_rules() public {
        _setupSeven();
        address acct = makeAddr("acct");

        vm.prank(stranger);
        vm.expectRevert(IUsdcVault.NotEvmWallet.selector);
        vault.setSubmitter(acct);

        vm.prank(evmWalletOfR(1));
        vm.expectRevert(IUsdcVault.BadAddress.selector);
        vault.setSubmitter(address(0));

        vm.expectEmit(true, true, false, false);
        emit IUsdcVault.SubmitterSet(evmWalletOfR(1), acct);
        _register(1, acct);
        assertEq(vault.submitterOf(acct), evmWalletOfR(1));
        assertTrue(vault.isRefundEligible(acct));

        vm.prank(evmWalletOfR(2));
        vm.expectRevert(IUsdcVault.SubmitterTaken.selector);
        vault.setSubmitter(acct);

        // a new registration replaces the wallet's previous submitter
        address acct2 = makeAddr("acct2");
        _register(1, acct2);
        assertEq(vault.submitterOf(acct), address(0));
        assertFalse(vault.isRefundEligible(acct));
        assertTrue(vault.isRefundEligible(acct2));
        // the released account can be taken by another wallet
        _register(2, acct);
        assertEq(vault.submitterOf(acct), evmWalletOfR(2));
    }

    // -------------------------------------------------------------- gas params

    function _expectAboveCap(GasParams memory g, uint8 field) internal {
        bytes memory data = _gasParamsData(g);
        (bool ok, bytes memory ret) = address(vault).call(data);
        assertFalse(ok);
        assertEq(ret, abi.encodeWithSelector(IUsdcVault.GasParamAboveCap.selector, field));
    }

    function test_SetGasParams_hardCaps() public {
        _setupSeven();
        _expectAboveCap(_gp(0.1 ether + 1, 50 ether, 1 ether, 500 gwei, 2.5 ether), 1);
        _expectAboveCap(_gp(0.1 ether, 500 ether + 1, 1 ether, 500 gwei, 2.5 ether), 2);
        _expectAboveCap(_gp(0.1 ether, 50 ether, 5 ether + 1, 500 gwei, 2.5 ether), 3);
        _expectAboveCap(_gp(0.1 ether, 50 ether, 1 ether, 5_000 gwei + 1, 2.5 ether), 4);
        _expectAboveCap(_gp(0.1 ether, 50 ether, 1 ether, 500 gwei, 25 ether + 1), 5);
        assertEq(vault.nonces(IUsdcVault.MsgKind.GasParams), 0);

        GasParams memory g = _gp(0.1 ether, 500 ether, 5 ether, 5_000 gwei, 25 ether);
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.GasParamsSet(1, 0.1 ether, 500 ether, 5 ether, 5_000 gwei, 25 ether);
        _exec(address(this), _gasParamsData(g));
        assertEq(vault.gasFee(), 0.1 ether);
        assertEq(vault.gasPoolTarget(), 500 ether);
        assertEq(vault.maxRefundPerTx(), 5 ether);
        assertEq(vault.maxRefundGasPrice(), 5_000 gwei);
        assertEq(vault.maxRefundPerHour(), 25 ether);
        assertEq(vault.nonces(IUsdcVault.MsgKind.GasParams), 1);

        // replay and too few signatures
        bytes memory replay = _gasParamsData(GasParams(1, 0.1 ether, 50 ether, 1 ether, 500 gwei, 2.5 ether));
        (bool ok, bytes memory ret) = address(vault).call(replay);
        assertFalse(ok);
        assertEq(bytes4(ret), IUsdcVault.BadNonce.selector);
        GasParams memory g2 = _defaultGp();
        bytes[] memory few = _sigs(VaultHashes.hash(g2), _r(1, 2, 3));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 3, 4));
        vault.setGasParams(g2, few);
    }

    function test_SetGasParams_depositFeeRangeFollows() public {
        _setupSeven();
        vm.warp(T0);
        assertEq(vault.gasFee(), vault.MAX_GAS_FEE()); // the fee at launch is the top: a vote can only lower it
        _exec(address(this), _gasParamsData(_gp(0.05 ether, 50 ether, 1 ether, 500 gwei, 2.5 ether)));
        assertEq(vault.currentGasFee(), 0.05 ether);

        usdc.mint(alice, 1_000 * USDC);
        vm.deal(alice, 1 ether);
        vm.startPrank(alice);
        usdc.approve(address(vault), type(uint256).max);
        vm.expectRevert(IUsdcVault.GasFeeOutOfRange.selector);
        vault.deposit{value: 0.0001 ether}(100 * USDC, bytes32(uint256(1)), 0);
        vm.expectRevert(IUsdcVault.GasFeeOutOfRange.selector);
        vault.deposit{value: 0.1 ether}(100 * USDC, bytes32(uint256(1)), 0); // the old fee
        vm.expectRevert(IUsdcVault.GasFeeOutOfRange.selector);
        vault.deposit{value: 0.05 ether + 1}(100 * USDC, bytes32(uint256(1)), 0);
        vault.deposit{value: 0.05 ether}(100 * USDC, bytes32(uint256(1)), 0);
        vm.stopPrank();
        assertEq(vault.gasPool(), 0.05 ether);

        // back to the top, which is inclusive: a deposit with exactly 0.1 POL passes, one unit more does not
        GasParams memory g = GasParams(2, 0.1 ether, 50 ether, 1 ether, 500 gwei, 2.5 ether);
        _exec(address(this), _gasParamsData(g));
        assertEq(vault.gasFee(), 0.1 ether);
        vm.startPrank(alice);
        vm.expectRevert(IUsdcVault.GasFeeOutOfRange.selector);
        vault.deposit{value: 0.1 ether + 1}(100 * USDC, bytes32(uint256(1)), 0);
        vault.deposit{value: 0.1 ether}(100 * USDC, bytes32(uint256(1)), 0);
        vm.stopPrank();
        assertEq(vault.gasPool(), 0.15 ether);
    }

    // ------------------------------------------------------------ min deposit

    function test_SetMinDeposit_appliesAndBounds() public {
        _setupPool();
        assertEq(vault.minDeposit(), 5e6);
        vm.txGasPrice(40 gwei);

        vm.expectEmit(false, false, false, true);
        emit IUsdcVault.MinDepositSet(10e6);
        uint256 refund = _refundOf(sub, _minDepositData(1, 10e6, _r(1, 2, 4, 5)));
        assertGt(refund, 0);
        assertEq(vault.minDeposit(), 10e6);
        assertEq(vault.nonces(IUsdcVault.MsgKind.MinDeposit), 1);

        usdc.mint(alice, 100 * USDC);
        vm.deal(alice, 1 ether);
        vm.startPrank(alice);
        usdc.approve(address(vault), type(uint256).max);
        vm.expectRevert(IUsdcVault.BelowMinDeposit.selector);
        vault.deposit{value: 0.1 ether}(9e6, bytes32(uint256(1)), 0);
        vault.deposit{value: 0.1 ether}(10e6, bytes32(uint256(1)), 0);
        vm.stopPrank();

        MinDeposit memory lo = MinDeposit(2, 0.5e6);
        bytes[] memory sigsLo = _sigs(VaultHashes.hash(lo), _r(1, 2, 4, 5));
        vm.expectRevert(IUsdcVault.BadAmount.selector);
        vault.setMinDeposit(lo, sigsLo);
        MinDeposit memory hi = MinDeposit(2, 1_001e6);
        bytes[] memory sigsHi = _sigs(VaultHashes.hash(hi), _r(1, 2, 4, 5));
        vm.expectRevert(IUsdcVault.BadAmount.selector);
        vault.setMinDeposit(hi, sigsHi);

        MinDeposit memory replay = MinDeposit(1, 20e6);
        bytes[] memory sigsReplay = _sigs(VaultHashes.hash(replay), _r(1, 2, 4, 5));
        vm.expectRevert(IUsdcVault.BadNonce.selector);
        vault.setMinDeposit(replay, sigsReplay);

        MinDeposit memory few = MinDeposit(2, 20e6);
        bytes[] memory sigsFew = _sigs(VaultHashes.hash(few), _r(1, 2, 4));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 3, 4));
        vault.setMinDeposit(few, sigsFew);

        // the bounds themselves are accepted
        _exec(address(this), _minDepositData(2, 1e6, _r(1, 2, 4, 5)));
        assertEq(vault.minDeposit(), 1e6);
        _exec(address(this), _minDepositData(3, 1_000e6, _r(1, 2, 4, 5)));
        assertEq(vault.minDeposit(), 1_000e6);
    }
}
