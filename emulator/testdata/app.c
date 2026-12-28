// The native library of the test APKs (see build-apk.sh): it asks the Java side
// for what signature libraries usually want.
#include <android/asset_manager_jni.h>
#include <android/bitmap.h>
#include <dlfcn.h>
#include <jni.h>
#include <stdio.h>
#include <string.h>

extern "C" int dep_value();  // of libdep.so, also in the APK
#define J(r, n) extern "C" JNIEXPORT r JNICALL Java_t_App_##n
static jclass cls(JNIEnv* e, const char* n) { return e->FindClass(n); }
static jmethodID m(JNIEnv* e, jobject o, const char* c, const char* n, const char* s) { return e->GetMethodID(cls(e, c), n, s); }

J(jstring, describe)(JNIEnv* e, jclass, jobject ctx) {  // package|version|code|md5 of the signature
    auto name = (jstring)e->CallObjectMethod(ctx, m(e, ctx, "android/content/Context", "getPackageName", "()Ljava/lang/String;"));
    jobject pm = e->CallObjectMethod(ctx, m(e, ctx, "android/content/Context", "getPackageManager", "()Landroid/content/pm/PackageManager;"));
    jobject info = e->CallObjectMethod(pm, m(e, pm, "android/content/pm/PackageManager", "getPackageInfo", "(Ljava/lang/String;I)Landroid/content/pm/PackageInfo;"), name, 64);
    jclass pi = e->GetObjectClass(info);
    auto version = (jstring)e->GetObjectField(info, e->GetFieldID(pi, "versionName", "Ljava/lang/String;"));
    jint code = e->GetIntField(info, e->GetFieldID(pi, "versionCode", "I"));
    auto sigs = (jobjectArray)e->GetObjectField(info, e->GetFieldID(pi, "signatures", "[Landroid/content/pm/Signature;"));
    jobject sig = e->GetObjectArrayElement(sigs, 0);
    jobject der = e->CallObjectMethod(sig, m(e, sig, "android/content/pm/Signature", "toByteArray", "()[B"));
    jclass md = cls(e, "java/security/MessageDigest");
    jobject d = e->CallStaticObjectMethod(md, e->GetStaticMethodID(md, "getInstance", "(Ljava/lang/String;)Ljava/security/MessageDigest;"), e->NewStringUTF("SHA-256"));
    auto sum = (jbyteArray)e->CallObjectMethod(d, m(e, d, "java/security/MessageDigest", "digest", "([B)[B"), der);
    char out[256];
    int n = snprintf(out, sizeof out, "%s|%s|%d|%d|", e->GetStringUTFChars(name, 0), e->GetStringUTFChars(version, 0), code, dep_value());
    jbyte* b = e->GetByteArrayElements(sum, 0);
    for (int i = 0; i < e->GetArrayLength(sum); i++) n += snprintf(out + n, sizeof out - n, "%02x", (unsigned char)b[i]);
    return e->NewStringUTF(out);
}
J(jstring, sign)(JNIEnv* e, jclass, jobject map, jlong when) {  // the usual shape: sorted parameters joined, then a digest
    jclass treemap = cls(e, "java/util/TreeMap");
    jobject sorted = e->NewObject(treemap, e->GetMethodID(treemap, "<init>", "(Ljava/util/Map;)V"), map);
    jclass sbc = cls(e, "java/lang/StringBuilder");
    jobject sb = e->AllocObject(sbc);
    e->CallNonvirtualVoidMethod(sb, sbc, e->GetMethodID(sbc, "<init>", "()V"));
    jmethodID add = e->GetMethodID(sbc, "append", "(Ljava/lang/String;)Ljava/lang/StringBuilder;");
    jobject set = e->CallObjectMethod(sorted, m(e, 0, "java/util/Map", "entrySet", "()Ljava/util/Set;"));
    jobject it = e->CallObjectMethod(set, m(e, 0, "java/util/Set", "iterator", "()Ljava/util/Iterator;"));
    while (e->CallBooleanMethod(it, m(e, 0, "java/util/Iterator", "hasNext", "()Z"))) {
        jobject x = e->CallObjectMethod(it, m(e, 0, "java/util/Iterator", "next", "()Ljava/lang/Object;"));
        e->CallObjectMethod(sb, add, e->CallObjectMethod(x, m(e, 0, "java/util/Map$Entry", "getKey", "()Ljava/lang/Object;")));
        e->CallObjectMethod(sb, add, e->NewStringUTF("="));
        e->CallObjectMethod(sb, add, e->CallObjectMethod(x, m(e, 0, "java/util/Map$Entry", "getValue", "()Ljava/lang/Object;")));
        e->CallObjectMethod(sb, add, e->NewStringUTF("&"));
    }
    e->CallObjectMethod(sb, e->GetMethodID(sbc, "append", "(J)Ljava/lang/StringBuilder;"), when);
    return (jstring)e->CallObjectMethod(sb, e->GetMethodID(sbc, "toString", "()Ljava/lang/String;"));
}
J(jstring, asset)(JNIEnv* e, jclass, jobject mgr, jstring name) {
    AAssetManager* am = AAssetManager_fromJava(e, mgr);
    AAsset* a = AAssetManager_open(am, e->GetStringUTFChars(name, 0), AASSET_MODE_BUFFER);
    if (!a) return 0;
    char out[128], part[4] = "";
    AAsset_read(a, part, 3), AAsset_seek(a, 0, SEEK_SET);
    int n = snprintf(out, sizeof out, "%d:%s:%s:", (int)AAsset_getLength(a), part, (const char*)AAsset_getBuffer(a));
    AAsset_close(a);
    AAssetDir* d = AAssetManager_openDir(am, "sub");
    while (const char* f = AAssetDir_getNextFileName(d)) n += snprintf(out + n, sizeof out - n, "%s,", f);
    AAssetDir_close(d);
    return e->NewStringUTF(out);
}
J(jint, invert)(JNIEnv* e, jclass, jobject bmp) {
    AndroidBitmapInfo i;
    unsigned char* p;
    if (AndroidBitmap_getInfo(e, bmp, &i) || i.format != ANDROID_BITMAP_FORMAT_RGBA_8888 || AndroidBitmap_lockPixels(e, bmp, (void**)&p)) return -1;
    for (unsigned y = 0; y < i.height; y++) for (unsigned x = 0; x < i.width; x++) for (int c = 0; c < 3; c++) p[y * i.stride + x * 4 + c] ^= 255;
    AndroidBitmap_unlockPixels(e, bmp);
    return i.width * 100 + i.height;
}
J(jint, unknown)(JNIEnv* e, jclass, jobject ctx) {  // something nobody answers
    jclass s = cls(e, "android/provider/Settings$Secure");
    jobject cr = e->CallObjectMethod(ctx, m(e, ctx, "android/content/Context", "getContentResolver", "()Landroid/content/ContentResolver;"));
    return e->CallStaticObjectMethod(s, e->GetStaticMethodID(s, "getString", "(Landroid/content/ContentResolver;Ljava/lang/String;)Ljava/lang/String;"), cr, e->NewStringUTF("android_id")) ? 1 : 2;
}
J(jint, build)(JNIEnv* e, jclass) {
    jclass v = cls(e, "android/os/Build$VERSION");
    return e->GetStaticIntField(v, e->GetStaticFieldID(v, "SDK_INT", "I"));
}
J(jint, opens)(JNIEnv* e, jclass) {
    void* h = dlopen("libandroid.so", RTLD_NOW);
    return h && dlsym(h, "AAssetManager_open") && !dlopen("libnothing.so", RTLD_NOW);
}
extern "C" JNIEXPORT jint JNI_OnLoad(JavaVM*, void*) { return JNI_VERSION_1_6; }
