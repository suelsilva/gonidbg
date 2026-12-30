package dvm

import (
	"errors"
	"hash/adler32"
	"slices"
)

// deflate as zlib does it. What is compressed is often hashed or signed, so the bytes
// have to be the ones that a device writes; Go's compress/flate makes other choices. This
// follows the algorithm of zlib 1.2 (deflate.c and trees.c, by Jean-loup Gailly and Mark
// Adler), window, hash chains and Huffman trees alike.

const (
	zMinMatch     = 3
	zMaxMatch     = 258
	zWindow       = 32768
	zMinLookahead = zMaxMatch + zMinMatch + 1
	zMaxDist      = zWindow - zMinLookahead
	zHashSize     = 32768
	zHashShift    = 5
	zSymbols      = 16384 // before a block ends
	zTooFar       = 4096
)

const (
	flushNone = iota
	flushPartial
	flushSync
	flushFull
	flushFinish
	flushBlock
)

type zConfig struct {
	good, lazy, nice, chain int
	fast                    bool
}

var zConfigs = [10]zConfig{{}, {4, 4, 8, 4, true}, {4, 5, 16, 8, true}, {4, 6, 32, 32, true}, {4, 4, 16, 16, false}, {8, 16, 32, 32, false},
	{8, 16, 128, 128, false}, {8, 32, 128, 256, false}, {32, 128, 258, 1024, false}, {32, 258, 258, 4096, false}}

type zNode struct{ fc, dl uint16 } // frequency or code; father or length

type zTree struct {
	nodes []zNode
	max   int // the largest code with a frequency
	stat  *zStatic
}

type zStatic struct {
	tree      []zNode
	extra     []uint8
	base      int
	elems     int
	maxLength int
}

var (
	zExtraL = []uint8{0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 0}
	zExtraD = []uint8{0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7, 8, 8, 9, 9, 10, 10, 11, 11, 12, 12, 13, 13}
	zExtraB = []uint8{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 3, 7}
	zOrderB = []uint8{16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15}

	zStaticL, zStaticD     []zNode
	zLengthCode            [256]uint8
	zBaseLength            [29]int
	zDistCode              [512]uint8
	zBaseDist              [30]int
	zDescL, zDescD, zDescB *zStatic
)

func init() {
	length := 0
	for code := range 28 {
		zBaseLength[code] = length
		for range 1 << zExtraL[code] {
			zLengthCode[length] = uint8(code)
			length++
		}
	}
	zLengthCode[255] = 28
	dist := 0
	for code := range 16 {
		zBaseDist[code] = dist
		for range 1 << zExtraD[code] {
			zDistCode[dist] = uint8(code)
			dist++
		}
	}
	dist >>= 7
	for code := 16; code < 30; code++ {
		zBaseDist[code] = dist << 7
		for range 1 << (zExtraD[code] - 7) {
			zDistCode[256+dist] = uint8(code)
			dist++
		}
	}
	zStaticL, zStaticD = make([]zNode, 288), make([]zNode, 30)
	var count [16]uint16
	for n := range zStaticL {
		l := uint16(8)
		if n > 143 && n < 256 {
			l = 9
		} else if n > 255 && n < 280 {
			l = 7
		}
		zStaticL[n].dl = l
		count[l]++
	}
	genCodes(zStaticL, 287, count)
	for n := range zStaticD {
		zStaticD[n] = zNode{reverseBits(uint16(n), 5), 5}
	}
	zDescL = &zStatic{zStaticL, zExtraL, 257, 286, 15}
	zDescD = &zStatic{zStaticD, zExtraD, 0, 30, 15}
	zDescB = &zStatic{nil, zExtraB, 0, 19, 7}
}

func reverseBits(v uint16, n uint16) uint16 {
	r := uint16(0)
	for ; n > 0; n-- {
		r = r<<1 | v&1
		v >>= 1
	}
	return r
}

func genCodes(tree []zNode, max int, count [16]uint16) {
	var next [16]uint16
	code := uint16(0)
	for bits := 1; bits <= 15; bits++ {
		code = (code + count[bits-1]) << 1
		next[bits] = code
	}
	for n := 0; n <= max; n++ {
		if l := tree[n].dl; l != 0 {
			tree[n].fc = reverseBits(next[l], l)
			next[l]++
		}
	}
}

func distCode(d int) int {
	if d < 256 {
		return int(zDistCode[d])
	}
	return int(zDistCode[256+d>>7])
}

type zSymbol struct {
	dist uint16
	lc   uint8
}

