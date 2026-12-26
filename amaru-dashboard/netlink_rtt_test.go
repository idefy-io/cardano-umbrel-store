package main

import (
	"encoding/binary"
	"net"
	"testing"
)

func encodeNLA(typ uint16, payload []byte) []byte {
	nlaLen := 4 + len(payload)
	aligned := (nlaLen + 3) &^ 3
	b := make([]byte, aligned)
	binary.LittleEndian.PutUint16(b[0:2], uint16(nlaLen))
	binary.LittleEndian.PutUint16(b[2:4], typ)
	copy(b[4:], payload)
	return b
}

func tcpInfoWithRTT(us uint32) []byte {
	info := make([]byte, tcpInfoRTTOff+4)
	binary.LittleEndian.PutUint32(info[tcpInfoRTTOff:], us)
	return info
}

func inetDiagMsg(family uint8, sport, dport uint16, src, dst net.IP) []byte {
	msg := make([]byte, inetDiagMsgLen)
	msg[0] = family
	msg[1] = tcpEstablished
	binary.BigEndian.PutUint16(msg[4:6], sport)
	binary.BigEndian.PutUint16(msg[6:8], dport)
	if family == afInet {
		copy(msg[8:12], src.To4())
		copy(msg[24:28], dst.To4())
	} else {
		copy(msg[8:24], src.To16())
		copy(msg[24:40], dst.To16())
	}
	return msg
}

func ip4addr(s string) (a [16]byte) {
	copy(a[:], net.ParseIP(s).To4())
	return
}

func TestParseInetDiagAFINETWithTCPInfo(t *testing.T) {
	msg := inetDiagMsg(afInet, 45001, 3001, net.ParseIP("10.0.0.1"), net.ParseIP("138.201.10.22"))
	payload := append(msg, encodeNLA(inetDiagInfo, tcpInfoWithRTT(12500))...)
	sock, ok := parseInetDiagPayload(payload)
	if !ok {
		t.Fatal("parse failed")
	}
	if sock.Family != afInet || sock.State != tcpEstablished {
		t.Fatalf("hdr family=%d state=%d", sock.Family, sock.State)
	}
	if sock.SPort != 45001 || sock.DPort != 3001 {
		t.Fatalf("ports local=%d remote=%d", sock.SPort, sock.DPort)
	}
	if got := diagIPString(sock.Family, sock.Dst); got != "138.201.10.22" {
		t.Fatalf("dst %q", got)
	}
	if sock.RttUs == nil || *sock.RttUs != 12500 {
		t.Fatalf("tcpi_rtt %+v", sock.RttUs)
	}
	if ms := rttMsFromUs(*sock.RttUs); ms == nil || *ms != 12.5 {
		t.Fatalf("ms %+v", ms)
	}
}

func TestParseInetDiagAFINET6WithTCPInfo(t *testing.T) {
	src := net.ParseIP("2001:db8::1")
	dst := net.ParseIP("2a0a:8dc0:705f::a")
	msg := inetDiagMsg(afInet6, 47108, 3001, src, dst)
	payload := append(msg, encodeNLA(inetDiagInfo, tcpInfoWithRTT(42000))...)
	sock, ok := parseInetDiagPayload(payload)
	if !ok {
		t.Fatal("parse failed")
	}
	if got := diagIPString(sock.Family, sock.Dst); got != "2a0a:8dc0:705f::a" {
		t.Fatalf("dst %q", got)
	}
	if sock.DPort != 3001 || sock.SPort != 47108 {
		t.Fatalf("ports %+v", sock)
	}
	if sock.RttUs == nil || *sock.RttUs != 42000 {
		t.Fatalf("tcpi_rtt %+v", sock.RttUs)
	}
}

func TestDiagIPStringNormalizesIPv4MappedIPv6(t *testing.T) {
	mapped := net.ParseIP("::ffff:138.201.10.22")
	if mapped == nil {
		t.Fatal("parse mapped")
	}
	var addr [16]byte
	copy(addr[:], mapped.To16())
	got := diagIPString(afInet6, addr)
	if got != "138.201.10.22" {
		t.Fatalf("mapped IPv6 should become IPv4, got %q", got)
	}
}

