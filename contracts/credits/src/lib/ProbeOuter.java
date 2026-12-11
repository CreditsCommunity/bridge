import com.credits.scapi.annotations.Getter;
import java.math.BigInteger;
import com.credits.scapi.v3.SmartContract;

import java.util.ArrayList;
import java.util.Arrays;

/**
 * CsUsdcProbe: a test-only deployable contract (plan Task 2), never deployed on mainnet. It carries
 * four lib modules and the declared constants of a contract, so the harness runs it from the bytes
 * tools/build.py makes, and Task 3 measures the node's size limit with it. PROBE_PAD sizes the nested
 * class Pad, which build.py writes in place of the line //@PROBE_PAD: PROBE_PAD characters of
 * distinct string constants. A small bounded state (Task 8: records, one channel end, its dedup window
 * and the hourly snapshot) gives the bounds framework (tests/perf_bounds.py, tests/bounds/probe.py) and
 * the harness a state to fill, a refusal and the channel accumulator on the executor.
 */
public class CsUsdcProbe extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;
    static final String USDC_TOKEN = "";
    static final long PROBE_PAD = 0L;
    static final int MAX_RECORDS = 2048;
    static final int MAX_FILL = 64;

    long lastTime;
    final ArrayList<byte[]> records = new ArrayList<>();
    final Chan chan = new Chan("burns");
    final SeqWin window = new SeqWin();
    final Snap snap = new Snap();

    public CsUsdcProbe() {
        super();
    }

    /** keccak256("abc") as 0x + 64 hex: the lib modules run on the executor. */
    @Getter
    public String getKeccakAbc() {
        return Enc.of(Keccak.hash("abc".getBytes(java.nio.charset.StandardCharsets.US_ASCII)));
    }

    /**
     * Adds n records (1-64; `limit` otherwise, or beyond MAX_RECORDS, before any change): record i is
     * keccak256 of i as 8 bytes big-endian, added to the channel end under key text i once (SeqWin). The
     * hour's snapshot is taken first. Returns the record count.
     */
    public long fill(long n) {
        long now = Math.max(getBlockchainTimeMills(), lastTime);
        lastTime = now;
        if (n < 1 || n > MAX_FILL || records.size() + n > MAX_RECORDS) {
            throw Err.err("limit", "records");
        }
        snap.take(now, new long[] {records.size()}, new Chan[] {chan});
        for (long k = 0; k < n; k++) {
            long i = records.size() + 1;
            byte[] h = Keccak.hash(java.nio.ByteBuffer.allocate(8).putLong(i).array());
            records.add(h);
            if (window.first(i)) {
                chan.add(Long.toString(i), h);
            }
        }
        return records.size();
    }

    @Getter
    public long getCount() {
        return records.size();
    }

    /** channel|role|counter|acc (the Custody form: the probe has no Json). */
    @Getter
    public String getChannels() {
        return Chan.text(new String[] {"burns"}, new int[] {Chan.SOURCE}, new Chan[] {chan});
    }

    @Getter
    public String getSnapshot() {
        return snap.text();
    }

    @Getter
    public long getTime() {
        return getBlockchainTimeMills();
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
