// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Test} from "forge-std/Test.sol";
import {ECDSA} from "@openzeppelin/contracts/utils/cryptography/ECDSA.sol";
import {GenVectors} from "../script/GenVectors.s.sol";

contract GenVectorsTest is Test {
    GenVectors internal gen;

    uint256 internal constant HALF_N = 0x7FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF5D576E7357A4501DDFE92F46681B20A0;

    function setUp() public {
        gen = new GenVectors();
    }

    function test_GenVectors_deterministic() public view {
        assertEq(keccak256(bytes(gen.build())), keccak256(bytes(gen.build())));
    }

    function test_GenVectors_claimDigestMatchesTask1() public view {
        string memory j = gen.build();
        assertEq(
            vm.parseJsonBytes32(j, ".vectors[0].digest"),
            0xa2bb5557117f7a0c3488e198347a87496bf9ecdc0a71f6cacb8a0d6939c7101b
        );
    }

    function test_GenVectors_committedFileMatchesBuild() public view {
        assertEq(
            keccak256(bytes(vm.readFile("../../testvectors/eip712.json"))),
            keccak256(bytes(gen.build())),
            "testvectors/eip712.json is stale: run forge script script/GenVectors.s.sol"
        );
    }

    function test_GenVectors_has18Vectors() public view {
        string memory j = gen.build();
        assertEq(abi.decode(vm.parseJson(j, ".vectors[*].digest"), (bytes32[])).length, 18);
    }

    function test_GenVectors_signaturesRecoverAndAreLowS() public view {
        string memory j = gen.build();
        uint256 n = abi.decode(vm.parseJson(j, ".vectors[*].digest"), (bytes32[])).length;
        uint256 validCount;
        for (uint256 i = 0; i < n; i++) {
            string memory p = string.concat(".vectors[", vm.toString(i), "]");
            bytes32 d = vm.parseJsonBytes32(j, string.concat(p, ".digest"));
            bytes[] memory sigs = abi.decode(vm.parseJson(j, string.concat(p, ".signatures[*].sig")), (bytes[]));
            address[] memory signers =
                abi.decode(vm.parseJson(j, string.concat(p, ".signatures[*].signer")), (address[]));
            bool[] memory valid = abi.decode(vm.parseJson(j, string.concat(p, ".signatures[*].valid")), (bool[]));
            assertEq(sigs.length, valid.length);
            for (uint256 k = 0; k < sigs.length; k++) {
                assertEq(sigs[k].length, 65);
                bytes memory s = sigs[k];
                bytes32 sv;
                assembly {
                    sv := mload(add(s, 64))
                }
                if (valid[k]) {
                    validCount++;
                    assertEq(ECDSA.recover(d, sigs[k]), signers[k]);
                    assertLe(uint256(sv), HALF_N);
                } else {
                    (, ECDSA.RecoverError err,) = ECDSA.tryRecover(d, sigs[k]);
                    assertEq(uint8(err), uint8(ECDSA.RecoverError.InvalidSignatureS));
                }
            }
            // valid entries are sorted by signer address (the high-s twin is not part of the order)
            address prev;
            for (uint256 k = 0; k < sigs.length; k++) {
                if (!valid[k]) continue;
                assertLt(uint160(prev), uint160(signers[k]));
                prev = signers[k];
            }
        }
        assertEq(validCount, n * 3);
    }
}
