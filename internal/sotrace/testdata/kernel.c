// Biblioteca de teste dos pedidos ao kernel, dos tipos de resposta Java e das escritas em variáveis globais.
//
// Refazer: aarch64-linux-android24-clang -shared -fPIC -O1 -fno-builtin -o kernel.so kernel.c
// Em 32 bits, em arm32/: o mesmo com armv7a-linux-androideabi24-clang -mthumb no lugar do compilador.
#define _GNU_SOURCE
#include <arpa/inet.h>
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <jni.h>
#include <netinet/in.h>
#include <sched.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/statfs.h>
#include <sys/syscall.h>
#include <sys/time.h>
#include <sys/uio.h>
#include <sys/un.h>
#include <time.h>
#include <unistd.h>
static volatile long sink;
#define J(r, n) JNIEXPORT r JNICALL Java_com_example_Kernel_##n
J(jint, files)(JNIEnv* e, jclass c) {
    char b[64], b2[8];
    struct stat st;
    struct statfs sf;
    int fd = open("/data/a.txt", O_RDONLY);
    int d = dup(fd);
    read(d, b, 4);
    lseek(fd, 0, SEEK_SET);
    pread(fd, b, 3, 2);
    pread64(fd, b, 3, 5000000000);
    struct iovec v[2] = {{b, 2}, {b2, 3}};
    readv(fd, v, 2);
    int d3 = fcntl(fd, F_DUPFD, 50);
    read(d3, b, 2);
    close(d3);
    close(d);
    close(fd);
    stat("/data/a.txt", &st);
    statfs("/data", &sf);
    access("/nao/existe", 0);
    int w = open("/data/local/tmp/novo.txt", O_RDWR | O_CREAT | O_TRUNC, 0600);
    write(w, "gravado", 7);
    struct iovec o[2] = {{"um", 2}, {"dois", 4}};
    writev(w, o, 2);
    ftruncate(w, 3);
    close(w);
    rename("/data/local/tmp/novo.txt", "/data/local/tmp/outro.txt");
    unlink("/data/local/tmp/outro.txt");
    DIR* D = opendir("/proc/self");
    if (D) {
        while (readdir(D));
        closedir(D);
    }
    getcwd(b, 64);
    int p[2];
    pipe(p);
    write(p[1], "xy", 2);
    read(p[0], b, 2);
    return 0;
}
J(jint, net)(JNIEnv* e, jclass c) {
    int s = socket(AF_INET, SOCK_STREAM, 0);
    struct sockaddr_in6 a = {.sin6_family = AF_INET6, .sin6_port = htons(443)};
    inet_pton(AF_INET6, "2001:db8::1", &a.sin6_addr);
    syscall(__NR_connect, 7, &a, sizeof a);
    struct sockaddr_un u = {.sun_family = AF_UNIX, .sun_path = "/dev/socket/x"};
    syscall(__NR_connect, 7, &u, sizeof u);
    struct sockaddr_un ab = {.sun_family = AF_UNIX};
    memcpy(ab.sun_path, "\0abs", 4);
    syscall(__NR_bind, 7, &ab, 6);
    struct sockaddr_in t = {.sin_family = AF_INET, .sin_port = htons(53)};
    inet_pton(AF_INET, "192.0.2.1", &t.sin_addr);
    syscall(__NR_sendto, 7, "dado", 4, 0, &t, sizeof t);
    syscall(__NR_connect, 7, 0, 0);
    return s;
}
J(jint, misc)(JNIEnv* e, jclass c) {
    struct timeval tv;
    gettimeofday(&tv, 0);
    cpu_set_t m;
    sched_getaffinity(0, sizeof m, &m);
    char b[2000];
    syscall(__NR_getrandom, b, 1500, 0);
    struct timespec r;
    clock_getres(0, &r);
    kill(getpid(), 0);
    syscall(__NR_ptrace, 0, 0, 0, 0);
    struct timespec z = {0, 1000};
    syscall(__NR_nanosleep, &z, 0);
    sink += b[3];
    return 0;
}
char text[8] = "antigo!!";
volatile long numbers[2];
J(jint, mem)(JNIEnv* e, jclass c, jint v) {
    *(volatile long*)text = (long)0x21216f7669766f6e;
    numbers[1] = v;
    return 0;
}
#define A(T, N, S) sink += (long)(*e)->CallStatic##T##Method(e, c, (*e)->GetStaticMethodID(e, c, N, "()" S));
#define F(T, N, S) sink += (long)(*e)->GetStatic##T##Field(e, c, (*e)->GetStaticFieldID(e, c, N, S));
J(jint, java)(JNIEnv* e, jclass c) {
    A(Boolean, "mz", "Z")
    A(Byte, "mb", "B") A(Char, "mc", "C") A(Short, "ms", "S") A(Int, "mi", "I") A(Long, "mj", "J") A(Float, "mf", "F")
        A(Double, "md", "D") F(Boolean, "fz", "Z") F(Byte, "fb", "B") F(Char, "fc", "C") F(Short, "fs", "S")
            F(Int, "fi", "I") F(Long, "fj", "J") F(Float, "ff", "F") F(Double, "fd", "D") F(Object, "fo", "[D")(*e)
                ->SetStaticIntField(e, c, (*e)->GetStaticFieldID(e, c, "fi", "I"), -7);
    F(Int, "fi", "I")
    jclass k = (*e)->FindClass(e, "com/example/Pessoa");
    jobject o = (*e)->NewObject(e, k, (*e)->GetMethodID(e, k, "<init>", "(IF)V"), -3, 2.5f);
    (*e)->CallVoidMethod(e, o, (*e)->GetMethodID(e, k, "go", "(S)V"), (jshort)-4);
    sink += (*e)->CallNonvirtualIntMethod(e, o, k, (*e)->GetMethodID(e, k, "nv", "()I"));
    return 0;
}
