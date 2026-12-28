//go:build !ios && !android && !js

package airpipe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultADBServerAddr = "127.0.0.1:5037"
	adbDialTimeout       = 250 * time.Millisecond
	adbIOTimeout         = 500 * time.Millisecond
)

// adbBridge passively watches a local ADB server (127.0.0.1:5037) over pure-Go TCP sockets
// without spawning subprocesses or requiring an adb binary in PATH. When an authorized USB
// Android device appears, it establishes or reuses a loopback forward to AirPipe (:53319)
// so Bus automatically upgrades any Wi-Fi/Overlay session to a Tier-5 wired USB mTLS tunnel.
type adbBridge struct {
	bus        *Bus
	addr       string
	remotePort int

	ctx      context.Context
	cancel   context.CancelFunc
	pokeCh   chan struct{}
	doneCh   chan struct{}
	stopOnce sync.Once

	mu       sync.Mutex
	forwards map[string]int // serial -> assigned 127.0.0.1 TCP port
}

func startPlatformADB(b *Bus) *adbBridge {
	return startADBBridge(b, defaultADBServerAddr)
}

func startADBBridge(b *Bus, serverAddr string) *adbBridge {
	if b == nil {
		return nil
	}
	serverAddr = strings.TrimSpace(serverAddr)
	if serverAddr == "" {
		serverAddr = defaultADBServerAddr
	}
	ctx, cancel := context.WithCancel(b.ctx)
	br := &adbBridge{
		bus:        b,
		addr:       serverAddr,
		remotePort: DefaultPort,
		ctx:        ctx,
		cancel:     cancel,
		pokeCh:     make(chan struct{}, 1),
		doneCh:     make(chan struct{}),
		forwards:   map[string]int{},
	}
	go br.watchLoop()
	return br
}

func (br *adbBridge) RoamNow() {
	if br == nil {
		return
	}
	select {
	case br.pokeCh <- struct{}{}:
	default:
	}
}

func (br *adbBridge) Stop() {
	if br == nil {
		return
	}
	br.stopOnce.Do(func() {
		br.cancel()
		<-br.doneCh
		br.clearForwards()
	})
}

func (br *adbBridge) clearForwards() {
	br.mu.Lock()
	defer br.mu.Unlock()
	for serial, port := range br.forwards {
		unregisterUSBForwardedPort(port)
		delete(br.forwards, serial)
	}
}

