package airpipe

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxClipImageBytes  = 32 << 20 // 32 MiB max inline clipboard image
	sessionNetBufBytes = 256 << 10
	smallFilesPipeline = 8 // concurrent in-flight small-file fast frames
)

type PeerInfo struct {
	ID         NodeID
	Alias      string
	Model      string
	Platform   string
	IP         string
	ListenPort int
	Proto      int
	RTT        time.Duration
	Connected  time.Time
}

type ReceivedFile struct {
	Name      string
	Path      string
	Relative  string
	Size      int64
	MIME      string
	ModUnix   int64
	GroupID   string
	SubRole   string
	Clipboard bool
	Gallery   bool
	Quiet     bool
	Ack       func(savedRef string, err error) // non-nil only for StreamGalleryPhoto; caller invokes once saved
}

type ClipTextRequest struct {
	Text  string
	Quiet bool
	Ack   func(err error) // non-nil only when FlagWantAck is set
}

type TransferProgress struct {
	PeerAlias string
	FileName  string
	Direction string // "in" or "out"
	Bytes     int64
	Total     int64
	Done      bool
}

type sessionCallbacks struct {
	receiveDir    func() string
	publishDir    func() string
	autoAccept    func() bool
	onRTT         func()
	onHelloUpdate func(*PeerSession, HelloUpdatePayload)
	onPeerMesh    func(*PeerSession, PeerMeshPayload)
	onClipText    func(PeerInfo, ClipTextRequest)
	onClipImg     func(PeerInfo, []byte)
	onProgress    func(TransferProgress)
	onFileDone    func(PeerInfo, ReceivedFile)
	onBatchDone   func(PeerInfo, []ReceivedFile)
	onPublish     func(PeerInfo, PublishRequest)
	onClosed      func(*PeerSession)
}

type inboundStream struct {
	meta     StreamMeta
	quiet    bool
	part     *partWriter
	relSlash string
	memBuf   *bytes.Buffer
	memHash  hash.Hash
	lastTick time.Time
}

type PeerSession struct {
	selfID    NodeID
	id        NodeID
	wireVer   uint8
	hello     HelloPayload
	ip        string
	conn      net.Conn
	outbound  bool
	connected time.Time
	cb        sessionCallbacks

	rttMicros    atomic.Int64
	lastRecvNano atomic.Int64
	nextStreamID atomic.Uint32
	retiring     atomic.Bool

	// Three-tier priority queues:
	// 1. ctrlCh (PING/PONG, CLIP_TEXT, ACK, ABORT, RESUME, PUBLISH) — immediate preemption
	// 2. fastCh (FrameSmallFile <= 256 KiB single-frame quick files & small clipboard images) — preempts bulk video chunks
	// 3. dataCh (512 KiB bulk file/video chunks)
	ctrlCh chan Frame
	fastCh chan Frame
	dataCh chan Frame
	done   chan struct{}
	once   sync.Once

	mu         sync.Mutex
	inStreams  map[uint32]*inboundStream
	ackWait    map[uint32]chan StreamAck
	resumeWait map[uint32]chan StreamResume
	pubAckWait map[uint32]chan PublishAck
	pubMedia   map[string]string
}

func newPeerSession(selfID, id NodeID, wireVer uint8, hello HelloPayload, ip string, conn net.Conn, outbound bool, cb sessionCallbacks) *PeerSession {
	if wireVer == 0 {
		wireVer = ProtocolVersion
	}
	now := time.Now()
	s := &PeerSession{
		selfID:     selfID,
		id:         id,
		wireVer:    wireVer,
		hello:      hello,
		ip:         ip,
		conn:       conn,
		outbound:   outbound,
		connected:  now,
		cb:         cb,
		ctrlCh:     make(chan Frame, 64),
		fastCh:     make(chan Frame, 32),
		dataCh:     make(chan Frame, 16),
		done:       make(chan struct{}),
		inStreams:  map[uint32]*inboundStream{},
		ackWait:    map[uint32]chan StreamAck{},
		resumeWait: map[uint32]chan StreamResume{},
		pubAckWait: map[uint32]chan PublishAck{},
		pubMedia:   map[string]string{},
	}
	s.lastRecvNano.Store(now.UnixNano())
	return s
}

func (s *PeerSession) supportsSmallFile() bool {
	return s.hello.Caps&CapSmallFile != 0
}

func (s *PeerSession) supportsSmallBatch() bool {
	return s.hello.Caps&CapSmallBatch != 0
}

func (s *PeerSession) supportsMediaBatch() bool {
	return s.hello.Caps&CapMediaBatch != 0
}

func (s *PeerSession) supportsResume() bool {
	return s.hello.Caps&CapResume != 0
}

func (s *PeerSession) supportsEndpointMap() bool {
	return s.hello.Caps&CapEndpointMap != 0
}

func (s *PeerSession) supportsPeerMesh() bool {
	return s.hello.Caps&CapPeerMesh != 0
}

func (s *PeerSession) supportsHelloUpdate() bool {
	return s.hello.Caps&CapHelloUpdate != 0
}

func (s *PeerSession) chunkSize() int {
	if s.hello.MaxChunk > 0 && s.hello.MaxChunk <= ChunkSize {
		return s.hello.MaxChunk
	}
	return ChunkSize
}

func (s *PeerSession) start() {
	go s.writeLoop()
	go s.readLoop()
	go s.pingLoop()
}

func (s *PeerSession) Info() PeerInfo {
	s.mu.Lock()
	h := s.hello
	s.mu.Unlock()
	proto := int(s.wireVer)
	if h.Proto > proto {
		proto = h.Proto
	}
	return PeerInfo{
		ID:         s.id,
		Alias:      h.Alias,
		Model:      h.Model,
		Platform:   h.Platform,
		IP:         s.ip,
		ListenPort: h.ListenPort,
		Proto:      proto,
		RTT:        time.Duration(s.rttMicros.Load()) * time.Microsecond,
		Connected:  s.connected,
	}
}

