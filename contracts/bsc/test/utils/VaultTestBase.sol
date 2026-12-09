// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Test} from "forge-std/Test.sol";
import {MockUsdt} from "../../src/mocks/MockUsdt.sol";
import {Founder} from "../../src/lib/VaultTypes.sol";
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
