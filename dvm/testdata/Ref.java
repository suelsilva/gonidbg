import java.util.*; import java.security.*; import javax.crypto.*; import javax.crypto.spec.*; import java.nio.charset.*;
// Writes the reference java_test.go checks this package against: "case<TAB>value"
// lines, as a real JVM computes them.
//   javac Ref.java && java Ref > java_ref.txt
public class Ref {
  static void p(String k,Object v){ System.out.println(k+"\t"+esc(String.valueOf(v))); }
  static String esc(String s){ StringBuilder b=new StringBuilder(); for(char c:s.toCharArray()) if(c<32||c>126||c=='\\') b.append(String.format("\\u%04x",(int)c)); else b.append(c); return b.toString(); }
  // Go strings cannot hold half a surrogate pair, and JDK 16 changed how compareToIgnoreCase takes them.
  static boolean plain(String s){ return s.codePoints().noneMatch(c->c>0xffff); }
  // JDK 19 and later size a copied HashMap differently from Android for these counts.
  static boolean sameTable(int n){ return n!=12&&n!=24&&n!=48; }
  static String hex(byte[] b){ StringBuilder s=new StringBuilder(); for(byte x:b) s.append(String.format("%02x",x)); return s.toString(); }
  public static void main(String[] a) throws Exception {
    String[] S={"","a","abc","Hello, World","ação é ü","😀 emoji 😀","  trim me\t\n","a,b,,c,,","XyZ123","日本語","zz\u0000z"};
    for(int i=0;i<S.length;i++){ String s=S[i]; String k="s"+i+".";
      p(k+"length",s.length()); p(k+"hashCode",s.hashCode()); p(k+"trim",s.trim()); p(k+"upper",s.toUpperCase(Locale.ROOT)); p(k+"lower",s.toLowerCase(Locale.ROOT));
      p(k+"split",Arrays.toString(s.split(","))); p(k+"split2",Arrays.toString(s.split(",",2))); p(k+"split-1",Arrays.toString(s.split(",",-1))); if(plain(s)) p(k+"splitchars",Arrays.toString(s.split("")));
      p(k+"replaceAll",s.replaceAll("[a-c]+","<$0>")); p(k+"replace",s.replace("a","\\$")); if(plain(s)) p(k+"replaceEmpty",s.replace("","-"));
      p(k+"indexOf",s.indexOf("e")); p(k+"lastIndexOf",s.lastIndexOf("e")); p(k+"matches",s.matches("[a-z]+"));
      for(String cs:new String[]{"UTF-8","ISO-8859-1","US-ASCII","UTF-16","UTF-16LE","UTF-16BE"}) p(k+"bytes."+cs,hex(s.getBytes(cs)));
      for(int j=0;j<S.length;j++){ p(k+"cmp"+j,s.compareTo(S[j])); if(plain(s)&&plain(S[j])) p(k+"cmpi"+j,s.compareToIgnoreCase(S[j])); }
      for(int f=0;f<=s.length();f++) if(f==0||!(Character.isLowSurrogate(s.length()>f?s.charAt(f):'x'))) p(k+"sub"+f,s.substring(f));
      p(k+"b64",Base64.getEncoder().encodeToString(s.getBytes("UTF-8"))); p(k+"uuid",UUID.nameUUIDFromBytes(s.getBytes("UTF-8")));
    }
    byte[][] bad={{(byte)0xff},{(byte)0xc3},{(byte)0xe2,(byte)0x82},{(byte)0xe2,(byte)0x82,'a'},{(byte)0xf0,(byte)0x9f,(byte)0x98,'z'},{(byte)0xed,(byte)0xa0,(byte)0x80},{(byte)0xc0,(byte)0x80},{(byte)0xf5,'x'},{(byte)0x80,(byte)0x80},{'a',(byte)0xe0,(byte)0x80,(byte)0xaf}};
    for(byte[] b:bad) p("decode."+hex(b),new String(b,"UTF-8"));
    double[] D={0,-0.0,1,0.1,100,1e7,1.0E-3,9.99e-4,123456789.125,1e21,1e-10,Double.NaN,Double.POSITIVE_INFINITY,Double.NEGATIVE_INFINITY,Math.PI,9999999.999,1.0/3};
    for(double d:D){ String k="d"+Long.toHexString(Double.doubleToRawLongBits(d))+"."; p(k+"str",d); p(k+"hash",Double.valueOf(d).hashCode()); p(k+"int",(int)d); p(k+"long",(long)d); }
    float[] F={0f,1f,0.1f,1e7f,1e-3f,3.4e38f,1.17549435E-38f,16777216f,0.33333334f}; for(float f:F){ String k="f"+Integer.toHexString(Float.floatToRawIntBits(f))+"."; p(k+"str",f); p(k+"hash",Float.valueOf(f).hashCode()); }
    long[] L={0,1,-1,5000000000L,Long.MIN_VALUE,Long.MAX_VALUE,-42}; for(long l:L){ String k="l"+l+"."; p(k+"hash",Long.valueOf(l).hashCode()); p(k+"hex",Long.toHexString(l)); p(k+"ihex",Integer.toHexString((int)l)); p(k+"r36",Long.toString(l,36)); p(k+"ibin",Integer.toBinaryString((int)l)); }
    // iteration order
    Random r=new Random(5);
    for(int t=0;t<60;t++){ int n=r.nextInt(70); StringBuilder ops=new StringBuilder(); Map<Object,Object> h; String cls;
      int cap=r.nextInt(3)==0?r.nextInt(40):-1; 
      switch(t%4){ case 0: cls="HashMap"; h=cap<0?new HashMap<>():new HashMap<>(cap); break; case 1: cls="TreeMap"; h=new TreeMap<>(); cap=-1; break; case 2: cls="LinkedHashMap"; h=new LinkedHashMap<>(); cap=-1; break; default: cls="HashMap"; h=cap<0?new HashMap<>():new HashMap<>(cap);}
      boolean ints=t%5==0;
      for(int i=0;i<n;i++){ int x=r.nextInt(200); String key=ints?""+x*7919:"k"+Integer.toString(x*x*31,36); Object ko=ints?(Object)Integer.valueOf(x*7919):key; if(r.nextInt(6)==0){ h.remove(ko); ops.append("-"+key+" "); } else { h.put(ko,""+i); ops.append("+"+key+" "); } }
      p("map."+cls+"."+cap+"."+(ints?"i":"s")+"."+ops.toString().trim(),h); p("maphash."+cls+"."+cap+"."+(ints?"i":"s")+"."+ops.toString().trim(),h.hashCode());
      if(sameTable(h.size())) p("mapcopy."+cls+"."+cap+"."+(ints?"i":"s")+"."+ops.toString().trim(),new HashMap<>(h));
      if(sameTable(h.size())) p("mapset."+cls+"."+cap+"."+(ints?"i":"s")+"."+ops.toString().trim(),new HashSet<>(h.keySet()));
    }
    byte[] key="0123456789abcdef".getBytes(), iv="fedcba9876543210".getBytes();
    for(int n:new int[]{0,1,15,16,17,64,100}){ byte[] m=new byte[n]; for(int i=0;i<n;i++) m[i]=(byte)(i*7+3);
      for(String alg:new String[]{"MD5","SHA-1","SHA-224","SHA-256","SHA-384","SHA-512"}) p("digest."+alg+"."+n,hex(MessageDigest.getInstance(alg).digest(m)));
      for(String alg:new String[]{"HmacMD5","HmacSHA1","HmacSHA256","HmacSHA512"}){ Mac mac=Mac.getInstance(alg); mac.init(new SecretKeySpec(key,alg)); p("mac."+alg+"."+n,hex(mac.doFinal(m))); }
      for(String c:new String[]{"AES","AES/ECB/PKCS5Padding","AES/CBC/PKCS5Padding","AES/CTR/NoPadding","AES/CBC/NoPadding","DESede/CBC/PKCS5Padding","DES/CBC/PKCS5Padding"}){ String al=c.split("/")[0]; byte[] k=al.equals("DES")?Arrays.copyOf(key,8):al.equals("DESede")?Arrays.copyOf("0123456789abcdefghijklmn".getBytes(),24):key; Cipher x=Cipher.getInstance(c); 
        if(c.contains("ECB")||c.equals("AES")) x.init(1,new SecretKeySpec(k,al)); else x.init(1,new SecretKeySpec(k,al),new IvParameterSpec(Arrays.copyOf(iv,al.equals("AES")?16:8)));
        String v; try{ v=hex(x.doFinal(m)); }catch(IllegalBlockSizeException e){ v="!"+e.getClass().getName(); } p("cipher."+c+"."+n,v); }
      Cipher g=Cipher.getInstance("AES/GCM/NoPadding"); g.init(1,new SecretKeySpec(key,"AES"),new GCMParameterSpec(128,Arrays.copyOf(iv,12))); g.updateAAD("aad".getBytes()); p("cipher.AES/GCM/NoPadding."+n,hex(g.doFinal(m)));
    }
    String[] ip={"0","-1","+5","2147483647","2147483648","","abc"," 1","1_0","-0"}; for(String s:ip){ String v; try{ v=""+Integer.parseInt(s);}catch(NumberFormatException e){v="!"+e.getMessage();} p("parseInt."+esc(s),v);}
    Class<?>[] C={String.class,int[].class,String[][].class,Map.Entry.class,new Object(){}.getClass(),int.class,byte[].class}; for(Class<?> c:C){ p("class."+c.getName(),c.getSimpleName()); p("classstr."+c.getName(),c); }
  }
}
