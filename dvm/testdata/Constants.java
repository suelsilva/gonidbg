import java.io.*; import java.lang.reflect.*; import java.net.*; import java.nio.file.*; import java.util.*; import java.util.jar.*; import java.util.zip.*;
// Writes java_constants.gz: the constants, numbers and texts, that Java's classes and
// Android's have. Android's are read from its SDK:
//   java Constants.java $ANDROID_HOME/platforms/android-34/android.jar ../java_constants.gz
public class Constants {
  static String esc(String s) { StringBuilder o = new StringBuilder(); for (char c : s.toCharArray()) { if (c == '\\' || c < ' ' || c > '~') o.append(String.format("\\u%04x", (int) c)); else o.append(c); } return o.toString(); }
  static String value(Object v) { if (v instanceof String s) return "s" + esc(s); if (v instanceof Boolean b) return b ? "Z1" : "Z0"; if (v instanceof Character c) return "C" + (int) c; if (v instanceof Float f) return "F" + Integer.toHexString(Float.floatToRawIntBits(f)); if (v instanceof Double d) return "D" + Long.toHexString(Double.doubleToRawLongBits(d)); if (v instanceof Integer) return "I" + v; if (v instanceof Long) return "J" + v; if (v instanceof Short) return "S" + v; if (v instanceof Byte) return "B" + v; return null; }
  // The fields of a class file that have a ConstantValue: the SDK's others have no value of theirs.
  static Set<String> constants(InputStream in) throws IOException {
    DataInputStream d = new DataInputStream(new BufferedInputStream(in)); d.readLong(); int n = d.readUnsignedShort(); String[] text = new String[n];
    for (int i = 1; i < n; i++) switch (d.readUnsignedByte()) { case 1 -> text[i] = d.readUTF(); case 3, 4, 9, 10, 11, 12, 17, 18 -> d.readInt(); case 5, 6 -> { d.readLong(); i++; } case 15 -> { d.readByte(); d.readShort(); } default -> d.readShort(); }
    d.skipBytes(6); int k = d.readUnsignedShort(); d.skipBytes(2 * k); Set<String> out = new HashSet<>();
    for (int f = d.readUnsignedShort(); f > 0; f--) { d.readShort(); String name = text[d.readUnsignedShort()]; d.readShort(); for (int q = d.readUnsignedShort(); q > 0; q--) { if ("ConstantValue".equals(text[d.readUnsignedShort()])) out.add(name); d.skipNBytes(d.readInt()); } }
    return out; }
  public static void main(String[] a) throws Exception {
    URLClassLoader sdk = new URLClassLoader(new URL[]{Path.of(a[0]).toUri().toURL()}); Set<String> names = new TreeSet<>();
    String android = "android/(content|content/pm|content/res|os|os/storage|app|provider/Settings.*|telephony|net|net/wifi|util|view/Display|view/WindowManager.*|view/Surface|view/accessibility/Accessibility(Manager|ServiceInfo)|hardware/Sensor|hardware/SensorManager|accessibilityservice|bluetooth/BluetoothAdapter|media/AudioManager|media/AudioFormat|media/MediaDrm|location/LocationManager|graphics/PixelFormat|graphics/Color|graphics/ImageFormat|system/OsConstants|security|security/keystore|Manifest.permission)(/[^/]*)?";
    String java = "java/(lang|lang/reflect|math|util|util/regex|util/zip|util/jar|util/concurrent|io|net|nio|nio/charset|security|security/spec|text)/[^/]*|javax/crypto/[^/]*|javax/crypto/spec/[^/]*|javax/security/auth/x500/[^/]*";
    try (JarFile jar = new JarFile(a[0])) { jar.stream().map(JarEntry::getName).filter(n -> n.endsWith(".class")).map(n -> n.substring(0, n.length() - 6)).filter(n -> n.matches(android) || n.matches(java)).forEach(names::add); }
    StringBuilder out = new StringBuilder(); int n = 0;
    for (String name : names) { Class<?> c; try { c = Class.forName(name.replace('/', '.'), false, name.startsWith("java") ? null : sdk); } catch (Throwable e) { continue; } StringBuilder one = new StringBuilder(); Set<String> real = name.startsWith("java") ? null : constants(sdk.getResourceAsStream(name + ".class")); Field[] fields; try { fields = c.getDeclaredFields(); } catch (Throwable e) { continue; }
      for (Field f : fields) { int m = f.getModifiers(); if (!Modifier.isStatic(m) || !Modifier.isFinal(m) || !(Modifier.isPublic(m) || Modifier.isProtected(m)) || !(f.getType().isPrimitive() || f.getType() == String.class)) continue; try { f.setAccessible(true); } catch (Throwable e) { } String v; try { Object o = f.get(null); v = value(o); } catch (Throwable e) { continue; } if (v == null || real != null && !real.contains(f.getName())) continue; one.append(f.getName()).append(' ').append(v).append('\n'); n++; }
      if (one.length() > 0) out.append('>').append(name).append('\n').append(one); }
    try (GZIPOutputStream g = new GZIPOutputStream(new FileOutputStream(a[1])) {{ def.setLevel(9); }}) { g.write(out.toString().getBytes("US-ASCII")); } System.out.println(n + " constants, " + out.length() + " bytes"); } }
