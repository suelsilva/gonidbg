// Biblioteca de teste: recebe e devolve valores conhecidos, para conferir se o sotrace mostra cada um.
//
// Refazer: aarch64-linux-android23-clang -shared -fPIC -O1 -fno-builtin -Wl,-z,undefs -o values.so values.c -ldl
// Em 32 bits, em arm32/: o mesmo com armv7a-linux-androideabi23-clang -mthumb no lugar do compilador.
#include <arpa/inet.h>
#include <ctype.h>
#include <fcntl.h>
#include <jni.h>
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/prctl.h>
#include <sys/socket.h>
#include <sys/syscall.h>
#include <sys/stat.h>
#include <sys/sysinfo.h>
#include <sys/utsname.h>
#include <time.h>
#include <unistd.h>

extern char **environ;
extern int funcao_que_nao_existe(const char *a, int b); // o gonidbg não a tem
static volatile uint64_t sink;

static long direct(long n, long a, long b, long c) {
#ifdef __arm__
    register long r0 __asm__("r0") = a, r1 __asm__("r1") = b, r2 __asm__("r2") = c, r3 __asm__("r3") = n;
    __asm__ volatile("push {r7}\n mov r7, r3\n svc #0\n pop {r7}" : "+r"(r0) : "r"(r1), "r"(r2), "r"(r3) : "memory");
    return r0;
#else
    register long x8 __asm__("x8") = n, x0 __asm__("x0") = a, x1 __asm__("x1") = b, x2 __asm__("x2") = c;
    __asm__ volatile("svc #0" : "+r"(x0) : "r"(x1), "r"(x2), "r"(x8) : "memory");
    return x0;
#endif
}

// Chama fn com um RET no lugar do BLR, como faz código ofuscado.
static long call_by_ret(int (*fn)(const char *), const char *arg) {
#ifdef __arm__
    register const char *r0 __asm__("r0") = arg;
    register void *r1 __asm__("r1") = (void *)fn;
    __asm__ volatile("bl 2f\n b 1f\n 2: push {r1}\n pop {pc}\n 1:" : "+r"(r0), "+r"(r1) :: "r2", "r3", "r12", "lr", "cc", "memory");
    return (long)r0;
#else
    register const char *x0 __asm__("x0") = arg;
    register void *x16 __asm__("x16") = (void *)fn;
    __asm__ volatile("adr x30, 1f\n ret x16\n1:" : "+r"(x0), "+r"(x16)
                     :: "x1", "x2", "x3", "x4", "x5", "x6", "x7", "x8", "x9", "x10", "x11", "x12", "x13", "x14", "x15", "x17",
                     "x30", "cc", "memory");
    return (long)x0;
#endif
}

static void *worker(void *arg) {
    prctl(PR_SET_NAME, "fio-de-teste");
    return arg;
}

static void *load_worker(void *arg) {
    access("/thread-da-carga", F_OK);
    return arg;
}

// Ninguém espera esta thread: num aparelho ela roda sozinha.
__attribute__((constructor)) static void on_load(void) {
    pthread_t th;
    pthread_create(&th, 0, load_worker, 0);
}

JNIEXPORT jbyteArray JNICALL Java_com_example_Values_run(JNIEnv *env, jclass cls, jbyteArray in) {
    char buf[256];
    struct stat st;
    struct utsname u;
    struct sysinfo si;
    struct timespec ts;

    // Kernel
    int fd = open("/data/teste.txt", O_RDONLY);
    fstat(fd, &st);
    read(fd, buf, sizeof buf);
    close(fd);
    readlink("/proc/self/exe", buf, sizeof buf);
    uname(&u);
    sysinfo(&si);
    clock_gettime(CLOCK_REALTIME, &ts);
    direct(__NR_getrandom, (long)buf, 16, 0);
    direct(999, 1, 2, 3);          // não existe
    prctl(PR_GET_NAME, buf);
    int s = socket(AF_INET, SOCK_STREAM, 0);
    struct sockaddr_in to = {.sin_family = AF_INET, .sin_port = htons(8080)};
    inet_pton(AF_INET, "192.0.2.7", &to.sin_addr);
    connect(s, (struct sockaddr *)&to, sizeof to);

    // Bibliotecas
    snprintf(buf, sizeof buf, "chave=%d&modo=%s", 42, "teste");
    sink += memcmp("abc\x01", "abc\x02", 4);
    sink += strtol("1234", 0, 10);
    sink += toupper('a');
    time_t t = 86400;
    sink += gmtime(&t)->tm_year;
    sink += environ != 0;
    sink += funcao_que_nao_existe("parametro", 7);
    sink += call_by_ret(atoi, "77");
    for (int i = 0; i < 40; i++) sink += labs(-i - 1000);
    pthread_t th;
    pthread_create(&th, 0, worker, 0);
    pthread_join(th, 0);

    // Java
    jbyte head[2];
    (*env)->GetByteArrayRegion(env, in, 0, 2, head);
    jbyte *all = (*env)->GetByteArrayElements(env, in, 0);
    (*env)->ReleaseByteArrayElements(env, in, all, JNI_ABORT);
    jint nums[3] = {10, 20, 30};
    jintArray ia = (*env)->NewIntArray(env, 3);
    (*env)->SetIntArrayRegion(env, ia, 0, 3, nums);
    jobject o = (*env)->AllocObject(env, cls);
    jfieldID f = (*env)->GetFieldID(env, cls, "contador", "I");
    (*env)->SetIntField(env, o, f, 55);
    sink += (*env)->GetIntField(env, o, f);
    jmethodID m = (*env)->GetStaticMethodID(env, cls, "mistura", "(JDZLjava/lang/String;[B)J");
    jstring str = (*env)->NewStringUTF(env, "texto -> com seta");
    const char *c = (*env)->GetStringUTFChars(env, str, 0);
    (*env)->ReleaseStringUTFChars(env, str, c);
    sink += (*env)->CallStaticLongMethod(env, cls, m, (jlong)1234567890123, 2.5, JNI_TRUE, str, in);

    jbyteArray out = (*env)->NewByteArray(env, 4);
    (*env)->SetByteArrayRegion(env, out, 0, 4, (const jbyte *)"\xde\xad\xbe\xef");
    return out;
}
