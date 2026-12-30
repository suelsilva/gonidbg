package kernel

import (
	"encoding/binary"
	"net/netip"
	"slices"
)

// Groups of UDP (multicast): what is sent to one goes to the sockets of the guest that
// joined it. Nobody outside hears it, nor is heard.

const (
	ipMulticastIf, ipMulticastLoop, ipAddMembership, ipDropMembership = 32, 34, 35, 36
	v6MulticastLoop, v6JoinGroup, v6LeaveGroup                        = 19, 20, 21
	mcastJoinGroup, mcastLeaveGroup                                   = 42, 45
)

// groupOption is setsockopt for joining and leaving. ok is false for another option.
func (c *Context) groupOption(s *netSocket, kind int, level, name uint64, b []byte) (err int64, ok bool) {
	var group netip.Addr
	join := false
	switch {
	case level == ipprotoIP && (name == ipAddMembership || name == ipDropMembership):
		if len(b) < 8 { // struct ip_mreq, or ip_mreqn
			return -EINVAL, true
		}
		group, join = netip.AddrFrom4([4]byte(b)), name == ipAddMembership
	case level == ipprotoV6 && (name == v6JoinGroup || name == v6LeaveGroup):
		if len(b) < 20 {
			return -EINVAL, true
		}
		group, join = netip.AddrFrom16([16]byte(b)), name == v6JoinGroup
	case (level == ipprotoIP || level == ipprotoV6) && (name == mcastJoinGroup || name == mcastLeaveGroup):
		b = b[min(len(b), int(c.word())):] // the interface comes first
		if len(b) < 128 {
			return -EINVAL, true
		}
		switch int(binary.LittleEndian.Uint16(b)) {
		case afInet:
			group = netip.AddrFrom4([4]byte(b[4:]))
		case afInet6:
			group = netip.AddrFrom16([16]byte(b[8:]))
		}
		if group.Is4() != (level == ipprotoIP) {
			return -EADDRNOTAVAIL, true
		}
		join = name == mcastJoinGroup
	default:
		return 0, false
	}
	if !group.IsMulticast() {
		if join {
			return -EINVAL, true
		}
		return -EADDRNOTAVAIL, true
	}
	i := slices.Index(s.groups, group)
	switch {
	case join && i >= 0:
		return -EADDRINUSE, true
	case join:
		s.groups = append(slices.Clone(s.groups), group)
	case i < 0:
		return -EADDRNOTAVAIL, true
	default:
		s.groups = slices.Delete(slices.Clone(s.groups), i, i+1)
	}
	return 0, true
}

// sendToGroup gives a datagram to every socket at the port of a group, if any has joined it.
func (c *Context) sendToGroup(f *openFile, d []byte, to address) int64 {
	s := f.sock
	group, port := to.Addr().Unmap(), to.Port()
	joined := false
	c.sockets(func(_ *openFile, o *netSocket) bool {
		joined = slices.Contains(o.groups, group)
		return joined
	})
	if !joined {
		return int64(len(d))
	}
	from := s.local
	if from.Addr().IsUnspecified() {
		from.AddrPort = netip.AddrPortFrom(c.sourceFor(s, group), from.Port())
	}
	loop := [2]uint64{ipprotoIP, ipMulticastLoop}
	if group.Is6() {
		loop = [2]uint64{ipprotoV6, v6MulticastLoop}
	}
	// What goes through the loopback interface comes back whatever the option says.
	if b, said := s.options[loop]; said && !from.Addr().Unmap().IsLoopback() && !slices.ContainsFunc(b, func(x byte) bool { return x != 0 }) {
		return int64(len(d))
	}
	c.sockets(func(o *openFile, r *netSocket) bool {
		if o.sockType != sockDgram || r.family == afUnixFamily || !r.local.IsValid() || r.local.Port() != port || r.connected && r.peer.Port() != from.Port() {
			return false
		}
		if ip := r.local.Addr().Unmap(); ip != group && !(ip.IsUnspecified() && (group.Is4() || r.family == afInet6)) {
			return false
		}
		c.deliver(o, from, f, d)
		return false
	})
	return int64(len(d))
}

// sourceFor is the address that a socket sends to a group from: that of the interface that it
// was given for that, or the device's.
func (c *Context) sourceFor(s *netSocket, group netip.Addr) netip.Addr {
	if b := s.options[[2]uint64{ipprotoIP, ipMulticastIf}]; len(b) >= 4 && group.Is4() {
		if len(b) >= 8 { // struct ip_mreqn: the address is after the group
			b = b[4:]
		}
		if ip := netip.AddrFrom4([4]byte(b)); !ip.IsUnspecified() {
			return ip
		}
	}
	return c.ownAddress(s, group)
}