// deflater is a z_stream that compresses, with all the room for output it wants.
type deflater struct {
	level, strategy int
	raw             bool // no header and no checksum

	in     []byte
	out    []byte
	taken  int // of out
	bitBuf uint64
	bitN   uint

	window                []byte
	prev, head            []uint16
	insH                  int
	blockStart            int
	strstart, lookahead   int
	matchStart            int
	matchLength           int
	prevLength, prevAt    int
	matchAvailable        bool
	insert                int
	symbols               []zSymbol
	matches               int
	litTree, dTree, bTree zTree
	optLen, staticLen     int
	heap                  [573]int
	heapLen, heapMax      int
	depth                 [573]uint8
	count                 [16]uint16

	started, finished bool
	adler             uint32
	dictAdler         uint32
	hasDict           bool
	totalIn, totalOut int64
	lastFlush         int
}

func newDeflater(level int, raw bool) *deflater {
	if level == -1 {
		level = 6
	}
	d := &deflater{level: level, raw: raw}
	d.reset()
	return d
}

func (d *deflater) reset() {
	*d = deflater{level: d.level, strategy: d.strategy, raw: d.raw, window: make([]byte, 2*zWindow), prev: make([]uint16, zWindow), head: make([]uint16, zHashSize),
		matchLength: zMinMatch - 1, prevLength: zMinMatch - 1, adler: 1, lastFlush: -2}
	d.litTree = zTree{nodes: make([]zNode, 573), stat: zDescL}
	d.dTree = zTree{nodes: make([]zNode, 61), stat: zDescD}
	d.bTree = zTree{nodes: make([]zNode, 39), stat: zDescB}
	d.initBlock()
}

func (d *deflater) clone() *deflater {
	c := *d
	c.in, c.out, c.window, c.prev, c.head = slices.Clone(d.in), slices.Clone(d.out), slices.Clone(d.window), slices.Clone(d.prev), slices.Clone(d.head)
	c.symbols = slices.Clone(d.symbols)
	c.litTree.nodes, c.dTree.nodes, c.bTree.nodes = slices.Clone(d.litTree.nodes), slices.Clone(d.dTree.nodes), slices.Clone(d.bTree.nodes)
	return &c
}

func (d *deflater) initBlock() {
	clear(d.litTree.nodes[:286])
	clear(d.dTree.nodes[:30])
	clear(d.bTree.nodes[:19])
	d.litTree.nodes[256].fc = 1
	d.optLen, d.staticLen, d.matches = 0, 0, 0
	d.symbols = d.symbols[:0]
}

func (d *deflater) sendBits(v, n int) {
	d.bitBuf |= uint64(v) << d.bitN
	d.bitN += uint(n)
	for d.bitN >= 16 {
		d.out = append(d.out, byte(d.bitBuf), byte(d.bitBuf>>8))
		d.bitBuf >>= 16
		d.bitN -= 16
	}
}

func (d *deflater) flushBits() {
	if d.bitN >= 8 {
		d.out = append(d.out, byte(d.bitBuf))
		d.bitBuf >>= 8
		d.bitN -= 8
	}
}

func (d *deflater) windup() {
	for d.bitN > 0 {
		d.out = append(d.out, byte(d.bitBuf))
		d.bitBuf >>= 8
		d.bitN -= min(d.bitN, 8)
	}
	d.bitBuf = 0
}

func (d *deflater) updateHash(c byte) { d.insH = (d.insH<<zHashShift ^ int(c)) & (zHashSize - 1) }

// insertString adds the string at i to the hash chains, and returns the one before.
func (d *deflater) insertString(i int) int {
	d.updateHash(d.window[i+zMinMatch-1])
	h := d.head[d.insH]
	d.prev[i&(zWindow-1)] = h
	d.head[d.insH] = uint16(i)
	return int(h)
}

func (d *deflater) slideHash() {
	for _, t := range [][]uint16{d.head, d.prev} {
		for i, v := range t {
			if v >= zWindow {
				t[i] = v - zWindow
			} else {
				t[i] = 0
			}
		}
	}
}

func (d *deflater) fillWindow() {
	for {
		more := 2*zWindow - d.lookahead - d.strstart
		if d.strstart >= zWindow+zMaxDist {
			copy(d.window, d.window[zWindow:2*zWindow-more])
			d.matchStart -= zWindow
			d.strstart -= zWindow
			d.blockStart -= zWindow
			d.insert = min(d.insert, d.strstart)
			d.slideHash()
			more += zWindow
		}
		if len(d.in) == 0 {
			return
		}
		n := copy(d.window[d.strstart+d.lookahead:d.strstart+d.lookahead+more], d.in)
		if !d.raw {
			d.adler = adlerOf(d.adler, d.in[:n])
		}
		d.in = d.in[n:]
		d.totalIn += int64(n)
		d.lookahead += n
		if d.lookahead+d.insert >= zMinMatch {
			str := d.strstart - d.insert
			d.insH = int(d.window[str])
			d.updateHash(d.window[str+1])
			for d.insert > 0 {
				d.insertString(str)
				str++
				d.insert--
				if d.lookahead+d.insert < zMinMatch {
					break
				}
			}
		}
		if d.lookahead >= zMinLookahead || len(d.in) == 0 {
			return
		}
	}
}

