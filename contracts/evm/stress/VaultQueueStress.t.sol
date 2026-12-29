// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {console} from "forge-std/Test.sol";
import {VaultTestBase} from "../test/utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {BlacklistUsdc} from "../test/mocks/BlacklistUsdc.sol";
import {Claim, VaultHashes} from "../src/lib/VaultTypes.sol";

/// @notice Stress of the vault's queue (not part of the ordinary suite: `FOUNDRY_TEST=stress forge test`). The faults
///         S1-2 and S1-3 it found are closed; their quick tests are test/QueueAside.t.sol.
contract VaultQueueStress is VaultTestBase {
    address internal alice = makeAddr("alice");
    address internal mallory = makeAddr("mallory");
    address internal refused = makeAddr("on Circle's blacklist");

    uint64 internal nextId;
    uint256 internal constant T0 = 1_000 hours;
    /// @dev Polygon PoS: a block of 45M gas when this was written; one transaction can never use more than a block.
    uint256 internal constant BLOCK_GAS = 45_000_000;

    /// @dev Storage read as in a new transaction (the cheatcode is missing in the interface of forge-std 1.9.4).
    function _cool() internal {
        (bool ok,) = address(vm).call(abi.encodeWithSignature("cool(address)", address(vault)));
        (bool ok2,) = address(vm).call(abi.encodeWithSignature("cool(address)", address(usdc)));
        require(ok && ok2, "cool");
    }

    uint256 internal time = T0; // via-IR may re-use `block.timestamp` read before a warp

    function _day() internal {
        time += 25 hours;
        vm.warp(time);
    }

    function _claimAs(address to, uint256 amount, uint256[] memory by) internal returns (IUsdcVault.ClaimOutcome) {
        Claim memory c = Claim(nextId++, 0, to, amount, bytes32(0), address(0));
        return vault.claim(c, _sigs(VaultHashes.hash(c), by));
    }

    /// @dev T valid signatures without a whitelist majority: whoever submits a claim picks which of the published
    ///      signatures it sends.
    function _nonWl(address to, uint256 amount) internal returns (IUsdcVault.ClaimOutcome) {
        return _claimAs(to, amount, _r(4, 5, 6, 7));
    }

    function _wl(address to, uint256 amount) internal returns (IUsdcVault.ClaimOutcome) {
        return _claimAs(to, amount, _r(1, 2, 4, 6));
    }

    function _start() internal {
        _setupSeven(); // cap 10,000, dailyCap 2,000
        vm.warp(T0);
        vm.etch(address(usdc), address(new BlacklistUsdc()).code); // the same storage, one mapping more
        _deposit(alice, 9_000 * USDC);
        BlacklistUsdc(address(usdc)).setBlacklisted(refused, true);
    }

    function _is(IUsdcVault.ClaimOutcome o, IUsdcVault.ClaimOutcome want) internal pure {
        assertEq(uint8(o), uint8(want));
    }

    /// @dev The gas of `executeQueued` over n entries behind one refused entry at the head, which was set aside and passed
    ///      by an earlier call: the later call does not walk the paid entries again.
    function _behindRefusedHead(uint256 n, address to) internal returns (uint256 gasUsed, uint256 paid) {
        _start();
        _nonWl(mallory, 1_000 * USDC); // the undelayed allowance is used up: the next ones are queued
        _nonWl(refused, 5 * USDC); // the head, for the least withdrawal
        for (uint256 i = 0; i < n; i++) {
            if (i % 150 == 149) {
                _day();
                vault.executeQueued(type(uint256).max);
                _nonWl(mallory, 1_000 * USDC);
                _deposit(alice, 1_800 * USDC);
            }
            _is(_nonWl(to, 5 * USDC), IUsdcVault.ClaimOutcome.Queued);
        }
        _day();
        vault.executeQueued(type(uint256).max);
        assertEq(vault.queueHead(), n + 1);
        // the next user's claim: queued, 24 hours pass, somebody executes the queue
        _is(_nonWl(alice, 1_001 * USDC), IUsdcVault.ClaimOutcome.Queued);
        _day();
        _cool();
        uint256 g = gasleft();
        paid = vault.executeQueued(type(uint256).max);
        gasUsed = g - gasleft();
    }

    /// @dev The ordinary calls, each as a transaction of its own (cold storage), for a before and after of a change.
    function test_gasOfTheOrdinaryCalls() public {
        _start();
        uint256 g;
        _cool();
        g = gasleft();
        _is(_wl(alice, 5 * USDC), IUsdcVault.ClaimOutcome.Paid);
        console.log("claim paid at once, empty queue (with 4 signatures made in the test)", g - gasleft());
        _wl(mallory, 1_995 * USDC); // the day's cap is used up
        for (uint256 i = 0; i < 10; i++) {
            _is(_wl(alice, 100 * USDC), IUsdcVault.ClaimOutcome.Queued);
        }
        _cool();
        g = gasleft();
        _is(_wl(alice, 100 * USDC), IUsdcVault.ClaimOutcome.Queued);
        console.log("claim queued behind 10 entries", g - gasleft());
        _day();
        _cool();
        g = gasleft();
        assertEq(vault.executeQueued(1), 1);
        console.log("executeQueued(1) paying 1", g - gasleft());
        _cool();
        g = gasleft();
        assertEq(vault.executeQueued(10), 10);
        console.log("executeQueued(10) paying 10", g - gasleft());
        _cool();
        g = gasleft();
        assertEq(vault.executeQueued(10), 0);
        console.log("executeQueued(10) on an empty queue", g - gasleft());
        // 16 locked entries at the head: what `claim` scans for the reserve
        _day();
        _is(_nonWl(mallory, 1_000 * USDC), IUsdcVault.ClaimOutcome.Paid);
        for (uint256 i = 0; i < 16; i++) {
            _is(_nonWl(alice, 5 * USDC), IUsdcVault.ClaimOutcome.Queued);
        }
        _cool();
        g = gasleft();
        _is(_wl(alice, 5 * USDC), IUsdcVault.ClaimOutcome.Paid);
        console.log("claim paid at once behind 16 locked entries", g - gasleft());
    }

    function test_gasBehindPaidEntriesAndARefusedHead() public {
        (uint256 g, uint256 paid) = _behindRefusedHead(400, mallory);
        assertEq(paid, 1);
        console.log("400 paid entries and a refused head before the claim, executeQueued gas", g);
    }

    function test_gasBehindRefusedEntries() public {
        (uint256 g, uint256 paid) = _behindRefusedHead(140, refused);
        assertEq(paid, 1);
        console.log("141 refused entries before the claim, executeQueued gas", g);
    }

    /// @dev The first walk over refused entries, which sets them aside: the gas of each, and how many fit a block.
    function test_gasOfSettingRefusedEntriesAside() public {
        _start();
        _nonWl(mallory, 1_000 * USDC);
        for (uint256 i = 0; i < 140; i++) {
            _is(_nonWl(refused, 5 * USDC), IUsdcVault.ClaimOutcome.Queued);
        }
        _day();
        _cool();
        uint256 g = gasleft();
        assertEq(vault.executeQueued(type(uint256).max), 0);
        g -= gasleft();
        assertEq(vault.queueHead(), 140);
        console.log("140 refused entries set aside, executeQueued gas", g);
        console.log("entries one call of 45M gas sets aside", BLOCK_GAS * 140 / g);
    }

    /// @dev S1-3: a user's queued claim behind 2,500 small withdrawals to a refused address is paid by its index within a
    ///      fixed amount of gas, and calls of one block's gas at most move the head over all of them.
    function test_S1_3_queuedClaimsStayPayableBehindRefusedOnes() public {
        _start();
        vault.h_setCaps(1_000_000 * USDC, 200_000 * USDC);
        _deposit(alice, 50_000 * USDC);
        _nonWl(mallory, 1_000 * USDC);
        for (uint256 i = 0; i < 2_500; i++) {
            _nonWl(refused, 5 * USDC);
        }
        uint64 victim = nextId;
        _is(_nonWl(alice, 1_001 * USDC), IUsdcVault.ClaimOutcome.Queued);
        vm.warp(T0 + 30 days);
        assertTrue(vault.claimed(victim));
        _cool();
        uint256 g = gasleft();
        assertEq(vault.executeQueuedFrom{gas: 1_000_000}(2_500, 1), 1);
        console.log("the claim behind 2,500 refused entries, paid by its index, gas", g - gasleft());
        assertEq(usdc.balanceOf(alice), 1_001 * USDC);
        assertEq(vault.queueHead(), 0);
        uint256 calls;
        while (vault.queueHead() < 2_501) {
            _cool();
            vault.executeQueued{gas: BLOCK_GAS}(1_000);
            calls++;
        }
        assertEq(calls, 3);
        // a later claim from the head: nothing before it is walked again
        _is(_nonWl(alice, 1_001 * USDC), IUsdcVault.ClaimOutcome.Queued);
        vm.warp(T0 + 32 days);
        _cool();
        g = gasleft();
        assertEq(vault.executeQueued{gas: 1_000_000}(10), 1);
        console.log("a later claim, executeQueued from the head, gas", g - gasleft());
    }
}
