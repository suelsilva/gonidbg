package sotrace

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// funcSpec descreve uma função conhecida. Em args, cada letra é um parâmetro:
// s texto, i número, x endereço ou opções, o texto que a função devolve ali, b bytes (o último i é o tamanho), r o que
// for (número, texto ou endereço), q número de 64 bits, f float, d double, _ ignorar. Ver operands.
type funcSpec struct {
	kind  Kind
	args  string
	ret   byte // s texto, i número, l long, q número de 64 bits, x endereço (0 = não achou), t data (struct tm), r o que for, f float, d double, 0 = não interessa
	watch bool
}

func (f funcSpec) known() bool { return f.kind != "" }

// funcs não limita o que é registrado: de função fora daqui aparecem os quatro primeiros registradores e o retorno.
// As comuns, que não dizem nada do aparelho, estão em plainFuncs.
var funcs = map[string]funcSpec{
	"__system_property_get":           {KindProp, "so", 'i', true},
	"__system_property_find":          {KindProp, "s", 'x', true},
	"__system_property_read":          {KindProp, "_oo", 'i', true},
	"__system_property_read_callback": {KindProp, "xxx", 0, true},
	"__system_property_foreach":       {KindProp, "xx", 'i', true},

	"open": {KindLibFile, "si", 'i', false}, "open64": {KindLibFile, "si", 'i', false}, "__open_2": {KindLibFile, "si", 'i', false},
	"openat": {KindLibFile, "isi", 'i', false}, "fopen": {KindLibFile, "ss", 'x', false}, "access": {KindLibFile, "si", 'i', false},
	"faccessat": {KindLibFile, "isi", 'i', false}, "stat": {KindLibFile, "s", 'i', false}, "stat64": {KindLibFile, "s", 'i', false},
	"lstat": {KindLibFile, "s", 'i', false}, "fstatat": {KindLibFile, "is", 'i', false}, "statfs": {KindLibFile, "s", 'i', false},
	"readlink": {KindLibFile, "s", 'i', false}, "realpath": {KindLibFile, "so", 'x', false}, "opendir": {KindLibFile, "s", 'x', false},
	"unlink": {KindLibFile, "s", 'i', false}, "fgets": {KindLibFile, "o", 'x', false},

	"time": {KindTime, "", 'l', false}, "gettimeofday": {KindTime, "", 'i', false}, "clock_gettime": {KindTime, "i", 'i', false},
	"clock": {KindTime, "", 'l', false}, "localtime": {KindTime, "", 't', false}, "localtime_r": {KindTime, "", 't', false},
	"gmtime": {KindTime, "", 't', false}, "gmtime_r": {KindTime, "", 't', false}, "usleep": {KindTime, "i", 0, false},
	"sleep": {KindTime, "i", 0, false}, "nanosleep": {KindTime, "", 0, false},

	"rand": {KindRandom, "", 'i', false}, "srand": {KindRandom, "i", 0, false}, "random": {KindRandom, "", 'i', false},
	"lrand48": {KindRandom, "", 'i', false}, "srand48": {KindRandom, "i", 0, false}, "arc4random": {KindRandom, "", 'i', false},
	"arc4random_buf": {KindRandom, "xi", 0, false}, "arc4random_uniform": {KindRandom, "i", 'i', false}, "getrandom": {KindRandom, "xi", 'i', false},

	"getauxval": {KindSystem, "i", 'x', true}, "uname": {KindSystem, "", 'i', false}, "sysconf": {KindSystem, "i", 'i', false},
	"sysinfo": {KindSystem, "", 'i', false}, "gethostname": {KindSystem, "o", 'i', false}, "getenv": {KindSystem, "s", 's', true},
	"getpid": {KindSystem, "", 'i', false}, "getppid": {KindSystem, "", 'i', false}, "gettid": {KindSystem, "", 'i', false},
	"getuid": {KindSystem, "", 'i', false}, "geteuid": {KindSystem, "", 'i', false}, "getpagesize": {KindSystem, "", 'i', false},
	"syscall": {KindSystem, "i", 'i', false},

	"dlopen": {KindLoader, "si", 'x', true}, "android_dlopen_ext": {KindLoader, "si", 'x', true}, "dlsym": {KindLoader, "xs", 'x', true},
	"dladdr": {KindLoader, "x", 'i', true}, "dlclose": {KindLoader, "x", 0, true}, "dlerror": {KindLoader, "", 's', true},
	"dl_iterate_phdr": {KindLoader, "x", 'i', true},

	"popen": {KindProcess, "ss", 'x', true}, "system": {KindProcess, "s", 'i', true}, "execve": {KindProcess, "s", 'i', true},
	"execv": {KindProcess, "s", 'i', true}, "fork": {KindProcess, "", 'i', true}, "ptrace": {KindProcess, "ii", 'i', true},
	"prctl": {KindProcess, "i", 'i', false}, "kill": {KindProcess, "ii", 'i', true}, "raise": {KindProcess, "i", 'i', true},
	"abort": {KindProcess, "", 0, true}, "sigaction": {KindProcess, "i", 'i', false}, "signal": {KindProcess, "i", 0, false},
	"pthread_create": {KindProcess, "", 'i', true}, "mprotect": {KindProcess, "xii", 'i', false}, "mmap": {KindProcess, "xiiii", 'x', false},

	"socket": {KindNetwork, "iii", 'i', true}, "connect": {KindNetwork, "i", 'i', true}, "getaddrinfo": {KindNetwork, "ss", 'i', true},
	"gethostbyname": {KindNetwork, "s", 'x', true}, "getifaddrs": {KindNetwork, "", 'i', true}, "ioctl": {KindNetwork, "ix", 'i', false},
	"if_nametoindex": {KindNetwork, "s", 'i', true},

	// Comparações mostram o que a .so está procurando.
	"strcmp": {KindCompare, "ss", 'i', false}, "strncmp": {KindCompare, "ssi", 'i', false}, "strcasecmp": {KindCompare, "ss", 'i', false},
	"strncasecmp": {KindCompare, "ssi", 'i', false}, "strstr": {KindCompare, "ss", 'x', false}, "strcasestr": {KindCompare, "ss", 'x', false},
	"memcmp": {KindCompare, "bbi", 'i', false},

	// O texto montado costuma ser o que entra na assinatura.
	"sprintf": {KindText, "os", 'i', false}, "snprintf": {KindText, "ois", 'i', false}, "vsprintf": {KindText, "os", 'i', false},
	"vsnprintf": {KindText, "ois", 'i', false}, "__vsprintf_chk": {KindText, "o__s", 'i', false}, "__vsnprintf_chk": {KindText, "oi__s", 'i', false},

	"__android_log_write": {KindOther, "iss", 0, false},
}

