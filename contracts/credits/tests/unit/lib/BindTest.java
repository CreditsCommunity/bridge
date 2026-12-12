import java.util.Map;

/**
 * shared/Bind against testvectors/bind.json (Task 1 review M7 carry, plan Task 12): the Bind and Leave struct
 * hashes and digests in the Bind domain, every signature recovered and accepted by Bind.verify/verifyLeave, and a
 * wrong signer or a changed nonce refused `signature`.
 */
final class BindTest {

    static byte[] h(String hex) {
        return CsUsdcLib.Enc.bytes(hex, (hex.length() - 2) / 2, "test");
    }

    static void testBindAndLeaveVectors() {
        Map<String, Object> f = TestJson.vectors("bind.json");
        Map<String, Object> d = TestJson.obj(f.get("domain"));
        Check.eq(d.get("separator"), CsUsdcLib.Enc.of(CsUsdcLib.Enc.domainBind(80002L)));
        int binds = 0;
        int leaves = 0;
        for (Object o : TestJson.list(f.get("vectors"))) {
            Map<String, Object> v = TestJson.obj(o);
            Map<String, Object> m = TestJson.obj(v.get("message"));
            long chain = Long.parseLong((String) m.get("chainId"));
            long nonce = Long.parseUnsignedLong((String) m.get("nonce"));
            byte[] node = h((String) m.get("nodeWallet"));
            byte[] contract = h((String) m.get("creditsContract"));
            java.util.List<Object> sigs = TestJson.list(v.get("signatures"));
            byte[] s;
            if ("Bind".equals(v.get("primaryType"))) {
                Check.eq(CsUsdcLib.Bind.BIND_TYPE, v.get("typeString"));
                String wallet = (String) m.get("evmWallet");
                String signer = (String) m.get("evmSigner");
                byte[] ret = h((String) m.get("csReturn"));
                s = CsUsdcLib.Bind.hashBind(node, wallet, signer, ret, chain, contract, nonce);
                String ws = (String) TestJson.obj(sigs.get(0)).get("sig");
                String ss = (String) TestJson.obj(sigs.get(1)).get("sig");
                CsUsdcLib.Bind.verify(chain, contract, node, wallet, signer, ret, nonce, ws, ss);
                CsUsdcLib.Bind.verify(chain, contract, node, wallet, signer, ret, nonce, ws, null);
                Check.throwsPrefix("signature",
                        () -> CsUsdcLib.Bind.verify(chain, contract, node, wallet, signer, ret, nonce, ss, ws));
                Check.throwsPrefix("signature",
                        () -> CsUsdcLib.Bind.verify(chain, contract, node, wallet, signer, ret, nonce + 1, ws, ss));
                Check.throwsPrefix("signature",
                        () -> CsUsdcLib.Bind.verify(chain, contract, node, wallet, signer, ret, nonce, "0x12", ss));
                binds++;
            } else {
                Check.eq("Leave", v.get("primaryType"));
                Check.eq(CsUsdcLib.Bind.LEAVE_TYPE, v.get("typeString"));
                s = CsUsdcLib.Bind.hashLeave(node, chain, contract, nonce);
                Map<String, Object> sg = TestJson.obj(sigs.get(0));
                String who = (String) sg.get("signer");
                String sig = (String) sg.get("sig");
                CsUsdcLib.Bind.verifyLeave(chain, contract, node, who, nonce, sig);
                Check.throwsPrefix("signature",
                        () -> CsUsdcLib.Bind.verifyLeave(chain, contract, node, who, nonce - 1, sig));
                leaves++;
            }
            Check.eq(v.get("structHash"), CsUsdcLib.Enc.of(s));
            byte[] digest = CsUsdcLib.Enc.digest(CsUsdcLib.Enc.domainBind(chain), s);
            Check.eq(v.get("digest"), CsUsdcLib.Enc.of(digest));
            for (Object so : sigs) {
                Map<String, Object> sg = TestJson.obj(so);
                Check.eq(sg.get("signer"), CsUsdcLib.Secp.recoverAddress(digest, h((String) sg.get("sig"))));
            }
        }
        Check.eq(3, binds);
        Check.eq(1, leaves);
    }
}
