//go:build windows

package main

import (
	"context"
	"fmt"
	"net"
	"syscall"
)

// openBroadcastSocket binds to 0.0.0.0:<port> with SO_REUSEADDR so multiple peers
// on the same Windows host can share the port and receive broadcasts.
func openBroadcastSocket(port int) (*net.UDPConn, error) {
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var optErr error
			err := c.Control(func(fd uintptr) {
				optErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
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

// openPeerSocket binds to an exclusive predictable port in [basePort+1..basePort+20]
// (falling back to 0.0.0.0:0) with SO_BROADCAST enabled.
func openPeerSocket(basePort int) (*net.UDPConn, error) {
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var optErr error
			err := c.Control(func(fd uintptr) {
				optErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
			})
			if err != nil {
				return err
			}
			return optErr
		},
	}

	if basePort > 0 && basePort <= 65514 {
		for p := basePort + 1; p <= basePort+20; p++ {
			pc, err := lc.ListenPacket(context.Background(), "udp4", fmt.Sprintf("0.0.0.0:%d", p))
			if err == nil {
				return pc.(*net.UDPConn), nil
			}
		}
	}

	pc, err := lc.ListenPacket(context.Background(), "udp4", "0.0.0.0:0")
	if err != nil {
		return nil, err
	}
	return pc.(*net.UDPConn), nil
}
