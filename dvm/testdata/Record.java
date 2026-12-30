import java.io.*; import java.lang.reflect.*; import java.util.*; import java.util.zip.*;

// Calls the methods of the Java library at random, by reflection, and writes what each
// call gave: java_calls_test.go makes the same calls to this package and compares.
//   java Record.java <sdk>/platforms/android-34/android.jar [seed] | gzip -9 > java_calls.txt.gz
// Only what Android has is called. A line is
//   receiver TAB class->name(signature) TAB arguments TAB result TAB receiver afterwards
// where #n is the object that the nth line of the session returned, and "=" begins a
// session. Values are written by show, below.
public class Record {
  static Set<String> api = new HashSet<>();      // class->name(signature) of Android
  static Random rnd; static PrintStream out;
  static class Obj { Object v; Class<?> as; int id; Obj(Object v, Class<?> as, int id) { this.v = v; this.as = as; this.id = id; } }
  static List<Obj> objs = new ArrayList<>(); static int lines, pool;

  // ---- how things are written
  static String esc(String s) { StringBuilder b = new StringBuilder("\""); for (char c : s.toCharArray()) if (c < 32 || c > 126 || c == '\\' || c == ';' || c == '"') b.append(String.format("\\u%04x", (int) c)); else b.append(c); return b.append('"').toString(); }
  static String show(Object o) { return show(o, 0); }
  static String show(Object o, int depth) {
    if (o == null) return "n"; if (depth > 4) return "deep";
    if (o instanceof String s) return esc(s);
    if (o instanceof Integer) return "I" + o; if (o instanceof Long) return "J" + o; if (o instanceof Short) return "S" + o; if (o instanceof Byte) return "B" + o;
    if (o instanceof Boolean b) return b ? "Z1" : "Z0"; if (o instanceof Character c) return "C" + (int) c;
    if (o instanceof Double d) return "D" + (d.isNaN() ? "nan" : Long.toHexString(Double.doubleToRawLongBits(d))); if (o instanceof Float f) return "F" + (f.isNaN() ? "nan" : Integer.toHexString(Float.floatToRawIntBits(f)));
    if (o.getClass().isArray()) { StringBuilder b = new StringBuilder("["); b.append(desc(o.getClass().getComponentType())); int n = Array.getLength(o); for (int i = 0; i < n; i++) b.append(i == 0 ? "" : ",").append(show(Array.get(o, i), depth + 1)); return b.append("]").toString(); }
    if (o instanceof Class<?> c) return "class " + c.getName(); if (o instanceof IdentityHashMap || o instanceof java.util.concurrent.ThreadLocalRandom) return "?";
    if (o instanceof java.nio.Buffer b) return buffer(b); if (quiet(o)) return "?";
    String s; try { s = o.toString(); } catch (Throwable t) { return "?"; }
    return s == null || s.matches("(?s).*[\\w.$;]@[0-9a-f]{5,8}\\b.*") ? "?" : "~" + esc(s);
  }
  static String buffer(java.nio.Buffer b) { StringBuilder s = new StringBuilder("N" + b.position() + "/" + b.limit() + "/" + b.capacity());
    if (b.capacity() <= 64) try { java.nio.Buffer d = b.duplicate(); d.clear(); Class<?> t = b instanceof java.nio.ByteBuffer ? java.nio.ByteBuffer.class : b instanceof java.nio.CharBuffer ? java.nio.CharBuffer.class : b instanceof java.nio.ShortBuffer ? java.nio.ShortBuffer.class : b instanceof java.nio.IntBuffer ? java.nio.IntBuffer.class : b instanceof java.nio.LongBuffer ? java.nio.LongBuffer.class : b instanceof java.nio.FloatBuffer ? java.nio.FloatBuffer.class : java.nio.DoubleBuffer.class; Method g = t.getMethod("get", int.class); for (int i = 0; i < d.capacity(); i++) s.append(',').append(show(g.invoke(d, i))); } catch (ReflectiveOperationException e) { return "?"; }
    return s.toString(); }
  // Objects whose text says nothing, or something that is not the same on Android.
  static boolean quiet(Object o) {
    try { Class<?> c = o.getClass().getMethod("toString").getDeclaringClass(); if (c == Object.class) return true; } catch (NoSuchMethodException e) { return true; }
    return o instanceof Comparator || o instanceof java.util.regex.Matcher || o instanceof java.security.Provider || o instanceof java.security.SecureRandom || o instanceof java.util.regex.MatchResult || o instanceof java.security.Key || o instanceof java.security.MessageDigest || o instanceof Throwable || o instanceof InputStream || o instanceof Thread || o instanceof java.nio.channels.Channel || o instanceof java.security.cert.Certificate || o instanceof javax.crypto.Cipher;
  }
  static String desc(Class<?> c) { return c.descriptorString(); }
  static String sig(Executable m) { StringBuilder b = new StringBuilder(m instanceof Constructor ? "<init>" : m.getName()).append('('); for (Class<?> p : m.getParameterTypes()) b.append(desc(p)); return b.append(')').append(m instanceof Method x ? desc(x.getReturnType()) : "V").toString(); }

