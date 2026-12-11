import com.credits.scapi.annotations.Getter;
import java.math.BigInteger;
import com.credits.scapi.v3.SmartContract;

import java.util.Arrays;

/**
 * CsUsdcProbe: a test-only deployable contract (plan Task 2), never deployed on mainnet. It carries
 * three lib modules and the declared constants of a contract, so the harness runs it from the bytes
 * tools/build.py makes, and Task 3 measures the node's size limit with it. PROBE_PAD sizes the nested
 * class Pad, which build.py writes in place of the line //@PROBE_PAD: PROBE_PAD characters of
 * distinct string constants.
 */
public class CsUsdcProbe extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;
    static final String USDC_TOKEN = "";
    static final long PROBE_PAD = 0L;

    public CsUsdcProbe() {
        super();
    }

    /** keccak256("abc") as 0x + 64 hex: the lib modules run on the executor. */
    @Getter
    public String getKeccakAbc() {
        return Enc.of(Keccak.hash("abc".getBytes(java.nio.charset.StandardCharsets.US_ASCII)));
    }

    @Getter
    public long getPad() {
        return PROBE_PAD;
    }

    @Getter
    public String getUsdcToken() {
        return USDC_TOKEN;
    }

    @Getter
    public long getChainId() {
        return EVM_CHAIN_ID;
    }

    //@PROBE_PAD

    //@MODULES
}
