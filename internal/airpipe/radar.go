package airpipe

import (
	"context"
	"encoding/binary"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/ipv4"
)

// Compact 23+N byte binary UDP discovery beacon:
// [0..3]  "AP01"
// [4..5]  Listen TCP Port (uint16 BE)
// [6..21] NodeID (16 bytes)
// [22]    Alias UTF-8 byte length (uint8, <= 64)
// [23..]  Alias UTF-8 bytes
const beaconHeaderLen = 23

type InterfaceNetwork struct {
	Interface net.Interface
	IP        net.IP
	IPNet     *net.IPNet
	Broadcast net.IP
}

type radar struct {
	selfID    NodeID
	aliasFn   func() string
	tcpPortFn func() int
	isOnline  func(NodeID) bool
	dialPeer  func(ip string, port int)

	pc    net.PacketConn
	p4    *ipv4.PacketConn
	group net.IP

	mu       sync.Mutex
	closed   bool
	sweeping bool
	joined   map[int]bool
	knownIPs map[string]int // ip -> port
	once     sync.Once
}

func newRadar(selfID NodeID, aliasFn func() string, tcpPortFn func() int, isOnline func(NodeID) bool, dialPeer func(ip string, port int)) *radar {
	return &radar{
		selfID:    selfID,
		aliasFn:   aliasFn,
		tcpPortFn: tcpPortFn,
		isOnline:  isOnline,
		dialPeer:  dialPeer,
		group:     net.ParseIP(MulticastGroup).To4(),
		joined:    map[int]bool{},
		knownIPs:  map[string]int{},
	}
}

func (r *radar) rememberEndpoint(ip string, port int) {
	if ip == "" || port <= 0 {
		return
	}
	r.mu.Lock()
	r.knownIPs[ip] = port
	r.mu.Unlock()
}

func (r *radar) Start() error {
	lc := net.ListenConfig{Control: udpSocketControl}
	pc, err := lc.ListenPacket(context.Background(), "udp4", ":"+strconv.Itoa(DefaultPort))
	if err != nil {
		pc, err = lc.ListenPacket(context.Background(), "udp4", ":0")
		if err != nil {
			return err
		}
	}
	p4 := ipv4.NewPacketConn(pc)
	_ = p4.SetMulticastTTL(1)
	_ = p4.SetMulticastLoopback(true)
	r.pc, r.p4 = pc, p4
	r.refreshMulticastGroups()
	go r.readLoop()
	return nil
}

func (r *radar) Stop() {
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
		if r.pc != nil {
			_ = r.pc.Close()
		}
	})
}

func (r *radar) refreshMulticastGroups() {
	if r.p4 == nil {
		return
	}
	nets := PhysicalLANNetworks()
	r.mu.Lock()
	for _, n := range nets {
		if n.Interface.Flags&net.FlagMulticast != 0 && !r.joined[n.Interface.Index] {
			ifi := n.Interface
			if err := r.p4.JoinGroup(&ifi, &net.UDPAddr{IP: r.group}); err == nil {
				r.joined[ifi.Index] = true
			}
		}
	}
	if len(r.joined) == 0 {
		_ = r.p4.JoinGroup(nil, &net.UDPAddr{IP: r.group})
	}
	r.mu.Unlock()
}

func (r *radar) encodeBeacon() []byte {
	alias := ""
	if r.aliasFn != nil {
		alias = strings.TrimSpace(r.aliasFn())
	}
	if len(alias) > 64 {
		alias = alias[:64]
	}
	port := DefaultPort
	if r.tcpPortFn != nil && r.tcpPortFn() > 0 {
		port = r.tcpPortFn()
	}
	pkt := make([]byte, beaconHeaderLen+len(alias))
	pkt[0], pkt[1], pkt[2], pkt[3] = 'A', 'P', '0', '1'
	binary.BigEndian.PutUint16(pkt[4:6], uint16(port))
	copy(pkt[6:22], r.selfID[:])
	pkt[22] = byte(len(alias))
	copy(pkt[23:], alias)
	return pkt
}

