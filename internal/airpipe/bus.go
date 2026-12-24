package airpipe

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type OutgoingFile struct {
	Name      string
	Size      int64
	ModUnix   int64
	MIME      string
	GroupID   string // optional: links Live Photo still+video or camera burst sequence
	SubRole   string // optional: "live_still" | "live_video" | "motion_photo" | "burst"
	Clipboard bool
	Gallery   bool
	Quiet     bool
	Open      func() (io.ReadCloser, error)
}

type BusConfig struct {
	Identity       *Identity
	Alias          func() string
	Model          string
	Platform       string
	Addr           string // ":53319" when empty; "127.0.0.1:0" in tests
	ReceiveDir     func() string
	PublishDir     func() string // private staging for draft media; falls back to ReceiveDir
	AutoAccept     func() bool
	DisableRadar   bool
	KnownEndpoints []string // persisted "ip:port" hints for instant <5ms reconnect

	// Optional protocol capability overrides (primarily for backward-compatibility tests & benchmarks)
	ForceProtocolVersion uint8
	AdvertiseCaps        *uint32

	OnPeersChanged func([]PeerInfo)
	OnEndpointSeen func(addr string)
	OnClipText     func(PeerInfo, string)
	OnClipTextReq  func(PeerInfo, ClipTextRequest)
	OnClipImage    func(PeerInfo, []byte)
	OnProgress      func(TransferProgress)
	OnFileReceived  func(PeerInfo, ReceivedFile)
	OnBatchReceived func(PeerInfo, []ReceivedFile) // optional coalesced callback for FrameSmallBatch; falls back to OnFileReceived per file
	OnPublish       func(PeerInfo, PublishRequest)
}

