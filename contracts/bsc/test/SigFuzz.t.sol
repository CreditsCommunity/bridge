// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {VaultTestBase} from "./utils/VaultTestBase.sol";
import {IUsdtVault} from "../src/interfaces/IUsdtVault.sol";
import {SignerSet, VaultHashes} from "../src/lib/VaultTypes.sol";

contract SigFuzzTest is VaultTestBase {
    uint256 internal constant ORDER = 0xFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141;

    function setUp() public {
        _setupSeven();
    }

    function _next() internal returns (SignerSet memory) {
        return _mkSet(_range(7), _none(), false); // same members, next nonce
    }

    function _subset(uint256 mask) internal pure returns (uint256[] memory by) {
        uint256 cnt;
        for (uint256 i = 0; i < 7; i++) {
            if ((mask >> i) & 1 == 1) cnt++;
        }
        by = new uint256[](cnt);
        uint256 k;
        for (uint256 i = 0; i < 7; i++) {
            if ((mask >> i) & 1 == 1) by[k++] = i + 1;
        }
    }

    function testFuzz_Verify_acceptsAnySortedSubsetAtThreshold(uint256 mask) public {
        uint256[] memory by = _subset(mask);
        vm.assume(by.length >= 4);
        SignerSet memory s = _next();
        vault.updateSigners(s, _sigs(VaultHashes.hash(s), by));
        assertEq(vault.signerNonce(), 2);
    }

    function testFuzz_Verify_rejectsShuffled(uint256 seed) public {
        SignerSet memory s = _next();
        bytes[] memory sigs = _sigs(VaultHashes.hash(s), _r(1, 2, 3, 4, 5, 6, 7));
        // Fisher-Yates driven by the seed until the order is not ascending
        uint256 n = sigs.length;
        uint256 x = seed;
        for (uint256 i = n - 1; i > 0; i--) {
            x = uint256(keccak256(abi.encode(x, i)));
            uint256 j = x % (i + 1);
            (sigs[i], sigs[j]) = (sigs[j], sigs[i]);
        }
        // find the first descent (non-ascending position)
        uint256 bad = type(uint256).max;
        address prev;
        for (uint256 i = 0; i < n; i++) {
            address k = ecrecover(
                vault.hashTypedData(VaultHashes.hash(s)),
                uint8(sigs[i][64]),
                _word(sigs[i], 0),
                _word(sigs[i], 32)
            );
            if (i > 0 && k <= prev) {
                bad = i;
                break;
            }
            prev = k;
        }
        vm.assume(bad != type(uint256).max);
        vm.expectRevert(abi.encodeWithSelector(IUsdtVault.SignaturesNotSorted.selector, bad));
        vault.updateSigners(s, sigs);
    }

    function testFuzz_Verify_rejectsHighS(uint256 which) public {
        SignerSet memory s = _next();
        bytes[] memory sigs = _sigs(VaultHashes.hash(s), _r(1, 2, 3, 4));
        which = bound(which, 0, sigs.length - 1);
        bytes32 r = _word(sigs[which], 0);
        bytes32 sv = _word(sigs[which], 32);
        uint8 v = uint8(sigs[which][64]);
        sigs[which] = abi.encodePacked(r, bytes32(ORDER - uint256(sv)), v == 27 ? uint8(28) : uint8(27));
        vm.expectRevert(abi.encodeWithSelector(IUsdtVault.BadSignature.selector, which));
        vault.updateSigners(s, sigs);
    }

    function _word(bytes memory b, uint256 off) internal pure returns (bytes32 w) {
        assembly {
            w := mload(add(add(b, 32), off))
        }
    }
}