func (s *PeerSession) peerAlias() string {
	s.mu.Lock()
	a := s.hello.Alias
	s.mu.Unlock()
	return a
}

func (s *PeerSession) peerEndpoints() []string {
	s.mu.Lock()
	eps := append([]string(nil), s.hello.Endpoints...)
	s.mu.Unlock()
	return eps
}

func (s *PeerSession) SinceLastRecv() time.Duration {
	return time.Since(time.Unix(0, s.lastRecvNano.Load()))
}

func (s *PeerSession) HasActiveTransfers() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.inStreams) > 0 || len(s.ackWait) > 0 || len(s.resumeWait) > 0 || len(s.pubAckWait) > 0 || len(s.pubMedia) > 0
}

// RetireWhenIdle keeps a replaced lower-tier session alive just long enough for any
// in-flight file stream to finish cleanly, then closes its socket without interrupting transfers.
func (s *PeerSession) RetireWhenIdle() {
	if !s.retiring.CompareAndSwap(false, true) {
		return
	}
	if !s.HasActiveTransfers() {
		s.Close()
		return
	}
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		deadline := time.Now().Add(30 * time.Minute)
		for {
			select {
			case <-s.done:
				return
			case <-ticker.C:
				if !s.HasActiveTransfers() || s.SinceLastRecv() > 14*time.Second || time.Now().After(deadline) {
					s.Close()
					return
				}
			}
		}
	}()
}

func (s *PeerSession) Close() {
	s.once.Do(func() {
		close(s.done)
		_ = s.conn.Close()

		s.mu.Lock()
		for _, st := range s.inStreams {
			if st.part != nil {
				// Preserve verified resumable `.part.<tid>` progress on unexpected network drop
				st.part.Pause()
			}
		}
		s.inStreams = map[uint32]*inboundStream{}
		for id, ch := range s.ackWait {
			close(ch)
			delete(s.ackWait, id)
		}
		for id, ch := range s.resumeWait {
			close(ch)
			delete(s.resumeWait, id)
		}
		for id, ch := range s.pubAckWait {
			close(ch)
			delete(s.pubAckWait, id)
		}
		s.mu.Unlock()

		// Release any pooled buffers still queued in fastCh or dataCh
		for {
			select {
			case f := <-s.fastCh:
				f.releasePool()
			case f := <-s.dataCh:
				f.releasePool()
			default:
				if s.cb.onClosed != nil {
					s.cb.onClosed(s)
				}
				return
			}
		}
	})
}

func (s *PeerSession) allocStreamID() uint32 {
	sid := s.nextStreamID.Add(1)
	if sid == 0 {
		sid = s.nextStreamID.Add(1)
	}
	return sid
}

func (s *PeerSession) enqueueCtrl(ctx context.Context, f Frame) error {
	select {
	case <-s.done:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	case s.ctrlCh <- f:
		return nil
	}
}

func (s *PeerSession) enqueueFast(ctx context.Context, f Frame) error {
	select {
	case <-s.done:
		f.releasePool()
		return net.ErrClosed
	case <-ctx.Done():
		f.releasePool()
		return ctx.Err()
	case s.fastCh <- f:
		return nil
	}
}

func (s *PeerSession) enqueueData(ctx context.Context, f Frame) error {
	select {
	case <-s.done:
		f.releasePool()
		return net.ErrClosed
	case <-ctx.Done():
		f.releasePool()
		return ctx.Err()
	case s.dataCh <- f:
		return nil
	}
}

func (s *PeerSession) writeLoop() {
	defer s.Close()
	bw := bufio.NewWriterSize(s.conn, sessionNetBufBytes)

	sendAndMaybeFlush := func(f Frame, deadline time.Duration, pendingMore bool) bool {
		_ = s.conn.SetWriteDeadline(time.Now().Add(deadline))
		err := writeFrameVersion(bw, s.wireVer, f)
		f.releasePool()
		if err != nil {
			return false
		}
		// Always flush immediately on stream boundaries, control/ACK/resume frames, or when no more frames are queued
		// so request-response handshakes (StreamOpen+FlagCanResume, StreamClose->StreamAck) never stall in bufio.Writer!
		mustFlushNow := f.Type != FrameStreamData || !pendingMore || bw.Available() < HeaderSize+4096
		if mustFlushNow {
			if err := bw.Flush(); err != nil {
				return false
			}
		}
		return true
	}

	for {
		// Tier 1: Control & clipboard text frames always preempt everything
		select {
		case <-s.done:
			return
		case f := <-s.ctrlCh:
			if !sendAndMaybeFlush(f, 15*time.Second, len(s.ctrlCh) > 0) {
				return
			}
			continue
		default:
		}

		// Tier 2: Small quick files (<= 256 KiB) preempt multi-GB video chunks
		select {
		case <-s.done:
			return
		case f := <-s.ctrlCh:
			if !sendAndMaybeFlush(f, 15*time.Second, len(s.ctrlCh) > 0) {
				return
			}
			continue
		case f := <-s.fastCh:
			if !sendAndMaybeFlush(f, 20*time.Second, len(s.ctrlCh) > 0 || len(s.fastCh) > 0) {
				return
			}
			continue
		default:
		}

		// Tier 3: Wait across all three priority channels
		select {
		case <-s.done:
			return
		case f := <-s.ctrlCh:
			if !sendAndMaybeFlush(f, 15*time.Second, len(s.ctrlCh) > 0) {
				return
			}
		case f := <-s.fastCh:
			if !sendAndMaybeFlush(f, 20*time.Second, len(s.ctrlCh) > 0 || len(s.fastCh) > 0) {
				return
			}
		case f := <-s.dataCh:
			// Generous 45s per-chunk write deadline tolerates temporary Wi-Fi congestion / hotspot handoff stalls on 10GB+ videos
			more := len(s.ctrlCh) > 0 || len(s.fastCh) > 0 || len(s.dataCh) > 0
			if !sendAndMaybeFlush(f, 45*time.Second, more) {
				return
			}
		}
	}
}

