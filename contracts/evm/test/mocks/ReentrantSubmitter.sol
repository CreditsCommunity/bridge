// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

/// @notice Submitter contract that re-enters the vault from the refund transfer and keeps what the vault answered.
contract ReentrantSubmitter {
    address public target;
    bytes public payload;
    bytes4 public answer = 0xffffffff; // non-zero from the start: writing it in `receive` fits the refund stipend

    function arm(address target_, bytes calldata payload_) external {
        target = target_;
        payload = payload_;
    }

    function exec(address target_, bytes calldata data) external {
        (bool ok, bytes memory ret) = target_.call(data);
        if (!ok) {
            assembly {
                revert(add(ret, 32), mload(ret))
            }
        }
    }

    receive() external payable {
        (bool ok, bytes memory ret) = target.call(payload);
        answer = ok ? bytes4(0) : bytes4(ret);
    }
}
