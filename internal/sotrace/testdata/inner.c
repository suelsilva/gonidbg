// Biblioteca de teste para o mapa de chamadas internas: cada forma de ir de uma função a outra, um número certo de vezes.
//
// Refazer: aarch64-linux-android23-clang -shared -fPIC -O2 -fno-builtin -o inner.so inner.c
// Em 32 bits, em arm32/: o mesmo com armv7a-linux-androideabi23-clang -mthumb no lugar do compilador.
#include <stdlib.h>

#define OWN __attribute__((noinline, visibility("hidden")))
#define BODY(n) { __asm__ volatile(""); return x * 3 + n; }

OWN int direct(int x) BODY(1)
OWN int first(int x) BODY(2)
OWN int second(int x) BODY(3)
// Exportada: quem a chama passa pela PLT, porque outra biblioteca poderia ter uma com o mesmo nome.
__attribute__((noinline)) int exported(int x) BODY(4)

static int (*const volatile table[2])(int) = {first, second};

// Uma função de três instruções que termina desviando pelo mesmo registrador dos trampolins do linker.
int thin(int x);
int hidden_call(int x);
#ifdef __aarch64__
__asm__(".text\n.hidden thin\n.globl thin\n.type thin, %function\nthin:\n adr x16, 1f\n nop\n br x16\n nop\n1: add w0, w0, #1\n ret\n"
        // Põe o endereço de uma função no lugar do de volta e "volta" para ela.
        ".hidden hidden_call\n.globl hidden_call\n.type hidden_call, %function\nhidden_call:\n"
        " stp x29, x30, [sp, #-16]!\n adr x30, 2f\n ret\n nop\n2: add w0, w0, #2\n ldp x29, x30, [sp], #16\n ret\n");
#else
__asm__(".syntax unified\n.text\n.balign 4\n.arm\n.hidden thin\n.globl thin\n.type thin, %function\nthin:\n"
        " mov r3, r3\n adr r12, 1f\n bx r12\n nop\n1: add r0, r0, #1\n bx lr\n"
        ".hidden hidden_call\n.globl hidden_call\n.type hidden_call, %function\nhidden_call:\n"
        " push {r4, lr}\n adr lr, 2f\n bx lr\n nop\n2: add r0, r0, #2\n pop {r4, pc}\n.thumb\n");
#endif

// Cada laço fica com uma chamada só, que se repete.
#define ONCE _Pragma("clang loop unroll(disable)")

int run(int x) {
    ONCE for (int i = 0; i < 3; i++) x = direct(x);
    ONCE for (int i = 0; i < 5; i++) x = table[i & 1](x);
    ONCE for (int i = 0; i < 4; i++) x = exported(x);
    ONCE for (int i = 0; i < 2; i++) x = thin(x);
    x = hidden_call(x);
    return x + atoi("7"); // de fora: não entra no mapa
}