func (s *PeerSession) pingLoop() {
	sendPing := func() {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(time.Now().UnixNano()))
		select {
		case s.ctrlCh <- Frame{Type: FramePing, Payload: b[:]}:
		default:
		}
	}
	sendPing()
	t := time.NewTicker(4 * time.Second)
	defer t.Stop()
	var silentTicks int
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			since := s.SinceLastRecv()
			// During heavy multi-GB uploads the receiver's PONG stays fast via ctrlCh,
			// while give 24s slack so momentary mobile radio power-save transitions do not drop active streams.
			if since > 24*time.Second {
				s.Close()
				return
			}
			// AirPipe v3 Evidence-of-Life heartbeat:
			// Active transfers or control frames arriving within the 4s window prove liveness with zero ping packets;
			// while idle, probe once when silent >= 4s and refresh RTT every 16s (4 ticks), cutting idle radio wakeups by 75%.
			silentTicks++
			if since >= 3800*time.Millisecond || silentTicks >= 4 || s.rttMicros.Load() == 0 {
				silentTicks = 0
				sendPing()
			}
		}
	}
}

func (s *PeerSession) readLoop() {
	defer s.Close()
	br := bufio.NewReaderSize(s.conn, sessionNetBufBytes)
	scratch := make([]byte, ChunkSize)

	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(28 * time.Second))
		f, err := readFramePooled(br, scratch)
		if err != nil {
			return
		}
		s.lastRecvNano.Store(time.Now().UnixNano())
		s.dispatchFrame(f)
		f.releasePool()
	}
}

func (s *PeerSession) dispatchFrame(f Frame) {
	switch f.Type {
	case FramePing:
		if len(f.Payload) == 8 {
			cp := append([]byte(nil), f.Payload...)
			select {
			case s.ctrlCh <- Frame{Type: FramePong, Payload: cp}:
			default:
			}
		}
	case FramePong:
		if len(f.Payload) == 8 {
			sentNano := int64(binary.BigEndian.Uint64(f.Payload))
			rtt := time.Since(time.Unix(0, sentNano))
			if rtt > 0 && rtt < 10*time.Second {
				prev := s.rttMicros.Swap(rtt.Microseconds())
				if prev == 0 && s.cb.onRTT != nil {
					s.cb.onRTT()
				}
			}
		}
	case FrameHelloUpdate:
		var upd HelloUpdatePayload
		if json.Unmarshal(f.Payload, &upd) == nil {
			changed := false
			s.mu.Lock()
			if a := upd.Alias; a != "" && a != s.hello.Alias {
				s.hello.Alias = a
				changed = true
			}
			if len(upd.Endpoints) > 0 {
				s.hello.Endpoints = upd.Endpoints
			}
			s.mu.Unlock()
			if s.cb.onHelloUpdate != nil {
				s.cb.onHelloUpdate(s, upd)
			} else if changed && s.cb.onRTT != nil {
				s.cb.onRTT()
			}
		}
	case FramePeerMesh:
		var mesh PeerMeshPayload
		if json.Unmarshal(f.Payload, &mesh) == nil && s.cb.onPeerMesh != nil {
			s.cb.onPeerMesh(s, mesh)
		}
	case FrameClipText:
		wantAck := f.Flags&FlagWantAck != 0 && f.StreamID != 0
		if s.cb.autoAccept != nil && !s.cb.autoAccept() {
			if wantAck {
				s.replyAck(f.StreamID, StreamAck{OK: false, Error: "auto-receive paused"})
			}
			return
		}
		rawTxt, err := unpackPaddedText(f.Payload, f.Flags)
		if err != nil {
			if wantAck {
				s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
			}
			return
		}
		txt := string(rawTxt)
		if txt == "" {
			if wantAck {
				s.replyAck(f.StreamID, StreamAck{OK: false, Error: "empty clipboard text"})
			}
			return
		}
		if s.cb.onClipText == nil {
			if wantAck {
				s.replyAck(f.StreamID, StreamAck{OK: false, Error: "clipboard handler unavailable"})
			}
			return
		}
		var ackFn func(error)
		if wantAck {
			sid := f.StreamID
			var once sync.Once
			ackFn = func(err error) {
				once.Do(func() {
					if err != nil {
						s.replyAck(sid, StreamAck{OK: false, Error: err.Error()})
						return
					}
					s.replyAck(sid, StreamAck{OK: true})
				})
			}
		}
		s.cb.onClipText(s.Info(), ClipTextRequest{
			Text:  txt,
			Quiet: f.Flags&FlagQuiet != 0,
			Ack:   ackFn,
		})
	case FrameSmallFile:
		s.handleSmallFile(f)
	case FrameSmallBatch, FrameMediaBatch:
		s.handleSmallBatch(f)
	case FrameStreamOpen:
		s.handleStreamOpen(f)
	case FrameStreamResume:
		var res StreamResume
		if json.Unmarshal(f.Payload, &res) == nil {
			s.mu.Lock()
			ch := s.resumeWait[f.StreamID]
			delete(s.resumeWait, f.StreamID)
			s.mu.Unlock()
			if ch != nil {
				ch <- res
				close(ch)
			}
		}
	case FrameStreamData:
		s.handleStreamData(f)
	case FrameStreamClose:
		s.handleStreamClose(f)
	case FrameStreamAbort:
		s.handleStreamAbort(f.StreamID)
	case FramePublishDraft:
		s.handlePublishDraft(f)
	case FramePublishAck:
		var ack PublishAck
		if json.Unmarshal(f.Payload, &ack) == nil {
			s.mu.Lock()
			ch := s.pubAckWait[f.StreamID]
			delete(s.pubAckWait, f.StreamID)
			s.mu.Unlock()
			if ch != nil {
				ch <- ack
				close(ch)
			}
		}
	case FrameStreamAck:
		var ack StreamAck
		if json.Unmarshal(f.Payload, &ack) == nil {
			s.mu.Lock()
			ch := s.ackWait[f.StreamID]
			delete(s.ackWait, f.StreamID)
			s.mu.Unlock()
			if ch != nil {
				ch <- ack
				close(ch)
			}
		}
	}
}

