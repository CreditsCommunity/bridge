//! module: VaultView
//! requires: Cert Err
    /**
     * The held vault view (spec §5.4 VaultView, §5.5.1, §5.6.1; legacy Link + VaultView + applyVault):
     * the latest hour accepted, with userUsdc, nextDepositId, cap and dailyCap (10^-6 units),
     * signerNonce, withdrawOnly and blockedDepositId, and when it was accepted. The vault address and
     * its domain come from the genesis (the legacy Link is gone).
     */
    static final class VaultView implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final long HOUR_MS = 3_600_000L;
        long hour = -1;
        long userUsdc;
        long nextDepositId;
        long cap;
        long dailyCap;
        long signerNonce;
        boolean withdrawOnly;
        long blockedDepositId;
        long at;

        /**
         * A VaultView certificate (fields after bridge: hour|userUsdc|nextDepositId|cap|dailyCap|
         * signerNonce|withdrawOnly|blockedDepositId) at now: its hour is the current or the previous one
         * (`time`); its signerNonce is not above the copy's nonce nor below the held view's (`mismatch`,
         * legacy requirement e). An hour not newer than the held one changes nothing (false).
         */
        boolean apply(Cert v, long copyNonce, long now) {
            long h = v.u64(0);
            long cur = now / HOUR_MS;
            if (h != cur && h != cur - 1) {
                throw Err.err("time", "hour");
            }
            long sn = v.u64(5);
            if (sn > copyNonce || hour >= 0 && h > hour && sn < signerNonce) {
                throw Err.err("mismatch", "signerNonce");
            }
            if (h <= hour) {
                return false;
            }
            hour = h;
            userUsdc = v.units(1);
            nextDepositId = v.u64(2);
            cap = v.units(3);
            dailyCap = v.units(4);
            signerNonce = sn;
            withdrawOnly = v.bool(6);
            blockedDepositId = v.u64(7);
            at = now;
            return true;
        }

        /** getVaultView: hour|userUsdc|nextDepositId|cap|dailyCap|signerNonce|withdrawOnly|blockedDepositId|at. */
        String text() {
            return hour + "|" + userUsdc + "|" + nextDepositId + "|" + cap + "|" + dailyCap + "|" + signerNonce + "|"
                    + (withdrawOnly ? 1 : 0) + "|" + blockedDepositId + "|" + at;
        }
    }
