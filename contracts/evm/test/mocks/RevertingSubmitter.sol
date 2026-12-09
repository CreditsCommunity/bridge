// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

/// @notice Submitter contract that forwards calls to the vault and refuses every POL transfer.
contract RevertingSubmitter {
    function exec(address target, bytes calldata data) external {
        (bool ok, bytes memory ret) = target.call(data);
        if (!ok) {
            assembly {
                revert(add(ret, 32), mload(ret))
            }
        }
    }

    receive() external payable {
        revert("RevertingSubmitter: no POL");
    }
}