func (s *PeerSession) handleSmallFile(f Frame) {
	if f.StreamID == 0 {
		return
	}
	if s.cb.autoAccept != nil && !s.cb.autoAccept() {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: "auto-receive paused"})
		return
	}
	meta, shaSum, data, err := decodeSmallFilePayload(f.Payload)
	if err != nil {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
		return
	}
	if meta.Size >= 0 && int64(len(data)) != meta.Size {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: "small file size mismatch"})
		return
	}

	if meta.Kind == StreamClipImage {
		got := sha256.Sum256(data)
		if !equalBytes(got[:], shaSum) {
			s.replyAck(f.StreamID, StreamAck{OK: false, Error: "SHA-256 mismatch"})
			return
		}
		s.replyAck(f.StreamID, StreamAck{OK: true})
		if s.cb.onClipImg != nil {
			cp := make([]byte, len(data))
			copy(cp, data)
			s.cb.onClipImg(s.Info(), cp)
		}
		return
	}

	dir := ""
	if meta.Kind == StreamPublishMedia {
		if meta.Ref == "" || len(meta.Ref) > 64 {
			s.replyAck(f.StreamID, StreamAck{OK: false, Error: "invalid publish media ref"})
			return
		}
		if s.cb.publishDir != nil {
			dir = s.cb.publishDir()
		}
	} else if s.cb.receiveDir != nil {
		dir = s.cb.receiveDir()
	}
	finalPath, relSlash, err := PlanDestination(dir, meta.Name)
	if err != nil {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
		return
	}
	if err := WriteAtomicSmallFile(finalPath, data, shaSum, meta.ModUnix); err != nil {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
		return
	}
	s.deliverCommittedFile(f.StreamID, meta, f.Flags&FlagQuiet != 0, finalPath, relSlash, int64(len(data)))
}

func (s *PeerSession) handleSmallBatch(f Frame) {
	if f.StreamID == 0 {
		return
	}
	if s.cb.autoAccept != nil && !s.cb.autoAccept() {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: "auto-receive paused"})
		return
	}
	entries, err := decodeSmallBatchPayload(f.Payload, sha256.Sum256)
	if err != nil {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
		return
	}
	dir := ""
	if s.cb.receiveDir != nil {
		dir = s.cb.receiveDir()
	}
	prepared, err := CommitSmallBatch(dir, entries)
	if err != nil {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
		return
	}
	savedNames := make([]string, len(prepared))
	received := make([]ReceivedFile, 0, len(prepared))
	var totalBytes int64
	allQuiet := true
	hasGallery := false
	for i, it := range prepared {
		savedNames[i] = it.RelSlash
		sz := int64(len(it.Entry.Data))
		totalBytes += sz
		if !it.Entry.Quiet {
			allQuiet = false
		}
		isGal := it.Entry.Kind == StreamGalleryPhoto
		if isGal {
			hasGallery = true
		}
		mimeType := it.Entry.MIME
		if mimeType == "" {
			mimeType = GuessMIME(it.FullPath)
		}
		received = append(received, ReceivedFile{
			Name:      it.Entry.Name,
			Path:      it.FullPath,
			Relative:  it.RelSlash,
			Size:      sz,
			MIME:      mimeType,
			ModUnix:   it.Entry.ModUnix,
			GroupID:   it.Entry.GroupID,
			SubRole:   it.Entry.SubRole,
			Clipboard: it.Entry.Kind == StreamClipFile,
			Gallery:   isGal,
			Quiet:     it.Entry.Quiet,
		})
	}

	if hasGallery {
		if s.cb.onBatchDone == nil && s.cb.onFileDone == nil {
			s.replyAck(f.StreamID, StreamAck{OK: false, Error: "gallery handler unavailable"})
			return
		}
		sid := f.StreamID
		var (
			rem    atomic.Int32
			ackMu  sync.Mutex
			ackErr error
		)
		rem.Store(int32(len(received)))
		for idx := range received {
			slot := idx
			if !received[slot].Gallery {
				if rem.Add(-1) == 0 {
					s.replyAck(sid, StreamAck{OK: true, SavedNames: savedNames})
				}
				continue
			}
			var once sync.Once
			received[slot].Ack = func(savedRef string, err error) {
				once.Do(func() {
					ackMu.Lock()
					if err != nil && ackErr == nil {
						ackErr = err
					} else if savedRef != "" {
						savedNames[slot] = savedRef
					}
					doneNow := rem.Add(-1) == 0
					finalErr := ackErr
					finalSaved := append([]string(nil), savedNames...)
					ackMu.Unlock()
					if doneNow {
						if finalErr != nil {
							s.replyAck(sid, StreamAck{OK: false, Error: finalErr.Error()})
						} else {
							s.replyAck(sid, StreamAck{OK: true, SavedNames: finalSaved})
						}
					}
				})
			}
		}
	} else {
		s.replyAck(f.StreamID, StreamAck{OK: true, SavedNames: savedNames})
	}

	if s.cb.onProgress != nil && !allQuiet && len(prepared) > 0 {
		s.cb.onProgress(TransferProgress{
			PeerAlias: s.peerAlias(),
			FileName:  prepared[len(prepared)-1].Entry.Name,
			Direction: "in",
			Bytes:     totalBytes,
			Total:     totalBytes,
			Done:      true,
		})
	}
	info := s.Info()
	if s.cb.onBatchDone != nil {
		s.cb.onBatchDone(info, received)
	} else if s.cb.onFileDone != nil {
		for _, rf := range received {
			s.cb.onFileDone(info, rf)
		}
	}
}

