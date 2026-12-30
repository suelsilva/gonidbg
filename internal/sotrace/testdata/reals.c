// Biblioteca de teste para float e double, e para o que a biblioteca Java do gonidbg responde.
//
// Refazer, depois de libcompanion.so:
//   aarch64-linux-android23-clang -shared -fPIC -O1 -fno-builtin -o reals.so reals.c libcompanion.so -lm
// Em 32 bits, em arm32/: o mesmo com armv7a-linux-androideabi23-clang -mthumb no lugar do compilador.
#include <jni.h>
#include <math.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

double companion_scale(double a, int b, float c);
int companion_plain(int a);
float half(float v) { return v / 2; }
double mixed(int a, double b, const char *s, float c) { return a * b + strlen(s) + c; }

#define J(type, name) JNIEXPORT type JNICALL Java_com_example_Reals_##name
#define S "Ljava/lang/String;"

J(jdouble, math)(JNIEnv *e, jclass c, jdouble x) {
    int exp;
    double r = sin(x) + pow(x, 3) + ldexp(x, 4) + frexp(x, &exp) + atof("2.75") + fma(x, 2, 1);
    float f = sqrtf(2.25f) + atan2f(1, 0) + strtof("-0.5", 0);
    return r + f + exp + lround(x);
}
J(jdouble, unknown)(JNIEnv *e, jclass c) {
    double r = companion_scale(1.5, 3, 0.25f);
    return r + companion_plain(41);
}
// Funções de números de 64 bits, que em 32 vão e voltam em dois registradores.
J(jlong, wide)(JNIEnv *e, jclass c) {
    long long r = atoll("-5000000000");
    r = llabs(r) + strtoll("7000000000", 0, 10) + llround(3e9) + lseek64(-1, 5000000000, SEEK_SET);
    return r;
}
J(void, fields)(JNIEnv *e, jclass c) {
    (*e)->SetStaticFloatField(e, c, (*e)->GetStaticFieldID(e, c, "f", "F"), 1.25f);
    (*e)->SetStaticDoubleField(e, c, (*e)->GetStaticFieldID(e, c, "d", "D"), -2.5);
    (*e)->SetStaticByteField(e, c, (*e)->GetStaticFieldID(e, c, "b", "B"), -7);
}

static jobject call(JNIEnv *e, jobject o, const char *cls, const char *name, const char *sig, jobject a, jobject b) {
    return (*e)->CallObjectMethod(e, o, (*e)->GetMethodID(e, (*e)->FindClass(e, cls), name, sig), a, b);
}
J(jobject, library)(JNIEnv *e, jclass c, jobject ctx) {
    jclass hm = (*e)->FindClass(e, "java/util/HashMap");
    jobject map = (*e)->NewObject(e, hm, (*e)->GetMethodID(e, hm, "<init>", "()V"));
    const char *put = "(Ljava/lang/Object;Ljava/lang/Object;)Ljava/lang/Object;";
    call(e, map, "java/util/Map", "put", put, (*e)->NewStringUTF(e, "k"), (*e)->NewStringUTF(e, "v1"));
    call(e, map, "java/util/Map", "put", put, (*e)->NewStringUTF(e, "k"), (*e)->NewStringUTF(e, "v2"));
    (*e)->CallBooleanMethod(e, map, (*e)->GetMethodID(e, hm, "isEmpty", "()Z"));
    jclass build = (*e)->FindClass(e, "android/os/Build$VERSION");
    (*e)->GetStaticIntField(e, build, (*e)->GetStaticFieldID(e, build, "SDK_INT", "I"));
    call(e, ctx, "android/content/Context", "getPackageName", "()" S, 0, 0);
    jclass i = (*e)->FindClass(e, "java/lang/Integer");
    (*e)->CallStaticIntMethod(e, i, (*e)->GetStaticMethodID(e, i, "parseInt", "(" S ")I"), (*e)->NewStringUTF(e, "x"));
    (*e)->ExceptionClear(e);
    jclass app = (*e)->FindClass(e, "com/example/App");
    (*e)->CallStaticObjectMethod(e, app, (*e)->GetStaticMethodID(e, app, "nobody", "()" S));
    return map;
}
