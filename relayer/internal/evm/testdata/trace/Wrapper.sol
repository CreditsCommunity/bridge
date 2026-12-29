// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

// Calls the vault from a contract, for the call traces of anvil_test.go. Test only, never deployed outside Anvil.
contract Wrapper {
    // an ordinary claim through a contract: CALL frame to the vault
    function forward(address vault, bytes calldata data) external {
        (bool ok,) = vault.call(data);
        require(ok, "call failed");
    }

    // the vault's code on this contract's storage: a DELEGATECALL frame to the vault that pays nothing of the vault's
    function decoy(address vault, bytes calldata data) external {
        (bool ok,) = vault.delegatecall(data);
        require(ok, "delegatecall failed");
    }

    // the vault call succeeds and its parent frame reverts; the transaction succeeds
    function swallow(address vault, bytes calldata data) external {
        try this.forwardThenRevert(vault, data) {} catch {}
    }

    function forwardThenRevert(address vault, bytes calldata data) external {
        (bool ok,) = vault.call(data);
        require(ok, "call failed");
        revert("undo");
    }
}