func TestParseInetDiagIPv4MappedIPv6Peer(t *testing.T) {
	src := net.ParseIP("::ffff:10.0.0.1")
	dst := net.ParseIP("::ffff:54.81.20.11")
	msg := inetDiagMsg(afInet6, 45002, 3001, src, dst)
	payload := append(msg, encodeNLA(inetDiagInfo, tcpInfoWithRTT(28000))...)
	sock, ok := parseInetDiagPayload(payload)
	if !ok {
		t.Fatal("parse failed")
	}
	if got := diagIPString(sock.Family, sock.Dst); got != "54.81.20.11" {
		t.Fatalf("mapped dst %q", got)
	}
}

func TestTCPInfoRTTOffsetIs68(t *testing.T) {
	if tcpInfoRTTOff != 68 {
		t.Fatalf("tcpi_rtt offset must be 68, got %d", tcpInfoRTTOff)
	}
	buf := make([]byte, 72)
	binary.LittleEndian.PutUint32(buf[68:72], 999)
	v, ok := tcpInfoRTT(buf)
	if !ok || v != 999 {
		t.Fatalf("offset 68: ok=%v v=%d", ok, v)
	}
	if _, ok := tcpInfoRTT(buf[:71]); ok {
		t.Fatal("short tcp_info must not yield a fake RTT")
	}
}

func TestSkipNonP2PPort(t *testing.T) {
	for _, p := range []int{53, 80, 443, 3204} {
		if !skipNonP2PPort(p) {
			t.Fatalf("port %d should be skipped", p)
		}
	}
	if skipNonP2PPort(3001) || skipNonP2PPort(51200) {
		t.Fatal("Cardano P2P ports must not be skipped")
	}
}

func TestPeerBundleFromDiagFiltersAndMedian(t *testing.T) {
	rtt42 := uint32(42000)
	rtt28 := uint32(28000)
	socks := []inetDiagSock{
		{Family: afInet, State: tcpEstablished, DPort: 3001, Dst: ip4addr("127.0.0.1"), RttUs: &rtt42},
		{Family: afInet, State: tcpEstablished, DPort: 443, Dst: ip4addr("1.1.1.1"), RttUs: &rtt42},
		{Family: afInet, State: tcpEstablished, DPort: 3204, Dst: ip4addr("8.8.8.8"), RttUs: &rtt42},
		{Family: afInet, State: tcpEstablished, SPort: 3204, DPort: 44112, Dst: ip4addr("9.9.9.9"), RttUs: &rtt42},
		{Family: afInet, State: tcpEstablished, DPort: 3001, Dst: ip4addr("10.0.0.4"), RttUs: &rtt42},
		{Family: afInet, State: tcpEstablished, DPort: 3001, Dst: ip4addr("138.201.10.22"), RttUs: &rtt42},
		{Family: afInet, State: tcpEstablished, DPort: 3001, Dst: ip4addr("54.81.20.11"), RttUs: &rtt28},
		{Family: afInet6, State: tcpEstablished, DPort: 51200, Dst: func() (a [16]byte) {
			copy(a[:], net.ParseIP("::ffff:65.21.99.4").To16())
			return
		}()},
	}
	b := peerBundleFromDiag(socks)
	if b.Source != peerSourceNetlink {
		t.Fatalf("source %q", b.Source)
	}
	if len(b.List) != 3 {
		t.Fatalf("expected 3 public P2P peers, got %d: %+v", len(b.List), b.List)
	}
	if b.Median == nil || *b.Median != 35.0 {
		t.Fatalf("median of 42ms and 28ms should be 35, got %+v", b.Median)
	}
	seen := map[string]bool{}
	for _, p := range b.List {
		seen[p.IP] = true
		if p.Source != peerSourceNetlink {
			t.Fatalf("peer source %q", p.Source)
		}
	}
	if !seen["138.201.10.22"] || !seen["54.81.20.11"] || !seen["65.21.99.4"] {
		t.Fatalf("missing public peers: %+v", seen)
	}
}

