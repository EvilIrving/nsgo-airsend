package airpipe

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

// Privacy-preserving 22-byte binary UDP discovery beacon (AirPipe v3):
// [0..3]  "AP03"
// [4..5]  Listen TCP Port (uint16 BE)
// [6..13] Random 8-byte boot salt
// [14..21] Blinded token = SHA256("ap3-beacon:" || salt || NodeID)[:8]
//
// Zero cleartext alias, hostname, username, or static NodeID ever crosses UDP!
// Passive Wi-Fi observers on cafés/airports/hotels cannot read the device's name
// or correlate static NodeIDs across sessions; identity, alias, and secondary overlay
// endpoints are exchanged strictly inside the mutual-TLS 1.3 encrypted tunnel.
const (
	beaconV3Len          = 22
	beaconEchoCooldown   = 2 * time.Second
	beaconEchoMaxEntries = 128
)

type InterfaceNetwork struct {
	Interface net.Interface
	IP        net.IP
	IPNet     *net.IPNet
	Broadcast net.IP
}

type radar struct {
	selfID             NodeID
	tcpPortFn          func() int
	isOnline           func(NodeID) bool
	isEndpointLive     func(ip string, port int) bool
	dialPeer           func(ip string, port int)
	onlinePeerIDs      func() []NodeID
	isPeerCoveredForIP func(id NodeID, ip string) bool
	gatewayTargetsFn   func() []string
	probePort          int

	bootSalt  [8]byte
	selfToken [8]byte

	pc     net.PacketConn
	p4     *ipv4.PacketConn
	pc6    net.PacketConn
	p6     *ipv6.PacketConn
	group  net.IP
	group6 net.IP

	mu         sync.Mutex
	closed     bool
	sweeping   bool
	joined     map[int]bool
	joined6    map[int]bool
	knownIPs   map[string]int // host (IPv4 or IPv6%zone) -> port
	onlineToks map[[8]byte]NodeID
	lastDial   map[string]time.Time
	lastEcho   map[string]time.Time
	once       sync.Once
}

func computeBeaconToken(salt [8]byte, id NodeID) [8]byte {
	h := sha256.New()
	_, _ = h.Write([]byte("ap3-beacon:"))
	_, _ = h.Write(salt[:])
	_, _ = h.Write(id[:])
	sum := h.Sum(nil)
	var tok [8]byte
	copy(tok[:], sum[:8])
	return tok
}

func newRadar(
	selfID NodeID,
	tcpPortFn func() int,
	isOnline func(NodeID) bool,
	isEndpointLive func(ip string, port int) bool,
	dialPeer func(ip string, port int),
) *radar {
	var salt [8]byte
	_, _ = rand.Read(salt[:])
	return &radar{
		selfID:         selfID,
		tcpPortFn:      tcpPortFn,
		isOnline:       isOnline,
		isEndpointLive: isEndpointLive,
		dialPeer:       dialPeer,
		bootSalt:       salt,
		selfToken:      computeBeaconToken(salt, selfID),
		group:          net.ParseIP(MulticastGroup).To4(),
		group6:         net.ParseIP(MulticastGroupV6),
		joined:         map[int]bool{},
		joined6:        map[int]bool{},
		knownIPs:       map[string]int{},
		onlineToks:     map[[8]byte]NodeID{},
		lastDial:       map[string]time.Time{},
		lastEcho:       map[string]time.Time{},
	}
}

func (r *radar) rotateSalt() {
	var salt [8]byte
	_, _ = rand.Read(salt[:])
	tok := computeBeaconToken(salt, r.selfID)
	r.mu.Lock()
	r.bootSalt = salt
	r.selfToken = tok
	r.onlineToks = map[[8]byte]NodeID{}
	r.mu.Unlock()
}