func adlerOf(sum uint32, b []byte) uint32 {
	h := adler32.New()
	state, _ := h.(interface{ MarshalBinary() ([]byte, error) }).MarshalBinary()
	n := len(state)
	state[n-4], state[n-3], state[n-2], state[n-1] = byte(sum>>24), byte(sum>>16), byte(sum>>8), byte(sum)
	_ = h.(interface{ UnmarshalBinary([]byte) error }).UnmarshalBinary(state)
	h.Write(b)
	return h.Sum32()
}

func (d *deflater) longestMatch(cur int) int {
	cfg := zConfigs[d.level]
	chain, scan, best, nice := cfg.chain, d.strstart, d.prevLength, cfg.nice
	limit := max(d.strstart-zMaxDist, 0)
	w := d.window
	if d.prevLength >= cfg.good {
		chain >>= 2
	}
	nice = min(nice, d.lookahead)
	for {
		if w[cur+best] == w[scan+best] && w[cur+best-1] == w[scan+best-1] && w[cur] == w[scan] && w[cur+1] == w[scan+1] {
			n := 2
			for n < zMaxMatch && scan+n < len(w) && w[cur+n] == w[scan+n] {
				n++
			}
			if n > best {
				d.matchStart = cur
				best = n
				if n >= nice {
					break
				}
			}
		}
		if cur = int(d.prev[cur&(zWindow-1)]); cur <= limit {
			break
		}
		if chain--; chain == 0 {
			break
		}
	}
	return min(best, d.lookahead)
}

func (d *deflater) tally(dist, lc int) bool {
	d.symbols = append(d.symbols, zSymbol{uint16(dist), uint8(lc)})
	if dist == 0 {
		d.litTree.nodes[lc].fc++
	} else {
		d.matches++
		d.litTree.nodes[int(zLengthCode[lc])+257].fc++
		d.dTree.nodes[distCode(dist-1)].fc++
	}
	return len(d.symbols) == zSymbols-1
}

func (d *deflater) flushBlockNow(last bool) {
	var stored []byte
	if d.blockStart >= 0 {
		stored = d.window[d.blockStart:d.strstart]
	}
	d.endBlock(stored, d.blockStart >= 0, d.strstart-d.blockStart, last)
	d.blockStart = d.strstart
}

// The strategies return whether the work for this call is over: false if they wait for
// more input.
func (d *deflater) deflateFast(flush int) bool {
	cfg := zConfigs[d.level]
	for {
		if d.lookahead < zMinLookahead {
			d.fillWindow()
			if d.lookahead < zMinLookahead && flush == flushNone {
				return false
			}
			if d.lookahead == 0 {
				break
			}
		}
		h := 0
		if d.lookahead >= zMinMatch {
			h = d.insertString(d.strstart)
		}
		if h != 0 && d.strstart-h <= zMaxDist {
			d.matchLength = d.longestMatch(h)
		}
		var full bool
		if d.matchLength >= zMinMatch {
			full = d.tally(d.strstart-d.matchStart, d.matchLength-zMinMatch)
			d.lookahead -= d.matchLength
			if d.matchLength <= cfg.lazy && d.lookahead >= zMinMatch {
				for d.matchLength--; ; {
					d.strstart++
					d.insertString(d.strstart)
					if d.matchLength--; d.matchLength == 0 {
						break
					}
				}
				d.strstart++
			} else {
				d.strstart += d.matchLength
				d.matchLength = 0
				d.insH = int(d.window[d.strstart])
				d.updateHash(d.window[d.strstart+1])
			}
		} else {
			full = d.tally(0, int(d.window[d.strstart]))
			d.lookahead--
			d.strstart++
		}
		if full {
			d.flushBlockNow(false)
		}
	}
	return d.ended(flush, min(d.strstart, zMinMatch-1))
}

func (d *deflater) ended(flush, insert int) bool {
	d.insert = insert
	if flush == flushFinish {
		d.flushBlockNow(true)
	} else if len(d.symbols) > 0 {
		d.flushBlockNow(false)
	}
	return true
}