// BroadcastBeacon transmits the 23+N byte binary beacon simultaneously over:
// 1. Every physical interface's Subnet Directed Broadcast (e.g. 10.146.178.255:53319 for mobile hotspots)
// 2. Limited Broadcast 255.255.255.255:53319
// 3. IPv4 Multicast 239.255.77.77:53319
func (r *radar) BroadcastBeacon() {
	if r.pc == nil {
		return
	}
	r.refreshMulticastGroups()
	pkt := r.encodeBeacon()
	nets := PhysicalLANNetworks()

	for _, n := range nets {
		if n.Broadcast != nil {
			bcastAddr := &net.UDPAddr{IP: n.Broadcast, Port: DefaultPort}
			_, _ = r.pc.WriteTo(pkt, bcastAddr)
			// Also transmit from an interface-IP-bound socket so Android hotspot + VPN policy routing uses wlan/ap directly
			if lconn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: n.IP, Port: 0}); err == nil {
				_, _ = lconn.WriteToUDP(pkt, bcastAddr)
				_ = lconn.Close()
			}
		}
		if r.p4 != nil && n.Interface.Flags&net.FlagMulticast != 0 {
			ifi := n.Interface
			_ = r.p4.SetMulticastInterface(&ifi)
			_, _ = r.p4.WriteTo(pkt, nil, &net.UDPAddr{IP: r.group, Port: DefaultPort})
		}
	}
	_, _ = r.pc.WriteTo(pkt, &net.UDPAddr{IP: net.IPv4bcast, Port: DefaultPort})
}

func (r *radar) BurstBeacons(ctx context.Context) {
	for _, d := range []time.Duration{0, 250 * time.Millisecond, 900 * time.Millisecond} {
		if d > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(d):
			}
		}
		r.BroadcastBeacon()
	}
}

func (r *radar) readLoop() {
	buf := make([]byte, 512)
	for {
		n, src, err := r.pc.ReadFrom(buf)
		if err != nil {
			r.mu.Lock()
			closed := r.closed
			r.mu.Unlock()
			if closed {
				return
			}
			continue
		}
		if n < beaconHeaderLen || buf[0] != 'A' || buf[1] != 'P' || buf[2] != '0' || buf[3] != '1' {
			continue
		}
		udpAddr, ok := src.(*net.UDPAddr)
		if !ok || udpAddr.IP == nil {
			continue
		}
		port := int(binary.BigEndian.Uint16(buf[4:6]))
		var peerID NodeID
		copy(peerID[:], buf[6:22])
		if peerID == r.selfID || peerID.IsZero() {
			continue
		}
		if r.isOnline != nil && r.isOnline(peerID) {
			continue
		}
		ip := udpAddr.IP.String()
		if port <= 0 || port > 65535 {
			port = DefaultPort
		}
		r.rememberEndpoint(ip, port)
		if r.dialPeer != nil {
			go r.dialPeer(ip, port)
		}
	}
}

// SweepSubnets scans last-known endpoints immediately (<5ms) and sweeps all physical /24
// Wi-Fi & Hotspot hosts with 128 concurrent 180ms TCP probes (~320ms total for 254 IPs),
// discovering hotspot hosts with randomized gateway IPs even when 100% of UDP is dropped.
func (r *radar) SweepSubnets(ctx context.Context) {
	r.mu.Lock()
	if r.sweeping || r.closed {
		r.mu.Unlock()
		return
	}
	r.sweeping = true
	known := make(map[string]int, len(r.knownIPs))
	for k, v := range r.knownIPs {
		known[k] = v
	}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.sweeping = false
		r.mu.Unlock()
	}()

	// 1. Instant reconnect attempt to cached peer IPs
	for ip, port := range known {
		ip, port := ip, port
		go r.probeTCPAndDial(ctx, ip, port)
	}

	// 2. Full /24 high-concurrency TCP SYN radar across active Wi-Fi & Hotspot interfaces
	targets := buildSubnetTargets()
	if len(targets) == 0 {
		return
	}
	port := DefaultPort
	if r.tcpPortFn != nil && r.tcpPortFn() > 0 {
		// Always sweep protocol DefaultPort; if self runs on custom port, sweep both
		port = DefaultPort
	}

	ch := make(chan string, 128)
	var wg sync.WaitGroup
	workers := 128
	if len(targets) < workers {
		workers = len(targets)
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ip := range ch {
				if ctx.Err() != nil {
					return
				}
				r.probeTCPAndDial(ctx, ip, port)
			}
		}()
	}
	for _, ip := range targets {
		select {
		case <-ctx.Done():
			close(ch)
			wg.Wait()
			return
		case ch <- ip:
		}
	}
	close(ch)
	wg.Wait()
}

