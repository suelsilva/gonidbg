// Biblioteca de teste para a última chamada de um método, as bibliotecas que vêm junto, as respostas e os emojis.
//
// Refazer, depois de libcompanion.so:
//   aarch64-linux-android23-clang -shared -fPIC -O2 -fno-builtin -o last.so last.c libcompanion.so
// Em 32 bits, em arm32/: o mesmo com armv7a-linux-androideabi23-clang -mthumb no lugar do compilador.
#include <jni.h>
#include <setjmp.h>
#include <stdlib.h>
#include <string.h>

#define J(ret, name) JNIEXPORT ret JNICALL Java_com_example_Last_1Call_##name
int companion_sum(int a, int b);
void companion_fill(char *out, int v);
int companion_jump(int (*f)(void));
extern int companion_index(int a, int b) __asm__("index"); // a libc de 32 bits também tem uma
static char out[16], in[16];

// A última coisa que fazem é chamar uma função: com -O2 vira um desvio, e quem volta para o Java é ela.
J(jint, number)(JNIEnv *e, jclass c) { return atoi("4321"); }
J(void, copy)(JNIEnv *e, jclass c, jint v) {
    in[0] = (char)v;
    memcpy(out, in, 16);
}
J(void, fill)(JNIEnv *e, jclass c, jint v) { companion_fill(out, v); }

J(jint, companion)(JNIEnv *e, jclass c) { return companion_sum(2, 3) + companion_index(4, 5) + 1; }

static jobject ask(JNIEnv *e, jclass c, const char *name, const char *sig) {
    return (*e)->CallStaticObjectMethod(e, c, (*e)->GetStaticMethodID(e, c, name, sig));
}
// Lê uma lista de números, uma de textos e um objeto, que soma 1 no próprio campo a cada vez.
J(jint, answers)(JNIEnv *e, jclass c) {
    jint n[2] = {0, 0};
    (*e)->GetIntArrayRegion(e, ask(e, c, "nums", "()[I"), 0, 2, n);
    jstring s = (*e)->GetObjectArrayElement(e, ask(e, c, "names", "()[Ljava/lang/String;"), 1);
    for (int i = 0; i < 2; i++) {
        jobject o = ask(e, c, "info", "()Lcom/example/Info;");
        jfieldID f = (*e)->GetFieldID(e, (*e)->GetObjectClass(e, o), "v", "I");
        (*e)->SetIntField(e, o, f, (*e)->GetIntField(e, o, f) + 1);
        n[0] = n[0] * 100 + (*e)->GetIntField(e, o, f);
    }
    return n[0] * 10 + (*e)->GetStringLength(e, s);
}
J(jint, bytes)(JNIEnv *e, jclass c, jstring s) { return (*e)->GetStringUTFLength(e, s); }
J(void, twice__I)(JNIEnv *e, jclass c, jint a) {}
J(void, twice__Ljava_lang_String_2_3B)(JNIEnv *e, jclass c, jstring s, jbyteArray b) {}

// A última instrução de leave chama algo que nunca volta, então o "endereço de volta" é o começo de after_leave. Depois,
// after_leave roda de verdade, na mesma altura da pilha: não pode parecer que companion_leave voltou.
__attribute__((visibility("hidden"))) jmp_buf jump;
void leave(void);
int after_leave(void);
#ifdef __arm__
__asm__(".syntax unified\n.thumb\n.hidden jump\n.globl leave\n.thumb_func\nleave: movw r0, :lower16:(jump-(2f+4))\n"
        " movt r0, :upper16:(jump-(2f+4))\n2: add r0, pc\n bl companion_leave\n"
        ".globl after_leave\n.thumb_func\nafter_leave: movs r0, #7\n bx lr\n");
#else
__asm__(".hidden jump\n.globl leave\nleave: adrp x0, jump\n add x0, x0, :lo12:jump\n bl companion_leave\n"
        ".globl after_leave\nafter_leave: mov w0, #7\n ret\n");
#endif
J(jint, noreturn)(JNIEnv *e, jclass c) {
    if (!setjmp(jump)) leave();
    return companion_jump(after_leave) + 1;
}
