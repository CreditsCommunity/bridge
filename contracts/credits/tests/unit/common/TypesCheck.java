/**
 * For each contract task (plan Task 6b review, "types" per contract): the compiled Cert.TYPES of a
 * contract carries exactly the types it receives and the types it emits (a source hashes its own
 * records), plus SignerSet and Genesis, which every contract keeps; every other entry is null.
 * Call it with the contract's own array, e.g. TypesCheck.covers(CsUsdcCustody.Cert.TYPES,
 * new String[]{"VaultView", "Burn", "RelayerStatus", "Decision"}, new String[]{"Slashed", "RelayerFlag"}).
 */
final class TypesCheck {
    /** The catalogue order of Cert.C_* (plan "Certificate catalogue"). */
    static final String[] NAMES = {"SignerSet", "Genesis", "VaultView", "Mint", "Burn", "ExchangeCredit",
        "ExchangeDebits", "Slashed", "RelayerFlag", "RelayerStatus", "ConditionsDay", "VoteOutcome",
        "BootstrapConditions", "Participation", "Payees", "Payout", "Decision", "FalseClaim", "BondClear", "BandDay",
        "MintOrder"};

    private TypesCheck() {
    }

    static void covers(String[] types, String[] received, String[] emitted) {
        if (types.length != NAMES.length) {
            throw new AssertionError("TYPES has " + types.length + " entries, the catalogue " + NAMES.length);
        }
        java.util.TreeSet<String> want = new java.util.TreeSet<>(java.util.Arrays.asList("SignerSet", "Genesis"));
        for (String[] list : new String[][]{received, emitted}) {
            for (String n : list) {
                if (!java.util.Arrays.asList(NAMES).contains(n)) {
                    throw new AssertionError("unknown certificate type " + n);
                }
                want.add(n);
            }
        }
        for (int i = 0; i < NAMES.length; i++) {
            boolean listed = want.contains(NAMES[i]);
            if (listed && (types[i] == null || !types[i].startsWith(NAMES[i] + "("))) {
                throw new AssertionError(NAMES[i] + " is received or emitted but TYPES[" + i + "] is " + types[i]
                        + " (add it to the contract's \"types\" in manifest.json)");
            }
            if (!listed && types[i] != null) {
                throw new AssertionError(NAMES[i] + " is carried but neither received nor emitted"
                        + " (remove it from the contract's \"types\" in manifest.json)");
            }
        }
    }
}
