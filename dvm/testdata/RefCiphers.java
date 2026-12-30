import java.util.*; import java.security.spec.*; import javax.crypto.*; import javax.crypto.spec.*;
// What a JVM's ciphers and key factories give, for java_ciphers_test.go:
//   java RefCiphers.java > java_ref_ciphers.txt
public class RefCiphers {
  static String hex(byte[] b) { return b == null ? "-" : HexFormat.of().formatHex(b); }
  static byte[] msg(int n) { byte[] m = new byte[n]; for (int i = 0; i < n; i++) m[i] = (byte) (i * 7 + 3); return m; }
  static void p(String k, Object v) { System.out.println(k + "\t" + v); }
  // In pieces: what each update gives, and the end.
  static String pieces(Cipher c, byte[] in, boolean apart) throws Exception { StringBuilder s = new StringBuilder(); int[] sizes = {5, 16, 1, 30, 7}; int at = 0; for (int i = 0; at < in.length; i++) { int n = Math.min(sizes[i % 5], in.length - at); byte[] o = c.update(in, at, n); s.append(o == null ? "" : hex(o)); if (apart) s.append('|'); at += n; } return s.append(hex(c.doFinal())).toString(); }
  public static void main(String[] a) throws Exception {
    byte[] iv16 = msg(16), iv8 = msg(8);
    String[] names = {"AES/ECB/PKCS5Padding", "AES/ECB/NoPadding", "AES/CBC/PKCS5Padding", "AES/CBC/NoPadding", "AES/CTR/NoPadding", "AES/CFB/NoPadding", "AES/CFB8/NoPadding", "AES/OFB/NoPadding", "AES/CFB/PKCS5Padding", "AES/OFB/PKCS5Padding", "DES/CBC/PKCS5Padding", "DES/CFB/NoPadding", "DESede/CBC/PKCS5Padding", "DESede/ECB/PKCS5Padding", "DESede/OFB/NoPadding", "Blowfish/ECB/PKCS5Padding", "Blowfish/CBC/PKCS5Padding", "Blowfish/CFB/NoPadding", "RC2/CBC/PKCS5Padding", "RC2/ECB/PKCS5Padding"};
    for (String n : names) for (int len : new int[]{0, 1, 8, 16, 31, 32, 48, 77, 160}) { String[] t = n.split("/"); int block = t[0].equals("AES") ? 16 : 8; if (t[2].equals("NoPadding") && t[1].matches("ECB|CBC") && len % block != 0) continue;
      for (int key : t[0].equals("AES") ? new int[]{16, 32} : t[0].equals("DES") ? new int[]{8} : t[0].equals("DESede") ? new int[]{24} : new int[]{5, 16, 24}) {
        SecretKeySpec k = new SecretKeySpec(msg(key), t[0]); Cipher c = Cipher.getInstance(n); AlgorithmParameterSpec iv = t[1].equals("ECB") ? null : new IvParameterSpec(block == 16 ? iv16 : iv8); if (iv == null) c.init(1, k); else c.init(1, k, iv);
        byte[] whole = c.doFinal(msg(len)); p("cipher." + n + "." + key + "." + len, hex(whole)); boolean apart = t[1].matches("ECB|CBC"); p("pieces." + n + "." + key + "." + len, pieces(c, msg(len), apart));
        if (iv == null) c.init(2, k); else c.init(2, k, iv); p("back." + n + "." + key + "." + len, pieces(c, whole, apart)); } }
    for (int key : new int[]{5, 16, 40}) for (int len : new int[]{1, 77}) { Cipher c = Cipher.getInstance("ARCFOUR"); c.init(1, new SecretKeySpec(msg(key), "ARCFOUR")); p("stream.ARCFOUR." + key + "." + len, pieces(c, msg(len), false)); }
    for (int len : new int[]{0, 1, 64, 65, 200}) for (int counter : new int[]{0, 1, 7}) { Cipher c = Cipher.getInstance("ChaCha20"); c.init(1, new SecretKeySpec(msg(32), "ChaCha20"), new ChaCha20ParameterSpec(msg(12), counter)); p("chacha." + counter + "." + len, pieces(c, msg(len), false)); }
    for (int len : new int[]{0, 1, 64, 65, 200}) for (int aad : new int[]{0, 5, 16}) { Cipher c = Cipher.getInstance("ChaCha20-Poly1305"); c.init(1, new SecretKeySpec(msg(32), "ChaCha20"), new IvParameterSpec(msg(12))); c.updateAAD(msg(aad)); p("poly." + aad + "." + len, pieces(c, msg(len), false)); }
    for (int key : new int[]{16, 24, 32}) for (int len : new int[]{16, 24, 32}) { Cipher c = Cipher.getInstance("AESWrap"); c.init(3, new SecretKeySpec(msg(key), "AES")); p("wrap." + key + "." + len, hex(c.wrap(new SecretKeySpec(msg(len), "AES")))); }
    for (String d : new String[]{"SHA1", "SHA224", "SHA256", "SHA384", "SHA512"}) for (String pass : new String[]{"password", "senha-ção", "x"}) for (int bits : new int[]{128, 256, 520}) for (int count : new int[]{1, 7, 1000}) p("pbkdf2." + d + "." + pass + "." + bits + "." + count, hex(SecretKeyFactory.getInstance("PBKDF2WithHmac" + d).generateSecret(new PBEKeySpec(pass.toCharArray(), msg(8), count, bits)).getEncoded()));
    for (String n : new String[]{"PBEWithMD5AndDES", "PBEWithSHA1AndDESede", "PBEWithSHA1AndRC2_40", "PBEWithSHA1AndRC2_128", "PBEWithSHA1AndRC4_40", "PBEWithSHA1AndRC4_128", "PBEWithHmacSHA1AndAES_128", "PBEWithHmacSHA256AndAES_256", "PBEWithHmacSHA512AndAES_128"}) for (String pass : new String[]{"password", "a longer one than that"}) for (int len : new int[]{0, 8, 50}) {
      SecretKey k = SecretKeyFactory.getInstance(n).generateSecret(new PBEKeySpec(pass.toCharArray())); Cipher c = Cipher.getInstance(n); c.init(1, k, n.contains("Hmac") ? new PBEParameterSpec(msg(8), 100, new IvParameterSpec(iv16)) : new PBEParameterSpec(msg(8), 100)); p("pbe." + n + "." + pass + "." + len, hex(c.doFinal(msg(len)))); }
  }
}
