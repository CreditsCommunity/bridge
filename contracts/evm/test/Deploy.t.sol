// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Test} from "forge-std/Test.sol";
import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {IERC20Metadata} from "@openzeppelin/contracts/token/ERC20/extensions/IERC20Metadata.sol";
import {UsdcVault} from "../src/UsdcVault.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {MockUsdc} from "../src/mocks/MockUsdc.sol";
import {Deploy} from "../script/Deploy.s.sol";
import {Smoke} from "../script/Smoke.s.sol";

contract DeployTest is Test {
    Deploy internal d;
    Smoke internal s;
    address internal deployer;
    uint256 internal pk;
    uint256[3] internal founderPks;
    string internal foundersJson;

    function setUp() public {
        d = new Deploy();
        s = new Smoke();
        (deployer, pk) = makeAddrAndKey("deployer");
        address[3] memory signers;
        for (uint256 i = 0; i < 3; i++) {
            (signers[i], founderPks[i]) = makeAddrAndKey(string.concat("founder", vm.toString(i + 1)));
        }
        // founder 1's evmWallet is the deployer; the others use their own addresses
        address[3] memory evm = [deployer, signers[1], signers[2]];
        bytes32[3] memory node = [bytes32(uint256(1)), bytes32(uint256(2)), bytes32(uint256(3))];
        uint256[3] memory order = [uint256(0), 1, 2];
        for (uint256 i = 1; i < 3; i++) {
            for (uint256 j = i; j > 0 && signers[order[j - 1]] > signers[order[j]]; j--) {
                (order[j - 1], order[j]) = (order[j], order[j - 1]);
            }
        }
        foundersJson = "[";
        for (uint256 k = 0; k < 3; k++) {
            uint256 i = order[k];
            foundersJson = string.concat(
                foundersJson,
                k == 0 ? "" : ",",
                '{"signer":"',
                vm.toString(signers[i]),
                '","nodeWallet":"',
                vm.toString(node[i]),
                '","evmWallet":"',
                vm.toString(evm[i]),
                '"}'
            );
        }
        foundersJson = string.concat(foundersJson, "]");
    }

    function test_Deploy_refusesOtherChains() public {
        vm.chainId(137);
        vm.expectRevert("testnet only");
        d.deploy(pk, foundersJson, address(0), 10_000e6, 2_000e6, 0);
    }

    function test_Deploy_onChain80002DeploysMockAndVault() public {
        vm.chainId(80002);
        (UsdcVault v, IERC20 u) = d.deploy(pk, foundersJson, address(0), 10_000e6, 2_000e6, bytes32(uint256(7)));
        assertEq(IERC20Metadata(address(u)).decimals(), 6);
        assertEq(address(v.usdc()), address(u));
        assertEq(v.signerCount(), 3);
        assertEq(v.cap(), 10_000e6);
        assertEq(v.dailyCap(), 2_000e6);
        assertEq(v.creditsContract(), bytes32(uint256(7)));
        assertEq(v.evmWalletOf(v.nodeWalletOf(vm.addr(founderPks[0]))), deployer);
    }

    function test_Deploy_usesGivenUsdc() public {
        vm.chainId(80002);
        MockUsdc existing = new MockUsdc();
        (UsdcVault v, IERC20 u) = d.deploy(pk, foundersJson, address(existing), 10_000e6, 2_000e6, 0);
        assertEq(address(u), address(existing));
        assertEq(address(v.usdc()), address(existing));
        assertEq(vm.getNonce(deployer), 1, "only the vault was created");
    }

    function test_Deploy_refusesUnfilledFounders() public {
        vm.chainId(80002);
        string memory unfilled = vm.readFile("deploy/testnet-founders.json");
        vm.expectRevert("founders file not filled");
        d.deploy(pk, unfilled, address(0), 10_000e6, 2_000e6, 0);
    }

    function test_Deploy_libraryAddressesAreTheLinkedOnes() public {
        vm.chainId(80002);
        (UsdcVault v,) = d.deploy(pk, foundersJson, address(0), 10_000e6, 2_000e6, 0);
        address[4] memory libs = d.libraryAddresses(address(v));
        for (uint256 i = 0; i < 4; i++) {
            assertGt(libs[i].code.length, 0, "library has code");
            for (uint256 j = 0; j < i; j++) {
                assertTrue(libs[i] != libs[j], "distinct libraries");
            }
        }
        // VaultSigLib.recoverOrZero is pure and callable directly: it answers 0 for a malformed signature
        (bool ok, bytes memory ret) =
            libs[0].staticcall(abi.encodeWithSignature("recoverOrZero(bytes32,bytes)", bytes32(0), hex"00"));
        assertTrue(ok);
        assertEq(abi.decode(ret, (address)), address(0));
    }

    function test_Smoke_depositClaimPauseUnpause() public {
        vm.chainId(80002);
        (UsdcVault v, IERC20 u) = d.deploy(pk, foundersJson, address(0), 10_000e6, 2_000e6, 0);
        vm.deal(deployer, 1 ether);
        vm.txGasPrice(30 gwei);
        Smoke.Result memory r = s.smoke(pk, founderPks, v, MockUsdc(address(u)));
        assertEq(r.depositId, 0);
        assertEq(uint8(r.claimOutcome), uint8(IUsdcVault.ClaimOutcome.Paid));
        assertFalse(v.paused());
        assertGt(r.pauseRefund, 0);
        assertGt(r.unpauseRefund, 0);
        assertEq(u.balanceOf(deployer), 50e6);
        assertEq(u.balanceOf(address(v)), 50e6);
    }

    function test_Smoke_refusesOtherChains() public {
        vm.chainId(80002);
        (UsdcVault v, IERC20 u) = d.deploy(pk, foundersJson, address(0), 10_000e6, 2_000e6, 0);
        vm.chainId(137);
        vm.expectRevert("testnet only");
        s.smoke(pk, founderPks, v, MockUsdc(address(u)));
    }
}
