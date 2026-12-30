// Runs single instructions and prints what they change: see TestNewer, which says what to
// give it. A process of 32 bits of Android needs a small number, hence unshare:
//   armv7a-linux-androideabi30-clang -marm -static -O1 -mfpu=neon -o newer newer.c
//   GONIDBG_NEWER=in go test ./internal/arm32 -run 'TestNewer$'
//   unshare -Urpf qemu-arm-static -cpu max newer < in | gzip -9n > newer.txt.gz
#include <setjmp.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>
struct state { uint32_t raw, fpscr, r[4]; uint64_t d[32]; };
static sigjmp_buf back;
static void ill(int s) { siglongjmp(back, s); }
__attribute__((naked, noinline)) static void run(struct state* s, void* code) {
    __asm__("push {r4-r11, lr}\n vpush {d8-d15}\n mov r4, r0\n mov r5, r1\n"
            "add r6, r4, #24\n vldmia r6!, {d0-d15}\n vldmia r6!, {d16-d31}\n ldr r6, [r4, #4]\n vmsr fpscr, r6\n"
            "add r6, r4, #8\n ldmia r6, {r0-r3}\n msr apsr_nzcvq, r3\n blx r5\n"
            "add r6, r4, #8\n stmia r6, {r0-r3}\n vmrs r7, fpscr\n str r7, [r4, #4]\n"
            "add r6, r4, #24\n vstmia r6!, {d0-d15}\n vstmia r6!, {d16-d31}\n mov r7, #0\n vmsr fpscr, r7\n"
            "vpop {d8-d15}\n pop {r4-r11, pc}\n");
}
int main(void) {
    uint32_t* code = mmap(0, 4096, 7, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    signal(SIGILL, ill), signal(SIGSEGV, ill), signal(SIGBUS, ill);
    struct state s, o;
    while (fread(&s, sizeof s, 1, stdin) == 1) {
        o = s;
        code[0] = s.raw, code[1] = 0xe12fff1e;
        __builtin___clear_cache((char*)code, (char*)code + 8);
        printf("%08x", s.raw);
        int sig = sigsetjmp(back, 1);
        if (sig) {
            printf(" sig%d\n", sig);
            continue;
        }
        run(&o, code);
        printf(" %x", o.fpscr);
        for (int i = 0; i < 4; i++)
            if (o.r[i] != s.r[i]) printf(" r%d=%x", i, o.r[i]);
        for (int i = 0; i < 32; i++)
            if (o.d[i] != s.d[i]) printf(" d%d=%llx", i, (unsigned long long)o.d[i]);
        printf("\n");
    }
}