func (d *deflater) deflateSlow(flush int) bool {
	cfg := zConfigs[d.level]
	for {
		if d.lookahead < zMinLookahead {
			d.fillWindow()
			if d.lookahead < zMinLookahead && flush == flushNone {
				return false
			}
			if d.lookahead == 0 {
				break
			}
		}
		h := 0
		if d.lookahead >= zMinMatch {
			h = d.insertString(d.strstart)
		}
		d.prevLength, d.prevAt = d.matchLength, d.matchStart
		d.matchLength = zMinMatch - 1
		if h != 0 && d.prevLength < cfg.lazy && d.strstart-h <= zMaxDist {
			d.matchLength = d.longestMatch(h)
			if d.matchLength <= 5 && (d.strategy == 1 || d.matchLength == zMinMatch && d.strstart-d.matchStart > zTooFar) {
				d.matchLength = zMinMatch - 1
			}
		}
		if d.prevLength >= zMinMatch && d.matchLength <= d.prevLength {
			last := d.strstart + d.lookahead - zMinMatch
			full := d.tally(d.strstart-1-d.prevAt, d.prevLength-zMinMatch)
			d.lookahead -= d.prevLength - 1
			for d.prevLength -= 2; ; {
				if d.strstart++; d.strstart <= last {
					d.insertString(d.strstart)
				}
				if d.prevLength--; d.prevLength == 0 {
					break
				}
			}
			d.matchAvailable = false
			d.matchLength = zMinMatch - 1
			d.strstart++
			if full {
				d.flushBlockNow(false)
			}
		} else if d.matchAvailable {
			if d.tally(0, int(d.window[d.strstart-1])) {
				d.flushBlockNow(false)
			}
			d.strstart++
			d.lookahead--
		} else {
			d.matchAvailable = true
			d.strstart++
			d.lookahead--
		}
	}
	if d.matchAvailable {
		d.tally(0, int(d.window[d.strstart-1]))
		d.matchAvailable = false
	}
	return d.ended(flush, min(d.strstart, zMinMatch-1))
}

func (d *deflater) deflateHuffman(flush int) bool {
	for {
		if d.lookahead == 0 {
			d.fillWindow()
			if d.lookahead == 0 {
				if flush == flushNone {
					return false
				}
				break
			}
		}
		d.matchLength = 0
		full := d.tally(0, int(d.window[d.strstart]))
		d.lookahead--
		d.strstart++
		if full {
			d.flushBlockNow(false)
		}
	}
	return d.ended(flush, 0)
}

func (d *deflater) deflateStored(flush int) bool {
	if flush == flushNone {
		return false
	}
	for {
		n := min(len(d.in), 65535)
		b := d.in[:n]
		if !d.raw {
			d.adler = adlerOf(d.adler, b)
		}
		d.in = d.in[n:]
		d.totalIn += int64(n)
		last := flush == flushFinish && len(d.in) == 0
		if n > 0 || last {
			d.storedBlock(b, last)
		}
		if len(d.in) == 0 {
			return true
		}
	}
}

// run takes the input and compresses what it can.
func (d *deflater) run(flush int) {
	if d.finished {
		return
	}
	if !d.started {
		d.started = true
		if !d.raw {
			flags := 3
			switch {
			case d.strategy >= 2 || d.level < 2:
				flags = 0
			case d.level < 6:
				flags = 1
			case d.level == 6:
				flags = 2
			}
			head := 0x7800 | flags<<6
			if d.hasDict {
				head |= 0x20
			}
			head += 31 - head%31
			d.out = append(d.out, byte(head>>8), byte(head))
			if d.hasDict {
				d.out = append(d.out, byte(d.dictAdler>>24), byte(d.dictAdler>>16), byte(d.dictAdler>>8), byte(d.dictAdler))
			}
			d.adler = 1
		}
	}
	if len(d.in) == 0 && d.lookahead == 0 && (flush == flushNone || flush == d.lastFlush && flush != flushFinish) {
		return // nothing to do
	}
	d.lastFlush = flush
	var over bool
	switch cfg := zConfigs[d.level]; {
	case d.level == 0:
		over = d.deflateStored(flush)
	case d.strategy == 2:
		over = d.deflateHuffman(flush)
	case cfg.fast:
		over = d.deflateFast(flush)
	default:
		over = d.deflateSlow(flush)
	}
	if !over {
		return
	}
	switch flush {
	case flushFinish:
		if !d.raw {
			d.out = append(d.out, byte(d.adler>>24), byte(d.adler>>16), byte(d.adler>>8), byte(d.adler))
		}
		d.finished = true
	case flushSync, flushFull:
		d.storedBlock(nil, false)
		if flush == flushFull {
			clear(d.head)
			if d.lookahead == 0 {
				d.strstart, d.blockStart, d.insert = 0, 0, 0
			}
		}
	}
	d.flushBits()
}

// params is deflateParams.
func (d *deflater) params(level, strategy int) {
	if level == -1 {
		level = 6
	}
	if level == d.level && strategy == d.strategy {
		return
	}
	kind := func(l int) int {
		if l == 0 {
			return 0
		} else if zConfigs[l].fast {
			return 1
		}
		return 2
	}
	if (strategy != d.strategy || kind(level) != kind(d.level)) && d.lastFlush != -2 {
		d.run(flushBlock)
	}
	d.level, d.strategy = level, strategy
}