  // ---- values to call with
  static final int[] INTS = {0, 1, 2, 3, 4, 5, 7, -1, -2, 8, 10, 16, 31, 32, 33, 36, 65, 97, 127, 128, 255, 256, -128, 1000, 0x10000, 0x1f600, 0xd83d, 0xdc00, Integer.MAX_VALUE, Integer.MIN_VALUE, 1234567, -987654};
  static final long[] LONGS = {0, 1, -1, 2, 3, 7, 10, 63, 64, 255, 1000, -1000, 1L << 31, -(1L << 31), 1L << 32, 1L << 53, Long.MAX_VALUE, Long.MIN_VALUE, 123456789012L, -123456789012L};
  static final double[] DOUBLES = {0, -0.0, 1, -1, 0.5, -0.5, 1.5, 2.5, -2.5, 0.1, 3.7, -3.7, 100, 1e7, 1e-3, 123456.789, 1e15, 4503599627370497.5, 1e19, 1e-10, 1e300, 1e-300, 4.9e-324, 1.7976931348623157e308, Math.PI, Math.E, Double.NaN, Double.POSITIVE_INFINITY, Double.NEGATIVE_INFINITY};
  static final String[] STRINGS = {"", "a", "abc", "Hello, World", "ação é ü", "😀 emoji", "  trim me\t\n", "a,b,,c,,", "XyZ123", "日本語", "0", "42", "-7", "+5", "0x1F", "3.25", "1e5", "true", "TRUE", "NaN", "b", "c", "k1", "k2", "key", "ABC", "ß", "İ", "ﬁ", "one two  three", "a=1&b=2", "l1\nl2\r\nl3", "zzz", "%d", "\\", "$1", "1,234", "ff", "z", "a b+c%20", "Ω"};
  static final String[] KEYS = {"a", "b", "c", "d", "e", "k1", "k2", "k3", "key", "sign", "timestamp", "deviceId", "app", "ver", "nonce", "x", "yy", "zzz"};
  static final String[] PATTERNS = {"", "a", "[a-c]+", "(\\w+)=(\\w*)", ",", "\\s+", "(?i)abc", "(?i)[a-z]+", "^\\w+", "\\w+$", "\\b\\w", "\\B", ".", ".*", ".+?", "(a|b)*", "(a|ab)(c|bcd)?", "(?<n>\\d+)", "\\d{2,}", "\\d{1,3}?", "[^,]*", "(?=b)", "(?!a)\\w", "(?<=a),", "(?<!,)b", "(.)\\1", "(?<c>.)\\k<c>", "\\p{L}+", "\\p{Lu}", "\\P{L}", "[\\p{L}&&[^a-z]]+", "[a-z&&[^bc]]", "(?s).+", "(?m)^.", "(?m).$", "\\Qa+b\\E", "x*", "x*+y", "(?>a*)b", "a?", "(a)?b?", "(?:ab)+", "\\u0061", "\\x41", "\\R", "\\X", "[\\]\\[a]", "[-a]", "\\.", "l(\\d)", "\\G\\w", "\\Z", "\\z", "\\A.", "o{2}", "(?x) a b # c", "[\\w.]+@", "(", ")", "[", "a**", "*", "a{2", "a{3,1}", "\\", "\\q", "(?<n>a)(?<n>b)", "\\k<z>", "(?z)", "[b-a]", "\\p{Foo}", "\\p{IsLatin}", "\\p{IsAlphabetic}", "\\p{Punct}", "\\p{InGreek}", "\\h", "\\v", "\\D+", "\\S+", "\\W", "(?iu)ação", "(?U)\\w+", "((a)(b))?c", "((?:x|)y)+", "(a*)+", "(a*)*b", "([a-z]+)\\s\\1", "\\d*(?=[a-z])", "\\p{javaLowerCase}", "[\\d\\s]", "[^\\d]", "$", "^", "^$", "(?m)^$", "😀", "[😀日]", "e.o"};
  static final String[] REPLACEMENTS = {"", "x", "$0", "[$0]", "$1", "<$1>$2", "\\$", "\\\\", "$", "\\", "${n}", "${c}!", "${zz}", "$9", "a$1b", "${", "$a", "é"};
  static double doubles() { return rnd.nextInt(3) == 0 ? (rnd.nextDouble() - 0.5) * Math.pow(10, rnd.nextInt(12) - 4) : DOUBLES[rnd.nextInt(DOUBLES.length)]; }
  static int ints() { return rnd.nextInt(3) > 0 ? rnd.nextInt(9) - 1 : INTS[rnd.nextInt(INTS.length)]; }
  static Object element() { return switch (pool) { case 0 -> KEYS[rnd.nextInt(KEYS.length)]; case 1 -> (Object) (rnd.nextInt(40) * 37 - 300); case 2 -> rnd.nextInt(12) == 0 ? null : STRINGS[rnd.nextInt(STRINGS.length)]; default -> rnd.nextInt(4) == 0 ? (Object) (long) rnd.nextInt(9) : rnd.nextInt(3) == 0 ? (Object) rnd.nextInt(9) : KEYS[rnd.nextInt(KEYS.length)]; }; }
  static final Object NONE = new Object();
  static boolean nulls = true;
  static Object value(Class<?> t, int depth) throws Exception {
    if (t == int.class) return ints(); if (t == long.class) return rnd.nextInt(4) == 0 ? rnd.nextLong() : rnd.nextInt(2) == 0 ? (long) ints() : LONGS[rnd.nextInt(LONGS.length)];
    if (t == short.class) return (short) ints(); if (t == byte.class) return (byte) ints(); if (t == boolean.class) return rnd.nextBoolean();
    if (t == char.class) return rnd.nextInt(4) == 0 ? "\u0000 ßЖ\ud83d\udc00中٣Ǆ".charAt(rnd.nextInt(9)) : (char) (32 + rnd.nextInt(95));
    if (t == double.class) return doubles(); if (t == float.class) return (float) doubles();
    if (t == String.class && rnd.nextInt(40) > 0) return pool == 0 && rnd.nextBoolean() ? KEYS[rnd.nextInt(KEYS.length)] : STRINGS[rnd.nextInt(STRINGS.length)];
    if (nulls && rnd.nextInt(30) == 0) return null;
    if (t == Object.class) { Object e = element(); return e == null && !nulls ? "x" : e; }
    if (t.isArray()) {
      List<Obj> old = having(t); if (!old.isEmpty() && rnd.nextInt(3) > 0) return old.get(rnd.nextInt(old.size()));
      Class<?> c = t.getComponentType(); int n = rnd.nextInt(8) == 0 ? 20 : rnd.nextInt(6); Object a = Array.newInstance(c, n);
      for (int i = 0; i < n; i++) { Object v = c.isPrimitive() || c == Object.class || c == String.class ? value(c, depth + 1) : NONE; if (v == NONE) return NONE; if (v instanceof Obj x) v = x.v; Array.set(a, i, v); }
      return keep(a, t, null, "new", show(a)); }
    List<Obj> have = having(t);
    if (!have.isEmpty() && (rnd.nextInt(4) > 0 || depth > 2)) return have.get(rnd.nextInt(have.size()));
    if (t == CharSequence.class) return STRINGS[rnd.nextInt(STRINGS.length)];
    if (t == Integer.class) return ints(); if (t == Comparable.class || t == Number.class) return element();
    if (depth > 3) return NONE; Obj made = make(t, depth + 1); return made == null ? NONE : made;
  }
  static List<Obj> having(Class<?> t) { List<Obj> r = new ArrayList<>(); for (Obj o : objs) if (t.isInstance(o.v)) r.add(o); return r; }

