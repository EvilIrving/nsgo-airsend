//go:build js

package drop

import "syscall"

func reuseControl(_, _ string, _ syscall.RawConn) error { return nil }
