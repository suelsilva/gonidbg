package arm64

import "strings"

// Features is what a processor has beyond the first ARMv8, and that too: the words of
// AT_HWCAP and, above it, of AT_HWCAP2, with Linux's own numbers.
type Features uint64

const (
	HasFP Features = 1 << iota
	HasASIMD
	HasEVTSTRM
	HasAES
	HasPMULL
	HasSHA1
	HasSHA2
	HasCRC32
	HasATOMICS
	HasFPHP
	HasASIMDHP
	HasCPUID
	HasASIMDRDM
	HasJSCVT
	HasFCMA
	HasLRCPC
	HasDCPOP
	HasSHA3
	HasSM3
	HasSM4
	HasASIMDDP
	HasSHA512
	hasSVE // not here, as the other names in lower case
	HasASIMDFHM
	HasDIT
	HasUSCAT
	HasILRCPC
	HasFLAGM
	HasSSBS
	HasSB
	HasPACA
	HasPACG
	HasDCPODP
)

const (
	HasFLAGM2 Features = 1 << (32 + 7)
	HasFRINT  Features = 1 << (32 + 8)
	HasI8MM   Features = 1 << (32 + 13)
	HasBF16   Features = 1 << (32 + 14)
	HasDGH    Features = 1 << (32 + 15) // a hint, which does nothing
	HasRNG    Features = 1 << (32 + 16)
	HasBTI    Features = 1 << (32 + 17)
	HasECV    Features = 1 << (32 + 19)
	HasAFP    Features = 1 << (32 + 20) // the bits of FPCR are kept, and change nothing
	HasRPRES  Features = 1 << (32 + 21) // which counts only with FPCR.AH
	HasWFXT   Features = 1 << (32 + 31)
)

const (
	// BaseFeatures are those that every CPU here has: a Cortex-A72's.
	BaseFeatures = HasFP | HasASIMD | HasEVTSTRM | HasAES | HasPMULL | HasSHA1 | HasSHA2 | HasCRC32
	// AllFeatures are those there are instructions for.
	AllFeatures = (HasDCPODP<<1-1)&^hasSVE | HasFLAGM2 | HasFRINT | HasI8MM | HasBF16 | HasDGH | HasRNG | HasBTI |
		HasECV | HasAFP | HasRPRES | HasWFXT
)

// featureNames has the names of /proc/cpuinfo, by bit.
var featureNames = [64]string{
	"fp", "asimd", "evtstrm", "aes", "pmull", "sha1", "sha2", "crc32", "atomics", "fphp", "asimdhp", "cpuid",
	"asimdrdm", "jscvt", "fcma", "lrcpc", "dcpop", "sha3", "sm3", "sm4", "asimddp", "sha512", "sve", "asimdfhm",
	"dit", "uscat", "ilrcpc", "flagm", "ssbs", "sb", "paca", "pacg", "dcpodp",
	39: "flagm2", 40: "frint", 45: "i8mm", 46: "bf16", 47: "dgh", 48: "rng", 49: "bti", 51: "ecv", 52: "afp", 53: "rpres", 63: "wfxt",
}

// ParseFeatures reads a list as that of /proc/cpuinfo. What there is no instruction for
// is left out.
func ParseFeatures(list string) Features {
	var f Features
	for _, name := range strings.Fields(list) {
		for bit, n := range featureNames {
			if n == name {
				f |= 1 << bit
			}
		}
	}
	return f & AllFeatures
}

func (f Features) String() string {
	var names []string
	for bit, n := range featureNames {
		if f>>bit&1 != 0 {
			names = append(names, n)
		}
	}
	return strings.Join(names, " ")
}

// HWCap gives the two words of the auxiliary vector.
func (f Features) HWCap() (hwcap, hwcap2 uint64) { return uint64(uint32(f)), uint64(f >> 32) }

// SetFeatures says which instructions there are. Those of BaseFeatures always are. It is
// to be called before the first instruction runs.
func (c *CPU) SetFeatures(f Features) { c.features = f&AllFeatures | BaseFeatures }

// idRegister is what a program reads in one of the identification registers, which
// Linux gives to processors with "cpuid": only the fields it lets programs see, and the
// others as if nothing was there.
func (c *CPU) idRegister(reg uint32) (uint64, bool) {
	if reg&^uint32(7<<3|7) != sysreg(3, 0, 0, 0, 0) {
		return 0, false
	}
	var v uint64
	field := func(at uint, value uint64, f Features) {
		if c.features&f == f {
			v = v&^(0xf<<at) | value<<at
		}
	}
	switch reg {
	case regMIDR:
		return c.MIDR, true
	case regMPIDR:
		return 1 << 31, true
	case regIDAA64ISAR0:
		field(4, 1, HasAES)
		field(4, 2, HasPMULL)
		field(8, 1, HasSHA1)
		field(12, 1, HasSHA2)
		field(12, 2, HasSHA512)
		field(16, 1, HasCRC32)
		field(20, 2, HasATOMICS)
		field(28, 1, HasASIMDRDM)
		field(32, 1, HasSHA3)
		field(36, 1, HasSM3)
		field(40, 1, HasSM4)
		field(44, 1, HasASIMDDP)
		field(48, 1, HasASIMDFHM)
		field(52, 1, HasFLAGM)
		field(52, 2, HasFLAGM2)
		field(60, 1, HasRNG)
	case regIDAA64ISAR1:
		field(0, 1, HasDCPOP)
		field(0, 2, HasDCPODP)
		field(4, 5, HasPACA) // a failed authentication is a fault
		field(12, 1, HasJSCVT)
		field(16, 1, HasFCMA)
		field(20, 1, HasLRCPC)
		field(20, 2, HasILRCPC)
		field(24, 1, HasPACG)
		field(32, 1, HasFRINT)
		field(36, 1, HasSB)
		field(44, 1, HasBF16)
		field(48, 1, HasDGH)
		field(52, 1, HasI8MM)
	case regIDAA64PFR0:
		v = 0x11
		field(16, 1, HasFPHP)
		field(20, 1, HasASIMDHP)
		field(48, 1, HasDIT)
	case regIDAA64PFR1:
		field(0, 1, HasBTI)
		field(4, 2, HasSSBS)
	case regIDAA64MMFR0:
		v = 0xff000000
		field(60, 1, HasECV)
	case sysreg(3, 0, 0, 7, 1): // ID_AA64MMFR1_EL1
		field(44, 1, HasAFP)
	case sysreg(3, 0, 0, 6, 2): // ID_AA64ISAR2_EL1
		field(0, 2, HasWFXT)
		field(4, 1, HasRPRES)
	case sysreg(3, 0, 0, 7, 2): // ID_AA64MMFR2_EL1
		field(32, 1, HasUSCAT)
	}
	return v, true
}