  // ---- calling
  static Obj keep(Object v, Class<?> as, Obj recv, String sig, String args) { Obj o = new Obj(v, as, lines); objs.add(o); write(recv, sig, args, "#" + show(v)); return o; }
  static void write(Obj recv, String sig, String args, String result) { String after = recv == null ? "" : show(recv.v);
    for (String x : args.split(";")) if (x.startsWith("#")) for (Obj o : objs) if (o.id == Integer.parseInt(x.substring(1)) && o != recv) after += "\t" + show(o.v); if (after.length() > 3000) { over = true; after = "?"; } out.println((recv == null ? "-" : "#" + recv.id) + "\t" + sig + "\t" + args + "\t" + result + "\t" + after); lines++; }
  static boolean over;
  static boolean simple(Object v) { return v == null || v instanceof String || v instanceof Number && v.getClass().getPackageName().equals("java.lang") || v instanceof Boolean || v instanceof Character; }
  static final Set<String> SKIP = Set.of("wait", "notify", "notifyAll", "getClass", "finalize", "getProvider", "identityHashCode", "describeConstable", "resolveConstantDesc", "ofDescriptors", "spliterator", "stream", "parallelStream", "chars", "codePoints", "lines", "randomUUID", "load", "loadFromXML", "storeToXML", "exit", "ints", "longs", "doubles", "splitAsStream", "results", "namedGroups", "hasNegativeLookbehind", "toIdentityString", "probablePrime", "getStackTrace", "setStackTrace", "allocateDirect", "alignedSlice", "alignmentOffset", "availableCharsets", "aliases", "newEncoder", "newDecoder", "reversed", "asIterator", "toList");
  static boolean allowed(Class<?> as, Executable m) { String s = sig(m); if (SKIP.contains(m.getName()) || m.getName().matches("(checked|sequenced|unmodifiableSequenced|newSequenced).*")) return false;
    if (m instanceof Method x && x.getName().equals("hashCode") && x.getParameterCount() == 0 && x.getDeclaringClass() == Object.class) return false;
    return api.contains(as.getName().replace('.', '/') + "->" + s) || inherits(as, s); }
  static boolean inherits(Class<?> c, String s) { if (c == null) return false; if (api.contains(c.getName().replace('.', '/') + "->" + s)) return true; for (Class<?> i : c.getInterfaces()) if (inherits(i, s)) return true; return inherits(c.getSuperclass(), s); }
  static final String[] CHARSETS = {"UTF-8", "utf8", "ISO-8859-1", "latin1", "US-ASCII", "UTF-16", "UTF-16LE", "UTF-16BE", "nope", "", "x y"};
  static byte[] packed() throws IOException { StringBuilder t = new StringBuilder(); for (int i = rnd.nextInt(12); i > 0; i--) t.append(STRINGS[rnd.nextInt(STRINGS.length)]).append(rnd.nextInt(3) == 0 ? "\n" : ""); byte[] in = t.toString().getBytes("UTF-8"); ByteArrayOutputStream b = new ByteArrayOutputStream(); OutputStream o = rnd.nextBoolean() ? new GZIPOutputStream(b) : new DeflaterOutputStream(b, new Deflater(6, rnd.nextInt(3) == 0)); o.write(in); o.close(); byte[] r = b.toByteArray(); if (rnd.nextInt(5) == 0) r = Arrays.copyOf(r, rnd.nextInt(r.length + 1)); if (rnd.nextInt(6) == 0 && r.length > 0) r[rnd.nextInt(r.length)] ^= 5; return r; }
  static Object special(Executable m, int i, Class<?> t) throws Exception { String cn = m.getDeclaringClass().getName();
    if (t == byte[].class && rnd.nextInt(2) == 0 && (cn.matches("java.util.zip.Inflater|java.io.ByteArrayInputStream"))) { byte[] b = packed(); return keep(b, t, null, "new", show(b)); }
    if (t == byte[].class && cn.matches("java.util.zip.(De|In)flater") && m.getName().matches("(de|in)flate")) { byte[] b = new byte[200 + rnd.nextInt(200)]; return keep(b, t, null, "new", show(b)); }
    if (t == String.class && (cn.equals("java.nio.charset.Charset") || cn.equals("java.lang.String") && (m instanceof Constructor && i > 0 || m.getName().equals("getBytes")) || cn.matches("java.net.URL(En|De)coder") && i == 1 || cn.matches("java.io.(InputStreamReader|OutputStreamWriter)") || cn.equals("java.io.ByteArrayOutputStream"))) return CHARSETS[rnd.nextInt(rnd.nextInt(4) == 0 ? CHARSETS.length : 8)]; if (t != String.class || rnd.nextInt(25) == 0) return NONE; String n = m.getName(); Class<?> c = m.getDeclaringClass();
    if (c == java.util.regex.Pattern.class && i == 0 && n.matches("compile|matches") || c == String.class && i == 0 && n.matches("matches|split|splitWithDelimiters|replaceAll|replaceFirst")) return PATTERNS[rnd.nextInt(PATTERNS.length)];
    if (c == String.class && i == 1 && n.matches("replaceAll|replaceFirst") || c == java.util.regex.Matcher.class && n.matches("replaceAll|replaceFirst|appendReplacement")) return REPLACEMENTS[rnd.nextInt(REPLACEMENTS.length)];
    if ((c == java.util.regex.Matcher.class || c == java.util.regex.MatchResult.class) && n.matches("start|end|group")) return rnd.nextBoolean() ? "n" : "c";
    if (c.getName().startsWith("org.json")) return JSON[rnd.nextInt(JSON.length)];
    if (m instanceof Constructor && c == java.net.URI.class && m.getParameterCount() == 1 || c == java.net.URI.class && n.matches("create|resolve")) return URIS[rnd.nextInt(URIS.length)];
    return NONE; }
  static final String[] JSON = {"a", "b", "n", "x", "{}", "[]", "{\"a\":1,\"b\":[1,2.5,null,true],\"n\":{\"x\":\"y/z\"}}", "[1,,2]", "{a:1;b=>'q'}", "[1,2", "{\"a\"", "{\"a\":}", "\"\\u00e9\\n\\/\"", "[0x1F,010,1e3,-0,9999999999,NaN,1.50]", "// c\n[1] # x", "/* c */{\"a\":\"b\"}", "nul", "null", "true", "12", "-3.5", "[\"a\\", "{\"a\":1}{", "\ufeff[1]", "[ 'x' , \"y\" ; TRUE ]", "{1:2}", "[/*", "\u0001\"\\", "", "[NaN]", "{\"a\":Infinity}"};
  static final String[] URIS = {"http://example.com", "https://user:pw@host.com:8080/a/b/../c?q=1&r=a%20b#frag", "/a/b", "../x", "?q=2", "#f", "mailto:a@b.c", "file:///tmp/x", "http://[::1]:80/", "http://ação.com/é", "a b", "http://h/%zz", "", ":x", "http://h//a/./b/", "urn:isbn:123", "//host/p", "http://a_b.com/x", "http://h:99999/", "http://h:x/", "g;x=1/../y", "http://1.2.3.4/%C3%A9", "HTTP://EXAMPLE.com/a"};
  static Obj call(Class<?> as, Obj recv, Executable m, int depth) throws Exception {
    Class<?>[] ps = m.getParameterTypes(); Object[] a = new Object[ps.length]; StringBuilder b = new StringBuilder();
    for (int i = 0; i < ps.length; i++) { Object v = special(m, i, ps[i]); if (v == NONE) v = value(ps[i], depth); if (v == NONE) return null; if (m instanceof Constructor && ps[i] == int.class && v instanceof Integer n && n > 5000) v = 16; if (tooBig(m, v)) return null; if (i > 0) b.append(';'); if (v instanceof Obj o) { b.append('#').append(o.id); v = o.v; } else b.append(show(v)); a[i] = v; }
    if (m instanceof Constructor && a.length == 3 && as.getName().matches("java.io.(ByteArrayInputStream|CharArrayReader)") && a[0] != null && ((Integer) a[1] < 0 || (Integer) a[2] < 0 || (Integer) a[1] > Array.getLength(a[0]))) return null;
    if ((as == HashMap.class || as == HashSet.class || recv != null && recv.v instanceof HashMap) && a.length > 0 && (m instanceof Constructor || m.getName().equals("putAll")) && (a[0] instanceof Collection<?> x && otherTable(x.size()) || a[0] instanceof Map<?, ?> y && otherTable(y.size()))) return null;
    if (m.getName().equals("toString") && recv != null && recv.v instanceof java.nio.Buffer && !(recv.v instanceof java.nio.CharBuffer)) return null; if (as.getName().endsWith("JSONArray") && a.length == 2 && a[0] instanceof Integer n && n > 5000) return null;
    if (m.getName().equals("clone") && recv.v instanceof HashMap<?, ?> x && otherTable(x.size())) return null;
    for (int i = 0; i + 2 < a.length; i++) if (a[i] != null && a[i].getClass().isArray() && ps[i + 1] == int.class && ps[i + 2] == int.class && rnd.nextInt(5) > 0 && !m.getDeclaringClass().getPackageName().equals("java.lang")) { // mostly a region that there is
      int n = Array.getLength(a[i]), from = rnd.nextInt(n + 1); a[i + 1] = from; a[i + 2] = rnd.nextInt(n - from + 1); if (m.getName().matches("(de|in)flate")) { a[i + 1] = from % 9; a[i + 2] = n - 9; } String[] t = b.toString().split(";", -1); t[i + 1] = "I" + a[i + 1]; t[i + 2] = "I" + a[i + 2]; b = new StringBuilder(String.join(";", t)); }
    String s = as.getName().replace('.', '/') + "->" + sig(m); Object r;
    try { m.setAccessible(false); r = m instanceof Method x ? x.invoke(recv == null ? null : recv.v, a) : ((Constructor<?>) m).newInstance(a); }
    catch (InvocationTargetException e) { Throwable t = e.getCause(); if (t instanceof Error && !(t instanceof AssertionError)) return null; write(recv, s, b.toString(), "!" + t.getClass().getName() + ": " + esc(String.valueOf(t.getMessage()))); return null; }
    catch (IllegalAccessException | IllegalArgumentException e) { return null; }
    if (r instanceof String x && x.length() > 3000) { over = true; return null; }
    if (r instanceof String x && x.matches("(?s).*[\\w.$;]@[0-9a-f]{5,8}\\b.*")) return null; // an identity
    if (r instanceof Integer && m.getName().equals("hashCode") && recv != null && (as == Collection.class || as == Queue.class || as == Deque.class || recv.v instanceof Enum || recv.v instanceof java.math.MathContext || recv.v instanceof Map.Entry)) return null;
    if (recv != null && (recv.v instanceof ArrayDeque || recv.v instanceof java.util.concurrent.ConcurrentLinkedQueue) && !(m.getName().matches("iterator|descendingIterator|size|contains|toArray"))) objs.removeIf(o -> o.v instanceof Iterator); // whose elements they may still show, or not
    Class<?> rt = m instanceof Method x ? x.getReturnType() : as;
    if (rt == void.class) { write(recv, s, b.toString(), "V"); return null; }
    if (r != null && recv != null && r == recv.v) { write(recv, s, b.toString(), "this"); return null; }
    if (simple(r)) { write(recv, s, b.toString(), show(r)); return null; }
    return keep(r, rt.isInterface() || Modifier.isPublic(rt.getModifiers()) ? rt : as, recv, s, b.toString());
  }
  // JDK 19 and later size a copied HashMap differently from Android for these counts.
  static boolean otherTable(int n) { return n == 3 || n == 6 || n == 12 || n == 24 || n == 48; }
  static boolean tooBig(Executable m, Object v) { return v instanceof Integer n && n > 5000 && (m.getName().matches("repeat|ensureCapacity|setLength|setSize|flip|set|nCopies|allocate|allocateDirect|copyOf|copyOfRange|setScale|pow|shiftLeft|setBit|flipBit|readNBytes|skip|getPrime|movePointRight|movePointLeft|scaleByPowerOfTen|probablePrime|range|clear|valueOf|init|rowInflater")) && m.getDeclaringClass().getPackageName().matches("java\\.(lang|math|nio|util|io)|javax.crypto") && !(m.getDeclaringClass().getPackageName().equals("java.lang") && m.getName().equals("valueOf")); }
  static Map<Class<?>, List<Executable>> makers = new HashMap<>();
  static Obj make(Class<?> t, int depth) throws Exception { List<Executable> l = makers.get(t); if (l == null) { l = new ArrayList<>(); Class<?> c = IMPL.getOrDefault(t, t);
      for (Constructor<?> k : sorted(c.getConstructors())) if (!Modifier.isAbstract(c.getModifiers()) && allowed(c, k) && usable(k)) l.add(k);
      if (l.isEmpty() || c.getName().startsWith("java.math") || c == String.class) for (Method k : sorted(c.getMethods())) if (Modifier.isStatic(k.getModifiers()) && c.isAssignableFrom(k.getReturnType()) && allowed(c, k) && usable(k)) l.add(k);
      makers.put(t, l); }
    for (int i = 0; i < 6 && !l.isEmpty(); i++) { Executable m = l.get(rnd.nextInt(l.size())); Obj o = call(m.getDeclaringClass(), null, m, depth); if (o != null) return o; } return null; }
  static final Map<Class<?>, Class<?>> IMPL = Map.of(Collection.class, ArrayList.class, List.class, ArrayList.class, Set.class, HashSet.class, Map.class, HashMap.class, InputStream.class, ByteArrayInputStream.class, OutputStream.class, ByteArrayOutputStream.class, Reader.class, StringReader.class, Writer.class, StringWriter.class, SortedMap.class, TreeMap.class, Checksum.class, CRC32.class);
  static boolean usable(Executable m) { if (m.getDeclaringClass() == Class.class) return false; if (m instanceof Constructor && m.getDeclaringClass().getName().matches("java.util.zip.(DeflaterOutputStream|InflaterInputStream)") && m.getParameterCount() > 1) return false; if (m.getDeclaringClass().getName().matches("java.util.zip.(De|In)flater") && m.getParameterCount() > 0 && m.getParameterTypes()[0] == java.nio.ByteBuffer.class) return false; if (m.getDeclaringClass() == Random.class && m instanceof Constructor && m.getParameterCount() == 0) return false;
    String n = m.getDeclaringClass().getSimpleName() + "." + m.getName(); if (n.matches("(Set|Map)\\.(of|copyOf|ofEntries)") && m.getParameterCount() != 1 && m.getParameterCount() != 2 || n.matches("Map\\.ofEntries|Set\\.copyOf|Map\\.copyOf") || n.equals("Set.of") && m.getParameterCount() > 0 && m.getParameterTypes()[0].isArray() || n.equals("Set.of") && m.getParameterCount() == 2) return false;
    if (n.equals("Charset.contains") || n.equals("Collections.shuffle") && m.getParameterCount() == 1) return false; if (m instanceof Constructor && m.getDeclaringClass() == java.math.BigInteger.class && m.getParameterCount() == 3 && m.getParameterTypes()[2] == Random.class) return false; for (Class<?> p : m.getParameterTypes()) if (p.getName().startsWith("java.util.function") || p.getName().contains("java.lang.invoke") || p == ThreadGroup.class || p == File.class || p == Appendable.class || p.getName().startsWith("java.nio.channels") || p.getName().startsWith("java.time") || p.getName().startsWith("java.nio.file") || p == Process.class || p == PrintStream.class || p == PrintWriter.class || p == FileDescriptor.class || p == java.security.Provider.class) return false; return true; }
  static <E extends Executable> List<E> sorted(E[] a) { List<E> l = new ArrayList<>(Arrays.asList(a)); l.removeIf(m -> m.isSynthetic()); l.sort(Comparator.comparing(Record::sig)); return l; }

