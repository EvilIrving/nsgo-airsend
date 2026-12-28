package airpipe

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHybridPostQuantumMLKEM768TLSNegotiation(t *testing.T) {
	idA, err := NewEphemeralIdentity()
	if err != nil {
		t.Fatal(err)
	}
	idB, err := NewEphemeralIdentity()
	if err != nil {
		t.Fatal(err)
	}

	srvCfg := idB.ServerTLSConfig()
	cliCfg := idA.ClientTLSConfig()
	if len(srvCfg.CurvePreferences) == 0 || srvCfg.CurvePreferences[0] != tls.X25519MLKEM768 {
		t.Fatalf("expected ServerTLSConfig CurvePreferences[0] == X25519MLKEM768, got %v", srvCfg.CurvePreferences)
	}
	if len(cliCfg.CurvePreferences) == 0 || cliCfg.CurvePreferences[0] != tls.X25519MLKEM768 {
		t.Fatalf("expected ClientTLSConfig CurvePreferences[0] == X25519MLKEM768, got %v", cliCfg.CurvePreferences)
	}

	// 1. Verify full Bus-to-Bus mTLS session negotiates X25519MLKEM768 by default.
	dirA, dirB := t.TempDir(), t.TempDir()
	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return "PQ-Mac" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return dirA },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := StartBus(BusConfig{
		Identity:     idB,
		Alias:        func() string { return "PQ-Phone" },
		Platform:     "iOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return dirB },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && (busA.PeerCount() == 0 || busB.PeerCount() == 0) {
		time.Sleep(10 * time.Millisecond)
	}
	if busA.PeerCount() != 1 || busB.PeerCount() != 1 {
		t.Fatalf("expected PQ peers connected, got A=%d B=%d", busA.PeerCount(), busB.PeerCount())
	}

	busA.mu.Lock()
	sessA := busA.sessions[idB.ID]
	busA.mu.Unlock()
	if sessA == nil {
		t.Fatal("missing active PeerSession on busA")
	}
	tlsConn, ok := sessA.conn.(*tls.Conn)
	if !ok {
		t.Fatalf("expected *tls.Conn, got %T", sessA.conn)
	}
	cs := tlsConn.ConnectionState()
	if cs.Version != tls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3, got %#x", cs.Version)
	}
	if cs.CurveID != tls.X25519MLKEM768 {
		t.Fatalf("expected hybrid post-quantum CurveID X25519MLKEM768 (%#x), got %#x", tls.X25519MLKEM768, cs.CurveID)
	}

	// 2. Verify classical-only peer compatibility (falls back cleanly to X25519).
	ln, err := tls.Listen("tcp", "127.0.0.1:0", idB.ServerTLSConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	srvErr := make(chan error, 1)
	go func() {
		c, aerr := ln.Accept()
		if aerr != nil {
			srvErr <- aerr
			return
		}
		defer c.Close()
		tc := c.(*tls.Conn)
		srvErr <- tc.Handshake()
	}()

	classicCli := idA.ClientTLSConfig()
	classicCli.CurvePreferences = []tls.CurveID{tls.X25519}
	cConn, err := tls.Dial("tcp", ln.Addr().String(), classicCli)
	if err != nil {
		t.Fatalf("classical X25519 fallback handshake failed: %v", err)
	}
	defer cConn.Close()
	if got := cConn.ConnectionState().CurveID; got != tls.X25519 {
		t.Fatalf("expected classical fallback CurveID X25519, got %#x", got)
	}
	if err := <-srvErr; err != nil {
		t.Fatalf("server classical fallback error: %v", err)
	}
}