// cpuRegisters explica os registradores que dizem algo do aparelho.
var cpuRegisters = map[string]string{
	"midr_el1": "modelo do processador", "mpidr_el1": "núcleo em uso", "revidr_el1": "revisão do processador",
	"cntvct_el0": "relógio do processador", "cntpct_el0": "relógio do processador", "cntfrq_el0": "frequência do relógio",
	"ctr_el0": "tamanho das linhas de cache", "dczid_el0": "tamanho do bloco de DC ZVA",
	"id_aa64isar0_el1": "instruções disponíveis (AES, SHA...)", "id_aa64isar1_el1": "instruções disponíveis",
	"id_aa64pfr0_el1": "recursos do processador", "id_aa64pfr1_el1": "recursos do processador", "id_aa64mmfr0_el1": "recursos de memória",
}

// operands separa os parâmetros pelas letras de funcSpec. Em 64 bits, os reais têm registradores próprios, contados à
// parte. Em 32, vai tudo em palavras seguidas, e o que tem 64 bits usa duas, a primeira par.
func (t *Tracer) operands(spec string, a, d [8]uint64) (out [8]uint64) {
	ints, reals := 0, 0
	for i, c := range spec {
		switch {
		case t.is32() && (c == 'q' || c == 'd'):
			ints += ints & 1
			if ints+1 < len(a) {
				out[i] = a[ints] | a[ints+1]<<32
			}
			ints += 2
		case !t.is32() && (c == 'f' || c == 'd'):
			out[i] = d[reals]
			reals++
		case ints < len(a):
			out[i] = a[ints]
			ints++
		}
	}
	return out
}

func (t *Tracer) formatArgs(f funcSpec, a, d [8]uint64) string {
	var out []string
	a = t.operands(f.args, a, d)
	for i, c := range f.args {
		switch c {
		case 'f', 'd':
			out = append(out, formatReal(byte(c), a[i]))
		case 'q':
			out = append(out, t.wide(a[i]))
		case 's':
			if s, ok := t.text(a[i]); ok {
				out = append(out, quote(s))
			} else {
				out = append(out, fmt.Sprintf("0x%x", a[i]))
			}
		case 'i':
			out = append(out, fmt.Sprint(int32(a[i])))
		case 'x':
			out = append(out, fmt.Sprintf("0x%x", a[i]))
		case 'r':
			out = append(out, t.raw(a[i]))
		case 'n':
			out = append(out, t.sensorName(a[i]))
		case 'b':
			out = append(out, t.bytes(a[i], a[strings.LastIndexByte(f.args, 'i')]))
		}
	}
	return strings.Join(out, ", ")
}

// rawArgs mostra os registradores de uma função que não se conhece: os que ela não usa trazem sobras.
func (t *Tracer) rawArgs(a [8]uint64) string {
	out := make([]string, 4)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d=%s", map[bool]string{true: "r", false: "x"}[t.is32()], i, t.raw(a[i]))
	}
	return strings.Join(out, ", ")
}

// formatReal mostra o conteúdo de um registrador de ponto flutuante.
func formatReal(kind byte, bits uint64) string {
	if kind == 'f' {
		return fmt.Sprint(math.Float32frombits(uint32(bits)))
	}
	return fmt.Sprint(math.Float64frombits(bits))
}

