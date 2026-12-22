// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {Whitelist, VaultHashes} from "../src/lib/VaultTypes.sol";

contract WhitelistTest is VaultTestBase {
    function _list(uint256[] memory rs) internal pure returns (address[] memory l) {
        l = new address[](rs.length);
        for (uint256 i = 0; i < rs.length; i++) {
            l[i] = keyOf(rs[i]);
        }
        for (uint256 i = 1; i < l.length; i++) {
            for (uint256 j = i; j > 0 && l[j - 1] > l[j]; j--) {
                (l[j - 1], l[j]) = (l[j], l[j - 1]);
            }
        }
    }

    function _set(uint64 nonce, address[] memory l, uint256[] memory by) internal {
        Whitelist memory w = Whitelist(nonce, l);
        vault.setWhitelist(w, _sigs(VaultHashes.hash(w), by));
    }

    function test_Whitelist_normalModeFounderMajority() public {
        _setupSeven();
        assertTrue(vault.isWhitelisted(keyOf(3)));
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.WhitelistSet(1, uint64(block.timestamp));
        _set(1, _list(_r(1, 2, 4)), _r(1, 2));
        assertTrue(vault.isWhitelisted(keyOf(1)));
        assertTrue(vault.isWhitelisted(keyOf(4)));
        assertFalse(vault.isWhitelisted(keyOf(3)));
        assertEq(vault.whitelist().length, 3);
        assertEq(vault.nonces(IUsdcVault.MsgKind.Whitelist), 1);
    }

    function test_Whitelist_nonFounderSigsDoNotCount() public {
        _setupSeven();
        Whitelist memory w = Whitelist(1, _list(_r(1, 2, 4)));
        bytes[] memory sigs = _sigs(VaultHashes.hash(w), _r(1, 4, 5, 6));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 1, 2));
        vault.setWhitelist(w, sigs);
    }

    function test_Whitelist_fallbackAfter30DaysBelowTwoFounders() public {
        _setupSeven();
        // signers R1,R4,R5,R6,R7: only R1 is still a founder
        _setSigners(_r(1, 4, 5, 6, 7), _r(1, 2, 3, 4), _none(), false);
        uint64 t = vault.foundersBelowTwoSince();
        assertEq(t, uint64(block.timestamp));
        assertEq(vault.foundersInSet(), 1);

        // still normal mode one second before: R1 alone is the founder majority, immediate
        vm.warp(t + 30 days - 1);
        _set(1, _list(_r(1, 4)), _r(1));
        assertTrue(vault.isWhitelisted(keyOf(4)));
        assertFalse(vault.isWhitelisted(keyOf(2)));

        // fallback mode: R1 alone no longer enough, n/2+1 = 3 signatures, pending for 7 days
        vm.warp(t + 30 days);
        Whitelist memory w = Whitelist(2, _list(_r(5, 6)));
        bytes[] memory few = _sigs(VaultHashes.hash(w), _r(1));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 1, 3));
        vault.setWhitelist(w, few);

        uint64 eff = uint64(block.timestamp + 7 days);
        vm.expectEmit(true, false, false, true);
        emit IUsdcVault.WhitelistSet(2, eff);
        vault.setWhitelist(w, _sigs(VaultHashes.hash(w), _r(4, 5, 6)));
        (address[] memory pl, uint64 at) = vault.pendingWhitelist();
        assertEq(at, eff);
        assertEq(pl.length, 2);
        assertEq(pl[0], w.whitelist[0]);
        assertTrue(vault.isWhitelisted(keyOf(4)));
        assertFalse(vault.isWhitelisted(keyOf(5)));

        vm.warp(eff - 1);
        vault.pokePending();
        assertTrue(vault.isWhitelisted(keyOf(4)));

        vm.warp(eff);
        vault.pokePending();
        assertTrue(vault.isWhitelisted(keyOf(5)));
        assertTrue(vault.isWhitelisted(keyOf(6)));
        assertFalse(vault.isWhitelisted(keyOf(4)));
        (pl, at) = vault.pendingWhitelist();
        assertEq(at, 0);
        assertEq(pl.length, 0);
        assertEq(vault.whitelist().length, 2);
    }

    function test_Whitelist_pendingAppliedLazilyByDeposit() public {
        _setupSeven();
        _setSigners(_r(1, 4, 5, 6, 7), _r(1, 2, 3, 4), _none(), false);
        vm.warp(vault.foundersBelowTwoSince() + 30 days);
        _set(1, _list(_r(5, 6)), _r(4, 5, 6));
        vm.warp(block.timestamp + 7 days);
        assertFalse(vault.isWhitelisted(keyOf(5)));
        _deposit(makeAddr("u"), 10 * USDC);
        assertTrue(vault.isWhitelisted(keyOf(5)));
    }

    function test_Whitelist_pendingAppliedByUpdateSigners() public {
        _setupSeven();
        _setSigners(_r(1, 4, 5, 6, 7), _r(1, 2, 3, 4), _none(), false);
        vm.warp(vault.foundersBelowTwoSince() + 30 days);
        _set(1, _list(_r(5, 6)), _r(4, 5, 6));
        vm.warp(block.timestamp + 7 days);
        assertFalse(vault.isWhitelisted(keyOf(5)));
        _setSigners(_r(1, 4, 5, 6, 7, 2), _r(4, 5, 6), _none(), false);
        assertTrue(vault.isWhitelisted(keyOf(5)));
        assertFalse(vault.isWhitelisted(keyOf(4)));
    }

    function test_Whitelist_revertsUnsortedOrTooLong() public {
        _setupSeven();
        bytes[] memory none = new bytes[](0);
        address a = address(0x1000);
        address b = address(0x2000);

        address[] memory l = new address[](2);
        (l[0], l[1]) = (b, a);
        vm.expectRevert(IUsdcVault.BadWhitelist.selector);
        vault.setWhitelist(Whitelist(1, l), none);

        (l[0], l[1]) = (a, a);
        vm.expectRevert(IUsdcVault.BadWhitelist.selector);
        vault.setWhitelist(Whitelist(1, l), none);

        l = new address[](65);
        for (uint256 i = 0; i < 65; i++) {
            l[i] = address(uint160(0x1000 + i));
        }
        vm.expectRevert(IUsdcVault.BadWhitelist.selector);
        vault.setWhitelist(Whitelist(1, l), none);

        l = new address[](2);
        (l[0], l[1]) = (address(0), a);
        vm.expectRevert(IUsdcVault.BadWhitelist.selector);
        vault.setWhitelist(Whitelist(1, l), none);
    }

    function test_Whitelist_badNonceReverts() public {
        _setupSeven();
        Whitelist memory w = Whitelist(2, _list(_r(1, 2)));
        bytes[] memory sigs = _sigs(VaultHashes.hash(w), _r(1, 2));
        vm.expectRevert(IUsdcVault.BadNonce.selector);
        vault.setWhitelist(w, sigs);
    }
}