func (d *deflater) dictionary(dict []byte) {
	if !d.raw {
		if !d.hasDict {
			d.dictAdler = 1
		}
		d.hasDict = true
		d.dictAdler = adlerOf(d.dictAdler, dict)
	}
	if len(dict) >= zWindow {
		dict = dict[len(dict)-zWindow:]
	}
	in, raw, total, adler := d.in, d.raw, d.totalIn, d.adler
	d.in, d.raw = dict, true
	d.fillWindow()
	for d.lookahead >= zMinMatch {
		str := d.strstart
		for n := d.lookahead - (zMinMatch - 1); n > 0; n-- {
			d.insertString(str)
			str++
		}
		d.strstart = str
		d.lookahead = zMinMatch - 1
		d.fillWindow()
	}
	d.strstart += d.lookahead
	d.blockStart = d.strstart
	d.insert = d.lookahead
	d.lookahead = 0
	d.matchLength, d.prevLength = zMinMatch-1, zMinMatch-1
	d.matchAvailable = false
	d.in, d.raw, d.totalIn, d.adler = in, raw, total, adler
}

// read takes compressed bytes out.
func (d *deflater) read(p []byte) int {
	n := copy(p, d.out[d.taken:])
	d.taken += n
	d.totalOut += int64(n)
	if d.taken == len(d.out) {
		d.out, d.taken = d.out[:0], 0
	}
	return n
}

func (d *deflater) done() bool { return d.finished && d.taken == len(d.out) }

// ---- trees -----------------------------------------------------------------

func (d *deflater) smaller(t []zNode, n, m int) bool {
	return t[n].fc < t[m].fc || t[n].fc == t[m].fc && d.depth[n] <= d.depth[m]
}

func (d *deflater) downHeap(t []zNode, k int) {
	v := d.heap[k]
	for j := k << 1; j <= d.heapLen; j <<= 1 {
		if j < d.heapLen && d.smaller(t, d.heap[j+1], d.heap[j]) {
			j++
		}
		if d.smaller(t, v, d.heap[j]) {
			break
		}
		d.heap[k] = d.heap[j]
		k = j
	}
	d.heap[k] = v
}

func (d *deflater) buildTree(t *zTree) {
	tree, elems := t.nodes, t.stat.elems
	d.heapLen, d.heapMax = 0, 573
	maxCode := -1
	for n := range elems {
		if tree[n].fc != 0 {
			d.heapLen++
			d.heap[d.heapLen] = n
			maxCode = n
			d.depth[n] = 0
		} else {
			tree[n].dl = 0
		}
	}
	for d.heapLen < 2 {
		node := 0
		if maxCode < 2 {
			maxCode++
			node = maxCode
		}
		d.heapLen++
		d.heap[d.heapLen] = node
		tree[node].fc = 1
		d.depth[node] = 0
		d.optLen--
		if t.stat.tree != nil {
			d.staticLen -= int(t.stat.tree[node].dl)
		}
	}
	t.max = maxCode
	for n := d.heapLen / 2; n >= 1; n-- {
		d.downHeap(tree, n)
	}
	node := elems
	for {
		n := d.heap[1]
		d.heap[1] = d.heap[d.heapLen]
		d.heapLen--
		d.downHeap(tree, 1)
		m := d.heap[1]
		d.heapMax--
		d.heap[d.heapMax] = n
		d.heapMax--
		d.heap[d.heapMax] = m
		tree[node].fc = tree[n].fc + tree[m].fc
		d.depth[node] = max(d.depth[n], d.depth[m]) + 1
		tree[n].dl, tree[m].dl = uint16(node), uint16(node)
		d.heap[1] = node
		node++
		d.downHeap(tree, 1)
		if d.heapLen < 2 {
			break
		}
	}
	d.heapMax--
	d.heap[d.heapMax] = d.heap[1]
	d.genLengths(t)
	genCodes(tree, maxCode, d.count)
}

func (d *deflater) genLengths(t *zTree) {
	tree, st := t.nodes, t.stat
	d.count = [16]uint16{}
	tree[d.heap[d.heapMax]].dl = 0
	overflow := 0
	h := d.heapMax + 1
	for ; h < 573; h++ {
		n := d.heap[h]
		bits := int(tree[tree[n].dl].dl) + 1
		if bits > st.maxLength {
			bits = st.maxLength
			overflow++
		}
		tree[n].dl = uint16(bits)
		if n > t.max {
			continue
		}
		d.count[bits]++
		xbits := 0
		if n >= st.base {
			xbits = int(st.extra[n-st.base])
		}
		f := int(tree[n].fc)
		d.optLen += f * (bits + xbits)
		if st.tree != nil {
			d.staticLen += f * (int(st.tree[n].dl) + xbits)
		}
	}
	if overflow == 0 {
		return
	}
	for ; overflow > 0; overflow -= 2 {
		bits := st.maxLength - 1
		for d.count[bits] == 0 {
			bits--
		}
		d.count[bits]--
		d.count[bits+1] += 2
		d.count[st.maxLength]--
	}
	for bits := st.maxLength; bits != 0; bits-- {
		for n := int(d.count[bits]); n != 0; {
			h--
			m := d.heap[h]
			if m > t.max {
				continue
			}
			if int(tree[m].dl) != bits {
				d.optLen += (bits - int(tree[m].dl)) * int(tree[m].fc)
				tree[m].dl = uint16(bits)
			}
			n--
		}
	}
}

