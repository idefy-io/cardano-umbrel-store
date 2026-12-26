//go:build !linux

package main

func dumpEstablishedTCP() ([]inetDiagSock, error) {
	return nil, errSockDiagUnavailable
}
