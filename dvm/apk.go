package dvm

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf16"
)

// App is what the VM knows about the app the library belongs to. LoadDexFile
// fills it in from an APK.
type App struct {
	PackageName string
	VersionName string
	VersionCode int32
	MinSDK      int32
	TargetSDK   int32
	Debuggable  bool
	// Label is the name that people see, if the manifest has it as a text; of one that is in
	// the resources, LabelRes. Without an APK, it is for the host to set.
	Label       string
	LabelRes    uint32
	ClassName   string   // of its Application, "" if it has none of its own
	manifest    bool     // it was read
	Signatures  [][]byte // DER certificates, one per signer
	APKPath     string   // on the host; "" if there is none
	InstallPath string   // /data/app/..., instead of the one that InstallDir makes up
	api         int      // of the Android it runs on
	salt        string   // another gives another InstallDir
	// Permissions are those that it asks for, and Queries the packages that it says it needs
	// to see: "*" if it is all that can be opened (an <intent> of MAIN).
	Permissions []string
	Queries     []string
	Err         error // why the manifest or the certificates could not be read
}

// App returns the app's description, which the host may change.
func (vm *VM) App() *App { return &vm.app }

// DataDir is where the application keeps its files.
func (a *App) DataDir() string {
	if a.api >= 24 {
		return "/data/user/0/" + a.PackageName
	}
	return "/data/data/" + a.PackageName
}

// InstallDir is where the APK and the libraries are. Since Android 8 there is something
// random in it, for each time it is installed: here it is made of the name of the
// package, unless InstallPath says otherwise.
func (a *App) InstallDir() string {
	random := func(what string) string {
		h := sha256.Sum256([]byte(a.salt + what + a.PackageName))
		return base64.URLEncoding.EncodeToString(h[:16])
	}
	switch {
	case a.InstallPath != "":
		return a.InstallPath
	case a.api >= 30:
		return "/data/app/~~" + random("directory of ") + "/" + a.PackageName + "-" + random("")
	case a.api >= 26:
		return "/data/app/" + a.PackageName + "-" + random("")
	}
	return "/data/app/" + a.PackageName + "-1"
}

// ReadAPK returns a file of the APK, such as "lib/arm64-v8a/libx.so". It is an
// os.ErrNotExist error if there is no APK or no such file.
func (vm *VM) ReadAPK(name string) ([]byte, error) {
	if vm.app.APKPath == "" {
		return nil, fmt.Errorf("apk: %s: no APK was loaded: %w", name, os.ErrNotExist)
	}
	z, err := zip.OpenReader(vm.app.APKPath)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	return readZip(&z.Reader, name)
}

// OpenAsset is AssetManager.open.
func (vm *VM) OpenAsset(name string) ([]byte, error) { return vm.ReadAPK("assets/" + name) }

