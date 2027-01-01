package airpipe

import (
	"net"
	"runtime"
	"strings"
	"sync"
)

const (
	LinkUSB     = "usb"
	LinkDirect  = "direct"
	LinkLAN     = "lan"
	LinkOverlay = "overlay"
)

var (
	usbPortsMu        sync.RWMutex
	usbForwardedPorts = map[int]int{}
)

func registerUSBForwardedPort(port int) {
	if port <= 0 || port > 65535 {
		return
	}
	usbPortsMu.Lock()
	usbForwardedPorts[port]++
	usbPortsMu.Unlock()
}

func unregisterUSBForwardedPort(port int) {
	if port <= 0 || port > 65535 {
		return
	}
	usbPortsMu.Lock()
	if n := usbForwardedPorts[port]; n <= 1 {
		delete(usbForwardedPorts, port)
	} else {
		usbForwardedPorts[port] = n - 1
	}
	usbPortsMu.Unlock()
}

func isUSBForwardedPort(port int) bool {
	if port <= 0 || port > 65535 {
		return false
	}
	usbPortsMu.RLock()
	ok := usbForwardedPorts[port] > 0
	usbPortsMu.RUnlock()
	return ok
}

// IsAuthenticatedUSBBridgePeer reports whether p is connected over an authorized
// USB ADB loopback bridge (an explicit adbBridge forwarded port on desktop, or a
// loopback adbd socket on a physical Android device). Unlike PeerLinkKind, it never
// matches synthetic 127.0.0.1 sockets in desktop unit tests that did not pass through adbBridge.
func IsAuthenticatedUSBBridgePeer(p PeerInfo) bool {
	host := strings.TrimSpace(p.IP)
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return false
	}
	return isUSBForwardedPort(p.ListenPort) || runtime.GOOS == "android"
}

// PeerLinkKind classifies an active PeerSession's transport path for platform-differentiated UI cues:
//   - LinkUSB:     wired USB ADB loopback tunnel (127.0.0.1 / ::1 via ADB forward or with an Android peer)
//   - LinkDirect:  Apple Wireless Direct Link / Low-Latency WLAN peer-to-peer Wi-Fi (awdl* / llw*)
//   - LinkOverlay: Tailscale / WireGuard / ZeroTier / CGNAT overlay mesh
//   - LinkLAN:     standard physical Wi-Fi, Ethernet, or Personal Hotspot subnet
func PeerLinkKind(p PeerInfo) string {
	raw := strings.TrimSpace(p.IP)
	if IsDirectP2PZoneHost(raw) {
		return LinkDirect
	}
	host := raw
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		if isUSBForwardedPort(p.ListenPort) || strings.EqualFold(strings.TrimSpace(p.Platform), "Android") || runtime.GOOS == "android" {
			return LinkUSB
		}
		return LinkDirect
	}
	if ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			if isCGNATOrTailnetIPv4(ip4) {
				return LinkOverlay
			}
		} else if isTailscaleULA(ip) {
			return LinkOverlay
		}
	}
	return LinkLAN
}

// SetLowPowerMode toggles relaxed background heartbeat cadence when a mobile device screen sleeps
// or enters background idle state, cutting radio wakeups while keeping persistent tunnels alive.
func (b *Bus) SetLowPowerMode(on bool) {
	if b == nil {
		return
	}
	wasLow := b.lowPower.Swap(on)
	if wasLow && !on {
		b.pingActiveSessions()
	}
}

func (b *Bus) LowPowerMode() bool {
	if b == nil {
		return false
	}
	return b.lowPower.Load()
}
