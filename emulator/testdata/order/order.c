// Test libraries that share names, among them and with Android's: which one is used
// depends on the order they are searched in. See build.sh and ../../order_test.go.
//
//   root ── first ── third ── first
//      ├─── second
//      └─── liblog, libdl, libc
//
// From root, Android looks in: root, first, second, liblog, libdl, libc, third.
#include <android/log.h>
#include <dlfcn.h>
#include <stdarg.h>
#include <stddef.h>

typedef int (*number)(const char *);

#ifdef LIB_root
int atoi(const char *);
long atol(const char *);
int who(void), first_calls_shared(void), second_calls_shared(void), first_calls_atol(void), first_reads(void);
unsigned long getauxval(unsigned long);

int shared(void) { return 100; }
int variable = 100;
int only_root(void) { return 1; }
int not_in_first(void) { return 100; }
int __android_log_bswrite(int tag, const char *payload) { return 100; } // also in liblog
int SHA1_Init(void *c) { return 100; } // also in libcrypto, which libssl uses
int Java_com_example_Order_twice(void *env, void *cls) { return 100; }
// libc has one, and liblog calls it.
int vsnprintf(char *out, size_t n, const char *format, va_list args) { return 0; }

int from_first(void) { return atoi("7"); }
int from_libc(void) { return atol("7"); }
int from_who(void) { return who(); }
int first_uses_mine(void) { return first_calls_shared(); }
int second_uses_its_own(void) { return second_calls_shared(); }
int first_uses_my_variable(void) { return first_reads(); }
int first_uses_libc(void) { return first_calls_atol(); }
int auxval(void) { return getauxval(16); }
int say(void) { return __android_log_print(4, "order", "said %d", 5); }

int by_handle(const char *lib, const char *name) { return ((number)dlsym(dlopen(lib, RTLD_NOW), name))("7"); }
int by_default(const char *name) { return ((number)dlsym(RTLD_DEFAULT, name))("7"); }
#endif

#ifdef LIB_first
long atol(const char *);
int atoi(const char *s) { return 4201; } // also in libc
int who(void) { return 1; }
int shared(void) { return 101; }
int variable = 101;
int Java_com_example_Order_twice(void *env, void *cls) { return 101; }
int first_calls_shared(void) { return shared(); }
int first_calls_who(void) { return who(); }
int first_calls_atol(void) { return atol("7"); }
int first_reads(void) { return variable; }
int first_next(const char *name) {
    number next = (number)dlsym(RTLD_NEXT, name);
    return next ? next("7") : -1;
}
#endif

#ifdef LIB_second
int who(void) { return 2; }
int shared(void) { return 102; }
int second_calls_shared(void) { return shared(); }
unsigned long getauxval(unsigned long what) { return 777; } // the emulator answers for libc's in Go
#endif

#ifdef LIB_third
int maybe(void);
long atol(const char *s) { return 4203; } // also in libc
int not_in_first(void) { return 103; }
int third_calls_maybe(void) { return maybe(); }
#endif

#ifdef LIB_broken
extern __thread int elsewhere; // which the emulator refuses to link
int *reads(void) { return &elsewhere; }
int maybe(void) { return 5; }
#endif

#ifdef LIB_withbroken
int third_calls_maybe(void);
int through_third(void) { return third_calls_maybe(); }
#endif
