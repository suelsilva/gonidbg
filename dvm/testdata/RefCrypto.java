import java.util.*; import java.math.*; import java.security.*; import java.security.interfaces.*; import java.security.spec.*; import javax.crypto.*; import javax.crypto.spec.*;
// Writes the reference java_keys_test.go checks this package against, with keys made
// for it each time: "case<TAB>value" lines, as a real JVM computes them.
//   javac RefCrypto.java && java RefCrypto > java_ref_crypto.txt
public class RefCrypto {
  static void p(String k,Object v){ System.out.println(k+"\t"+v); }
  static String hex(byte[] b){ StringBuilder s=new StringBuilder(); for(byte x:b) s.append(String.format("%02x",x)); return s.toString(); }
  static byte[] msg(int n){ byte[] m=new byte[n]; for(int i=0;i<n;i++) m[i]=(byte)(i*7+3); return m; }
  static byte[] sign(Signature s,PrivateKey k,byte[] m) throws Exception { s.initSign(k); s.update(m); return s.sign(); }
  static final String[] DIGESTS={"SHA-1","SHA-224","SHA-256","SHA-384","SHA-512"};
  public static void main(String[] a) throws Exception {
    for(int bits:new int[]{512,768,1024,1025,2048}){
      KeyPairGenerator g=KeyPairGenerator.getInstance("RSA"); g.initialize(bits); KeyPair kp=g.generateKeyPair(); String k="rsa"+bits+"."; int size=(bits+7)/8;
      RSAPrivateCrtKey priv=(RSAPrivateCrtKey)kp.getPrivate(); RSAPublicKey pub=(RSAPublicKey)kp.getPublic();
      p(k+"public",hex(pub.getEncoded())); p(k+"private",hex(priv.getEncoded())); p(k+"modulus",pub.getModulus()); p(k+"exponent",priv.getPrivateExponent()); p(k+"crt",priv.getCrtCoefficient());
      for(String d:new String[]{"MD5","SHA1","SHA224","SHA256","SHA384","SHA512","NONE"}) for(int n:new int[]{0,20,53}){ String v; try{ v=hex(sign(Signature.getInstance(d+"withRSA"),priv,msg(n))); }catch(Exception e){ v="!"; } p(k+"sign."+d+"withRSA."+n,v); }
      for(int n:new int[]{0,1,size-11,size-10,size}){
        Cipher c=Cipher.getInstance("RSA/ECB/PKCS1Padding"); String v; c.init(1,priv); try{ v=hex(c.doFinal(msg(n))); }catch(Exception e){ v="!"; } p(k+"private.RSA/ECB/PKCS1Padding."+n,v);
        c.init(1,pub); try{ v=hex(c.doFinal(msg(n))); }catch(Exception e){ v="!"; } p(k+"public.RSA/ECB/PKCS1Padding."+n,v);
        c=Cipher.getInstance("RSA/ECB/NoPadding"); c.init(1,pub); byte[] m=msg(n); if(n==size) m[0]=0; p(k+"raw.RSA/ECB/NoPadding."+n,hex(c.doFinal(m)));
      }
      for(String d:DIGESTS) for(String mgf:new String[]{"SHA-1","SHA-256",d}) for(int n:new int[]{0,5}) for(String label:new String[]{"","label"}){
        Cipher c=Cipher.getInstance("RSA/ECB/OAEPPadding"); String v; try{ c.init(1,pub,new OAEPParameterSpec(d,"MGF1",new MGF1ParameterSpec(mgf),new PSource.PSpecified(label.getBytes()))); v=hex(c.doFinal(msg(n))); }catch(Exception e){ v="!"; } p(k+"oaep."+d+"."+mgf+"."+n+"."+label,v); }
      for(String d:DIGESTS) for(String mgf:new String[]{"SHA-1",d}) for(int salt:new int[]{0,8,MessageDigest.getInstance(d).getDigestLength()}){
        String v; try{ Signature s=Signature.getInstance("RSASSA-PSS"); s.setParameter(new PSSParameterSpec(d,"MGF1",new MGF1ParameterSpec(mgf),salt,1)); v=hex(sign(s,priv,msg(20))); }catch(Exception e){ v="!"; } p(k+"pss."+d+"."+mgf+"."+salt,v); }
      Cipher c=Cipher.getInstance("RSA/ECB/PKCS1Padding"); c.init(Cipher.WRAP_MODE,pub); p(k+"wrap",hex(c.wrap(new SecretKeySpec(msg(16),"AES"))));
    }
    for(int bits:new int[]{256,384,521}){ KeyPairGenerator g=KeyPairGenerator.getInstance("EC"); g.initialize(bits); KeyPair kp=g.generateKeyPair(); String k="ec"+bits+".";
      p(k+"public",hex(kp.getPublic().getEncoded())); p(k+"private",hex(kp.getPrivate().getEncoded())); p(k+"s",((ECPrivateKey)kp.getPrivate()).getS());
      for(String d:new String[]{"SHA1","SHA224","SHA256","SHA384","SHA512","NONE"}) p(k+"sign."+d+"withECDSA.20",hex(sign(Signature.getInstance(d+"withECDSA"),kp.getPrivate(),msg(20)))); }
    Random r=new Random(7); BigInteger M=BigInteger.valueOf(Long.MAX_VALUE).multiply(BigInteger.valueOf(1000003)).add(BigInteger.TWO);
    for(int i=0;i<60;i++){ BigInteger x=new BigInteger(r.nextInt(130),r), y=new BigInteger(r.nextInt(70),r); if(r.nextInt(2)==0) x=x.negate(); if(r.nextInt(3)==0) y=y.negate(); if(i<4) x=BigInteger.valueOf(new long[]{0,-1,-128,128}[i]); if(y.signum()==0) y=BigInteger.ONE.negate();
      String k="big."+x+"."+y+"."; int s=r.nextInt(70);
      p(k+"bytes",hex(x.toByteArray())); p(k+"bitLength",x.bitLength()); p(k+"add",x.add(y)); p(k+"subtract",x.subtract(y)); p(k+"multiply",x.multiply(y)); p(k+"divide",x.divide(y)); p(k+"remainder",x.remainder(y)); p(k+"gcd",x.gcd(y));
      String v; try{ v=""+x.mod(y); }catch(ArithmeticException e){ v="!"; } p(k+"mod",v); try{ v=""+x.modInverse(y); }catch(ArithmeticException e){ v="!"; } p(k+"modInverse",v); try{ v=""+x.modPow(y,M); }catch(ArithmeticException e){ v="!"; } p(k+"modPow",v);
      p(k+"and",x.and(y)); p(k+"or",x.or(y)); p(k+"xor",x.xor(y)); p(k+"compareTo",x.compareTo(y)); p(k+"int",x.intValue()); p(k+"long",x.longValue()); p(k+"hex",x.toString(16)); p(k+"r36",x.toString(36)); p(k+"left."+s,x.shiftLeft(s)); p(k+"right."+s,x.shiftRight(s)); p(k+"bit."+s,x.testBit(s)); p(k+"pow",x.pow(3)); p(k+"signum",x.signum()); }
  }
}
