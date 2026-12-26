package main

import (
	"encoding/binary"
	"errors"
	"net"
)

// NETLINK_SOCK_DIAG / SOCK_DIAG_BY_FAMILY constants. Declared locally so
// the parser compiles on every GOOS (Go's syscall package only exports
// NETLINK_SOCK_DIAG on some Linux arches; the numeric values are stable).
const (
	netlinkSockDiag   = 4  // linux/netlink.h NETLINK_SOCK_DIAG
	sockDiagByFamily  = 20 // linux/sock_diag.h SOCK_DIAG_BY_FAMILY
	inetDiagInfo      = 2  // linux/inet_diag.h INET_DIAG_INFO
	inetDiagMsgLen    = 72 // sizeof(struct inet_diag_msg)
	tcpInfoRTTOff     = 68 // offsetof(struct tcp_info, tcpi_rtt); verified against /usr/include/linux/tcp.h
	tcpEstablished    = 1  // linux/tcp.h TCP_ESTABLISHED
	dashboardHTTPPort = 3204
	peerSourceNetlink = "netlink_sock_diag"
	afInet            = 2  // AF_INET
	afInet6           = 10 // AF_INET6
)

var errSockDiagUnavailable = errors.New("NETLINK_SOCK_DIAG unavailable")

// inetDiagSock is one established TCP socket from SOCK_DIAG_BY_FAMILY.
type inetDiagSock struct {
	Family uint8
	State  uint8
	SPort  int
	DPort  int
	Src    [16]byte
	Dst    [16]byte
	RttUs  *uint32 // tcpi_rtt, microseconds; nil if INET_DIAG_INFO was absent
}

func skipNonP2PPort(port int) bool {
	switch port {
	case 53, 80, 443, dashboardHTTPPort:
		return true
	default:
		return false
	}
}

// diagIPString turns an inet_diag address into a canonical IP string.
// IPv4-mapped IPv6 (::ffff:x.x.x.x) is normalized to dotted IPv4.
func diagIPString(family uint8, addr [16]byte) string {
	var ip net.IP
	switch family {
	case afInet:
		ip = net.IPv4(addr[0], addr[1], addr[2], addr[3])
	case afInet6:
		tmp := make(net.IP, net.IPv6len)
		copy(tmp, addr[:])
		ip = tmp
	default:
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.String()
}

func tcpInfoRTT(info []byte) (uint32, bool) {
	if len(info) < tcpInfoRTTOff+4 {
		return 0, false
	}
	return binary.LittleEndian.Uint32(info[tcpInfoRTTOff : tcpInfoRTTOff+4]), true
}

func parseInetDiagAttrs(b []byte) (rttUs *uint32) {
	for len(b) >= 4 {
		nlaLen := int(binary.LittleEndian.Uint16(b[0:2]))
		nlaType := binary.LittleEndian.Uint16(b[2:4]) & 0x3fff
		if nlaLen < 4 || nlaLen > len(b) {
			return
		}
		payload := b[4:nlaLen]
		if nlaType == inetDiagInfo {
			if v, ok := tcpInfoRTT(payload); ok {
				u := v
				rttUs = &u
			}
		}
		aligned := (nlaLen + 3) &^ 3
		if aligned < 4 || aligned > len(b) {
			return
		}
		b = b[aligned:]
	}
	return
}

func parseInetDiagPayload(data []byte) (inetDiagSock, bool) {
	if len(data) < inetDiagMsgLen {
		return inetDiagSock{}, false
	}
	var s inetDiagSock
	s.Family = data[0]
	s.State = data[1]
	s.SPort = int(binary.BigEndian.Uint16(data[4:6]))
	s.DPort = int(binary.BigEndian.Uint16(data[6:8]))
	copy(s.Src[:], data[8:24])
	copy(s.Dst[:], data[24:40])
	s.RttUs = parseInetDiagAttrs(data[inetDiagMsgLen:])
	return s, true
}

func rttMsFromUs(us uint32) *float64 {
	v := float64(us) / 1000.0
	return &v
}

func peerBundleFromDiag(socks []inetDiagSock) peerBundle {
	seen := make(map[pkey]rawPeer, len(socks))
	for _, s := range socks {
		if s.State != 0 && s.State != tcpEstablished {
			continue
		}
		ip := diagIPString(s.Family, s.Dst)
		if ip == "" || skipPeerIP(ip) || skipNonP2PPort(s.DPort) || skipNonP2PPort(s.SPort) {
			continue
		}
		p := rawPeer{
			IP:        ip,
			Port:      s.DPort,
			LocalPort: s.SPort,
			Direction: "",
			State:     "established",
		}
		if s.RttUs != nil {
			p.RttMs = rttMsFromUs(*s.RttUs)
		}
		k := pkey{ip: ip, port: s.DPort, dir: ""}
		if prev, ok := seen[k]; ok {
			if prev.RttMs == nil && p.RttMs != nil {
				seen[k] = p
			}
			continue
		}
		seen[k] = p
	}
	list := enrichRawPeers(seen, peerSourceNetlink)
	outCnt, inCnt := countDirs(list)
	age := int64(0)
	return peerBundle{
		List:   list,
		Median: medianRTT(list),
		Out:    outCnt,
		In:     inCnt,
		AgeSec: &age,
		Source: peerSourceNetlink,
	}
}

func collectNetlinkRTT() peerBundle {
	socks, err := dumpEstablishedTCP()
	if err != nil {
		return peerBundle{List: []peerEntry{}}
	}
	return peerBundleFromDiag(socks)
}

// pickPeerBundle prefers a live NETLINK_SOCK_DIAG dump when it actually
// saw sockets (shared netns with Amaru) or when there is no snapshot to
// fall back to. Empty successful dumps on a developer laptop still yield
// to peers-snapshot.json so standalone tests keep their fixtures.
func pickPeerBundle(live, snap peerBundle, fromLogs, roles []peerEntry) peerBundle {
	if live.Source == peerSourceNetlink && (len(live.List) > 0 || snap.Source == "") {
		return mergePeerBundlesWithRoles(live, fromLogs, roles)
	}
	return mergePeerBundlesWithRoles(snap, fromLogs, roles)
}