  static void session(int p) { objs.clear(); lines = 0; pool = p; over = false; out.println("="); }
  static void statics(String name, int times) throws Exception { Class<?> c = Class.forName(name.replace('/', '.'));
    for (Method m : sorted(c.getMethods())) if (Modifier.isStatic(m.getModifiers()) && allowed(c, m) && usable(m)) { int n = m.getParameterCount() == 0 ? 1 : times; for (int i = 0; i < n; i++) { if (i % 8 == 0) session(i / 8 % 4); try { call(c, null, m, 0); } catch (OutOfMemoryError e) { } } } }
  static void objects(String name, int sessions, int calls) throws Exception { Class<?> c = Class.forName(name.replace('/', '.'));
    for (int s = 0; s < sessions; s++) { session(name.contains("Tree") ? s % 3 : s % 4); Obj o = make(c, 0); if (o == null) continue; objs.remove(o); objs.add(o);
      for (int i = 0; i < calls && !over; i++) { Obj r = objs.get(rnd.nextInt(3) == 0 ? rnd.nextInt(objs.size()) : objs.indexOf(o)); if (r.as.isArray()) { r = o; }
        Class<?> as = r.as; List<Method> ms = new ArrayList<>(); for (Method m : sorted(as.getMethods())) if (!Modifier.isStatic(m.getModifiers()) && allowed(as, m) && usable(m) && (!m.getName().equals("clear") && !m.getName().equals("close") || rnd.nextInt(6) == 0)) ms.add(m);
        if (ms.isEmpty()) continue; try { call(as, r, ms.get(rnd.nextInt(ms.size())), 0); } catch (OutOfMemoryError e) { } } } }

