// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {console} from "forge-std/Test.sol";
import {VaultTestBase} from "../test/utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {MockUsdc} from "../src/mocks/MockUsdc.sol";
import {Claim, VaultHashes} from "../src/lib/VaultTypes.sol";

/// @notice Refuses transfers to a blacklisted address, as Circle's USDC does.
contract BlacklistUsdc is MockUsdc {
    mapping(address => bool) public blacklisted;

    function setBlacklisted(address a, bool v) external {
        blacklisted[a] = v;
    }

    function transfer(address to, uint256 value) public override returns (bool) {
        require(!blacklisted[to], "Blacklistable: account is blacklisted");
        return super.transfer(to, value);
    }
}

/// @notice Stress of the vault's queue (not part of the green suite: `FOUNDRY_TEST=stress forge test`). The tests named
///         `test_FAULT_*` assert what the vault should do and FAIL while the fault is open.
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

    /// @dev One withdrawal of `dailyCap` to an address the token refuses is queued and never paid, yet `claim` reserves
    ///      its room for ever: no direct claim is paid at once again, and while paused every small claim is refused.
    function _stuckReserve() internal {
        _start();
        _is(_nonWl(refused, 2_000 * USDC), IUsdcVault.ClaimOutcome.Queued);
        vm.warp(T0 + 400 days);
        assertEq(vault.executeQueued(10), 0);
        assertEq(vault.windowTotal(), 0);
    }

    function test_FAULT_S1_2_refusedHeadReservesTheDailyCapForEver() public {
        _stuckReserve();
        _is(_wl(alice, 5 * USDC), IUsdcVault.ClaimOutcome.Paid);
    }

    function test_FAULT_S1_2_refusedHeadStopsSmallClaimsWhilePaused() public {
        _stuckReserve();
        vault.h_setPaused(true);
        _is(_wl(alice, 5 * USDC), IUsdcVault.ClaimOutcome.Paid);
    }

    /// @dev The same at the launch set, where every signature is whitelisted and no claim is delayed: the attacker uses up the day's
    ///      cap with withdrawals to itself (its money comes back), and the refused one is queued behind them.
    function test_FAULT_S1_2_refusedHeadWithTheWhitelistToo() public {
        _start();
        _is(_wl(mallory, 2_000 * USDC), IUsdcVault.ClaimOutcome.Paid);
        _is(_wl(refused, 2_000 * USDC), IUsdcVault.ClaimOutcome.Queued);
        vm.warp(T0 + 400 days);
        assertEq(vault.executeQueued(10), 0);
        _is(_wl(alice, 5 * USDC), IUsdcVault.ClaimOutcome.Paid);
    }

    /// @dev Control: with the recipient accepted again the same claims are paid.
    function test_controlTheSameQueueIsPaidWhenNobodyIsRefused() public {
        _start();
        _nonWl(refused, 2_000 * USDC);
        BlacklistUsdc(address(usdc)).setBlacklisted(refused, false);
        vm.warp(T0 + 400 days);
        assertEq(vault.executeQueued(10), 1);
        vm.warp(T0 + 402 days);
        _is(_wl(alice, 5 * USDC), IUsdcVault.ClaimOutcome.Paid);
    }

    /// @dev The gas of `executeQueued` over n entries, all behind one refused entry at the head. `queueHead` never passes it, so
    ///      every later call walks all of them again, paid or not.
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
        assertEq(vault.queueHead(), 0);
        // the next user's claim: queued, 24 hours pass, somebody executes the queue
        _is(_nonWl(alice, 1_001 * USDC), IUsdcVault.ClaimOutcome.Queued);
        _day();
        _cool();
        uint256 g = gasleft();
        paid = vault.executeQueued(type(uint256).max);
        gasUsed = g - gasleft();
    }

    function test_gasPerPaidEntryBehindARefusedHead() public {
        (uint256 g, uint256 paid) = _behindRefusedHead(400, mallory);
        assertEq(paid, 1);
        console.log("paid entries 400, executeQueued gas", g);
        console.log("entries that fill a block of 45M gas", BLOCK_GAS * 400 / g);
    }

    function test_gasPerRefusedEntryAtTheHead() public {
        (uint256 g, uint256 paid) = _behindRefusedHead(140, refused);
        assertEq(paid, 1);
        console.log("refused entries 141, executeQueued gas", g);
        console.log("entries that fill a block of 45M gas", BLOCK_GAS * 141 / g);
    }

    /// @dev A user's queued claim behind many small withdrawals to a refused address is out of reach of any transaction: no call
    ///      skips or removes an entry, and the withdrawal is already marked claimed.
    function test_FAULT_S1_3_queuedClaimsStayPayableBehindRefusedOnes() public {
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
        try vault.executeQueued{gas: BLOCK_GAS}(type(uint256).max) {} catch {}
        for (uint256 k = 0; k < 3; k++) {
            try vault.executeQueued{gas: BLOCK_GAS}(1_000 * (k + 1)) {} catch {}
        }
        assertEq(usdc.balanceOf(alice), 1_001 * USDC, "the user's claim is out of reach");
    }
}