func (br *adbBridge) watchLoop() {
	defer close(br.doneCh)

	const (
		minMissingWait = 3 * time.Second
		maxMissingWait = 15 * time.Second
		idleDaemonWait = 2500 * time.Millisecond
		activeUSBWait  = 3 * time.Second
	)
	missingWait := minMissingWait

	for {
		daemonUp, hasDevices := br.pollOnce()
		var wait time.Duration
		if !daemonUp {
			wait = missingWait
			if missingWait < maxMissingWait {
				missingWait = min(missingWait*2, maxMissingWait)
			}
		} else {
			missingWait = minMissingWait
			if hasDevices {
				wait = activeUSBWait
			} else {
				wait = idleDaemonWait
			}
		}

		timer := time.NewTimer(wait)
		select {
		case <-br.ctx.Done():
			timer.Stop()
			return
		case <-br.pokeCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (br *adbBridge) pollOnce() (daemonUp bool, hasDevices bool) {
	if br.ctx.Err() != nil {
		return false, false
	}
	serials, ok := adbListDevices(br.ctx, br.addr)
	if !ok {
		br.clearForwards()
		return false, false
	}

	activeSet := make(map[string]bool, len(serials))
	for _, s := range serials {
		activeSet[s] = true
	}

	// Prune unplugged devices from our USB-forwarded port registry
	br.mu.Lock()
	for serial, oldPort := range br.forwards {
		if !activeSet[serial] {
			unregisterUSBForwardedPort(oldPort)
			delete(br.forwards, serial)
		}
	}
	br.mu.Unlock()

	if len(serials) == 0 {
		return true, false
	}

	for _, serial := range serials {
		if br.ctx.Err() != nil {
			break
		}
		localPort, err := adbEnsureForward(br.ctx, br.addr, serial, br.remotePort)
		if err != nil || localPort <= 0 {
			continue
		}
		br.recordForward(serial, localPort)
		br.bus.ConnectEndpoint("127.0.0.1", localPort)
	}
	return true, true
}

func (br *adbBridge) recordForward(serial string, localPort int) {
	br.mu.Lock()
	prev, exists := br.forwards[serial]
	if !exists || prev != localPort {
		if exists && prev > 0 {
			unregisterUSBForwardedPort(prev)
		}
		registerUSBForwardedPort(localPort)
		br.forwards[serial] = localPort
	}
	br.mu.Unlock()
}

func isWiredADBSerial(serial string) bool {
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return false
	}
	low := strings.ToLower(serial)
	// Exclude wireless mDNS ADB ("adb-xxx._adb-tls-connect._tcp") and TCP "adb connect host:port"
	if strings.Contains(low, "._tcp") {
		return false
	}
	if strings.Contains(serial, ":") && !strings.HasPrefix(low, "usb:") {
		return false
	}
	return true
}

func parseADBDevices(payload string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(payload, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		serial, state := fields[0], fields[1]
		if state != "device" || !isWiredADBSerial(serial) || seen[serial] {
			continue
		}
		seen[serial] = true
		out = append(out, serial)
	}
	return out
}

func parseADBForwardList(payload, serial string, remotePort int) int {
	wantRemote := "tcp:" + strconv.Itoa(remotePort)
	for _, line := range strings.Split(payload, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if fields[0] != serial || fields[2] != wantRemote || !strings.HasPrefix(fields[1], "tcp:") {
			continue
		}
		p, err := strconv.Atoi(strings.TrimPrefix(fields[1], "tcp:"))
		if err == nil && p > 0 && p <= 65535 {
			return p
		}
	}
	return 0
}

func adbOpenCommand(ctx context.Context, serverAddr, cmd string) (net.Conn, error) {
	if len(cmd) == 0 || len(cmd) > 0xffff {
		return nil, errors.New("airpipe: invalid adb command length")
	}
	d := net.Dialer{Timeout: adbDialTimeout}
	conn, err := d.DialContext(ctx, "tcp", serverAddr)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(adbIOTimeout))

	req := fmt.Sprintf("%04x%s", len(cmd), cmd)
	if _, err := io.WriteString(conn, req); err != nil {
		_ = conn.Close()
		return nil, err
	}

	var status [4]byte
	if _, err := io.ReadFull(conn, status[:]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	switch string(status[:]) {
	case "OKAY":
		return conn, nil
	case "FAIL":
		msg, _ := adbReadProtocolString(conn)
		_ = conn.Close()
		if msg == "" {
			msg = "adb command rejected"
		}
		return nil, errors.New("airpipe: adb: " + msg)
	default:
		_ = conn.Close()
		return nil, errors.New("airpipe: unexpected adb status header")
	}
}

func adbReadProtocolString(r io.Reader) (string, error) {
	var lenHex [4]byte
	if _, err := io.ReadFull(r, lenHex[:]); err != nil {
		return "", err
	}
	return adbReadProtocolStringWithHeader(r, lenHex)
}

func adbReadProtocolStringWithHeader(r io.Reader, lenHex [4]byte) (string, error) {
	n, err := strconv.ParseUint(string(lenHex[:]), 16, 16)
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

func adbListDevices(ctx context.Context, serverAddr string) ([]string, bool) {
	conn, err := adbOpenCommand(ctx, serverAddr, "host:devices")
	if err != nil {
		return nil, false
	}
	defer conn.Close()

	body, err := adbReadProtocolString(conn)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false
	}
	return parseADBDevices(body), true
}

func adbFindForward(ctx context.Context, serverAddr, serial string, remotePort int) (int, error) {
	for _, cmd := range []string{
		fmt.Sprintf("host-serial:%s:list-forward", serial),
		"host:list-forward",
	} {
		conn, err := adbOpenCommand(ctx, serverAddr, cmd)
		if err != nil {
			continue
		}
		body, rerr := adbReadProtocolString(conn)
		_ = conn.Close()
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			continue
		}
		if port := parseADBForwardList(body, serial, remotePort); port > 0 {
			return port, nil
		}
		return 0, nil
	}
	return 0, errors.New("airpipe: adb list-forward unavailable")
}

func adbEnsureForward(ctx context.Context, serverAddr, serial string, remotePort int) (int, error) {
	if existing, err := adbFindForward(ctx, serverAddr, serial, remotePort); err == nil && existing > 0 {
		return existing, nil
	}

	cmd := fmt.Sprintf("host-serial:%s:forward:tcp:0;tcp:%d", serial, remotePort)
	conn, err := adbOpenCommand(ctx, serverAddr, cmd)
	if err != nil {
		return 0, err
	}

	var hdr [4]byte
	_, rerr := io.ReadFull(conn, hdr[:])
	if errors.Is(rerr, io.EOF) {
		_ = conn.Close()
		return adbFindForward(ctx, serverAddr, serial, remotePort)
	}
	if rerr != nil {
		_ = conn.Close()
		return 0, rerr
	}

	var portStr string
	switch string(hdr[:]) {
	case "OKAY":
		// Standard AOSP adb server sends a second "OKAY" followed by <4-hex-len><resolved_port>.
		portStr, rerr = adbReadProtocolString(conn)
		_ = conn.Close()
		if errors.Is(rerr, io.EOF) {
			return adbFindForward(ctx, serverAddr, serial, remotePort)
		}
		if rerr != nil {
			return 0, rerr
		}
	case "FAIL":
		msg, _ := adbReadProtocolString(conn)
		_ = conn.Close()
		if msg == "" {
			msg = "adb forward rejected"
		}
		return 0, errors.New("airpipe: adb: " + msg)
	default:
		// Single-OKAY smart-socket response where hdr is already the 4-hex length of resolved_port.
		portStr, rerr = adbReadProtocolStringWithHeader(conn, hdr)
		_ = conn.Close()
		if rerr != nil {
			return 0, rerr
		}
	}

	port, err := strconv.Atoi(strings.TrimSpace(portStr))
	if err != nil || port <= 0 || port > 65535 {
		return adbFindForward(ctx, serverAddr, serial, remotePort)
	}
	return port, nil
}
