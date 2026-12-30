// Biblioteca de teste: faz, de propósito, um pedido de cada tipo, para conferir se o sotrace vê todos.
//
// Refazer: aarch64-linux-android23-clang -shared -fPIC -O1 -o probe.so probe.c -llog -ldl
// Em 32 bits, em arm32/: o mesmo com armv7a-linux-androideabi23-clang -mthumb no lugar do compilador.
#include <dlfcn.h>
#include <fcntl.h>
#include <jni.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/auxv.h>
#include <sys/mman.h>
#include <sys/system_properties.h>
#include <sys/utsname.h>
#include <time.h>
#include <unistd.h>

static volatile uint64_t sink;

// Em 32 bits o r7, que leva o número da chamada, é também o registrador de quadro do Thumb.
static long raw_openat(const char *path) {
#ifdef __arm__
    register long r0 __asm__("r0") = -100, r2 __asm__("r2") = 0, r3 __asm__("r3") = 0;
    register const char *r1 __asm__("r1") = path;
    __asm__ volatile("push {r7}\n movw r7, #322\n svc #0\n pop {r7}" : "+r"(r0) : "r"(r1), "r"(r2), "r"(r3) : "memory");
    return r0;
#else
    register long x8 __asm__("x8") = 56, x0 __asm__("x0") = -100, x2 __asm__("x2") = 0, x3 __asm__("x3") = 0;
    register const char *x1 __asm__("x1") = path;
    __asm__ volatile("svc #0" : "+r"(x0) : "r"(x1), "r"(x2), "r"(x3), "r"(x8) : "memory");
    return x0;
#endif
}

// Roda na carga, antes do JNI_OnLoad.
__attribute__((constructor)) static void on_load(void) {
    char v[PROP_VALUE_MAX];
    sink += __system_property_get("ro.carga.teste", v);
}

__attribute__((noinline)) int integrity_target(int x) { return x * 3 + 1; }

static jstring sign(JNIEnv *env, jclass cls, jstring in) {
    // Java: método do app, ANDROID_ID e campo de Build
    jclass app = (*env)->FindClass(env, "com/example/App");
    jmethodID get_id = (*env)->GetStaticMethodID(env, app, "getDeviceId", "()Ljava/lang/String;");
    jstring id = (*env)->CallStaticObjectMethod(env, app, get_id);
    jmethodID get_ctx = (*env)->GetStaticMethodID(env, app, "context", "()Landroid/content/Context;");
    jobject ctx = (*env)->CallStaticObjectMethod(env, app, get_ctx);
    jclass ctx_cls = (*env)->FindClass(env, "android/content/Context");
    jmethodID get_cr = (*env)->GetMethodID(env, ctx_cls, "getContentResolver", "()Landroid/content/ContentResolver;");
    jobject cr = (*env)->CallObjectMethod(env, ctx, get_cr);
    jclass sec = (*env)->FindClass(env, "android/provider/Settings$Secure");
    jmethodID get_str = (*env)->GetStaticMethodID(env, sec, "getString",
                                                  "(Landroid/content/ContentResolver;Ljava/lang/String;)Ljava/lang/String;");
    (*env)->CallStaticObjectMethod(env, sec, get_str, cr, (*env)->NewStringUTF(env, "android_id"));
    jclass build = (*env)->FindClass(env, "android/os/Build");
    (*env)->GetStaticObjectField(env, build, (*env)->GetStaticFieldID(env, build, "MODEL", "Ljava/lang/String;"));

    // Propriedades, pelos dois caminhos
    char v[PROP_VALUE_MAX], name[PROP_NAME_MAX];
    __system_property_get("ro.product.model", v);
    __system_property_get("ro.build.version.sdk", v);
    const prop_info *pi = __system_property_find("ro.teste.find");
    if (pi) __system_property_read(pi, name, v);

    // Arquivos: pela libc e direto no kernel
    int fd = open("/proc/cpuinfo", O_RDONLY);
    if (fd >= 0) close(fd);
    raw_openat("/system/xbin/teste-direto");

    // Processador
    uint64_t r;
#ifdef __arm__
    __asm__ volatile("mrrc p15, 1, %Q0, %R0, c14" : "=r"(r)); sink += r;
#else
    __asm__ volatile("mrs %0, midr_el1" : "=r"(r)); sink += r;
    __asm__ volatile("mrs %0, cntvct_el0" : "=r"(r)); sink += r;
#endif

    // Memória: o próprio código e o da libc
    sink += integrity_target((int)sink);
    const uint32_t *code = (const uint32_t *)((uintptr_t)&integrity_target & ~1ul); // o bit 0 diz que é Thumb
    for (int i = 0; i < 2; i++) sink += code[i];
    sink += *(const uint32_t *)((uintptr_t)dlsym(RTLD_DEFAULT, "gettid") & ~1ul);

    // Sistema, hora, aleatório, bibliotecas, comparação
    struct utsname u;
    uname(&u);
    sink += getauxval(AT_HWCAP);
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    sink += arc4random();
    dlopen("libnaoexiste.so", RTLD_NOW);
    sink += strstr("mapa-de-teste", getenv("TESTE") ? "a" : "procurado") != 0;

    // Código gerado na memória, que chama uma função da libc
    uint32_t *jit = mmap(0, 4096, PROT_READ | PROT_WRITE | PROT_EXEC, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
#ifdef __arm__
    jit[0] = 0xe12fff10; // bx r0
#else
    jit[0] = 0xd61f0000; // br x0
#endif
    __builtin___clear_cache((char *)jit, (char *)(jit + 1));
    sink += ((int (*)(void *))jit)((void *)getpid);
    return id ? id : in;
}

// Nunca é chamada: serve para conferir a lista do que não rodou.
int never_called(void) {
    uint64_t r;
#ifdef __arm__
    __asm__ volatile("mrrc p15, 1, %Q0, %R0, c14" : "=r"(r));
#else
    __asm__ volatile("mrs %0, id_aa64isar0_el1" : "=r"(r));
#endif
    return (int)r + rename("a", "b") + (int)raw_openat("/nunca");
}

JNIEXPORT jint JNI_OnLoad(JavaVM *vm, void *reserved) {
    JNIEnv *env;
    if ((*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6) != JNI_OK) return -1;
    static const JNINativeMethod m[] = {{"sign", "(Ljava/lang/String;)Ljava/lang/String;", (void *)sign}};
    (*env)->RegisterNatives(env, (*env)->FindClass(env, "com/example/App"), m, 1);
    return JNI_VERSION_1_6;
}
