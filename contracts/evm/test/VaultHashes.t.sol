// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Test} from "forge-std/Test.sol";
import {Claim, SignerSet, VaultHashes} from "../src/lib/VaultTypes.sol";

contract VaultHashesTest is Test {
    function _set() internal pure returns (SignerSet memory s) {
        s.nonce = 1;
        s.signers = new address[](2);
        s.signers[0] = address(0xA1);
        s.signers[1] = address(0xA2);
        s.nodeWallets = new bytes32[](2);
        s.nodeWallets[0] = bytes32(uint256(1));
        s.nodeWallets[1] = bytes32(uint256(2));
        s.evmWallets = new address[](2);
        s.evmWallets[0] = address(0xB1);
        s.evmWallets[1] = address(0xB2);
        s.foundersToAdd = new address[](0);
        s.freezeFounders = false;
    }

    function test_TypeHashes_matchSpecStrings() public pure {
        assertEq(VaultHashes.CLAIM_TYPEHASH, 0x0a12fd0df0f7ba9788bdea28c2f13c02ffbafeadbb7545499bdcff5b7e833061);
        assertEq(VaultHashes.SIGNER_SET_TYPEHASH, 0x2d0ec239e50d5f6bd8b53860ba48bc127972bafd03d1097922e6d91b7303a925);
        assertEq(
            VaultHashes.FOUNDER_REMOVAL_TYPEHASH, 0x80fa336f4b5d0ec96cbbcadf464a1285e83bec917110dca6ea5151367529d710
        );
        assertEq(
            VaultHashes.FOUNDER_REMOVAL_CANCEL_TYPEHASH,
            0x7f37a623330fdbf15c96b11cd885779ef57cd32f8f0e5c9e05f8ec28a0ee96d3
        );
        assertEq(VaultHashes.WHITELIST_TYPEHASH, 0x6778790e9189f641dcd8ef6006e0b25099a78dde5d7058bd917257f8a3b4b55e);
        assertEq(VaultHashes.CAP_TYPEHASH, 0xf1cb6231d8e091a65f1be69506851697faeaeb3c5bdb09c3c72b96af02a83586);
        assertEq(VaultHashes.PAUSE_TYPEHASH, 0x5385ed3c6011bac6888a1489bcdd8b12d8a6bcc446b148eaa3eeca51fc33adb1);
        assertEq(VaultHashes.UNPAUSE_TYPEHASH, 0x593749dcaa097bc9dc6abd8312e5b685ea1afaf03b9b486a230db61e7dee0d72);
        assertEq(VaultHashes.BLOCK_TYPEHASH, 0xc53595c21acd37c569a7ee0ae0ff9f4b71e38a091af364c89ec47ab992d63151);
        assertEq(VaultHashes.MIGRATION_TYPEHASH, 0xcff6d0a147f57383abc9c7390b95b3510af83e74203fae1fe18781a2a3211467);
        assertEq(VaultHashes.GAS_PARAMS_TYPEHASH, 0xc2c70d4ba8f5b26d1ed3ca331364a84f9f372f6a07ff1af61ff895c7f1f8af89);
        assertEq(VaultHashes.MIN_DEPOSIT_TYPEHASH, 0xcc60fe18c6f81420a11f351bb4b8e08d1bfac50d5c0697d9a8adf50e0f2c6255);
    }

    function test_DomainSeparator_amoy_fixedVault() public pure {
        assertEq(
            VaultHashes.domainSeparator(80002, address(uint160(0x5A017))),
            0xd8c43a7815a8c20a58cec9542860c91a2b7adc2c1a693f5d94b43a72925f618d
        );
    }

    // §16.1 step 9: Claim(id 0, kind 0, to 0x…0B0B, 199.95 USDC, 0, 0)
    function test_HashClaim_kind0_matchesJavaEncoding() public pure {
        Claim memory c = Claim(0, 0, address(uint160(0xB0B)), 199_950_000, bytes32(0), address(0));
        assertEq(VaultHashes.hash(c), 0x57b8217747dabb6b6086fd0d158aaafe857d2c1b1b14b4a40e63a489b8ba4a49);
        assertEq(
            VaultHashes.digest(VaultHashes.domainSeparator(80002, address(uint160(0x5A017))), VaultHashes.hash(c)),
            0xa2bb5557117f7a0c3488e198347a87496bf9ecdc0a71f6cacb8a0d6939c7101b
        );
    }

    // arrays hash as keccak256 of the concatenated 32-byte words (EIP-712); empty array = keccak256("")
    function test_HashSignerSet_arrays() public pure {
        assertEq(VaultHashes.hash(_set()), 0x23a010881cb3ce83dc617ad2410ecf0d4151bda427abc5aaabde0d5cdfb020ac);
    }

    function testFuzz_HashClaim_distinctFieldsDistinctHashes(Claim memory a, Claim memory b) public pure {
        vm.assume(keccak256(abi.encode(a)) != keccak256(abi.encode(b)));
        assertTrue(VaultHashes.hash(a) != VaultHashes.hash(b));
    }
}
