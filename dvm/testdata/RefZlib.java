import java.util.*; import java.util.zip.*; import java.security.*;
// What zlib makes of the data of zlib_test.go:  java RefZlib.java > zlib_ref.txt
public class RefZlib {
  static final String[] W = "the quick brown fox jumps over the lazy dog a=1&b=2 timestamp=1700000000 deviceId sign app ver".split(" ");
  static int put(byte[] b, int i, byte[] s) { int n = Math.min(s.length, b.length - i); System.arraycopy(s, 0, b, i, n); return i + n; }
  static byte[] input(String kind, int n) { byte[] b = new byte[n]; Random r = new Random(n);
    switch (kind) { case "random": r.nextBytes(b); break; case "few": for (int i = 0; i < n; i++) b[i] = (byte) ('a' + r.nextInt(4)); break;
      case "text": for (int i = 0; i < n; ) i = put(b, i, (W[r.nextInt(W.length)] + " ").getBytes()); break;
      case "mixed": for (int i = 0; i < n; ) switch (r.nextInt(3)) { case 0: byte[] x = new byte[Math.min(r.nextInt(300), n - i)]; r.nextBytes(x); i = put(b, i, x); break;
        case 1: i = put(b, i, W[r.nextInt(W.length)].repeat(r.nextInt(40)).getBytes()); break;
        default: if (i > 0) { int from = r.nextInt(i); i = put(b, i, Arrays.copyOfRange(b, from, Math.min(from + r.nextInt(2000), i))); } } }
    return b; }
  static void run(String kind, int n, int level, int strategy, boolean raw, int chunk, int flush) throws Exception {
    byte[] in = input(kind, n), out = new byte[n * 2 + 100000]; Deflater d = new Deflater(level, raw); d.setStrategy(strategy); int len = 0;
    for (int i = 0; i < n; i += chunk) { d.setInput(in, i, Math.min(chunk, n - i)); len += d.deflate(out, len, out.length - len, flush); }
    d.finish(); while (!d.finished()) len += d.deflate(out, len, out.length - len); d.end();
    System.out.println(kind + " " + n + " " + level + " " + strategy + " " + raw + " " + chunk + " " + flush + " " + len + " " + HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(Arrays.copyOf(out, len)))); }
  public static void main(String[] a) throws Exception { String[] kinds = {"zero", "random", "few", "text", "mixed"}; int[] sizes = {0, 1, 2, 3, 10, 100, 1000, 5000, 40000, 70000, 200000};
    for (String k : kinds) for (int n : sizes) for (int l : new int[]{-1, 1, 3, 4, 9}) run(k, n, l, 0, l == 3, Math.max(n, 1), 0);
    for (String k : kinds) for (int l = 1; l <= 9; l++) run(k, 90000, l, 0, true, 90000, 0);
    for (String k : kinds) for (int s = 1; s <= 2; s++) for (int l : new int[]{1, 6}) run(k, 60000, l, s, false, 60000, 0);
    for (String k : kinds) for (int f = 0; f <= 3; f++) { if (f == 1) continue; run(k, 30000, 6, 0, false, 777, f); run(k, 80000, 2, 0, true, 8192, f); }
    for (String k : kinds) for (int n : new int[]{0, 5, 1000, 30000}) run(k, n, 0, 0, false, Math.max(n, 1), 0); }
}