func (s *PeerSession) handleStreamOpen(f Frame) {
	if f.StreamID == 0 {
		return
	}
	if s.cb.autoAccept != nil && !s.cb.autoAccept() {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: "auto-receive paused"})
		return
	}
	var meta StreamMeta
	if err := json.Unmarshal(f.Payload, &meta); err != nil {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: "invalid stream metadata"})
		return
	}

	if meta.Kind == StreamClipImage {
		if meta.Size > maxClipImageBytes {
			s.replyAck(f.StreamID, StreamAck{OK: false, Error: "clipboard image too large"})
			return
		}
		capHint := 64 << 10
		if meta.Size > 0 && meta.Size <= maxClipImageBytes {
			capHint = int(meta.Size)
		}
		st := &inboundStream{
			meta:    meta,
			memBuf:  bytes.NewBuffer(make([]byte, 0, capHint)),
			memHash: sha256.New(),
		}
		s.mu.Lock()
		if old := s.inStreams[f.StreamID]; old != nil && old.part != nil {
			old.part.Abort()
		}
		s.inStreams[f.StreamID] = st
		s.mu.Unlock()
		return
	}

	dir := ""
	if meta.Kind == StreamPublishMedia {
		if meta.Ref == "" || len(meta.Ref) > 64 {
			s.replyAck(f.StreamID, StreamAck{OK: false, Error: "invalid publish media ref"})
			return
		}
		if s.cb.publishDir != nil {
			dir = s.cb.publishDir()
		}
	} else if s.cb.receiveDir != nil {
		dir = s.cb.receiveDir()
	}
	finalPath, relSlash, err := PlanDestination(dir, meta.Name)
	if err != nil {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
		return
	}

	wantResume := f.Flags&FlagCanResume != 0 && meta.TransferID != ""
	pw, err := openPartWriter(dir, meta.Name, finalPath, meta.Size, meta.TransferID, wantResume)
	if err != nil {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
		return
	}

	if wantResume {
		if meta.Offset == -1 && pw.resumeOffset > 0 {
			if rerr := pw.ResetToZero(); rerr != nil {
				pw.Abort()
				s.replyAck(f.StreamID, StreamAck{OK: false, Error: rerr.Error()})
				return
			}
		}
		s.replyResume(f.StreamID, StreamResume{
			Offset:     pw.resumeOffset,
			HeadSHA256: pw.resumeHeadHash,
		})
	}

	st := &inboundStream{
		meta:     meta,
		quiet:    f.Flags&FlagQuiet != 0,
		part:     pw,
		relSlash: relSlash,
	}
	s.mu.Lock()
	if old := s.inStreams[f.StreamID]; old != nil && old.part != nil {
		old.part.Abort()
	}
	s.inStreams[f.StreamID] = st
	s.mu.Unlock()
}

func (s *PeerSession) handleStreamData(f Frame) {
	s.mu.Lock()
	st := s.inStreams[f.StreamID]
	s.mu.Unlock()
	if st == nil {
		return
	}
	if st.meta.Kind == StreamClipImage {
		if st.memBuf.Len()+len(f.Payload) > maxClipImageBytes {
			s.handleStreamAbort(f.StreamID)
			s.replyAck(f.StreamID, StreamAck{OK: false, Error: "clipboard image exceeded max size"})
			return
		}
		_, _ = st.memBuf.Write(f.Payload)
		_, _ = st.memHash.Write(f.Payload)
		return
	}
	if f.Flags&FlagCanResume != 0 && st.part.resumeOffset > 0 && st.part.written == st.part.resumeOffset {
		if err := st.part.ResetToZero(); err != nil {
			s.handleStreamAbort(f.StreamID)
			s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
			return
		}
	}
	if err := st.part.WriteChunk(f.Payload); err != nil {
		s.handleStreamAbort(f.StreamID)
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
		return
	}
	if s.cb.onProgress != nil && !st.quiet && time.Since(st.lastTick) >= 75*time.Millisecond {
		st.lastTick = time.Now()
		s.cb.onProgress(TransferProgress{
			PeerAlias: s.peerAlias(),
			FileName:  st.meta.Name,
			Direction: "in",
			Bytes:     st.part.written,
			Total:     st.meta.Size,
		})
	}
}

func (s *PeerSession) handleStreamClose(f Frame) {
	s.mu.Lock()
	st := s.inStreams[f.StreamID]
	delete(s.inStreams, f.StreamID)
	s.mu.Unlock()
	if st == nil {
		return
	}

	if st.meta.Kind == StreamClipImage {
		sum := st.memHash.Sum(nil)
		if len(f.Payload) == sha256.Size && !equalBytes(sum, f.Payload) {
			s.replyAck(f.StreamID, StreamAck{OK: false, Error: "SHA-256 mismatch"})
			return
		}
		s.replyAck(f.StreamID, StreamAck{OK: true})
		if s.cb.onClipImg != nil {
			s.cb.onClipImg(s.Info(), st.memBuf.Bytes())
		}
		return
	}

	written := st.part.written
	finalPath := st.part.finalPath
	if err := st.part.Commit(f.Payload, st.meta.ModUnix); err != nil {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
		return
	}
	s.deliverCommittedFile(f.StreamID, st.meta, st.quiet, finalPath, st.relSlash, written)
}

