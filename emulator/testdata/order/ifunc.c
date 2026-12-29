// Two test libraries for IFUNC symbols: functions whose address is chosen by code of
// the library when it is loaded. See build.sh and ../../order_test.go.
#include <stdint.h>

typedef int (*function)(void);

#ifdef LIB_chooser
__attribute__((visibility("hidden"))) int calls, wrong;
static int first(void) { return 1; }
static int second(void) { return 2; }
static int hidden_one(void) { return 10; }

// The processor's features, as bionic gives them.
#ifdef __aarch64__
struct arg { unsigned long size, hwcap, hwcap2; };
#define RESOLVER(name) static function name(uint64_t hwcap, struct arg *arg)
#define FEATURES (wrong |= arg->size != sizeof *arg || hwcap != (arg->hwcap | 1ul << 62) || arg->hwcap2 != 0, arg->hwcap)
#else
#define RESOLVER(name) static function name(unsigned long hwcap)
#define FEATURES hwcap
#endif

RESOLVER(resolve_pick) { calls++; return FEATURES & 1 << 30 ? second : first; }
RESOLVER(resolve_internal) { calls++; return FEATURES ? hidden_one : 0; }

int pick(void) __attribute__((ifunc("resolve_pick")));
__attribute__((visibility("hidden"))) int internal(void) __attribute__((ifunc("resolve_internal"))); // has no symbol for the others: IRELATIVE
function table[] = {pick, internal};

int direct(void) { return pick(); }
int by_table(void) { return table[0]() * 100 + table[1](); }
int inside(void) { return internal(); }
int resolved(void) { return calls; }
int mistakes(void) { return wrong; }
#endif

#ifdef LIB_chosen
int pick(void);
function address = pick;
int from_outside(void) { return pick() * 10 + address(); }
#endif

#ifdef LIB_undecided
static function nothing(void) { return 0; }
int pick(void) __attribute__((ifunc("nothing")));
#endif
