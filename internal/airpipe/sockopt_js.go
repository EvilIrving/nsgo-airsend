//go:build js

package airpipe

import "syscall"

func udpSocketControl(_, _ string, _ syscall.RawConn) error { return nil }