func TestPeerBundleFromDiagEmptyDoesNotInventPeers(t *testing.T) {
	b := peerBundleFromDiag(nil)
	if b.Source != peerSourceNetlink || len(b.List) != 0 {
		t.Fatalf("empty dump must stay empty: %+v", b)
	}
	if b.Median != nil {
		t.Fatalf("no RTT samples => median nil, got %+v", b.Median)
	}
}

func TestPickPeerBundlePrefersNetlinkWithRTTAndJoinsHandshake(t *testing.T) {
	rtt := 12.5
	age := int64(0)
	live := peerBundle{
		List: []peerEntry{{
			IP:        "138.201.10.22",
			Port:      3001,
			Direction: "",
			RttMs:     &rtt,
			State:     "established",
		}},
		Source: peerSourceNetlink,
		AgeSec: &age,
		Median: &rtt,
	}
	snapAge := int64(2)
	snap := peerBundle{
		List: []peerEntry{{
			IP:        "54.81.20.11",
			Port:      3001,
			Direction: "out",
		}},
		Source: "proc_net_tcp",
		AgeSec: &snapAge,
	}
	roles := []peerEntry{{IP: "138.201.10.22", Port: 3001, Direction: "out"}}
	got := pickPeerBundle(live, snap, nil, roles)
	if got.Source != peerSourceNetlink || len(got.List) != 1 {
		t.Fatalf("netlink must win over snapshot: %+v", got)
	}
	if got.List[0].IP != "138.201.10.22" {
		t.Fatalf("must not leak snapshot peer: %+v", got.List)
	}
	if got.List[0].Direction != "out" {
		t.Fatalf("handshake initiator must join as out, got %q", got.List[0].Direction)
	}
	if got.List[0].RttMs == nil || *got.List[0].RttMs != 12.5 {
		t.Fatalf("kernel RTT must be kept: %+v", got.List[0].RttMs)
	}
	if got.Out != 1 || got.In != 0 {
		t.Fatalf("counts out=%d in=%d", got.Out, got.In)
	}
}

func TestPickPeerBundleEmptyNetlinkFallsBackToSnapshot(t *testing.T) {
	age := int64(0)
	live := peerBundle{List: []peerEntry{}, Source: peerSourceNetlink, AgeSec: &age}
	snapAge := int64(3)
	snap := peerBundle{
		List:   []peerEntry{{IP: "54.81.20.11", Port: 3001, Direction: "out"}},
		Source: "proc_net_tcp",
		AgeSec: &snapAge,
	}
	got := pickPeerBundle(live, snap, nil, nil)
	if got.Source != "proc_net_tcp" || len(got.List) != 1 {
		t.Fatalf("standalone tests must keep snapshot fixture: %+v", got)
	}
}

func TestPickPeerBundleNetlinkUnavailableFallsBackToLogs(t *testing.T) {
	got := pickPeerBundle(peerBundle{}, peerBundle{}, []peerEntry{{
		IP: "138.201.10.22", Port: 3001, Direction: "out",
	}}, nil)
	if got.Source != "amaru.ndjson" || len(got.List) != 1 {
		t.Fatalf("no netlink + no snapshot => logs: %+v", got)
	}
}

func TestPickPeerBundleEmptyLiveWithoutSnapshotStaysEmpty(t *testing.T) {
	age := int64(0)
	live := peerBundle{List: []peerEntry{}, Source: peerSourceNetlink, AgeSec: &age}
	got := pickPeerBundle(live, peerBundle{}, []peerEntry{{
		IP: "138.201.10.22", Port: 3001, Direction: "out",
	}}, nil)
	if got.Source != peerSourceNetlink || len(got.List) != 0 {
		t.Fatalf("zero connected peers must not leak log IPs when netlink is live: %+v", got)
	}
}
