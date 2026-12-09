// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Script} from "forge-std/Script.sol";
import {
    Claim,
    SignerSet,
    FounderRemoval,
    FounderRemovalCancel,
    Whitelist,
    Cap,
    Pause,
    Unpause,
    Block,
    Migration,
    GasParams,
    MinDeposit,
    VaultHashes
} from "../src/lib/VaultTypes.sol";

/// @notice Generates testvectors/eip712.json: shared EIP-712 vectors for the vault, the Java contract and the relayer.
/// @dev The keys are public test keys on purpose. Never fund them.
contract GenVectors is Script {
    uint256 public constant VECTOR_CHAIN_ID = 80002;
    address public constant VECTOR_VAULT = address(uint160(0x5A017));
    uint256 internal constant N = 0xFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141;

    struct Key {
        string name;
        uint256 pk;
        address addr;
    }

    function vectorKey(uint256 i) public pure returns (uint256) {
        return uint256(keccak256(abi.encodePacked("credits-usdc-vault-vector-key-", vm.toString(i))));
    }

    function run() external {
        vm.writeFile("../../testvectors/eip712.json", build());
    }

    // ---------------------------------------------------------------- JSON helpers

    function _q(string memory s) internal pure returns (string memory) {
        return string.concat('"', s, '"');
    }

    function _addr(address a) internal pure returns (string memory) {
        return vm.toLowercase(vm.toString(a));
    }

    function _b32(bytes32 b) internal pure returns (string memory) {
        return vm.toLowercase(vm.toString(b));
    }

    function _kv(string memory k, string memory rawValue) internal pure returns (string memory) {
        return string.concat(_q(k), ":", rawValue);
    }

    /// decimal-string value
    function _u(string memory k, uint256 v) internal pure returns (string memory) {
        return _kv(k, _q(vm.toString(v)));
    }

    function _bool(string memory k, bool v) internal pure returns (string memory) {
        return _kv(k, _q(v ? "true" : "false"));
    }

    function _a(string memory k, address v) internal pure returns (string memory) {
        return _kv(k, _q(_addr(v)));
    }

    function _bb(string memory k, bytes32 v) internal pure returns (string memory) {
        return _kv(k, _q(_b32(v)));
    }

    function _arrA(string memory k, address[] memory v) internal pure returns (string memory) {
        string memory s = "[";
        for (uint256 i = 0; i < v.length; i++) {
            s = string.concat(s, i == 0 ? "" : ",", _q(_addr(v[i])));
        }
        return _kv(k, string.concat(s, "]"));
    }

    function _arrB(string memory k, bytes32[] memory v) internal pure returns (string memory) {
        string memory s = "[";
        for (uint256 i = 0; i < v.length; i++) {
            s = string.concat(s, i == 0 ? "" : ",", _q(_b32(v[i])));
        }
        return _kv(k, string.concat(s, "]"));
    }

    function _obj(string memory body) internal pure returns (string memory) {
        return string.concat("{", body, "}");
    }

    function _addrs(uint256 base, uint256 count) internal pure returns (address[] memory r) {
        r = new address[](count);
        for (uint256 i = 0; i < count; i++) {
            r[i] = address(uint160(base + i));
        }
    }

    function _words(uint256 base, uint256 count) internal pure returns (bytes32[] memory r) {
        r = new bytes32[](count);
        for (uint256 i = 0; i < count; i++) {
            r[i] = keccak256(abi.encodePacked("node-wallet-", base + i));
        }
    }

    // ---------------------------------------------------------------- keys and signatures

    function _keys() internal pure returns (Key[3] memory ks) {
        for (uint256 i = 0; i < 3; i++) {
            uint256 pk = vectorKey(i + 1);
            ks[i] = Key(string.concat("K", vm.toString(i + 1)), pk, vm.addr(pk));
        }
    }

    function _sortedKeys() internal pure returns (Key[3] memory ks) {
        ks = _keys();
        for (uint256 i = 0; i < 3; i++) {
            for (uint256 j = i + 1; j < 3; j++) {
                if (uint160(ks[j].addr) < uint160(ks[i].addr)) {
                    Key memory t = ks[i];
                    ks[i] = ks[j];
                    ks[j] = t;
                }
            }
        }
    }

    function _sig(Key memory k, bytes32 digest, bool highS) internal pure returns (string memory) {
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(k.pk, digest);
        string memory valid = "true";
        if (highS) {
            s = bytes32(N - uint256(s));
            v = v == 27 ? 28 : 27;
            valid = "false";
        }
        return _obj(
            string.concat(
                _kv("key", _q(k.name)),
                ",",
                _a("signer", k.addr),
                ",",
                _kv("sig", _q(vm.toLowercase(vm.toString(abi.encodePacked(r, s, v))))),
                ",",
                _kv("valid", valid)
            )
        );
    }

    function _vector(
        string memory name,
        string memory primaryType,
        string memory typeString,
        bytes32 typeHash,
        string memory message,
        bytes32 structHash,
        bool withHighS
    ) internal pure returns (string memory) {
        bytes32 digest = VaultHashes.digest(VaultHashes.domainSeparator(VECTOR_CHAIN_ID, VECTOR_VAULT), structHash);
        Key[3] memory ks = _sortedKeys();
        string memory sigs = "[";
        for (uint256 i = 0; i < 3; i++) {
            sigs = string.concat(sigs, i == 0 ? "" : ",", _sig(ks[i], digest, false));
            if (withHighS && ks[i].pk == vectorKey(1)) sigs = string.concat(sigs, ",", _sig(ks[i], digest, true));
        }
        sigs = string.concat(sigs, "]");
        return _obj(
            string.concat(
                _kv("name", _q(name)),
                ",",
                _kv("primaryType", _q(primaryType)),
                ",",
                _kv("typeString", _q(typeString)),
                ",",
                _bb("typeHash", typeHash),
                ",",
                _kv("message", message),
                ",",
                _bb("structHash", structHash),
                ",",
                _bb("digest", digest),
                ",",
                _kv("signatures", sigs)
            )
        );
    }

    // ---------------------------------------------------------------- vectors

    function build() public pure returns (string memory json) {
        string[] memory v = new string[](18);
        uint256 n;
        v[n++] =
            _claim("claim-kind0-16.1", Claim(0, 0, address(uint160(0xB0B)), 199_950_000, bytes32(0), address(0)), true);
        v[n++] = _claim(
            "claim-kind1",
            Claim(7, 1, address(uint160(0xB0B)), 5e6, keccak256("credits-recipient"), address(uint160(0xFA11))),
            false
        );
        v[n++] = _claim(
            "claim-max", Claim(type(uint64).max, 0, address(uint160(0xB0B)), 1_000_000e6, bytes32(0), address(0)), false
        );
        v[n++] = _signerSet(
            "signerset-3", SignerSet(2, _addrs(0xA1, 3), _words(1, 3), _addrs(0xB1, 3), new address[](0), false)
        );
        v[n++] = _signerSet(
            "signerset-founders-freeze",
            SignerSet(3, _addrs(0xA1, 3), _words(1, 3), _addrs(0xB1, 3), _addrs(0xF1, 2), true)
        );
        v[n++] = _signerSet(
            "signerset-empty-arrays",
            SignerSet(4, new address[](0), new bytes32[](0), new address[](0), new address[](0), false)
        );
        v[n++] = _fr("founder-removal", false, address(uint160(0xF1)), 5);
        v[n++] = _fr("founder-removal-cancel", true, address(uint160(0xF1)), 6);
        v[n++] = _wl("whitelist-3", Whitelist(7, _addrs(0xC1, 3)));
        v[n++] = _wl("whitelist-empty", Whitelist(8, new address[](0)));
        {
            Cap memory m = Cap(9, 10_000e6, 2_000e6);
            v[n++] = _vector(
                "cap",
                "Cap",
                "Cap(uint64 nonce,uint256 cap,uint256 dailyCap)",
                VaultHashes.CAP_TYPEHASH,
                _obj(string.concat(_u("nonce", m.nonce), ",", _u("cap", m.cap), ",", _u("dailyCap", m.dailyCap))),
                VaultHashes.hash(m),
                false
            );
        }
        {
            Pause memory m = Pause(10, 1_800_000_000);
            v[n++] = _vector(
                "pause",
                "Pause",
                "Pause(uint64 nonce,uint64 deadline)",
                VaultHashes.PAUSE_TYPEHASH,
                _obj(string.concat(_u("nonce", m.nonce), ",", _u("deadline", m.deadline))),
                VaultHashes.hash(m),
                false
            );
        }
        v[n++] = _unpause("unpause-true", Unpause(11, true));
        v[n++] = _unpause("unpause-false", Unpause(12, false));
        {
            Block memory m = Block(13);
            v[n++] = _vector(
                "block",
                "Block",
                "Block(uint64 nonce)",
                VaultHashes.BLOCK_TYPEHASH,
                _obj(_u("nonce", m.nonce)),
                VaultHashes.hash(m),
                false
            );
        }
        {
            Migration memory m = Migration(14, address(uint160(0xD00D)));
            v[n++] = _vector(
                "migration",
                "Migration",
                "Migration(uint64 nonce,address target)",
                VaultHashes.MIGRATION_TYPEHASH,
                _obj(string.concat(_u("nonce", m.nonce), ",", _a("target", m.target))),
                VaultHashes.hash(m),
                false
            );
        }
        v[n++] = _gas();
        {
            MinDeposit memory m = MinDeposit(16, 5e6);
            v[n++] = _vector(
                "min-deposit",
                "MinDeposit",
                "MinDeposit(uint64 nonce,uint256 amount)",
                VaultHashes.MIN_DEPOSIT_TYPEHASH,
                _obj(string.concat(_u("nonce", m.nonce), ",", _u("amount", m.amount))),
                VaultHashes.hash(m),
                false
            );
        }
        return _file(v);
    }

    function _file(string[] memory v) internal pure returns (string memory) {
        string memory vecs = "[";
        for (uint256 i = 0; i < v.length; i++) {
            vecs = string.concat(vecs, i == 0 ? "" : ",\n", v[i]);
        }
        vecs = string.concat(vecs, "]");
        string memory domain = _obj(
            string.concat(
                _kv("name", _q(VaultHashes.NAME)),
                ",",
                _kv("version", _q(VaultHashes.VERSION)),
                ",",
                _u("chainId", VECTOR_CHAIN_ID),
                ",",
                _a("verifyingContract", VECTOR_VAULT),
                ",",
                _bb("separator", VaultHashes.domainSeparator(VECTOR_CHAIN_ID, VECTOR_VAULT))
            )
        );
        Key[3] memory ks = _keys();
        string memory keys = "[";
        for (uint256 i = 0; i < 3; i++) {
            keys = string.concat(
                keys,
                i == 0 ? "" : ",",
                _obj(
                    string.concat(
                        _kv("name", _q(ks[i].name)),
                        ",",
                        _bb("privateKey", bytes32(ks[i].pk)),
                        ",",
                        _a("address", ks[i].addr)
                    )
                )
            );
        }
        keys = string.concat(keys, "]");
        return string.concat(
            "{",
            _kv("format", "1"),
            ",\n",
            _kv("domain", domain),
            ",\n",
            _kv("keys", keys),
            ",\n",
            _kv("vectors", vecs),
            "}\n"
        );
    }

    string internal constant CLAIM_TS =
        "Claim(uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallback)";
    string internal constant SIGNER_SET_TS =
        "SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders)";
    string internal constant GAS_TS =
        "GasParams(uint64 nonce,uint256 gasFee,uint256 gasPoolTarget,uint256 maxRefundPerTx,uint256 maxRefundGasPrice,uint256 maxRefundPerHour)";

    function _claim(string memory name, Claim memory m, bool highS) internal pure returns (string memory) {
        string memory msg_ = _obj(
            string.concat(
                _u("withdrawalId", m.withdrawalId),
                ",",
                _u("kind", m.kind),
                ",",
                _a("to", m.to),
                ",",
                _u("amount", m.amount),
                ",",
                _bb("creditsTo", m.creditsTo),
                ",",
                _a("fallback", m.fallbackTo)
            )
        );
        return _vector(name, "Claim", CLAIM_TS, VaultHashes.CLAIM_TYPEHASH, msg_, VaultHashes.hash(m), highS);
    }

    function _signerSet(string memory name, SignerSet memory m) internal pure returns (string memory) {
        string memory msg_ = _obj(
            string.concat(
                _u("nonce", m.nonce),
                ",",
                _arrA("signers", m.signers),
                ",",
                _arrB("nodeWallets", m.nodeWallets),
                ",",
                _arrA("evmWallets", m.evmWallets),
                ",",
                _arrA("foundersToAdd", m.foundersToAdd),
                ",",
                _bool("freezeFounders", m.freezeFounders)
            )
        );
        return
            _vector(name, "SignerSet", SIGNER_SET_TS, VaultHashes.SIGNER_SET_TYPEHASH, msg_, VaultHashes.hash(m), false);
    }

    function _fr(string memory name, bool cancel, address founder, uint64 nonce) internal pure returns (string memory) {
        string memory msg_ = _obj(string.concat(_u("nonce", nonce), ",", _a("founder", founder)));
        if (cancel) {
            return _vector(
                name,
                "FounderRemovalCancel",
                "FounderRemovalCancel(uint64 nonce,address founder)",
                VaultHashes.FOUNDER_REMOVAL_CANCEL_TYPEHASH,
                msg_,
                VaultHashes.hash(FounderRemovalCancel(nonce, founder)),
                false
            );
        }
        return _vector(
            name,
            "FounderRemoval",
            "FounderRemoval(uint64 nonce,address founder)",
            VaultHashes.FOUNDER_REMOVAL_TYPEHASH,
            msg_,
            VaultHashes.hash(FounderRemoval(nonce, founder)),
            false
        );
    }

    function _wl(string memory name, Whitelist memory m) internal pure returns (string memory) {
        return _vector(
            name,
            "Whitelist",
            "Whitelist(uint64 nonce,address[] whitelist)",
            VaultHashes.WHITELIST_TYPEHASH,
            _obj(string.concat(_u("nonce", m.nonce), ",", _arrA("whitelist", m.whitelist))),
            VaultHashes.hash(m),
            false
        );
    }

    function _unpause(string memory name, Unpause memory m) internal pure returns (string memory) {
        return _vector(
            name,
            "Unpause",
            "Unpause(uint64 nonce,bool unfounded)",
            VaultHashes.UNPAUSE_TYPEHASH,
            _obj(string.concat(_u("nonce", m.nonce), ",", _bool("unfounded", m.unfounded))),
            VaultHashes.hash(m),
            false
        );
    }

    function _gas() internal pure returns (string memory) {
        GasParams memory m = GasParams(15, 0.01 ether, 50 ether, 0.5 ether, 500 gwei, 2.5 ether);
        string memory msg_ = _obj(
            string.concat(
                _u("nonce", m.nonce),
                ",",
                _u("gasFee", m.gasFee),
                ",",
                _u("gasPoolTarget", m.gasPoolTarget),
                ",",
                _u("maxRefundPerTx", m.maxRefundPerTx),
                ",",
                _u("maxRefundGasPrice", m.maxRefundGasPrice),
                ",",
                _u("maxRefundPerHour", m.maxRefundPerHour)
            )
        );
        return
            _vector(
                "gas-params", "GasParams", GAS_TS, VaultHashes.GAS_PARAMS_TYPEHASH, msg_, VaultHashes.hash(m), false
            );
    }
}