// eachRun walks the lengths of a tree as they are written, repeated ones together.
func eachRun(tree []zNode, max int, emit func(length, count, prev int)) {
	prev, next, count := -1, int(tree[0].dl), 0
	most, least := 7, 4
	if next == 0 {
		most, least = 138, 3
	}
	for n := 0; n <= max; n++ {
		cur := next
		next = 0xffff
		if n < max {
			next = int(tree[n+1].dl)
		}
		if count++; count < most && cur == next {
			continue
		}
		if count < least {
			for range count {
				emit(cur, 1, prev)
			}
		} else {
			emit(cur, count, prev)
		}
		count, prev = 0, cur
		switch {
		case next == 0:
			most, least = 138, 3
		case cur == next:
			most, least = 6, 3
		default:
			most, least = 7, 4
		}
	}
}

func (d *deflater) scanTree(tree []zNode, max int) {
	b := d.bTree.nodes
	eachRun(tree, max, func(l, count, prev int) {
		switch {
		case count == 1:
			b[l].fc++
		case l != 0:
			if l != prev {
				b[l].fc++
			}
			b[16].fc++
		case count <= 10:
			b[17].fc++
		default:
			b[18].fc++
		}
	})
}

func (d *deflater) sendTree(tree []zNode, max int) {
	b := d.bTree.nodes
	code := func(n int) { d.sendBits(int(b[n].fc), int(b[n].dl)) }
	eachRun(tree, max, func(l, count, prev int) {
		switch {
		case count == 1:
			code(l)
		case l != 0:
			if l != prev {
				code(l)
				count--
			}
			code(16)
			d.sendBits(count-3, 2)
		case count <= 10:
			code(17)
			d.sendBits(count-3, 3)
		default:
			code(18)
			d.sendBits(count-11, 7)
		}
	})
}

func (d *deflater) storedBlock(b []byte, last bool) {
	d.sendBits(int(b2i(last)), 3)
	d.windup()
	n := len(b)
	d.out = append(d.out, byte(n), byte(n>>8), byte(^n), byte(^n>>8))
	d.out = append(d.out, b...)
}

func (d *deflater) endBlock(stored []byte, has bool, size int, last bool) {
	d.buildTree(&d.litTree)
	d.buildTree(&d.dTree)
	d.scanTree(d.litTree.nodes, d.litTree.max)
	d.scanTree(d.dTree.nodes, d.dTree.max)
	d.buildTree(&d.bTree)
	maxB := 18
	for ; maxB >= 3 && d.bTree.nodes[zOrderB[maxB]].dl == 0; maxB-- {
	}
	d.optLen += 3*(maxB+1) + 5 + 5 + 4
	opt, static := (d.optLen+3+7)>>3, (d.staticLen+3+7)>>3
	if static <= opt || d.strategy == 4 {
		opt = static
	}
	switch {
	case size+4 <= opt && has:
		d.storedBlock(stored, last)
	case static == opt:
		d.sendBits(1<<1+int(b2i(last)), 3)
		d.compressBlock(zStaticL, zStaticD)
	default:
		d.sendBits(2<<1+int(b2i(last)), 3)
		d.sendBits(d.litTree.max+1-257, 5)
		d.sendBits(d.dTree.max+1-1, 5)
		d.sendBits(maxB+1-4, 4)
		for r := 0; r <= maxB; r++ {
			d.sendBits(int(d.bTree.nodes[zOrderB[r]].dl), 3)
		}
		d.sendTree(d.litTree.nodes, d.litTree.max)
		d.sendTree(d.dTree.nodes, d.dTree.max)
		d.compressBlock(d.litTree.nodes, d.dTree.nodes)
	}
	d.initBlock()
	if last {
		d.windup()
	}
}

func (d *deflater) compressBlock(l, dt []zNode) {
	for _, s := range d.symbols {
		lc := int(s.lc)
		if s.dist == 0 {
			d.sendBits(int(l[lc].fc), int(l[lc].dl))
			continue
		}
		code := int(zLengthCode[lc])
		d.sendBits(int(l[code+257].fc), int(l[code+257].dl))
		if x := zExtraL[code]; x != 0 {
			d.sendBits(lc-zBaseLength[code], int(x))
		}
		dist := int(s.dist) - 1
		code = distCode(dist)
		d.sendBits(int(dt[code].fc), int(dt[code].dl))
		if x := zExtraD[code]; x != 0 {
			d.sendBits(dist-zBaseDist[code], int(x))
		}
	}
	d.sendBits(int(l[256].fc), int(l[256].dl))
}

// ---- inflate ---------------------------------------------------------------