  public static void main(String[] a) throws Exception {
    Locale.setDefault(Locale.US); TimeZone.setDefault(TimeZone.getTimeZone("UTC"));
    out = new PrintStream(new BufferedOutputStream(new FileOutputStream(FileDescriptor.out), 1 << 16), false, "UTF-8"); PrintStream err = System.err; System.setOut(err);
    long seed = a.length > 2 ? Long.parseLong(a[2]) : 1; String[] plan = a[1].split(",");
    if (a[0].endsWith(".txt")) api.addAll(java.nio.file.Files.readAllLines(java.nio.file.Path.of(a[0]))); else {
    List<String> names = new ArrayList<>(); try (ZipFile z = new ZipFile(a[0])) { for (var e : Collections.list(z.entries())) if (e.getName().matches("(java|javax/crypto|org/json)/.*\\.class")) names.add(e.getName().replace(".class", "").replace('/', '.')); }
    List<String> cmd = new ArrayList<>(List.of("javap", "-s", "-public", "-cp", a[0])); cmd.addAll(names); Process pr = new ProcessBuilder(cmd).redirectErrorStream(true).start(); String cur = "", nm = null;
    for (String l : new String(pr.getInputStream().readAllBytes()).split("\n")) { var m = java.util.regex.Pattern.compile("^(?:public|final|abstract|class|interface).*?(?:class|interface|enum) ([\\w.$]+)").matcher(l); if (m.find()) { cur = m.group(1); continue; }
      m = java.util.regex.Pattern.compile("^  public .*?([\\w.$]+)\\(").matcher(l); if (m.find()) { nm = m.group(1); continue; }
      if (l.startsWith("    descriptor: (") && nm != null) api.add(cur.replace('.', '/') + "->" + (nm.equals(cur) ? "<init>" : nm) + l.substring(16)); nm = null; } }
    if (plan[0].equals("api")) { new TreeSet<>(api).forEach(out::println); out.flush(); return; }
    // plan: s:class:times (static methods), o:class:sessions:calls (objects)
    for (String p : plan) { String[] f = p.split(":"); rnd = new Random(seed * 31 + p.hashCode()); nulls = !f[0].endsWith("!"); if (f[0].startsWith("s")) statics(f[1], Integer.parseInt(f[2])); else objects(f[1], Integer.parseInt(f[2]), Integer.parseInt(f[3])); }
    out.flush();
  }
}
