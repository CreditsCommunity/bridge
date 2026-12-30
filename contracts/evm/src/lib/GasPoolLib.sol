// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {IUsdcVault} from "../interfaces/IUsdcVault.sol";
import {GasParams} from "./VaultTypes.sol";

/// @notice POL gas pool of the vault: parameters, submitters and refunds (spec 6.3 gas pool, D13, F6).
struct GasPoolState {
    uint256 pool; // `gasPool`: an internal counter, address(vault).balance >= pool (I20)
    uint256 gasFee;
    uint256 gasPoolTarget;
    uint256 maxRefundPerTx;
    uint256 maxRefundGasPrice;
    uint256 maxRefundPerHour;
    uint64 refundHour; // block.timestamp / 1 hours of `refundAmount`
    uint192 refundAmount; // refunds paid during `refundHour`
    /// @dev Reverse of `evmWalletOf` for the node wallets in the current set, kept by the vault.
    mapping(address => bytes32) nodeWalletOfEvmWallet;
    mapping(address => address) submitterOf; // submitter account => the Polygon wallet that registered it
    mapping(address => address) submitterByWallet; // Polygon wallet => its current submitter account
}

/// @notice Gas pool logic of `UsdcVault`, kept out of the vault to stay under the EIP-170 size limit. External
///         functions, linked at deploy and reached by DELEGATECALL from the vault only: the code is fixed like the
///         vault's, holds no state, and touches only the `GasPoolState` the vault passes in.
library GasPoolLib {
    uint256 internal constant REFUND_STIPEND = 50_000;
    uint256 internal constant MAX_GAS_FEE = 0.1 ether;
    uint256 internal constant MAX_GAS_POOL_TARGET = 500 ether;
    uint256 internal constant MAX_REFUND_PER_TX = 5 ether;
    uint256 internal constant MAX_REFUND_GAS_PRICE = 5_000 gwei;
    uint256 internal constant MAX_REFUND_PER_HOUR = 25 ether;

    function refundedWindow(GasPoolState storage g) internal view returns (uint256) {
        return g.refundHour == block.timestamp / 1 hours ? g.refundAmount : 0;
    }

    /// @dev `account` is the Polygon wallet of a node wallet in the current set, or the submitter it registered.
    function isEligible(GasPoolState storage g, address account) internal view returns (bool) {
        return
            g.nodeWalletOfEvmWallet[account] != bytes32(0)
                || g.nodeWalletOfEvmWallet[g.submitterOf[account]] != bytes32(0);
    }

    /// @dev Refunds `msg.sender` for `gasUsed` (measured by the vault, with 21,000 + 16 x calldata bytes added):
    ///      min(gasUsed x min(tx.gasprice, maxRefundGasPrice), maxRefundPerTx, pool, maxRefundPerHour -
    ///      refundedWindow). That is a signed update (`payments` = 0). A withdrawal (`payments` = 1 for a claim, or
    ///      the queued entries a walk paid) is also at most MAX_GAS_FEE a payment, and leaves half of gasPoolTarget
    ///      in the pool and half of maxRefundPerHour in the hour to the updates. Effects before the transfer, which
    ///      forwards REFUND_STIPEND gas and copies no return data; a failed transfer restores both and never reverts.
    function refund(GasPoolState storage g, uint256 gasUsed, uint256 payments) external {
        address to = msg.sender;
        if (!isEligible(g, to)) return;
        uint256 price = tx.gasprice;
        if (price > g.maxRefundGasPrice) price = g.maxRefundGasPrice;
        uint256 amount = gasUsed * price;
        if (amount > g.maxRefundPerTx) amount = g.maxRefundPerTx;
        uint256 pool = g.pool;
        uint256 perHour = g.maxRefundPerHour;
        uint256 reserve;
        if (payments != 0) {
            if (amount > payments * MAX_GAS_FEE) amount = payments * MAX_GAS_FEE;
            reserve = g.gasPoolTarget / 2;
            perHour /= 2;
        }
        uint256 spare = pool > reserve ? pool - reserve : 0;
        if (amount > spare) amount = spare;
        uint256 window = refundedWindow(g);
        uint256 room = perHour > window ? perHour - window : 0;
        if (amount > room) amount = room;
        if (amount == 0) return;

        g.pool = pool - amount;
        g.refundHour = uint64(block.timestamp / 1 hours);
        g.refundAmount = uint192(window + amount);
        bool ok;
        assembly {
            ok := call(REFUND_STIPEND, to, amount, 0, 0, 0, 0)
        }
        if (!ok) {
            g.pool = pool;
            g.refundAmount = uint192(window);
        }
        emit IUsdcVault.Refunded(to, amount, ok);
    }

    /// @dev `msg.sender`, the Polygon wallet of a node wallet in the current set, registers `account` as its
    ///      submitter, replacing its previous one (F6).
    function setSubmitter(GasPoolState storage g, address account) external {
        address wallet = msg.sender;
        if (g.nodeWalletOfEvmWallet[wallet] == bytes32(0)) revert IUsdcVault.NotEvmWallet();
        if (account == address(0)) revert IUsdcVault.BadAddress();
        address owner = g.submitterOf[account];
        if (owner != address(0) && owner != wallet) revert IUsdcVault.SubmitterTaken();
        delete g.submitterOf[g.submitterByWallet[wallet]];
        g.submitterOf[account] = wallet;
        g.submitterByWallet[wallet] = account;
        emit IUsdcVault.SubmitterSet(wallet, account);
    }

    /// @dev Applies signed gas parameters within the hard caps (D13). The vault checks nonce and signatures first.
    function setParams(GasPoolState storage g, GasParams calldata p) external {
        if (p.gasFee > MAX_GAS_FEE) revert IUsdcVault.GasParamAboveCap(1);
        if (p.gasPoolTarget > MAX_GAS_POOL_TARGET) revert IUsdcVault.GasParamAboveCap(2);
        if (p.maxRefundPerTx > MAX_REFUND_PER_TX) revert IUsdcVault.GasParamAboveCap(3);
        if (p.maxRefundGasPrice > MAX_REFUND_GAS_PRICE) revert IUsdcVault.GasParamAboveCap(4);
        if (p.maxRefundPerHour > MAX_REFUND_PER_HOUR) revert IUsdcVault.GasParamAboveCap(5);
        g.gasFee = p.gasFee;
        g.gasPoolTarget = p.gasPoolTarget;
        g.maxRefundPerTx = p.maxRefundPerTx;
        g.maxRefundGasPrice = p.maxRefundGasPrice;
        g.maxRefundPerHour = p.maxRefundPerHour;
        emit IUsdcVault.GasParamsSet(
            p.nonce, p.gasFee, p.gasPoolTarget, p.maxRefundPerTx, p.maxRefundGasPrice, p.maxRefundPerHour
        );
    }
}
