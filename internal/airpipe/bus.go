package airpipe

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type OutgoingFile struct {
	Name       string
	Size       int64
	ModUnix    int64
	MIME       string
	GroupID    string // optional: links Live Photo still+video or camera burst sequence
	SubRole    string // optional: "live_still" | "live_video" | "motion_photo" | "burst"
	BatchID    string // optional: groups a multi-file user action into a single receiver batch folder
	BatchTotal int    // optional: total loose top-level files in the sender's batch
	Clipboard  bool
	Gallery    bool
	Quiet      bool
	Open       func() (io.ReadCloser, error)
	OnAck      func() // optional: invoked once the peer acknowledges committing this file to disk
}

type BusConfig struct {
	Identity             *Identity
	Alias                func() string
	Model                string
	Platform             string
	Addr                 string // ":53319" when empty; "127.0.0.1:0" in tests
	ReceiveDir           func() string
	PublishDir           func() string // private staging for draft media; falls back to ReceiveDir
	AutoAccept           func() bool
	CanAcceptPeer        func(peer PeerInfo) bool
	IsTrustedPeer        func(peer PeerInfo) bool
	TrustsPeer           func(peerID NodeID) bool
	RequireExplicitTrust func() bool
	RequireTargetConfirm func() bool
	BatchSubdirThreshold int // when > 1, auto-groups >= N loose top-level incoming files into "<Peer> YYYY-MM-DD HH.MM.SS/"
	DisableRadar         bool
	KnownEndpoints       []string // persisted "ip:port" hints for instant <5ms reconnect

	// Optional protocol capability override (primarily for benchmarks)
	AdvertiseCaps *uint32

	OnPeersChanged   func([]PeerInfo)
	OnEndpointSeen   func(addr string)
	OnFilesRelocated func(moves map[string]string)
	OnClipText       func(PeerInfo, string)
	OnClipTextReq    func(PeerInfo, ClipTextRequest)
	OnClipImage      func(PeerInfo, []byte)
	OnProgress       func(TransferProgress)
	OnFileReceived   func(PeerInfo, ReceivedFile)
	OnBatchReceived  func(PeerInfo, []ReceivedFile) // optional coalesced callback for FrameSmallBatch; falls back to OnFileReceived per file
	OnPublish        func(PeerInfo, PublishRequest)
	OnTransferOffer  func(PeerInfo, TransferOfferPayload, func(accept, trust bool, reason string))
	OnPeerPaired     func(PeerInfo)
	OnOfferWaiting   func(PeerInfo, TransferOfferPayload)
	OnOfferResolved  func(PeerInfo, TransferOfferPayload)
}

type Bus struct {
	cfg      BusConfig
	id       *Identity
	ln       net.Listener
	port     atomic.Int64
	radar    *radar
	p2p      *p2pBridge
	adb      *adbBridge
	lowPower atomic.Bool

	ctx    context.Context
	cancel context.CancelFunc

	mu             sync.Mutex
	sessions       map[NodeID]*PeerSession
	dialing        map[string]bool
	inboundClips   map[string]time.Time
	lastInboundKey string
	closed         bool
}

func tuneTCPConn(rawConn net.Conn) {
	tc, ok := rawConn.(*net.TCPConn)
	if !ok {
		return
	}
	_ = tc.SetNoDelay(true)
	_ = tc.SetKeepAlive(true)
	_ = tc.SetKeepAlivePeriod(5 * time.Second)
	// Expand OS kernel TCP send/receive buffers to 4 MiB so Wi-Fi 6/6E/7 links reach full throughput
	// on multi-gigabyte video streams without window-starvation stalls.
	_ = tc.SetReadBuffer(SocketBufferBytes)
	_ = tc.SetWriteBuffer(SocketBufferBytes)
}

func StartBus(cfg BusConfig) (*Bus, error) {
	if cfg.Identity == nil {
		return nil, errors.New("airpipe: nil identity")
	}
	addr := cfg.Addr
	if addr == "" {
		addr = ":" + strconv.Itoa(DefaultPort)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil && cfg.Addr == "" {
		// Fallback to ephemeral TCP port if another AirPipe node runs on the same machine
		ln, err = net.Listen("tcp", ":0")
	}
	if err != nil {
		return nil, fmt.Errorf("airpipe: listen tcp: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	b := &Bus{
		cfg:          cfg,
		id:           cfg.Identity,
		ln:           ln,
		ctx:          ctx,
		cancel:       cancel,
		sessions:     map[NodeID]*PeerSession{},
		dialing:      map[string]bool{},
		inboundClips: map[string]time.Time{},
	}
	if tcp, ok := ln.Addr().(*net.TCPAddr); ok {
		b.port.Store(int64(tcp.Port))
	}

	if cfg.ReceiveDir != nil {
		go PruneStaleParts(cfg.ReceiveDir(), resumePartMaxAge)
	}

	go b.acceptLoop()

	if !cfg.DisableRadar {
		b.radar = newRadar(
			b.id.ID,
			b.Port,
			b.isPeerOnline,
			b.isEndpointOnline,
			b.ConnectEndpoint,
		)
		b.radar.onlinePeerIDs = b.onlinePeerIDs
		b.radar.isPeerCoveredForIP = b.isPeerCoveredForIP
		for _, ep := range cfg.KnownEndpoints {
			if h, pStr, err := net.SplitHostPort(ep); err == nil {
				if p, err := strconv.Atoi(pStr); err == nil {
					b.radar.rememberEndpoint(h, p)
				}
			}
		}
		_ = b.radar.Start()
		b.p2p = startPlatformP2P(b)
		b.adb = startPlatformADB(b)
		go b.meshWatchdog()
	}
	return b, nil
}

func (b *Bus) NodeID() NodeID { return b.id.ID }
func (b *Bus) Port() int      { return int(b.port.Load()) }

func (b *Bus) Stop() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	active := make([]*PeerSession, 0, len(b.sessions))
	for _, s := range b.sessions {
		active = append(active, s)
	}
	b.sessions = map[NodeID]*PeerSession{}
	b.mu.Unlock()

	b.cancel()
	if b.adb != nil {
		b.adb.Stop()
	}
	if b.p2p != nil {
		b.p2p.Stop()
	}
	if b.radar != nil {
		b.radar.Stop()
	}
	_ = b.ln.Close()
	for _, s := range active {
		s.Close()
	}
}

// SuspendSessions sends clean TCP FINs right before iOS freezes the background process
// so remote peers immediately detect sleep instead of waiting on a frozen half-open socket.
func (b *Bus) SuspendSessions() {
	b.mu.Lock()
	active := make([]*PeerSession, 0, len(b.sessions))
	for _, s := range b.sessions {
		active = append(active, s)
	}
	b.sessions = map[NodeID]*PeerSession{}
	b.mu.Unlock()
	for _, s := range active {
		s.Close()
	}
}

// RoamNow rotates the privacy beacon salt and fires an immediate beacon burst + 320ms subnet sweep
// on network switch or system wake.
func (b *Bus) RoamNow() {
	if b.adb != nil {
		b.adb.RoamNow()
	}
	if b.p2p != nil {
		b.p2p.RoamNow()
	}
	if b.radar == nil {
		return
	}
	b.radar.rotateSalt()
	go func() {
		ctx, cancel := context.WithTimeout(b.ctx, 5*time.Second)
		defer cancel()
		go b.radar.BurstBeacons(ctx)
		b.radar.SweepSubnets(ctx)
	}()
}

func (b *Bus) isEndpointCoveredLocked(host string, port int) bool {
	candTier := EndpointTier(host)
	for _, s := range b.sessions {
		if s.retiring.Load() || s.SinceLastRecv() >= s.healthyRecvWindow() {
			continue
		}
		if s.ip == host && s.Info().ListenPort == port {
			return true
		}
		// If host:port is another advertised address of an already-healthy peer at the same
		// or lower tier (e.g. Tailscale IPv6 when IPv4 is already connected), do not redial.
		if candTier <= EndpointTier(s.ip) {
			for _, ep := range s.peerEndpoints() {
				if h, p, ok := normalizePeerEndpoint(ep); ok && h == host && p == port {
					return true
				}
			}
		}
	}
	return false
}

func (b *Bus) isEndpointOnline(host string, port int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.isEndpointCoveredLocked(host, port)
}

func (b *Bus) ConnectEndpoint(host string, port int) {
	if host == "" || port <= 0 {
		return
	}
	target := net.JoinHostPort(host, strconv.Itoa(port))
	b.mu.Lock()
	if b.closed || b.dialing[target] {
		b.mu.Unlock()
		return
	}
	if b.isEndpointCoveredLocked(host, port) {
		b.mu.Unlock()
		return
	}
	b.dialing[target] = true
	b.mu.Unlock()

	go func() {
		defer func() {
			b.mu.Lock()
			delete(b.dialing, target)
			b.mu.Unlock()
		}()
		dialer := &net.Dialer{Timeout: 2 * time.Second, KeepAlive: 5 * time.Second}
		if lip := LocalIPForPeer(host); lip != nil {
			dialer.LocalAddr = &net.TCPAddr{IP: lip}
		}
		rawConn, err := dialer.DialContext(b.ctx, "tcp", target)
		if err != nil {
			return
		}
		tuneTCPConn(rawConn)
		cfg := b.id.ClientTLSConfig()
		cfg.ServerName = host // key for TLS 1.3 PSK session ticket cache across reconnects
		tlsConn := tls.Client(rawConn, cfg)
		b.handshakeAndAdmit(tlsConn, true)
	}()
}

func (b *Bus) acceptLoop() {
	for {
		rawConn, err := b.ln.Accept()
		if err != nil {
			return
		}
		tuneTCPConn(rawConn)
		tlsConn := tls.Server(rawConn, b.id.ServerTLSConfig())
		go b.handshakeAndAdmit(tlsConn, false)
	}
}

func (b *Bus) hasHighTierSession() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.sessions {
		if s.SinceLastRecv() < s.healthyRecvWindow() && EndpointTier(s.ip) >= 3 {
			return true
		}
	}
	return false
}