func (s *PeerSession) deliverCommittedFile(streamID uint32, meta StreamMeta, quiet bool, finalPath, relSlash string, written int64) {
	if meta.Kind == StreamPublishMedia {
		s.mu.Lock()
		s.pubMedia[meta.Ref] = finalPath
		s.mu.Unlock()
		s.replyAck(streamID, StreamAck{OK: true, SavedName: relSlash})
		return
	}
	if s.cb.onProgress != nil && !quiet {
		s.cb.onProgress(TransferProgress{
			PeerAlias: s.peerAlias(),
			FileName:  meta.Name,
			Direction: "in",
			Bytes:     written,
			Total:     written,
			Done:      true,
		})
	}
	if meta.Kind == StreamGalleryPhoto {
		if s.cb.onFileDone == nil {
			s.replyAck(streamID, StreamAck{OK: false, Error: "gallery handler unavailable"})
			return
		}
		sid := streamID
		rel := relSlash
		var once sync.Once
		ackFn := func(savedRef string, err error) {
			once.Do(func() {
				if err != nil {
					s.replyAck(sid, StreamAck{OK: false, Error: err.Error()})
					return
				}
				if savedRef == "" {
					savedRef = rel
				}
				s.replyAck(sid, StreamAck{OK: true, SavedName: savedRef})
			})
		}
		mimeType := meta.MIME
		if mimeType == "" {
			mimeType = GuessMIME(finalPath)
		}
		s.cb.onFileDone(s.Info(), ReceivedFile{
			Name:     meta.Name,
			Path:     finalPath,
			Relative: rel,
			Size:     written,
			MIME:     mimeType,
			ModUnix:  meta.ModUnix,
			GroupID:  meta.GroupID,
			SubRole:  meta.SubRole,
			Gallery:  true,
			Quiet:    quiet,
			Ack:      ackFn,
		})
		return
	}
	s.replyAck(streamID, StreamAck{OK: true, SavedName: relSlash})
	if s.cb.onFileDone != nil {
		mimeType := meta.MIME
		if mimeType == "" {
			mimeType = GuessMIME(finalPath)
		}
		s.cb.onFileDone(s.Info(), ReceivedFile{
			Name:      meta.Name,
			Path:      finalPath,
			Relative:  relSlash,
			Size:      written,
			MIME:      mimeType,
			ModUnix:   meta.ModUnix,
			GroupID:   meta.GroupID,
			SubRole:   meta.SubRole,
			Clipboard: meta.Kind == StreamClipFile,
			Quiet:     quiet,
		})
	}
}

func (s *PeerSession) handleStreamAbort(streamID uint32) {
	s.mu.Lock()
	st := s.inStreams[streamID]
	delete(s.inStreams, streamID)
	s.mu.Unlock()
	if st != nil && st.part != nil {
		st.part.Abort()
	}
}

func (s *PeerSession) handlePublishDraft(f Frame) {
	sid := f.StreamID
	reply := func(a PublishAck) {
		if sid != 0 {
			s.replyPublishAck(sid, a)
		}
	}
	var d PublishDraft
	if err := json.Unmarshal(f.Payload, &d); err != nil {
		reply(PublishAck{Status: "failed", Error: "invalid publish draft"})
		return
	}
	if err := d.Validate(); err != nil {
		reply(PublishAck{DraftID: d.DraftID, Status: "failed", Error: err.Error()})
		return
	}
	files := make([]string, 0, len(d.Media))
	s.mu.Lock()
	for _, ref := range d.Media {
		p, ok := s.pubMedia[ref]
		if !ok {
			s.mu.Unlock()
			reply(PublishAck{DraftID: d.DraftID, Status: "failed", Error: "media not received: " + ref})
			return
		}
		files = append(files, p)
	}
	for _, ref := range d.Media {
		delete(s.pubMedia, ref)
	}
	s.mu.Unlock()

	if s.cb.onPublish == nil {
		reply(PublishAck{DraftID: d.DraftID, Status: "failed", Error: "publish handler unavailable"})
		return
	}
	var once sync.Once
	s.cb.onPublish(s.Info(), PublishRequest{
		Draft: d,
		Files: files,
		Ack: func(a PublishAck) {
			once.Do(func() {
				a.DraftID = d.DraftID
				reply(a)
			})
		},
	})
}

func (s *PeerSession) replyPublishAck(streamID uint32, ack PublishAck) {
	f := Frame{Type: FramePublishAck, StreamID: streamID, Payload: s.jsonPayload(ack)}
	go func() { _ = s.enqueueCtrl(context.Background(), f) }()
}

func (s *PeerSession) jsonPayload(v any) []byte {
	return mustPaddedJSON(v)
}

func (s *PeerSession) SendHelloUpdate(upd HelloUpdatePayload) {
	if !s.supportsHelloUpdate() {
		return
	}
	f := Frame{Type: FrameHelloUpdate, Payload: s.jsonPayload(upd)}
	select {
	case s.ctrlCh <- f:
	default:
	}
}

func (s *PeerSession) SendPeerMesh(mesh PeerMeshPayload) {
	if !s.supportsPeerMesh() || len(mesh.Peers) == 0 {
		return
	}
	f := Frame{Type: FramePeerMesh, Payload: s.jsonPayload(mesh)}
	select {
	case s.ctrlCh <- f:
	default:
	}
}

// SendPublish sends a draft whose media streams were already acknowledged.
func (s *PeerSession) SendPublish(ctx context.Context, d PublishDraft) (PublishAck, error) {
	sid := s.allocStreamID()
	ackCh := make(chan PublishAck, 1)
	s.mu.Lock()
	s.pubAckWait[sid] = ackCh
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pubAckWait, sid)
		s.mu.Unlock()
	}()

	if err := s.enqueueCtrl(ctx, Frame{Type: FramePublishDraft, StreamID: sid, Payload: s.jsonPayload(d)}); err != nil {
		return PublishAck{}, err
	}
	select {
	case <-s.done:
		return PublishAck{}, net.ErrClosed
	case <-ctx.Done():
		return PublishAck{}, ctx.Err()
	case ack, ok := <-ackCh:
		if !ok {
			return PublishAck{}, net.ErrClosed
		}
		return ack, nil
	}
}

func (s *PeerSession) replyAck(streamID uint32, ack StreamAck) {
	f := Frame{Type: FrameStreamAck, StreamID: streamID, Payload: s.jsonPayload(ack)}
	select {
	case s.ctrlCh <- f:
	default:
		go func() { _ = s.enqueueCtrl(context.Background(), f) }()
	}
}

func (s *PeerSession) replyResume(streamID uint32, res StreamResume) {
	f := Frame{Type: FrameStreamResume, StreamID: streamID, Payload: s.jsonPayload(res)}
	select {
	case s.ctrlCh <- f:
	default:
		go func() { _ = s.enqueueCtrl(context.Background(), f) }()
	}
}

