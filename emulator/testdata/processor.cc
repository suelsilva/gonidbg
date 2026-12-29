// What a compiler makes for a processor of today: signed return addresses, atomics in
// one instruction, the hashes, half precision. Compiled with
//
//	aarch64-linux-android30-clang++ -shared -fPIC -O2 -static-libstdc++ -march=armv8.6-a+sha3+sm4+fp16+fp16fml \
//		-mbranch-protection=standard -o processor.so processor.cc
#include <arm_neon.h>
#include <setjmp.h>
#include <signal.h>
#include <stdint.h>
#include <string.h>
#include <sys/auxv.h>

#include <stdexcept>
#include <string>

extern "C" {

static const uint64_t K[80] = {
#include "sha512k.h"
};

// The state of SHA-512 after one block.
void sha512_block(uint64_t *state, const uint8_t *data) {
	uint64x2_t s[4], w[8];
	for (int i = 0; i < 4; i++) s[i] = vld1q_u64(state + 2 * i);
	for (int i = 0; i < 8; i++) w[i] = vreinterpretq_u64_u8(vrev64q_u8(vld1q_u8(data + 16 * i)));
	uint64x2_t ab = s[0], cd = s[1], ef = s[2], gh = s[3];
	for (int r = 0; r < 40; r++) {
		uint64x2_t wk = vaddq_u64(w[r % 8], vld1q_u64(K + 2 * r));
		uint64x2_t sum = vaddq_u64(vextq_u64(wk, wk, 1), gh);
		uint64x2_t t = vsha512hq_u64(sum, vextq_u64(ef, gh, 1), vextq_u64(cd, ef, 1));
		gh = ef;
		ef = vaddq_u64(cd, t);
		t = vsha512h2q_u64(t, cd, ab);
		cd = ab;
		ab = t;
		w[r % 8] = vsha512su1q_u64(vsha512su0q_u64(w[r % 8], w[(r + 1) % 8]), w[(r + 7) % 8],
			vextq_u64(w[(r + 4) % 8], w[(r + 5) % 8], 1));
	}
	vst1q_u64(state, vaddq_u64(ab, s[0]));
	vst1q_u64(state + 2, vaddq_u64(cd, s[1]));
	vst1q_u64(state + 4, vaddq_u64(ef, s[2]));
	vst1q_u64(state + 6, vaddq_u64(gh, s[3]));
}

// The 24 rounds of SHA-3, with its own instructions.
void keccak(uint64_t *a) {
	static const int rot[25] = {0, 1, 62, 28, 27, 36, 44, 6, 55, 20, 3, 10, 43, 25, 39, 41, 45, 15, 21, 8, 18, 2, 61, 56, 14};
	uint64_t rc = 1;
	auto bit = [&rc]() { uint64_t b = rc & 1; rc = rc & 0x80 ? (rc << 1) ^ 0x171 : rc << 1; return b; };
	for (int round = 0; round < 24; round++) {
		uint64x2_t c[5], b[25];
		for (int x = 0; x < 5; x++)
			c[x] = veor3q_u64(veor3q_u64(vdupq_n_u64(a[x]), vdupq_n_u64(a[x + 5]), vdupq_n_u64(a[x + 10])), vdupq_n_u64(a[x + 15]), vdupq_n_u64(a[x + 20]));
		for (int x = 0; x < 5; x++) {
			uint64x2_t d = vrax1q_u64(c[(x + 4) % 5], c[(x + 1) % 5]);
			for (int y = 0; y < 5; y++) {
				uint64_t v = vgetq_lane_u64(vxarq_u64(vdupq_n_u64(a[x + 5 * y]), d, 0), 0);
				int n = rot[x + 5 * y];
				b[y + 5 * ((2 * x + 3 * y) % 5)] = vdupq_n_u64(n ? v << n | v >> (64 - n) : v);
			}
		}
		for (int y = 0; y < 5; y++)
			for (int x = 0; x < 5; x++)
				a[x + 5 * y] = vgetq_lane_u64(vbcaxq_u64(b[x + 5 * y], b[(x + 2) % 5 + 5 * y], b[(x + 1) % 5 + 5 * y]), 0);
		for (int j = 0; j < 7; j++)
			if (bit()) a[0] ^= 1ull << ((1 << j) - 1);
	}
}

int atomics(void) {
	int bad = 0;
	int v = 5;
	bad += __atomic_fetch_add(&v, 3, __ATOMIC_SEQ_CST) != 5 || v != 8;
	bad += __atomic_exchange_n(&v, -1, __ATOMIC_ACQ_REL) != 8 || v != -1;
	int want = 7;
	bad += __atomic_compare_exchange_n(&v, &want, 9, 0, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST) || want != -1;
	bad += !__atomic_compare_exchange_n(&v, &want, 9, 0, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST) || v != 9;
	unsigned __int128 p = (unsigned __int128)1 << 64 | 2, q = p;
	bad += !__sync_bool_compare_and_swap(&p, q, q + 1) || (uint64_t)p != 3;
	return bad;
}

// The sum of the squares of n halves.
double halves(const float *v, int n) {
	__fp16 buf[64];
	for (int i = 0; i < n; i++) buf[i] = v[i];
	_Float16 sum = 0;
	for (int i = 0; i < n; i++) sum += (_Float16)buf[i] * (_Float16)buf[i];
	return sum;
}

__attribute__((noinline)) static int deep(int n) {
	std::string s(n + 1, 'x');
	if (n == 0) throw std::runtime_error("from the bottom");
	return deep(n - 1) + (int)s.size();
}

// Going back through signed return addresses in ways other than returning.
int unwinds(void) {
	try {
		deep(20);
	} catch (const std::exception &e) {
		return strcmp(e.what(), "from the bottom");
	}
	return 100;
}

static jmp_buf out;
__attribute__((noinline)) static void jump(int n) {
	if (n == 0) longjmp(out, 42);
	jump(n - 1);
	asm volatile("");
}
int jumps(void) {
	int r = setjmp(out);
	if (r == 0) jump(10);
	return r;
}

// A signed address is another one until it is checked, and with a wrong key or
// modifier the check is a SIGILL.
static sigjmp_buf again;
static void caught(int sig) { siglongjmp(again, sig); }
int signatures(void) {
	int bad = 0;
	void *p = (void *)&signatures, *s = p, *back;
	asm("pacia %0, %1" : "+r"(s) : "r"(0x1234ul));
	bad += s == p;
	back = s;
	asm("xpaci %0" : "+r"(back));
	bad += (back != p) << 1;
	back = s;
	asm("autia %0, %1" : "+r"(back) : "r"(0x1234ul));
	bad += (back != p) << 2;
	struct sigaction act = {}, old;
	act.sa_handler = caught;
	sigaction(SIGILL, &act, &old);
	if (int sig = sigsetjmp(again, 1))
		bad += (sig != SIGILL) << 3;
	else {
		asm volatile("autia %0, %1" : "+r"(s) : "r"(0x1235ul));
		bad += 1 << 4;
	}
	sigaction(SIGILL, &old, 0);
	uint64_t tagged = 0xb4ul << 56 | (uint64_t)p, t = tagged; // the top byte is the program's
	asm("pacdza %0" : "+r"(t));
	bad += (t >> 56 != 0xb4) << 5;
	asm("autdza %0" : "+r"(t));
	bad += (t != tagged) << 6;
	return bad;
}

uint64_t capabilities(int second) { return getauxval(second ? AT_HWCAP2 : AT_HWCAP); }

uint64_t identification(void) {
	uint64_t v;
	asm("mrs %0, id_aa64isar1_el1" : "=r"(v));
	return v;
}
}
