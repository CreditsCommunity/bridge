// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Script, console} from "forge-std/Script.sol";
import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {UsdcVault} from "../src/UsdcVault.sol";
import {MockUsdc} from "../src/mocks/MockUsdc.sol";
import {Founder} from "../src/lib/VaultTypes.sol";

/// @notice Deploys UsdcVault (and MockUsdc when no USDC address is given) to Polygon Amoy only.
/// @dev Run through script/deploy-testnet.sh, which reads the key file and keeps the key in forge's environment.
///      The four linked libraries (VaultSigLib, GasPoolLib, PauseLib, MigrationLib) are deployed and linked by
///      forge itself; their addresses are read back from the vault's runtime code and recorded.
///      The key is never logged.
contract Deploy is Script {
    uint256 public constant AMOY_CHAIN_ID = 80002;
    string internal constant VAULT_ARTIFACT = "out/UsdcVault.sol/UsdcVault.json";

    /// @dev Fields in alphabetical order: vm.parseJson decodes object keys sorted.
    struct FounderEntry {
        address evmWallet;
        bytes32 nodeWallet;
        address signer;
    }

    struct LinkRef {
        uint256 length;
        uint256 start;
    }

    function run() external returns (UsdcVault vault, IERC20 usdc) {
        uint256 deployerPk = vm.envUint("DEPLOYER_PRIVATE_KEY");
        string memory foundersFile = vm.envOr("FOUNDERS_FILE", string("deploy/testnet-founders.json"));
        string memory outFile = vm.envOr("DEPLOYMENT_FILE", string("deploy/testnet-deployment.json"));
        address usdcOrZero = vm.envOr("USDC_ADDRESS", address(0));
        uint256 cap_ = vm.envOr("INITIAL_CAP", uint256(10_000e6));
        uint256 dailyCap_ = vm.envOr("INITIAL_DAILY_CAP", uint256(2_000e6));
        bytes32 creditsContract_ = vm.envOr("CREDITS_CONTRACT", bytes32(0));
        string memory foundersJson = vm.readFile(foundersFile);

        (vault, usdc) = deploy(deployerPk, foundersJson, usdcOrZero, cap_, dailyCap_, creditsContract_);
        _record(outFile, vm.addr(deployerPk), vault, usdc, usdcOrZero == address(0), foundersJson);
    }

    function deploy(
        uint256 deployerPk,
        string memory foundersJson,
        address usdcOrZero,
        uint256 cap_,
        uint256 dailyCap_,
        bytes32 creditsContract_
    ) public returns (UsdcVault vault, IERC20 usdc) {
        require(block.chainid == AMOY_CHAIN_ID, "testnet only");
        Founder[] memory founders = parseFounders(foundersJson);
        vm.startBroadcast(deployerPk);
        usdc = usdcOrZero == address(0) ? IERC20(address(new MockUsdc())) : IERC20(usdcOrZero);
        vault = new UsdcVault(usdc, founders, cap_, dailyCap_, creditsContract_);
        vm.stopBroadcast();
    }

    /// @notice `[{signer, nodeWallet, evmWallet}]`, sorted by signer (the constructor checks the order).
    function parseFounders(string memory foundersJson) public pure returns (Founder[] memory founders) {
        FounderEntry[] memory e = abi.decode(vm.parseJson(foundersJson), (FounderEntry[]));
        founders = new Founder[](e.length);
        for (uint256 i = 0; i < e.length; i++) {
            require(e[i].signer != address(0) && e[i].evmWallet != address(0), "founders file not filled");
            founders[i] = Founder(e[i].signer, e[i].nodeWallet, e[i].evmWallet);
        }
    }

    /// @notice Addresses of VaultSigLib, GasPoolLib, PauseLib and MigrationLib as linked into `vault`, read at the
    ///         link-reference offsets of the compiled artifact. Every reference of a library must agree.
    function libraryAddresses(address vault) public view returns (address[4] memory libs) {
        string memory artifact = vm.readFile(VAULT_ARTIFACT);
        bytes memory code = vault.code;
        libs[0] = _linked(artifact, code, "src/lib/VaultSigLib.sol", "VaultSigLib");
        libs[1] = _linked(artifact, code, "src/lib/GasPoolLib.sol", "GasPoolLib");
        libs[2] = _linked(artifact, code, "src/lib/PauseLib.sol", "PauseLib");
        libs[3] = _linked(artifact, code, "src/lib/MigrationLib.sol", "MigrationLib");
    }

    function _linked(string memory artifact, bytes memory code, string memory path, string memory name)
        internal
        view
        returns (address lib)
    {
        string memory key = string.concat(".deployedBytecode.linkReferences['", path, "'].", name);
        LinkRef[] memory refs = abi.decode(vm.parseJson(artifact, key), (LinkRef[]));
        require(refs.length > 0, "library not linked");
        for (uint256 i = 0; i < refs.length; i++) {
            require(refs[i].length == 20 && refs[i].start + 20 <= code.length, "bad link reference");
            address a;
            uint256 off = refs[i].start;
            assembly {
                a := shr(96, mload(add(add(code, 0x20), off)))
            }
            require(i == 0 || a == lib, "library references disagree");
            lib = a;
        }
        require(lib.code.length > 0, "library has no code");
    }

    function _record(
        string memory outFile,
        address deployer,
        UsdcVault vault,
        IERC20 usdc,
        bool usdcIsMock,
        string memory foundersJson
    ) internal {
        Founder[] memory f = parseFounders(foundersJson);
        address[] memory signers = new address[](f.length);
        bytes32[] memory nodeWallets = new bytes32[](f.length);
        address[] memory evmWallets = new address[](f.length);
        for (uint256 i = 0; i < f.length; i++) {
            (signers[i], nodeWallets[i], evmWallets[i]) = (f[i].signer, f[i].nodeWallet, f[i].evmWallet);
        }
        address[4] memory libs = libraryAddresses(address(vault));

        string memory l = "libraries";
        vm.serializeAddress(l, "VaultSigLib", libs[0]);
        vm.serializeAddress(l, "GasPoolLib", libs[1]);
        vm.serializeAddress(l, "PauseLib", libs[2]);
        string memory libsJson = vm.serializeAddress(l, "MigrationLib", libs[3]);

        string memory o = "deployment";
        vm.serializeUint(o, "chainId", block.chainid);
        vm.serializeAddress(o, "deployer", deployer);
        vm.serializeAddress(o, "vault", address(vault));
        vm.serializeAddress(o, "usdc", address(usdc));
        vm.serializeBool(o, "usdcIsMock", usdcIsMock);
        vm.serializeUint(o, "deployBlock", block.number);
        vm.serializeString(o, "libraries", libsJson);
        vm.serializeAddress(o, "founderSigners", signers);
        vm.serializeBytes32(o, "founderNodeWallets", nodeWallets);
        vm.serializeAddress(o, "founderEvmWallets", evmWallets);
        vm.serializeUint(o, "cap", vault.cap());
        vm.serializeUint(o, "dailyCap", vault.dailyCap());
        vm.serializeBytes32(o, "creditsContract", vault.creditsContract());
        vm.serializeBytes(
            o, "constructorArgs", abi.encode(address(usdc), f, vault.cap(), vault.dailyCap(), vault.creditsContract())
        );
        string memory out = vm.serializeString(o, "gitCommit", vm.envOr("GIT_COMMIT", string("")));
        vm.writeJson(out, outFile);

        console.log("vault        ", address(vault));
        console.log("usdc         ", address(usdc), usdcIsMock ? "(MockUsdc)" : "");
        console.log("VaultSigLib  ", libs[0]);
        console.log("GasPoolLib   ", libs[1]);
        console.log("PauseLib     ", libs[2]);
        console.log("MigrationLib ", libs[3]);
        console.log("record       ", outFile);
    }
}
