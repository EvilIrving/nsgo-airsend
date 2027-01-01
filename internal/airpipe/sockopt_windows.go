//go:build windows

package airpipe

import "syscall"

func udpSocketControl(_, _ string, c syscall.RawConn) error {
	// Do NOT set SO_REUSEADDR on Windows UDP discovery sockets: on WinSock,
	// SO_REUSEADDR permits another local process to bind the same UDP port
	// and intercept discovery beacons. radar.Start() already falls back to :0
	// cleanly when :53319 is occupied.
	return c.Control(func(fd uintptr) {
		h := syscall.Handle(fd)
		_ = syscall.SetsockoptInt(h, syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
	})
}
