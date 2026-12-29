package com.example.probe;
import java.math.BigInteger; import java.util.concurrent.Callable; import javax.crypto.*; import javax.crypto.spec.*; import java.security.spec.*;
public class Extra {
  static byte[] msg(int n) { byte[] b = new byte[n]; for (int i = 0; i < n; i++) b[i] = (byte) (i * 7 + 1); return b; }
  static String hex(byte[] b) { StringBuilder s = new StringBuilder(); for (byte x : b) s.append(String.format("%02x", x & 255)); return s.toString(); }
  static void p(String k, Callable<Object> c) { Object v; try { v = c.call(); } catch (Throwable e) { v = "!" + e.getClass().getName() + ": " + e.getMessage(); } System.out.println(k + "\t" + v); }
  static Cipher gcm(int mode, int key, int tag, int iv) throws Exception { Cipher c = Cipher.getInstance("AES/GCM/NoPadding"); c.init(mode, new SecretKeySpec(msg(key), "AES"), new GCMParameterSpec(tag, msg(iv))); return c; }
  public static void main(String[] a) {
    for (final int key : new int[]{16, 24, 32}) for (final int iv : new int[]{1, 8, 12, 16}) {
      final String n = "gcm " + key + " " + iv + " ";
      for (final int tag : new int[]{32, 96, 104, 120, 128, 136}) {
        p(n + tag + " encrypt", () -> hex(gcm(1, key, tag, iv).doFinal(msg(20))));
        p(n + tag + " back", () -> hex(gcm(2, key, tag, iv).doFinal(gcm(1, key, tag, iv).doFinal(msg(20)))));
      }
      p(n + "rubbish 5", () -> gcm(2, key, 128, iv).doFinal(msg(5)).length); p(n + "rubbish 20", () -> gcm(2, key, 128, iv).doFinal(msg(20)).length);
      p(n + "twice", () -> { Cipher c = gcm(1, key, 128, iv); c.doFinal(msg(5)); return hex(c.doFinal(msg(5))); });
      p(n + "decrypt twice", () -> { byte[] e = gcm(1, key, 128, iv).doFinal(msg(5)); Cipher c = gcm(2, key, 128, iv); c.doFinal(e); return hex(c.doFinal(e)); });
      p(n + "aad after", () -> { Cipher c = gcm(1, key, 128, iv); c.doFinal(msg(5)); c.updateAAD(msg(5)); return "ok"; });
      p(n + "update after", () -> { Cipher c = gcm(1, key, 128, iv); c.doFinal(msg(5)); c.update(msg(5)); return "ok"; });
      p(n + "again", () -> { Cipher c = gcm(1, key, 128, iv); c.doFinal(msg(5)); c.init(1, new SecretKeySpec(msg(key), "AES"), new GCMParameterSpec(128, msg(iv))); return hex(c.doFinal(msg(5))); });
      p(n + "again unused", () -> { Cipher c = gcm(1, key, 128, iv); c.init(1, new SecretKeySpec(msg(key), "AES"), new GCMParameterSpec(128, msg(iv))); return hex(c.doFinal(msg(5))); });
      p(n + "again then", () -> { Cipher c = gcm(1, key, 128, iv); c.doFinal(msg(5)); try { c.init(1, new SecretKeySpec(msg(key), "AES"), new GCMParameterSpec(128, msg(iv))); } catch (Exception e) {} return hex(c.doFinal(msg(5))); });
      p(n + "other iv", () -> { Cipher c = gcm(1, key, 128, iv); c.doFinal(msg(5)); byte[] v = msg(iv); v[0]++; c.init(1, new SecretKeySpec(msg(key), "AES"), new GCMParameterSpec(128, v)); return hex(c.doFinal(msg(5))); });
      p(n + "between", () -> { Cipher c = gcm(1, key, 128, iv); byte[] e = c.doFinal(msg(5)); c.init(2, new SecretKeySpec(msg(key), "AES"), new GCMParameterSpec(128, msg(iv))); c.doFinal(e); c.init(1, new SecretKeySpec(msg(key), "AES"), new GCMParameterSpec(128, msg(iv))); return hex(c.doFinal(msg(5))); });
    }
    for (final String s : new String[]{"12x", "", "-", "+", "+-1", "-+1", "--1", "1-2", "1+", "1234567890x", "123456789012345678x9", "x123456789", " 1", "1 ", "1_0", "0", "-0", "+7", "000x", "00000000000000000001", "0x10", "12345678901234567890123"}) p("big 10 " + s, () -> new BigInteger(s));
    for (final String s : new String[]{"zz", "0x10", "12345678x", "ff", "-FF", "", "7fffffff", "ffffffffffffffffg"}) p("big 16 " + s, () -> new BigInteger(s, 16));
    p("big 2 102", () -> new BigInteger("102", 2)); p("big 1 1", () -> new BigInteger("1", 1)); p("big 37 1", () -> new BigInteger("1", 37)); p("big 36 zz", () -> new BigInteger("zz", 36));
    p("getBoolean", () -> System.mapLibraryName("a/b"));
    for (int e = -1074; e < 1024; e++) System.out.println("double " + e + "\t" + Math.scalb(1.0, e)); for (int e = -149; e < 128; e++) System.out.println("float " + e + "\t" + Math.scalb(1f, e));
  }
}
