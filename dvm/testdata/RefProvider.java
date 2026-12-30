import java.security.*; import java.security.spec.*; import java.util.*; import javax.crypto.*; import javax.crypto.spec.*;
// AlgorithmParameters, and buffers that are too small, as a JVM does them, for
// java_provider_test.go:
//   java RefProvider.java > java_ref_provider.txt
public class RefProvider {
  static String hex(byte[] b) { return b == null ? "-" : HexFormat.of().formatHex(b); }
  interface F { Object get() throws Exception; }
  static void p(String k, F f) { Object v; try { v = f.get(); } catch (Exception e) { v = "!" + e.getClass().getName(); } System.out.println(k + "\t" + v); }
  static String spec(AlgorithmParameterSpec s) {
    if (s instanceof GCMParameterSpec g) return "gcm " + g.getTLen() + " " + hex(g.getIV());
    if (s instanceof IvParameterSpec i) return "iv " + hex(i.getIV());
    if (s instanceof ECGenParameterSpec e) return "name " + e.getName();
    if (s instanceof ECParameterSpec e) return "ec " + e.getOrder().toString(16);
    return String.valueOf(s);
  }
  public static void main(String[] a) throws Exception {
    byte[] iv16 = "0123456789abcdef".getBytes(), iv12 = "0123456789ab".getBytes(), iv8 = "01234567".getBytes();
    Map<String, AlgorithmParameterSpec> specs = new LinkedHashMap<>();
    specs.put("iv16", new IvParameterSpec(iv16)); specs.put("iv8", new IvParameterSpec(iv8)); specs.put("gcm128", new GCMParameterSpec(128, iv12)); specs.put("gcm96", new GCMParameterSpec(96, iv12)); specs.put("gcm104", new GCMParameterSpec(104, iv16));
    for (String c : new String[]{"secp256r1", "secp384r1", "secp521r1"}) specs.put(c, new ECGenParameterSpec(c));
    Class<?>[] classes = {IvParameterSpec.class, GCMParameterSpec.class, ECParameterSpec.class, ECGenParameterSpec.class};
    for (String alg : new String[]{"AES", "DES", "DESede", "Blowfish", "GCM", "EC"})
      for (String s : specs.keySet()) {
        if (alg.equals("Blowfish") && !s.equals("iv8") || alg.startsWith("DES") && s.equals("iv16") || alg.equals("AES") && s.equals("iv8")) continue;
        AlgorithmParameters x = AlgorithmParameters.getInstance(alg); String k = alg + " " + s;
        p("init " + k, () -> { x.init(specs.get(s)); return "ok"; });
        byte[][] enc = {null}; try { enc[0] = x.getEncoded(); } catch (Exception e) { continue; }
        if (enc[0] == null) continue;
        p("encoded " + k, () -> hex(enc[0]));
        AlgorithmParameters y = AlgorithmParameters.getInstance(alg); y.init(enc[0]);
        for (Class<?> c : classes) p("spec " + k + " " + c.getSimpleName(), () -> spec(y.getParameterSpec(c.asSubclass(AlgorithmParameterSpec.class))));
        p("name " + k, () -> y.getAlgorithm());
      }
    for (String alg : new String[]{"AES", "GCM", "EC"}) p("decode " + alg, () -> { AlgorithmParameters x = AlgorithmParameters.getInstance(alg); x.init(new byte[]{9, 9}); return "ok"; });
    for (int len : new int[]{0, 31, 32, 40}) for (int at : new int[]{0, 5, 9}) {
      Mac m = Mac.getInstance("HmacSHA256"); m.init(new SecretKeySpec(iv16, "x")); m.update(iv8);
      byte[] out = new byte[len]; p("mac " + len + " " + at, () -> { m.doFinal(out, at); return hex(out); }); p("mac after " + len + " " + at, () -> hex(m.doFinal()));
      for (int max : new int[]{0, 31, 32, 33}) { MessageDigest d = MessageDigest.getInstance("SHA-256"); d.update(iv8); byte[] o = new byte[len]; p("digest " + len + " " + at + " " + max, () -> d.digest(o, at, max) + " " + hex(o)); }
    }
    MessageDigest d = MessageDigest.getInstance("SHA-256"); p("digest null", () -> d.digest(null, 0, 32)); Mac m = Mac.getInstance("HmacSHA256"); m.init(new SecretKeySpec(iv16, "x")); p("mac null", () -> { m.doFinal(null, 0); return ""; });
    p("max", () -> Cipher.getMaxAllowedKeyLength("AES")); p("maxspec", () -> Cipher.getMaxAllowedParameterSpec("AES"));
    p("seed", () -> SecureRandom.getSeed(7).length); p("seed -1", () -> SecureRandom.getSeed(-1).length);
  }
}
