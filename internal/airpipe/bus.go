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

	OnPeersChanged func([]PeerInfo)
	OnEndpointSeen func(addr string)
	OnClipText     func(PeerInfo, string)
	OnClipTextReq  func(PeerInfo, ClipTextRequest)
	OnClipImage    func(PeerInfo, []byte)
	OnProgress     func(TransferProgress)
	OnFileReceived func(PeerInfo, ReceivedFile)
	OnPublish      func(PeerInfo, PublishRequest)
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

	go b.acceptLoop()

	if !cfg.DisableRadar {
		b.radar = newRadar(
			b.id.ID,
			b.alias,
			b.Port,
			b.isPeerOnline,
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

// RoamNow fires an immediate beacon burst + 320ms subnet sweep on network switch or system wake.
func (b *Bus) RoamNow() {
	if b.radar == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(b.ctx, 5*time.Second)
		defer cancel()
		go b.radar.BurstBeacons(ctx)
		b.radar.SweepSubnets(ctx)
	}()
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
		if s.ip == host && s.hello.ListenPort == port && s.SinceLastRecv() < 6*time.Second {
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
		if tc, ok := rawConn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetKeepAlive(true)
			_ = tc.SetKeepAlivePeriod(5 * time.Second)
		}
		tlsConn := tls.Client(rawConn, b.id.ClientTLSConfig())
		b.handshakeAndAdmit(tlsConn, true)
	}()
}

func (b *Bus) acceptLoop() {
	for {
		rawConn, err := b.ln.Accept()
		if err != nil {
			return
		}
		if tc, ok := rawConn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetKeepAlive(true)
			_ = tc.SetKeepAlivePeriod(5 * time.Second)
		}
		tlsConn := tls.Server(rawConn, b.id.ServerTLSConfig())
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
	peerID, err := PeerNodeIDFromTLS(tlsConn.ConnectionState())
	if err != nil || peerID == b.id.ID || peerID.IsZero() {
		_ = tlsConn.Close()
		return
	}

	// Simultaneous full-duplex HELLO exchange
	myHello := HelloPayload{
		Alias:      b.alias(),
		Model:      b.cfg.Model,
		Platform:   b.cfg.Platform,
		ListenPort: b.Port(),
	}
	_ = tlsConn.SetDeadline(time.Now().Add(4 * time.Second))
	writeErrCh := make(chan error, 1)
	go func() {
		writeErrCh <- writeFrame(tlsConn, Frame{Type: FrameHello, Payload: mustJSON(myHello)})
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

	ip, _, _ := net.SplitHostPort(tlsConn.RemoteAddr().String())
	if peerHello.ListenPort > 0 {
		if b.radar != nil {
			b.radar.rememberEndpoint(ip, peerHello.ListenPort)
		}
		if b.cfg.OnEndpointSeen != nil && ip != "" {
			b.cfg.OnEndpointSeen(net.JoinHostPort(ip, strconv.Itoa(peerHello.ListenPort)))
		}
	}

	sess := newPeerSession(peerID, peerHello, ip, tlsConn, outbound, sessionCallbacks{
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
			// Simultaneous cross-dial tie-breaker: smaller NodeID owns outbound connection
			selfOwnsOutbound := bytes.Compare(b.id.ID[:], peerID[:]) < 0
			if outbound != selfOwnsOutbound {
				b.mu.Unlock()
				_ = tlsConn.Close()
				return
			}
		}
		b.sessions[peerID] = sess
		b.mu.Unlock()
		existing.Close()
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
				case <-time.After(400 * time.Millisecond):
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
	defer beaconTick.Stop()
	defer roamTick.Stop()
	defer sweepTick.Stop()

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
			if b.PeerCount() == 0 {
				go func() {
					sctx, cancel := context.WithTimeout(b.ctx, 4*time.Second)
					defer cancel()
					b.radar.SweepSubnets(sctx)
				}()
			}
		}
	}
}

func (b *Bus) isPeerOnline(id NodeID) bool {
	b.mu.Lock()
	s := b.sessions[id]
	b.mu.Unlock()
	return s != nil && s.SinceLastRecv() < 10*time.Second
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
	for i, f := range media {
		ref := refs[i]
		rc, err := f.Open()
		if err != nil {
			return PublishAck{}, err
		}
		meta := StreamMeta{
			Kind:    StreamPublishMedia,
			Name:    f.Name,
			Size:    f.Size,
			ModUnix: f.ModUnix,
			MIME:    f.MIME,
			Ref:     ref,
		}
		_, err = s.SendStream(ctx, meta, FlagQuiet, rc, nil)
		_ = rc.Close()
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

// SendFilesAck streams files sequentially and returns each peer-reported SavedName / MediaStore URI.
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

	for _, s := range targets {
		peerAlias := s.hello.Alias
		for i, f := range files {
			if f.Gallery && i > 0 {
				// Android MediaStore DATE_ADDED uses 1-second integer granularity on the device clock;
				// wait 1.1s after the previous ACK regardless of host-vs-device clock skew.
				timer := time.NewTimer(1100 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return saved, ctx.Err()
				case <-timer.C:
				}
			}
			rc, err := f.Open()
			if err != nil {
				return saved, err
			}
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
			meta := StreamMeta{
				Kind:    kind,
				Name:    f.Name,
				Size:    f.Size,
				ModUnix: f.ModUnix,
				MIME:    f.MIME,
			}
			base := grandDone
			ack, err := s.SendStream(ctx, meta, flags, rc, func(fileSent int64) {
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
			_ = rc.Close()
			if err != nil {
				return saved, err
			}
			saved = append(saved, ack.SavedName)
			grandDone += f.Size
			if onProgress != nil {
				onProgress(grandDone, grandTotal)
			}
		}
	}
	return saved, nil
}
