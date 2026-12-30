// Biblioteca de teste para o argumento de objeto e a sequência de chamadas.
//
// Fluxo: setup(chave) guarda a chave numa global; add(n) soma num acumulador; finish(Ctx) lê campos do objeto
// (usuario, nonce), escreve de volta (assinatura, total) e devolve um resumo. Assim um trace só precisa da sequência
// setup -> add -> add -> finish, e a chamada final recebe um objeto cujos campos entram e saem.
//
// Refazer: aarch64-linux-android23-clang -shared -fPIC -O1 -o session.so session.c
// Em 32 bits, em arm32/: o mesmo com armv7a-linux-androideabi23-clang -mthumb no lugar do compilador.
#include <jni.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>

static int32_t g_key;
static int32_t g_acc;

static void setup(JNIEnv *env, jclass cls, jint key) {
    (void)env;
    (void)cls;
    g_key = key;
    g_acc = 0;
}

static void add(JNIEnv *env, jclass cls, jint n) {
    (void)env;
    (void)cls;
    g_acc += n;
}

// finish recebe um objeto Ctx: lê os campos usuario (String) e nonce (int), calcula com a chave e o acumulado,
// grava de volta os campos assinatura (String) e total (int), e devolve "ok:<total>".
static jstring finish(JNIEnv *env, jclass cls, jobject ctx) {
    jclass ctxCls = (*env)->GetObjectClass(env, ctx);
    jfieldID fUser = (*env)->GetFieldID(env, ctxCls, "usuario", "Ljava/lang/String;");
    jfieldID fNonce = (*env)->GetFieldID(env, ctxCls, "nonce", "I");
    jfieldID fSig = (*env)->GetFieldID(env, ctxCls, "assinatura", "Ljava/lang/String;");
    jfieldID fTotal = (*env)->GetFieldID(env, ctxCls, "total", "I");

    jstring user = (jstring)(*env)->GetObjectField(env, ctx, fUser);
    jint nonce = (*env)->GetIntField(env, ctx, fNonce);
    const char *u = user ? (*env)->GetStringUTFChars(env, user, 0) : "?";

    int total = g_acc + g_key + nonce;
    char sig[128];
    snprintf(sig, sizeof sig, "%s:%d:%d", u, g_key, total);
    if (user) (*env)->ReleaseStringUTFChars(env, user, u);

    (*env)->SetObjectField(env, ctx, fSig, (*env)->NewStringUTF(env, sig));
    (*env)->SetIntField(env, ctx, fTotal, total);

    char out[32];
    snprintf(out, sizeof out, "ok:%d", total);
    return (*env)->NewStringUTF(env, out);
}

// bump é um método de INSTÂNCIA: grava um contador crescente no campo "passos" do próprio objeto (this) e devolve o
// valor novo. Se a instância persistir entre as chamadas do script, os valores saem 1, 2, 3; se for recriada, saem 1, 1, 1.
static jint bump(JNIEnv *env, jobject thiz) {
    jclass cls = (*env)->GetObjectClass(env, thiz);
    jfieldID f = (*env)->GetFieldID(env, cls, "passos", "I");
    jint v = (*env)->GetIntField(env, thiz, f) + 1;
    (*env)->SetIntField(env, thiz, f, v);
    return v;
}

// peek lê o campo "dados" (byte[]) do objeto e devolve só o tamanho: o conteúdo tem de aparecer na leitura do campo.
static jint peek(JNIEnv *env, jclass cls, jobject ctx) {
    (void)cls;
    jfieldID f = (*env)->GetFieldID(env, (*env)->GetObjectClass(env, ctx), "dados", "[B");
    return (*env)->GetArrayLength(env, (jbyteArray)(*env)->GetObjectField(env, ctx, f));
}

JNIEXPORT jint JNI_OnLoad(JavaVM *vm, void *reserved) {
    (void)reserved;
    JNIEnv *env;
    if ((*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6) != JNI_OK) return -1;
    static const JNINativeMethod m[] = {
        {"setup", "(I)V", (void *)setup},
        {"add", "(I)V", (void *)add},
        {"finish", "(Lcom/example/Ctx;)Ljava/lang/String;", (void *)finish},
        {"bump", "()I", (void *)bump},
        {"peek", "(Lcom/example/Ctx;)I", (void *)peek},
    };
    (*env)->RegisterNatives(env, (*env)->FindClass(env, "com/example/Session"), m, 5);
    return JNI_VERSION_1_6;
}
