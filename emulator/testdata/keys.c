// Test library for what native code asks of Java's keys: a message encrypted with a
// public key that comes in the library, a request signed, and errors looked for as
// native code does.
//
// Build (the prebuilts are keys.so and keys-arm32.so), with the NDK's compiler:
//   aarch64-linux-android23-clang -shared -fPIC -Oz -s -o keys.so keys.c
//   armv7a-linux-androideabi23-clang -mthumb with the same options and -o keys-arm32.so
#include <jni.h>
#include <string.h>

#define F(name) JNICALL Java_com_example_Keys_##name
#define STATIC(cls, name, sig) cls, (*e)->GetStaticMethodID(e, cls, name, sig)
#define METHOD(obj, name, sig) obj, (*e)->GetMethodID(e, (*e)->GetObjectClass(e, obj), name, sig)

static jobject named(JNIEnv *e, const char *class, const char *name) {
    char sig[128] = "(Ljava/lang/String;)L";
    strcat(strcat(sig, class), ";");
    jclass c = (*e)->FindClass(e, class);
    return (*e)->CallStaticObjectMethod(e, STATIC(c, "getInstance", sig), (*e)->NewStringUTF(e, name));
}

static jobject key(JNIEnv *e, const char *alg, jbyteArray der, jboolean private) {
    jclass c = (*e)->FindClass(e, private ? "java/security/spec/PKCS8EncodedKeySpec" : "java/security/spec/X509EncodedKeySpec");
    jobject spec = (*e)->NewObject(e, c, (*e)->GetMethodID(e, c, "<init>", "([B)V"), der);
    jobject factory = named(e, "java/security/KeyFactory", alg);
    if (private) return (*e)->CallObjectMethod(e, METHOD(factory, "generatePrivate", "(Ljava/security/spec/KeySpec;)Ljava/security/PrivateKey;"), spec);
    return (*e)->CallObjectMethod(e, METHOD(factory, "generatePublic", "(Ljava/security/spec/KeySpec;)Ljava/security/PublicKey;"), spec);
}

JNIEXPORT jbyteArray F(crypt)(JNIEnv *e, jclass self, jint mode, jbyteArray der, jboolean private, jbyteArray in) {
    jobject k = key(e, "RSA", der, private);
    jobject c = named(e, "javax/crypto/Cipher", "RSA/ECB/PKCS1Padding");
    (*e)->CallVoidMethod(e, METHOD(c, "init", "(ILjava/security/Key;)V"), mode, k);
    return (*e)->CallObjectMethod(e, METHOD(c, "doFinal", "([B)[B"), in);
}

JNIEXPORT jbyteArray F(sign)(JNIEnv *e, jclass self, jbyteArray der, jbyteArray in) {
    jobject s = named(e, "java/security/Signature", "SHA256withRSA");
    (*e)->CallVoidMethod(e, METHOD(s, "initSign", "(Ljava/security/PrivateKey;)V"), key(e, "RSA", der, 1));
    (*e)->CallVoidMethod(e, METHOD(s, "update", "([B)V"), in);
    return (*e)->CallObjectMethod(e, METHOD(s, "sign", "()[B"));
}

JNIEXPORT jboolean F(verify)(JNIEnv *e, jclass self, jbyteArray der, jbyteArray in, jbyteArray sig) {
    jobject s = named(e, "java/security/Signature", "SHA256withRSA");
    (*e)->CallVoidMethod(e, METHOD(s, "initVerify", "(Ljava/security/PublicKey;)V"), key(e, "RSA", der, 0));
    (*e)->CallVoidMethod(e, METHOD(s, "update", "([B)V"), in);
    return (*e)->CallBooleanMethod(e, METHOD(s, "verify", "([B)Z"), sig);
}

// One bit for each thing that is as it should be.
JNIEXPORT jint F(checks)(JNIEnv *e, jclass self, jbyteArray public, jbyteArray private) {
    jint r = 0;
    jobject pub = key(e, "RSA", public, 0), priv = key(e, "RSA", private, 1);
    jclass isPublic = (*e)->FindClass(e, "java/security/interfaces/RSAPublicKey"), isPrivate = (*e)->FindClass(e, "java/security/PrivateKey");
    if ((*e)->IsInstanceOf(e, pub, isPublic) && !(*e)->IsInstanceOf(e, pub, isPrivate)) r |= 1;
    if ((*e)->IsInstanceOf(e, priv, isPrivate) && !(*e)->IsInstanceOf(e, priv, isPublic)) r |= 2;
    if (!key(e, "RSA", private, 0) && (*e)->ExceptionCheck(e)) {
        jthrowable x = (*e)->ExceptionOccurred(e);
        (*e)->ExceptionClear(e);
        if ((*e)->IsInstanceOf(e, x, (*e)->FindClass(e, "java/security/spec/InvalidKeySpecException"))) r |= 4;
    }
    jobject n = (*e)->CallObjectMethod(e, METHOD(pub, "getModulus", "()Ljava/math/BigInteger;"));
    if ((*e)->CallIntMethod(e, METHOD(n, "bitLength", "()I")) == 1024) r |= 8;
    return r;
}