func (b *Bus) pingActiveSessions() {
	b.mu.Lock()
	list := make([]*PeerSession, 0, len(b.sessions))
	for _, s := range b.sessions {
		if !s.retiring.Load() {
			list = append(list, s)
		}
	}
	b.mu.Unlock()
	for _, s := range list {
		s.sendPingFrame()
	}
}

func (b *Bus) admitExternalConn(rawConn net.Conn, outbound bool, serverName string) {
	if rawConn == nil {
		return
	}
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		_ = rawConn.Close()
		return
	}
	tuneTCPConn(rawConn)
	if outbound {
		cfg := b.id.ClientTLSConfig()
		if serverName != "" {
			cfg.ServerName = serverName
		}
		tlsConn := tls.Client(rawConn, cfg)
		b.handshakeAndAdmit(tlsConn, true)
		return
	}
	tlsConn := tls.Server(rawConn, b.id.ServerTLSConfig())
	b.handshakeAndAdmit(tlsConn, false)
}

func (b *Bus) handshakeAndAdmit(tlsConn *tls.Conn, outbound bool) {
	hctx, cancel := context.WithTimeout(b.ctx, 4*time.Second)
	err := tlsConn.HandshakeContext(hctx)
	cancel()
	if err != nil {
		_ = tlsConn.Close()
		return
	}
	cs := tlsConn.ConnectionState()
	peerID, err := PeerNodeIDFromTLS(cs)
	if err != nil || peerID == b.id.ID || peerID.IsZero() {
		_ = tlsConn.Close()
		return
	}
	wireVer := ProtocolVersion
	caps := DefaultCapabilities
	if b.cfg.AdvertiseCaps != nil {
		caps = *b.cfg.AdvertiseCaps
	}
	var selfEps []string
	if caps&CapEndpointMap != 0 {
		selfEps = AdvertisedEndpoints(b.Port())
	}

	// Simultaneous full-duplex HELLO exchange inside mutual-TLS 1.3 encrypted tunnel
	var trustsPeerPtr *bool
	if b.cfg.TrustsPeer != nil {
		v := b.cfg.TrustsPeer(peerID)
		trustsPeerPtr = &v
	} else if b.cfg.IsTrustedPeer != nil {
		v := b.cfg.IsTrustedPeer(PeerInfo{ID: peerID})
		trustsPeerPtr = &v
	} else if b.cfg.CanAcceptPeer != nil {
		v := b.cfg.CanAcceptPeer(PeerInfo{ID: peerID})
		trustsPeerPtr = &v
	}
	var autoAcceptPtr *bool
	if b.cfg.AutoAccept != nil {
		v := b.cfg.AutoAccept()
		autoAcceptPtr = &v
	}
	myHello := HelloPayload{
		Proto:      ProtocolVersion,
		Caps:       caps,
		MaxChunk:   ChunkSize,
		Alias:      b.alias(),
		Model:      b.cfg.Model,
		Platform:   b.cfg.Platform,
		ListenPort: b.Port(),
		Endpoints:  selfEps,
		AutoAccept: autoAcceptPtr,
		TrustsPeer: trustsPeerPtr,
	}
	helloPayload := padJSONPayload(mustJSON(myHello))
	_ = tlsConn.SetDeadline(time.Now().Add(4 * time.Second))
	writeErrCh := make(chan error, 1)
	go func() {
		writeErrCh <- writeFrameVersion(tlsConn, uint8(wireVer), Frame{Type: FrameHello, Payload: helloPayload})
	}()
	inFrame, rerr := readFrame(tlsConn)
	werr := <-writeErrCh
	_ = tlsConn.SetDeadline(time.Time{})
	if rerr != nil || werr != nil || inFrame.Type != FrameHello {
		_ = tlsConn.Close()
		return
	}
	var peerHello HelloPayload
	if err := json.Unmarshal(inFrame.Payload, &peerHello); err != nil {
		_ = tlsConn.Close()
		return
	}
	if strings.TrimSpace(peerHello.Alias) == "" {
		peerHello.Alias = peerID.Hex()[:8]
	}

	ip, remotePortStr, _ := net.SplitHostPort(tlsConn.RemoteAddr().String())
	if outbound {
		if remotePort, err := strconv.Atoi(remotePortStr); err == nil && isUSBForwardedPort(remotePort) {
			if parsed := net.ParseIP(ip); parsed != nil && parsed.IsLoopback() {
				peerHello.ListenPort = remotePort
			}
		}
	}
	b.ingestPeerEndpoints(ip, peerHello.ListenPort, peerHello.Endpoints)

	sess := newPeerSession(b.id.ID, peerID, uint8(wireVer), peerHello, ip, tlsConn, outbound, sessionCallbacks{
		receiveDir:       b.cfg.ReceiveDir,
		publishDir:       b.cfg.PublishDir,
		autoAccept:       b.cfg.AutoAccept,
		canAcceptPeer:    b.cfg.CanAcceptPeer,
		isTrustedPeer:    b.cfg.IsTrustedPeer,
		batchThreshold:   func() int { return b.cfg.BatchSubdirThreshold },
		lowPower:         b.LowPowerMode,
		onFilesRelocated: b.cfg.OnFilesRelocated,
		onPublish:        b.cfg.OnPublish,
		onTransferOffer:  b.cfg.OnTransferOffer,
		onRTT:            b.emitPeers,
		onHelloUpdate: func(ps *PeerSession, upd HelloUpdatePayload) {
			b.ingestPeerEndpoints(ps.ip, ps.Info().ListenPort, upd.Endpoints)
			b.emitPeers()
			b.gossipPeerMesh()
		},
		onPeerMesh: b.handleInboundPeerMesh,
		onClipText: func(p PeerInfo, req ClipTextRequest) {
			key := CanonicalTextKey(req.Text)
			if req.Ack != nil {
				// Always deliver explicit ACKed pushes (e.g. IPC clipboard fills) while still
				// recording the inbound key so automatic watchers never echo it back.
				b.recordInboundClip(key)
				if b.cfg.OnClipTextReq != nil {
					b.cfg.OnClipTextReq(p, req)
					return
				}
				if b.cfg.OnClipText != nil {
					b.cfg.OnClipText(p, req.Text)
				}
				req.Ack(nil)
				return
			}
			if !b.acceptInboundClip(key) {
				return
			}
			if b.cfg.OnClipTextReq != nil {
				b.cfg.OnClipTextReq(p, req)
				return
			}
			if b.cfg.OnClipText != nil {
				b.cfg.OnClipText(p, req.Text)
			}
		},
		onClipImg: func(p PeerInfo, png []byte) {
			if b.acceptInboundClip(CanonicalImageKey(png)) && b.cfg.OnClipImage != nil {
				b.cfg.OnClipImage(p, png)
			}
		},
		onProgress: b.cfg.OnProgress,
		onFileDone: func(p PeerInfo, rf ReceivedFile) {
			if rf.Clipboard && rf.Path != "" {
				if !b.acceptInboundClip(CanonicalFilesKey([]string{rf.Path})) {
					return
				}
			}
			if b.cfg.OnFileReceived != nil {
				b.cfg.OnFileReceived(p, rf)
			}
		},
		onBatchDone: func(p PeerInfo, rfs []ReceivedFile) {
			var clipPaths []string
			for _, rf := range rfs {
				if rf.Clipboard && rf.Path != "" {
					clipPaths = append(clipPaths, rf.Path)
				}
			}
			if len(clipPaths) > 0 && !b.acceptInboundClip(CanonicalFilesKey(clipPaths)) {
				filtered := make([]ReceivedFile, 0, len(rfs))
				for _, rf := range rfs {
					if !rf.Clipboard {
						filtered = append(filtered, rf)
					}
				}
				rfs = filtered
			}
			if len(rfs) == 0 {
				return
			}
			if b.cfg.OnBatchReceived != nil {
				b.cfg.OnBatchReceived(p, rfs)
				return
			}
			if b.cfg.OnFileReceived != nil {
				for _, rf := range rfs {
					b.cfg.OnFileReceived(p, rf)
				}
			}
		},
		onClosed: b.onSessionClosed,
	})

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		_ = tlsConn.Close()
		return
	}
	if existing := b.sessions[peerID]; existing != nil {
		if !existing.retiring.Load() && existing.SinceLastRecv() <= existing.healthyRecvWindow() {
			newTier := EndpointTier(ip)
			oldTier := EndpointTier(existing.ip)
			if newTier < oldTier {
				// Never downgrade an active Wi-Fi LAN tunnel to a slower link-local / overlay path.
				b.mu.Unlock()
				_ = tlsConn.Close()
				return
			}
			if newTier == oldTier {
				// Same transport tier: never kick an already healthy session for a duplicate redial
				// (such as Tailscale IPv4 vs IPv6 alternating on radar sweeps) or during active transfers.
				// Only apply the simultaneous cross-dial tie-breaker within the initial handshake window
				// when opposite directions race on a fresh idle session.
				if existing.outbound == outbound || existing.HasActiveTransfers() || time.Since(existing.connected) > 3*time.Second {
					b.mu.Unlock()
					_ = tlsConn.Close()
					return
				}
				selfOwnsOutbound := bytes.Compare(b.id.ID[:], peerID[:]) < 0
				if outbound != selfOwnsOutbound {
					b.mu.Unlock()
					_ = tlsConn.Close()
					return
				}
			}
		}
		b.sessions[peerID] = sess
		b.mu.Unlock()
		existing.RetireWhenIdle()
		sess.start()
		b.emitPeers()
		b.raceHigherTierEndpoints(sess)
		b.gossipPeerMesh()
		return
	}
	b.sessions[peerID] = sess
	b.mu.Unlock()

	sess.start()
	b.emitPeers()
	b.raceHigherTierEndpoints(sess)
	b.gossipPeerMesh()
}

