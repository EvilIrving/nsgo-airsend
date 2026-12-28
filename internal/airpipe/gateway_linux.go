//go:build linux

package airpipe

import (
	"net"
	"os"
)

func systemDefaultGateways() []net.IP {
	raw, err := os.ReadFile("/proc/net/route")
	if err != nil || len(raw) == 0 {
		return nil
	}
	return parseProcNetRoute(raw)
}
