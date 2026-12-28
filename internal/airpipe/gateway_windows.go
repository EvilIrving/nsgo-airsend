//go:build windows

package airpipe

import (
	"net"
	"syscall"
	"unsafe"
)

var (
	iphlpapiDLL           = syscall.NewLazyDLL("iphlpapi.dll")
	procGetIpForwardTable = iphlpapiDLL.NewProc("GetIpForwardTable")
)

func systemDefaultGateways() []net.IP {
	if err := procGetIpForwardTable.Find(); err != nil {
		return nil
	}
	var size uint32
	r1, _, _ := procGetIpForwardTable.Call(0, uintptr(unsafe.Pointer(&size)), 0)
	if r1 != uintptr(syscall.ERROR_INSUFFICIENT_BUFFER) || size < 4 || size > 512<<10 {
		return nil
	}
	words := make([]uint32, (size+3)/4)
	r1, _, _ = procGetIpForwardTable.Call(
		uintptr(unsafe.Pointer(&words[0])),
		uintptr(unsafe.Pointer(&size)),
		0,
	)
	if r1 != 0 {
		return nil
	}
	const rowWords = 14 // sizeof(MIB_IPFORWARDROW) / sizeof(uint32)
	count := int(words[0])
	if count <= 0 || 1+count*rowWords > len(words) {
		return nil
	}
	var out []net.IP
	seen := map[string]bool{}
	for i := 0; i < count; i++ {
		base := 1 + i*rowWords
		dest := words[base+0]
		mask := words[base+1]
		nextHop := words[base+3]
		fwdType := words[base+5]
		// Default route 0.0.0.0/0, excluding MIB_IPROUTE_TYPE_INVALID (2)
		if dest != 0 || mask != 0 || nextHop == 0 || fwdType == 2 {
			continue
		}
		ip := net.IPv4(byte(nextHop), byte(nextHop>>8), byte(nextHop>>16), byte(nextHop>>24)).To4()
		if ip == nil || ip.IsUnspecified() || ip.IsLoopback() {
			continue
		}
		s := ip.String()
		if !seen[s] {
			seen[s] = true
			out = append(out, ip)
		}
	}
	return out
}