func normalizePeerEndpoint(raw string) (host string, port int, ok bool) {
	h, pStr, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil {
		return "", 0, false
	}
	p, err := strconv.Atoi(pStr)
	if err != nil || p <= 0 || p > 65535 {
		return "", 0, false
	}
	cleanHost := h
	if i := strings.IndexByte(cleanHost, '%'); i >= 0 {
		cleanHost = cleanHost[:i]
	}
	ip := net.ParseIP(cleanHost)
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
		return "", 0, false
	}
	return h, p, true
}

func (b *Bus) ingestPeerEndpoints(observedIP string, listenPort int, advertised []string) {
	remember := func(h string, p int) {
		if h == "" || p <= 0 || p > 65535 || isSyntheticP2PHost(h) {
			return
		}
		if b.radar != nil {
			b.radar.rememberEndpoint(h, p)
		}
		if b.cfg.OnEndpointSeen != nil {
			clean := h
			if i := strings.IndexByte(clean, '%'); i >= 0 {
				clean = clean[:i]
			}
			if ip := net.ParseIP(clean); ip != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
				b.cfg.OnEndpointSeen(net.JoinHostPort(h, strconv.Itoa(p)))
			}
		}
	}
	if listenPort > 0 && observedIP != "" && !isSyntheticP2PHost(observedIP) {
		clean := observedIP
		if i := strings.IndexByte(clean, '%'); i >= 0 {
			clean = clean[:i]
		}
		if ip := net.ParseIP(clean); ip == nil || !ip.IsLoopback() {
			remember(observedIP, listenPort)
		}
	}
	for i, ep := range advertised {
		if i >= 16 {
			break
		}
		if h, p, ok := normalizePeerEndpoint(ep); ok {
			remember(h, p)
		}
	}
}

// raceHigherTierEndpoints inspects an admitted AirPipe v3 session: if it initially landed on a lower-tier
// link (e.g. Tailnet/overlay Tier 1 or USB link-local Tier 0) while the peer advertised a higher-tier direct
// physical Wi-Fi LAN endpoint (Tier 3), Bus immediately dials the faster LAN path and smoothly upgrades!
func (b *Bus) raceHigherTierEndpoints(sess *PeerSession) {
	curTier := EndpointTier(sess.ip)
	if curTier >= 3 {
		return
	}
	for _, ep := range sess.peerEndpoints() {
		h, p, ok := normalizePeerEndpoint(ep)
		if !ok || h == sess.ip {
			continue
		}
		if EndpointTier(h) > curTier {
			b.ConnectEndpoint(h, p)
		}
	}
}

// NotifyHelloUpdate broadcasts live alias, receive-pause, or interface changes across all connected
// AirPipe v3 tunnels without dropping or restarting any TCP+TLS session.
func (b *Bus) NotifyHelloUpdate() {
	port := b.Port()
	eps := AdvertisedEndpoints(port)
	alias := b.alias()
	var autoPtr *bool
	if b.cfg.AutoAccept != nil {
		v := b.cfg.AutoAccept()
		autoPtr = &v
	}
	upd := HelloUpdatePayload{
		Alias:      alias,
		Endpoints:  eps,
		AutoAccept: autoPtr,
	}
	b.mu.Lock()
	list := make([]*PeerSession, 0, len(b.sessions))
	for _, s := range b.sessions {
		list = append(list, s)
	}
	b.mu.Unlock()
	for _, s := range list {
		perPeerUpd := upd
		if b.cfg.TrustsPeer != nil {
			v := b.cfg.TrustsPeer(s.id)
			perPeerUpd.TrustsPeer = &v
		} else if b.cfg.IsTrustedPeer != nil {
			v := b.cfg.IsTrustedPeer(s.Info())
			perPeerUpd.TrustsPeer = &v
		} else if b.cfg.CanAcceptPeer != nil {
			v := b.cfg.CanAcceptPeer(s.Info())
			perPeerUpd.TrustsPeer = &v
		}
		s.SendHelloUpdate(perPeerUpd)
	}
}

// gossipPeerMesh shares encrypted endpoint hints among currently connected AirPipe v3 peers
// so devices separated across routed office/campus VLANs or mixed overlay+LAN topologies auto-mesh
// as soon as any mutual device bridges them (still authenticated end-to-end by mutual TLS 1.3).
func (b *Bus) gossipPeerMesh() {
	b.mu.Lock()
	if b.closed || len(b.sessions) < 2 {
		b.mu.Unlock()
		return
	}
	type snap struct {
		sess *PeerSession
		id   NodeID
		eps  []string
	}
	snaps := make([]snap, 0, len(b.sessions))
	for _, s := range b.sessions {
		eps := s.peerEndpoints()
		info := s.Info()
		if info.ListenPort > 0 && s.ip != "" {
			obs := net.JoinHostPort(s.ip, strconv.Itoa(info.ListenPort))
			if h, p, ok := normalizePeerEndpoint(obs); ok {
				canon := net.JoinHostPort(h, strconv.Itoa(p))
				found := false
				for _, e := range eps {
					if e == canon {
						found = true
						break
					}
				}
				if !found {
					eps = append([]string{canon}, eps...)
				}
			}
		}
		if len(eps) > 8 {
			eps = eps[:8]
		}
		snaps = append(snaps, snap{sess: s, id: s.id, eps: eps})
	}
	b.mu.Unlock()

	for i, dst := range snaps {
		if !dst.sess.supportsPeerMesh() {
			continue
		}
		hints := make([]MeshPeerHint, 0, len(snaps)-1)
		for j, other := range snaps {
			if i == j || len(other.eps) == 0 {
				continue
			}
			hints = append(hints, MeshPeerHint{
				ID:        other.id.Hex(),
				Endpoints: other.eps,
			})
		}
		if len(hints) > 0 {
			dst.sess.SendPeerMesh(PeerMeshPayload{Peers: hints})
		}
	}
}

func (b *Bus) handleInboundPeerMesh(_ *PeerSession, mesh PeerMeshPayload) {
	for idx, hint := range mesh.Peers {
		if idx >= 16 {
			break
		}
		rawID, err := hex.DecodeString(strings.TrimSpace(hint.ID))
		if err != nil || len(rawID) != len(NodeID{}) {
			continue
		}
		var pid NodeID
		copy(pid[:], rawID)
		if pid == b.id.ID || pid.IsZero() {
			continue
		}
		b.mu.Lock()
		existing := b.sessions[pid]
		b.mu.Unlock()
		curTier := -1
		if existing != nil && existing.SinceLastRecv() < existing.healthyRecvWindow() {
			curTier = EndpointTier(existing.ip)
		}
		for k, ep := range hint.Endpoints {
			if k >= 8 {
				break
			}
			h, p, ok := normalizePeerEndpoint(ep)
			if !ok {
				continue
			}
			if b.radar != nil {
				b.radar.rememberEndpoint(h, p)
			}
			if EndpointTier(h) > curTier {
				b.ConnectEndpoint(h, p)
			}
		}
	}
}

func (b *Bus) onSessionClosed(s *PeerSession) {
	b.mu.Lock()
	removed := false
	if cur := b.sessions[s.id]; cur == s {
		delete(b.sessions, s.id)
		removed = true
	}
	b.mu.Unlock()

	if removed {
		b.emitPeers()
		// Auto-heal immediately if peer dropped due to Wi-Fi <-> Hotspot roam
		if b.radar != nil && b.ctx.Err() == nil {
			go func() {
				select {
				case <-b.ctx.Done():
					return
				case <-time.After(250 * time.Millisecond):
				}
				b.RoamNow()
			}()
		}
	}
}

func (b *Bus) meshWatchdog() {
	endpointSig := func() string {
		return strings.Join(AdvertisedEndpoints(b.Port()), ",")
	}
	lastSig := endpointSig()
	b.RoamNow()

	beaconTick := time.NewTicker(2500 * time.Millisecond)
	roamTick := time.NewTicker(2 * time.Second)
	sweepTick := time.NewTicker(6 * time.Second)
	saltTick := time.NewTicker(15 * time.Minute)
	defer beaconTick.Stop()
	defer roamTick.Stop()
	defer sweepTick.Stop()
	defer saltTick.Stop()

	var lowPowerBeaconStep int
	for {
		select {
		case <-b.ctx.Done():
			return
		case <-beaconTick.C:
			if b.LowPowerMode() && b.PeerCount() > 0 {
				lowPowerBeaconStep++
				if lowPowerBeaconStep%3 != 0 {
					continue
				}
			} else {
				lowPowerBeaconStep = 0
			}
			b.radar.BroadcastBeacon()
		case <-roamTick.C:
			sig := endpointSig()
			if sig != lastSig {
				lastSig = sig
				b.NotifyHelloUpdate()
				b.RoamNow()
			}
		case <-sweepTick.C:
			if b.needsBetterLinkSweep() {
				go func() {
					sctx, cancel := context.WithTimeout(b.ctx, 4*time.Second)
					defer cancel()
					b.radar.SweepSubnets(sctx)
				}()
			}
		case <-saltTick.C:
			b.radar.rotateSalt()
		}
	}
}

func (b *Bus) isPeerOnline(id NodeID) bool {
	b.mu.Lock()
	s := b.sessions[id]
	b.mu.Unlock()
	return s != nil && s.SinceLastRecv() < s.onlineRecvWindow()
}

func (b *Bus) onlinePeerIDs() []NodeID {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.sessions) == 0 {
		return nil
	}
	out := make([]NodeID, 0, len(b.sessions))
	for id, s := range b.sessions {
		if !s.retiring.Load() && s.SinceLastRecv() < s.onlineRecvWindow() {
			out = append(out, id)
		}
	}
	return out
}