func (r *radar) rememberEndpoint(ip string, port int) {
	ip = strings.TrimSpace(ip)
	if ip == "" || port <= 0 || port > 65535 {
		return
	}
	r.mu.Lock()
	if len(r.knownIPs) >= 64 {
		if _, exists := r.knownIPs[ip]; !exists {
			evicted := false
			for k := range r.knownIPs {
				if !strings.HasPrefix(k, "192.168.") && !strings.HasPrefix(k, "10.") && !strings.HasPrefix(k, "172.") {
					delete(r.knownIPs, k)
					evicted = true
					break
				}
			}
			if !evicted {
				for k := range r.knownIPs {
					delete(r.knownIPs, k)
					break
				}
			}
		}
	}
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

	// Best-effort IPv6 link-local multicast listener (ff02::4150) for AP-isolated / IPv6-only Wi-Fi
	// and AWDL/USB-C link-local networks. Never fails startup if IPv6 is disabled on the host.
	if pc6, err6 := lc.ListenPacket(context.Background(), "udp6", ":"+strconv.Itoa(DefaultPort)); err6 == nil {
		p6 := ipv6.NewPacketConn(pc6)
		_ = p6.SetMulticastHopLimit(1)
		_ = p6.SetMulticastLoopback(true)
		r.pc6, r.p6 = pc6, p6
	}

	r.refreshMulticastGroups()
	go r.readLoop(r.pc)
	if r.pc6 != nil {
		go r.readLoop(r.pc6)
	}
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
		if r.pc6 != nil {
			_ = r.pc6.Close()
		}
	})
}

func (r *radar) refreshMulticastGroups() {
	nets := PhysicalLANNetworks()
	r.mu.Lock()
	if r.p4 != nil {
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
	}
	if r.p6 != nil && r.group6 != nil {
		for _, ifi := range physicalMulticastInterfacesV6() {
			if !r.joined6[ifi.Index] {
				iface := ifi
				if err := r.p6.JoinGroup(&iface, &net.UDPAddr{IP: r.group6}); err == nil {
					r.joined6[ifi.Index] = true
				}
			}
		}
	}
	r.mu.Unlock()
}

func (r *radar) encodeBeacon() []byte {
	port := DefaultPort
	if r.tcpPortFn != nil && r.tcpPortFn() > 0 {
		port = r.tcpPortFn()
	}
	r.mu.Lock()
	salt := r.bootSalt
	tok := r.selfToken
	r.mu.Unlock()

	pkt := make([]byte, beaconV3Len)
	pkt[0], pkt[1], pkt[2], pkt[3] = 'A', 'P', '0', '3'
	binary.BigEndian.PutUint16(pkt[4:6], uint16(port))
	copy(pkt[6:14], salt[:])
	copy(pkt[14:22], tok[:])
	return pkt
}

// BroadcastBeacon transmits the opaque 22-byte AP03 binary beacon simultaneously over:
// 1. Every physical interface's Subnet Directed Broadcast (e.g. 10.146.178.255:53319 for mobile hotspots)
// 2. Limited Broadcast 255.255.255.255:53319
// 3. IPv4 Multicast 239.255.77.77:53319
// 4. IPv6 Link-Local Multicast [ff02::4150]:53319 across physical multicast interfaces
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

	if r.p6 != nil && r.group6 != nil {
		for _, ifi := range physicalMulticastInterfacesV6() {
			iface := ifi
			_ = r.p6.SetMulticastInterface(&iface)
			_, _ = r.p6.WriteTo(pkt, nil, &net.UDPAddr{IP: r.group6, Port: DefaultPort, Zone: iface.Name})
		}
	}
}

func (r *radar) targetProbePort() int {
	if r.probePort > 0 && r.probePort <= 65535 {
		return r.probePort
	}
	return DefaultPort
}

func (r *radar) gatewayTargets() []string {
	if r.gatewayTargetsFn != nil {
		return r.gatewayTargetsFn()
	}
	return buildGatewayTargets()
}

// ProbeGateways immediately TCP-probes active Personal Hotspot / LAN default gateway candidates
// (.1, .254, and detected system default gateways) without waiting for a full /24 sweep,
// bypassing mobile hotspot AP broadcast/multicast filtering in <15ms.
func (r *radar) ProbeGateways(ctx context.Context) {
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return
	}
	gws := r.gatewayTargets()
	if len(gws) == 0 {
		return
	}
	port := r.targetProbePort()
	var wg sync.WaitGroup
	for _, ip := range gws {
		if ctx.Err() != nil {
			break
		}
		ip := ip
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.probeTCPAndDial(ctx, ip, port)
		}()
	}
	wg.Wait()
}

