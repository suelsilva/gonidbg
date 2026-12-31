package kernel

import (
	"encoding/binary"
	"net/netip"
	"strings"
)

// Netlink sockets of the family ROUTE, which is how a program asks for the interfaces
// and their addresses (getifaddrs): the loopback one and, with a network, Wi-Fi.

const (
	afUnixFamily, afInet, afInet6, afNetlink = 1, 2, 10, 16

	nlError, nlDone        = 2, 3
	nlMulti                = 2     // of several messages
	nlDump                 = 0x300 // everything there is
	rtmNewLink, rtmGetLink = 16, 18
	rtmNewAddr, rtmGetAddr = 20, 22
	rtmGetRoute            = 26
	wlanIndex              = 24
)

func sysSocket(c *Context, a [6]uint64) int64 {
	const typeMask = 0xf
	kind := a[1] & typeMask
	var fd int64
	switch family := int32(a[0]); family {
	case afUnixFamily, afInet, afInet6:
		if fd = c.openSocket(uint64(family), kind, a[1], a[2]); fd >= 0 && a[1]&oCLOEXEC != 0 {
			set(&c.cloexec, int32(fd), true)
		}
		return fd
	case afNetlink:
	default:
		if c.Net == nil {
			return -EACCES
		}
		return -EAFNOSUPPORT
	}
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
	if f.sock != nil {
		return c.bind(f, a[1], a[2])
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
			if c.Net != nil {
				name, mobile := c.link()
				b := le.AppendUint32(le.AppendUint32([]byte{0, 0, 1, 0, wlanIndex, 0, 0, 0}, 0x11043), 0) // ARPHRD_ETHER; up, running, broadcast and multicast
				if mobile {
					b = le.AppendUint32(le.AppendUint32([]byte{0, 0, 7, 2, wlanIndex, 0, 0, 0}, 0x10041), 0) // ARPHRD_RAWIP
				}
				b = attribute(b, 3, []byte(name+"\x00"))
				b = attribute(b, 4, le.AppendUint32(nil, 1500))
				if !mobile {
					b = attribute(b, 1, []byte{2, 0, 0, 0, 0, 0}) // what applications are told for the address
					b = attribute(b, 2, []byte{255, 255, 255, 255, 255, 255})
				}
				message(rtmNewLink, nlMulti, b)
			}
		case kind == rtmGetAddr:
			const permanent, host = 0x80, 254
			if family == 0 || family == afInet {
				b := []byte{afInet, 8, permanent, host, 1, 0, 0, 0}
				b = attribute(attribute(b, 1, []byte{127, 0, 0, 1}), 2, []byte{127, 0, 0, 1})
				message(rtmNewAddr, nlMulti, attribute(b, 3, []byte("lo\x00")))
				if c.Net != nil {
					own := c.phoneAddress().As4()
					b := attribute(attribute([]byte{afInet, 24, 0, 0, wlanIndex, 0, 0, 0}, 1, own[:]), 2, own[:])
					name, mobile := c.link()
					if !mobile {
						b = attribute(b, 4, []byte{own[0], own[1], own[2], 255})
					}
					message(rtmNewAddr, nlMulti, attribute(b, 3, []byte(name+"\x00")))
				}
			}
			if family == 0 || family == afInet6 {
				message(rtmNewAddr, nlMulti, attribute([]byte{afInet6, 128, permanent, host, 1, 0, 0, 0}, 1, append(make([]byte, 15), 1)))
				if own, ok := c.Net.address6(); ok {
					const global, link = 0, 253
					local := own.As16() // with the same end, as when it was made of it
					copy(local[:], []byte{0xfe, 0x80, 0, 0, 0, 0, 0, 0})
					for _, x := range []struct {
						ip    [16]byte
						scope byte
					}{{own.As16(), global}, {local, link}} {
						b := attribute([]byte{afInet6, 64, 0, x.scope, wlanIndex, 0, 0, 0}, 1, x.ip[:])
						message(rtmNewAddr, nlMulti, attribute(b, 8, le.AppendUint32(nil, permanent)))
					}
				}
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

// interfaceIoctl answers the older way to ask for the same, on a socket of the Internet.
func (c *Context) interfaceIoctl(op uint32, at uint64) int64 {
	const (
		getName, getConf, getFlags, getAddr, getBroadcast = 0x8910, 0x8912, 0x8913, 0x8915, 0x8919
		getNetmask, getMTU, getHardware, getIndex         = 0x891b, 0x8921, 0x8927, 0x8933

		nameLen = 16
	)
	le := binary.LittleEndian
	own := c.phoneAddress().As4()
	type link struct {
		name                 string
		index, flags, mtu    uint32
		addr, broadcast, net [4]byte
	}
	links := []link{
		{"lo", 1, 0x49, 65536, [4]byte{127, 0, 0, 1}, [4]byte{}, [4]byte{255, 0, 0, 0}},
		{"wlan0", wlanIndex, 0x1043, 1500, own, [4]byte{own[0], own[1], own[2], 255}, [4]byte{255, 255, 255, 0}},
	}
	if name, mobile := c.link(); mobile {
		links[1].name, links[1].flags, links[1].broadcast = name, 0x41, [4]byte{}
	}
	size := uint64(nameLen + 24) // struct ifreq
	if c.Arm32 {
		size = nameLen + 16
	}
	sockaddr := func(ip [4]byte) []byte {
		return append([]byte{afInet, 0, 0, 0, ip[0], ip[1], ip[2], ip[3]}, make([]byte, 8)...)
	}
	name := func(l link) []byte { return append([]byte(l.name), make([]byte, nameLen-len(l.name))...) }
	if op == getConf { // struct ifconf: an int and a pointer
		w, ok := c.words(at, 2)
		if !ok {
			return -EFAULT
		}
		var out []byte
		for _, l := range links {
			if one := append(name(l), sockaddr(l.addr)...); w[1] == 0 || uint64(len(out))+size <= w[0]&0xffffffff {
				out = append(append(out, one...), make([]byte, size-uint64(len(one)))...)
			}
		}
		if w[1] != 0 && c.B.MemWrite(w[1], out) != nil || c.B.MemWrite(at, le.AppendUint32(nil, uint32(len(out)))) != nil {
			return -EFAULT
		}
		return 0
	}
	b, err := c.B.MemRead(at, size)
	if err != nil {
		return -EFAULT
	}
	asked, _, _ := strings.Cut(string(b[:nameLen]), "\x00")
	for _, l := range links {
		if op == getName {
			if le.Uint32(b[nameLen:]) != l.index {
				continue
			}
			if c.B.MemWrite(at, name(l)) != nil {
				return -EFAULT
			}
			return 0
		}
		if asked != l.name {
			continue
		}
		var v []byte
		switch op {
		case getFlags:
			v = le.AppendUint16(nil, uint16(l.flags))
		case getAddr:
			v = sockaddr(l.addr)
		case getBroadcast:
			v = sockaddr(l.broadcast)
		case getNetmask:
			v = sockaddr(l.net)
		case getMTU:
			v = le.AppendUint32(nil, l.mtu)
		case getIndex:
			v = le.AppendUint32(nil, l.index)
		case getHardware:
			if c.HidesLinks != nil {
				return -EACCES
			}
			v = append([]byte{1, 0, 2}, make([]byte, 13)...)
			if l.index == 1 {
				v = append(le.AppendUint16(nil, 772), make([]byte, 14)...)
			} else if l.broadcast == ([4]byte{}) { // the mobile network
				v = append(le.AppendUint16(nil, 519), make([]byte, 14)...)
			}
		default:
			return -EPERM // the others change something
		}
		if c.B.MemWrite(at+nameLen, v) != nil {
			return -EFAULT
		}
		return 0
	}
	return -ENODEV
}

// Link is the interface that the phone is in the Internet with, if it is not Wi-Fi with the
// address of Network.
type Link struct {
	Name    string
	Address netip.Addr
	Mobile  bool
}

func (c *Context) link() (name string, mobile bool) {
	if c.Link == nil {
		return "wlan0", false
	}
	return c.Link.Name, c.Link.Mobile
}

// phoneAddress is that of the phone in its network.
func (c *Context) phoneAddress() netip.Addr {
	if c.Link != nil && (c.Net == nil || !c.Net.Address.Is4()) {
		return c.Link.Address
	}
	return c.Net.address()
}
