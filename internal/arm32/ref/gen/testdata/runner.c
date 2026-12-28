// Runs the cases gen prepared, on a system that executes 32-bit ARM code, and
// records every register and byte of memory they leave behind.
//
//	runner cases results status-of-the-previous-run
#include <fcntl.h>
#include <setjmp.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>

#define CODE 0x10000000u  // entry stub; the case at +0x400; exit stub at +0x800
#define SLOT (CODE + 0x400)
#define EXIT (CODE + 0x800)
#define OUT 0x10001000u  // struct state, then the stack pointer to come back to
#define IN 0x10002000u
#define WINDOW 0x10010000u
#define WINLEN 0x1000u

struct state {
    uint32_t r[15], cpsr, fpscr, pad;
    uint64_t d[32];
};

extern char entry_stub[], entry_end[], exit_stub[], exit_end[];
__asm__(
    ".arm\n.fpu neon\n"
    "entry_stub:\n"
    "  push {r4-r11, lr}\n  vpush {d8-d15}\n"
    "  ldr r1, =0x10001200\n  str sp, [r1]\n"
    "  ldr r0, =0x10002048\n  vldmia r0!, {d0-d15}\n  vldmia r0, {d16-d31}\n"
    "  ldr r0, =0x10002000\n"
    "  ldr r1, [r0, #64]\n  vmsr fpscr, r1\n"
    "  ldr r1, [r0, #60]\n  msr apsr_nzcvqg, r1\n"
    "  ldr sp, [r0, #52]\n  ldr lr, [r0, #56]\n"
    "  ldmia r0, {r0-r12}\n"
    "  ldr pc, 1f\n"
    "1: .word 0x10000400\n"  // patched with the Thumb bit
    "  .ltorg\n"
    "entry_end:\n"
    "exit_stub:\n"
    "  str r0, [pc, #0x7f8]\n"  // OUT
    "  ldr r0, =0x10001000\n"
    "  stmib r0, {r1-r12}\n  str sp, [r0, #52]\n  str lr, [r0, #56]\n"
    "  mrs r1, cpsr\n  str r1, [r0, #60]\n"
    "  vmrs r1, fpscr\n  str r1, [r0, #64]\n"
    "  add r0, r0, #72\n  vstmia r0!, {d0-d15}\n  vstmia r0, {d16-d31}\n"
    "  mov r1, #0\n  vmsr fpscr, r1\n"
    "  ldr r1, =0x10001200\n  ldr sp, [r1]\n"
    "  vpop {d8-d15}\n  pop {r4-r11, pc}\n"
    "  .ltorg\n"
    "exit_end:\n");

static sigjmp_buf back;
static void caught(int sig) { siglongjmp(back, sig); }

static void need(size_t got, size_t want, const char* what) {
    if (got != want) { fprintf(stderr, "short %s\n", what); exit(1); }
}

int main(int argc, char** argv) {
    if (argc != 4) return 2;
    // A case can take the process down, or never end. The caller then starts it
    // again with the exit status, which is recorded, and it goes on from there.
    int killed = atoi(argv[3]);
    int pf = open("done", O_RDWR | O_CREAT | (killed ? 0 : O_TRUNC), 0600);
    ftruncate(pf, 4096);
    uint32_t* done = mmap(0, 4096, PROT_READ | PROT_WRITE, MAP_SHARED, pf, 0);
    if (done == MAP_FAILED) { perror("done"); return 1; }
    FILE *in = fopen(argv[1], "rb"), *out = fopen(argv[2], killed ? "ab" : "wb");
    if (!in || !out) { perror("open"); return 1; }
    uint8_t* code = mmap((void*)CODE, 0x20000, PROT_READ | PROT_WRITE | PROT_EXEC, MAP_PRIVATE | MAP_ANONYMOUS | MAP_FIXED, -1, 0);
    if (code != (void*)CODE) { perror("mmap"); return 1; }
    memcpy(code, entry_stub, entry_end - entry_stub);
    memcpy((void*)EXIT, exit_stub, exit_end - exit_stub);
    uint32_t* target = (uint32_t*)code;
    while (*target != SLOT) target++;

    stack_t alt = {.ss_sp = malloc(1 << 16), .ss_size = 1 << 16};
    sigaltstack(&alt, 0);
    struct sigaction sa = {.sa_handler = caught, .sa_flags = SA_ONSTACK | SA_NODEFER};
    int sigs[] = {SIGILL, SIGSEGV, SIGBUS, SIGTRAP, SIGFPE};
    for (int i = 0; i < 5; i++) sigaction(sigs[i], &sa, 0);

    static uint8_t memory[WINLEN];
    need(fread(memory, 1, WINLEN, in), WINLEN, "memory");
    struct { uint32_t thumb, len; uint8_t code[64]; } c;
    fseek(in, *done * (sizeof c + sizeof(struct state)), SEEK_CUR);
    if (killed) {  // the other runs of the same code would end alike
        struct { int32_t sig; struct state s; uint32_t end; } dead = {.sig = killed & 127};
        need(fread(&c, 1, sizeof c, in), sizeof c, "case");
        typeof(c) same = c;
        do {
            fwrite(&dead.sig, 4, 1, out); fwrite(&dead.s, sizeof dead.s, 1, out); fwrite(&dead.end, 4, 1, out);
            ++*done;
            fseek(in, sizeof(struct state), SEEK_CUR);
        } while (fread(&c, 1, sizeof c, in) == sizeof c && !memcmp(&c, &same, sizeof c));
        fflush(out);
        if (feof(in)) return 0;
        fseek(in, -(long)sizeof c, SEEK_CUR);
    }
    for (; fread(&c, 1, sizeof c, in) == sizeof c; fflush(out), ++*done) {
        alarm(2);
        need(fread((void*)IN, 1, sizeof(struct state), in), sizeof(struct state), "state");
        memcpy((void*)WINDOW, memory, WINLEN);
        memset((void*)OUT, 0, sizeof(struct state));
        memcpy((void*)SLOT, c.code, sizeof c.code);
        // After the case, a jump to the exit stub that touches no register.
        uint8_t* end = (uint8_t*)SLOT + c.len;
        if (c.thumb) {
            uint16_t nop = 0xbf00, ldr[2] = {0xf8df, 0xf000};  // ldr.w pc, [pc]
            if ((uintptr_t)end & 2) { memcpy(end, &nop, 2); end += 2; }
            memcpy(end, ldr, 4);
        } else {
            uint32_t ldr = 0xe51ff004;  // ldr pc, [pc, #-4]
            memcpy(end, &ldr, 4);
        }
        uint32_t to = EXIT;
        memcpy(end + 4, &to, 4);
        *target = SLOT | c.thumb;
        __builtin___clear_cache((char*)CODE, (char*)CODE + 0x1000);

        int32_t sig = sigsetjmp(back, 1);
        if (sig == 0) ((void (*)(void))CODE)();
        fwrite(&sig, 4, 1, out);
        fwrite((void*)OUT, sizeof(struct state), 1, out);
        // Changed memory, in runs of bytes; a zero length ends the list.
        const uint8_t* w = (void*)WINDOW;
        for (uint32_t i = 0; i < WINLEN; i++) {
            if (w[i] == memory[i]) continue;
            uint32_t n = 1;
            while (i + n < WINLEN && w[i + n] != memory[i + n]) n++;
            fwrite(&n, 4, 1, out); fwrite(&i, 4, 1, out); fwrite(w + i, 1, n, out);
            i += n;
        }
        uint32_t zero = 0;
        fwrite(&zero, 4, 1, out);
    }
    return fclose(out) ? 1 : 0;
}