// inflater is a z_stream that decompresses. It keeps the whole input and starts again
// from the last block it finished when there is more.
type inflater struct {
	raw       bool
	in        []byte // all of it, from the beginning
	pos       int    // bits used, up to the end of a whole symbol
	out       []byte // all of it
	taken     int
	state     int
	lit, dist *huffman
	last      bool
	stored    int
	needDict  bool
	dict      []byte
	dictID    uint32
	finished  bool
	err       error
	adler     uint32
	summed    int
	seen      int // bytes of the input that the last read took
	limit     int // most of out that may be there before it is taken; 0 for no limit
}

const (
	infHeader = iota
	infDictID
	infBlock
	infStored
	infCodes
	infTrailer
	infDone
)

var errMore = errors.New("more input")

type huffman struct {
	count  [16]int
	symbol []int
}

func newHuffman(lengths []int) (*huffman, int) {
	h := &huffman{symbol: make([]int, len(lengths))}
	for _, l := range lengths {
		h.count[l]++
	}
	if h.count[0] == len(lengths) {
		return h, 0
	}
	left := 1
	for l := 1; l <= 15; l++ {
		if left = left<<1 - h.count[l]; left < 0 {
			return h, left
		}
	}
	var at [16]int
	for l := 1; l < 15; l++ {
		at[l+1] = at[l] + h.count[l]
	}
	for s, l := range lengths {
		if l != 0 {
			h.symbol[at[l]] = s
			at[l]++
		}
	}
	return h, left
}

func (z *inflater) bits(n int) (int, error) {
	if z.pos+n > len(z.in)*8 {
		return 0, errMore
	}
	v := 0
	for i := 0; i < n; {
		b := int(z.in[(z.pos+i)>>3]) >> ((z.pos + i) & 7)
		k := 8 - (z.pos+i)&7
		v |= b << i
		i += k
	}
	z.pos += n
	return v & (1<<n - 1), nil
}

func (z *inflater) decode(h *huffman) (int, error) {
	code, first, index := 0, 0, 0
	for l := 1; l <= 15; l++ {
		b, err := z.bits(1)
		if err != nil {
			return 0, err
		}
		code |= b
		n := h.count[l]
		if code-n < first {
			return h.symbol[index+code-first], nil
		}
		index += n
		first = (first + n) << 1
		code <<= 1
	}
	return -1, nil
}

var (
	fixedLit  = func() *huffman { h, _ := newHuffman(fixedLengths()); return h }()
	fixedDist = func() *huffman { h, _ := newHuffman(slices.Repeat([]int{5}, 30)); return h }()
)

func fixedLengths() []int {
	return slices.Concat(slices.Repeat([]int{8}, 144), slices.Repeat([]int{9}, 112), slices.Repeat([]int{7}, 24), slices.Repeat([]int{8}, 8))
}

// step does one thing; what needs input that there is not leaves everything as it was.
func (z *inflater) step() (err error) {
	from := z.pos
	defer func() {
		if err == errMore {
			z.pos = from
		}
	}()
	switch z.state {
	case infHeader:
		v, err := z.bits(16)
		if err != nil {
			return err
		}
		cmf, flg := v&0xff, v>>8
		switch {
		case (cmf<<8|flg)%31 != 0:
			return errors.New("incorrect header check")
		case cmf&15 != 8:
			return errors.New("unknown compression method")
		case cmf>>4 > 7:
			return errors.New("invalid window size")
		}
		z.state = infBlock
		if flg&0x20 != 0 {
			z.state = infDictID
		}
	case infDictID:
		if z.dictID == 0 && !z.needDict {
			if z.pos+32 > len(z.in)*8 {
				return errMore
			}
			p := z.in[z.pos/8:]
			z.dictID = uint32(p[0])<<24 | uint32(p[1])<<16 | uint32(p[2])<<8 | uint32(p[3])
			z.pos += 32
			z.adler = z.dictID
			z.needDict = true
		}
		return errMore
	case infBlock:
		if z.last {
			z.pos = (z.pos + 7) &^ 7
			z.state = infTrailer
			if z.raw {
				z.state = infDone
			}
			return nil
		}
		v, err := z.bits(3)
		if err != nil {
			return err
		}
		switch v >> 1 {
		case 0:
			at := (z.pos + 7) >> 3
			if at+4 > len(z.in) {
				return errMore
			}
			n, m := int(z.in[at])|int(z.in[at+1])<<8, int(z.in[at+2])|int(z.in[at+3])<<8
			if n != ^m&0xffff {
				return errors.New("invalid stored block lengths")
			}
			z.pos = (at + 4) * 8
			z.stored = n
			z.state = infStored
		case 1:
			z.lit, z.dist, z.state = fixedLit, fixedDist, infCodes
		case 2:
			if err := z.trees(); err != nil {
				return err
			}
			z.state = infCodes
		default:
			return errors.New("invalid block type")
		}
		z.last = v&1 != 0
	case infStored:
		if z.stored == 0 {
			z.state = infBlock
			return nil
		}
		b := z.in[z.pos/8:]
		b = b[:min(len(b), z.stored)]
		if z.limit > 0 {
			b = b[:min(len(b), z.limit-(len(z.out)-z.taken))]
		}
		if len(b) == 0 {
			return errMore
		}
		z.out = append(z.out, b...)
		z.pos += 8 * len(b)
		z.stored -= len(b)
	case infCodes:
		return z.code()
	case infTrailer:
		if z.pos+32 > len(z.in)*8 {
			return errMore
		}
		p := z.in[z.pos/8:]
		z.sum()
		if uint32(p[0])<<24|uint32(p[1])<<16|uint32(p[2])<<8|uint32(p[3]) != z.adler {
			return errors.New("incorrect data check")
		}
		z.pos += 32
		z.state = infDone
	case infDone:
		z.finished = true
		return errMore
	}
	return nil
}

