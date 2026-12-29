// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {SignerSet, VaultHashes} from "../src/lib/VaultTypes.sol";

contract SignersTest is VaultTestBase {
    function setUp() public {
        _deploy(3, 10_000 * USDC, 2_000 * USDC);
    }

    function _set(uint256[] memory rs) internal returns (SignerSet memory) {
        return _mkSet(rs, _none(), false);
    }

    function test_Threshold_tableByN() public {
        uint256[8] memory ns = [uint256(3), 4, 5, 6, 7, 12, 13, 64];
        uint256[8] memory th = [uint256(2), 3, 3, 4, 4, 7, 7, 7];
        uint256[8] memory un = [uint256(2), 3, 4, 4, 5, 8, 9, 43];
        for (uint256 i = 0; i < ns.length; i++) {
            if (ns[i] > 3) {
                // grow with enough signatures from the current set (R1..R3 stay members)
                uint256 need = vault.signerCount() / 2 + 1; // C-3: a set change needs a majority
                uint256[] memory by = new uint256[](need);
                for (uint256 k = 0; k < need; k++) {
                    by[k] = k + 1;
                }
                if (need > vault.signerCount()) revert("setup");
                _setSigners(_range(ns[i]), by, _none(), false);
            }
            assertEq(vault.signerCount(), ns[i]);
            assertEq(vault.threshold(), th[i], "threshold");
            assertEq(vault.unpauseThreshold(), un[i], "unpauseThreshold");
        }
    }

    /// C-3: from N = 14 the threshold (7) is below the majority (8); 7 signers cannot install a set.
    function test_UpdateSigners_needsMajorityNotThreshold_C3() public {
        _setSigners(_range(7), _r(1, 2), _none(), false);
        _setSigners(_range(14), _r(1, 2, 3, 4), _none(), false);
        assertEq(vault.signerCount(), 14);
        assertEq(vault.threshold(), 7);
        // seven colluders sign a set made of themselves
        SignerSet memory own = _mkSet(_range(7), _none(), false);
        bytes[] memory seven = _sigs(VaultHashes.hash(own), _r(1, 2, 3, 4, 5, 6, 7));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 7, 8));
        vault.updateSigners(own, seven);
        assertEq(vault.signerNonce(), 2);
        assertEq(vault.signerCount(), 14);
        // eight is the majority and goes through
        bytes[] memory eight = _sigs(VaultHashes.hash(own), _r(1, 2, 3, 4, 5, 6, 7, 8));
        vault.updateSigners(own, eight);
        assertEq(vault.signerNonce(), 3);
        assertEq(vault.signerCount(), 7);
    }

    function test_UpdateSigners_rotatesKey_16_1_step11() public {
        uint256[] memory pks = new uint256[](3);
        pks[0] = pkOf(1);
        pks[1] = altPkOf(2);
        pks[2] = pkOf(3);
        _setSignersKeys(pks, _r(1, 2, 3), _r(1, 2, 3), _none(), false);
        assertEq(vault.signerNonce(), 1);
        assertFalse(vault.isSigner(keyOf(2)));
        assertTrue(vault.isSigner(altKeyOf(2)));
        assertEq(vault.signerOf(nodeWalletOfR(2)), altKeyOf(2));
        assertEq(vault.nodeWalletOf(altKeyOf(2)), nodeWalletOfR(2));
        assertEq(vault.removedAt(nodeWalletOfR(2)), 0);
        assertEq(vault.evmWalletOf(nodeWalletOfR(2)), evmWalletOfR(2));
        // rotation lost founder status of the new key, old key is no longer in the set
        assertFalse(vault.isFounder(altKeyOf(2)));
        assertEq(vault.foundersInSet(), 2);
        assertEq(vault.signerCount(), 3);
    }

    function test_UpdateSigners_removedAtSetAndCleared() public {
        _setupSeven();
        bytes32 nw7 = nodeWalletOfR(7);
        _setSigners(_range(6), _r(1, 2, 3, 4), _none(), false);
        assertEq(vault.removedAt(nw7), block.timestamp);
        assertEq(vault.signerOf(nw7), address(0));
        assertEq(vault.evmWalletOf(nw7), address(0));
        assertFalse(vault.isSigner(keyOf(7)));
        vm.warp(block.timestamp + 1 days);
        _setSigners(_range(7), _r(1, 2, 3, 4), _none(), false);
        assertEq(vault.removedAt(nw7), 0);
        assertEq(vault.signerOf(nw7), keyOf(7));
        assertTrue(vault.isSigner(keyOf(7)));
    }

    function test_UpdateSigners_keyCannotMoveToAnotherNodeWallet() public {
        _setupSeven();
        _setSigners(_r(1, 2, 3, 5, 6, 7), _r(1, 2, 3, 4), _none(), false);
        uint256[] memory pks = new uint256[](4);
        pks[0] = pkOf(1);
        pks[1] = pkOf(2);
        pks[2] = pkOf(3);
        pks[3] = pkOf(4);
        SignerSet memory s = _mkSetKeys(pks, _r(1, 2, 3, 9), _none(), false);
        bytes[] memory sigs = _sigs(VaultHashes.hash(s), _r(1, 2, 3, 5));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.KeyBoundElsewhere.selector, keyOf(4)));
        vault.updateSigners(s, sigs);
    }

    function _expectBad(SignerSet memory s, bytes4 sel) internal {
        bytes[] memory sigs = _sigs(VaultHashes.hash(s), _r(1, 2));
        vm.expectRevert(sel);
        vault.updateSigners(s, sigs);
    }

    function test_UpdateSigners_revertsBadSets() public {
        SignerSet memory s = _set(_r(1, 2, 3, 4));
        s.nonce = 0;
        _expectBad(s, IUsdcVault.BadNonce.selector);
        s.nonce = 2;
        _expectBad(s, IUsdcVault.BadNonce.selector);

        s = _set(_r(1, 2, 3));
        s.signers = new address[](0);
        s.nodeWallets = new bytes32[](0);
        s.evmWallets = new address[](0);
        _expectBad(s, IUsdcVault.BadSignerSet.selector);

        s = _set(_range(65));
        _expectBad(s, IUsdcVault.BadSignerSet.selector);

        s = _set(_r(1, 2, 3));
        (s.signers[0], s.signers[1]) = (s.signers[1], s.signers[0]);
        _expectBad(s, IUsdcVault.BadSignerSet.selector);

        s = _set(_r(1, 2, 3));
        s.signers[1] = s.signers[0];
        _expectBad(s, IUsdcVault.BadSignerSet.selector);

        s = _set(_r(1, 2, 3));
        s.nodeWallets = new bytes32[](2);
        _expectBad(s, IUsdcVault.BadSignerSet.selector);

        s = _set(_r(1, 2, 3));
        s.evmWallets = new address[](4);
        _expectBad(s, IUsdcVault.BadSignerSet.selector);

        s = _set(_r(1, 2, 3));
        s.nodeWallets[1] = bytes32(0);
        _expectBad(s, IUsdcVault.BadSignerSet.selector);

        s = _set(_r(1, 2, 3));
        s.nodeWallets[1] = s.nodeWallets[0];
        _expectBad(s, IUsdcVault.BadSignerSet.selector);

        s = _set(_r(1, 2, 3));
        s.evmWallets[2] = address(0);
        _expectBad(s, IUsdcVault.BadSignerSet.selector);
    }

    function test_UpdateSigners_foundersToAdd() public {
        _setupSeven();
        // add R4 as founder while not frozen
        _setSigners(_range(7), _r(1, 2, 3, 4), _r(4), false);
        assertTrue(vault.isFounder(keyOf(4)));
        assertEq(vault.foundersInSet(), 4);
        // founder not in new set
        SignerSet memory s = _mkSet(_range(6), _r(7), false);
        bytes[] memory sigs = _sigs(VaultHashes.hash(s), _r(1, 2, 3, 4));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.FounderNotInSet.selector, keyOf(7)));
        vault.updateSigners(s, sigs);
        // freeze
        _setSigners(_range(7), _r(1, 2, 3, 4), _none(), true);
        assertTrue(vault.foundersFrozen());
        // adding after the freeze fails
        s = _mkSet(_range(7), _r(5), false);
        sigs = _sigs(VaultHashes.hash(s), _r(1, 2, 3, 4));
        vm.expectRevert(IUsdcVault.FoundersFrozen.selector);
        vault.updateSigners(s, sigs);
        // freeze again with no founders to add is a no-op that applies
        _setSigners(_range(7), _r(1, 2, 3, 4), _none(), true);
        assertEq(vault.signerNonce(), 4);
        assertTrue(vault.foundersFrozen());
        assertFalse(vault.isFounder(keyOf(5)));
    }

    function test_UpdateSigners_foundersBelowTwoSince() public {
        _setupSeven();
        assertEq(vault.foundersBelowTwoSince(), 0);
        _setSigners(_r(1, 4, 5, 6, 7), _r(1, 2, 3, 4), _none(), false);
        assertEq(vault.foundersInSet(), 1);
        uint256 since = vm.getBlockTimestamp();
        assertEq(vault.foundersBelowTwoSince(), since);
        vm.warp(since + 1 days);
        // still below two: timestamp is kept
        _setSigners(_r(1, 4, 5, 6, 7, 3 + 5), _r(1, 4, 5, 6), _none(), false);
        assertEq(vault.foundersBelowTwoSince(), since);
        _setSigners(_r(1, 2, 4, 5, 6, 7), _r(1, 4, 5, 6), _none(), false);
        assertEq(vault.foundersInSet(), 2);
        assertEq(vault.foundersBelowTwoSince(), 0);
    }

    function test_Deposit_revertsWithFewerThan3Signers() public {
        _setSigners(_r(1, 2), _r(1, 2), _none(), false);
        usdc.mint(address(this), 10 * USDC);
        usdc.approve(address(vault), 10 * USDC);
        uint256 fee = vault.currentGasFee();
        vm.expectRevert(IUsdcVault.TooFewSigners.selector);
        vault.deposit{value: fee}(10 * USDC, bytes32(uint256(1)), 0);
    }

    function _flipS(bytes memory sig) internal pure returns (bytes memory out) {
        uint256 n = 0xFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141;
        bytes32 r;
        bytes32 s;
        uint8 v;
        assembly {
            r := mload(add(sig, 32))
            s := mload(add(sig, 64))
            v := byte(0, mload(add(sig, 96)))
        }
        out = abi.encodePacked(r, bytes32(n - uint256(s)), v == 27 ? uint8(28) : uint8(27));
    }

    function test_Verify_rejectsBadSignatureSets() public {
        SignerSet memory s = _set(_r(1, 2, 3, 4));
        bytes32 h = VaultHashes.hash(s);
        bytes[] memory ok = _sigs(h, _r(1, 2));

        // below threshold
        bytes[] memory one = new bytes[](1);
        one[0] = ok[0];
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotEnoughSignatures.selector, 1, 2));
        vault.updateSigners(s, one);

        // non-signer
        bytes[] memory ns = _sigs(h, _r(1, 9));
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.NotSigner.selector, keyOf(9)));
        vault.updateSigners(s, ns);

        // unsorted
        bytes[] memory un = new bytes[](2);
        un[0] = ok[1];
        un[1] = ok[0];
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.SignaturesNotSorted.selector, 1));
        vault.updateSigners(s, un);

        // duplicate
        bytes[] memory dup = new bytes[](2);
        dup[0] = ok[0];
        dup[1] = ok[0];
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.SignaturesNotSorted.selector, 1));
        vault.updateSigners(s, dup);

        // high-s twin
        bytes[] memory hs = new bytes[](2);
        hs[0] = _flipS(ok[0]);
        hs[1] = ok[1];
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.BadSignature.selector, 0));
        vault.updateSigners(s, hs);

        // 64-byte signature
        bytes[] memory sh = new bytes[](2);
        sh[0] = new bytes(64);
        sh[1] = ok[1];
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.BadSignature.selector, 0));
        vault.updateSigners(s, sh);

        // bad v
        bytes[] memory bv = new bytes[](2);
        bv[0] = ok[0];
        bv[0][64] = 0x05;
        bv[1] = ok[1];
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.BadSignature.selector, 0));
        vault.updateSigners(s, bv);

        // more signatures than signers
        bytes[] memory many = new bytes[](4);
        for (uint256 i = 0; i < 4; i++) {
            many[i] = ok[0];
        }
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.TooManySignatures.selector, 4, 3));
        vault.updateSigners(s, many);

        // signature over another chain's digest recovers an unknown address
        uint256 realChain = 31337;
        vm.chainId(realChain + 1);
        bytes[] memory other = _sigs(h, _r(1, 2));
        vm.chainId(realChain);
        (bool okCall, bytes memory ret) = address(vault).call(abi.encodeCall(vault.updateSigners, (s, other)));
        assertFalse(okCall);
        assertEq(bytes4(ret), IUsdcVault.NotSigner.selector);
    }

    function test_UpdateSigners_revertsOneSignerSet() public {
        SignerSet memory s = _set(_r(1));
        bytes[] memory sigs = _sigs(VaultHashes.hash(s), _r(1, 2));
        vm.expectRevert(IUsdcVault.BadSignerSet.selector);
        vault.updateSigners(s, sigs);
    }

    function test_UpdateSigners_replayRevertsBadNonce() public {
        SignerSet memory s = _set(_r(1, 2, 3, 4));
        bytes[] memory sigs = _sigs(VaultHashes.hash(s), _r(1, 2));
        vault.updateSigners(s, sigs);
        vm.expectRevert(IUsdcVault.BadNonce.selector);
        vault.updateSigners(s, sigs);
    }
}
