package drop

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/ipv4"
)

type DiscoveryConfig struct {
	Client       *Client
	Info         func() Device
	Port         int
	Group        net.IP
	DisableMcast bool
	OnDevice     func(Device)
	OnError      func(error)
}

type Discovery struct {
	cfg   DiscoveryConfig
	conn  *ipv4.PacketConn
	pc    net.PacketConn
	group net.IP
	port  int

	mu       sync.Mutex
	closed   bool
	ifis     []net.Interface
	joined   map[int]bool
	probing  map[string]bool
	sweeping bool
	once     sync.Once
}

type announcement struct {
	Device
	Announce bool `json:"announce"`
}

func NewDiscovery(cfg DiscoveryConfig) *Discovery {
	group := cfg.Group
	if group == nil {
		group = net.ParseIP(DefaultMulticastGroup).To4()
	}
	port := cfg.Port
	if port == 0 {
		port = DefaultPort
	}
	return &Discovery{
		cfg:     cfg,
		group:   group,
		port:    port,
		joined:  map[int]bool{},
		probing: map[string]bool{},
	}
}

func (d *Discovery) Start(ctx context.Context) error {
	if d.cfg.DisableMcast {
		return nil
	}
	pc, err := listenMulticast(d.port)
	if err != nil {
		pc, err = listenMulticast(0)
		if err != nil {
			return err
		}
	}
	p := ipv4.NewPacketConn(pc)
	_ = p.SetMulticastTTL(1)
	_ = p.SetMulticastLoopback(true)
	_ = p.SetControlMessage(ipv4.FlagInterface, true)
	d.conn, d.pc = p, pc
	d.RefreshInterfaces()
	go d.readLoop()
	return nil
}

func (d *Discovery) Stop() {
	d.once.Do(func() {
		d.mu.Lock()
		d.closed = true
		d.mu.Unlock()
		if d.pc != nil {
			_ = d.pc.Close()
		}
	})
}

func (d *Discovery) RefreshInterfaces() {
	if d.conn == nil {
		return
	}
	ifis := lanMulticastInterfaces()
	d.mu.Lock()
	d.ifis = ifis
	for _, ifi := range ifis {
		if !d.joined[ifi.Index] {
			if err := d.conn.JoinGroup(&ifi, &net.UDPAddr{IP: d.group}); err == nil {
				d.joined[ifi.Index] = true
			}
		}
	}
	if len(d.joined) == 0 {
		_ = d.conn.JoinGroup(nil, &net.UDPAddr{IP: d.group})
	}
	d.mu.Unlock()
}

func (d *Discovery) Self() Device {
	var dev Device
	if d.cfg.Info != nil {
		dev = d.cfg.Info()
	}
	if dev.Version == "" {
		dev.Version = Version
	}
	if dev.Protocol == "" {
		dev.Protocol = ProtocolHTTPS
	}
	return dev
}

func (d *Discovery) Announce(ctx context.Context) error {
	if d.conn == nil {
		return nil
	}
	d.RefreshInterfaces()
	payload, err := json.Marshal(announcement{Device: d.Self(), Announce: true})
	if err != nil {
		return err
	}
	target := &net.UDPAddr{IP: d.group, Port: d.port}
	d.mu.Lock()
	ifis := slices.Clone(d.ifis)
	d.mu.Unlock()
	if len(ifis) == 0 {
		_, _ = d.conn.WriteTo(payload, nil, target)
		return nil
	}
	for i := range ifis {
		if err := ctx.Err(); err != nil {
			return err
		}
		_ = d.conn.SetMulticastInterface(&ifis[i])
		_, _ = d.conn.WriteTo(payload, nil, target)
	}
	return nil
}

func (d *Discovery) AnnounceBurst(ctx context.Context) {
	for _, delay := range []time.Duration{0, 400 * time.Millisecond, 1500 * time.Millisecond} {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		_ = d.Announce(ctx)
	}
}

func (d *Discovery) FastSweep(ctx context.Context, ports ...int) {
	d.mu.Lock()
	if d.sweeping || d.closed {
		d.mu.Unlock()
		return
	}
	d.sweeping = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.sweeping = false
		d.mu.Unlock()
	}()

	targetPorts := ports
	if len(targetPorts) == 0 {
		p := d.Self().Port
		if p == 0 {
			p = DefaultPort
		}
		targetPorts = []int{p}
		if p != DefaultPort {
			targetPorts = append(targetPorts, DefaultPort)
		}
	}

	hosts := lanScanTargets()
	if len(hosts) == 0 {
		return
	}

	type target struct {
		ip   string
		port int
	}
	jobs := make(chan target, 128)
	var wg sync.WaitGroup
	workers := 64
	if len(hosts)*len(targetPorts) < workers {
		workers = len(hosts) * len(targetPorts)
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range jobs {
				if ctx.Err() != nil {
					return
				}
				addr := net.JoinHostPort(t.ip, strconv.Itoa(t.port))
				dialer := net.Dialer{Timeout: 220 * time.Millisecond}
				conn, err := dialer.DialContext(ctx, "tcp4", addr)
				if err != nil {
					continue
				}
				_ = conn.Close()
				pctx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
				if _, ok := d.Probe(pctx, t.ip, t.port, ProtocolHTTPS); !ok {
					_, _ = d.Probe(pctx, t.ip, t.port, ProtocolHTTP)
				}
				cancel()
			}
		}()
	}

	for _, ip := range hosts {
		for _, port := range targetPorts {
			select {
			case <-ctx.Done():
				close(jobs)
				wg.Wait()
				return
			case jobs <- target{ip: ip, port: port}:
			}
		}
	}
	close(jobs)
	wg.Wait()
}

