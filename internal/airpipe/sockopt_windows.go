//go:build windows

package airpipe

import "syscall"

func udpSocketControl(_, _ string, c syscall.RawConn) error {
	var out error
	if err := c.Control(func(fd uintptr) {
		h := syscall.Handle(fd)
		if err := syscall.SetsockoptInt(h, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
			out = err
			return
		}
		_ = syscall.SetsockoptInt(h, syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
	}); err != nil {
		return err
	}
	return out
}
