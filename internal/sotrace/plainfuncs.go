package sotrace

import "strings"

// plainFuncs diz quais parâmetros cada função comum usa, com as letras de funcSpec. Sem isso, as sobras nos outros
// registradores mudam de uma execução para outra e parecem diferença.
var plainFuncs = []struct {
	args  string
	ret   byte
	names string
}{
	// Looper, configuração e memória do NDK
	{"i", 'x', "ALooper_prepare"}, {"", 'x', "ALooper_forThread AConfiguration_new"}, {"i", 'i', "ALooper_pollOnce ALooper_pollAll"},
	{"x", 0, "ALooper_wake ALooper_acquire ALooper_release AConfiguration_delete"}, {"xiii", 'i', "ALooper_addFd"}, {"xi", 'i', "ALooper_removeFd"},
	{"si", 'i', "ASharedMemory_create"},
	// Memória
	{"r", 'r', "malloc _Znwm _Znam"},
	{"rr", 'r', "calloc realloc memalign aligned_alloc"},
	{"xrr", 'i', "posix_memalign"},
	{"x", 0, "free _ZdlPv _ZdaPv"},
	{"xr", 0, "bzero _ZdlPvm _ZdaPvm"},
	{"xrr", 'r', "memcpy memmove mempcpy"},
	{"xrrr", 'r', "__memcpy_chk __memmove_chk"},
	{"xir", 'r', "memset"},
	{"xirr", 'r', "__memset_chk"},
	{"rir", 'r', "memchr memrchr"},
	{"rrrr", 'r', "memmem"},

	{"xrr", 0, "__aeabi_memcpy __aeabi_memcpy4 __aeabi_memcpy8 __aeabi_memmove __aeabi_memmove4 __aeabi_memmove8"},
	{"xri", 0, "__aeabi_memset __aeabi_memset4 __aeabi_memset8"},
	{"xr", 0, "__aeabi_memclr __aeabi_memclr4 __aeabi_memclr8"},

	// Texto
	{"r", 'l', "strlen"},
	{"rr", 'l', "strnlen strspn strcspn __strlen_chk"},
	{"r", 'r', "strdup"},
	{"rr", 'r', "strndup strpbrk"},
	{"xr", 'r', "strcpy strcat stpcpy"},
	{"xrr", 'r', "strncpy strncat __strcpy_chk __strcat_chk"},
	{"xrr", 'l', "strlcpy strlcat"},
	{"xrrr", 'r', "__strncpy_chk __strncat_chk"},
	{"ri", 'r', "strchr strrchr index rindex"},
	{"rir", 'r', "__strchr_chk __strrchr_chk"},
	{"rr", 'r', "strtok"},
	{"rrx", 'r', "strtok_r"},
	{"i", 'r', "strerror"},
	{"i", 'i', "toupper tolower isalnum isalpha isdigit isxdigit isspace isupper islower ispunct isprint iscntrl isgraph"},

	// Números
	{"s", 'i', "atoi"},
	{"s", 'l', "atol"},
	{"s", 'q', "atoll"},
	{"rxi", 'l', "strtol strtoul"},
	{"rxi", 'q', "strtoll strtoull strtoimax strtoumax"},
	{"s", 'd', "atof"},
	{"rx", 'd', "strtod"},
	{"rx", 'f', "strtof"},
	{"rx", 0, "strtold"}, // devolve 128 bits
	{"i", 'i', "abs htonl ntohl htons ntohs"},
	{"r", 'l', "labs"},
	{"q", 'q', "llabs"},
	{"d", 'd', "sin cos tan asin acos atan sinh cosh tanh asinh acosh atanh exp exp2 expm1 log log2 log10 log1p sqrt cbrt floor ceil " +
		"round trunc fabs rint nearbyint erf erfc tgamma lgamma"},
	{"f", 'f', "sinf cosf tanf asinf acosf atanf sinhf coshf tanhf expf exp2f expm1f logf log2f log10f log1pf sqrtf cbrtf floorf ceilf " +
		"roundf truncf fabsf rintf nearbyintf"},
	{"dd", 'd', "atan2 pow hypot fmod fmin fmax copysign remainder fdim nextafter"},
	{"ff", 'f', "atan2f powf hypotf fmodf fminf fmaxf copysignf"},
	{"ddd", 'd', "fma"},
	{"fff", 'f', "fmaf"},
	{"di", 'd', "ldexp scalbn"},
	{"fi", 'f', "ldexpf scalbnf"},
	{"dx", 'd', "frexp modf"},
	{"fx", 'f', "frexpf modff"},
	{"d", 'l', "lround lrint"},
	{"d", 'q', "llround llrint"},
	{"f", 'l', "lroundf lrintf"},
	{"f", 'q', "llroundf llrintf"},
	{"dxx", 0, "sincos"},
	{"fxx", 0, "sincosf"},
	{"xrrx", 0, "qsort"},
	{"xxrrx", 'r', "bsearch"},

	// Arquivos e saída
	{"i", 'i', "close dup fsync"},
	{"ii", 'i', "dup2 shutdown listen"},
	{"ixr", 'l', "read write"},
	{"ixrr", 'l', "pread pwrite recv send __read_chk"},
	{"ixrq", 'l', "pread64 pwrite64"},
	{"iri", 'l', "lseek"},
	{"iqi", 'q', "lseek64"},
	{"ix", 'i', "fstat fstat64 fstatfs"},
	{"x", 'i', "fclose fflush feof ferror fgetc getc closedir"},
	{"xrrx", 'l', "fread fwrite"},
	{"xri", 'i', "fseek"},
	{"x", 'l', "ftell"},
	{"s", 'i', "puts printf rmdir remove"},
	{"xs", 'i', "fprintf"},
	{"ss", 'i', "rename sscanf"},
	{"si", 'i', "mkdir chmod"},
	{"sx", 'i', "fputs"},
	{"xr", 'i', "munmap"},

	// Rede
	{"isx", 'i', "inet_pton"},
	{"ixxr", 'r', "inet_ntop"},
	{"s", 'r', "inet_addr"},

	// Threads, erros e encerramento
	{"", 'r', "pthread_self __errno"},
	{"", 'i', "sched_yield getgid getegid"},
	{"rx", 'i', "pthread_join"},
	{"r", 'i', "pthread_detach"},
	{"x", 'i', "pthread_mutex_lock pthread_mutex_trylock pthread_mutex_unlock pthread_mutex_destroy pthread_cond_signal " +
		"pthread_cond_broadcast pthread_cond_destroy pthread_rwlock_rdlock pthread_rwlock_wrlock pthread_rwlock_unlock " +
		"pthread_attr_init pthread_attr_destroy sem_wait sem_post __cxa_guard_acquire setjmp _setjmp"},
	{"xx", 'i', "pthread_mutex_init pthread_cond_init pthread_cond_wait pthread_once pthread_key_create"},
	{"i", 'r', "pthread_getspecific"},
	{"ix", 'i', "pthread_setspecific"},
	{"xi", 0, "longjmp _longjmp"},
	{"i", 0, "exit _exit"},
	{"xxx", 'i', "__cxa_atexit"},
	{"x", 0, "__cxa_finalize __cxa_guard_release __cxa_guard_abort"},
}

func init() {
	for _, p := range plainFuncs {
		for _, name := range strings.Fields(p.names) {
			if _, dup := funcs[name]; dup {
				panic("sotrace: função descrita duas vezes: " + name)
			}
			funcs[name] = funcSpec{kind: KindOther, args: p.args, ret: p.ret}
		}
	}
}
