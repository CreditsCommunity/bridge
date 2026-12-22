// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Test} from "forge-std/Test.sol";
import {MockUsdc} from "../src/mocks/MockUsdc.sol";
import {UsdcVault} from "../src/UsdcVault.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {Claim, Founder} from "../src/lib/VaultTypes.sol";

/// @notice The shared vectors of testvectors/eip712.json are accepted (or rejected) by the vault itself.
contract VectorsTest is Test {
    address internal constant VECTOR_VAULT = 0x000000000000000000000000000000000005A017;
    string internal constant CLAIM_VECTOR = "claim-kind0-16.1";

    MockUsdc internal usdc;
    UsdcVault internal vault;
    string internal json;
    string internal p; // JSON path of the claim vector

    function setUp() public {
        json = vm.readFile("../../testvectors/eip712.json");
        p = _vectorPath(CLAIM_VECTOR);
        vm.chainId(80002);
        usdc = new MockUsdc();
        Founder[] memory f = new Founder[](3);
        for (uint256 i = 0; i < 3; i++) {
            address k = vm.parseJsonAddress(json, string.concat(".keys[", vm.toString(i), "].address"));
            f[i] = Founder(k, bytes32(0xC0DE00 + i + 1), address(uint160(0xE0A0 + i + 1)));
        }
        for (uint256 i = 1; i < 3; i++) {
            for (uint256 j = i; j > 0 && f[j - 1].signer > f[j].signer; j--) {
                (f[j - 1], f[j]) = (f[j], f[j - 1]);
            }
        }
        deployCodeTo(
            "UsdcVault.sol:UsdcVault",
            abi.encode(address(usdc), f, uint256(10_000e6), uint256(2_000e6), bytes32(0)),
            VECTOR_VAULT
        );
        vault = UsdcVault(payable(VECTOR_VAULT));

        address user = makeAddr("depositor");
        usdc.mint(user, 200e6);
        uint256 fee = vault.currentGasFee();
        vm.deal(user, fee);
        vm.startPrank(user);
        usdc.approve(address(vault), 200e6);
        vault.deposit{value: fee}(200e6, bytes32(uint256(0xCAFE)), 0);
        vm.stopPrank();
    }

    function _vectorPath(string memory name) internal view returns (string memory) {
        string[] memory names = abi.decode(vm.parseJson(json, ".vectors[*].name"), (string[]));
        for (uint256 i = 0; i < names.length; i++) {
            if (keccak256(bytes(names[i])) == keccak256(bytes(name))) {
                return string.concat(".vectors[", vm.toString(i), "]");
            }
        }
        revert("vector not found");
    }

    function _message() internal view returns (Claim memory c) {
        string memory m = string.concat(p, ".message");
        c.withdrawalId = uint64(vm.parseJsonUint(json, string.concat(m, ".withdrawalId")));
        c.kind = uint8(vm.parseJsonUint(json, string.concat(m, ".kind")));
        c.to = vm.parseJsonAddress(json, string.concat(m, ".to"));
        c.amount = vm.parseJsonUint(json, string.concat(m, ".amount"));
        c.creditsTo = vm.parseJsonBytes32(json, string.concat(m, ".creditsTo"));
        c.fallbackTo = vm.parseJsonAddress(json, string.concat(m, ".fallback"));
    }

    /// @dev Signature entry `idx` of the claim vector, checked to be by `key` with the given validity.
    function _sig(uint256 idx, string memory key, bool valid) internal view returns (bytes memory) {
        string memory s = string.concat(p, ".signatures[", vm.toString(idx), "]");
        assertEq(vm.parseJsonString(json, string.concat(s, ".key")), key);
        assertEq(vm.parseJsonBool(json, string.concat(s, ".valid")), valid);
        return vm.parseJsonBytes(json, string.concat(s, ".sig"));
    }

    function test_Vectors_domainSeparatorMatches() public view {
        assertEq(vault.domainSeparator(), vm.parseJsonBytes32(json, ".domain.separator"));
    }

    function test_Vectors_claimVectorAcceptedByVault() public {
        assertEq(vault.domainSeparator(), vm.parseJsonBytes32(json, ".domain.separator"));
        Claim memory c = _message();
        assertEq(c.to, address(0x0B0B));
        bytes[] memory sigs = new bytes[](2);
        sigs[0] = _sig(0, "K1", true);
        sigs[1] = _sig(3, "K2", true);
        assertEq(uint8(vault.claim(c, sigs)), uint8(IUsdcVault.ClaimOutcome.Paid));
        assertEq(usdc.balanceOf(address(0x0B0B)), c.amount);
        assertEq(vault.userUsdc(), 200e6 - c.amount);
        assertTrue(vault.claimed(c.withdrawalId));
    }

    function test_Vectors_highSVectorRejectedByVault() public {
        Claim memory c = _message();
        bytes[] memory sigs = new bytes[](2);
        sigs[0] = _sig(1, "K1", false); // high-s twin of K1's signature
        sigs[1] = _sig(3, "K2", true);
        vm.expectRevert(abi.encodeWithSelector(IUsdcVault.BadSignature.selector, 0));
        vault.claim(c, sigs);
        assertFalse(vault.claimed(c.withdrawalId));
    }
}
