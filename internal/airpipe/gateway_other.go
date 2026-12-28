//go:build !darwin && !linux && !windows

package airpipe

import "net"

func systemDefaultGateways() []net.IP {
	return nil
}
