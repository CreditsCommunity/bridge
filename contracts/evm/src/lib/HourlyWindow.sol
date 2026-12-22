// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

/// @notice Rolling 24-hour sum kept in 24 hourly buckets (L4). An amount added during hour `h` counts until
///         the end of hour `h + 23`, so the window covers between 23 and 24 hours of history.
library HourlyWindow {
    uint256 internal constant HOURS = 24;

    error WindowOverflow();
    error WindowUnderflow();

    struct Bucket {
        uint64 hour;
        uint192 amount;
    }

    struct Window {
        Bucket[24] b;
    }

    function total(Window storage w, uint256 nowTs) internal view returns (uint256 sum) {
        uint256 nowHour = nowTs / 1 hours;
        for (uint256 i = 0; i < HOURS; i++) {
            Bucket storage bk = w.b[i];
            uint256 h = bk.hour;
            if (h <= nowHour && h + HOURS > nowHour) sum += bk.amount;
        }
    }

    function add(Window storage w, uint256 nowTs, uint256 amount) internal {
        uint256 nowHour = nowTs / 1 hours;
        Bucket storage bk = w.b[nowHour % HOURS];
        uint256 next = bk.hour == nowHour ? bk.amount + amount : amount;
        if (next > type(uint192).max) revert WindowOverflow();
        bk.hour = uint64(nowHour);
        bk.amount = uint192(next);
    }

    /// @dev Undoes an `add` of `amount` made in the same hour (a failed payment attempt).
    function sub(Window storage w, uint256 nowTs, uint256 amount) internal {
        uint256 nowHour = nowTs / 1 hours;
        Bucket storage bk = w.b[nowHour % HOURS];
        if (bk.hour != nowHour || bk.amount < amount) revert WindowUnderflow();
        bk.amount = uint192(bk.amount - amount);
    }
}