// GuessReal é formatReal quando não se sabe o tipo. Escrever um float zera a metade de cima do registrador. ok diz se o
// número tem cara de real de verdade: esses registradores também servem para copiar memória.
func GuessReal(bits uint64) (s string, ok bool) {
	kind, v := byte('d'), math.Float64frombits(bits)
	if bits>>32 == 0 {
		kind, v = 'f', float64(math.Float32frombits(uint32(bits)))
	}
	size := math.Abs(v)
	return formatReal(kind, bits), size >= 1e-9 && size <= 1e15
}

// guessReals mostra os registradores de ponto flutuante que a .so mudou antes de chamar uma função desconhecida: devem ser
// parâmetros.
func (t *Tracer) guessReals(d [8]uint64) string {
	last := -1
	for i, v := range d {
		if _, ok := GuessReal(v); ok && v != t.lastD[i] {
			last = i
		}
	}
	s := ""
	for i := range last + 1 {
		v, _ := GuessReal(d[i])
		s += fmt.Sprintf(", d%d=%s", i, v)
	}
	return s
}

// wide é raw para um número de 64 bits, que em 32 não pode ser um endereço.
func (t *Tracer) wide(v uint64) string {
	if t.is32() {
		return fmt.Sprint(int64(v))
	}
	return t.raw(v)
}

func (t *Tracer) raw(v uint64) string {
	if n := t.signed(v); n > -1<<16 && n < 1<<16 {
		return fmt.Sprint(n)
	}
	if s, ok := t.text(v); ok && s != "" {
		return quote(s)
	}
	return fmt.Sprintf("0x%x", v)
}

// formatResult devolve o resultado em texto e se a pergunta teve resposta.
func (t *Tracer) formatResult(f funcSpec, a [8]uint64, ret, d0 uint64) (string, Status) {
	var out []string
	switch f.ret {
	case 'f', 'd':
		out = append(out, formatReal(f.ret, d0))
	case 's':
		if s, ok := t.text(ret); ok {
			out = append(out, quote(s))
		} else {
			out = append(out, "nada")
		}
	case 'i':
		out = append(out, fmt.Sprint(int32(ret)))
	case 'l':
		out = append(out, fmt.Sprint(t.signed(ret)))
	case 'q':
		if t.is32() {
			ret = d0
		}
		out = append(out, fmt.Sprint(int64(ret)))
	case 'r':
		out = append(out, t.raw(ret))
	case 't':
		if b, ok := t.mem(ret, 24); ok {
			var tm [6]int32
			for i := range tm {
				tm[i] = int32(binary.LittleEndian.Uint32(b[i*4:]))
			}
			out = append(out, fmt.Sprintf("%04d-%02d-%02d %02d:%02d:%02d", tm[5]+1900, tm[4]+1, tm[3], tm[2], tm[1], tm[0]))
		}
	case 'n':
		out = append(out, t.sensorName(ret))
	case 'e':
		out = append(out, t.events(a[1], t.signed(ret)))
	case 'x':
		if ret == 0 {
			out = append(out, "nada")
		} else if f.kind == KindSystem {
			out = append(out, fmt.Sprintf("0x%x", ret))
		} else {
			out = append(out, "achou")
		}
	}
	empty := true
	for i, c := range f.args {
		if c == 'c' {
			out = append(out, t.letters(a[i]))
		}
		if c != 'o' {
			continue
		}
		if s, ok := t.text(a[i]); ok && ret != 0 {
			out, empty = append(out, quote(s)), false
		}
	}
	text, writes := strings.Join(out, " "), strings.Contains(f.args, "o")
	nothing := f.ret == 'x' && ret == 0 || f.ret == 'i' && int32(ret) < 0
	switch {
	case f.kind == KindProp && (writes && empty || nothing), f.kind == KindLoader && nothing:
		return text, StatusMissing
	case f.kind == KindLibFile && nothing && !writes, f.kind == KindSystem && nothing:
		return text, StatusCheck
	}
	return text, StatusOK
}

// text lê um texto da memória da .so, se houver um de verdade ali.
func (t *Tracer) text(p uint64) (string, bool) {
	if p == 0 {
		return "", false
	}
	s, err := t.e.ReadCStr(p)
	return s, err == nil && isText(s)
}

func isText(s string) bool {
	for _, r := range s {
		if !unicode.IsPrint(r) && !unicode.IsSpace(r) {
			return false
		}
	}
	return utf8.ValidString(s)
}

func quote(s string) string {
	if r := []rune(s); len(r) > maxValue {
		return fmt.Sprintf("%q", string(r[:maxValue])+"...") + fingerprint([]byte(s))
	}
	return fmt.Sprintf("%q", s)
}

// fingerprint acompanha um valor cortado, para que uma diferença na parte que não aparece não passe por igualdade.
func fingerprint(b []byte) string {
	return fmt.Sprintf(" [ao todo %d bytes, sha256 %x]", len(b), sha256.Sum256(b))
}