func (s *PeerSession) packClipPayload(raw []byte, baseFlags uint16) ([]byte, uint16) {
	if padded, ok := packPaddedText(raw); ok {
		return padded, baseFlags | FlagHasMetaPad
	}
	return raw, baseFlags
}

func (s *PeerSession) SendClipText(ctx context.Context, text string) error {
	raw := []byte(text)
	limit := maxPayloadForVersion(s.wireVer)
	if len(raw) == 0 || len(raw) > limit {
		return nil
	}
	payload, flags := s.packClipPayload(raw, 0)
	return s.enqueueCtrl(ctx, Frame{Type: FrameClipText, Flags: flags, Payload: payload})
}

func (s *PeerSession) SendClipTextWait(ctx context.Context, text string, quiet bool) error {
	raw := []byte(text)
	if len(raw) == 0 {
		return errors.New("airpipe: empty clipboard text")
	}
	limit := maxPayloadForVersion(s.wireVer)
	if len(raw) > limit {
		return fmt.Errorf("airpipe: clipboard text %d exceeds limit %d", len(raw), limit)
	}
	sid := s.allocStreamID()
	ackCh := make(chan StreamAck, 1)
	s.mu.Lock()
	s.ackWait[sid] = ackCh
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.ackWait, sid)
		s.mu.Unlock()
	}()

	baseFlags := FlagWantAck
	if quiet {
		baseFlags |= FlagQuiet
	}
	payload, flags := s.packClipPayload(raw, baseFlags)
	if err := s.enqueueCtrl(ctx, Frame{Type: FrameClipText, Flags: flags, StreamID: sid, Payload: payload}); err != nil {
		return err
	}
	select {
	case <-s.done:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	case ack, ok := <-ackCh:
		if !ok {
			return net.ErrClosed
		}
		if !ack.OK {
			return fmt.Errorf("airpipe: peer rejected clipboard text: %s", ack.Error)
		}
		return nil
	}
}

type smallFileTicket struct {
	sid   uint32
	ackCh chan StreamAck
	size  int64
	count int
}

func (s *PeerSession) beginSmallFile(ctx context.Context, meta StreamMeta, flags uint16, data []byte) (*smallFileTicket, error) {
	sid := s.allocStreamID()
	sum := sha256.Sum256(data)
	meta.Size = int64(len(data))
	frame, err := newSmallFileFrame(sid, flags, meta, sum[:], data)
	if err != nil {
		return nil, err
	}
	ackCh := make(chan StreamAck, 1)
	s.mu.Lock()
	s.ackWait[sid] = ackCh
	s.mu.Unlock()

	if err := s.enqueueFast(ctx, frame); err != nil {
		s.mu.Lock()
		delete(s.ackWait, sid)
		s.mu.Unlock()
		return nil, err
	}
	return &smallFileTicket{sid: sid, ackCh: ackCh, size: int64(len(data)), count: 1}, nil
}

func (s *PeerSession) beginSmallBatch(ctx context.Context, entries []SmallBatchEntry) (*smallFileTicket, error) {
	return s.beginArchiveBatch(ctx, FrameSmallBatch, entries, true)
}

func (s *PeerSession) beginMediaBatch(ctx context.Context, entries []SmallBatchEntry) (*smallFileTicket, error) {
	return s.beginArchiveBatch(ctx, FrameMediaBatch, entries, false)
}

func (s *PeerSession) beginArchiveBatch(ctx context.Context, ft FrameType, entries []SmallBatchEntry, fastTier bool) (*smallFileTicket, error) {
	sid := s.allocStreamID()
	frame, totalBytes, err := newArchiveBatchFrame(ft, sid, entries)
	if err != nil {
		for i := range entries {
			entries[i].releasePool()
		}
		return nil, err
	}
	// Ownership of entries' pooled buffers now belongs to frame.batchEntries; clear caller slice headers.
	for i := range entries {
		entries[i].poolBuf = nil
	}
	ackCh := make(chan StreamAck, 1)
	s.mu.Lock()
	s.ackWait[sid] = ackCh
	s.mu.Unlock()

	var qerr error
	if fastTier {
		qerr = s.enqueueFast(ctx, frame)
	} else {
		qerr = s.enqueueData(ctx, frame)
	}
	if qerr != nil {
		s.mu.Lock()
		delete(s.ackWait, sid)
		s.mu.Unlock()
		return nil, qerr
	}
	return &smallFileTicket{sid: sid, ackCh: ackCh, size: totalBytes, count: len(entries)}, nil
}

func (s *PeerSession) waitSmallFile(ctx context.Context, t *smallFileTicket) (StreamAck, error) {
	defer func() {
		s.mu.Lock()
		delete(s.ackWait, t.sid)
		s.mu.Unlock()
	}()
	select {
	case <-s.done:
		return StreamAck{}, net.ErrClosed
	case <-ctx.Done():
		return StreamAck{}, ctx.Err()
	case ack, ok := <-ackChOrNil(t):
		if !ok {
			return StreamAck{}, net.ErrClosed
		}
		if !ack.OK {
			return ack, fmt.Errorf("airpipe: peer rejected stream: %s", ack.Error)
		}
		return ack, nil
	}
}

func ackChOrNil(t *smallFileTicket) chan StreamAck {
	if t == nil {
		return nil
	}
	return t.ackCh
}

