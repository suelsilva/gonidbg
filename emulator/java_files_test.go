package emulator

import (
	"testing"

	"github.com/suelsilva/gonidbg/dvm"
)

// javaCalls calls the Java library of an emulator.
type javaCalls struct {
	t *testing.T
	e *Emulator
}

func (j javaCalls) args(args []any) *dvm.VaList {
	raw := make([]uint64, len(args))
	for i, a := range args {
		switch a := a.(type) {
		case int:
			raw[i] = uint64(a)
		case *dvm.Object:
			raw[i] = uint64(uint32(j.e.vm.Box(a)))
		default:
			raw[i] = uint64(uint32(j.e.vm.Box(dvm.NewBox(j.e.vm, a))))
		}
	}
	return dvm.NewVaList(j.e.vm, raw)
}

func (j javaCalls) call(recv any, sig string, args ...any) (r any, thrown string) {
	j.t.Helper()
	o, _ := recv.(*dvm.Object)
	ok := false
	reply := j.e.vm.Ask(func() { r, ok = j.e.vm.CallJava(o, sig, j.args(args)) })
	if reply.Thrown != nil {
		return nil, reply.Thrown.Class.Name
	}
	if !ok {
		j.t.Errorf("%s has no answer", sig)
	}
	if o, is := r.(*dvm.Object); is && o != nil {
		if s, is := o.Value.(string); is {
			return s, ""
		}
	}
	return r, ""
}

func (j javaCalls) make(class, sig string, args ...any) (o *dvm.Object, thrown string) {
	j.t.Helper()
	ok := false
	reply := j.e.vm.Ask(func() { o, ok = j.e.vm.NewJava(j.e.vm.ResolveClass(class), class+"-><init>"+sig, j.args(args)) })
	if reply.Thrown != nil {
		return nil, reply.Thrown.Class.Name
	}
	if !ok {
		j.t.Errorf("new %s%s has no answer", class, sig)
	}
	return o, ""
}

// What Java writes to a file, native code reads, and the other way round.
func TestJavaFilesAreTheGuests(t *testing.T) {
	e := newInterp(t)
	j := javaCalls{t, e}
	const S = "Ljava/lang/String;"
	const p = "/data/local/tmp/from-java.txt"
	expect := func(what string, got, want any) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %v, want %v", what, got, want)
		}
	}
	w, _ := j.make("java/io/FileWriter", "("+S+")V", p)
	j.call(w, "java/io/Writer->write("+S+")V", "olá\nsecond")
	j.call(w, "java/io/Writer->close()V")
	fd := e.kctx.FileOpen(p, 0)
	b := make([]byte, 100)
	n := e.kctx.FileRead(fd, b)
	expect("what native code reads", string(b[:max(n, 0)]), "olá\nsecond")
	e.kctx.FileClose(fd)

	fd = e.kctx.FileOpen(p, 0o2001) // append
	e.kctx.FileWrite(fd, []byte("\nthird"))
	e.kctx.FileClose(fd)
	f, _ := j.make("java/io/File", "("+S+")V", p)
	size, _ := j.call(f, "java/io/File->length()J")
	expect("length", size, int64(17))
	in, _ := j.make("java/io/FileInputStream", "(Ljava/io/File;)V", f)
	rd, _ := j.make("java/io/InputStreamReader", "(Ljava/io/InputStream;)V", in)
	br, _ := j.make("java/io/BufferedReader", "(Ljava/io/Reader;)V", rd)
	for _, want := range []string{"olá", "second", "third"} {
		line, _ := j.call(br, "java/io/BufferedReader->readLine()"+S)
		expect("line", line, want)
	}
	d, _ := j.call(in, "java/io/FileInputStream->getFD()Ljava/io/FileDescriptor;")
	if e.kctx.FileSeek(int(d.(*dvm.Object).Value.(interface{ Fd() int }).Fd()), 0, 1) != 17 {
		t.Error("the descriptor is not where the stream is")
	}
	j.call(br, "java/io/Reader->close()V")

	for _, x := range []struct {
		sig  string
		want any
	}{{"exists()Z", true}, {"isFile()Z", true}, {"isDirectory()Z", false}, {"canRead()Z", true}, {"delete()Z", true}, {"exists()Z", false}, {"delete()Z", false}} {
		got, _ := j.call(f, "java/io/File->"+x.sig)
		expect(x.sig, got, x.want)
	}
	_, thrown := j.make("java/io/FileInputStream", "(Ljava/io/File;)V", f)
	expect("opening what is gone", thrown, "java/io/FileNotFoundException")

	dir, _ := j.make("java/io/File", "("+S+")V", "/data/local/tmp/a/b/c")
	made, _ := j.call(dir, "java/io/File->mkdirs()Z")
	expect("mkdirs", made, true)
	child, _ := j.make("java/io/File", "(Ljava/io/File;"+S+")V", dir, "x.bin")
	j.call(child, "java/io/File->createNewFile()Z")
	list, _ := j.call(dir, "java/io/File->list()["+S)
	if l := list.(*dvm.Object).Value.([]*dvm.Object); len(l) != 1 || l[0].Value != "x.bin" {
		t.Errorf("list gives %v", l)
	}
	gone, _ := j.call(dir, "java/io/File->delete()Z")
	expect("deleting a directory that is not empty", gone, false)
}

// A direct buffer is memory that native code sees.
func TestJavaDirectBuffers(t *testing.T) {
	e := newInterp(t)
	j := javaCalls{t, e}
	const BB = "Ljava/nio/ByteBuffer;"
	r, _ := j.call(nil, "java/nio/ByteBuffer->allocateDirect(I)"+BB, 16)
	b := r.(*dvm.Object)
	db, ok := b.Value.(dvm.DirectBuffer)
	if !ok || db.Addr == 0 || db.Capacity != 16 {
		t.Fatalf("allocateDirect gives %v", b.Value)
	}
	j.call(b, "java/nio/ByteBuffer->putInt(I)"+BB, 0x01020304)
	got, _ := e.ReadBytes(db.Addr, 4)
	if string(got) != "\x01\x02\x03\x04" {
		t.Errorf("memory has %x", got)
	}
	_ = e.WriteBytes(db.Addr+4, []byte{0xff, 0xfe})
	if v, _ := j.call(b, "java/nio/ByteBuffer->getShort()S"); v != int16(-2) {
		t.Errorf("getShort gives %v", v)
	}
	s, _ := j.call(b, "java/nio/ByteBuffer->slice()"+BB)
	if sb := s.(*dvm.Object).Value.(dvm.DirectBuffer); sb.Addr != db.Addr+6 || sb.Capacity != 10 {
		t.Errorf("slice is %+v of %+v", sb, db)
	}
	// one that native code made
	o := e.vm.Deref(dvm.NewDirectByteBuffer(e.vm, db.Addr, 6))
	if v, _ := j.call(o, "java/nio/ByteBuffer->get(I)B", 3); v != int8(4) {
		t.Errorf("get gives %v", v)
	}
	if v, _ := j.call(o, "java/nio/Buffer->remaining()I"); v != int32(6) {
		t.Errorf("remaining gives %v", v)
	}
}
