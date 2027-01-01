// Biblioteca de teste: o que uma .so pergunta sobre o próprio app, quem o instalou e onde ela foi chamada.
//
// Refazer: aarch64-linux-android23-clang -shared -fPIC -O2 -s -o asks.so asks.c
// Em 32 bits, em arm32/: o mesmo com armv7a-linux-androideabi23-clang -mthumb no lugar do compilador.
#include <jni.h>
#include <stdio.h>
#include <string.h>

#define S "Ljava/lang/String;"
#define PM "android/content/pm/"

static JNIEnv* env;

static jobject get(jobject o, const char* class, const char* name, const char* sig, jvalue* args) {
    jmethodID m = (*env)->GetMethodID(env, (*env)->FindClass(env, class), name, sig);
    jobject r = m && o ? (*env)->CallObjectMethodA(env, o, m, args) : NULL;
    if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
    return r;
}

static void put(char* out, const char* what, jobject text) {
    const char* s = text ? (*env)->GetStringUTFChars(env, text, NULL) : "nulo";
    sprintf(out + strlen(out), "%s=%s;", what, s);
}

JNIEXPORT jstring JNICALL Java_com_example_Asks_app(JNIEnv* e, jclass self, jobject ctx) {
    static char out[1024];
    env = e, out[0] = 0;
    jobject pm = get(ctx, "android/content/Context", "getPackageManager", "()L" PM "PackageManager;", NULL);
    jobject name = get(ctx, "android/content/Context", "getPackageName", "()" S, NULL);
    jvalue args[2] = {{.l = name}, {.i = 0}};
    jobject info = get(pm, PM "PackageManager", "getPackageInfo", "(" S "I)L" PM "PackageInfo;", args);
    jclass c = (*env)->FindClass(env, PM "PackageInfo");
    jlong first = info ? (*env)->GetLongField(env, info, (*env)->GetFieldID(env, c, "firstInstallTime", "J")) : 0;
    jlong last = info ? (*env)->GetLongField(env, info, (*env)->GetFieldID(env, c, "lastUpdateTime", "J")) : 0;
    sprintf(out, "%lld;%lld;", (long long)first, (long long)last);

    jobject source = get(pm, PM "PackageManager", "getInstallSourceInfo", "(" S ")L" PM "InstallSourceInfo;", args);
    put(out, "por", get(source, PM "InstallSourceInfo", "getInstallingPackageName", "()" S, NULL));
    put(out, "origem", get(source, PM "InstallSourceInfo", "getOriginatingPackageName", "()" S, NULL));

    jobject app = get(pm, PM "PackageManager", "getApplicationInfo", "(" S "I)L" PM "ApplicationInfo;", args);
    jvalue with[1] = {{.l = pm}};
    put(out, "nome", get(app, PM "ApplicationInfo", "loadLabel", "(L" PM "PackageManager;)Ljava/lang/CharSequence;", with));

    c = (*env)->FindClass(env, "java/lang/Throwable");
    jobject t = (*env)->NewObject(env, c, (*env)->GetMethodID(env, c, "<init>", "()V"));
    jobjectArray trace = get(t, "java/lang/Throwable", "getStackTrace", "()[Ljava/lang/StackTraceElement;", NULL);
    for (int i = 0; trace && i < (*env)->GetArrayLength(env, trace); i++)
        put(out, "pilha", get((*env)->GetObjectArrayElement(env, trace, i), "java/lang/StackTraceElement", "toString", "()" S, NULL));
    return (*env)->NewStringUTF(env, out);
}
