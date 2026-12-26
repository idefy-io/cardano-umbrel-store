//go:build linux

package main

import (
	"encoding/binary"
	"syscall"
	"time"
)

// dumpEstablishedTCP queries AF_NETLINK NETLINK_SOCK_DIAG (SOCK_DIAG_BY_FAMILY)
// for established TCP sockets over AF_INET and AF_INET6, requesting
// INET_DIAG_INFO (struct tcp_info) via idiag_ext = 1 << (INET_DIAG_INFO - 1).
func dumpEstablishedTCP() ([]inetDiagSock, error) {
	var out []inetDiagSock
	var inetErr error
	for _, fam := range []uint8{afInet, afInet6} {
		socks, err := sockDiagDumpFamily(fam)
		if err != nil {
			if fam == afInet {
				inetErr = err
			}
			continue
		}
		out = append(out, socks...)
	}
	if inetErr != nil && len(out) == 0 {
		return nil, inetErr
	}
	return out, nil
}

func encodeSockDiagRequest(family uint8, seq uint32) []byte {
	const reqV2Len = 56 // sizeof(struct inet_diag_req_v2)
	b := make([]byte, syscall.NLMSG_HDRLEN+reqV2Len)
	binary.LittleEndian.PutUint32(b[0:4], uint32(len(b)))
	binary.LittleEndian.PutUint16(b[4:6], sockDiagByFamily)
	binary.LittleEndian.PutUint16(b[6:8], syscall.NLM_F_REQUEST|syscall.NLM_F_DUMP)
	binary.LittleEndian.PutUint32(b[8:12], seq)
	b[16] = family
	b[17] = syscall.IPPROTO_TCP
	b[18] = 1 << (inetDiagInfo - 1) // idiag_ext requests INET_DIAG_INFO
	b[19] = 0
	binary.LittleEndian.PutUint32(b[20:24], 1<<tcpEstablished)
	return b
}

func sockDiagDumpFamily(family uint8) ([]inetDiagSock, error) {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, netlinkSockDiag)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fd)

	tv := syscall.NsecToTimeval(int64(2 * time.Second))
	if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv); err != nil {
		return nil, err
	}

	sa := &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}
	if err := syscall.Bind(fd, sa); err != nil {
		return nil, err
	}

	const seq = 1
	if err := syscall.Sendto(fd, encodeSockDiagRequest(family, seq), 0, sa); err != nil {
		return nil, err
	}

	var socks []inetDiagSock
	buf := make([]byte, 65536)
	for {
		n, _, err := syscall.Recvfrom(fd, buf, 0)
		if err != nil {
			return nil, err
		}
		if n < syscall.NLMSG_HDRLEN {
			return nil, errSockDiagUnavailable
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			switch m.Header.Type {
			case syscall.NLMSG_DONE:
				return socks, nil
			case syscall.NLMSG_ERROR:
				if len(m.Data) < 4 {
					return nil, errSockDiagUnavailable
				}
				errno := int32(binary.LittleEndian.Uint32(m.Data[:4]))
				if errno == 0 {
					continue
				}
				return nil, syscall.Errno(-errno)
			case sockDiagByFamily:
				if s, ok := parseInetDiagPayload(m.Data); ok {
					socks = append(socks, s)
				}
			}
		}
	}
}
