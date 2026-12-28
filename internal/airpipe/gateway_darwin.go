//go:build darwin

package airpipe

import (
	"net"
	"syscall"

	"golang.org/x/net/route"
)

func systemDefaultGateways() []net.IP {
	rib, err := route.FetchRIB(syscall.AF_INET, route.RIBTypeRoute, 0)
	if err != nil || len(rib) == 0 {
		return nil
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, rib)
	if err != nil {
		return nil
	}
	var out []net.IP
	seen := map[string]bool{}
	for _, m := range msgs {
		rm, ok := m.(*route.RouteMessage)
		if !ok || rm.Err != nil {
			continue
		}
		if rm.Flags&(syscall.RTF_UP|syscall.RTF_GATEWAY) != syscall.RTF_UP|syscall.RTF_GATEWAY {
			continue
		}
		if len(rm.Addrs) <= syscall.RTAX_GATEWAY {
			continue
		}
		dst, ok := rm.Addrs[syscall.RTAX_DST].(*route.Inet4Addr)
		if !ok || dst.IP != ([4]byte{}) {
			continue
		}
		if len(rm.Addrs) > syscall.RTAX_NETMASK && rm.Addrs[syscall.RTAX_NETMASK] != nil {
			mask, ok := rm.Addrs[syscall.RTAX_NETMASK].(*route.Inet4Addr)
			if !ok || mask.IP != ([4]byte{}) {
				continue
			}
		}
		gw, ok := rm.Addrs[syscall.RTAX_GATEWAY].(*route.Inet4Addr)
		if !ok {
			continue
		}
		ip := net.IPv4(gw.IP[0], gw.IP[1], gw.IP[2], gw.IP[3]).To4()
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
