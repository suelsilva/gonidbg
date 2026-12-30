// Biblioteca de teste para os tipos de parâmetro e de retorno, o this, os campos herdados e as sobras de registrador.
//
// Refazer: aarch64-linux-android23-clang -shared -fPIC -O1 -fno-builtin -Wl,-z,undefs -o types.so types.c
// Em 32 bits, em arm32/: o mesmo com armv7a-linux-androideabi23-clang -mthumb no lugar do compilador.
#include <jni.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#define J(ret, name) JNIEXPORT ret JNICALL Java_com_example_Types_##name
extern int desconhecida(int a); // o gonidbg não a tem
static volatile uint64_t sink;

// Um retorno de cada tipo
J(jint, retInt)(JNIEnv *e, jclass c) { return -5; }
J(jlong, retLong)(JNIEnv *e, jclass c) { return -5000000000; }
J(jshort, retShort)(JNIEnv *e, jclass c) { return -300; }
J(jbyte, retByte)(JNIEnv *e, jclass c) { return -2; }
J(jchar, retChar)(JNIEnv *e, jclass c) { return 'A'; }
J(jboolean, retBool)(JNIEnv *e, jclass c) { return JNI_TRUE; }
J(jfloat, retFloat)(JNIEnv *e, jclass c) { return 1.5f; }
J(jdouble, retDouble)(JNIEnv *e, jclass c) { return -2.25; }

// Todos os tipos simples numa chamada, misturados: cada um pesa numa casa, para uma troca de ordem mudar o total.
J(jdouble, mix)(JNIEnv *e, jclass c, jbyte b, jfloat f, jshort s, jdouble d, jchar ch, jboolean z, jlong l, jint i, jint pilha) {
    return b * 1.0 + f * 10 + s * 100 + d * 1000 + ch * 1e4 + z * 1e7 + (double)l * 1e8 + i * 1e10 + pilha * 1e12;
}

// Lê a lista, soma e escreve o total no primeiro item.
J(jint, sum)(JNIEnv *e, jclass c, jintArray a) {
    jint n = (*e)->GetArrayLength(e, a), total = 0, *v = (*e)->GetIntArrayElements(e, a, 0);
    for (int i = 0; i < n; i++) total += v[i];
    v[0] = total;
    (*e)->ReleaseIntArrayElements(e, a, v, 0);
    return total;
}

J(jstring, second)(JNIEnv *e, jclass c, jobjectArray a) { return (*e)->GetObjectArrayElement(e, a, 1); }

// Método de instância: soma n ao campo total do próprio objeto e à lista dele.
J(jint, accumulate)(JNIEnv *e, jobject self, jint n) {
    jclass c = (*e)->GetObjectClass(e, self);
    jfieldID f = (*e)->GetFieldID(e, c, "total", "I");
    jint v = (*e)->GetIntField(e, self, f) + n;
    (*e)->SetIntField(e, self, f, v);
    jintArray list = (*e)->GetObjectField(e, self, (*e)->GetFieldID(e, c, "lista", "[I"));
    if (list) (*e)->SetIntArrayRegion(e, list, 0, 1, &v);
    return v;
}

// Procura o campo pela classe mãe, soma 1 e o lê de novo pela classe do objeto.
J(jint, inherited)(JNIEnv *e, jclass c, jobject o) {
    jfieldID base = (*e)->GetFieldID(e, (*e)->FindClass(e, "com/example/Base"), "n", "I");
    (*e)->SetIntField(e, o, base, (*e)->GetIntField(e, o, base) - 1);
    return (*e)->GetIntField(e, o, (*e)->GetFieldID(e, (*e)->GetObjectClass(e, o), "n", "I"));
}

// getpid direto no kernel, com um número na instrução.
J(jint, svc)(JNIEnv *e, jclass c) {
#ifdef __arm__
    register long r0 __asm__("r0") = 0;
    __asm__ volatile("push {r7}\n movs r7, #20\n svc #0x80\n pop {r7}" : "+r"(r0) :: "memory");
    return (jint)r0;
#else
    register long x8 __asm__("x8") = 172, x0 __asm__("x0") = 0;
    __asm__ volatile("svc #0x80" : "+r"(x0) : "r"(x8) : "memory");
    return (jint)x0;
#endif
}

// Chama free, de um parâmetro, e desconhecida, com uma sobra em x1 que muda a cada chamada do método.
#ifdef __arm__
#define CALL(fn, arg) \
    register long r0 __asm__("r0") = arg, r1 __asm__("r1") = junk; \
    register void *f __asm__("r12") = (void *)(fn); \
    __asm__ volatile("blx r12" : "+r"(r0), "+r"(r1), "+r"(f) :: "r2", "r3", "lr", "cc", "memory")
J(void, leftover)(JNIEnv *e, jclass c, jint junk) { CALL(free, 0); }
J(void, leftoverUnknown)(JNIEnv *e, jclass c, jint junk) { CALL(desconhecida, 7); }
#else
J(void, leftover)(JNIEnv *e, jclass c, jint junk) {
    register void *x0 __asm__("x0") = 0;
    register long x1 __asm__("x1") = junk;
    register void (*fn)(void *) __asm__("x9") = free;
    __asm__ volatile("blr x9" : "+r"(x0), "+r"(x1), "+r"(fn)
                     :: "x2", "x3", "x4", "x5", "x6", "x7", "x8", "x10", "x11", "x12", "x13", "x14", "x15", "x16", "x17", "x30", "cc", "memory");
}
J(void, leftoverUnknown)(JNIEnv *e, jclass c, jint junk) {
    register long x0 __asm__("x0") = 7, x1 __asm__("x1") = junk;
    register int (*fn)(int) __asm__("x9") = desconhecida;
    __asm__ volatile("blr x9" : "+r"(x0), "+r"(x1), "+r"(fn)
                     :: "x2", "x3", "x4", "x5", "x6", "x7", "x8", "x10", "x11", "x12", "x13", "x14", "x15", "x16", "x17", "x30", "cc", "memory");
}
#endif

J(void, copy)(JNIEnv *e, jclass c) {
    char *to = calloc(1, 16);
    memcpy(to, "\x01\x02\x03", 3);
    sink += to[0];
}
