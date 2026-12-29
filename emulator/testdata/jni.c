// Test library for the calls between Java and native code: every type, in every
// position and way of passing it. The Java side, in jni_types_test.go, writes down
// what it is given.
//
// Build (the prebuilts are jni.so and jni-arm32.so), with the NDK's compiler:
//   aarch64-linux-android24-clang++ -x c++ -shared -fPIC -O1 -fno-builtin -static-libstdc++ -s -o jni.so jni.c -landroid
//   armv7a-linux-androideabi24-clang++ -mthumb with the same options and -o jni-arm32.so
#include <android/asset_manager_jni.h>
#include <jni.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>

#define J(r, n) extern "C" JNIEXPORT r JNICALL Java_t_Types_##n
#define CHECK(n, x) do { if (!(x)) return -(n); } while (0)
static JavaVM* vm;

// Arguments of every type, with the wide ones in even and in odd places.
#define SIG "(ZBCSIJFDLjava/lang/String;JIDFJ)"
#define ARGS JNI_TRUE, (jbyte)-5, (jchar)0xfffe, (jshort)-300, (jint)-70000, (jlong)-0x123456789abLL, 1.5f, -2.25, str, (jlong)1 << 62, 7, 1e300, -0.5f, (jlong)-1
static void values(jvalue* v, jstring str) {
    memset(v, 0xAA, 14 * sizeof *v);  // what a small type does not fill can be anything
    v[0].z = JNI_TRUE, v[1].b = -5, v[2].c = 0xfffe, v[3].s = -300, v[4].i = -70000, v[5].j = -0x123456789abLL, v[6].f = 1.5f, v[7].d = -2.25;
    v[8].l = str, v[9].j = (jlong)1 << 62, v[10].i = 7, v[11].d = 1e300, v[12].f = -0.5f, v[13].j = -1;
}
// Each type is asked for in the three forms: "...", a va_list and an array.
#define TYPES(X) X(jboolean, Boolean, "Z") X(jbyte, Byte, "B") X(jchar, Char, "C") X(jshort, Short, "S") X(jint, Int, "I") X(jlong, Long, "J") X(jfloat, Float, "F") X(jdouble, Double, "D")
struct End { va_list& a; ~End() { va_end(a); } };
template <class R> static R listed(R (JNIEnv::*f)(jobject, jmethodID, va_list), JNIEnv* e, jobject o, jmethodID m, ...) {
    va_list a;
    va_start(a, m);
    End end = {a};
    return (e->*f)(o, m, a);
}
template <class R> static R listed(R (JNIEnv::*f)(jclass, jmethodID, va_list), JNIEnv* e, jclass o, jmethodID m, ...) {
    va_list a;
    va_start(a, m);
    End end = {a};
    return (e->*f)(o, m, a);
}
template <class R> static R listed(R (JNIEnv::*f)(jobject, jclass, jmethodID, va_list), JNIEnv* e, jobject o, jclass c, jmethodID m, ...) {
    va_list a;
    va_start(a, m);
    End end = {a};
    return (e->*f)(o, c, m, a);
}
static bool same(jobject a, jobject b, JNIEnv* e) { return e->IsSameObject(a, b); }
template <class T> static bool same(T a, T b, JNIEnv*) { return a == b; }