type Bus struct {
	cfg   BusConfig
	id    *Identity
	ln    net.Listener
	port  atomic.Int64
	radar *radar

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
		for _, ep := range cfg.KnownEndpoints {
			if h, pStr, err := net.SplitHostPort(ep); err == nil {
				if p, err := strconv.Atoi(pStr); err == nil {
					b.radar.rememberEndpoint(h, p)
				}
			}
		}
		_ = b.radar.Start()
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

func (b *Bus) isEndpointOnline(host string, port int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.sessions {
		if s.ip == host && s.hello.ListenPort == port && s.SinceLastRecv() < 8*time.Second {
			return true
		}
	}
	return false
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
	// Skip dial if already connected to a healthy session at this exact IP:port
	for _, s := range b.sessions {
		if s.ip == host && s.hello.ListenPort == port && s.SinceLastRecv() < 8*time.Second {
			b.mu.Unlock()
			return
		}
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
		if b.cfg.ForceProtocolVersion == ProtocolVersionV1 {
			cfg.NextProtos = []string{ALPNV1}
		}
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
		cfg := b.id.ServerTLSConfig()
		if b.cfg.ForceProtocolVersion == ProtocolVersionV1 {
			cfg.NextProtos = []string{ALPNV1}
		}
		tlsConn := tls.Server(rawConn, cfg)
		go b.handshakeAndAdmit(tlsConn, false)
	}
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
	wireVer := NegotiatedWireVersion(cs)
	if b.cfg.ForceProtocolVersion == ProtocolVersionV1 {
		wireVer = ProtocolVersionV1
	}
	caps := DefaultCapabilities
	if b.cfg.AdvertiseCaps != nil {
		caps = *b.cfg.AdvertiseCaps
	}
	if wireVer == ProtocolVersionV1 {
		caps = 0
	}

	// Simultaneous full-duplex HELLO exchange inside mutual-TLS 1.3 encrypted tunnel
	myHello := HelloPayload{
		Proto:      int(wireVer),
		Caps:       caps,
		MaxChunk:   ChunkSize,
		Alias:      b.alias(),
		Model:      b.cfg.Model,
		Platform:   b.cfg.Platform,
		ListenPort: b.Port(),
	}
	helloPayload := mustJSON(myHello)
	if wireVer >= ProtocolVersion {
		helloPayload = padJSONPayload(helloPayload)
	}
	_ = tlsConn.SetDeadline(time.Now().Add(4 * time.Second))
	writeErrCh := make(chan error, 1)
	go func() {
		writeErrCh <- writeFrameVersion(tlsConn, wireVer, Frame{Type: FrameHello, Payload: helloPayload})
	}()
	inFrame, rerr := readFrame(tlsConn)
	werr := <-writeErrCh
	_ = tlsConn.SetDeadline(time.Time{})
	if rerr != nil || werr != nil || inFrame.Type != FrameHello {
		_ = tlsConn.Close()
		return
	}
	if inFrame.Version == ProtocolVersionV1 {
		wireVer = ProtocolVersionV1
	}
	var peerHello HelloPayload
	if err := json.Unmarshal(inFrame.Payload, &peerHello); err != nil {
		_ = tlsConn.Close()
		return
	}
	if strings.TrimSpace(peerHello.Alias) == "" {
		peerHello.Alias = peerID.Hex()[:8]
	}

	ip, _, _ := net.SplitHostPort(tlsConn.RemoteAddr().String())
	if peerHello.ListenPort > 0 {
		if b.radar != nil {
			b.radar.rememberEndpoint(ip, peerHello.ListenPort)
		}
		if b.cfg.OnEndpointSeen != nil && ip != "" {
			b.cfg.OnEndpointSeen(net.JoinHostPort(ip, strconv.Itoa(peerHello.ListenPort)))
		}
	}

	sess := newPeerSession(b.id.ID, peerID, wireVer, peerHello, ip, tlsConn, outbound, sessionCallbacks{
		receiveDir: b.cfg.ReceiveDir,
		publishDir: b.cfg.PublishDir,
		autoAccept: b.cfg.AutoAccept,
		onPublish:  b.cfg.OnPublish,
		onRTT:      b.emitPeers,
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
		if existing.SinceLastRecv() <= 5*time.Second {
			newTier := EndpointTier(ip)
			oldTier := EndpointTier(existing.ip)
			if newTier < oldTier {
				// Never downgrade an active Wi-Fi LAN tunnel to a slower link-local / overlay path.
				b.mu.Unlock()
				_ = tlsConn.Close()
				return
			}
			if newTier == oldTier {
				// Same transport tier: simultaneous cross-dial tie-breaker (smaller NodeID owns outbound).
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
		return
	}
	b.sessions[peerID] = sess
	b.mu.Unlock()

	sess.start()
	b.emitPeers()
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
	lastSig := strings.Join(LANAddresses(), ",")
	b.RoamNow()

	beaconTick := time.NewTicker(2500 * time.Millisecond)
	roamTick := time.NewTicker(2 * time.Second)
	sweepTick := time.NewTicker(6 * time.Second)
	saltTick := time.NewTicker(15 * time.Minute)
	defer beaconTick.Stop()
	defer roamTick.Stop()
	defer sweepTick.Stop()
	defer saltTick.Stop()

	for {
		select {
		case <-b.ctx.Done():
			return
		case <-beaconTick.C:
			b.radar.BroadcastBeacon()
		case <-roamTick.C:
			sig := strings.Join(LANAddresses(), ",")
			if sig != lastSig {
				lastSig = sig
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
	return s != nil && s.SinceLastRecv() < 12*time.Second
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
		out = append(out, s)
	}
	return out
}

func (b *Bus) waitForPeerSession(ctx context.Context, peerID NodeID, maxWait time.Duration) *PeerSession {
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
		if s != nil {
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
	const maxResumeRetries = 3
	for attempt := 0; attempt <= maxResumeRetries; attempt++ {
		if s == nil {
			s = b.waitForPeerSession(ctx, peerID, 12*time.Second)
			if s == nil {
				return nil, StreamAck{}, errors.New("airpipe: peer disconnected during transfer")
			}
		}
		rc, err := f.Open()
		if err != nil {
			return s, StreamAck{}, err
		}
		alias := s.hello.Alias
		ack, err := s.SendStream(ctx, meta, flags, rc, func(fileSent int64) {
			if onFileProgress != nil {
				onFileProgress(alias, fileSent)
			}
		})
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
	data := make([]byte, capSz)
	n, rerr := io.ReadFull(rc, data)
	_ = rc.Close()
	if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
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
	}, nil
}

// readSmallSpanParallel reads a contiguous span of small files concurrently from local SSD/VFS
// so packing 1,000+ small files is never bottlenecked by single-threaded sequential open+read+close syscalls.
func readSmallSpanParallel(span []OutgoingFile) ([]SmallBatchEntry, error) {
	out := make([]SmallBatchEntry, len(span))
	if len(span) < 4 {
		for i, f := range span {
			e, err := readSmallOutgoingEntry(f)
			if err != nil {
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
		Kind:    kind,
		Name:    f.Name,
		Size:    f.Size,
		ModUnix: f.ModUnix,
		MIME:    f.MIME,
		GroupID: f.GroupID,
		SubRole: f.SubRole,
	}, flags
}

// SendFilesAck transfers files to target:
// - Massive small-file runs (2+ contiguous files <= 256 KiB when peer supports CapSmallBatch) pack up to
//   128 files / ~768 KiB per zero-JSON binary FrameSmallBatch over fastCh.
// - Mixed photo/album runs (hundreds of 1-8 MiB HEIC/JPEG/RAW photos, Live Photo pairs, Motion Photos, and bursts
//   when peer supports CapMediaBatch) auto-classify Live Photo & burst groups and pack up to 64 media files / 12 MiB
//   per zero-JSON binary FrameMediaBatch with 4-wide pipelined overlap over dataCh!
// - Long 4K/ProRes videos (> 8 MiB) stream in 512 KiB pooled chunks with automatic SHA-256 verified byte-offset resume.
func (b *Bus) SendFilesAck(ctx context.Context, target NodeID, files []OutgoingFile, onProgress func(sent, total int64)) ([]string, error) {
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
	}

	for _, initialSess := range targets {
		s := initialSess
		peerID := s.id
		isDesktopPeer := strings.EqualFold(s.hello.Platform, "macOS") ||
			strings.EqualFold(s.hello.Platform, "Windows") ||
			strings.EqualFold(s.hello.Platform, "Linux")
		classified := ClassifyMediaFiles(files, isDesktopPeer)

		// When sending ordered gallery photos to an AirPipe v2 peer, synthesize monotonic 1s capture timestamps
		// instead of sleeping 1.1s per photo on the sender (eliminating 220s of artificial sleep on 200 photos!).
		legacyGallerySleep := false
		if s.wireVer == ProtocolVersionV1 || !s.supportsMediaBatch() {
			legacyGallerySleep = true
		} else {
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
				grandDone += head.ticket.size
				if onProgress != nil {
					onProgress(grandDone, grandTotal)
				}
				if b.cfg.OnProgress != nil && head.anyLoud {
					doneAll := len(pending) == 0 && grandDone >= grandTotal
					if doneAll || time.Since(lastProgressTick) >= 60*time.Millisecond {
						lastProgressTick = time.Now()
						b.cfg.OnProgress(TransferProgress{
							PeerAlias: s.hello.Alias,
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

		runArchiveSpan := func(runSlice []OutgoingFile, useMediaTier bool) error {
			maxBatchBytes := SmallBatchMaxBytes
			maxBatchFiles := SmallBatchMaxFiles
			prefetchWindow := 256
			pipeDepth := smallFilesPipeline
			if useMediaTier {
				maxBatchBytes = MediaBatchMaxBytes
				maxBatchFiles = MediaBatchMaxFiles
				prefetchWindow = 16 // ~16 photos * 3 MiB = bounded ~48 MiB prefetch memory ceiling
				pipeDepth = 4
			}

			type packedJob struct {
				entries []SmallBatchEntry
				single  *SmallBatchEntry
				anyLoud bool
				err     error
			}
			jobCh := make(chan packedJob, 4)
			pctx, pcancel := context.WithCancel(ctx)
			defer pcancel()

			go func() {
				defer close(jobCh)
				for pos := 0; pos < len(runSlice); pos += prefetchWindow {
					if pctx.Err() != nil {
						return
					}
					wend := min(pos+prefetchWindow, len(runSlice))
					entries, rerr := readSmallSpanParallel(runSlice[pos:wend])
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
							job = packedJob{single: &one, anyLoud: !one.Quiet}
						} else {
							if j == cur {
								j = cur + 1
							}
							job = packedJob{entries: entries[cur:j], anyLoud: anyLoud}
						}
						select {
						case jobCh <- job:
						case <-pctx.Done():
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
					if berr != nil {
						return berr
					}
					pending = append(pending, inflightFast{
						ticket:   ticket,
						lastFile: e.Name,
						anyLoud:  !e.Quiet,
					})
				} else {
					chunkEntries := job.entries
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
						lastFile:  chunkEntries[len(chunkEntries)-1].Name,
						anyLoud:   job.anyLoud,
						isBatched: true,
					})
				}
			}
			return nil
		}

		for i := 0; i < len(classified); {
			f := classified[i]

			// Tier A: Contiguous small-file archive (<= 256 KiB each) over fastCh
			if canPipelineSmallFile(s, f) && s.supportsSmallBatch() && i+1 < len(classified) && canPipelineSmallFile(s, classified[i+1]) {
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
				if err != nil {
					_ = drainFast(0)
					return saved, err
				}
				pending = append(pending, inflightFast{
					ticket:   ticket,
					lastFile: f.Name,
					anyLoud:  !f.Quiet,
				})
				i++
				continue
			}

			// Tier D: Large videos (> 8 MiB) or legacy v1 peers -> resumable 512 KiB streaming
			if err := drainFast(0); err != nil {
				return saved, err
			}

			if f.Gallery && legacyGallerySleep && i > 0 {
				timer := time.NewTimer(1100 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return saved, ctx.Err()
				case <-timer.C:
				}
			}

			meta, flags := fileMetaAndFlags(f)
			base := grandDone
			nextSess, ack, err := b.sendOneFileWithResume(ctx, s, peerID, f, meta, flags, func(peerAlias string, fileSent int64) {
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
	}
	return saved, nil
}