// ListAssets lists the files in an asset directory, as AAssetManager_openDir does:
// without the directories.
func (vm *VM) ListAssets(dir string) ([]string, error) {
	z, err := zip.OpenReader(vm.app.APKPath)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	prefix := "assets/"
	if dir != "" {
		prefix += strings.Trim(dir, "/") + "/"
	}
	var names []string
	for _, f := range z.File {
		if name, ok := strings.CutPrefix(f.Name, prefix); ok && name != "" && !strings.Contains(name, "/") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

func readZip(z *zip.Reader, name string) ([]byte, error) {
	f, err := z.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// loadApp reads the manifest and the certificates of an APK. A plain zip of DEX
// files, without a manifest, leaves the description as it is. So does one that
// cannot be read, which App().Err then tells: the classes may still be of use.
func (vm *VM) loadApp(apk []byte, z *zip.Reader) {
	raw, err := readZip(z, "AndroidManifest.xml")
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var app App
	if err == nil {
		app, err = parseManifest(raw)
	}
	if err != nil {
		vm.app.Err = fmt.Errorf("AndroidManifest.xml: %w", err)
		return
	}
	if app.Signatures, err = apkCertificates(apk, z); err != nil {
		app.Err = fmt.Errorf("apk signature: %w", err)
	}
	vm.app, vm.resources = app, nil
}

var errTruncated = errors.New("truncated")

// reader is a bounds-checked little-endian cursor. After the first short read
// every other yields zero and err is set.
type reader struct {
	b   []byte
	err error
}

func (r *reader) take(n int) []byte {
	if r.err != nil || n < 0 || n > len(r.b) {
		r.err = errTruncated
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) u32() uint32 {
	if b := r.take(4); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

func (r *reader) u16() uint16 {
	if b := r.take(2); b != nil {
		return binary.LittleEndian.Uint16(b)
	}
	return 0
}

// chunk is a block preceded by its 32-bit length.
func (r *reader) chunk() []byte { return r.take(int(r.u32())) }

// Resources that identify manifest attributes whatever they are called.
const (
	attrLabel       = 0x01010001
	attrName        = 0x01010003
	attrDebuggable  = 0x0101000f
	attrMinSDK      = 0x0101020c
	attrVersionCode = 0x0101021b
	attrVersionName = 0x0101021c
	attrTargetSDK   = 0x01010270
)

// parseManifest reads the binary XML of a compiled manifest.
func parseManifest(raw []byte) (App, error) {
	var app App
	r := &reader{b: raw}
	if r.u32() != 0x00080003 {
		return app, errors.New("not binary XML")
	}
	r.u32()          // file size
	queries := false // in that element
	var names []string
	var ids []uint32
	text := func(i uint32) string {
		if int(i) < len(names) {
			return names[i]
		}
		return ""
	}
	for len(r.b) >= 8 && r.err == nil {
		head := &reader{b: r.b}
		kind, _, size := head.u16(), head.u16(), head.u32()
		if size < 8 {
			return app, errTruncated
		}
		body := r.take(int(size))
		if r.err != nil {
			break
		}
		switch kind {
		case 0x0001:
			var err error
			if names, err = parseStringPool(body); err != nil {
				return app, err
			}
		case 0x0180:
			for c := (&reader{b: body[8:]}); len(c.b) >= 4; {
				ids = append(ids, c.u32())
			}
		case 0x0103: // the end of one
			e := &reader{b: body}
			e.take(20) // and the namespace
			if text(e.u32()) == "queries" {
				queries = false
			}
		case 0x0102: // start of an element
			e := &reader{b: body}
			e.take(16) // chunk header, line, comment
			at := len(e.b)
			e.u32() // namespace
			element := text(e.u32())
			queries = queries || element == "queries"
			start, width, count := int(e.u16()), int(e.u16()), int(e.u16())
			e.take(start - (at - len(e.b)))
			for range count {
				a := &reader{b: e.take(width)}
				if e.err != nil {
					return app, e.err
				}
				a.u32()
				name, rawValue := a.u32(), a.u32()
				a.take(3)
				var typ byte
				if t := a.take(1); t != nil {
					typ = t[0]
				}
				data := a.u32()
				if a.err != nil {
					return app, a.err
				}
				str := text(rawValue)
				if typ == 3 {
					str = text(data)
				}
				id := uint32(0)
				if int(name) < len(ids) {
					id = ids[name]
				}
				switch {
				case element == "manifest" && id == 0 && text(name) == "package":
					app.PackageName = str
				case element == "uses-permission" && id == attrName:
					app.Permissions = append(app.Permissions, str)
				case queries && element == "package" && id == attrName:
					app.Queries = append(app.Queries, str)
				case queries && element == "action" && id == attrName && str == "android.intent.action.MAIN":
					app.Queries = append(app.Queries, "*")
				case element == "manifest" && id == attrVersionCode:
					app.VersionCode = int32(data)
				case element == "manifest" && id == attrVersionName:
					app.VersionName = str
				case element == "uses-sdk" && id == attrMinSDK:
					app.MinSDK = int32(data)
				case element == "uses-sdk" && id == attrTargetSDK:
					app.TargetSDK = int32(data)
				case element == "application" && id == attrLabel && typ == 1:
					app.LabelRes = data
				case element == "application" && id == attrLabel:
					app.Label = str
				case element == "application" && id == attrName:
					app.ClassName = str
				case element == "application" && id == attrDebuggable:
					app.Debuggable = data != 0
				}
			}
		}
	}
	if r.err == nil && app.PackageName == "" {
		return app, errors.New("no package name")
	}
	if name := app.ClassName; strings.HasPrefix(name, ".") {
		app.ClassName = app.PackageName + name
	} else if name != "" && !strings.Contains(name, ".") {
		app.ClassName = app.PackageName + "." + name
	}
	app.manifest = r.err == nil
	return app, r.err
}

func parseStringPool(b []byte) ([]string, error) {
	r := &reader{b: b}
	r.take(8)
	count := int(r.u32())
	r.u32() // styles
	utf8Flag := r.u32()&0x100 != 0
	start := int(r.u32())
	r.u32()
	if r.err != nil || start > len(b) || count > len(b)/4 {
		return nil, errTruncated
	}
	length8 := func(s *reader) int {
		n := 0
		if x := s.take(1); x != nil {
			if n = int(x[0]); n&0x80 != 0 {
				if y := s.take(1); y != nil {
					n = n&0x7f<<8 | int(y[0])
				}
			}
		}
		return n
	}
	out := make([]string, count)
	for i := range out {
		off := int(r.u32())
		if r.err != nil || off > len(b)-start {
			return nil, errTruncated
		}
		s := &reader{b: b[start+off:]}
		if utf8Flag {
			length8(s) // in UTF-16 units
			out[i] = DecodeMUTF8(s.take(length8(s)))
		} else {
			n := int(s.u16())
			if n&0x8000 != 0 {
				n = n&0x7fff<<16 | int(s.u16())
			}
			u := make([]uint16, 0, min(n, len(s.b)/2))
			for range min(n, len(s.b)/2) {
				u = append(u, s.u16())
			}
			out[i] = string(utf16.Decode(u))
		}
		if s.err != nil {
			return nil, s.err
		}
	}
	return out, nil
}

// apkCertificates returns the first certificate of every signer: of the newest
// signature scheme in the file, as a device that knows them all does.
func apkCertificates(apk []byte, z *zip.Reader) ([][]byte, error) {
	blocks, err := signingBlocks(apk)
	if err != nil {
		return nil, err
	}
	for _, id := range []uint32{0xf05368c0, 0x7109871a} { // v3, v2
		block, ok := blocks[id]
		if !ok {
			continue
		}
		var certs [][]byte
		signers := &reader{b: (&reader{b: block}).chunk()}
		for len(signers.b) > 0 && signers.err == nil {
			signed := &reader{b: (&reader{b: signers.chunk()}).chunk()}
			signed.chunk() // digests
			list := &reader{b: signed.chunk()}
			cert := list.chunk()
			if signers.err != nil || signed.err != nil || list.err != nil {
				return nil, errTruncated
			}
			certs = append(certs, bytes.Clone(cert))
		}
		return certs, signers.err
	}
	var certs [][]byte
	for _, f := range z.File {
		name := strings.ToUpper(f.Name)
		if !strings.HasPrefix(name, "META-INF/") || strings.Count(name, "/") != 1 {
			continue
		}
		switch name[strings.LastIndexByte(name, '.')+1:] {
		case "RSA", "DSA", "EC":
			raw, err := readZip(z, f.Name)
			if err != nil {
				return nil, err
			}
			cert, err := pkcs7Certificate(raw)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f.Name, err)
			}
			certs = append(certs, cert)
		}
	}
	return certs, nil
}

// signingBlocks reads the APK Signing Block, which sits right before the zip's
// central directory.
func signingBlocks(apk []byte) (map[uint32][]byte, error) {
	end := bytes.LastIndex(apk, []byte("PK\x05\x06"))
	if end < 0 || len(apk)-end < 22 {
		return nil, errTruncated
	}
	dir := int(binary.LittleEndian.Uint32(apk[end+16:]))
	if dir < 32 || dir > end || string(apk[dir-16:dir]) != "APK Sig Block 42" {
		return nil, nil
	}
	size := binary.LittleEndian.Uint64(apk[dir-24:])
	if size < 24 || size > uint64(dir)-8 {
		return nil, errTruncated
	}
	pairs := apk[dir-int(size) : dir-24]
	out := map[uint32][]byte{}
	for len(pairs) >= 12 {
		n := binary.LittleEndian.Uint64(pairs)
		if n < 4 || n > uint64(len(pairs)-8) {
			return nil, errTruncated
		}
		out[binary.LittleEndian.Uint32(pairs[8:])] = bytes.Clone(pairs[12 : 8+n])
		pairs = pairs[8+n:]
	}
	return out, nil
}

// pkcs7Certificate returns the first certificate of a JAR signature file.
func pkcs7Certificate(raw []byte) ([]byte, error) {
	if all := pkcs7Certificates(raw); len(all) > 0 {
		return all[0], nil
	}
	return nil, errors.New("no certificate")
}
