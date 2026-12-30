package kernel

import (
	"bufio"
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Services of the system that programs reach through Unix sockets.

const dnsSocket = "/dev/socket/dnsproxyd"

// service gives what answers at a path, or nil if nothing does.
func (c *Context) service(path string, kind int) func() net.Conn {
	switch {
	case path == dnsSocket && kind == sockStream && c.Net != nil:
		return func() net.Conn {
			guest, server := net.Pipe()
			go c.Net.names(server)
			return guest
		}
	case path == "/dev/socket/logdw" && kind == sockDgram:
		return func() net.Conn {
			guest, server := net.Pipe()
			go func() { // what liblog writes by itself is lost
				for b := make([]byte, 64<<10); ; {
					if _, err := server.Read(b); err != nil {
						server.Close()
						return
					}
				}
			}()
			return guest
		}
	}
	return nil
}

// OpenNames connects to what finds the addresses of names, as libnetd_client does, and
// gives the descriptor, or -1.
func (c *Context) OpenNames() int64 {
	if c.Net == nil {
		return -1
	}
	fd := c.openSocket(afUnixFamily, sockStream, 0, 0)
	f := c.fdTable()[int32(fd)]
	set(&c.cloexec, int32(fd), true)
	f.sock.connected, f.sock.peer = true, address{path: dnsSocket}
	serve := c.service(dnsSocket, sockStream)
	f.sock.out = newOutside(c.netWake(), false, func(context.Context) (net.Conn, error) { return serve(), nil })
	return fd
}

// names is the side of netd in the protocol that bionic's getaddrinfo and gethostbyname
// use: a line of words that ends in a zero, and an answer in numbers of 32 bits with the
// most significant byte first.
func (n *Network) names(conn net.Conn) {
	defer conn.Close()
	line, err := bufio.NewReader(conn).ReadString(0)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	answer := []byte("401\x00\x00\x00\x00\x00") // DnsProxyOperationFailed
	word := strings.Fields(strings.TrimSuffix(line, "\x00"))
	number := func(i int) int {
		if i >= len(word) {
			return 0
		}
		v, _ := strconv.Atoi(word[i])
		return v
	}
	switch {
	case len(word) >= 7 && word[0] == "getaddrinfo":
		if list := n.addrinfo(ctx, word[1], word[2], number(3), number(4), number(5), number(6)); list != nil {
			answer = append([]byte("222\x00"), list...)
		}
	case len(word) >= 4 && word[0] == "gethostbyname" && (number(3) == afInet || number(3) == afInet6):
		if ips := n.lookup(ctx, word[2], number(3)); len(ips) > 0 {
			answer = append([]byte("222\x00"), hostent(word[2], ips)...)
		}
	case len(word) >= 5 && word[0] == "gethostbyaddr" && n.Resolve == nil:
		ip, err := netip.ParseAddr(word[1])
		if _, six := n.address6(); err != nil || !ip.Is4() && !six {
			break
		}
		if names, err := net.DefaultResolver.LookupAddr(ctx, ip.String()); err == nil && len(names) > 0 {
			answer = append([]byte("222\x00"), hostent(strings.TrimSuffix(names[0], "."), []netip.Addr{ip})...)
		}
	}
	_, _ = conn.Write(answer)
}

// lookup gives the addresses of a name that there is a route to, of a family if it is not 0.
// Those of IPv6 come first, as RFC 6724 has them.
func (n *Network) lookup(ctx context.Context, host string, family int) []netip.Addr {
	_, six := n.address6()
	if family == afInet6 && !six {
		return nil
	}
	if strings.EqualFold(host, "localhost") {
		if family == afInet6 {
			return []netip.Addr{netip.IPv6Loopback()}
		}
		return []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, 1})}
	}
	var all []netip.Addr
	var err error
	if n.Resolve != nil {
		all, err = n.Resolve(ctx, host)
	} else {
		all, err = net.DefaultResolver.LookupNetIP(ctx, map[bool]string{true: "ip", false: "ip4"}[six], host)
	}
	if n.Log != nil {
		n.Log("dns", host, err)
	}
	var ips, old []netip.Addr
	for _, ip := range all {
		switch ip = ip.Unmap(); {
		case ip.Is4() && family != afInet6:
			old = append(old, ip)
		case ip.Is6() && six && family != afInet:
			ips = append(ips, ip)
		}
	}
	return append(ips, old...)
}

func (n *Network) addrinfo(ctx context.Context, host, service string, flags, family, kind, proto int) []byte {
	const numericService, canonical = 8, 2
	if flags == -1 && family == -1 { // no hints
		flags, family, kind, proto = 0, 0, 0, 0
	}
	if family != 0 && family != afInet && family != afInet6 {
		return nil
	}
	var ips []netip.Addr
	if ips = n.lookup(ctx, host, family); len(ips) == 0 {
		return nil
	}
	be := binary.BigEndian
	var b []byte
	for _, x := range [][2]int{{sockDgram, ipprotoUDP}, {sockStream, ipprotoTCP}, {sockRaw, 0}} {
		if kind != 0 && kind != x[0] || proto != 0 && x[1] != 0 && proto != x[1] || x[0] == sockRaw && service != "^" {
			continue
		}
		port := 0
		if service != "^" {
			var err error
			if port, err = strconv.Atoi(service); err != nil {
				if flags&numericService != 0 {
					return nil
				}
				if port, err = net.LookupPort(map[int]string{sockDgram: "udp", sockStream: "tcp"}[x[0]], service); err != nil {
					continue
				}
			}
		}
		if x[1] == 0 {
			x[1] = proto
		}
		for i, ip := range ips {
			of := afInet
			if ip.Is6() {
				of = afInet6
			}
			sockaddr := address{AddrPort: netip.AddrPortFrom(ip, uint16(port))}.bytes(of)
			for _, v := range []int{1, flags, of, x[0], x[1], len(sockaddr)} {
				b = be.AppendUint32(b, uint32(v))
			}
			b = append(b, sockaddr...)
			if flags&canonical != 0 && i == 0 {
				b = append(be.AppendUint32(b, uint32(len(host)+1)), host+"\x00"...)
			} else {
				b = be.AppendUint32(b, 0)
			}
		}
	}
	if b == nil {
		return nil
	}
	return be.AppendUint32(b, 0)
}

func hostent(name string, ips []netip.Addr) []byte {
	be := binary.BigEndian
	b := append(be.AppendUint32(nil, uint32(len(name)+1)), name+"\x00"...)
	family, size := uint32(afInet), 4
	if len(ips) > 0 && ips[0].Is6() {
		family, size = afInet6, 16
	}
	b = be.AppendUint32(be.AppendUint32(be.AppendUint32(b, 0), family), uint32(size)) // no aliases; the type and length of an address
	for _, ip := range ips {
		b = append(append(be.AppendUint32(b, 16), ip.AsSlice()...), make([]byte, 16-size)...) // each in the space of the longest
	}
	return be.AppendUint32(b, 0)
}
