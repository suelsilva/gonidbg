import java.io.*; import java.util.*;
// The maps of java_ref.txt again, with the HashMap, HashSet and Hashtable of Android 6
// itself, whose tables are others than a PC's. They are not here: take the sources from
// platform/libcore, android-6.0.1_r1, luni/src/main/java/java/util, into a package a6.
//   javac -cp a6 RefMaps6.java && java -cp a6:. RefMaps6 < java_ref.txt > java_ref_maps6.txt
public class RefMaps6 {
  static Map<Object,Object> make(String cls, int cap) { return switch (cls) {
    case "HashMap" -> cap < 0 ? new a6.HashMap<>() : new a6.HashMap<>(cap); case "Hashtable" -> cap < 0 ? new a6.Hashtable<>() : new a6.Hashtable<>(cap);
    case "TreeMap" -> new TreeMap<>(); default -> new LinkedHashMap<>(); }; }
  static void run(String kind, String cls, String cap, String type, String ops) {
    Map<Object,Object> h = make(cls, Integer.parseInt(cap)); int i = 0;
    for (String op : ops.split(" ")) { if (op.isEmpty()) continue; Object k = type.equals("i") ? (Object) Integer.valueOf(op.substring(1)) : op.substring(1); if (op.charAt(0) == '-') h.remove(k); else h.put(k, "" + i); i++; }
    Object r = switch (kind) { case "map" -> h; case "mapcopy" -> new a6.HashMap<>(h); case "mapset" -> new a6.HashSet<>(h.keySet());
      case "mapputall" -> { Map<Object,Object> to = new a6.HashMap<>(); to.put(type.equals("i") ? (Object) 7 : "seven", "x"); to.put(type.equals("i") ? (Object) 40 : "forty", "y"); to.putAll(h); yield to; }
      case "maptable" -> new a6.Hashtable<>(h); default -> null; };
    if (r != null) System.out.println(kind + "." + cls + "." + cap + "." + type + "." + ops + "\t" + r); }
  public static void main(String[] a) throws IOException {
    for (String l : new BufferedReader(new InputStreamReader(System.in)).lines().toList()) { String name = l.substring(0, l.indexOf('\t')); if (!name.startsWith("map.")) continue;
      String[] p = name.split("\\.", 5); for (String kind : new String[]{"map", "mapcopy", "mapset", "mapputall", "maptable"}) run(kind, p[1], p[2], p[3], p[4]); if (p[1].equals("HashMap")) run("map", "Hashtable", p[2], p[3], p[4]); } }
}
