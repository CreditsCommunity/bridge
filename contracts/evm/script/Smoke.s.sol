// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Script, console} from "forge-std/Script.sol";
import {stdJson} from "forge-std/StdJson.sol";
import {UsdcVault} from "../src/UsdcVault.sol";
import {IUsdcVault} from "../src/interfaces/IUsdcVault.sol";
import {MockUsdc} from "../src/mocks/MockUsdc.sol";
import {Claim, Pause, Unpause, VaultHashes} from "../src/lib/VaultTypes.sol";

/// @notice Smoke run against the Amoy deployment: mint, deposit, claim, pause, unpause, all submitted by the deployer
///         (founder 1's evmWallet, so pause and unpause are refunded from the gas pool).
///         Before the pause the gas pool is funded, with as many deposits at `gasFee` as needed, so that neither
///         refund is capped by the pool: the measured refunds are then gasUsed x gas price (spec 16.1 step 11).
/// @dev Run through script/smoke-testnet.sh. Prints addresses, ids, gas and refunds only; never a key.
///      The printed gas and refunds come from forge's simulation; the receipts in broadcast/ are authoritative.
contract Smoke is Script {
    using stdJson for string;

    uint256 public constant AMOY_CHAIN_ID = 80002;
    uint256 public constant AMOUNT = 100e6;
    uint256 public constant CLAIM_AMOUNT = 50e6;
    /// @dev Gas the vault refunds for pause and unpause, with about 30% margin over the Polygon Amoy run of
    ///      2026-12-09 (Refunded events: 245,600 and 154,020 gas; anvil measures less, about 205,000 and 109,000).
    uint256 public constant PAUSE_REFUND_GAS = 320_000;
    uint256 public constant UNPAUSE_REFUND_GAS = 200_000;
    /// @dev At most 10 deposits (0.1 POL of fees): the smoke run fits a gas price up to about 192 gwei.
    uint256 public constant MAX_DEPOSITS = 10;

    struct Result {
        uint64 depositId;
        uint256 depositCount;
        uint256 poolBeforePause;
        uint256 expectedRefunds;
        IUsdcVault.ClaimOutcome claimOutcome;
        uint64 withdrawalId;
        uint256 depositGas;
        uint256 claimGas;
        uint256 pauseGas;
        uint256 unpauseGas;
        uint256 pauseRefund;
        uint256 unpauseRefund;
    }

    function run() external {
        require(block.chainid == AMOY_CHAIN_ID, "testnet only");
        uint256 deployerPk = vm.envUint("DEPLOYER_PRIVATE_KEY");
        uint256[3] memory founderPks = [vm.envUint("SMOKE_PK_1"), vm.envUint("SMOKE_PK_2"), vm.envUint("SMOKE_PK_3")];
        string memory json = vm.readFile(vm.envOr("DEPLOYMENT_FILE", string("deploy/testnet-deployment.json")));
        require(json.readUint(".chainId") == AMOY_CHAIN_ID, "deployment is not on Amoy");
        require(json.readBool(".usdcIsMock"), "smoke needs the MockUsdc deployment");
        UsdcVault vault = UsdcVault(json.readAddress(".vault"));
        MockUsdc usdc = MockUsdc(json.readAddress(".usdc"));

        uint256 gasPrice = vm.envOr("SMOKE_GAS_PRICE_GWEI", uint256(80)) * 1 gwei;

        Result memory r = smoke(deployerPk, founderPks, vault, usdc, gasPrice);

        console.log("vault          ", address(vault));
        console.log("usdc           ", address(usdc));
        console.log("submitter      ", vm.addr(deployerPk));
        console.log("deposit id     ", r.depositId);
        console.log("deposits       ", r.depositCount);
        console.log("deposit gas    ", r.depositGas);
        console.log("withdrawal id  ", r.withdrawalId);
        console.log("claim outcome  ", r.claimOutcome == IUsdcVault.ClaimOutcome.Paid ? "Paid" : "Queued");
        console.log("claim gas      ", r.claimGas);
        console.log("pool at pause  ", r.poolBeforePause);
        console.log("refunds needed ", r.expectedRefunds);
        console.log("pause gas      ", r.pauseGas);
        console.log("pause refund   ", r.pauseRefund);
        console.log("unpause gas    ", r.unpauseGas);
        console.log("unpause refund ", r.unpauseRefund);
        console.log("gas pool after ", vault.gasPool());
    }

    /// @param gasPrice the price the transactions will pay (the `--with-gas-price` of the run); the pool is sized
    ///        for max(gasPrice, tx.gasprice).
    function smoke(uint256 deployerPk, uint256[3] memory founderPks, UsdcVault vault, MockUsdc usdc, uint256 gasPrice)
        public
        returns (Result memory r)
    {
        require(block.chainid == AMOY_CHAIN_ID, "testnet only");
        if (tx.gasprice > gasPrice) gasPrice = tx.gasprice;
        if (gasPrice > vault.maxRefundGasPrice()) gasPrice = vault.maxRefundGasPrice();
        r.expectedRefunds = (PAUSE_REFUND_GAS + UNPAUSE_REFUND_GAS) * gasPrice;
        r.depositCount = depositsNeeded(vault, r.expectedRefunds);
        address deployer = vm.addr(deployerPk);
        uint256 g;

        vm.startBroadcast(deployerPk);
        usdc.mint(deployer, AMOUNT);
        usdc.approve(address(vault), AMOUNT);
        // AMOUNT split over depositCount deposits (each >= 10e6 > minDeposit); every one pays currentGasFee()
        uint256 each = AMOUNT / r.depositCount;
        for (uint256 i = 0; i < r.depositCount; i++) {
            uint256 amount = i + 1 == r.depositCount ? AMOUNT - each * i : each;
            uint256 fee = vault.currentGasFee();
            g = gasleft();
            uint64 id = vault.deposit{value: fee}(amount, bytes32(uint256(uint160(deployer))), 0);
            if (i == 0) {
                r.depositId = id;
                r.depositGas = g - gasleft();
            }
        }

        r.withdrawalId = uint64(block.timestamp);
        Claim memory c = Claim(r.withdrawalId, 0, deployer, CLAIM_AMOUNT, bytes32(0), address(0));
        bytes[] memory sigs = _sigs2(vault, VaultHashes.hash(c), founderPks[0], founderPks[1]);
        g = gasleft();
        r.claimOutcome = vault.claim(c, sigs);
        r.claimGas = g - gasleft();

        address f3 = vm.addr(founderPks[2]);
        Pause memory p = Pause(vault.pauseNonces(f3) + 1, uint64(block.timestamp + 30 minutes));
        bytes memory pauseSig = _sig(vault, VaultHashes.hash(p), founderPks[2]);
        uint256 pool = vault.gasPool();
        r.poolBeforePause = pool;
        require(pool >= r.expectedRefunds, "gas pool below the expected refunds");
        g = gasleft();
        vault.pause(p, pauseSig);
        r.pauseGas = g - gasleft();
        r.pauseRefund = pool - vault.gasPool();

        Unpause memory u = Unpause(vault.nonces(IUsdcVault.MsgKind.Unpause) + 1, false);
        sigs = _sigs2(vault, VaultHashes.hash(u), founderPks[0], founderPks[1]);
        pool = vault.gasPool();
        g = gasleft();
        vault.unpause(u, sigs);
        r.unpauseGas = g - gasleft();
        r.unpauseRefund = pool - vault.gasPool();
        vm.stopBroadcast();
    }

    /// @notice Deposits needed so that the gas pool holds at least `expectedRefunds` (at least one deposit).
    function depositsNeeded(UsdcVault vault, uint256 expectedRefunds) public view returns (uint256 n) {
        uint256 pool = vault.gasPool();
        if (pool >= expectedRefunds) return 1;
        uint256 fee = vault.currentGasFee();
        require(fee > 0, "gas pool cannot be funded");
        n = (expectedRefunds - pool + fee - 1) / fee;
        if (n == 0) n = 1;
        require(n <= MAX_DEPOSITS, "gas price above the smoke budget");
    }

    function _sig(UsdcVault vault, bytes32 structHash, uint256 pk) internal view returns (bytes memory) {
        (uint8 v, bytes32 rr, bytes32 ss) = vm.sign(pk, vault.hashTypedData(structHash));
        return abi.encodePacked(rr, ss, v);
    }

    /// @dev Two signatures ordered by recovered signer, as the vault requires.
    function _sigs2(UsdcVault vault, bytes32 structHash, uint256 pkA, uint256 pkB)
        internal
        view
        returns (bytes[] memory sigs)
    {
        if (vm.addr(pkA) > vm.addr(pkB)) (pkA, pkB) = (pkB, pkA);
        sigs = new bytes[](2);
        sigs[0] = _sig(vault, structHash, pkA);
        sigs[1] = _sig(vault, structHash, pkB);
    }
}
