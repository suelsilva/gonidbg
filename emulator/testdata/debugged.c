// What the debuggers of TestGDBServer look at.
//   aarch64-linux-android23-clang -shared -fPIC -O1 -s -fno-inline -o debugged.so debugged.c
//   armv7a-linux-androideabi23-clang -mthumb, the same, -o debugged-arm32.so
#include <pthread.h>
#include <signal.h>
#include <stddef.h>
#include <unistd.h>
#define V __attribute__((visibility("default")))
#define E V __attribute__((noinline))
V int counter = 5;
V double number = 1.5;
E int leaf(int a, int b) { return a * 3 + b; }
E int middle(int a) {
    counter += a;
    int r = leaf(a, counter);
    return r + 1;
}
E int outer(int a) { return middle(a) + middle(a + 1); }
E double scaled(double x) { return x * number; }
E int broken(int* p) { return *p + 1; }
static void* worker(void* p) { return (void*)(long)leaf(*(int*)p, 7); }
E int threaded(int a) {
    pthread_t t;
    void* r = NULL;
    pthread_create(&t, NULL, worker, &a);
    pthread_join(t, &r);
    return (int)(long)r;
}
E void on_signal(int s) { counter = leaf(s, 1) + 1; }
E int signaled(void) {  // by a call, and by an instruction in the middle of a function
    signal(SIGUSR2, on_signal);
    kill(getpid(), SIGUSR2);
    return counter;
}
E void on_fault(int s) {
    counter = leaf(s, 2) + 1;
    _exit(counter);
}
E int faulted(void) {
    signal(SIGSEGV, on_fault);
    return broken((int*)16) + 1;
}
