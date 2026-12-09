// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Test} from "forge-std/Test.sol";
import {HourlyWindow} from "../src/lib/HourlyWindow.sol";

contract HourlyWindowHolder {
    using HourlyWindow for HourlyWindow.Window;

    HourlyWindow.Window internal w;

    function add(uint256 nowTs, uint256 amount) external {
        w.add(nowTs, amount);
    }

    function sub(uint256 nowTs, uint256 amount) external {
        w.sub(nowTs, amount);
    }

    function total(uint256 nowTs) external view returns (uint256) {
        return w.total(nowTs);
    }
}

contract HourlyWindowTest is Test {
    uint256 internal constant T0 = 100 hours;
    HourlyWindowHolder internal h;

    function setUp() public {
        h = new HourlyWindowHolder();
    }

    function test_Window_subUndoesAddInTheSameHour() public {
        h.add(T0 - 1 hours, 7);
        h.add(T0, 5);
        h.sub(T0 + 30 minutes, 5);
        assertEq(h.total(T0 + 30 minutes), 7);
        vm.expectRevert(HourlyWindow.WindowUnderflow.selector);
        h.sub(T0, 1); // the bucket of this hour is empty
        vm.expectRevert(HourlyWindow.WindowUnderflow.selector);
        h.sub(T0 + 1 hours, 1); // nothing added in this hour
        vm.expectRevert(HourlyWindow.WindowUnderflow.selector);
        h.sub(T0 + 24 hours - 1 hours, 7); // same slot as T0 - 1h, a day later: stale bucket
    }

    function test_Window_countsLast24Hours() public {
        h.add(T0, 5);
        assertEq(h.total(T0), 5);
        assertEq(h.total(T0 + 24 hours - 1), 5);
        assertEq(h.total(T0 + 24 hours), 0);
    }

    function test_Window_sumsSeveralHours() public {
        h.add(T0, 1);
        h.add(T0 + 1 hours, 2);
        h.add(T0 + 23 hours, 3);
        assertEq(h.total(T0 + 23 hours), 6);
        assertEq(h.total(T0 + 24 hours), 5);
        assertEq(h.total(T0 + 25 hours), 3);
        assertEq(h.total(T0 + 47 hours), 0);
    }

    function test_Window_sameHourAccumulates() public {
        h.add(T0, 4);
        h.add(T0 + 59 minutes, 6);
        assertEq(h.total(T0 + 1 hours), 10);
    }

    function test_Window_bucketReusedAfterADay() public {
        h.add(T0, 7);
        h.add(T0 + 24 hours, 1);
        assertEq(h.total(T0 + 24 hours), 1);
    }

    function test_Window_bucketReusedAfterManyDays() public {
        h.add(T0, 7);
        h.add(T0 + 240 hours, 2);
        assertEq(h.total(T0 + 240 hours), 2);
    }

    function test_Window_revertsOnBucketOverflow() public {
        h.add(T0, type(uint192).max);
        vm.expectRevert(HourlyWindow.WindowOverflow.selector);
        h.add(T0, 1);
    }

    function testFuzz_Window_matchesNaiveSum(uint8[8] memory hoursAfter, uint32[8] memory amounts, uint16 at)
        public
    {
        uint256 t = T0;
        uint256[] memory times = new uint256[](8);
        for (uint256 i = 0; i < 8; i++) {
            t += uint256(hoursAfter[i] % 30) * 1 hours + 17;
            times[i] = t;
            h.add(t, amounts[i]);
        }
        uint256 q = t + uint256(at % 30) * 1 hours;
        uint256 expected;
        for (uint256 i = 0; i < 8; i++) {
            if (times[i] / 1 hours + 24 > q / 1 hours) expected += amounts[i];
        }
        assertEq(h.total(q), expected);
    }
}
