// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Test} from "forge-std/Test.sol";
import {MockUsdt} from "../../src/mocks/MockUsdt.sol";
import {Founder, SignerSet, VaultHashes} from "../../src/lib/VaultTypes.sol";
import {UsdtVaultHarness} from "./UsdtVaultHarness.sol";

abstract contract VaultTestBase is Test {
    uint256 internal constant USDT = 1e18;

    MockUsdt internal usdt;
    UsdtVaultHarness internal vault;

    function pkOf(uint256 r) internal pure returns (uint256) {
        return uint256(keccak256(abi.encode("relayer", r)));
    }

    function keyOf(uint256 r) internal pure returns (address) {
        return vm.addr(pkOf(r));
    }

    function altPkOf(uint256 r) internal pure returns (uint256) {
        return uint256(keccak256(abi.encode("relayerAlt", r)));
    }

    function altKeyOf(uint256 r) internal pure returns (address) {
        return vm.addr(altPkOf(r));
    }

    function nodeWalletOfR(uint256 r) internal pure returns (bytes32) {
        return bytes32(0xC0DE00 + r);
    }

    function bscWalletOfR(uint256 r) internal returns (address) {
        return makeAddr(string.concat("bscWallet-R", vm.toString(r)));
    }

    function _r(uint256 a) internal pure returns (uint256[] memory v) {
        v = new uint256[](1);
        v[0] = a;
    }

    function _r(uint256 a, uint256 b) internal pure returns (uint256[] memory v) {
        v = new uint256[](2);
        (v[0], v[1]) = (a, b);
    }

    function _r(uint256 a, uint256 b, uint256 c) internal pure returns (uint256[] memory v) {
        v = new uint256[](3);
        (v[0], v[1], v[2]) = (a, b, c);
    }

    function _r(uint256 a, uint256 b, uint256 c, uint256 d) internal pure returns (uint256[] memory v) {
        v = new uint256[](4);
        (v[0], v[1], v[2], v[3]) = (a, b, c, d);
    }

    function _r(uint256 a, uint256 b, uint256 c, uint256 d, uint256 e) internal pure returns (uint256[] memory v) {
        v = new uint256[](5);
        (v[0], v[1], v[2], v[3], v[4]) = (a, b, c, d, e);
    }

    function _r(uint256 a, uint256 b, uint256 c, uint256 d, uint256 e, uint256 f)
        internal
        pure
        returns (uint256[] memory v)
    {
        v = new uint256[](6);
        (v[0], v[1], v[2], v[3], v[4], v[5]) = (a, b, c, d, e, f);
    }

    function _r(uint256 a, uint256 b, uint256 c, uint256 d, uint256 e, uint256 f, uint256 g)
        internal
        pure
        returns (uint256[] memory v)
    {
        v = new uint256[](7);
        (v[0], v[1], v[2], v[3], v[4], v[5], v[6]) = (a, b, c, d, e, f, g);
    }

    function _r(uint256 a, uint256 b, uint256 c, uint256 d, uint256 e, uint256 f, uint256 g, uint256 h)
        internal
        pure
        returns (uint256[] memory v)
    {
        v = new uint256[](8);
        (v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[7]) = (a, b, c, d, e, f, g, h);
    }

    /// @dev Founders R1..Rn as triples sorted by key address.
    function _founders(uint256 n) internal returns (Founder[] memory f) {
        f = new Founder[](n);
        for (uint256 i = 0; i < n; i++) {
            f[i] = Founder(keyOf(i + 1), nodeWalletOfR(i + 1), bscWalletOfR(i + 1));
        }
        for (uint256 i = 1; i < n; i++) {
            for (uint256 j = i; j > 0 && f[j - 1].signer > f[j].signer; j--) {
                (f[j - 1], f[j]) = (f[j], f[j - 1]);
            }
        }
    }

    function _deploy(uint256 nFounders, uint256 cap_, uint256 dailyCap_) internal {
        usdt = new MockUsdt();
        vault = new UsdtVaultHarness(usdt, _founders(nFounders), cap_, dailyCap_, bytes32(uint256(0xC0DE)));
    }

    function _deposit(address user, uint256 amount) internal returns (uint64) {
        usdt.mint(user, amount);
        uint256 fee = vault.currentGasFee();
        vm.deal(user, user.balance + fee);
        vm.startPrank(user);
        usdt.approve(address(vault), amount);
        uint64 id = vault.deposit{value: fee}(amount, bytes32(uint256(uint160(user)) + 1), 0);
        vm.stopPrank();
        return id;
    }

    function _range(uint256 n) internal pure returns (uint256[] memory v) {
        v = new uint256[](n);
        for (uint256 i = 0; i < n; i++) {
            v[i] = i + 1;
        }
    }

    function _none() internal pure returns (uint256[] memory) {
        return new uint256[](0);
    }

    /// @dev SignerSet over explicit (pk, r) pairs, sorted by key address, nonce = signerNonce + 1.
    ///      `foundersToAddPks` are signer private keys, kept in the given order.
    function _mkSetKeys(uint256[] memory pks, uint256[] memory rs, uint256[] memory foundersToAddPks, bool freeze)
        internal
        returns (SignerSet memory s)
    {
        uint256 n = pks.length;
        require(rs.length == n, "base: length");
        pks = _copy(pks);
        rs = _copy(rs);
        for (uint256 i = 1; i < n; i++) {
            for (uint256 j = i; j > 0 && vm.addr(pks[j - 1]) > vm.addr(pks[j]); j--) {
                (pks[j - 1], pks[j]) = (pks[j], pks[j - 1]);
                (rs[j - 1], rs[j]) = (rs[j], rs[j - 1]);
            }
        }
        s.nonce = vault.signerNonce() + 1;
        s.signers = new address[](n);
        s.nodeWallets = new bytes32[](n);
        s.bscWallets = new address[](n);
        for (uint256 i = 0; i < n; i++) {
            s.signers[i] = vm.addr(pks[i]);
            s.nodeWallets[i] = nodeWalletOfR(rs[i]);
            s.bscWallets[i] = bscWalletOfR(rs[i]);
        }
        s.foundersToAdd = new address[](foundersToAddPks.length);
        for (uint256 i = 0; i < foundersToAddPks.length; i++) {
            s.foundersToAdd[i] = vm.addr(foundersToAddPks[i]);
        }
        s.freezeFounders = freeze;
    }

    function _copy(uint256[] memory a) internal pure returns (uint256[] memory b) {
        b = new uint256[](a.length);
        for (uint256 i = 0; i < a.length; i++) {
            b[i] = a[i];
        }
    }

    function _pksOf(uint256[] memory rs) internal pure returns (uint256[] memory p) {
        p = new uint256[](rs.length);
        for (uint256 i = 0; i < rs.length; i++) {
            p[i] = pkOf(rs[i]);
        }
    }

    /// @dev SignerSet of relayers `rs` (keys pkOf(r)), `foundersToAdd` given as relayer indices.
    function _mkSet(uint256[] memory rs, uint256[] memory foundersToAdd, bool freeze)
        internal
        returns (SignerSet memory)
    {
        return _mkSetKeys(_pksOf(rs), rs, _pksOf(foundersToAdd), freeze);
    }

    /// @dev Builds the set and submits it signed by relayers `by`.
    function _setSigners(uint256[] memory rs, uint256[] memory by, uint256[] memory foundersToAdd, bool freeze)
        internal
    {
        SignerSet memory s = _mkSet(rs, foundersToAdd, freeze);
        bytes[] memory sigs = _sigs(VaultHashes.hash(s), by);
        vault.updateSigners(s, sigs);
    }

    function _setSignersKeys(
        uint256[] memory pks,
        uint256[] memory rs,
        uint256[] memory by,
        uint256[] memory foundersToAddPks,
        bool freeze
    ) internal {
        SignerSet memory s = _mkSetKeys(pks, rs, foundersToAddPks, freeze);
        bytes[] memory sigs = _sigs(VaultHashes.hash(s), by);
        vault.updateSigners(s, sigs);
    }

    /// @dev 3 founders (R1..R3), cap 10,000, daily 2,000, then signers R1..R7 with R4..R7 not founders.
    function _setupSeven() internal {
        _deploy(3, 10_000 * USDT, 2_000 * USDT);
        _setSigners(_range(7), _r(1, 2), _none(), false);
    }

    /// @dev Signs `vault.hashTypedData(structHash)` with each relayer, ordered by signer address.
    function _sigs(bytes32 structHash, uint256[] memory rs) internal view returns (bytes[] memory out) {
        bytes32 digest = vault.hashTypedData(structHash);
        uint256 n = rs.length;
        uint256[] memory pks = new uint256[](n);
        for (uint256 i = 0; i < n; i++) {
            pks[i] = pkOf(rs[i]);
        }
        for (uint256 i = 1; i < n; i++) {
            for (uint256 j = i; j > 0 && vm.addr(pks[j - 1]) > vm.addr(pks[j]); j--) {
                (pks[j - 1], pks[j]) = (pks[j], pks[j - 1]);
            }
        }
        out = new bytes[](n);
        for (uint256 i = 0; i < n; i++) {
            (uint8 v, bytes32 r, bytes32 s) = vm.sign(pks[i], digest);
            out[i] = abi.encodePacked(r, s, v);
        }
    }
}
