package kernel

import "encoding/binary"

// Netlink sockets of the family ROUTE, which is how a program asks for the interfaces
// and their addresses (getifaddrs). There is only the loopback one.

const (
	afUnixFamily, afInet, afInet6, afNetlink = 1, 2, 10, 16

	nlError, nlDone        = 2, 3
	nlMulti                = 2     // of several messages
	nlDump                 = 0x300 // everything there is
	rtmNewLink, rtmGetLink = 16, 18
	rtmNewAddr, rtmGetAddr = 20, 22
	rtmGetRoute            = 26
)

func sysSocket(c *Context, a [6]uint64) int64 {
	const typeMask, sockDgram, sockRaw = 0xf, 2, 3
	if int32(a[0]) != afNetlink {
		return -EACCES // as for an application without the permission INTERNET
	}
	kind := a[1] & typeMask
	switch {
	case kind != sockDgram && kind != sockRaw:
		return -ESOCKTNOSUPPORT
	case a[2] != 0: // another family than ROUTE
		return -EACCES
	}
	if c.pipes == nil {
		c.pipes = map[int][]byte{}
	}
	c.nextPipeID++
	return int64(c.allocFd(&openFile{path: "socket:", kind: fkSocket, pipeID: c.nextPipeID, peerPipe: c.nextPipeID, sockType: int(kind), netlink: true, flags: uint32(a[1])&oNONBLOCK | oRDWR}))
}

func sysBind(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	if !f.netlink {
		return -EINVAL // it is bound to its pair
	}
	if c.HidesLinks != nil && c.HidesLinks() {
		return -EACCES
	}
	return 0
}

func attribute(b []byte, kind uint16, data []byte) []byte {
	le := binary.LittleEndian
	b = append(le.AppendUint16(le.AppendUint16(b, uint16(4+len(data))), kind), data...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// request answers the messages of d, which it leaves in the socket's own queue.
func (c *Context) request(f *openFile, d []byte) int64 {
	le := binary.LittleEndian
	sent := int64(len(d))
	for len(d) >= 16 {
		n := int(le.Uint32(d))
		if n < 16 || n > len(d) {
			break
		}
		kind, flags, seq, body := le.Uint16(d[4:]), le.Uint16(d[6:]), le.Uint32(d[8:]), d[16:n]
		var answer []byte
		message := func(kind, flags uint16, b []byte) {
			answer = le.AppendUint32(answer, uint32(16+len(b)))
			answer = le.AppendUint16(le.AppendUint16(answer, kind), flags)
			answer = append(le.AppendUint32(le.AppendUint32(answer, seq), uint32(c.Pid)), b...)
		}
		family := byte(0)
		if len(body) > 0 {
			family = body[0]
		}
		switch {
		case kind == rtmGetLink && c.HidesLinks != nil && c.HidesLinks():
			return -EACCES
		case flags&nlDump != nlDump || kind != rtmGetLink && kind != rtmGetAddr && kind != rtmGetRoute:
			message(nlError, 0, append(le.AppendUint32(nil, uint32(0xffffffff-EOPNOTSUPP+1)), d[:16]...))
		case kind == rtmGetLink:
			b := []byte{0, 0, 4, 3, 1, 0, 0, 0} // ARPHRD_LOOPBACK, and the number
			b = le.AppendUint32(le.AppendUint32(b, 0x10049), 0)
			b = attribute(b, 3, []byte("lo\x00"))
			b = attribute(b, 4, []byte{0, 0, 1, 0}) // the MTU
			b = attribute(b, 1, make([]byte, 6))
			message(rtmNewLink, nlMulti, attribute(b, 2, make([]byte, 6)))
		case kind == rtmGetAddr:
			const permanent, host = 0x80, 254
			if family == 0 || family == afInet {
				b := []byte{afInet, 8, permanent, host, 1, 0, 0, 0}
				b = attribute(attribute(b, 1, []byte{127, 0, 0, 1}), 2, []byte{127, 0, 0, 1})
				message(rtmNewAddr, nlMulti, attribute(b, 3, []byte("lo\x00")))
			}
			if family == 0 || family == afInet6 {
				message(rtmNewAddr, nlMulti, attribute([]byte{afInet6, 128, permanent, host, 1, 0, 0, 0}, 1, append(make([]byte, 15), 1)))
			}
		}
		push := func(b []byte) {
			c.pipes[f.pipeID] = append(le.AppendUint32(c.pipes[f.pipeID], uint32(len(b))), b...)
		}
		if flags&nlDump == nlDump { // the end comes by itself
			if len(answer) > 0 {
				push(answer)
			}
			answer = nil
			message(nlDone, nlMulti, make([]byte, 4))
		}
		push(answer)
		d = d[min(len(d), (n+3)&^3):]
	}
	c.wrote(f.pipeID)
	return sent
}