func (s *PeerSession) SendStream(ctx context.Context, meta StreamMeta, flags uint16, r io.Reader, onProgress func(sent int64)) (StreamAck, error) {
	// Fast path: <= 256 KiB small files & clipboard images travel in a single atomic FrameSmallFile
	// over Tier-2 fastCh, bypassing 3-frame open/data/close setup and preempting bulk video chunks.
	if s.supportsSmallFile() && meta.Size >= 0 && meta.Size <= SmallFileMaxBytes {
		data, pooled := borrowSizedBuf(int(meta.Size))
		n, rerr := io.ReadFull(r, data)
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			releaseSizedBuf(pooled)
			return StreamAck{}, rerr
		}
		data = data[:n]
		ticket, err := s.beginSmallFile(ctx, meta, flags, data)
		releaseSizedBuf(pooled)
		if err != nil {
			return StreamAck{}, err
		}
		if onProgress != nil {
			onProgress(int64(n))
		}
		return s.waitSmallFile(ctx, ticket)
	}

	sid := s.allocStreamID()
	ackCh := make(chan StreamAck, 1)

	// Negotiate resumable checkpoint on large seekable files (> 256 KiB) when peer supports AirPipe v2 CapResume.
	// If no partial `.part.<tid>` exists on the receiver (99.9% of fresh transfers), streaming proceeds immediately
	// at 0-RTT without waiting for an extra handshake round-trip! If the receiver has a saved checkpoint,
	// it sends FrameStreamResume on ctrlCh and the sender either fast-forwards if still behind Offset,
	// or overlaps cleanly without data corruption.
	// For deterministic byte-offset resume without ever re-sending bytes, wait up to 1 RTT only when negotiating resume:
	_, canSeek := r.(io.ReadSeeker)
	useResume := canSeek && s.supportsResume() && meta.Kind != StreamClipImage && meta.Size > SmallFileMaxBytes
	var resumeCh chan StreamResume
	if useResume {
		if meta.TransferID == "" {
			meta.TransferID = ComputeTransferID(s.selfID, meta.Name, meta.Size, meta.ModUnix)
		}
		if meta.TransferID != "" {
			flags |= FlagCanResume
			resumeCh = make(chan StreamResume, 1)
		} else {
			useResume = false
		}
	}

	s.mu.Lock()
	s.ackWait[sid] = ackCh
	if resumeCh != nil {
		s.resumeWait[sid] = resumeCh
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.ackWait, sid)
		if resumeCh != nil {
			delete(s.resumeWait, sid)
		}
		s.mu.Unlock()
	}()

	openFrame := Frame{
		Type:     FrameStreamOpen,
		Flags:    flags,
		StreamID: sid,
		Payload:  s.jsonPayload(meta),
	}
	// When negotiating resume, send StreamOpen on ctrlCh (which writeLoop flushes immediately)
	// so the receiver replies with FrameStreamResume right away; for non-resumable 0-RTT streams,
	// keep StreamOpen strictly ordered on dataCh ahead of StreamData.
	if useResume {
		if err := s.enqueueCtrl(ctx, openFrame); err != nil {
			return StreamAck{}, err
		}
	} else {
		if err := s.enqueueData(ctx, openFrame); err != nil {
			return StreamAck{}, err
		}
	}

	h := sha256.New()
	var sent int64
	var resetFirstChunk bool

	if useResume {
		var res StreamResume
		select {
		case <-s.done:
			return StreamAck{}, net.ErrClosed
		case <-ctx.Done():
			return StreamAck{}, ctx.Err()
		case got, ok := <-resumeCh:
			if !ok {
				return StreamAck{}, net.ErrClosed
			}
			res = got
		}
		if res.Offset > 0 && res.Offset < meta.Size && len(res.HeadSHA256) == sha256.Size {
			rs := r.(io.ReadSeeker)
			if _, serr := rs.Seek(0, io.SeekStart); serr == nil {
				copied, cerr := io.CopyBuffer(h, io.LimitReader(rs, res.Offset), make([]byte, 256<<10))
				if cerr == nil && copied == res.Offset && equalBytes(h.Sum(nil), res.HeadSHA256) {
					sent = res.Offset
					if onProgress != nil {
						onProgress(sent)
					}
				} else {
					// Local source file changed since partial transfer; rewind to 0 and instruct receiver to truncate.
					h.Reset()
					_, _ = rs.Seek(0, io.SeekStart)
					resetFirstChunk = true
				}
			}
		} else if res.Offset > 0 {
			resetFirstChunk = true
		}
	}

	chunkSz := s.chunkSize()
	lastTick := time.Time{}

	for {
		pooled := borrowChunkBuf()
		buf := (*pooled)[:chunkSz]
		n, rerr := r.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			_, _ = h.Write(chunk)
			var dataFlags uint16
			if resetFirstChunk {
				dataFlags |= FlagCanResume
				resetFirstChunk = false
			}
			if err := s.enqueueData(ctx, Frame{
				Type:     FrameStreamData,
				Flags:    dataFlags,
				StreamID: sid,
				Payload:  chunk,
				poolBuf:  pooled,
			}); err != nil {
				return StreamAck{}, err
			}
			sent += int64(n)
			if onProgress != nil && (sent == meta.Size || time.Since(lastTick) >= 75*time.Millisecond) {
				lastTick = time.Now()
				onProgress(sent)
			}
		} else {
			chunkPool.Put(pooled)
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = s.enqueueCtrl(context.Background(), Frame{Type: FrameStreamAbort, StreamID: sid})
			return StreamAck{}, rerr
		}
	}

	if resetFirstChunk {
		if err := s.enqueueData(ctx, Frame{
			Type:     FrameStreamData,
			Flags:    FlagCanResume,
			StreamID: sid,
		}); err != nil {
			return StreamAck{}, err
		}
	}

	if err := s.enqueueData(ctx, Frame{
		Type:     FrameStreamClose,
		StreamID: sid,
		Payload:  h.Sum(nil),
	}); err != nil {
		return StreamAck{}, err
	}

	select {
	case <-s.done:
		return StreamAck{}, net.ErrClosed
	case <-ctx.Done():
		return StreamAck{}, ctx.Err()
	case ack, ok := <-ackCh:
		if !ok {
			return StreamAck{}, net.ErrClosed
		}
		if !ack.OK {
			return ack, fmt.Errorf("airpipe: peer rejected stream: %s", ack.Error)
		}
		return ack, nil
	}
}
