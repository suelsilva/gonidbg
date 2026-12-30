import java.io.*; import java.util.*; import java.security.*; import javax.crypto.*; import javax.crypto.spec.*;
// Properties, Base64 and small things as a JVM does them, for java_misc_test.go:
//   java RefMisc.java > java_ref_misc.txt
public class RefMisc {
  static String hex(byte[] b) { return b == null ? "-" : HexFormat.of().formatHex(b); }
  static String esc(String s) { StringBuilder o = new StringBuilder(); for (char c : s.toCharArray()) o.append(c > ' ' && c < 0x7f && c != '\\' && c != '%' ? "" + c : String.format("%%%04x", (int) c)); return o.toString(); }
  static void p(String k, String in, Object v) { System.out.println(k + "\t" + in + "\t" + v); }
  // sorted: a PC's Properties has not been a Hashtable since Java 9, as Android's is
  static String entries(Properties p) { StringBuilder s = new StringBuilder(); for (Map.Entry<Object, Object> e : new TreeMap<>(p).entrySet()) s.append(esc((String) e.getKey())).append('=').append(esc((String) e.getValue())).append(' '); return s.toString(); }
  public static void main(String[] a) throws Exception {
    Random r = new Random(5); String letters = "ab=: \t\f\\\n\r#!u0041é\u0100n"; Properties last = new Properties();
    for (int i = 0; i < 700; i++) { StringBuilder s = new StringBuilder(); int n = r.nextInt(24); for (int k = 0; k < n; k++) s.append(letters.charAt(r.nextInt(letters.length()))); if (i % 7 == 0) s.append("\\u00e9 = \\u4e2d\n"); String text = s.toString(), v; Properties p = new Properties(); try { p.load(new StringReader(text)); v = entries(p); } catch (IllegalArgumentException e) { v = "!" + e.getMessage(); } p("load", esc(text), v);
      if (i % 5 == 0 && !v.startsWith("!")) { p.put("extra key", " value\u4e2d\n"); ByteArrayOutputStream o = new ByteArrayOutputStream(); p.store(o, i % 2 == 0 ? null : "a comment\nin two\r\n#lines \u4e2d"); String t = o.toString("ISO-8859-1"); p("store", esc(text), esc(t.replaceAll("(?m)^#... ... .. ..:..:.*$", "#DATE"))); StringWriter w = new StringWriter(); p.store(w, null); p("storew", esc(text), esc(w.toString().replaceAll("(?m)^#... ... .. ..:..:.*$", "#DATE"))); StringWriter l = new StringWriter(); PrintWriter pw = new PrintWriter(l); p.list(pw); pw.flush(); p("list", esc(text), esc(l.toString())); } }
    for (int n = 0; n < 130; n += n < 10 ? 1 : 23) { byte[] b = new byte[n]; r.nextBytes(b); p("mime", hex(b), Base64.getMimeEncoder().encodeToString(b).replace("\r\n", "|")); p("mime20", hex(b), Base64.getMimeEncoder(22, new byte[]{'|'}).encodeToString(b)); p("bare", hex(b), Base64.getEncoder().withoutPadding().encodeToString(b)); p("url", hex(b), Base64.getUrlEncoder().encodeToString(b)); }
    letters = "ABCD+/-_= \nz09"; for (int i = 0; i < 700; i++) { StringBuilder s = new StringBuilder(); int n = r.nextInt(10); for (int k = 0; k < n; k++) s.append(letters.charAt(r.nextInt(i % 2 == 0 ? 6 : letters.length()))); if (i % 3 == 0) while (s.length() % 4 != 0) s.append('='); for (int k = 0; k < 3; k++) { Base64.Decoder d = k == 0 ? Base64.getDecoder() : k == 1 ? Base64.getUrlDecoder() : Base64.getMimeDecoder(); String v; try { v = hex(d.decode(s.toString())); } catch (IllegalArgumentException e) { v = "!" + e.getMessage(); } p("decode" + k, esc(s.toString()), v); } }
    for (int i = 0; i < 40; i++) { UUID x = new UUID(r.nextLong(), r.nextLong()), y = i % 4 == 0 ? new UUID(x.getMostSignificantBits(), r.nextLong()) : new UUID(r.nextLong(), 1); p("uuid", x + "," + y, x.compareTo(y)); }
    Cipher c = Cipher.getInstance("AES/CBC/PKCS5Padding"); c.init(1, new SecretKeySpec(new byte[16], "AES"), new IvParameterSpec("0123456789abcdef".getBytes())); p("params", "AES", hex(c.getParameters().getEncoded())); c = Cipher.getInstance("AES/GCM/NoPadding");
    for (int tag : new int[]{128}) { c.init(1, new SecretKeySpec(new byte[16], "AES"), new GCMParameterSpec(tag, "0123456789ab".getBytes())); p("params", "GCM" + tag, hex(c.getParameters().getEncoded())); }
    Properties x = new Properties(); x.put("k\"<>&'", "v <&>\"' \n é"); ByteArrayOutputStream o = new ByteArrayOutputStream(); x.storeToXML(o, "com & ent"); p("xml", "", esc(o.toString("UTF-8")));
  }
}
