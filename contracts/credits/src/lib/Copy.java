//! module: Copy
//! requires: Cert Enc Err
    /**
     * A contract's copy of the signer set (§5.3, plan Task 7): set 0 from the genesis, then every
     * SignerSet the vault accepts, in nonce order. The copy counts only its own members (Lag): a
     * member removed by a newer set still counts until the copy applies that set, a new member only
     * after. Thresholds are those of the copy's N. Rendered as text only (no Json: Custody, S15).
     */
    static final class Copy implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        long nonce;
        long appliedAt;
        Members members;

        Members members() {
            if (members == null) {
                throw Err.err("state", "no signer set");
            }
            return members;
        }

        int n() {
            return members().signers.length;
        }

        int t() {
            return Cert.threshold(n());
        }

        int majority() {
            return Cert.majority(n());
        }

        int twoThirds() {
            return Cert.twoThirds(n());
        }

        int u() {
            return Cert.unpause(n());
        }

        /** Set 0 of the genesis (§5.14 step 6), once. */
        void genesis(Members set0, long now) {
            if (members != null) {
                throw Err.err("done", "signer set 0 is held");
            }
            members = set0;
            nonce = 0;
            appliedAt = now;
        }

        /**
         * Applies set nonce + 1 exactly as the vault does (§5.3): the vault's SignerSet message, hashed
         * in the vault's domain (vaultDomain, from the genesis) through Members.hashStruct, signed by a majority
         * of the current members (C-3: the vault asks the same, so no T below the majority can own a copy).
         * An older or equal nonce throws `done`, a later one `state`. No key is
         * ever excluded here (M7, controller ruling of Task 7): Custody applies every set exactly as the
         * vault does, so its slashed keys count for a SignerSet and are excluded only when it counts the
         * other certificate types (Cert.signers with its mask); a set listing a slashed key is applied,
         * so the copy never stalls behind the vault. chainId is the relay's chain (the vault's chain id
         * is already in vaultDomain); payload must be the certificate's.
         */
        String applySignerSet(long chainId, byte[] vaultDomain, Cert setFields, String payload, String sigs, long now) {
            Members m = members();
            if (setFields.type != Cert.C_SIGNER_SET) {
                throw Err.err("state", "not a signer set");
            }
            long next = setFields.u64(0);
            if (next <= nonce) {
                throw Err.err("done", "signer set applied");
            }
            if (next != nonce + 1) {
                throw Err.err("state", "signer set nonce ahead");
            }
            if (!setFields.payload.equals(payload)) {
                throw Cert.bad();
            }
            byte[] digest = Enc.digest(vaultDomain, setFields.members.hashStruct(next, setFields.bool(1)));
            Cert.need(Cert.signers(digest, sigs, m, 0L), majority());
            members = setFields.members;
            nonce = next;
            appliedAt = now;
            return "applied";
        }

        /** nonce|appliedAt|members (the SignerSet payload form). */
        String text() {
            return String.join("|", Long.toString(nonce), Long.toString(appliedAt), members().text());
        }
    }
