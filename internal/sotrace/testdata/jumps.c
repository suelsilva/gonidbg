// Biblioteca de teste, só de 32 bits, com todas as formas de desvio que o sotrace interpreta, em ARM e em Thumb. Cada
// função passa por todas e devolve quantas deram certo.
//
// Refazer: armv7a-linux-androideabi23-clang -shared -fPIC -O2 -fno-builtin -mthumb -o arm32/jumps.so jumps.c
#include <fcntl.h>
#include <jni.h>
#include <stdlib.h>
#include <sys/stat.h>
#include <unistd.h>

int arm_jumps(void);
int thumb_jumps(void);

// Cada forma desvia para o rótulo 9, que conta; se ela passar direto, a conta não sobe.
#define ALL_FLAGS(X) X(eq) X(ne) X(cs) X(cc) X(mi) X(pl) X(vs) X(vc) X(hi) X(ls) X(ge) X(lt) X(gt) X(le)
#define ARM_COND(c) "b" #c " 9f\n nop\n9: "
#define THUMB_COND(c) "b" #c ".w 9f\n nop\n9: it " #c "\n b" #c ".w 9f\n nop\n9: "
#define COUNT "b 8f\n9: add r0, r0, #1\n8:\n"
#define COUNT_T "b.n 8f\n.balign 4\n9: add.w r0, r0, #1\n8:\n"
// Uma tabela na pilha com oito destinos, um diferente em cada posição, para as formas que leem da memória: ler a posição
// errada dá outro endereço. Todos caem na mesma conta. r1 aponta para o meio dela.
#define TABLE(bit) "adr r3, 9f\n add r3, r3, #" bit "\n add r4, r3, #4\n add r5, r3, #8\n add r6, r3, #12\n sub sp, sp, #16\n" \
                   " stmdb sp!, {r3-r6}\n add r3, r3, #16\n add r4, r4, #16\n add r5, r5, #16\n add r6, r6, #16\n stmdb sp!, {r3-r6}\n" \
                   " add r1, sp, #16\n mov r2, #1\n mov r7, sp\n"
#define PADS "b 8f\n.balign 4\n9: .rept 8\n nop\n.endr\n"
#define PADS_T "b.n 8f\n.balign 4\n9: .rept 8\n nop.w\n.endr\n"
#define FROM_TABLE(insn) TABLE("0") insn "\n" PADS " add r0, r0, #1\n8: mov sp, r7\n add sp, sp, #48\n"
#define FROM_TABLE_T(insn) TABLE("1") insn "\n" PADS_T " add.w r0, r0, #1\n8: mov sp, r7\n add sp, sp, #48\n"
// As que também trazem r0, onde está a conta.
#define KEEP(insn) TABLE("0") " mov r12, r0\n " insn "\n" PADS " add r12, r12, #1\n8: mov r0, r12\n mov sp, r7\n add sp, sp, #48\n"
#define KEEP_T(insn) TABLE("1") " mov r12, r0\n " insn "\n" PADS_T " add r12, r12, #1\n8: mov r0, r12\n mov sp, r7\n add sp, sp, #48\n"

