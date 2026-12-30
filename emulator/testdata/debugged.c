// What the debuggers of TestGDBServer look at.
//   aarch64-linux-android23-clang -shared -fPIC -O1 -s -fno-inline -o debugged.so debugged.c
//   armv7a-linux-androideabi23-clang -mthumb, the same, -o debugged-arm32.so
#include <pthread.h>
#include <stddef.h>
#define E __attribute__((visibility("default"), noinline))
E int counter = 5;
E double number = 1.5;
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