func (z *inflater) sum() {
	z.adler = adlerOf(z.adler, z.out[z.summed:])
	z.summed = len(z.out)
}

func (z *inflater) code() error {
	s, err := z.decode(z.lit)
	if err != nil {
		return err
	}
	switch {
	case s < 0 || s > 285:
		return errors.New("invalid literal/length code")
	case s < 256:
		z.out = append(z.out, byte(s))
		return nil
	case s == 256:
		z.state = infBlock
		return nil
	}
	x, err := z.bits(int(zExtraL[s-257]))
	if err != nil {
		return err
	}
	n := zBaseLength[s-257] + x + 3
	if s == 285 {
		n = 258
	}
	if s, err = z.decode(z.dist); err != nil {
		return err
	}
	if s < 0 || s > 29 {
		return errors.New("invalid distance code")
	}
	if x, err = z.bits(int(zExtraD[s])); err != nil {
		return err
	}
	d := zBaseDist[s] + x + 1
	if d > len(z.out)+len(z.dict) || d > zWindow {
		return errors.New("invalid distance too far back")
	}
	for range n {
		if at := len(z.out) - d; at >= 0 {
			z.out = append(z.out, z.out[at])
		} else {
			z.out = append(z.out, z.dict[len(z.dict)+at])
		}
	}
	return nil
}

func (z *inflater) trees() error {
	v, err := z.bits(14)
	if err != nil {
		return err
	}
	nl, nd, nc := v&31+257, v>>5&31+1, v>>10+4
	if nl > 286 || nd > 30 {
		return errors.New("too many length or distance symbols")
	}
	lengths := make([]int, 320)
	for i := range nc {
		if lengths[zOrderB[i]], err = z.bits(3); err != nil {
			return err
		}
	}
	h, left := newHuffman(lengths[:19])
	if left != 0 {
		return errors.New("invalid code lengths set")
	}
	clear(lengths)
	for i := 0; i < nl+nd; {
		s, err := z.decode(h)
		if err != nil {
			return err
		}
		if s < 0 {
			return errors.New("invalid code lengths set")
		}
		if s < 16 {
			lengths[i] = s
			i++
			continue
		}
		prev, base, bits := 0, 3, 3
		switch s {
		case 16:
			if i == 0 {
				return errors.New("invalid bit length repeat")
			}
			prev, bits = lengths[i-1], 2
		case 18:
			base, bits = 11, 7
		}
		x, err := z.bits(bits)
		if err != nil {
			return err
		}
		if i+base+x > nl+nd {
			return errors.New("invalid bit length repeat")
		}
		for range base + x {
			lengths[i] = prev
			i++
		}
	}
	if lengths[256] == 0 {
		return errors.New("invalid code -- missing end-of-block")
	}
	if z.lit, left = newHuffman(lengths[:nl]); left < 0 || left > 0 && nl-z.lit.count[0] != 1 {
		return errors.New("invalid literal/lengths set")
	}
	if z.dist, left = newHuffman(lengths[nl : nl+nd]); left < 0 || left > 0 && nd-z.dist.count[0] != 1 {
		return errors.New("invalid distances set")
	}
	return nil
}

// read decompresses into p.
func (z *inflater) read(p []byte) (int, error) {
	z.limit = max(len(p), 1)
	for z.err == nil && len(z.out)-z.taken < len(p) || z.err == nil && z.state == infBlock || z.err == nil && z.state >= infTrailer && !z.finished {
		if err := z.step(); err == errMore {
			break
		} else if err != nil {
			z.err = err
		}
	}
	n := copy(p, z.out[z.taken:])
	z.taken += n
	if z.seen = (z.pos + 7) / 8; n < len(p) && !z.finished && z.err == nil && z.state != infDictID {
		z.seen = len(z.in) // it is all in there, waiting for more
	}
	if n == 0 && z.err != nil {
		return 0, z.err
	}
	return n, nil
}

func newInflater(raw bool) *inflater {
	z := &inflater{raw: raw, adler: 1}
	if raw {
		z.state, z.adler = infBlock, 0
	}
	return z
}

func (z *inflater) clone() *inflater {
	c := *z
	c.in, c.out = slices.Clone(z.in), slices.Clone(z.out)
	return &c
}