func (d *Discovery) Probe(ctx context.Context, ip string, port int, proto Protocol) (Device, bool) {
	if port == 0 {
		port = DefaultPort
	}
	if proto == "" {
		proto = ProtocolHTTPS
	}
	return d.register(ctx, ip, port, proto)
}

func (d *Discovery) register(ctx context.Context, ip string, port int, proto Protocol) (Device, bool) {
	if d.cfg.Client == nil || ip == "" {
		return Device{}, false
	}
	key := ip + ":" + strconv.Itoa(port) + "/" + string(proto)
	d.mu.Lock()
	if d.probing[key] {
		d.mu.Unlock()
		return Device{}, false
	}
	d.probing[key] = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.probing, key)
		d.mu.Unlock()
	}()

	self := d.Self()
	at := Device{IP: ip, Port: port, Protocol: proto}
	peer, err := d.cfg.Client.Register(ctx, at, self)
	if err != nil {
		return Device{}, false
	}
	if peer.Fingerprint == "" || d.isSelf(peer) {
		return Device{}, false
	}
	peer.IP, peer.Port, peer.Protocol = ip, port, proto
	peer.LastSeen = time.Now()
	if d.cfg.OnDevice != nil {
		d.cfg.OnDevice(peer)
	}
	return peer, true
}

func (d *Discovery) readLoop() {
	buf := make([]byte, 64<<10)
	for {
		n, _, src, err := d.conn.ReadFrom(buf)
		if err != nil {
			d.mu.Lock()
			closed := d.closed
			d.mu.Unlock()
			if closed {
				return
			}
			continue
		}
		udp, ok := src.(*net.UDPAddr)
		if !ok {
			continue
		}
		var msg announcement
		if err := json.Unmarshal(buf[:n], &msg); err != nil {
			continue
		}
		if msg.Fingerprint == "" || d.isSelf(msg.Device) {
			continue
		}
		ip := udp.IP.String()
		port := msg.Port
		if port == 0 {
			port = DefaultPort
		}
		proto := msg.Protocol
		if proto != ProtocolHTTP && proto != ProtocolHTTPS {
			proto = ProtocolHTTPS
		}
		if msg.Announce {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
				defer cancel()
				_, _ = d.register(ctx, ip, port, proto)
			}()
			continue
		}
		dev := msg.Device
		dev.IP, dev.Port, dev.Protocol, dev.LastSeen = ip, port, proto, time.Now()
		if d.cfg.OnDevice != nil {
			d.cfg.OnDevice(dev)
		}
	}
}

func (d *Discovery) isSelf(dev Device) bool {
	self := d.Self()
	if strings.EqualFold(dev.Fingerprint, self.Fingerprint) {
		return true
	}
	if d.cfg.Client != nil && d.cfg.Client.id != nil {
		return strings.EqualFold(dev.Fingerprint, d.cfg.Client.id.Fingerprint) ||
			strings.EqualFold(dev.Fingerprint, d.cfg.Client.id.HTTPFingerprint)
	}
	return false
}

func isVirtualOrFakeInterface(ifi net.Interface, ip4 net.IP) bool {
	if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 || ifi.Flags&net.FlagPointToPoint != 0 {
		return true
	}
	name := strings.ToLower(ifi.Name)
	for _, prefix := range []string{"utun", "tun", "tap", "ppp", "ipsec", "wg", "gif", "stf", "anpi", "awdl", "llw"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
		return true
	}
	if ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19) {
		return true
	}
	return false
}

func lanMulticastInterfaces() []net.Interface {
	all, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.Interface
	for _, ifi := range all {
		if ifi.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if ipnet, ok := addr.(*net.IPNet); ok {
				ip4 := ipnet.IP.To4()
				if !isVirtualOrFakeInterface(ifi, ip4) {
					out = append(out, ifi)
					break
				}
			}
		}
	}
	return out
}

func LANAddresses() []string {
	ifis, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, ifi := range ifis {
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if isVirtualOrFakeInterface(ifi, ip4) {
				continue
			}
			s := ip4.String()
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out
}

func lanScanTargets() []string {
	ifis, err := net.Interfaces()
	if err != nil {
		return nil
	}
	own := map[string]bool{}
	var priority []string
	var regular []string
	seen := map[string]bool{}

	for _, ifi := range ifis {
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if isVirtualOrFakeInterface(ifi, ip4) {
				continue
			}
			own[ip4.String()] = true
			base := ip4.Mask(net.CIDRMask(24, 32))
			hotOctets := []int{1, 2, int(ip4[3]) - 1, int(ip4[3]) + 1}
			for _, oct := range hotOctets {
				if oct >= 1 && oct <= 254 {
					cand := net.IPv4(base[0], base[1], base[2], byte(oct)).String()
					if !own[cand] && !seen[cand] {
						seen[cand] = true
						priority = append(priority, cand)
					}
				}
			}
			for i := 1; i < 255; i++ {
				candIP := net.IPv4(base[0], base[1], base[2], byte(i))
				cand := candIP.String()
				if own[cand] || seen[cand] {
					continue
				}
				seen[cand] = true
				regular = append(regular, cand)
				if len(priority)+len(regular) >= 512 {
					break
				}
			}
		}
	}
	return append(priority, regular...)
}

func listenMulticast(port int) (net.PacketConn, error) {
	lc := net.ListenConfig{Control: reuseControl}
	return lc.ListenPacket(context.Background(), "udp4", ":"+strconv.Itoa(port))
}
