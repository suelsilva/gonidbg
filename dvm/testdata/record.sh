#!/bin/sh
# Writes calls/*.gz: what a JVM answers to the calls that Record.java makes.
#   ./record.sh <sdk>/platforms/android-34/android.jar <classes>
# <classes> has org.json compiled from Android's own sources (platform/libcore,
# android-14.0.0_r1, json/src/main/java, without the annotations), which a JVM has not.
set -e
jar=$1 classes=$2 here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
javac -encoding UTF-8 -cp "$classes" -d "$work" "$here/Record.java"
java -cp "$work:$classes" Record "$jar" api >"$work/api.txt"
mkdir -p "$here/calls"
U=java/util N=java/nio I=java/io Z=java/util/zip A=java/util/concurrent/atomic
rec() {
	java -Xmx700m -cp "$work:$classes" Record "$work/api.txt" "$2" 7 | gzip -9n >"$here/calls/$1.gz"
}
rec numbers "s:java/lang/Integer:16,s:java/lang/Long:16,s:java/lang/Short:12,s:java/lang/Byte:12,s:java/lang/Float:24,s:java/lang/Double:24,s:java/lang/Boolean:6,s:java/lang/Character:24,s:java/lang/Math:60,s:java/lang/StrictMath:60,o:java/math/BigInteger:60:25,o:java/math/BigDecimal:100:25,s:java/math/BigDecimal:20,s:java/math/BigInteger:12,o:java/math/MathContext:8:10,s:java/math/RoundingMode:6,o:$U/Random:20:20"
rec text "s:java/lang/String:24,o:java/lang/String:60:20,o:java/lang/StringBuilder:60:25,o:java/lang/StringBuffer:20:25,s:$U/Objects:10,o!:$U/regex/Pattern:250:22,s!:$U/regex/Pattern:80,s!:$U/regex/Matcher:10,o!:$U/StringTokenizer:20:12"
rec lists "o:$U/ArrayList:50:30,o:$U/LinkedList:30:30,o:$U/Vector:25:30,o:$U/Stack:12:30,o:$U/ArrayDeque:25:30,o:$U/PriorityQueue:30:30,o:$U/concurrent/CopyOnWriteArrayList:15:30,o:$U/concurrent/ConcurrentLinkedQueue:12:25,o:$U/BitSet:30:30,s:$U/Collections:10,s:$U/Arrays:8,s:$U/List:4,s:$U/Comparator:4"
rec maps "o:$U/HashMap:30:30,o:$U/LinkedHashMap:25:30,o:$U/TreeMap:50:35,o:$U/concurrent/ConcurrentHashMap:25:30,o:$U/Hashtable:20:30,o:$U/HashSet:20:30,o:$U/LinkedHashSet:15:30,o:$U/TreeSet:30:30,s:$U/Map:4,s:$U/Set:4,o:$A/AtomicInteger:5:30,o:$A/AtomicLong:5:30,o:$A/AtomicBoolean:3:30,o:$A/AtomicReference:3:30"
rec json "o:org/json/JSONObject:60:25,o:org/json/JSONArray:50:25,o!:org/json/JSONTokener:60:12,o:org/json/JSONStringer:25:14,s:org/json/JSONObject:10,o:java/lang/Exception:10:12"
rec nio "o:$N/ByteBuffer:90:30,o:$N/IntBuffer:25:25,o:$N/CharBuffer:40:25,o:$N/LongBuffer:15:20,o:$N/ShortBuffer:15:20,o:$N/FloatBuffer:15:20,o:$N/DoubleBuffer:15:20,s:$N/charset/Charset:12"
rec io "o!:$I/ByteArrayInputStream:40:15,o!:$I/ByteArrayOutputStream:30:15,o!:$I/BufferedInputStream:40:20,o!:$I/DataInputStream:50:20,o!:$I/DataOutputStream:30:20,o!:$I/BufferedOutputStream:20:15,o!:$I/StringReader:25:15,o!:$I/CharArrayReader:25:15,o!:$I/BufferedReader:30:20,o!:$I/InputStreamReader:30:15,o!:$I/StringWriter:20:20,o!:$I/CharArrayWriter:20:20,o!:$I/BufferedWriter:20:20,o!:$I/OutputStreamWriter:20:15,o!:$Z/Inflater:50:15,o!:$Z/Deflater:40:20,o!:$Z/InflaterInputStream:40:12,o!:$Z/GZIPInputStream:60:12,o!:$Z/DeflaterOutputStream:20:12,o!:$Z/CRC32:8:10,o!:$Z/Adler32:8:10,o!:$Z/ZipEntry:20:25"
rec net "o!:java/net/URI:500:20,s!:java/net/URI:60,s!:java/net/URLEncoder:60,s!:java/net/URLDecoder:60,o:$U/UUID:30:12,s:$U/UUID:20"
rm -rf "$work"