// The Java side returns the same for the nine calls of a type; which it is, the test says.
J(jint, calls)(JNIEnv* e, jclass c, jobject o, jstring str) {
    jvalue v[14];
    values(v, str);
#define ONE(T, N, S) { \
        jmethodID i = e->GetMethodID(c, "i" #N, SIG S), s = e->GetStaticMethodID(c, "s" #N, SIG S); \
        T r = e->Call##N##Method(o, i, ARGS); \
        CHECK(__COUNTER__ + 1, r != 0 && same(r, e->Call##N##MethodA(o, i, v), e)); \
        CHECK(__COUNTER__ + 1, same(r, listed<T>(&JNIEnv::Call##N##MethodV, e, o, i, ARGS), e)); \
        CHECK(__COUNTER__ + 1, same(r, e->CallNonvirtual##N##Method(o, c, i, ARGS), e)); \
        CHECK(__COUNTER__ + 1, same(r, e->CallNonvirtual##N##MethodA(o, c, i, v), e)); \
        CHECK(__COUNTER__ + 1, same(r, listed<T>(&JNIEnv::CallNonvirtual##N##MethodV, e, o, c, i, ARGS), e)); \
        CHECK(__COUNTER__ + 1, same(r, e->CallStatic##N##Method(c, s, ARGS), e)); \
        CHECK(__COUNTER__ + 1, same(r, e->CallStatic##N##MethodA(c, s, v), e)); \
        CHECK(__COUNTER__ + 1, same(r, listed<T>(&JNIEnv::CallStatic##N##MethodV, e, c, s, ARGS), e)); }
    TYPES(ONE)
    typedef jobject L;
    ONE(L, Object, "Ljava/lang/String;")
    jmethodID i = e->GetMethodID(c, "iVoid", SIG "V"), s = e->GetStaticMethodID(c, "sVoid", SIG "V");
    e->CallVoidMethod(o, i, ARGS), e->CallVoidMethodA(o, i, v), listed<void>(&JNIEnv::CallVoidMethodV, e, o, i, ARGS);
    e->CallNonvirtualVoidMethod(o, c, i, ARGS), e->CallNonvirtualVoidMethodA(o, c, i, v);
    listed<void>(&JNIEnv::CallNonvirtualVoidMethodV, e, o, c, i, ARGS);
    e->CallStaticVoidMethod(c, s, ARGS), e->CallStaticVoidMethodA(c, s, v), listed<void>(&JNIEnv::CallStaticVoidMethodV, e, c, s, ARGS);
    jmethodID init = e->GetMethodID(c, "<init>", SIG "V");
    CHECK(900, e->NewObject(c, init, ARGS) && e->NewObjectA(c, init, v) && listed<jobject>(&JNIEnv::NewObjectV, e, c, init, ARGS));
    return 1;
}
// Lists that start in other places of memory.
J(jint, first)(JNIEnv* e, jclass c) {
    jmethodID j = e->GetStaticMethodID(c, "wide", "(J)I"), ij = e->GetStaticMethodID(c, "after", "(IJ)I"), n = e->GetStaticMethodID(c, "none", "()I");
    return e->CallStaticIntMethod(c, j, (jlong)1 << 33) + e->CallStaticIntMethod(c, ij, 1, (jlong)2 << 33) + e->CallStaticIntMethod(c, n) +
           listed<jint>(&JNIEnv::CallStaticIntMethodV, e, c, j, (jlong)3 << 33) + listed<jint>(&JNIEnv::CallStaticIntMethodV, e, c, ij, 4, (jlong)5 << 33);
}
J(jint, odd)(JNIEnv* e, jclass c) {  // a descriptor that cannot be read: ints are assumed
    jmethodID m = e->GetStaticMethodID(c, "odd", "?");
    return e->CallStaticIntMethod(c, m, 1, 2, 3, 4, 5, 6, 7) + 10 * listed<jint>(&JNIEnv::CallStaticIntMethodV, e, c, m, 1, 2, 3, 4, 5, 6, 8);
}
J(jint, fields)(JNIEnv* e, jclass c, jobject o, jstring str) {
#define FIELD(T, N, S, V) { \
        jfieldID i = e->GetFieldID(c, "i" #N, S), s = e->GetStaticFieldID(c, "s" #N, S); \
        CHECK(__COUNTER__ + 1, e->Get##N##Field(o, i) != 0 && e->GetStatic##N##Field(c, s) != 0); /* what Java has */ \
        T v = V; \
        e->Set##N##Field(o, i, v), e->SetStatic##N##Field(c, s, v); \
        CHECK(__COUNTER__ + 1, same(e->Get##N##Field(o, i), v, e) && same(e->GetStatic##N##Field(c, s), v, e)); }
    FIELD(jboolean, Boolean, "Z", JNI_TRUE) FIELD(jbyte, Byte, "B", -7) FIELD(jchar, Char, "C", 0xabcd) FIELD(jshort, Short, "S", -3000)
    FIELD(jint, Int, "I", -5) FIELD(jlong, Long, "J", -0x1122334455667788LL) FIELD(jfloat, Float, "F", 0.25f) FIELD(jdouble, Double, "D", -1e200)
    FIELD(jobject, Object, "Ljava/lang/String;", str)
    return 1;
}
J(jint, arrays)(JNIEnv* e, jclass) {
#define ARRAY(T, N, S, A, B) { \
        T##Array a = e->New##N##Array(5); \
        T in[3] = {(T)A, (T)B, (T)A}, out[4]; \
        memset(out, 0x55, sizeof out); \
        T guard = out[3]; \
        e->Set##N##ArrayRegion(a, 1, 3, in), e->Get##N##ArrayRegion(a, 1, 3, out); \
        CHECK(__COUNTER__ + 1, !memcmp(in, out, sizeof in) && !memcmp(&out[3], &guard, sizeof guard)); \
        jboolean copy = 9; \
        T* p = e->Get##N##ArrayElements(a, &copy); \
        CHECK(__COUNTER__ + 1, copy <= 1 && p[0] == 0 && p[1] == (T)A && p[2] == (T)B && p[4] == 0); \
        p[4] = (T)B; \
        e->Release##N##ArrayElements(a, p, JNI_COMMIT), e->Get##N##ArrayRegion(a, 4, 1, out); \
        CHECK(__COUNTER__ + 1, out[0] == (T)B); \
        p[4] = (T)A; \
        e->Release##N##ArrayElements(a, p, JNI_ABORT), e->Get##N##ArrayRegion(a, 4, 1, out); \
        CHECK(__COUNTER__ + 1, out[0] == (T)B && e->GetArrayLength(a) == 5); \
        p = (T*)e->GetPrimitiveArrayCritical(a, 0); \
        p[0] = (T)A; \
        e->ReleasePrimitiveArrayCritical(a, p, 0), e->Get##N##ArrayRegion(a, 0, 1, out); \
        CHECK(__COUNTER__ + 1, out[0] == (T)A); }
    ARRAY(jboolean, Boolean, "Z", 1, 1) ARRAY(jbyte, Byte, "B", -1, 100) ARRAY(jchar, Char, "C", 0xffff, 1) ARRAY(jshort, Short, "S", -2, 3)
    ARRAY(jint, Int, "I", -70000, 1) ARRAY(jlong, Long, "J", -0x123456789abLL, 1) ARRAY(jfloat, Float, "F", 1.5, -2) ARRAY(jdouble, Double, "D", 1e300, -1)
    return 1;
}
J(jint, strings)(JNIEnv* e, jclass, jstring s) {  // "h\u00e9llo"
    jchar u[8] = {};
    char c[16] = {};
    e->GetStringRegion(s, 1, 3, u), e->GetStringUTFRegion(s, 1, 3, c);
    CHECK(1, u[0] == 0xe9 && u[2] == 'l' && !u[3] && !strcmp(c, "\xc3\xa9ll"));
    jboolean copy = 9;
    const jchar* p = e->GetStringChars(s, &copy);
    CHECK(2, copy <= 1 && p[0] == 'h' && p[4] == 'o');
    e->ReleaseStringChars(s, p);
    p = e->GetStringCritical(s, 0);
    CHECK(3, p[1] == 0xe9);
    e->ReleaseStringCritical(s, p);
    jstring n = e->NewString(u, 3);
    const char* t = e->GetStringUTFChars(n, 0);
    CHECK(4, !strcmp(t, c) && e->GetStringLength(n) == 3 && e->GetStringUTFLength(n) == 4);
    e->ReleaseStringUTFChars(n, t);
    return 1;
}
J(jint, references)(JNIEnv* e, jclass c, jobject o) {
    jobject g = e->NewGlobalRef(o), l = e->NewLocalRef(o), w = e->NewWeakGlobalRef(o);
    CHECK(1, e->IsSameObject(g, o) && e->IsSameObject(l, w) && !e->IsSameObject(g, 0));
    CHECK(2, e->GetObjectRefType(g) == JNIGlobalRefType && e->GetObjectRefType(l) == JNILocalRefType && e->GetObjectRefType(w) == JNIWeakGlobalRefType);
    e->DeleteGlobalRef(g), e->DeleteLocalRef(l), e->DeleteWeakGlobalRef(w);
    CHECK(3, e->PushLocalFrame(8) == 0);
    jobject r = e->PopLocalFrame(e->NewStringUTF("kept"));
    CHECK(4, e->GetStringLength((jstring)r) == 4 && e->EnsureLocalCapacity(4) == 0);
    jclass t = e->GetObjectClass(o);
    CHECK(5, e->IsSameObject(t, c) && e->IsInstanceOf(o, c) && e->GetVersion() == JNI_VERSION_1_6);
    jobjectArray a = e->NewObjectArray(2, c, o);
    e->SetObjectArrayElement(a, 1, r);
    CHECK(6, e->GetArrayLength(a) == 2 && e->IsSameObject(e->GetObjectArrayElement(a, 0), o) && e->IsSameObject(e->GetObjectArrayElement(a, 1), r));
    jmethodID m = e->GetMethodID(c, "iInt", SIG "I");
    jobject rm = e->ToReflectedMethod(c, m, JNI_FALSE);
    CHECK(7, rm && e->FromReflectedMethod(rm) == m);
    static char buf[32];
    jobject b = e->NewDirectByteBuffer(buf, sizeof buf);
    CHECK(8, e->GetDirectBufferAddress(b) == buf && e->GetDirectBufferCapacity(b) == 32 && e->GetDirectBufferCapacity(o) == -1);
    b = e->NewDirectByteBuffer(buf, (jlong)5 << 32);
    CHECK(9, e->GetDirectBufferCapacity(b) == (jlong)5 << 32);
    JavaVM* v = 0;
    CHECK(10, e->GetJavaVM(&v) == 0 && v == vm);
    CHECK(11, e->MonitorEnter(o) == 0 && e->MonitorExit(o) == 0);
    CHECK(12, e->ThrowNew(e->FindClass("java/lang/Error"), "x") == 0 && e->ExceptionCheck());
    jthrowable x = e->ExceptionOccurred();
    e->ExceptionClear();
    CHECK(13, x && !e->ExceptionCheck() && e->Throw(x) == 0 && e->ExceptionCheck());
    e->ExceptionClear();
    return 1;
}
J(jint, assets)(JNIEnv* e, jclass, jobject mgr) {  // "hello asset"
    AAsset* a = AAssetManager_open(AAssetManager_fromJava(e, mgr), "hello.txt", AASSET_MODE_BUFFER);
    CHECK(1, a && AAsset_getLength(a) == 11 && AAsset_getLength64(a) == 11);
    char c = 0;
    CHECK(2, AAsset_seek(a, -5, SEEK_END) == 6 && AAsset_read(a, &c, 1) == 1 && c == 'a');
    CHECK(3, AAsset_seek64(a, -2, SEEK_CUR) == 5 && AAsset_getRemainingLength64(a) == 6);
    CHECK(4, AAsset_seek64(a, (off64_t)1 << 32, SEEK_SET) == -1 && AAsset_seek(a, -1, SEEK_SET) == -1);
    CHECK(5, AAsset_seek64(a, 4, SEEK_SET) == 4 && AAsset_getRemainingLength(a) == 7);
    AAsset_close(a);
    return 1;
}
static jobject kept;
J(jint, thread)(JNIEnv* e, jclass c) {  // from a thread of its own, with an environment it asks for
    kept = e->NewGlobalRef(c);
    pthread_t t;
    void* r;
    pthread_create(&t, 0, [](void*) -> void* {
        JNIEnv* e = 0;
        if (vm->GetEnv((void**)&e, JNI_VERSION_1_6) == JNI_EDETACHED || !e) vm->AttachCurrentThread(&e, 0);
        jmethodID m = e->GetStaticMethodID((jclass)kept, "wide", "(J)I");
        long v = e->CallStaticIntMethod((jclass)kept, m, (jlong)6 << 33);
        vm->DetachCurrentThread();
        return (void*)v;
    }, 0);
    pthread_join(t, &r);
    e->DeleteGlobalRef(kept);
    return (long)r;
}

// What Java passes to native code, the wide ones in even and in odd places.
J(jlong, all)(JNIEnv* e, jclass, jboolean z, jbyte b, jchar c, jshort s, jint i, jlong j, jfloat f, jdouble d, jstring l, jlong k, jint n, jdouble g, jfloat h, jlong m) {
    CHECK(1, z == JNI_TRUE && b == -5 && c == 0xfffe && s == -300 && i == -70000);
    CHECK(2, j == -0x123456789abLL && f == 1.5f && d == -2.25 && e->GetStringLength(l) == 5);
    CHECK(3, k == (jlong)1 << 62 && n == 7 && g == 1e300 && h == -0.5f && m == -1);
    return 0x1122334455667788;
}
J(jlong, wideFirst)(JNIEnv*, jclass, jlong a, jint b, jlong c) { return a == (jlong)1 << 40 && b == 3 ? -c : 0; }
J(jlong, wideSecond)(JNIEnv*, jclass, jint a, jlong b) { return a == 3 ? -b : 0; }
J(jfloat, retFloat)(JNIEnv*, jclass, jfloat f) { return f * 2; }
J(jdouble, retDouble)(JNIEnv*, jclass, jint, jdouble d) { return d * 2; }
J(jboolean, retBoolean)(JNIEnv*, jclass) { return JNI_TRUE; }
J(jbyte, retByte)(JNIEnv*, jclass) { return -3; }
J(jchar, retChar)(JNIEnv*, jclass) { return 0xfff0; }
J(jshort, retShort)(JNIEnv*, jclass) { return -4; }
J(jobject, retThis)(JNIEnv*, jobject o) { return o; }
J(jint, nested)(JNIEnv* e, jclass c, jlong a) {  // Java calls back into native code: the registers survive
    jmethodID m = e->GetStaticMethodID(c, "again", "(J)J");
    return e->CallStaticLongMethod(c, m, a) == a + 1 ? 1 : -1;
}
J(jlong, inner)(JNIEnv*, jclass, jlong a) { return a + 1; }

static jlong registered(JNIEnv*, jclass, jint a, jlong b) { return b - a; }
static jint other(JNIEnv*, jclass) { return 77; }
extern "C" JNIEXPORT jint JNI_OnLoad(JavaVM* v, void*) {
    vm = v;
    JNIEnv* e;
    if (v->GetEnv((void**)&e, JNI_VERSION_1_6)) return -1;
    JNINativeMethod m[] = {{(char*)"registered", (char*)"(IJ)J", (void*)registered}, {(char*)"other", (char*)"()I", (void*)other}};
    return e->RegisterNatives(e->FindClass("t/Types"), m, 2) ? -1 : JNI_VERSION_1_6;
}