func (r *radar) BurstBeacons(ctx context.Context) {
	go r.ProbeGateways(ctx)
	for _, d := range []time.Duration{0, 180 * time.Millisecond, 700 * time.Millisecond} {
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

func (r *radar) isBeaconPeerOnline(salt, tok [8]byte, ip string, port int) bool {
	if r.isEndpointLive != nil && r.isEndpointLive(ip, port) {
		return true
	}
	checkPeer := func(id NodeID) (covered bool, alive bool) {
		if r.isPeerCoveredForIP != nil {
			return r.isPeerCoveredForIP(id, ip), r.isOnline == nil || r.isOnline(id)
		}
		if r.isOnline != nil {
			on := r.isOnline(id)
			return on, on
		}
		return false, false
	}

	r.mu.Lock()
	cachedID, hasCached := r.onlineToks[tok]
	r.mu.Unlock()
	if hasCached {
		covered, alive := checkPeer(cachedID)
		if covered {
			return true
		}
		if !alive {
			r.mu.Lock()
			if r.onlineToks[tok] == cachedID {
				delete(r.onlineToks, tok)
			}
			r.mu.Unlock()
		}
	}

	if r.onlinePeerIDs != nil {
		for _, id := range r.onlinePeerIDs() {
			if computeBeaconToken(salt, id) == tok {
				r.mu.Lock()
				if len(r.onlineToks) >= beaconEchoMaxEntries {
					for k := range r.onlineToks {
						delete(r.onlineToks, k)
						break
					}
				}
				r.onlineToks[tok] = id
				r.mu.Unlock()
				covered, _ := checkPeer(id)
				return covered
			}
		}
	}
	return false
}

func (r *radar) shouldEchoBeacon(srcIP string) bool {
	if srcIP == "" {
		return false
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	if prev, ok := r.lastEcho[srcIP]; ok && now.Sub(prev) < beaconEchoCooldown {
		return false
	}
	if len(r.lastEcho) >= beaconEchoMaxEntries {
		if _, exists := r.lastEcho[srcIP]; !exists {
			var oldestKey string
			var oldestTS time.Time
			for k, ts := range r.lastEcho {
				if now.Sub(ts) >= beaconEchoCooldown {
					delete(r.lastEcho, k)
				} else if oldestKey == "" || ts.Before(oldestTS) {
					oldestKey = k
					oldestTS = ts
				}
			}
			if len(r.lastEcho) >= beaconEchoMaxEntries && oldestKey != "" {
				delete(r.lastEcho, oldestKey)
			}
		}
	}
	r.lastEcho[srcIP] = now
	return true
}

func (r *radar) shouldDialEndpoint(ip string, port int) bool {
	if r.isEndpointLive != nil && r.isEndpointLive(ip, port) {
		return false
	}
	key := net.JoinHostPort(ip, strconv.Itoa(port))
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if prev, ok := r.lastDial[key]; ok && now.Sub(prev) < 800*time.Millisecond {
		return false
	}
	if len(r.lastDial) >= 256 {
		for k, ts := range r.lastDial {
			if now.Sub(ts) > 10*time.Second {
				delete(r.lastDial, k)
			}
		}
		if len(r.lastDial) >= 256 {
			for k := range r.lastDial {
				delete(r.lastDial, k)
				break
			}
		}
	}
	r.lastDial[key] = now
	return true
}

func formatUDPPeerHost(udpAddr *net.UDPAddr) string {
	if udpAddr == nil || udpAddr.IP == nil {
		return ""
	}
	if ip4 := udpAddr.IP.To4(); ip4 != nil {
		return ip4.String()
	}
	s := udpAddr.IP.String()
	if udpAddr.IP.IsLinkLocalUnicast() && udpAddr.Zone != "" {
		return s + "%" + udpAddr.Zone
	}
	return s
}

func (r *radar) readLoop(pc net.PacketConn) {
	buf := make([]byte, 512)
	for {
		n, src, err := pc.ReadFrom(buf)
		if err != nil {
			r.mu.Lock()
			closed := r.closed
			r.mu.Unlock()
			if closed {
				return
			}
			continue
		}
		if n < beaconV3Len || buf[0] != 'A' || buf[1] != 'P' || buf[2] != '0' || buf[3] != '3' {
			continue
		}
		udpAddr, ok := src.(*net.UDPAddr)
		if !ok || udpAddr.IP == nil {
			continue
		}
		ip := formatUDPPeerHost(udpAddr)
		if ip == "" {
			continue
		}
		port := int(binary.BigEndian.Uint16(buf[4:6]))
		if port <= 0 || port > 65535 {
			port = DefaultPort
		}

		var salt, tok [8]byte
		copy(salt[:], buf[6:14])
		copy(tok[:], buf[14:22])
		if tok == computeBeaconToken(salt, r.selfID) {
			continue
		}
		if r.isBeaconPeerOnline(salt, tok, ip, port) {
			continue
		}
		// Echo a single rate-limited unicast AP03 beacon back to the sender's UDP source socket:
		// when a sender sits behind an asymmetric stateful host firewall (e.g. Windows Public Firewall
		// blocking inbound TCP :53319), our unicast UDP reply traverses its outbound UDP pinhole so the
		// sender immediately learns our listen port and reverse-dials us in <15ms.
		if r.shouldEchoBeacon(ip) {
			_, _ = pc.WriteTo(r.encodeBeacon(), udpAddr)
		}
		if !r.shouldDialEndpoint(ip, port) {
			continue
		}
		r.rememberEndpoint(ip, port)
		if r.dialPeer != nil {
			go r.dialPeer(ip, port)
		}
	}
}

// SweepSubnets dials last-known endpoints immediately (<5ms), queries any local Tailscale daemon
// for online same-account tailnet peers (zero user configuration), and sweeps all physical /24
// Wi-Fi & Hotspot hosts with 128 concurrent 180ms TCP probes (~320ms total for 254 IPs).
func (r *radar) SweepSubnets(ctx context.Context) {
	r.mu.Lock()
	if r.sweeping || r.closed {
		r.mu.Unlock()
		return
	}
	r.sweeping = true
	known := make(map[string]int, len(r.knownIPs)+8)
	for k, v := range r.knownIPs {
		known[k] = v
	}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.sweeping = false
		r.mu.Unlock()
	}()

	// Merge any online same-account Tailnet peers discovered passively from local tailscaled
	for _, tsIP := range discoverLocalTailnetPeerIPs(ctx) {
		if _, exists := known[tsIP]; !exists {
			known[tsIP] = DefaultPort
			r.rememberEndpoint(tsIP, DefaultPort)
		}
	}

	// 1. Direct zero-double-probe reconnect attempt to cached & overlay peer IPs, ordered highest tier first
	type ep struct {
		ip   string
		port int
		tier int
	}
	eps := make([]ep, 0, len(known))
	nets := PhysicalLANNetworks()
	for ip, port := range known {
		eps = append(eps, ep{ip: ip, port: port, tier: endpointTierWithNets(ip, nets)})
	}
	sort.Slice(eps, func(i, j int) bool {
		if eps[i].tier != eps[j].tier {
			return eps[i].tier > eps[j].tier
		}
		return eps[i].ip < eps[j].ip
	})
	for _, item := range eps {
		ip, port := item.ip, item.port
		if r.isEndpointLive != nil && r.isEndpointLive(ip, port) {
			continue
		}
		if r.dialPeer != nil {
			go r.dialPeer(ip, port)
		}
	}

	// 2. Full /24 high-concurrency TCP SYN radar across active physical Wi-Fi & Hotspot interfaces
	targets := buildSubnetTargets()
	if len(targets) == 0 {
		return
	}
	port := DefaultPort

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
				if _, alreadyTried := known[ip]; alreadyTried && known[ip] == port {
					continue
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
	if r.isEndpointLive != nil && r.isEndpointLive(ip, port) {
		return
	}
	addr := net.JoinHostPort(ip, strconv.Itoa(port))
	d := net.Dialer{Timeout: 180 * time.Millisecond}
	if lip := LocalIPForPeer(ip); lip != nil {
		d.LocalAddr = &net.TCPAddr{IP: lip}
	}
	conn, err := d.DialContext(ctx, "tcp", addr)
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
	for _, p := range []string{
		"utun", "tun", "tap", "ppp", "ipsec", "wg", "wireguard", "tailscale", "zerotier", "zt",
		"gif", "stf", "anpi", "awdl", "llw", "rmnet", "ccmni", "pdp_ip", "clat", "v4-",
		"dummy", "sit", "docker", "br-", "veth", "virbr", "vmnet", "vboxnet", "vethernet", "npcap",
	} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	for _, sub := range []string{"hyper-v", "wsl", "vmware", "virtualbox", "docker", "loopback"} {
		if strings.Contains(low, sub) {
			return true
		}
	}
	if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
		return true
	}
	// Exclude Clash/Surge/Mihomo Fake-IP TUN range 198.18.0.0/15 and CGNAT/Tailscale 100.64.0.0/10 from LAN broadcast
	if ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19) {
		return true
	}
	if isCGNATOrTailnetIPv4(ip4) {
		return true
	}
	return false
}

func isCGNATOrTailnetIPv4(ip4 net.IP) bool {
	return len(ip4) == 4 && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
}

func isTailscaleULA(ip net.IP) bool {
	ip16 := ip.To16()
	if ip16 == nil || ip.To4() != nil {
		return false
	}
	// Tailscale IPv6 ULA prefix fd7a:115c:a1e0::/48
	return ip16[0] == 0xfd && ip16[1] == 0x7a && ip16[2] == 0x11 && ip16[3] == 0x5c && ip16[4] == 0xa1 && ip16[5] == 0xe0
}

func physicalMulticastInterfacesV6() []net.Interface {
	ifis, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.Interface
	for _, ifi := range ifis {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 || ifi.Flags&net.FlagMulticast == 0 {
			continue
		}
		low := strings.ToLower(ifi.Name)
		skip := false
		for _, p := range []string{"utun", "tun", "tap", "ppp", "ipsec", "wg", "tailscale", "zerotier", "zt", "gif", "stf", "rmnet", "ccmni", "pdp_ip", "clat", "v4-", "dummy", "sit", "docker", "br-", "veth", "virbr"} {
			if strings.HasPrefix(low, p) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		hasV6 := false
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP != nil && ipnet.IP.To4() == nil && ipnet.IP.To16() != nil {
				hasV6 = true
				break
			}
		}
		if hasV6 {
			out = append(out, ifi)
		}
	}
	return out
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
	if len(out) > 1 {
		gws := systemDefaultGateways()
		if len(gws) > 0 {
			hasGW := func(n InterfaceNetwork) bool {
				if n.IPNet == nil {
					return false
				}
				for _, gw := range gws {
					if gw4 := gw.To4(); gw4 != nil && n.IPNet.Contains(gw4) {
						return true
					}
				}
				return false
			}
			sort.SliceStable(out, func(i, j int) bool {
				gi, gj := hasGW(out[i]), hasGW(out[j])
				return gi && !gj
			})
		}
	}
	return out
}

// OverlayAddresses returns local unicast overlay / mesh VPN addresses (such as Tailscale 100.64/10,
// Tailscale ULA fd7a:115c:a1e0::/48, ZeroTier/WireGuard private TUNs) while excluding cellular WAN,
// loopback, link-local, Docker bridges, and Clash/Surge Fake-IP 198.18.0.0/15 ranges.
// These addresses are never broadcast over cleartext UDP; they are only exchanged inside encrypted
// AirPipe v3 HELLO / HELLO_UPDATE frames so paired devices seamlessly reconnect off-LAN.
func OverlayAddresses() []string {
	ifis, err := net.Interfaces()
	if err != nil {
		return nil
	}
	physSet := map[string]bool{}
	for _, ip := range LANAddresses() {
		physSet[ip] = true
	}
	seen := map[string]bool{}
	var out []string
	for _, ifi := range ifis {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		low := strings.ToLower(ifi.Name)
		isCellularOrContainer := false
		for _, p := range []string{"rmnet", "ccmni", "pdp_ip", "clat", "v4-", "anpi", "awdl", "llw", "gif", "stf", "dummy", "sit", "docker", "br-", "veth", "virbr"} {
			if strings.HasPrefix(low, p) {
				isCellularOrContainer = true
				break
			}
		}
		if isCellularOrContainer {
			continue
		}
		isOverlayIface := ifi.Flags&net.FlagPointToPoint != 0
		for _, p := range []string{"utun", "tun", "tap", "wg", "wireguard", "tailscale", "zerotier", "zt"} {
			if strings.HasPrefix(low, p) || strings.Contains(low, "wireguard") || strings.Contains(low, "tailscale") {
				isOverlayIface = true
				break
			}
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok || ipnet.IP == nil || ipnet.IP.IsLoopback() || ipnet.IP.IsLinkLocalUnicast() || ipnet.IP.IsLinkLocalMulticast() {
				continue
			}
			if ip4 := ipnet.IP.To4(); ip4 != nil {
				if ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19) {
					continue
				}
				if ip4[0] == 169 && ip4[1] == 254 {
					continue
				}
				s := ip4.String()
				if physSet[s] || seen[s] {
					continue
				}
				if isCGNATOrTailnetIPv4(ip4) || (isOverlayIface && ip4.IsPrivate()) {
					seen[s] = true
					out = append(out, s)
				}
				continue
			}
			if isTailscaleULA(ipnet.IP) || (isOverlayIface && ipnet.IP.IsPrivate()) {
				s := ipnet.IP.String()
				if !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// AdvertisedEndpoints builds the encrypted AirPipe v3 endpoint list ("host:port") combining
// physical LAN addresses and overlay/Tailnet addresses for seamless off-LAN & cross-subnet roaming.
func AdvertisedEndpoints(port int) []string {
	if port <= 0 || port > 65535 {
		return nil
	}
	pStr := strconv.Itoa(port)
	phys := LANAddresses()
	ov := OverlayAddresses()
	out := make([]string, 0, len(phys)+len(ov))
	for _, ip := range phys {
		out = append(out, net.JoinHostPort(ip, pStr))
	}
	for _, ip := range ov {
		out = append(out, net.JoinHostPort(ip, pStr))
	}
	return out
}

// EndpointTier scores a peer IP address so AirPipe automatically upgrades from slower
// USB NCM link-local (169.254.0.0/16), overlay/VPN paths, or router-relayed Wi-Fi to the fastest direct link:
//
//	5: Loopback (127.0.0.0/8, ::1)
//	4: Apple Wireless Direct Link / Low-Latency WLAN peer-to-peer Wi-Fi (fe80::/10%awdl*, fe80::/10%llw*)
//	3: Direct physical LAN subnet matching an active non-virtual local interface (e.g. 192.168.3.x Wi-Fi / Hotspot)
//	2: Routed RFC1918 private network (10/8, 172.16/12, 192.168/16, IPv6 ULA except Tailscale)
//	1: Carrier-grade NAT / Tailscale / overlay VPN (100.64.0.0/10, fd7a:115c:a1e0::/48) or global unicast
//	0: Ordinary IPv4/IPv6 link-local (169.254.0.0/16, non-AWDL fe80::/10 — e.g. throttled iOS USB NCM interface)
func EndpointTier(peerIP string) int {
	return endpointTierWithNets(peerIP, PhysicalLANNetworks())
}

func IsDirectP2PZoneHost(rawHost string) bool {
	i := strings.IndexByte(rawHost, '%')
	if i < 0 {
		return false
	}
	zone := strings.ToLower(strings.TrimSpace(rawHost[i+1:]))
	return strings.HasPrefix(zone, "awdl") || strings.HasPrefix(zone, "llw")
}

func isNWInfrastructureZoneHost(rawHost string) bool {
	i := strings.IndexByte(rawHost, '%')
	if i < 0 {
		return false
	}
	zone := strings.ToLower(strings.TrimSpace(rawHost[i+1:]))
	return strings.HasPrefix(zone, "nwlan-")
}

func isSyntheticP2PHost(rawHost string) bool {
	low := strings.ToLower(strings.TrimSpace(rawHost))
	return strings.HasPrefix(low, "fe80::a170:") || strings.HasPrefix(low, "fe80::2%")
}

func formatSyntheticP2PIP(seq uint32, zone string) string {
	return "fe80::a170:" + strconv.FormatUint(uint64(seq), 16) + "%" + zone
}

func endpointTierWithNets(peerIP string, nets []InterfaceNetwork) int {
	trimmed := strings.TrimSpace(peerIP)
	host := trimmed
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	parsed := net.ParseIP(host)
	if parsed == nil {
		return 0
	}
	if parsed.IsLoopback() {
		return 5
	}
	if parsed.IsLinkLocalUnicast() || parsed.IsLinkLocalMulticast() {
		if parsed.To4() == nil && IsDirectP2PZoneHost(trimmed) {
			return 4
		}
		if parsed.To4() == nil && isNWInfrastructureZoneHost(trimmed) {
			return 3
		}
		return 0
	}
	ip4 := parsed.To4()
	if ip4 == nil {
		if isTailscaleULA(parsed) {
			return 1
		}
		if parsed.IsPrivate() {
			return 2
		}
		return 1
	}
	if ip4[0] == 169 && ip4[1] == 254 {
		return 0
	}
	for _, n := range nets {
		if n.IPNet != nil && n.IPNet.Contains(ip4) {
			return 3
		}
	}
	if ip4.IsPrivate() {
		return 2
	}
	return 1
}

// LocalIPForPeer returns the local physical interface IPv4 address on the same subnet as peerIP, if any.
func LocalIPForPeer(peerIP string) net.IP {
	host := strings.TrimSpace(peerIP)
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	parsed := net.ParseIP(host)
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

func parseProcNetRoute(raw []byte) []net.IP {
	lines := strings.Split(string(raw), "\n")
	var out []net.IP
	seen := map[string]bool{}
	for idx, line := range lines {
		if idx == 0 {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[1] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(fields[3], 16, 32)
		if err != nil || flags&0x3 != 0x3 {
			continue
		}
		gwVal, err := strconv.ParseUint(fields[2], 16, 32)
		if err != nil || gwVal == 0 {
			continue
		}
		ip := net.IPv4(byte(gwVal), byte(gwVal>>8), byte(gwVal>>16), byte(gwVal>>24)).To4()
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

func buildGatewayTargets() []string {
	return buildGatewayTargetsForNets(PhysicalLANNetworks(), systemDefaultGateways())
}

func buildGatewayTargetsForNets(nets []InterfaceNetwork, sysGateways []net.IP) []string {
	if len(nets) == 0 {
		return nil
	}
	own := map[string]bool{}
	for _, n := range nets {
		if ip4 := n.IP.To4(); ip4 != nil {
			own[ip4.String()] = true
		}
	}
	seen := map[string]bool{}
	var out []string
	add := func(cand net.IP, limitNet *net.IPNet, bcast net.IP) {
		ip4 := cand.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsUnspecified() || ip4.IsMulticast() || ip4.Equal(net.IPv4bcast) {
			return
		}
		if limitNet != nil {
			if !limitNet.Contains(ip4) {
				return
			}
			if netBase := limitNet.IP.To4(); netBase != nil && ip4.Equal(netBase) {
				return
			}
		}
		if bcast4 := bcast.To4(); bcast4 != nil && ip4.Equal(bcast4) {
			return
		}
		s := ip4.String()
		if own[s] || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}

	// 1. Detected OS default gateways matching an active physical LAN / Personal Hotspot subnet
	for _, gw := range sysGateways {
		gw4 := gw.To4()
		if gw4 == nil {
			continue
		}
		for _, n := range nets {
			if n.IPNet != nil && n.IPNet.Contains(gw4) {
				add(gw4, n.IPNet, n.Broadcast)
				break
			}
		}
	}

	// 2. Per-interface hotspot/router gateway candidates (.1, .254, and CIDR boundary hosts)
	for _, n := range nets {
		ip4 := n.IP.To4()
		if ip4 == nil {
			continue
		}
		if n.IPNet != nil {
			if nb := n.IPNet.IP.To4(); nb != nil && nb[3] < 254 {
				add(net.IPv4(nb[0], nb[1], nb[2], nb[3]+1), n.IPNet, n.Broadcast)
			}
		}
		base := ip4.Mask(net.CIDRMask(24, 32))
		add(net.IPv4(base[0], base[1], base[2], 1), n.IPNet, n.Broadcast)
		add(net.IPv4(base[0], base[1], base[2], 254), n.IPNet, n.Broadcast)
		if b4 := n.Broadcast.To4(); b4 != nil && b4[3] > 1 {
			add(net.IPv4(b4[0], b4[1], b4[2], b4[3]-1), n.IPNet, n.Broadcast)
		}
	}
	return out
}

func buildSubnetTargets() []string {
	return buildSubnetTargetsForNets(PhysicalLANNetworks(), systemDefaultGateways())
}

func buildSubnetTargetsForNets(nets []InterfaceNetwork, sysGateways []net.IP) []string {
	own := map[string]bool{}
	for _, n := range nets {
		if ip4 := n.IP.To4(); ip4 != nil {
			own[ip4.String()] = true
		}
	}
	seen := map[string]bool{}
	gws := buildGatewayTargetsForNets(nets, sysGateways)
	out := make([]string, 0, min(len(gws)+254, 512))
	for _, gw := range gws {
		if !own[gw] && !seen[gw] {
			seen[gw] = true
			out = append(out, gw)
			if len(out) >= 512 {
				return out
			}
		}
	}
	for _, n := range nets {
		ip4 := n.IP.To4()
		if ip4 == nil {
			continue
		}
		base := ip4.Mask(net.CIDRMask(24, 32))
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