func TestAsymmetricFirewallUnicastAP03BeaconEchoAndRateLimit(t *testing.T) {
	idServer, err := NewEphemeralIdentity()
	if err != nil {
		t.Fatal(err)
	}
	idSender, err := NewEphemeralIdentity()
	if err != nil {
		t.Fatal(err)
	}

	var senderOnline atomic.Bool
	dialedCh := make(chan int, 8)
	rServer := newRadar(
		idServer.ID,
		func() int { return 55319 },
		func(id NodeID) bool { return id == idSender.ID && senderOnline.Load() },
		nil,
		func(_ string, port int) {
			select {
			case dialedCh <- port:
			default:
			}
		},
	)
	rServer.onlinePeerIDs = func() []NodeID {
		if senderOnline.Load() {
			return []NodeID{idSender.ID}
		}
		return nil
	}

	serverPC, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rServer.pc = serverPC
	defer rServer.Stop()
	go rServer.readLoop(serverPC)

	senderPC, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer senderPC.Close()

	rSender := newRadar(idSender.ID, func() int { return 54321 }, nil, nil, nil)

	// 1. Self beacon must never echo or dial.
	if _, err := senderPC.WriteTo(rServer.encodeBeacon(), serverPC.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	_ = senderPC.SetReadDeadline(time.Now().Add(60 * time.Millisecond))
	buf := make([]byte, 64)
	if n, _, err := senderPC.ReadFrom(buf); err == nil {
		t.Fatalf("expected no echo for self beacon, got %d bytes", n)
	}

	// 2. Offline peer beacon must elicit a single 22-byte unicast AP03 echo back to senderPC AND trigger dialPeer.
	if _, err := senderPC.WriteTo(rSender.encodeBeacon(), serverPC.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	_ = senderPC.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	n, _, err := senderPC.ReadFrom(buf)
	if err != nil {
		t.Fatalf("expected unicast AP03 echo back to firewalled sender socket, got err=%v", err)
	}
	if n != beaconV3Len || string(buf[:4]) != "AP03" {
		t.Fatalf("invalid echo packet len=%d hdr=%q", n, buf[:4])
	}
	echoPort := int(uint16(buf[4])<<8 | uint16(buf[5]))
	if echoPort != 55319 {
		t.Fatalf("expected echoed TCP port 55319, got %d", echoPort)
	}
	var echoSalt, echoTok [8]byte
	copy(echoSalt[:], buf[6:14])
	copy(echoTok[:], buf[14:22])
	if echoTok != computeBeaconToken(echoSalt, idServer.ID) {
		t.Fatal("echoed AP03 blinded token did not match server identity")
	}

	select {
	case p := <-dialedCh:
		if p != 54321 {
			t.Fatalf("expected dialPeer to 54321, got %d", p)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected dialPeer alongside unicast echo")
	}

	// 3. Burst of repeated beacons within the 2s per-srcIP cooldown must be strictly rate-limited (0 extra echoes).
	for i := 0; i < 4; i++ {
		if _, err := senderPC.WriteTo(rSender.encodeBeacon(), serverPC.LocalAddr()); err != nil {
			t.Fatal(err)
		}
	}
	_ = senderPC.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
	if n, _, err := senderPC.ReadFrom(buf); err == nil {
		t.Fatalf("expected rate-limited silence within 2s cooldown, got unexpected echo (%d bytes)", n)
	}

	// 4. Bounded map check: flooding 300 distinct source IPs must never exceed 128 entries.
	for i := 0; i < 300; i++ {
		fakeIP := fmt.Sprintf("10.99.%d.%d", i/250, (i%250)+1)
		_ = rServer.shouldEchoBeacon(fakeIP)
	}
	rServer.mu.Lock()
	echoMapLen := len(rServer.lastEcho)
	rServer.lastEcho = map[string]time.Time{} // clear cooldown to test online suppression next
	rServer.mu.Unlock()
	if echoMapLen > beaconEchoMaxEntries {
		t.Fatalf("expected lastEcho map capped at %d, got %d", beaconEchoMaxEntries, echoMapLen)
	}

	// 5. Once sender's token is online, incoming beacons must NOT trigger unicast echo.
	senderOnline.Store(true)
	if _, err := senderPC.WriteTo(rSender.encodeBeacon(), serverPC.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	_ = senderPC.SetReadDeadline(time.Now().Add(80 * time.Millisecond))
	if n, _, err := senderPC.ReadFrom(buf); err == nil {
		t.Fatalf("expected zero echo when peer token is already online, got %d bytes", n)
	}

	// 6. End-to-end reverse-dial verification: firewalled node (whose advertised TCP port is unreachable)
	// sends one UDP beacon to a reachable Bus's radar socket and auto-connects via the unicast echo!
	busReachable, err := StartBus(BusConfig{
		Identity:     idServer,
		Alias:        func() string { return "Mac-Reachable" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return t.TempDir() },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busReachable.Stop()

	reachRadar := newRadar(idServer.ID, busReachable.Port, busReachable.isPeerOnline, busReachable.isEndpointOnline, busReachable.ConnectEndpoint)
	reachRadar.onlinePeerIDs = busReachable.onlinePeerIDs
	reachRadar.isPeerCoveredForIP = busReachable.isPeerCoveredForIP
	reachUDP, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	reachRadar.pc = reachUDP
	defer reachRadar.Stop()
	go reachRadar.readLoop(reachUDP)

	busFirewalled, err := StartBus(BusConfig{
		Identity:     idSender,
		Alias:        func() string { return "Win-Firewalled" },
		Platform:     "Windows",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return t.TempDir() },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busFirewalled.Stop()

	// Simulate inbound TCP blocked on Windows by advertising closed TCP port 1 in its outbound AP03 beacon,
	// so busReachable's forward TCP dial fails and ONLY the unicast AP03 echo -> reverse TCP dial can succeed!
	fwRadar := newRadar(idSender.ID, func() int { return 1 }, busFirewalled.isPeerOnline, busFirewalled.isEndpointOnline, busFirewalled.ConnectEndpoint)
	fwUDP, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fwRadar.pc = fwUDP
	defer fwRadar.Stop()
	go fwRadar.readLoop(fwUDP)

	if _, err := fwUDP.WriteTo(fwRadar.encodeBeacon(), reachUDP.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && (busReachable.PeerCount() == 0 || busFirewalled.PeerCount() == 0) {
		time.Sleep(10 * time.Millisecond)
	}
	if busReachable.PeerCount() != 1 || busFirewalled.PeerCount() != 1 {
		t.Fatalf("expected asymmetric-firewall reverse-dial session via unicast AP03 echo, got reachable=%d firewalled=%d",
			busReachable.PeerCount(), busFirewalled.PeerCount())
	}
}

func TestPersonalHotspotDefaultGatewayFastProbe(t *testing.T) {
	// 1. iOS Personal Hotspot (/28 subnet 172.20.10.0/28, client 172.20.10.2, host 172.20.10.1):
	_, iosNet, _ := net.ParseCIDR("172.20.10.0/28")
	iosIface := InterfaceNetwork{
		IP:        net.IPv4(172, 20, 10, 2),
		IPNet:     iosNet,
		Broadcast: net.IPv4(172, 20, 10, 15),
	}
	iosGWs := buildGatewayTargetsForNets([]InterfaceNetwork{iosIface}, nil)
	if len(iosGWs) == 0 || iosGWs[0] != "172.20.10.1" {
		t.Fatalf("expected iOS hotspot host 172.20.10.1 first, got %v", iosGWs)
	}
	for _, g := range iosGWs {
		if g == "172.20.10.254" {
			t.Fatalf("must not probe out-of-CIDR .254 on narrow /28 hotspot: %v", iosGWs)
		}
	}

	// 2. Android Personal Hotspot (/24 subnet 192.168.43.0/24) + multi-NIC with OS default gateway:
	_, lanNet, _ := net.ParseCIDR("192.168.1.0/24")
	_, hsNet, _ := net.ParseCIDR("192.168.43.0/24")
	nets := []InterfaceNetwork{
		{
			IP:        net.IPv4(192, 168, 1, 55),
			IPNet:     lanNet,
			Broadcast: net.IPv4(192, 168, 1, 255),
		},
		{
			IP:        net.IPv4(192, 168, 43, 88),
			IPNet:     hsNet,
			Broadcast: net.IPv4(192, 168, 43, 255),
		},
	}
	sysGWs := []net.IP{net.IPv4(192, 168, 43, 1)}
	targets := buildSubnetTargetsForNets(nets, sysGWs)
	if len(targets) < 10 {
		t.Fatalf("unexpected short target list: %v", targets)
	}
	// System default gateway (192.168.43.1) and both interfaces' .1 / .254 must sit at the very front
	// ahead of bulk /24 host addresses like 192.168.1.2!
	if targets[0] != "192.168.43.1" {
		t.Fatalf("expected system default gateway 192.168.43.1 at targets[0], got %q (front=%v)", targets[0], targets[:5])
	}
	frontSet := map[string]bool{}
	for _, h := range targets[:4] {
		frontSet[h] = true
	}
	for _, want := range []string{"192.168.43.1", "192.168.1.1", "192.168.1.254", "192.168.43.254"} {
		if !frontSet[want] {
			t.Fatalf("expected gateway candidate %s in top 4 targets, got %v", want, targets[:6])
		}
	}

	// 3. When own IP is .1 (hotspot host itself), .254 must be promoted to index 0 (and own .1 excluded).
	hostOnly := []InterfaceNetwork{{
		IP:        net.IPv4(192, 168, 43, 1),
		IPNet:     hsNet,
		Broadcast: net.IPv4(192, 168, 43, 255),
	}}
	hostGWs := buildGatewayTargetsForNets(hostOnly, nil)
	if len(hostGWs) == 0 || hostGWs[0] != "192.168.43.254" {
		t.Fatalf("expected .254 promoted when own IP is .1, got %v", hostGWs)
	}

	// 4. Verify zero-subprocess /proc/net/route parser (little-endian hex 012BA8C0 == 192.168.43.1).
	procSample := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\n" +
		"wlan0\t00000000\t012BA8C0\t0003\t0\t0\t100\t00000000\n" +
		"wlan0\t002BA8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\n"
	parsedGWs := parseProcNetRoute([]byte(procSample))
	if len(parsedGWs) != 1 || parsedGWs[0].String() != "192.168.43.1" {
		t.Fatalf("expected 192.168.43.1 from /proc/net/route, got %v", parsedGWs)
	}
	_ = systemDefaultGateways() // ensure OS native route RIB / table reader executes cleanly without panicking

	// 5. Verify BurstBeacons immediately probes gateway candidates before any /24 SweepSubnets runs.
	gwLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer gwLn.Close()
	go func() {
		for {
			c, aerr := gwLn.Accept()
			if aerr != nil {
				return
			}
			_ = c.Close()
		}
	}()
	gwPort := gwLn.Addr().(*net.TCPAddr).Port

	selfID, _ := NewEphemeralIdentity()
	fastDialed := make(chan string, 2)
	r := newRadar(selfID.ID, func() int { return 53319 }, nil, nil, func(ip string, port int) {
		select {
		case fastDialed <- net.JoinHostPort(ip, strconv.Itoa(port)):
		default:
		}
	})
	r.probePort = gwPort
	r.gatewayTargetsFn = func() []string { return []string{"127.0.0.1"} }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.BurstBeacons(ctx)

	select {
	case got := <-fastDialed:
		want := net.JoinHostPort("127.0.0.1", strconv.Itoa(gwPort))
		if got != want {
			t.Fatalf("expected immediate gateway fast-probe to %s, got %s", want, got)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("BurstBeacons failed to fast-probe hotspot gateway immediately")
	}
}

type mockADBServer struct {
	ln            net.Listener
	targetBackend string

	mu            sync.Mutex
	devicesLine   string
	forwards      map[string]int // serial -> localPort
	forwardCount  int
	proxyLn       []net.Listener
}

func newMockADBServer(t *testing.T, targetBackend string) *mockADBServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &mockADBServer{
		ln:            ln,
		targetBackend: targetBackend,
		forwards:      map[string]int{},
	}
	go m.serve()
	return m
}

func (m *mockADBServer) Addr() string {
	return m.ln.Addr().String()
}

func (m *mockADBServer) SetDevices(lines string) {
	m.mu.Lock()
	m.devicesLine = lines
	m.mu.Unlock()
}

func (m *mockADBServer) ForwardAllocations() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.forwardCount
}

func (m *mockADBServer) ForwardedPort(serial string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.forwards[serial]
}

func (m *mockADBServer) Close() {
	_ = m.ln.Close()
	m.mu.Lock()
	lns := append([]net.Listener(nil), m.proxyLn...)
	m.proxyLn = nil
	m.mu.Unlock()
	for _, pln := range lns {
		_ = pln.Close()
	}
}

func (m *mockADBServer) serve() {
	for {
		c, err := m.ln.Accept()
		if err != nil {
			return
		}
		go m.handleConn(c)
	}
}

func (m *mockADBServer) handleConn(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	var lenHex [4]byte
	if _, err := io.ReadFull(c, lenHex[:]); err != nil {
		return
	}
	n, err := strconv.ParseUint(string(lenHex[:]), 16, 16)
	if err != nil {
		return
	}
	cmdBuf := make([]byte, n)
	if _, err := io.ReadFull(c, cmdBuf); err != nil {
		return
	}
	cmd := string(cmdBuf)

	writeProtoStr := func(s string) {
		_, _ = io.WriteString(c, fmt.Sprintf("%04x%s", len(s), s))
	}

	switch {
	case cmd == "host:devices":
		m.mu.Lock()
		body := m.devicesLine
		m.mu.Unlock()
		_, _ = io.WriteString(c, "OKAY")
		writeProtoStr(body)

	case strings.HasSuffix(cmd, ":list-forward") || cmd == "host:list-forward":
		var filterSerial string
		if strings.HasPrefix(cmd, "host-serial:") {
			rest := strings.TrimPrefix(cmd, "host-serial:")
			filterSerial, _, _ = strings.Cut(rest, ":")
		}
		m.mu.Lock()
		var sb strings.Builder
		for s, lp := range m.forwards {
			if filterSerial == "" || filterSerial == s {
				sb.WriteString(fmt.Sprintf("%s tcp:%d tcp:%d\n", s, lp, DefaultPort))
			}
		}
		m.mu.Unlock()
		_, _ = io.WriteString(c, "OKAY")
		writeProtoStr(sb.String())

	case strings.Contains(cmd, ":forward:tcp:0;tcp:"):
		// Format: host-serial:<serial>:forward:tcp:0;tcp:53319
		rest := strings.TrimPrefix(cmd, "host-serial:")
		serial, fwdSpec, ok := strings.Cut(rest, ":forward:")
		if !ok || fwdSpec != fmt.Sprintf("tcp:0;tcp:%d", DefaultPort) {
			_, _ = io.WriteString(c, "FAIL")
			writeProtoStr("unsupported forward spec")
			return
		}
		pln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			_, _ = io.WriteString(c, "FAIL")
			writeProtoStr(err.Error())
			return
		}
		localPort := pln.Addr().(*net.TCPAddr).Port
		m.mu.Lock()
		m.forwards[serial] = localPort
		m.forwardCount++
		m.proxyLn = append(m.proxyLn, pln)
		m.mu.Unlock()

		go func() {
			for {
				inConn, aerr := pln.Accept()
				if aerr != nil {
					return
				}
				go func(src net.Conn) {
					dst, derr := net.DialTimeout("tcp", m.targetBackend, 2*time.Second)
					if derr != nil {
						_ = src.Close()
						return
					}
					go func() {
						_, _ = io.Copy(dst, src)
						_ = dst.Close()
					}()
					_, _ = io.Copy(src, dst)
					_ = src.Close()
				}(inConn)
			}
		}()

		// Real AOSP adb server v36/v37 wire response: transport "OKAY" + forward "OKAY" + <4hex><port>
		_, _ = io.WriteString(c, "OKAYOKAY")
		writeProtoStr(strconv.Itoa(localPort))

	default:
		_, _ = io.WriteString(c, "FAIL")
		writeProtoStr("unknown command: " + cmd)
	}
}

func TestDesktopUSBADBWiredBridgeAutoForwardAndSessionUpgrade(t *testing.T) {
	if runtime.GOOS == "ios" || runtime.GOOS == "android" || runtime.GOOS == "js" {
		t.Skip("desktop USB ADB bridge is disabled on mobile/web targets")
	}

	idDesktop, err := NewEphemeralIdentity()
	if err != nil {
		t.Fatal(err)
	}
	idPhone, err := NewEphemeralIdentity()
	if err != nil {
		t.Fatal(err)
	}

	busDesktop, err := StartBus(BusConfig{
		Identity:     idDesktop,
		Alias:        func() string { return "Mac-Studio" },
		Platform:     "macOS",
		Addr:         ":0",
		ReceiveDir:   func() string { return t.TempDir() },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busDesktop.Stop()

	gotClip := make(chan string, 4)
	busPhone, err := StartBus(BusConfig{
		Identity:     idPhone,
		Alias:        func() string { return "Pixel-9-Pro" },
		Platform:     "Android",
		Addr:         ":0",
		ReceiveDir:   func() string { return t.TempDir() },
		DisableRadar: true,
		OnClipText:   func(_ PeerInfo, txt string) { gotClip <- txt },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busPhone.Stop()

	// Step 1: If the host has an active LAN IPv4 interface, establish an initial Tier-3 Wi-Fi LAN session
	// first so we prove plugging in a USB cable seamlessly upgrades Tier-3 LinkLAN -> Tier-5 LinkUSB!
	lanIPs := LANAddresses()
	if len(lanIPs) > 0 {
		busDesktop.ConnectEndpoint(lanIPs[0], busPhone.Port())
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && busDesktop.PeerCount() == 0 {
			time.Sleep(10 * time.Millisecond)
		}
		if busDesktop.PeerCount() == 1 {
			p0 := busDesktop.Peers()[0]
			if kind := PeerLinkKind(p0); kind != LinkLAN {
				t.Fatalf("expected initial wireless session classified as LinkLAN, got %q (IP=%s)", kind, p0.IP)
			}
		}
	}

	// Step 2: Start mock ADB server on 127.0.0.1:<ephemeral>, including wireless/unauthorized noise entries
	// alongside one authorized USB device "PIXEL9PROUSB\tdevice".
	mockADB := newMockADBServer(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(busPhone.Port())))
	defer mockADB.Close()
	mockADB.SetDevices(strings.Join([]string{
		"List of devices attached",
		"192.168.1.88:5555\tdevice",
		"adb-R5CT12-xy._adb-tls-connect._tcp\tdevice",
		"UNAUTH001\tunauthorized",
		"PIXEL9PROUSB\tdevice",
		"",
	}, "\n"))

	br := startADBBridge(busDesktop, mockADB.Addr())
	defer br.Stop()

	// Wait for auto-forward + Tier-5 USB loopback session establishment/upgrade.
	var usbPeer PeerInfo
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		peers := busDesktop.Peers()
		if len(peers) == 1 && PeerLinkKind(peers[0]) == LinkUSB && peers[0].IP == "127.0.0.1" {
			usbPeer = peers[0]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if PeerLinkKind(usbPeer) != LinkUSB || usbPeer.IP != "127.0.0.1" {
		t.Fatalf("expected session upgraded to wired LinkUSB over 127.0.0.1, got %+v (kind=%s)",
			usbPeer, PeerLinkKind(usbPeer))
	}

	fwdPort := mockADB.ForwardedPort("PIXEL9PROUSB")
	if fwdPort <= 0 || usbPeer.ListenPort != fwdPort {
		t.Fatalf("expected PeerInfo.ListenPort == forwarded port %d, got %d", fwdPort, usbPeer.ListenPort)
	}
	if !isUSBForwardedPort(fwdPort) {
		t.Fatalf("expected forwarded port %d registered in thread-safe USB set", fwdPort)
	}
	// Verify PeerLinkKind also classifies via USB-forwarded port set even if Platform were omitted.
	if kind := PeerLinkKind(PeerInfo{IP: "127.0.0.1", ListenPort: fwdPort}); kind != LinkUSB {
		t.Fatalf("expected port-registered loopback peer classified as LinkUSB, got %q", kind)
	}
	if mockADB.ForwardAllocations() != 1 {
		t.Fatalf("expected exactly 1 forward allocation (wireless ADB ignored), got %d", mockADB.ForwardAllocations())
	}

	// Step 3: Trigger repeated ADB polls and verify existing forward is reused via list-forward (zero port leak).
	br.pollOnce()
	br.pollOnce()
	if mockADB.ForwardAllocations() != 1 {
		t.Fatalf("expected existing forward reused without multiplying ports, allocations=%d", mockADB.ForwardAllocations())
	}

	// Step 4: Verify end-to-end encrypted data transfer over the wired USB tunnel.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := busDesktop.PushClipTextWait(ctx, idPhone.ID, "wired-usb-adb-payload", false); err != nil {
		t.Fatalf("PushClipTextWait over USB tunnel failed: %v", err)
	}
	select {
	case msg := <-gotClip:
		if msg != "wired-usb-adb-payload" {
			t.Fatalf("unexpected USB payload: %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for clipboard text over USB tunnel")
	}

	// Step 5: Unplug USB device + shut down ADB server -> verify clean port unregistration and quiet backoff.
	mockADB.SetDevices("List of devices attached\n\n")
	br.pollOnce()
	if isUSBForwardedPort(fwdPort) {
		t.Fatalf("expected unplugged USB port %d unregistered cleanly", fwdPort)
	}
	mockADB.Close()
	if up, has := br.pollOnce(); up || has {
		t.Fatalf("expected quiet backoff when ADB daemon is not running, got up=%v has=%v", up, has)
	}
}

func TestLowPowerModeAdaptiveHeartbeatSafety(t *testing.T) {
	idLowA, _ := NewEphemeralIdentity()
	idLowB, _ := NewEphemeralIdentity()
	idNormA, _ := NewEphemeralIdentity()
	idNormB, _ := NewEphemeralIdentity()

	gotLowClip := make(chan string, 2)
	busLowA, err := StartBus(BusConfig{
		Identity:     idLowA,
		Alias:        func() string { return "Sleeping-Phone-A" },
		Platform:     "iOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(t.TempDir(), "rx") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busLowA.Stop()

	busLowB, err := StartBus(BusConfig{
		Identity:     idLowB,
		Alias:        func() string { return "Sleeping-Phone-B" },
		Platform:     "Android",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(t.TempDir(), "rx") },
		DisableRadar: true,
		OnClipText:   func(_ PeerInfo, txt string) { gotLowClip <- txt },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busLowB.Stop()

	busNormA, err := StartBus(BusConfig{
		Identity:     idNormA,
		Alias:        func() string { return "Active-Mac-A" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(t.TempDir(), "rx") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busNormA.Stop()

	busNormB, err := StartBus(BusConfig{
		Identity:     idNormB,
		Alias:        func() string { return "Active-Mac-B" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(t.TempDir(), "rx") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busNormB.Stop()

	// Enable LowPowerMode on the sleeping pair before connecting so no streams are in flight.
	busLowA.SetLowPowerMode(true)
	busLowB.SetLowPowerMode(true)
	if !busLowA.LowPowerMode() || !busLowB.LowPowerMode() {
		t.Fatal("expected LowPowerMode() == true")
	}

	busLowA.ConnectEndpoint("127.0.0.1", busLowB.Port())
	busNormA.ConnectEndpoint("127.0.0.1", busNormB.Port())

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if busLowA.PeerCount() == 1 && busLowB.PeerCount() == 1 && busNormA.PeerCount() == 1 && busNormB.PeerCount() == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if busLowA.PeerCount() != 1 || busNormA.PeerCount() != 1 {
		t.Fatalf("sessions failed to connect: low=%d norm=%d", busLowA.PeerCount(), busNormA.PeerCount())
	}

	busLowA.mu.Lock()
	sessLow := busLowA.sessions[idLowB.ID]
	busLowA.mu.Unlock()

	busNormA.mu.Lock()
	sessNorm := busNormA.sessions[idNormB.ID]
	busNormA.mu.Unlock()

	// Verify adaptive policy invariants when idle vs when a stream is in flight.
	pingLow, cutoffLow, readLow, ticksLow := sessLow.heartbeatPolicy()
	pingNorm, cutoffNorm, readNorm, _ := sessNorm.heartbeatPolicy()
	if pingLow <= pingNorm || cutoffLow <= cutoffNorm || readLow <= cutoffLow || ticksLow <= 4 {
		t.Fatalf("unexpected low-power policy: low=(%v,%v,%v,%d) norm=(%v,%v,%v)",
			pingLow, cutoffLow, readLow, ticksLow, pingNorm, cutoffNorm, readNorm)
	}
	if sessLow.healthyRecvWindow() <= pingLow || sessLow.onlineRecvWindow() <= pingLow {
		t.Fatalf("low-power healthy/online windows (%v / %v) must exceed ping interval %v to prevent false disconnects",
			sessLow.healthyRecvWindow(), sessLow.onlineRecvWindow(), pingLow)
	}

	// Simulate an in-flight stream on sessLow and verify heartbeatPolicy immediately tightens pingAfter back to normal!
	sessLow.pendingCommits.Add(1)
	pingActive, _, _, _ := sessLow.heartbeatPolicy()
	sessLow.pendingCommits.Add(-1)
	if pingActive != pingNorm {
		t.Fatalf("expected active-stream low-power session to use responsive pingAfter %v, got %v", pingNorm, pingActive)
	}

	// Wait across one full 4s heartbeat tick (~4.5s) simultaneously for both pairs:
	// - Normal idle session must fire its 4s PING (pingsSent >= 2).
	// - Low-power idle session must suppress the 4s PING (pingsSent == 1) while keeping both sides connected!
	time.Sleep(4500 * time.Millisecond)

	normPings := sessNorm.pingsSent.Load()
	lowPings := sessLow.pingsSent.Load()
	if normPings < 2 {
		t.Fatalf("expected normal session to send >= 2 PINGs over 4.5s, got %d", normPings)
	}
	if lowPings != 1 {
		t.Fatalf("expected low-power idle session to relax 4s PING (staying at 1 initial PING), got %d", lowPings)
	}
	if !busLowA.isPeerOnline(idLowB.ID) || !busLowB.isPeerOnline(idLowA.ID) {
		t.Fatal("expected both low-power peers to remain online with zero false disconnects")
	}

	// Leaving low-power mode (screen wake) must immediately nudge an outbound PING and pass traffic cleanly.
	busLowA.SetLowPowerMode(false)
	busLowB.SetLowPowerMode(false)
	if sessLow.pingsSent.Load() < 2 {
		t.Fatalf("expected SetLowPowerMode(false) wake transition to nudge an immediate PING, got %d", sessLow.pingsSent.Load())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := busLowA.PushClipTextWait(ctx, idLowB.ID, "wake-from-low-power-ok", false); err != nil {
		t.Fatalf("transfer after waking from low-power mode failed: %v", err)
	}
	select {
	case got := <-gotLowClip:
		if got != "wake-from-low-power-ok" {
			t.Fatalf("unexpected clip text after low-power wake: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for clip text after low-power wake")
	}
}