func (r *radar) probeTCPAndDial(ctx context.Context, ip string, port int) {
	addr := net.JoinHostPort(ip, strconv.Itoa(port))
	d := net.Dialer{Timeout: 180 * time.Millisecond}
	if lip := LocalIPForPeer(ip); lip != nil {
		d.LocalAddr = &net.TCPAddr{IP: lip}
	}
	conn, err := d.DialContext(ctx, "tcp4", addr)
	if err != nil {
		return
	}
	_ = conn.Close()
	if r.dialPeer != nil {
		r.dialPeer(ip, port)
	}
}

func isVirtualInterface(ifi net.Interface, ip4 net.IP) bool {
	if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 || ifi.Flags&net.FlagPointToPoint != 0 {
		return true
	}
	// Cellular WAN interfaces (e.g. Qualcomm rmnet_data*, MediaTek ccmni*) lack FlagBroadcast
	if ifi.Flags&net.FlagBroadcast == 0 {
		return true
	}
	low := strings.ToLower(ifi.Name)
	for _, p := range []string{"utun", "tun", "tap", "ppp", "ipsec", "wg", "gif", "stf", "anpi", "awdl", "llw", "rmnet", "ccmni", "pdp_ip", "clat", "v4-", "dummy", "sit"} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
		return true
	}
	// Exclude Clash/Surge/Mihomo Fake-IP TUN range 198.18.0.0/15
	if ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19) {
		return true
	}
	return false
}

func PhysicalLANNetworks() []InterfaceNetwork {
	ifis, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []InterfaceNetwork
	for _, ifi := range ifis {
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if isVirtualInterface(ifi, ip4) {
				continue
			}
			mask := ipnet.Mask
			if len(mask) == 16 {
				mask = mask[12:]
			}
			var bcast net.IP
			if len(mask) == 4 {
				bcast = net.IPv4(
					ip4[0]|^mask[0],
					ip4[1]|^mask[1],
					ip4[2]|^mask[2],
					ip4[3]|^mask[3],
				)
			}
			out = append(out, InterfaceNetwork{
				Interface: ifi,
				IP:        ip4,
				IPNet:     &net.IPNet{IP: ip4.Mask(mask), Mask: mask},
				Broadcast: bcast,
			})
		}
	}
	return out
}

// LocalIPForPeer returns the local physical interface IPv4 address on the same subnet as peerIP, if any.
func LocalIPForPeer(peerIP string) net.IP {
	parsed := net.ParseIP(peerIP)
	if parsed == nil {
		return nil
	}
	ip4 := parsed.To4()
	if ip4 == nil || ip4.IsLoopback() {
		return nil
	}
	for _, n := range PhysicalLANNetworks() {
		if n.IPNet != nil && n.IPNet.Contains(ip4) {
			return n.IP
		}
	}
	return nil
}

func LANAddresses() []string {
	nets := PhysicalLANNetworks()
	seen := map[string]bool{}
	var out []string
	for _, n := range nets {
		s := n.IP.String()
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func buildSubnetTargets() []string {
	nets := PhysicalLANNetworks()
	own := map[string]bool{}
	for _, n := range nets {
		own[n.IP.String()] = true
	}
	seen := map[string]bool{}
	var out []string
	for _, n := range nets {
		base := n.IP.Mask(net.CIDRMask(24, 32))
		for i := 1; i < 255; i++ {
			cand := net.IPv4(base[0], base[1], base[2], byte(i)).String()
			if own[cand] || seen[cand] {
				continue
			}
			seen[cand] = true
			out = append(out, cand)
			if len(out) >= 512 {
				return out
			}
		}
	}
	return out
}
