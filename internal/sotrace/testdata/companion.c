// Biblioteca que vem junto com last.so, como as que um app traz na mesma pasta.
//
// Refazer: aarch64-linux-android23-clang -fno-builtin -shared -fPIC -O2 -Wl,-soname,libcompanion.so -o libcompanion.so companion.c
// Em 32 bits, em arm32/: o mesmo com armv7a-linux-androideabi23-clang -mthumb no lugar do compilador.
#include <setjmp.h>

int companion_sum(int a, int b) { return a + b; }
void companion_fill(char *out, int v) { out[0] = (char)v; }
// Mesmo nome de uma função da libc, com outros parâmetros.
int index(int a, int b) { return a * 10 + b; }
// Termina desviando para f: quem volta para quem chamou é f.
int companion_jump(int (*f)(void)) { return f(); }
// Nunca volta, e só ela sabe disso.
void companion_leave(long *where) { longjmp(where, 1); }
// Real de tipos misturados, e uma sem nenhum: os registradores dos dois tipos são contados à parte.
double companion_scale(double a, int b, float c) { return a * b + c; }
int companion_plain(int a) { return a + 1; }
