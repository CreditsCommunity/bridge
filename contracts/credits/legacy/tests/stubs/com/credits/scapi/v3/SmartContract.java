package com.credits.scapi.v3;

import java.math.BigDecimal;

/**
 * Compile-only stub of com.credits.scapi.v3.SmartContract (contract-executor
 * sc-api-support/src/main/java/com/credits/scapi/v3/SmartContract.java): the same protected
 * fields and method signatures, for local javac and the unit tests. Every API call throws: the
 * nested classes under test never touch the SmartContract API.
 */
public abstract class SmartContract implements java.io.Serializable {

    private static final long serialVersionUID = -7107388825339899265L;

    protected final transient long accessId;
    protected final transient String initiator;
    protected final String contractAddress;

    public SmartContract() {
        initiator = null;
        accessId = 0L;
        contractAddress = null;
    }

    final protected void sendTransaction(String from, String to, double amount, byte... userData) {
        throw new UnsupportedOperationException("stub");
    }

    final protected Object invokeExternalContract(String contractAddress, String method, Object... params) {
        throw new UnsupportedOperationException("stub");
    }

    final protected byte[] getSeed() {
        throw new UnsupportedOperationException("stub");
    }

    final protected BigDecimal getBalance(String addressBase58) {
        throw new UnsupportedOperationException("stub");
    }

    final protected long getBlockchainTimeMills() {
        throw new UnsupportedOperationException("stub");
    }
}