__asm__(".syntax unified\n.text\n.balign 4\n.arm\n.globl arm_jumps\n.type arm_jumps, %function\narm_jumps:\n"
        " push {r4-r8, lr}\n mov r0, #0\n mov r8, #0\n"
        "1: msr cpsr_f, r8\n" ALL_FLAGS(ARM_COND) " add r8, r8, #0x10000000\n cmp r8, #0\n bne 1b\n"
        " adr r1, 9f\n bx r1\n" COUNT " adr r1, 9f\n mov pc, r1\n" COUNT " adr r1, 9f\n blx r1\n" COUNT
        " adr r12, 9f\n bx r12\n" COUNT " adr lr, 9f\n bx lr\n" COUNT " bl 9f\n" COUNT
        " mov r5, r0\n blx thumb_leaf\n add r0, r5, r0\n"
        FROM_TABLE("ldr pc, [r1]") FROM_TABLE("ldr pc, [r1, #4]") FROM_TABLE("ldr pc, [r1, #-4]") FROM_TABLE("ldr pc, [r1, #4]!")
        FROM_TABLE("ldr pc, [r1], #4") FROM_TABLE("ldr pc, [r1], #-4") FROM_TABLE("ldr pc, [r1, r2, lsl #2]")
        FROM_TABLE("ldr pc, [r1, -r2, lsl #2]") FROM_TABLE("ldr pc, [sp], #4") FROM_TABLE("ldr pc, [sp, #4]!")
        FROM_TABLE("pop {r3, pc}") FROM_TABLE("ldm sp, {r3, r4, pc}") FROM_TABLE("ldmib sp!, {r3, pc}") FROM_TABLE("ldmib r1, {r3, pc}")
        FROM_TABLE("add sp, sp, #16\n ldmdb sp!, {r3, r4, pc}") FROM_TABLE("add sp, sp, #16\n ldmda sp!, {r3, r4, pc}")
        FROM_TABLE("ldmdb r1, {r3, pc}") FROM_TABLE("ldmda r1, {r3, pc}") FROM_TABLE("cmp r2, #1\n popne {r3, r4, pc}\n popeq {r3, pc}")
        KEEP("pop {r0, pc}") KEEP("ldmib sp!, {r0, r1, pc}")
        " pop {r4-r8, pc}\n"
        ".globl arm_leaf\n.type arm_leaf, %function\narm_leaf: mov r0, #1\n bx lr\n");

__asm__(".syntax unified\n.text\n.balign 4\n.thumb\n.globl thumb_jumps\n.type thumb_jumps, %function\n.thumb_func\nthumb_jumps:\n"
        " push {r4-r8, lr}\n movs r0, #0\n mov.w r8, #0\n"
        "1: msr cpsr_f, r8\n" ALL_FLAGS(THUMB_COND) " add r8, r8, #0x10000000\n cmp.w r8, #0\n bne.w 1b\n"
        " adr.w r1, 9f\n adds r1, #1\n bx r1\n" COUNT_T " adr.w r1, 9f\n mov pc, r1\n" COUNT_T " adr.w r1, 9f\n adds r1, #1\n blx r1\n" COUNT_T
        " adr.w r12, 9f\n add.w r12, r12, #1\n bx r12\n" COUNT_T " adr.w lr, 9f\n add.w lr, lr, #1\n bx lr\n" COUNT_T " bl 9f\n" COUNT_T
        " b.n 2f\n3: b.n 4f\n2: b.n 3b\n4: b.w 5f\n6: b.w 9f\n5: b.w 6b\n" COUNT_T
        // De um endereço que não é múltiplo de 4 e de um que é, para código ARM.
        " mov r5, r0\n .balign 4\n blx arm_leaf\n add r5, r0\n .balign 4\n nop\n blx arm_leaf\n add r0, r5\n"
        FROM_TABLE_T("ldr.w pc, [r1]") FROM_TABLE_T("ldr.w pc, [r1, #4]") FROM_TABLE_T("ldr pc, [r1, #-4]") FROM_TABLE_T("ldr.w pc, [r1, #4]!")
        FROM_TABLE_T("ldr.w pc, [r1], #4") FROM_TABLE_T("ldr.w pc, [r1], #-4") FROM_TABLE_T("ldr.w pc, [r1, r2, lsl #2]")
        FROM_TABLE_T("ldr.w pc, [sp], #4") FROM_TABLE_T("ldr.w pc, [sp, #4]!") FROM_TABLE_T("pop {r3, pc}") FROM_TABLE_T("pop.w {r3, r8, pc}\n mov.w r8, #0")
        FROM_TABLE_T("ldm.w r1, {r3, pc}") FROM_TABLE_T("ldm.w r1!, {r3, pc}") FROM_TABLE_T("ldmdb r1, {r3, pc}") FROM_TABLE_T("ldmdb r1!, {r3, pc}")
        FROM_TABLE_T("add sp, #16\n ldmdb sp!, {r3, r4, pc}")
        FROM_TABLE_T("cmp r2, #1\n it ne\n popne {r3, r4, pc}\n itttt eq\n moveq r4, r4\n moveq r4, r4\n moveq r4, r4\n popeq {r3, pc}")
        FROM_TABLE_T("cmp r2, #1\n itete ne\n movne r4, r4\n moveq r4, r4\n movne r4, r4\n popeq {r3, pc}")
        KEEP_T("pop {r0, pc}") KEEP_T("pop {r1, pc}") KEEP_T("pop {r0, r1, r3, pc}")
        " pop.w {r4-r8, pc}\n"
        ".globl thumb_leaf\n.type thumb_leaf, %function\n.thumb_func\nthumb_leaf: movs r0, #1\n bx lr\n");

