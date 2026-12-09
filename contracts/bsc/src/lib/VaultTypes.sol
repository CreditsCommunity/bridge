// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

struct Claim {
    uint64 withdrawalId;
    uint8 kind;
    address to;
    uint256 amount;
    bytes32 creditsTo;
    address fallbackTo;
}

struct SignerSet {
    uint64 nonce;
    address[] signers;
    bytes32[] nodeWallets;
    address[] bscWallets;
    address[] foundersToAdd;
    bool freezeFounders;
}

struct FounderRemoval {
    uint64 nonce;
    address founder;
}

struct FounderRemovalCancel {
    uint64 nonce;
    address founder;
}

struct Whitelist {
    uint64 nonce;
    address[] whitelist;
}

struct Cap {
    uint64 nonce;
    uint256 cap;
    uint256 dailyCap;
}

struct Pause {
    uint64 nonce;
    uint64 deadline;
}

struct Unpause {
    uint64 nonce;
    bool unfounded;
}

struct Block {
    uint64 nonce;
}

struct Migration {
    uint64 nonce;
    address target;
}

struct GasParams {
    uint64 nonce;
    uint256 gasFee;
    uint256 gasPoolTarget;
    uint256 maxRefundPerTx;
    uint256 maxRefundGasPrice;
    uint256 maxRefundPerHour;
}

struct MinDeposit {
    uint64 nonce;
    uint256 amount;
}

struct Founder {
    address signer;
    bytes32 nodeWallet;
    address bscWallet;
}

/// @notice EIP-712 type hashes and struct hashing for the Credits USDT vault messages (spec 6.2).
library VaultHashes {
    string internal constant NAME = "CreditsUsdtVault";
    string internal constant VERSION = "1";

    bytes32 internal constant DOMAIN_TYPEHASH =
        keccak256("EIP712Domain(string name,string version,uint256 chainId,address verifyingContract)");

    bytes32 internal constant CLAIM_TYPEHASH =
        keccak256("Claim(uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallback)");
    bytes32 internal constant SIGNER_SET_TYPEHASH = keccak256(
        "SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] bscWallets,address[] foundersToAdd,bool freezeFounders)"
    );
    bytes32 internal constant FOUNDER_REMOVAL_TYPEHASH = keccak256("FounderRemoval(uint64 nonce,address founder)");
    bytes32 internal constant FOUNDER_REMOVAL_CANCEL_TYPEHASH =
        keccak256("FounderRemovalCancel(uint64 nonce,address founder)");
    bytes32 internal constant WHITELIST_TYPEHASH = keccak256("Whitelist(uint64 nonce,address[] whitelist)");
    bytes32 internal constant CAP_TYPEHASH = keccak256("Cap(uint64 nonce,uint256 cap,uint256 dailyCap)");
    bytes32 internal constant PAUSE_TYPEHASH = keccak256("Pause(uint64 nonce,uint64 deadline)");
    bytes32 internal constant UNPAUSE_TYPEHASH = keccak256("Unpause(uint64 nonce,bool unfounded)");
    bytes32 internal constant BLOCK_TYPEHASH = keccak256("Block(uint64 nonce)");
    bytes32 internal constant MIGRATION_TYPEHASH = keccak256("Migration(uint64 nonce,address target)");
    bytes32 internal constant GAS_PARAMS_TYPEHASH = keccak256(
        "GasParams(uint64 nonce,uint256 gasFee,uint256 gasPoolTarget,uint256 maxRefundPerTx,uint256 maxRefundGasPrice,uint256 maxRefundPerHour)"
    );
    bytes32 internal constant MIN_DEPOSIT_TYPEHASH = keccak256("MinDeposit(uint64 nonce,uint256 amount)");

    function hash(Claim memory m) internal pure returns (bytes32) {
        return keccak256(abi.encode(CLAIM_TYPEHASH, m.withdrawalId, m.kind, m.to, m.amount, m.creditsTo, m.fallbackTo));
    }

    function hash(SignerSet memory m) internal pure returns (bytes32) {
        return keccak256(
            abi.encode(
                SIGNER_SET_TYPEHASH,
                m.nonce,
                keccak256(abi.encodePacked(m.signers)),
                keccak256(abi.encodePacked(m.nodeWallets)),
                keccak256(abi.encodePacked(m.bscWallets)),
                keccak256(abi.encodePacked(m.foundersToAdd)),
                m.freezeFounders
            )
        );
    }

    function hash(FounderRemoval memory m) internal pure returns (bytes32) {
        return keccak256(abi.encode(FOUNDER_REMOVAL_TYPEHASH, m.nonce, m.founder));
    }

    function hash(FounderRemovalCancel memory m) internal pure returns (bytes32) {
        return keccak256(abi.encode(FOUNDER_REMOVAL_CANCEL_TYPEHASH, m.nonce, m.founder));
    }

    function hash(Whitelist memory m) internal pure returns (bytes32) {
        return keccak256(abi.encode(WHITELIST_TYPEHASH, m.nonce, keccak256(abi.encodePacked(m.whitelist))));
    }

    function hash(Cap memory m) internal pure returns (bytes32) {
        return keccak256(abi.encode(CAP_TYPEHASH, m.nonce, m.cap, m.dailyCap));
    }

    function hash(Pause memory m) internal pure returns (bytes32) {
        return keccak256(abi.encode(PAUSE_TYPEHASH, m.nonce, m.deadline));
    }

    function hash(Unpause memory m) internal pure returns (bytes32) {
        return keccak256(abi.encode(UNPAUSE_TYPEHASH, m.nonce, m.unfounded));
    }

    function hash(Block memory m) internal pure returns (bytes32) {
        return keccak256(abi.encode(BLOCK_TYPEHASH, m.nonce));
    }

    function hash(Migration memory m) internal pure returns (bytes32) {
        return keccak256(abi.encode(MIGRATION_TYPEHASH, m.nonce, m.target));
    }

    function hash(GasParams memory m) internal pure returns (bytes32) {
        return keccak256(
            abi.encode(
                GAS_PARAMS_TYPEHASH,
                m.nonce,
                m.gasFee,
                m.gasPoolTarget,
                m.maxRefundPerTx,
                m.maxRefundGasPrice,
                m.maxRefundPerHour
            )
        );
    }

    function hash(MinDeposit memory m) internal pure returns (bytes32) {
        return keccak256(abi.encode(MIN_DEPOSIT_TYPEHASH, m.nonce, m.amount));
    }

    function domainSeparator(uint256 chainId, address vault) internal pure returns (bytes32) {
        return keccak256(
            abi.encode(DOMAIN_TYPEHASH, keccak256(bytes(NAME)), keccak256(bytes(VERSION)), chainId, vault)
        );
    }

    function digest(bytes32 domainSep, bytes32 structHash) internal pure returns (bytes32) {
        return keccak256(abi.encodePacked(hex"1901", domainSep, structHash));
    }
}