func (b *Bus) isPeerCoveredForIP(id NodeID, ip string) bool {
	b.mu.Lock()
	s := b.sessions[id]
	b.mu.Unlock()
	if s == nil || s.retiring.Load() || s.SinceLastRecv() >= s.healthyRecvWindow() {
		return false
	}
	return EndpointTier(ip) <= EndpointTier(s.ip)
}

// needsBetterLinkSweep reports true when no peers are online OR any online peer is stuck
// on a suboptimal link (such as 169.254.x.x USB NCM) while physical Wi-Fi/Ethernet LAN is up.
func (b *Bus) needsBetterLinkSweep() bool {
	b.mu.Lock()
	if len(b.sessions) == 0 {
		b.mu.Unlock()
		return true
	}
	hasSuboptimal := false
	for _, s := range b.sessions {
		if EndpointTier(s.ip) < 3 {
			hasSuboptimal = true
			break
		}
	}
	b.mu.Unlock()
	return hasSuboptimal && len(PhysicalLANNetworks()) > 0
}

func (b *Bus) PeerCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.sessions)
}

func (b *Bus) Peers() []PeerInfo {
	b.mu.Lock()
	list := make([]PeerInfo, 0, len(b.sessions))
	for _, s := range b.sessions {
		list = append(list, s.Info())
	}
	b.mu.Unlock()
	sort.Slice(list, func(i, j int) bool {
		if list[i].Alias != list[j].Alias {
			return list[i].Alias < list[j].Alias
		}
		return list[i].ID.Hex() < list[j].ID.Hex()
	})
	return list
}

func (b *Bus) emitPeers() {
	if b.cfg.OnPeersChanged != nil {
		b.cfg.OnPeersChanged(b.Peers())
	}
}

func (b *Bus) alias() string {
	if b.cfg.Alias != nil {
		if a := strings.TrimSpace(b.cfg.Alias()); a != "" {
			return a
		}
	}
	return "AirSend"
}

func (b *Bus) TrustedPeers() []PeerInfo {
	all := b.Peers()
	if b.cfg.CanAcceptPeer == nil {
		return all
	}
	out := make([]PeerInfo, 0, len(all))
	for _, p := range all {
		if b.cfg.CanAcceptPeer(p) {
			out = append(out, p)
		}
	}
	return out
}

// AbortAllInboundStreams cancels any currently active incoming file streams across all sessions.
func (b *Bus) AbortAllInboundStreams() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	list := make([]*PeerSession, 0, len(b.sessions))
	for _, s := range b.sessions {
		list = append(list, s)
	}
	b.mu.Unlock()
	total := 0
	for _, s := range list {
		total += s.AbortInboundStreams()
	}
	return total
}

func (b *Bus) IsPeerTrusted(p PeerInfo) bool {
	if b.cfg.IsTrustedPeer != nil {
		return b.cfg.IsTrustedPeer(p)
	}
	if b.cfg.CanAcceptPeer != nil {
		return b.cfg.CanAcceptPeer(p)
	}
	return true
}

func (b *Bus) targetSessions(target NodeID) []*PeerSession {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !target.IsZero() {
		if s := b.sessions[target]; s != nil {
			return []*PeerSession{s}
		}
		return nil
	}
	out := make([]*PeerSession, 0, len(b.sessions))
	for _, s := range b.sessions {
		info := s.Info()
		if b.cfg.CanAcceptPeer != nil && !b.cfg.CanAcceptPeer(info) {
			continue
		}
		if b.cfg.IsTrustedPeer != nil && !b.cfg.IsTrustedPeer(info) {
			continue
		}
		out = append(out, s)
	}
	return out
}

func clipOfferPreview(text string) string {
	s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text, "\r", " "), "\n", " "))
	r := []rune(s)
	if len(r) > 72 {
		return string(r[:72]) + "…"
	}
	return s
}

func buildFilesOffer(files []OutgoingFile) TransferOfferPayload {
	var total int64
	allMedia := len(files) > 0
	for _, f := range files {
		if f.Size > 0 {
			total += f.Size
		}
		if !f.Gallery && !strings.HasPrefix(f.MIME, "image/") && !strings.HasPrefix(f.MIME, "video/") {
			allMedia = false
		}
	}
	kind := "files"
	if allMedia {
		kind = "photos"
	}
	preview := ""
	if len(files) > 0 {
		preview = filepath.Base(files[0].Name)
	}
	return TransferOfferPayload{
		Kind:      kind,
		Count:     len(files),
		TotalSize: total,
		Preview:   preview,
	}
}

func (b *Bus) ensureTransferAccepted(ctx context.Context, s *PeerSession, offer TransferOfferPayload) error {
	if s == nil || !s.supportsTransferOffer() {
		return nil
	}
	info := s.Info()
	if !info.HasTrustInfo || info.TrustsMe {
		return nil
	}
	if b.cfg.OnOfferWaiting != nil {
		b.cfg.OnOfferWaiting(info, offer)
	}
	reply, err := s.RequestTransferOffer(ctx, offer)
	if b.cfg.OnOfferResolved != nil {
		b.cfg.OnOfferResolved(info, offer)
	}
	if err != nil {
		return err
	}
	if !reply.Accept {
		reason := strings.TrimSpace(reply.Reason)
		if reason == "" {
			reason = "peer declined transfer"
		}
		return fmt.Errorf("airpipe: %s", reason)
	}
	if reply.Trust {
		b.completeBidirectionalPair(s.Info())
	}
	return nil
}

func (b *Bus) completeBidirectionalPair(info PeerInfo) {
	if b.cfg.OnPeerPaired != nil {
		b.cfg.OnPeerPaired(info)
	}
	b.NotifyHelloUpdate()
	b.emitPeers()
}

// RequestPair asks an online nearby peer to link as one of the user's own devices in 1 tap.
// Once the peer accepts, both sides are mutually paired immediately without a second prompt.
func (b *Bus) RequestPair(ctx context.Context, target NodeID) error {
	if target.IsZero() {
		return errors.New("airpipe: missing pair target")
	}
	targets := b.targetSessions(target)
	if len(targets) == 0 {
		return errors.New("airpipe: peer offline")
	}
	s := targets[0]
	info := s.Info()
	if info.TrustsMe {
		b.completeBidirectionalPair(info)
		return nil
	}
	offer := TransferOfferPayload{Kind: "pair", Count: 0}
	if b.cfg.OnOfferWaiting != nil {
		b.cfg.OnOfferWaiting(info, offer)
	}
	reply, err := s.RequestTransferOffer(ctx, offer)
	if b.cfg.OnOfferResolved != nil {
		b.cfg.OnOfferResolved(info, offer)
	}
	if err != nil {
		return err
	}
	if !reply.Accept {
		reason := strings.TrimSpace(reply.Reason)
		if reason == "" {
			reason = "peer declined link"
		}
		return fmt.Errorf("airpipe: %s", reason)
	}
	b.completeBidirectionalPair(s.Info())
	return nil
}

func (b *Bus) waitForPeerSession(ctx context.Context, peerID NodeID, maxWait time.Duration) *PeerSession {
	b.mu.Lock()
	cur := b.sessions[peerID]
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return nil
	}
	if cur != nil && !cur.retiring.Load() && cur.SinceLastRecv() < cur.onlineRecvWindow() {
		return cur
	}
	if b.radar != nil {
		b.RoamNow()
	}
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		s := b.sessions[peerID]
		closed := b.closed
		b.mu.Unlock()
		if closed {
			return nil
		}
		if s != nil && !s.retiring.Load() {
			return s
		}
		select {
		case <-ctx.Done():
			return nil
		case <-b.ctx.Done():
			return nil
		case <-time.After(60 * time.Millisecond):
		}
	}
	return nil
}

func (b *Bus) recordInboundClip(key string) {
	if key == "" {
		return
	}
	now := time.Now()
	b.mu.Lock()
	b.inboundClips[key] = now
	b.lastInboundKey = key
	b.mu.Unlock()
}

// acceptInboundClip records an incoming clipboard digest so automatic clipboard watchers
// cannot echo it back, and drops duplicate frames arriving within 1.8s.
func (b *Bus) acceptInboundClip(key string) bool {
	if key == "" {
		return true
	}
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, ts := range b.inboundClips {
		if now.Sub(ts) > 15*time.Second {
			delete(b.inboundClips, k)
		}
	}
	if prev, ok := b.inboundClips[key]; ok && now.Sub(prev) < 1800*time.Millisecond {
		return false
	}
	b.inboundClips[key] = now
	b.lastInboundKey = key
	return true
}

