//go:build linux

package main

import (
	"io"
	"net"
	"strconv"
	"testing"
	"time"
)

func TestLiveNetlinkSockDiagReadsLoopbackRTT(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}

	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			accepted <- nil
			return
		}
		accepted <- c
		_, _ = io.Copy(io.Discard, c)
	}()

	conn, err := net.DialTimeout("tcp4", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	srv := <-accepted
	if srv != nil {
		defer srv.Close()
	}

	deadline := time.Now().Add(2 * time.Second)
	var found *inetDiagSock
	for time.Now().Before(deadline) {
		_, _ = conn.Write([]byte("ping"))
		if srv != nil {
			_, _ = srv.Write([]byte("pong"))
		}
		time.Sleep(20 * time.Millisecond)
		socks, err := dumpEstablishedTCP()
		if err != nil {
			t.Fatalf("unprivileged NETLINK_SOCK_DIAG dump: %v", err)
		}
		for i := range socks {
			s := &socks[i]
			local := diagIPString(s.Family, s.Src)
			remote := diagIPString(s.Family, s.Dst)
			loop := local == "127.0.0.1" && remote == "127.0.0.1"
			match := (s.SPort == port || s.DPort == port) && loop
			if !match {
				continue
			}
			if s.RttUs != nil {
				found = s
				break
			}
		}
		if found != nil {
			break
		}
	}

	if found == nil {
		t.Fatalf("NETLINK_SOCK_DIAG did not return a live established loopback socket on port %d with INET_DIAG_INFO tcpi_rtt", port)
	}
	if found.RttUs == nil {
		t.Fatal("tcpi_rtt attribute missing on live socket")
	}
	t.Logf("live loopback tcpi_rtt=%d us (%.3f ms) sport=%d dport=%d", *found.RttUs, float64(*found.RttUs)/1000.0, found.SPort, found.DPort)
}
