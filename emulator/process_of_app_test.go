package emulator

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
)

// The process, the user and the directory of the application are of the unit, and Java,
// the system calls and the files of /proc say the same of them.
func TestProcessOfAnOwner(t *testing.T) {
	d, err := KnownDevice("moto-g84")
	if err != nil {
		t.Fatal(err)
	}
	type process struct {
		pid, parent, uid int
		dir              string
		installed        int64
		updated          int64
	}
	of := func(unit string, at time.Time, mod func(*Config)) process {
		t.Helper()
		c := Config{Device: d, Unit: unit, ProcessName: "com.example.app", Epoch: at.Unix()}
		if mod != nil {
			mod(&c)
		}
		e, err := New(c)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		vm := e.VM()
		call := func(o *dvm.Object, sig string, args ...uint64) any {
			t.Helper()
			v, ok := vm.CallJava(o, sig, dvm.NewVaList(vm, args))
			if !ok {
				t.Fatalf("%s is not answered", sig)
			}
			return v
		}
		p := process{pid: e.kctx.Pid, parent: e.kctx.ParentPid, uid: int(e.kctx.User()), dir: vm.App().InstallDir()}
		if v, w := call(nil, "android/os/Process->myPid()I"), call(nil, "android/os/Process->myUid()I"); v != int32(p.pid) || w != int32(p.uid) {
			t.Errorf("Java says %v and %v, not %+v", v, w, p)
		}
		status, _ := e.fs.Read("/proc/self/status")
		for _, line := range []string{fmt.Sprintf("Pid:\t%d\n", p.pid), fmt.Sprintf("PPid:\t%d\n", p.parent), fmt.Sprintf("Uid:\t%d\t%[1]d\t%[1]d\t%[1]d\n", p.uid), fmt.Sprintf(" %d %d ", 20000+p.uid-10000, 50000+p.uid-10000)} {
			if !strings.Contains(string(status), line) {
				t.Errorf("%q is not in %s", line, status)
			}
		}
		if at, err := e.CallSymbol("getpid"); err != nil || int(int32(at)) != p.pid {
			t.Errorf("getpid = %d, %v", at, err)
		}
		if at, err := e.CallSymbol("getuid"); err != nil || int(at) != p.uid {
			t.Errorf("getuid = %d, %v", at, err)
		}
		if at, err := e.CallSymbol("getppid"); err != nil || int(at) != p.parent {
			t.Errorf("getppid = %d, %v", at, err)
		}
		if se, want := e.seContext(), fmt.Sprintf(":s0:c%d,c%d,c512,c768", (p.uid-10000)&0xff, 256+(p.uid-10000)>>8); !strings.HasSuffix(se, want) {
			t.Errorf("%s does not end in %s", se, want)
		}
		pm := call(vm.Application(), "android/content/Context->getPackageManager()Landroid/content/pm/PackageManager;").(*dvm.Object)
		info := call(pm, "android/content/pm/PackageManager->getPackageInfo(Ljava/lang/String;I)Landroid/content/pm/PackageInfo;", uint64(uint32(dvm.NewString(vm, "com.example.app"))), 0).(*dvm.Object)
		field := func(name string) int64 {
			v, ok := vm.JavaField(info, "android/content/pm/PackageInfo->"+name+":J")
			if !ok {
				if unit != "" {
					t.Errorf("%s is not answered", name)
				}
				return 0
			}
			return v.(int64)
		}
		p.installed, p.updated = field("firstInstallTime"), field("lastUpdateTime")
		if unit != "" && (p.installed <= 0 || p.updated < p.installed || p.updated > at.UnixMilli()) {
			t.Errorf("installed at %d, updated at %d", p.installed, p.updated)
		}
		return p
	}

	at := time.Date(2027, 1, 4, 18, 0, 0, 0, time.UTC)
	one := of("account 1", at, nil)
	if again := of("account 1", at, nil); again != one {
		t.Errorf("at the same time: %+v and %+v", one, again)
	}
	later := of("account 1", at.Add(time.Minute), nil) // opened again
	if later.pid == one.pid || later.parent != one.parent || later.uid != one.uid || later.dir != one.dir || later.installed != one.installed {
		t.Errorf("a minute later: %+v and %+v", one, later)
	}
	month := of("account 1", at.AddDate(0, 0, 30), nil) // updated, and the phone started again
	if month.uid != one.uid || month.installed != one.installed || month.updated <= one.updated || month.dir == one.dir || month.parent == one.parent {
		t.Errorf("a month later: %+v and %+v", one, month)
	}
	pids, uids, dirs := map[int]bool{}, map[int]bool{}, map[string]bool{}
	for i := range 60 {
		p := of(fmt.Sprint("account ", i), at, nil)
		if p.pid < 3000 || p.pid >= 32768 || p.parent < 700 || p.parent >= 1600 || p.uid < 10100 || p.uid >= 10520 {
			t.Errorf("%+v", p)
		}
		pids[p.pid], uids[p.uid], dirs[p.dir] = true, true, true
	}
	if len(pids) < 58 || len(uids) < 45 || len(dirs) != 60 {
		t.Errorf("of 60: %d processes, %d users, %d directories", len(pids), len(uids), len(dirs))
	}
	if p := of("account 1", at, func(c *Config) { c.Pid = 4321 }); p.pid != 4321 {
		t.Errorf("with a pid of its own: %+v", p)
	}
	if p := of("", at, nil); p.pid != defaultPid || p.parent != zygotePid || p.uid != 10000 {
		t.Errorf("without a unit it is as it was: %+v", p)
	}
}

// The table of CONTAS.md is what comes out.
func TestProcessOfTheDocument(t *testing.T) {
	b, err := os.ReadFile("../CONTAS.md")
	if err != nil {
		t.Fatal(err)
	}
	d, err := KnownDevice("moto-g84")
	if err != nil {
		t.Fatal(err)
	}
	brazil := time.FixedZone("", -3*3600)
	for _, at := range []time.Time{time.Date(2027, 1, 4, 15, 0, 0, 0, brazil), time.Date(2027, 1, 4, 15, 1, 0, 0, brazil), time.Date(2027, 1, 12, 15, 0, 0, 0, brazil), time.Date(2027, 2, 20, 15, 0, 0, 0, brazil)} {
		e, err := New(Config{Device: d, Unit: "0b9d1c52-6f0e-4a57-9c3e-000000000001", ProcessName: "com.exemplo.app", Epoch: at.Unix()})
		if err != nil {
			t.Fatal(err)
		}
		self := e.Owner().Self
		for _, s := range []string{fmt.Sprintf("| %s | %d | %d | %d | %s |\n", at.Format("02/01, 15:04"), e.kctx.Pid, e.kctx.ParentPid, e.kctx.User(), self.Updated.In(brazil).Format("02/01/2006")),
			"instalada em " + self.Installed.In(brazil).Format("02/01/2006")} {
			if !strings.Contains(string(b), s) {
				t.Errorf("%q is not there", s)
			}
		}
		e.Close()
	}
}
