//go:build !windows

package main

import (
	"context"
	"fmt"
	"net"
	"runtime"
	"syscall"
)

func soReusePort() int {
	switch runtime.GOOS {
	case "darwin", "freebsd", "netbsd", "openbsd":
		return 0x0200
	default:
		return 15 // Linux SO_REUSEPORT
	}
}

// openBroadcastSocket binds to 0.0.0.0:<port> with SO_REUSEADDR and SO_REUSEPORT
// so multiple peers on the same computer can share the port and all receive broadcasts.
func openBroadcastSocket(port int) (*net.UDPConn, error) {
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var optErr error
			err := c.Control(func(fd uintptr) {
				if err := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
					optErr = err
					return
				}
				optErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soReusePort(), 1)
			})
			if err != nil {
				return err
			}
			return optErr
		},
	}

	pc, err := lc.ListenPacket(context.Background(), "udp4", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return nil, err
	}
	return pc.(*net.UDPConn), nil
}

// openPeerSocket binds to 0.0.0.0:0 (random free port) with SO_BROADCAST enabled.
// Every peer uses this socket to send all packets and receive unicast replies / private messages.
func openPeerSocket() (*net.UDPConn, error) {
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var optErr error
			err := c.Control(func(fd uintptr) {
				optErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
			})
			if err != nil {
				return err
			}
			return optErr
		},
	}

	pc, err := lc.ListenPacket(context.Background(), "udp4", "0.0.0.0:0")
	if err != nil {
		return nil, err
	}
	return pc.(*net.UDPConn), nil
}
