// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {SafeERC20} from "@openzeppelin/contracts/token/ERC20/utils/SafeERC20.sol";
import {IUsdcVault, IUsdcVaultSuccessor} from "../interfaces/IUsdcVault.sol";

/// @notice Payout of `kind 1` (migration) claims of `UsdcVault` (spec 6.3, 8.10, H7, M9), kept out of the vault to
///         stay under the EIP-170 size limit. An external function, linked at deploy and reached by DELEGATECALL from
///         the vault only: the code is fixed like the vault's, holds no state and writes no storage.
library MigrationLib {
    using SafeERC20 for IERC20;

    uint256 internal constant MIGRATION_FALLBACK = 30 days;
    /// @dev Gas given to the target's `depositFromMigration`: fixed, so that the outcome of a payout does not depend
    ///      on the gas its caller sends (F1-4). A target that needs more pulls nothing and the fallback is paid.
    uint256 internal constant TARGET_GAS = 1_000_000;
    /// @dev Least gas left before the target is called: TARGET_GAS by the 63/64 rule, and the rest of the payout.
    uint256 internal constant GAS_BEFORE_TARGET = 1_250_000;

    /// @dev Pays a `kind 1` claim whose effects (user funds, rolling window) the vault has already applied.
    ///      To the target through `depositFromMigration(amount, creditsTo)` when `q.to` is the registered target,
    ///      `migrationTime` has passed and the claim was first seen less than MIGRATION_FALLBACK ago. The allowance
    ///      is set to `amount` for the call only and reset to 0; the target is called with TARGET_GAS, never less
    ///      (`LowGas`); the pull is measured on the vault balance:
    ///      all of it → `MigratedToTarget`; nothing (target unset, not effective, refusing, reverting, approve
    ///      refused) → paid to `fallbackTo` as a normal claim, `MigrationFallbackPaid`; part of it → reverts
    ///      `MigrationPartialPull`. A refused fallback transfer reverts. The vault runs this in a call frame of its
    ///      own (`payMigration`): a revert undoes everything and the claim is queued, or stays queued.
    function pay(IERC20 usdc, address target, uint64 migrationTime, IUsdcVault.QueuedClaim calldata q) external {
        uint256 amount = q.amount;
        if (
            target != address(0) && q.to == target && block.timestamp >= migrationTime
                && block.timestamp < q.firstSeen + MIGRATION_FALLBACK
        ) {
            uint256 before = usdc.balanceOf(address(this));
            if (_tryCall(usdc, abi.encodeCall(IERC20.approve, (target, amount)))) {
                bytes memory data = abi.encodeCall(IUsdcVaultSuccessor.depositFromMigration, (amount, q.creditsTo));
                if (gasleft() < GAS_BEFORE_TARGET) revert IUsdcVault.LowGas();
                assembly ("memory-safe") {
                    // no return data copied: a target cannot grief with a large revert payload
                    pop(call(TARGET_GAS, target, 0, add(data, 32), mload(data), 0, 0))
                }
                usdc.forceApprove(target, 0);
            }
            uint256 left = usdc.balanceOf(address(this));
            uint256 pulled = left < before ? before - left : 0;
            if (pulled == amount) {
                emit IUsdcVault.MigratedToTarget(q.withdrawalId, target, amount, q.creditsTo);
                emit IUsdcVault.Claimed(q.withdrawalId, 1, target, amount);
                return;
            }
            if (pulled != 0) revert IUsdcVault.MigrationPartialPull();
        }
        address fallbackTo = q.fallbackTo;
        emit IUsdcVault.MigrationFallbackPaid(q.withdrawalId, fallbackTo, amount);
        emit IUsdcVault.Claimed(q.withdrawalId, 1, fallbackTo, amount);
        usdc.safeTransfer(fallbackTo, amount);
    }

    /// @dev A token call that never reverts: true as OZ 5.2 `trySafeTransfer` (no return data only from a contract,
    ///      else a single word equal to 1).
    function _tryCall(IERC20 token, bytes memory data) private returns (bool) {
        (bool success, bytes memory ret) = address(token).call(data);
        return success
            && (ret.length == 0 ? address(token).code.length > 0 : ret.length >= 32 && abi.decode(ret, (uint256)) == 1);
    }
}