// As rotinas que o kernel empresta: a versão delas e a barreira de memória.
JNIEXPORT jint JNICALL Java_com_example_Jumps_kernelHelpers(JNIEnv *e, jclass c) {
    ((void (*)(void))0xffff0fa0)();
    return *(volatile int *)0xffff0ffc >= 3 ? atoi("12") : 0;
}

// A última chamada, feita pelo trampolim que o linker põe entre os dois tipos de código.
JNIEXPORT jint JNICALL Java_com_example_Jumps_lastThroughVeneer(JNIEnv *e, jclass c) { return atoi("34"); }

// As chamadas que só existem em 32 bits, pelo número: a libc de hoje prefere as novas.
JNIEXPORT void JNICALL Java_com_example_Jumps_oldCalls(JNIEnv *e, jclass c) {
    static char b[256];
    int fd = syscall(5, "/data/a.txt", O_RDONLY);
    syscall(19, fd, -4, SEEK_END);
    unsigned long long at;
    syscall(140, fd, 1, 5, &at, SEEK_SET);
    syscall(194, fd, 0, 7, 1);
    syscall(192, 0, 4096, 1, 2, fd, 3);
    syscall(195, "/data/a.txt", b);
    syscall(33, "/nao/existe", 0);
    syscall(85, "/nao/existe", b, sizeof b);
    close(syscall(8, "/data/local/tmp/novo.txt", 0600));
    syscall(15, "/data/local/tmp/novo.txt", 0640);
    syscall(38, "/data/local/tmp/novo.txt", "/data/local/tmp/outro.txt");
    syscall(10, "/data/local/tmp/outro.txt");
    syscall(39, "/data/local/tmp/pasta", 0700);
    syscall(40, "/data/local/tmp/pasta");
    syscall(289, fd, "dado", 4, 0, "\2\0\0\065\300\0\2\1", 16); // o send não tem endereço, mesmo com um ali
}

// O relógio tem 64 bits, e chega em dois registradores. A proteção da pilha, que o compilador lê em quase toda função, não
// é uma leitura que interesse.
extern volatile long __stack_chk_guard;
JNIEXPORT jlong JNICALL Java_com_example_Jumps_clock(JNIEnv *e, jclass c) {
    jlong v = __stack_chk_guard;
    __asm__ volatile("mrrc p15, 1, %Q0, %R0, c14" : "=r"(v));
    return v;
}

// O que não roda, para a lista do que ficou sem conferir: dois pedidos diretos, duas leituras do processador e, no meio,
// números que só parecem ser um.
__asm__(".syntax unified\n.text\n.balign 4\n.thumb\n.globl idle_thumb\n.type idle_thumb, %function\n.thumb_func\nidle_thumb:\n"
        " movs r7, #20\n svc #0\n mrc p15, 0, r0, c0, c0, 0\n bx lr\n.balign 4\n .short 0xdf00, 0, 0xdf00, 0, 0, 0, 0, 0, 0, 0, 0, 0\n .word 0xef000000, 0, 0, 0, 0, 0, 0, 0\n"
        ".arm\n.globl idle_arm\n.type idle_arm, %function\nidle_arm:\n mov r7, #20\n svc #0\n mrrc p15, 1, r0, r1, c14\n bx lr\n");

// Quem chama por um registrador uma função nossa que termina em outra: em Thumb essa chamada tem 2 bytes, e não 4.
__attribute__((noinline)) static int tail(const char *s) { return atoi(s); }
static int (*volatile to_tail)(const char *) = tail;
JNIEXPORT jint JNICALL Java_com_example_Jumps_byRegister(JNIEnv *e, jclass c) { return to_tail("56") + 1; }
