package sotrace

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

var (
	straceLine = regexp.MustCompile(`^\[strace\] (\w+)\((.*)\) = (.*)$`)
	straceErr  = regexp.MustCompile(`\(-(\w+)\)`)
	straceStr  = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

var kernelKinds = map[string]Kind{
	"clock_gettime": KindTime, "gettimeofday": KindTime, "clock_getres": KindTime, "times": KindTime, "getrandom": KindRandom,
	"socket": KindNetwork, "connect": KindNetwork, "bind": KindNetwork, "sendto": KindNetwork, "recvfrom": KindNetwork,
	"getsockname": KindNetwork, "getsockopt": KindNetwork, "setsockopt": KindNetwork,
}

// onSyscallLine recebe cada chamada ao kernel, venha ela da libc ou da própria .so. O gonidbg escreve a linha depois
// de atender e antes de mudar os registradores: os parâmetros ainda estão neles, e o que foi devolvido, na memória.
func (t *Tracer) onSyscallLine(line string) {
	if t.hook == nil { // a libc do Android 14 se prepara sozinha, antes de a .so existir
		return
	}
	m := straceLine.FindStringSubmatch(line)
	if m == nil {
		t.log.add(KindKernel, line, "", t.lastCaller, StatusOK)
		return
	}
	name, args, res := m[1], m[2], m[3]
	direct := t.directSVC
	t.directSVC = false
	var a [6]uint64
	for i := range a {
		a[i] = t.hook.Reg(i) // em 32 bits, Arg leria os últimos da pilha
	}
	if t.is32() {
		if name, a = t.syscall32(name, a); name == "statfs" {
			path, _ := t.text(a[0])
			args = strconv.Quote(path)
		}
	}
	status, value := StatusOK, ""
	if e := straceErr.FindStringSubmatch(res); e != nil {
		status, value = StatusCheck, e[1]
		if e[1] == "ENOENT" || e[1] == "ENOSYS" {
			status = StatusMissing
		}
	} else if n, err := strconv.ParseInt(res, 0, 64); err == nil && n < 0 {
		status, value = StatusCheck, cmp.Or(socketErrors[-n], fmt.Sprintf("erro %d", -n))
	} else {
		value = t.kernelValue(name, a, uint64(n), res)
	}
	kind, label := KindKernel, name
	if k, ok := kernelKinds[name]; ok {
		kind, label = k, "kernel: "+name
	}
	fd := int32(a[0])
	switch path := straceStr.FindString(args); {
	case strings.HasPrefix(args, "fd="), name == "lseek": // o texto ali é o que foi escrito
		if file := t.files[fd]; file != "" {
			kind, label, args = KindFile, name, quote(file)+t.position(name, a)
		} else {
			args = fmt.Sprintf("fd %d", fd) + t.position(name, a)
		}
	case path != "":
		kind, label, args = KindFile, name, path
		if name == "openat" {
			if a[2]&3 != 0 { // O_WRONLY, O_RDWR
				args += ", para escrever"
			}
			if a[2]&0x40 != 0 { // O_CREAT
				args += ", criando"
			}
		}
	default:
		args = t.kernelArgs(name, a, args)
		if strings.HasPrefix(args, `"`) && name != "prctl" {
			kind = KindFile
		}
	}
	switch {
	case name == "openat" && status == StatusOK:
		if n, err := strconv.Atoi(res); err == nil {
			t.files[int32(n)], _ = strconv.Unquote(straceStr.FindString(args))
		}
	case (name == "dup" || name == "dup3" || name == "fcntl" && (a[1] == 0 || a[1] == 1030)) && status == StatusOK: // F_DUPFD
		if n, err := strconv.Atoi(res); err == nil && t.files[fd] != "" {
			t.files[int32(n)] = t.files[fd]
		}
	case name == "close":
		delete(t.files, fd)
	}
	if direct {
		args = strings.TrimPrefix(args+", direto, sem passar pela libc", ", ")
	}
	t.log.result(t.log.add(kind, label, args, t.lastCaller, status), value)
}

// position diz de onde uma leitura parte: sem isso, duas leituras de pontos diferentes parecem iguais.
func (t *Tracer) position(name string, a [6]uint64) string {
	switch name {
	case "pread64", "pwrite64":
		return fmt.Sprintf(", a partir de %d", int64(a[3]))
	case "lseek":
		return fmt.Sprintf(", %d a partir do %s", int64(a[1]), map[uint64]string{0: "começo", 1: "ponto atual", 2: "fim"}[a[2]])
	}
	return ""
}

// kernelArgs descreve os parâmetros das chamadas em que eles dizem algo; o resto fica como o gonidbg escreveu.
func (t *Tracer) kernelArgs(name string, a [6]uint64, raw string) string {
	switch name {
	case "renameat", "renameat2":
		from, _ := t.text(a[1])
		to, _ := t.text(a[3])
		return quote(from) + " para " + quote(to)
	case "fchmodat":
		path, _ := t.text(a[1])
		return fmt.Sprintf("%s, modo %o", quote(path), a[2]&0o7777)
	case "clock_gettime", "clock_getres":
		return fmt.Sprintf("relógio %d", int32(a[0]))
	case "uname", "sysinfo", "gettimeofday", "getcwd", "times":
		return ""
	case "getrandom":
		return fmt.Sprintf("%d bytes", a[1])
	case "prctl":
		if a[0] == 15 { // PR_SET_NAME
			s, _ := t.text(a[1])
			return "15, " + quote(s)
		}
		return fmt.Sprintf("%d, 0x%x", int32(a[0]), a[1])
	case "getdents64", "readv", "writev", "fstatfs", "fcntl", "ioctl", "ftruncate":
		s := fmt.Sprintf("fd %d", int32(a[0]))
		if f := t.files[int32(a[0])]; f != "" {
			s = quote(f)
		}
		switch name {
		case "ioctl", "fcntl":
			s += fmt.Sprintf(", 0x%x, 0x%x", a[1], a[2])
		case "ftruncate":
			s += fmt.Sprintf(", %d bytes", a[1])
		}
		return s
	case "connect", "bind", "sendto":
		addr, n := a[1], a[2]
		if name == "sendto" {
			addr, n = a[4], a[5]
		}
		s := fmt.Sprintf("fd %d, %s", int32(a[0]), t.sockaddr(addr, n))
		if name == "sendto" {
			s += ", " + t.bytes(a[1], a[2])
		}
		return s
	case "socket", "kill", "tkill", "tgkill", "ptrace":
		return fmt.Sprintf("%d, %d, %d", int32(a[0]), int32(a[1]), int32(a[2]))
	}
	return raw
}

// kernelValue lê o que o kernel devolveu, que quase sempre está na memória e não no número de retorno.
func (t *Tracer) kernelValue(name string, a [6]uint64, ret uint64, raw string) string {
	u64 := func(b []byte, off int) uint64 { return binary.LittleEndian.Uint64(b[off:]) }
	long := func(b []byte, i uint64) uint64 { return t.word(b[i*t.ptr:]) } // o campo i de uma estrutura só de longs
	switch name {
	case "read", "pread64", "recvfrom":
		return t.bytes(a[1], ret)
	case "write", "pwrite64":
		return "escreveu " + t.bytes(a[1], ret)
	case "readv", "writev":
		var out []string
		for i, left := uint64(0), ret; i < min(a[2], 64) && left > 0; i++ {
			b, ok := t.mem(a[1]+i*2*t.ptr, 2*t.ptr)
			if !ok {
				break
			}
			n := min(long(b, 1), left)
			left -= n
			out = append(out, t.bytes(long(b, 0), n))
		}
		return strings.Join(out, " + ")
	case "getrandom":
		return t.bytes(a[0], ret)
	case "readlinkat":
		return t.bytes(a[2], ret)
	case "getcwd":
		s, _ := t.text(a[0])
		return quote(s)
	case "clock_gettime", "clock_getres", "gettimeofday":
		p, unit := a[1], 9
		if name == "gettimeofday" {
			p, unit = a[0], 6
		}
		if b, ok := t.mem(p, 2*t.ptr); ok {
			return fmt.Sprintf("%d.%0*d s", t.signed(long(b, 0)), unit, long(b, 1))
		}
	case "uname":
		if b, ok := t.mem(a[0], 6*65); ok {
			var out []string
			for i := 0; i < 5; i++ {
				s, _, _ := strings.Cut(string(b[i*65:(i+1)*65]), "\x00")
				out = append(out, quote(s))
			}
			return strings.Join(out, " ")
		}
	case "sysinfo":
		if b, ok := t.mem(a[0], 14*t.ptr); ok {
			unit := uint64(1)
			if t.is32() { // a memória não cabe em 32 bits, e vem contada em unidades
				unit = uint64(binary.LittleEndian.Uint32(b[52:]))
			}
			return fmt.Sprintf("ligado há %d s, memória %d, livre %d, processos %d", long(b, 0), long(b, 4)*unit, long(b, 5)*unit,
				binary.LittleEndian.Uint16(b[10*t.ptr:]))
		}
	case "fstat", "newfstatat":
		p := a[1]
		if name == "newfstatat" {
			p = a[2]
		}
		if b, ok := t.mem(p, 56); ok { // até aqui, igual em 32 bits
			return fmt.Sprintf("modo %o, dono %d, %d bytes", binary.LittleEndian.Uint32(b[16:]), binary.LittleEndian.Uint32(b[24:]), u64(b, 48))
		}
	case "statfs", "fstatfs":
		if b, ok := t.mem(a[1], 48); ok && t.is32() {
			return fmt.Sprintf("tipo 0x%x, %d blocos de %d", long(b, 0), u64(b, 8), long(b, 1))
		} else if ok {
			return fmt.Sprintf("tipo 0x%x, %d blocos de %d", u64(b, 0), u64(b, 16), u64(b, 8))
		}
	case "getdents64":
		b, ok := t.mem(a[1], ret)
		var out []string
		for ok && len(b) >= 20 {
			n := int(binary.LittleEndian.Uint16(b[16:]))
			if n < 20 || n > len(b) {
				break
			}
			s, _, _ := strings.Cut(string(b[19:n]), "\x00")
			out, b = append(out, s), b[n:]
		}
		if len(out) == 0 {
			return "vazio"
		}
		return strings.Join(out, " ")
	case "prctl":
		if a[0] == 16 { // PR_GET_NAME
			s, _ := t.text(a[1])
			return quote(s)
		}
	case "sched_getaffinity":
		return t.bytes(a[2], ret)
	case "getsockname":
		if b, ok := t.mem(a[2], 4); ok {
			return t.sockaddr(a[1], uint64(binary.LittleEndian.Uint32(b)))
		}
	case "openat":
		return "abriu"
	case "faccessat":
		return "existe"
	}
	return raw
}

func (t *Tracer) sockaddr(p, n uint64) string {
	b, ok := t.mem(p, min(n, 128))
	if !ok || len(b) < 2 {
		return "sem endereço"
	}
	family := binary.LittleEndian.Uint16(b)
	switch {
	case family == 1:
		return "unix " + strconv.Quote(strings.TrimRight(string(b[2:]), "\x00"))
	case family == 2 && len(b) >= 8:
		ip, _ := netip.AddrFromSlice(b[4:8])
		return netip.AddrPortFrom(ip, binary.BigEndian.Uint16(b[2:])).String()
	case family == 10 && len(b) >= 24:
		ip, _ := netip.AddrFromSlice(b[8:24])
		return netip.AddrPortFrom(ip, binary.BigEndian.Uint16(b[2:])).String()
	}
	return fmt.Sprintf("família %d: %x", family, b[2:])
}

// socketErrors são os erros de rede que o gonidbg escreve só com o número.
var socketErrors = map[int64]string{
	88: "ENOTSOCK", 89: "EDESTADDRREQ", 90: "EMSGSIZE", 92: "ENOPROTOOPT", 93: "EPROTONOSUPPORT", 95: "EOPNOTSUPP", 97: "EAFNOSUPPORT",
	98: "EADDRINUSE", 99: "EADDRNOTAVAIL", 100: "ENETDOWN", 101: "ENETUNREACH", 104: "ECONNRESET", 106: "EISCONN", 107: "ENOTCONN",
	110: "ETIMEDOUT", 111: "ECONNREFUSED", 113: "EHOSTUNREACH", 115: "EINPROGRESS",
}
