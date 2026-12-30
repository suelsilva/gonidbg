import java.io.*; import java.util.zip.*;
// Writes what java.lang.Character says of each code point, for java_char.go:
//   java Chars.java java_chars.gz
// A run of code points that are alike is one record: how many, type, directionality, flags,
// numeric value, and the distances to the lower, upper and title case. After them come
// the ones whose upper case is more than one character.
public class Chars {
  static DataOutputStream o;
  static void u(int v) throws IOException { while (v >= 128 || v < 0) { o.write(v & 127 | 128); v >>>= 7; } o.write(v); }
  static void s(int v) throws IOException { u(v << 1 ^ v >> 31); }
  static int[] of(int c) { boolean[] f = {Character.isMirrored(c), Character.isAlphabetic(c), Character.isIdeographic(c), Character.isJavaIdentifierStart(c), Character.isJavaIdentifierPart(c), Character.isUnicodeIdentifierStart(c), Character.isUnicodeIdentifierPart(c), Character.isIdentifierIgnorable(c), Character.isWhitespace(c), Character.isLowerCase(c), Character.isUpperCase(c), Character.isEmoji(c), Character.isEmojiPresentation(c), Character.isEmojiModifier(c), Character.isEmojiModifierBase(c), Character.isEmojiComponent(c), Character.isExtendedPictographic(c)};
    int b = 0; for (int i = 0; i < f.length; i++) if (f[i]) b |= 1 << i;
    return new int[]{Character.getType(c), Character.getDirectionality(c), b, Character.getNumericValue(c), Character.toLowerCase(c) - c, Character.toUpperCase(c) - c, Character.toTitleCase(c) - c}; }
  public static void main(String[] a) throws IOException {
    o = new DataOutputStream(new GZIPOutputStream(new FileOutputStream(a[0])));
    // numbers go up one by one: only their distance to the code point is the same
    int from = 0; int[] was = of(0);
    for (int c = 1; c <= 0x110000; c++) { int[] now = c < 0x110000 ? of(c) : null; boolean same = now != null; for (int i = 0; same && i < 7; i++) same = now[i] == was[i] || i == 3 && was[3] >= 0 && now[3] - was[3] == c - from;
      if (!same) { u(c - from); u(was[0]); s(was[1]); u(was[2]); s(was[3]); s(was[4]); s(was[5]); s(was[6]); from = c; was = now; } }
    u(0);
    for (int c = 0; c < 0x110000; c++) { String x = new String(Character.toChars(c)).toUpperCase(java.util.Locale.ROOT); if (x.codePointCount(0, x.length()) > 1) { u(c); int[] p = x.codePoints().toArray(); u(p.length); for (int q : p) u(q); } }
    o.close();
  }
}