func (b *Bus) checkOutboundClip(key string, autoSync bool) bool {
	if key == "" {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if autoSync {
		if key == b.lastInboundKey {
			return false
		}
		if ts, ok := b.inboundClips[key]; ok && time.Since(ts) < 15*time.Second {
			return false
		}
		// Local OS clipboard genuinely moved to a new user-copied item
		if b.lastInboundKey != "" && b.lastInboundKey != key {
			delete(b.inboundClips, b.lastInboundKey)
			b.lastInboundKey = ""
		}
	}
	return true
}

// PushClipText pushes text immediately over the high-priority control queue to target (or all connected peers if target.IsZero).
func (b *Bus) PushClipText(ctx context.Context, target NodeID, text string, autoSync bool) error {
	if !b.checkOutboundClip(CanonicalTextKey(text), autoSync) {
		return ErrEchoSuppressed
	}
	targets := b.targetSessions(target)
	if len(targets) == 0 {
		return errors.New("airpipe: no connected peers")
	}
	var firstErr error
	for _, s := range targets {
		if !autoSync && !target.IsZero() {
			if err := b.ensureTransferAccepted(ctx, s, TransferOfferPayload{
				Kind:      "text",
				Count:     1,
				TotalSize: int64(len(text)),
				Preview:   clipOfferPreview(text),
			}); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
		}
		if err := s.SendClipText(ctx, text); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// PushClipTextWait pushes text over the high-priority control queue and waits for each target peer
// to confirm local clipboard submission before returning.
func (b *Bus) PushClipTextWait(ctx context.Context, target NodeID, text string, quiet bool) error {
	b.checkOutboundClip(CanonicalTextKey(text), false)
	targets := b.targetSessions(target)
	if len(targets) == 0 {
		return errors.New("airpipe: no connected peers")
	}
	var firstErr error
	for _, s := range targets {
		if !target.IsZero() {
			if err := b.ensureTransferAccepted(ctx, s, TransferOfferPayload{
				Kind:      "text",
				Count:     1,
				TotalSize: int64(len(text)),
				Preview:   clipOfferPreview(text),
			}); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
		}
		if err := s.SendClipTextWait(ctx, text, quiet); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// PushClipImage streams PNG bytes to target (or all connected peers if target.IsZero) with SHA-256 verification.
func (b *Bus) PushClipImage(ctx context.Context, target NodeID, pngData []byte, autoSync bool) error {
	if !b.checkOutboundClip(CanonicalImageKey(pngData), autoSync) {
		return ErrEchoSuppressed
	}
	targets := b.targetSessions(target)
	if len(targets) == 0 {
		return errors.New("airpipe: no connected peers")
	}
	meta := StreamMeta{
		Kind: StreamClipImage,
		Name: "clipboard.png",
		Size: int64(len(pngData)),
		MIME: "image/png",
	}
	var firstErr error
	for _, s := range targets {
		if !autoSync && !target.IsZero() {
			if err := b.ensureTransferAccepted(ctx, s, TransferOfferPayload{
				Kind:      "image",
				Count:     1,
				TotalSize: int64(len(pngData)),
				Preview:   "clipboard.png",
			}); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
		}
		if _, err := s.SendStream(ctx, meta, 0, bytes.NewReader(pngData), nil); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ShouldSuppressClipFiles checks wire-level anti-echo before streaming automatic Finder/Explorer clipboard files.
func (b *Bus) ShouldSuppressClipFiles(localPaths []string, autoSync bool) bool {
	return !b.checkOutboundClip(CanonicalFilesKey(localPaths), autoSync)
}

// SendPublish stages media as StreamPublishMedia streams, waits for each commit ACK,
// then sends the draft referencing them. Draft.Media is assigned internally.
func (b *Bus) SendPublish(ctx context.Context, target NodeID, draft PublishDraft, media []OutgoingFile) (PublishAck, error) {
	targets := b.targetSessions(target)
	if len(targets) == 0 {
		return PublishAck{}, errors.New("airpipe: no connected peers")
	}
	refs := make([]string, len(media))
	for i := range media {
		refs[i] = "m" + strconv.Itoa(i)
	}
	draft.Media = refs
	if err := draft.Validate(); err != nil {
		return PublishAck{}, err
	}
	s := targets[0]
	peerID := s.id
	if !target.IsZero() {
		preview := strings.TrimSpace(draft.Title)
		if preview == "" {
			preview = clipOfferPreview(draft.Body)
		}
		var total int64
		for _, f := range media {
			if f.Size > 0 {
				total += f.Size
			}
		}
		if err := b.ensureTransferAccepted(ctx, s, TransferOfferPayload{
			Kind:      "files",
			Count:     max(1, len(media)),
			TotalSize: total,
			Preview:   preview,
		}); err != nil {
			return PublishAck{}, err
		}
	}
	for i, f := range media {
		ref := refs[i]
		meta := StreamMeta{
			Kind:    StreamPublishMedia,
			Name:    f.Name,
			Size:    f.Size,
			ModUnix: f.ModUnix,
			MIME:    f.MIME,
			Ref:     ref,
		}
		var err error
		s, _, err = b.sendOneFileWithResume(ctx, s, peerID, f, meta, FlagQuiet, nil)
		if err != nil {
			return PublishAck{}, err
		}
	}
	ack, err := s.SendPublish(ctx, draft)
	if err != nil {
		return ack, err
	}
	if ack.Status == "failed" {
		return ack, fmt.Errorf("airpipe: peer rejected publish: %s", ack.Error)
	}
	return ack, nil
}

// SendFiles streams files at 0-RTT over the persistent binary multiplexed tunnel.
func (b *Bus) SendFiles(ctx context.Context, target NodeID, files []OutgoingFile, onProgress func(sent, total int64)) error {
	_, err := b.SendFilesAck(ctx, target, files, onProgress)
	return err
}

func isTransientSessionErr(err error, ctx context.Context) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	if errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "broken pipe") || strings.Contains(msg, "connection reset") || strings.Contains(msg, "use of closed network connection")
}

func (b *Bus) sendOneFileWithResume(
	ctx context.Context,
	s *PeerSession,
	peerID NodeID,
	f OutgoingFile,
	meta StreamMeta,
	flags uint16,
	onFileProgress func(peerAlias string, sent int64),
) (*PeerSession, StreamAck, error) {
	return b.sendOneFileWithResumeAt(ctx, s, peerID, f, meta, flags, false, onFileProgress)
}

func (b *Bus) sendOneFileWithResumeAt(
	ctx context.Context,
	s *PeerSession,
	peerID NodeID,
	f OutgoingFile,
	meta StreamMeta,
	flags uint16,
	startWithResume bool,
	onFileProgress func(peerAlias string, sent int64),
) (*PeerSession, StreamAck, error) {
	const maxResumeRetries = 3
	for attempt := 0; attempt <= maxResumeRetries; attempt++ {
		if s == nil || s.retiring.Load() {
			s = b.waitForPeerSession(ctx, peerID, 12*time.Second)
			if s == nil {
				return nil, StreamAck{}, errors.New("airpipe: peer disconnected during transfer")
			}
		}
		rc, err := f.Open()
		if err != nil {
			return s, StreamAck{}, err
		}
		alias := s.peerAlias()
		progressFn := func(fileSent int64) {
			if onFileProgress != nil {
				onFileProgress(alias, fileSent)
			}
		}
		var ack StreamAck
		if attempt > 0 || startWithResume {
			ack, err = s.SendStreamResume(ctx, meta, flags, rc, progressFn)
		} else {
			ack, err = s.SendStream(ctx, meta, flags, rc, progressFn)
		}
		_ = rc.Close()
		if err == nil {
			return s, ack, nil
		}
		if attempt < maxResumeRetries && f.Size > SmallFileMaxBytes && isTransientSessionErr(err, ctx) {
			s = b.waitForPeerSession(ctx, peerID, 12*time.Second)
			if s != nil {
				continue
			}
		}
		return s, ack, err
	}
	return s, StreamAck{}, errors.New("airpipe: transfer failed after reconnect retries")
}

func canPipelineSmallFile(s *PeerSession, f OutgoingFile) bool {
	return s != nil && s.supportsSmallFile() && !f.Gallery && f.Size >= 0 && f.Size <= SmallFileMaxBytes
}

func canBatchMediaFile(s *PeerSession, f OutgoingFile) bool {
	return s != nil && s.supportsMediaBatch() && f.Size >= 0 && f.Size <= MediaFileMaxBytes
}

func readSmallOutgoingEntry(f OutgoingFile) (SmallBatchEntry, error) {
	rc, err := f.Open()
	if err != nil {
		return SmallBatchEntry{}, err
	}
	capSz := f.Size
	if capSz < 0 {
		capSz = 0
	}
	data, pooled := borrowSizedBuf(int(capSz))
	n, rerr := io.ReadFull(rc, data)
	_ = rc.Close()
	if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
		releaseSizedBuf(pooled)
		return SmallBatchEntry{}, rerr
	}
	kind := StreamFile
	switch {
	case f.Gallery:
		kind = StreamGalleryPhoto
	case f.Clipboard:
		kind = StreamClipFile
	}
	return SmallBatchEntry{
		Kind:    kind,
		Quiet:   f.Quiet,
		ModUnix: f.ModUnix,
		Name:    f.Name,
		MIME:    f.MIME,
		GroupID: f.GroupID,
		SubRole: f.SubRole,
		Data:    data[:n],
		poolBuf: pooled,
	}, nil
}

func releaseSmallEntries(entries []SmallBatchEntry) {
	for i := range entries {
		entries[i].releasePool()
	}
}

// readSmallSpanParallel reads a contiguous span of small files concurrently from local SSD/VFS
// so packing 1,000+ small files is never bottlenecked by single-threaded sequential open+read+close syscalls.
func readSmallSpanParallel(span []OutgoingFile) ([]SmallBatchEntry, error) {
	out := make([]SmallBatchEntry, len(span))
	if len(span) < 4 {
		for i, f := range span {
			e, err := readSmallOutgoingEntry(f)
			if err != nil {
				releaseSmallEntries(out[:i])
				return nil, err
			}
			out[i] = e
		}
		return out, nil
	}
	workers := min(max(runtime.GOMAXPROCS(0)*2, 8), 16)
	if len(span) < workers {
		workers = len(span)
	}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
		nextIdx  atomic.Int64
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				idx := int(nextIdx.Add(1) - 1)
				if idx >= len(span) {
					return
				}
				mu.Lock()
				failed := firstErr != nil
				mu.Unlock()
				if failed {
					return
				}
				e, err := readSmallOutgoingEntry(span[idx])
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					return
				}
				out[idx] = e
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		releaseSmallEntries(out)
		return nil, firstErr
	}
	return out, nil
}

func fileMetaAndFlags(f OutgoingFile) (StreamMeta, uint16) {
	kind := StreamFile
	switch {
	case f.Gallery:
		kind = StreamGalleryPhoto
	case f.Clipboard:
		kind = StreamClipFile
	}
	var flags uint16
	if f.Quiet {
		flags |= FlagQuiet
	}
	return StreamMeta{
		Kind:       kind,
		Name:       f.Name,
		Size:       f.Size,
		ModUnix:    f.ModUnix,
		MIME:       f.MIME,
		GroupID:    f.GroupID,
		SubRole:    f.SubRole,
		BatchID:    f.BatchID,
		BatchTotal: f.BatchTotal,
	}, flags
}

func fireOutgoingAcks(files []OutgoingFile) {
	for i := range files {
		if files[i].OnAck != nil {
			files[i].OnAck()
		}
	}
}

// SendFilesAck transfers files to target:
// - Massive small-file runs (2+ contiguous files <= 256 KiB when peer supports CapSmallBatch) pack up to
//   128 files / ~768 KiB per zero-JSON binary FrameSmallBatch over fastCh.
// - Mixed photo/album runs (hundreds of 1-8 MiB HEIC/JPEG/RAW photos, Live Photo pairs, Motion Photos, and bursts
//   when peer supports CapMediaBatch) auto-classify Live Photo & burst groups and pack up to 64 media files / 12 MiB
//   per zero-JSON binary FrameMediaBatch with 4-wide pipelined overlap over dataCh!
// - Long 4K/ProRes videos (> 8 MiB) stream in 512 KiB pooled chunks with automatic SHA-256 verified byte-offset resume.
func (b *Bus) SendFilesAck(ctx context.Context, target NodeID, files []OutgoingFile, onProgress func(sent, total int64)) ([]string, error) {
	return b.sendFilesAckInternal(ctx, target, files, false, onProgress)
}

func (b *Bus) sendFilesAckInternal(ctx context.Context, target NodeID, files []OutgoingFile, skipOffer bool, onProgress func(sent, total int64)) ([]string, error) {
	targets := b.targetSessions(target)
	if len(targets) == 0 {
		return nil, errors.New("airpipe: no connected peers")
	}
	var grandTotal int64
	for _, f := range files {
		grandTotal += f.Size * int64(len(targets))
	}
	var grandDone int64
	saved := make([]string, 0, len(files)*len(targets))

	type inflightFast struct {
		ticket    *smallFileTicket
		lastFile  string
		anyLoud   bool
		isBatched bool
		ackHooks  []func()
	}

	type inflightLarge struct {
		ticket *smallFileTicket
		file   OutgoingFile
		meta   StreamMeta
		flags  uint16
		base   int64
	}

	if len(targets) > 1 {
		wrapped := make([]OutgoingFile, len(files))
		copy(wrapped, files)
		targetCount := int32(len(targets))
		for idx := range wrapped {
			origAck := wrapped[idx].OnAck
			if origAck == nil {
				continue
			}
			var rem atomic.Int32
			rem.Store(targetCount)
			wrapped[idx].OnAck = func() {
				if rem.Add(-1) == 0 {
					origAck()
				}
			}
		}
		files = wrapped
	}

	for _, initialSess := range targets {
		s := initialSess
		peerID := s.id
		if !skipOffer && !target.IsZero() && len(files) > 0 {
			if err := b.ensureTransferAccepted(ctx, s, buildFilesOffer(files)); err != nil {
				return saved, err
			}
		}
		isDesktopPeer := strings.EqualFold(s.hello.Platform, "macOS") ||
			strings.EqualFold(s.hello.Platform, "Windows") ||
			strings.EqualFold(s.hello.Platform, "Linux")
		classified := ClassifyMediaFiles(files, isDesktopPeer)

		// When sending ordered gallery photos to an AirPipe v3 peer, synthesize monotonic 1s capture timestamps
		// instead of sleeping 1.1s per photo on the sender (eliminating 220s of artificial sleep on 200 photos!).
		legacyGallerySleep := !s.supportsMediaBatch()
		if !legacyGallerySleep {
			var galCount int64
			for idx := range classified {
				if classified[idx].Gallery {
					galCount++
				}
			}
			if galCount > 1 {
				baseUnix := time.Now().Unix() - galCount
				var step int64
				for idx := range classified {
					if classified[idx].Gallery {
						classified[idx].ModUnix = baseUnix + step
						step++
					}
				}
			}
		}

		var pending []inflightFast
		lastProgressTick := time.Time{}

		drainFast := func(limit int) error {
			for len(pending) > limit {
				head := pending[0]
				pending = pending[1:]
				ack, err := s.waitSmallFile(ctx, head.ticket)
				if err != nil {
					return err
				}
				if head.isBatched {
					saved = append(saved, ack.SavedNames...)
				} else {
					saved = append(saved, ack.SavedName)
				}
				for _, fn := range head.ackHooks {
					if fn != nil {
						fn()
					}
				}
				grandDone += head.ticket.size
				if onProgress != nil {
					onProgress(grandDone, grandTotal)
				}
				if b.cfg.OnProgress != nil && head.anyLoud {
					doneAll := len(pending) == 0 && grandDone >= grandTotal
					if doneAll || time.Since(lastProgressTick) >= 60*time.Millisecond {
						lastProgressTick = time.Now()
						b.cfg.OnProgress(TransferProgress{
							PeerAlias: s.peerAlias(),
							FileName:  head.lastFile,
							Direction: "out",
							Bytes:     grandDone,
							Total:     grandTotal,
							Done:      doneAll,
						})
					}
				}
			}
			return nil
		}

		var pendingLarge []inflightLarge

		recoverLargeFrom := func(failed inflightLarge, rest []inflightLarge) error {
			toRecover := make([]inflightLarge, 0, 1+len(rest))
			toRecover = append(toRecover, failed)
			toRecover = append(toRecover, rest...)
			s = nil
			for _, item := range toRecover {
				nextSess, ack, rerr := b.sendOneFileWithResumeAt(ctx, s, peerID, item.file, item.meta, item.flags, true, func(peerAlias string, fileSent int64) {
					if onProgress != nil {
						onProgress(item.base+fileSent, grandTotal)
					}
					if b.cfg.OnProgress != nil && !item.file.Quiet {
						b.cfg.OnProgress(TransferProgress{
							PeerAlias: peerAlias,
							FileName:  item.file.Name,
							Direction: "out",
							Bytes:     fileSent,
							Total:     item.file.Size,
							Done:      fileSent == item.file.Size,
						})
					}
				})
				if nextSess != nil {
					s = nextSess
				}
				if rerr != nil {
					return rerr
				}
				if item.file.OnAck != nil {
					item.file.OnAck()
				}
				saved = append(saved, ack.SavedName)
				grandDone += item.file.Size
				if onProgress != nil {
					onProgress(grandDone, grandTotal)
				}
			}
			return nil
		}

		drainLarge := func(limit int) error {
			for len(pendingLarge) > limit {
				head := pendingLarge[0]
				pendingLarge = pendingLarge[1:]
				ack, err := s.waitSmallFile(ctx, head.ticket)
				if err != nil {
					if head.file.Size > SmallFileMaxBytes && isTransientSessionErr(err, ctx) {
						rest := pendingLarge
						pendingLarge = nil
						return recoverLargeFrom(head, rest)
					}
					return err
				}
				if head.file.OnAck != nil {
					head.file.OnAck()
				}
				saved = append(saved, ack.SavedName)
				grandDone += head.file.Size
				if onProgress != nil {
					onProgress(grandDone, grandTotal)
				}
			}
			return nil
		}

		runArchiveSpan := func(runSlice []OutgoingFile, useMediaTier bool) error {
			maxBatchBytes := SmallBatchMaxBytes
			maxBatchFiles := SmallBatchMaxFiles
			maxSpanFiles := 256
			maxSpanBytes := int64(4 << 20)
			pipeDepth := smallFilesPipeline
			jobQueueCap := 4
			if useMediaTier {
				maxBatchBytes = MediaBatchMaxBytes
				maxBatchFiles = MediaBatchMaxFiles
				maxSpanFiles = MediaBatchMaxFiles
				maxSpanBytes = int64(2 * MediaBatchMaxBytes) // 24 MiB byte ceiling: coalesces up to 64 smaller photos into full 12 MiB frames while capping large 8 MiB photos to 3-4 per span
				pipeDepth = 4
				jobQueueCap = 2
			}

			type packedJob struct {
				entries  []SmallBatchEntry
				single   *SmallBatchEntry
				anyLoud  bool
				ackHooks []func()
				err      error
			}
			releaseJob := func(job packedJob) {
				if job.single != nil {
					job.single.releasePool()
				}
				if len(job.entries) > 0 {
					releaseSmallEntries(job.entries)
				}
			}

			jobCh := make(chan packedJob, jobQueueCap)
			pctx, pcancel := context.WithCancel(ctx)
			defer func() {
				pcancel()
				for rem := range jobCh {
					releaseJob(rem)
				}
			}()

			go func() {
				defer close(jobCh)
				for pos := 0; pos < len(runSlice); {
					if pctx.Err() != nil {
						return
					}
					wend := pos
					var spanBytes int64
					for wend < len(runSlice) && wend-pos < maxSpanFiles {
						sz := max(runSlice[wend].Size, 0)
						if wend > pos && spanBytes+sz > maxSpanBytes {
							// Keep Live Photo still+video pairs in the same read span so they coalesce into one atomic frame.
							sameLive := runSlice[wend].GroupID != "" && runSlice[wend].GroupID == runSlice[wend-1].GroupID &&
								strings.HasPrefix(runSlice[wend].GroupID, "live:")
							if !sameLive {
								break
							}
						}
						spanBytes += sz
						wend++
					}
					if wend == pos {
						wend = pos + 1
					}
					spanSlice := runSlice[pos:wend]
					entries, rerr := readSmallSpanParallel(spanSlice)
					pos = wend
					if rerr != nil {
						select {
						case jobCh <- packedJob{err: rerr}:
						case <-pctx.Done():
						}
						return
					}
					for cur := 0; cur < len(entries); {
						wireBytes := 2 + 32
						j := cur
						anyLoud := false
						for j < len(entries) && j-cur < maxBatchFiles {
							esz := smallBatchEntryWireSize(entries[j])
							if j > cur && wireBytes+esz > maxBatchBytes {
								// Keep Live Photo still+video pairs inside the same atomic FrameMediaBatch whenever it fits MaxFramePayload!
								sameLivePair := entries[j].GroupID != "" && entries[j].GroupID == entries[j-1].GroupID &&
									strings.HasPrefix(entries[j].GroupID, "live:") && wireBytes+esz <= MaxFramePayload
								if !sameLivePair {
									break
								}
							}
							if wireBytes+esz > MaxFramePayload {
								break
							}
							wireBytes += esz
							if !entries[j].Quiet {
								anyLoud = true
							}
							j++
						}
						var job packedJob
						if !useMediaTier && j == cur+1 && len(entries[cur].Data) <= SmallFileMaxBytes && entries[cur].Kind != StreamGalleryPhoto {
							one := entries[cur]
							entries[cur] = SmallBatchEntry{}
							var hooks []func()
							if spanSlice[cur].OnAck != nil {
								hooks = []func(){spanSlice[cur].OnAck}
							}
							job = packedJob{single: &one, anyLoud: !one.Quiet, ackHooks: hooks}
						} else {
							if j == cur {
								j = cur + 1
							}
							var hooks []func()
							for k := cur; k < j; k++ {
								if spanSlice[k].OnAck != nil {
									hooks = append(hooks, spanSlice[k].OnAck)
								}
							}
							job = packedJob{entries: entries[cur:j:j], anyLoud: anyLoud, ackHooks: hooks}
						}
						select {
						case jobCh <- job:
						case <-pctx.Done():
							releaseJob(job)
							releaseSmallEntries(entries[j:])
							return
						}
						cur = j
					}
				}
			}()

			for job := range jobCh {
				if job.err != nil {
					return job.err
				}
				if err := drainFast(pipeDepth - 1); err != nil {
					releaseJob(job)
					return err
				}
				if job.single != nil {
					e := *job.single
					var fl uint16
					if e.Quiet {
						fl |= FlagQuiet
					}
					meta := StreamMeta{
						Kind:    e.Kind,
						Name:    e.Name,
						Size:    int64(len(e.Data)),
						ModUnix: e.ModUnix,
						MIME:    e.MIME,
						GroupID: e.GroupID,
						SubRole: e.SubRole,
					}
					ticket, berr := s.beginSmallFile(ctx, meta, fl, e.Data)
					e.releasePool()
					if berr != nil {
						return berr
					}
					pending = append(pending, inflightFast{
						ticket:   ticket,
						lastFile: e.Name,
						anyLoud:  !e.Quiet,
						ackHooks: job.ackHooks,
					})
				} else {
					chunkEntries := job.entries
					lastName := chunkEntries[len(chunkEntries)-1].Name
					var (
						ticket *smallFileTicket
						berr   error
					)
					if useMediaTier {
						ticket, berr = s.beginMediaBatch(ctx, chunkEntries)
					} else {
						ticket, berr = s.beginSmallBatch(ctx, chunkEntries)
					}
					if berr != nil {
						return berr
					}
					pending = append(pending, inflightFast{
						ticket:    ticket,
						lastFile:  lastName,
						anyLoud:   job.anyLoud,
						isBatched: true,
						ackHooks:  job.ackHooks,
					})
				}
			}
			return nil
		}

		for i := 0; i < len(classified); {
			f := classified[i]

			// Tier A: Contiguous small-file archive (<= 256 KiB each) over fastCh
			if canPipelineSmallFile(s, f) && s.supportsSmallBatch() && i+1 < len(classified) && canPipelineSmallFile(s, classified[i+1]) {
				if err := drainLarge(0); err != nil {
					return saved, err
				}
				runEnd := i
				for runEnd < len(classified) && canPipelineSmallFile(s, classified[runEnd]) {
					runEnd++
				}
				if err := runArchiveSpan(classified[i:runEnd], false); err != nil {
					_ = drainFast(0)
					return saved, err
				}
				i = runEnd
				continue
			}

			// Tier B: Mixed Photo / Live Photo / Motion Photo / Burst Media Archive (<= 8 MiB each) over dataCh
			if canBatchMediaFile(s, f) && !legacyGallerySleep && i+1 < len(classified) && canBatchMediaFile(s, classified[i+1]) {
				if err := drainLarge(0); err != nil {
					return saved, err
				}
				if err := drainFast(0); err != nil {
					return saved, err
				}
				runEnd := i
				for runEnd < len(classified) && canBatchMediaFile(s, classified[runEnd]) {
					runEnd++
				}
				if err := runArchiveSpan(classified[i:runEnd], true); err != nil {
					_ = drainFast(0)
					return saved, err
				}
				if err := drainFast(0); err != nil {
					return saved, err
				}
				i = runEnd
				continue
			}

			// Tier C: Single <= 256 KiB quick file over fastCh
			if canPipelineSmallFile(s, f) {
				if err := drainFast(smallFilesPipeline - 1); err != nil {
					return saved, err
				}
				e, err := readSmallOutgoingEntry(f)
				if err != nil {
					_ = drainFast(0)
					return saved, err
				}
				meta, flags := fileMetaAndFlags(f)
				ticket, err := s.beginSmallFile(ctx, meta, flags, e.Data)
				e.releasePool()
				if err != nil {
					_ = drainFast(0)
					return saved, err
				}
				var hooks []func()
				if f.OnAck != nil {
					hooks = []func(){f.OnAck}
				}
				pending = append(pending, inflightFast{
					ticket:   ticket,
					lastFile: f.Name,
					anyLoud:  !f.Quiet,
					ackHooks: hooks,
				})
				i++
				continue
			}

			// Tier D: Large videos (> 8 MiB) -> 0-RTT back-to-back pipelined 512 KiB streaming (up to 3 videos in-flight)
			if err := drainFast(0); err != nil {
				return saved, err
			}
			if err := drainLarge(largeStreamsPipeline - 1); err != nil {
				return saved, err
			}

			if f.Gallery && legacyGallerySleep && i > 0 {
				if err := drainLarge(0); err != nil {
					return saved, err
				}
				timer := time.NewTimer(1100 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return saved, ctx.Err()
				case <-timer.C:
				}
			}

			meta, flags := fileMetaAndFlags(f)
			var queuedBytes int64
			for _, pl := range pendingLarge {
				queuedBytes += pl.file.Size
			}
			base := grandDone + queuedBytes

			// Pipeline back-to-back when more files follow and this isn't an ordered legacy gallery push
			if !f.Gallery && s != nil && f.Size > SmallFileMaxBytes && i+1 < len(classified) {
				rc, oerr := f.Open()
				if oerr != nil {
					_ = drainLarge(0)
					return saved, oerr
				}
				alias := s.peerAlias()
				ticket, serr := s.beginLargeStreamZeroRTT(ctx, meta, flags, rc, func(fileSent int64) {
					if onProgress != nil {
						onProgress(base+fileSent, grandTotal)
					}
					if b.cfg.OnProgress != nil && !f.Quiet {
						b.cfg.OnProgress(TransferProgress{
							PeerAlias: alias,
							FileName:  f.Name,
							Direction: "out",
							Bytes:     fileSent,
							Total:     f.Size,
							Done:      fileSent == f.Size,
						})
					}
				})
				_ = rc.Close()
				if serr == nil {
					pendingLarge = append(pendingLarge, inflightLarge{
						ticket: ticket,
						file:   f,
						meta:   meta,
						flags:  flags,
						base:   base,
					})
					i++
					continue
				}
				if !isTransientSessionErr(serr, ctx) {
					_ = drainLarge(0)
					return saved, serr
				}
				// Socket dropped mid-enqueue: recover any earlier in-flight large streams first, then resume current file.
				if len(pendingLarge) > 0 {
					head := pendingLarge[0]
					rest := pendingLarge[1:]
					pendingLarge = nil
					if rerr := recoverLargeFrom(head, rest); rerr != nil {
						return saved, rerr
					}
				} else {
					s = nil
				}
			} else if err := drainLarge(0); err != nil {
				return saved, err
			}

			base = grandDone
			nextSess, ack, err := b.sendOneFileWithResumeAt(ctx, s, peerID, f, meta, flags, s == nil, func(peerAlias string, fileSent int64) {
				if onProgress != nil {
					onProgress(base+fileSent, grandTotal)
				}
				if b.cfg.OnProgress != nil && !f.Quiet {
					b.cfg.OnProgress(TransferProgress{
						PeerAlias: peerAlias,
						FileName:  f.Name,
						Direction: "out",
						Bytes:     fileSent,
						Total:     f.Size,
						Done:      fileSent == f.Size,
					})
				}
			})
			if nextSess != nil {
				s = nextSess
			}
			if err != nil {
				return saved, err
			}
			if f.OnAck != nil {
				f.OnAck()
			}
			saved = append(saved, ack.SavedName)
			grandDone += f.Size
			if onProgress != nil {
				onProgress(grandDone, grandTotal)
			}
			i++
		}

		if err := drainFast(0); err != nil {
			return saved, err
		}
		if err := drainLarge(0); err != nil {
			return saved, err
		}
	}
	return saved, nil
}

// SendFileChannel streams dynamically exported media/files (such as 70+ 4K videos from iOS PHPicker)
// over a continuous end-to-end pipeline: small photos & Live Photo pairs coalesce into FrameMediaBatch
// packets while > 8 MiB videos stream back-to-back at 0-RTT (up to 3 videos in-flight simultaneously),
// invoking each file's OnAck callback immediately upon its ACK so staged flash copies are reclaimed on the fly.
func (b *Bus) SendFileChannel(
	ctx context.Context,
	target NodeID,
	stream <-chan OutgoingFile,
	onItemActive func(index int, file OutgoingFile),
) error {
	return b.SendFileChannelWithOffer(ctx, target, nil, stream, onItemActive)
}

// SendFileChannelWithOffer requests a single upfront FrameTransferOffer acceptance covering the entire
// multi-photo / 4K-video stream when sending to an untrusted nearby peer, then streams small photos via
// FrameMediaBatch and >8 MiB videos via 0-RTT pipelined streams without re-prompting per micro-batch.
func (b *Bus) SendFileChannelWithOffer(
	ctx context.Context,
	target NodeID,
	upfrontOffer *TransferOfferPayload,
	stream <-chan OutgoingFile,
	onItemActive func(index int, file OutgoingFile),
) error {
	targets := b.targetSessions(target)
	if len(targets) == 0 {
		return errors.New("airpipe: no connected peers")
	}

	// Multi-target broadcast fallback: coalesce Live Photo pairs and ready micro-batches through SendFiles
	if len(targets) > 1 {
		idx := 0
		var pendingPair *OutgoingFile
		flushBatch := func(batch []OutgoingFile) error {
			if len(batch) == 0 {
				return nil
			}
			return b.SendFiles(ctx, target, batch, nil)
		}
		for f := range stream {
			idx++
			if onItemActive != nil {
				onItemActive(idx, f)
			}
			if pendingPair != nil {
				prev := *pendingPair
				pendingPair = nil
				if prev.GroupID != "" && prev.GroupID == f.GroupID {
					if err := flushBatch([]OutgoingFile{prev, f}); err != nil {
						return err
					}
					continue
				}
				if err := flushBatch([]OutgoingFile{prev}); err != nil {
					return err
				}
			}
			if strings.HasPrefix(f.GroupID, "live:") && f.SubRole == MediaRoleLiveStill {
				cp := f
				pendingPair = &cp
				continue
			}
			if err := flushBatch([]OutgoingFile{f}); err != nil {
				return err
			}
		}
		if pendingPair != nil {
			if err := flushBatch([]OutgoingFile{*pendingPair}); err != nil {
				return err
			}
		}
		return nil
	}

	s := targets[0]
	peerID := s.id
	offerApproved := false
	ensureChannelOffer := func(first *OutgoingFile) error {
		if offerApproved || target.IsZero() {
			offerApproved = true
			return nil
		}
		var offer TransferOfferPayload
		if upfrontOffer != nil {
			offer = *upfrontOffer
			if offer.Preview == "" && first != nil {
				offer.Preview = filepath.Base(first.Name)
			}
			if offer.Kind == "" {
				offer.Kind = "photos"
			}
			if offer.Count <= 0 {
				offer.Count = 1
			}
		} else if first != nil {
			offer = buildFilesOffer([]OutgoingFile{*first})
		} else {
			offerApproved = true
			return nil
		}
		if err := b.ensureTransferAccepted(ctx, s, offer); err != nil {
			return err
		}
		offerApproved = true
		return nil
	}
	if upfrontOffer != nil && upfrontOffer.Count > 0 {
		if err := ensureChannelOffer(nil); err != nil {
			return err
		}
	}

	type inflightLarge struct {
		ticket *smallFileTicket
		file   OutgoingFile
		meta   StreamMeta
		flags  uint16
	}
	var pendingLarge []inflightLarge

	recoverLarge := func(failed inflightLarge, rest []inflightLarge) error {
		all := make([]inflightLarge, 0, 1+len(rest))
		all = append(all, failed)
		all = append(all, rest...)
		s = nil
		for _, item := range all {
			nextSess, _, rerr := b.sendOneFileWithResumeAt(ctx, s, peerID, item.file, item.meta, item.flags, true, func(peerAlias string, fileSent int64) {
				if b.cfg.OnProgress != nil && !item.file.Quiet {
					b.cfg.OnProgress(TransferProgress{
						PeerAlias: peerAlias,
						FileName:  item.file.Name,
						Direction: "out",
						Bytes:     fileSent,
						Total:     item.file.Size,
						Done:      fileSent == item.file.Size,
					})
				}
			})
			if nextSess != nil {
				s = nextSess
			}
			if rerr != nil {
				return rerr
			}
			if item.file.OnAck != nil {
				item.file.OnAck()
			}
		}
		return nil
	}

	drainLarge := func(limit int) error {
		// Opportunistically reap any already-acknowledged leading streams without blocking
		for len(pendingLarge) > 0 {
			select {
			case ack, ok := <-pendingLarge[0].ticket.ackCh:
				head := pendingLarge[0]
				pendingLarge = pendingLarge[1:]
				s.mu.Lock()
				delete(s.ackWait, head.ticket.sid)
				s.mu.Unlock()
				if !ok {
					if head.file.Size > SmallFileMaxBytes && isTransientSessionErr(net.ErrClosed, ctx) {
						rest := pendingLarge
						pendingLarge = nil
						return recoverLarge(head, rest)
					}
					return net.ErrClosed
				}
				if !ack.OK {
					return fmt.Errorf("airpipe: peer rejected stream: %s", ack.Error)
				}
				if head.file.OnAck != nil {
					head.file.OnAck()
				}
			default:
				goto waitBound
			}
		}
	waitBound:
		for len(pendingLarge) > limit {
			head := pendingLarge[0]
			pendingLarge = pendingLarge[1:]
			_, err := s.waitSmallFile(ctx, head.ticket)
			if err != nil {
				if head.file.Size > SmallFileMaxBytes && isTransientSessionErr(err, ctx) {
					rest := pendingLarge
					pendingLarge = nil
					return recoverLarge(head, rest)
				}
				return err
			}
			if head.file.OnAck != nil {
				head.file.OnAck()
			}
		}
		return nil
	}

	flushSmallMicro := func(batch []OutgoingFile) error {
		if len(batch) == 0 {
			return nil
		}
		if err := ensureChannelOffer(&batch[0]); err != nil {
			return err
		}
		if err := drainLarge(0); err != nil {
			return err
		}
		_, err := b.sendFilesAckInternal(ctx, peerID, batch, true, nil)
		return err
	}

	var micro []OutgoingFile
	var microBytes int64
	idx := 0

	pushOneLarge := func(f OutgoingFile) error {
		if err := ensureChannelOffer(&f); err != nil {
			return err
		}
		if err := flushSmallMicro(micro); err != nil {
			return err
		}
		micro = micro[:0]
		microBytes = 0

		if err := drainLarge(largeStreamsPipeline - 1); err != nil {
			return err
		}
		meta, flags := fileMetaAndFlags(f)
		if s != nil {
			rc, oerr := f.Open()
			if oerr != nil {
				_ = drainLarge(0)
				return oerr
			}
			alias := s.peerAlias()
			ticket, serr := s.beginLargeStreamZeroRTT(ctx, meta, flags, rc, func(fileSent int64) {
				if b.cfg.OnProgress != nil && !f.Quiet {
					b.cfg.OnProgress(TransferProgress{
						PeerAlias: alias,
						FileName:  f.Name,
						Direction: "out",
						Bytes:     fileSent,
						Total:     f.Size,
						Done:      fileSent == f.Size,
					})
				}
			})
			_ = rc.Close()
			if serr == nil {
				pendingLarge = append(pendingLarge, inflightLarge{
					ticket: ticket,
					file:   f,
					meta:   meta,
					flags:  flags,
				})
				return nil
			}
			if !isTransientSessionErr(serr, ctx) {
				_ = drainLarge(0)
				return serr
			}
			if len(pendingLarge) > 0 {
				head := pendingLarge[0]
				rest := pendingLarge[1:]
				pendingLarge = nil
				if rerr := recoverLarge(head, rest); rerr != nil {
					return rerr
				}
			} else {
				s = nil
			}
		}

		nextSess, _, err := b.sendOneFileWithResumeAt(ctx, s, peerID, f, meta, flags, true, func(peerAlias string, fileSent int64) {
			if b.cfg.OnProgress != nil && !f.Quiet {
				b.cfg.OnProgress(TransferProgress{
					PeerAlias: peerAlias,
					FileName:  f.Name,
					Direction: "out",
					Bytes:     fileSent,
					Total:     f.Size,
					Done:      fileSent == f.Size,
				})
			}
		})
		if nextSess != nil {
			s = nextSess
		}
		if err != nil {
			return err
		}
		if f.OnAck != nil {
			f.OnAck()
		}
		return nil
	}

	for {
		if len(micro) == 0 {
			item, ok := <-stream
			if !ok {
				break
			}
			idx++
			if onItemActive != nil {
				onItemActive(idx, item)
			}
			if item.Size > MediaFileMaxBytes {
				if err := pushOneLarge(item); err != nil {
					return err
				}
				continue
			}
			micro = append(micro, item)
			microBytes = item.Size
		}

		drained := false
		for len(micro) < 6 && microBytes < MediaBatchMaxBytes {
			last := micro[len(micro)-1]
			if last.SubRole == MediaRoleLiveStill {
				timer := time.NewTimer(40 * time.Millisecond)
				select {
				case next, ok := <-stream:
					timer.Stop()
					if !ok {
						drained = true
					} else {
						idx++
						if onItemActive != nil {
							onItemActive(idx, next)
						}
						micro = append(micro, next)
						microBytes += next.Size
					}
				case <-timer.C:
				}
				if drained || micro[len(micro)-1].SubRole == MediaRoleLiveStill {
					break
				}
				continue
			}

			select {
			case next, ok := <-stream:
				if !ok {
					drained = true
				} else {
					idx++
					if onItemActive != nil {
						onItemActive(idx, next)
					}
					if next.Size > MediaFileMaxBytes {
						if err := pushOneLarge(next); err != nil {
							return err
						}
						drained = true
					} else {
						micro = append(micro, next)
						microBytes += next.Size
					}
				}
			default:
				drained = true
			}
			if drained {
				break
			}
		}

		if len(micro) > 0 {
			if err := flushSmallMicro(micro); err != nil {
				return err
			}
			micro = micro[:0]
			microBytes = 0
		}
	}

	return drainLarge(0)
}
