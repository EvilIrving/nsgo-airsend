package airpipe

import (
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

const maxClipImageBytes = 32 << 20 // 32 MiB max inline clipboard image

type PeerInfo struct {
	ID         NodeID
	Alias      string
	Model      string
	Platform   string
	IP         string
	ListenPort int
	RTT        time.Duration
	Connected  time.Time
}

type ReceivedFile struct {
	Name      string
	Path      string
	Relative  string
	Size      int64
	MIME      string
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
	receiveDir func() string
	publishDir func() string
	autoAccept func() bool
	onRTT      func()
	onClipText func(PeerInfo, ClipTextRequest)
	onClipImg  func(PeerInfo, []byte)
	onProgress func(TransferProgress)
	onFileDone func(PeerInfo, ReceivedFile)
	onPublish  func(PeerInfo, PublishRequest)
	onClosed   func(*PeerSession)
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
	id        NodeID
	hello     HelloPayload
	ip        string
	conn      net.Conn
	outbound  bool
	connected time.Time
	cb        sessionCallbacks

	rttMicros    atomic.Int64
	lastRecvNano atomic.Int64
	nextStreamID atomic.Uint32

	ctrlCh chan Frame
	dataCh chan Frame
	done   chan struct{}
	once   sync.Once

	mu         sync.Mutex
	inStreams  map[uint32]*inboundStream
	ackWait    map[uint32]chan StreamAck
	pubAckWait map[uint32]chan PublishAck
	pubMedia   map[string]string
}

func newPeerSession(id NodeID, hello HelloPayload, ip string, conn net.Conn, outbound bool, cb sessionCallbacks) *PeerSession {
	now := time.Now()
	s := &PeerSession{
		id:         id,
		hello:      hello,
		ip:         ip,
		conn:       conn,
		outbound:   outbound,
		connected:  now,
		cb:         cb,
		ctrlCh:     make(chan Frame, 64),
		dataCh:     make(chan Frame, 32),
		done:       make(chan struct{}),
		inStreams:  map[uint32]*inboundStream{},
		ackWait:    map[uint32]chan StreamAck{},
		pubAckWait: map[uint32]chan PublishAck{},
		pubMedia:   map[string]string{},
	}
	s.lastRecvNano.Store(now.UnixNano())
	return s
}

func (s *PeerSession) start() {
	go s.writeLoop()
	go s.readLoop()
	go s.pingLoop()
}

func (s *PeerSession) Info() PeerInfo {
	return PeerInfo{
		ID:         s.id,
		Alias:      s.hello.Alias,
		Model:      s.hello.Model,
		Platform:   s.hello.Platform,
		IP:         s.ip,
		ListenPort: s.hello.ListenPort,
		RTT:        time.Duration(s.rttMicros.Load()) * time.Microsecond,
		Connected:  s.connected,
	}
}

func (s *PeerSession) SinceLastRecv() time.Duration {
	return time.Since(time.Unix(0, s.lastRecvNano.Load()))
}

func (s *PeerSession) Close() {
	s.once.Do(func() {
		close(s.done)
		_ = s.conn.Close()

		s.mu.Lock()
		for _, st := range s.inStreams {
			if st.part != nil {
				st.part.Abort()
			}
		}
		s.inStreams = map[uint32]*inboundStream{}
		for id, ch := range s.ackWait {
			close(ch)
			delete(s.ackWait, id)
		}
		s.mu.Unlock()

		if s.cb.onClosed != nil {
			s.cb.onClosed(s)
		}
	})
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

func (s *PeerSession) enqueueData(ctx context.Context, f Frame) error {
	select {
	case <-s.done:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	case s.dataCh <- f:
		return nil
	}
}

func (s *PeerSession) writeLoop() {
	defer s.Close()
	for {
		// High-priority control & clipboard frames always preempt bulk file data chunks
		select {
		case <-s.done:
			return
		case f := <-s.ctrlCh:
			_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := writeFrame(s.conn, f); err != nil {
				return
			}
			continue
		default:
		}

		select {
		case <-s.done:
			return
		case f := <-s.ctrlCh:
			_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := writeFrame(s.conn, f); err != nil {
				return
			}
		case f := <-s.dataCh:
			_ = s.conn.SetWriteDeadline(time.Now().Add(20 * time.Second))
			if err := writeFrame(s.conn, f); err != nil {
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
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			if s.SinceLastRecv() > 14*time.Second {
				s.Close()
				return
			}
			sendPing()
		}
	}
}

func (s *PeerSession) readLoop() {
	defer s.Close()
	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(16 * time.Second))
		f, err := readFrame(s.conn)
		if err != nil {
			return
		}
		s.lastRecvNano.Store(time.Now().UnixNano())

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
		case FrameClipText:
			wantAck := f.Flags&FlagWantAck != 0 && f.StreamID != 0
			if s.cb.autoAccept != nil && !s.cb.autoAccept() {
				if wantAck {
					s.replyAck(f.StreamID, StreamAck{OK: false, Error: "auto-receive paused"})
				}
				continue
			}
			txt := string(f.Payload)
			if txt == "" {
				if wantAck {
					s.replyAck(f.StreamID, StreamAck{OK: false, Error: "empty clipboard text"})
				}
				continue
			}
			if s.cb.onClipText == nil {
				if wantAck {
					s.replyAck(f.StreamID, StreamAck{OK: false, Error: "clipboard handler unavailable"})
				}
				continue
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
		case FrameStreamOpen:
			s.handleStreamOpen(f)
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
	pw, err := openPartWriter(finalPath, meta.Size)
	if err != nil {
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
		return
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
	if err := st.part.WriteChunk(f.Payload); err != nil {
		s.handleStreamAbort(f.StreamID)
		s.replyAck(f.StreamID, StreamAck{OK: false, Error: err.Error()})
		return
	}
	if s.cb.onProgress != nil && time.Since(st.lastTick) >= 75*time.Millisecond {
		st.lastTick = time.Now()
		s.cb.onProgress(TransferProgress{
			PeerAlias: s.hello.Alias,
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
	if st.meta.Kind == StreamPublishMedia {
		s.mu.Lock()
		s.pubMedia[st.meta.Ref] = finalPath
		s.mu.Unlock()
		s.replyAck(f.StreamID, StreamAck{OK: true, SavedName: st.relSlash})
		return
	}
	if s.cb.onProgress != nil {
		s.cb.onProgress(TransferProgress{
			PeerAlias: s.hello.Alias,
			FileName:  st.meta.Name,
			Direction: "in",
			Bytes:     written,
			Total:     written,
			Done:      true,
		})
	}
	if st.meta.Kind == StreamGalleryPhoto {
		if s.cb.onFileDone == nil {
			s.replyAck(f.StreamID, StreamAck{OK: false, Error: "gallery handler unavailable"})
			return
		}
		sid := f.StreamID
		rel := st.relSlash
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
		mimeType := st.meta.MIME
		if mimeType == "" {
			mimeType = GuessMIME(finalPath)
		}
		s.cb.onFileDone(s.Info(), ReceivedFile{
			Name:     st.meta.Name,
			Path:     finalPath,
			Relative: rel,
			Size:     written,
			MIME:     mimeType,
			Gallery:  true,
			Quiet:    st.quiet,
			Ack:      ackFn,
		})
		return
	}
	s.replyAck(f.StreamID, StreamAck{OK: true, SavedName: st.relSlash})
	if s.cb.onFileDone != nil {
		mimeType := st.meta.MIME
		if mimeType == "" {
			mimeType = GuessMIME(finalPath)
		}
		s.cb.onFileDone(s.Info(), ReceivedFile{
			Name:      st.meta.Name,
			Path:      finalPath,
			Relative:  st.relSlash,
			Size:      written,
			MIME:      mimeType,
			Clipboard: st.meta.Kind == StreamClipFile,
			Quiet:     st.quiet,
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
	f := Frame{Type: FramePublishAck, StreamID: streamID, Payload: mustJSON(ack)}
	go func() { _ = s.enqueueCtrl(context.Background(), f) }()
}

// SendPublish sends a draft whose media streams were already acknowledged.
func (s *PeerSession) SendPublish(ctx context.Context, d PublishDraft) (PublishAck, error) {
	sid := s.nextStreamID.Add(1)
	if sid == 0 {
		sid = s.nextStreamID.Add(1)
	}
	ackCh := make(chan PublishAck, 1)
	s.mu.Lock()
	s.pubAckWait[sid] = ackCh
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pubAckWait, sid)
		s.mu.Unlock()
	}()

	if err := s.enqueueCtrl(ctx, Frame{Type: FramePublishDraft, StreamID: sid, Payload: mustJSON(d)}); err != nil {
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
	select {
	case s.ctrlCh <- Frame{Type: FrameStreamAck, StreamID: streamID, Payload: mustJSON(ack)}:
	default:
	}
}

func (s *PeerSession) SendClipText(ctx context.Context, text string) error {
	raw := []byte(text)
	if len(raw) == 0 || len(raw) > MaxFramePayload {
		return nil
	}
	return s.enqueueCtrl(ctx, Frame{Type: FrameClipText, Payload: raw})
}

func (s *PeerSession) SendClipTextWait(ctx context.Context, text string, quiet bool) error {
	raw := []byte(text)
	if len(raw) == 0 {
		return errors.New("airpipe: empty clipboard text")
	}
	if len(raw) > MaxFramePayload {
		return fmt.Errorf("airpipe: clipboard text %d exceeds limit %d", len(raw), MaxFramePayload)
	}
	sid := s.nextStreamID.Add(1)
	if sid == 0 {
		sid = s.nextStreamID.Add(1)
	}
	ackCh := make(chan StreamAck, 1)
	s.mu.Lock()
	s.ackWait[sid] = ackCh
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.ackWait, sid)
		s.mu.Unlock()
	}()

	flags := FlagWantAck
	if quiet {
		flags |= FlagQuiet
	}
	if err := s.enqueueCtrl(ctx, Frame{Type: FrameClipText, Flags: flags, StreamID: sid, Payload: raw}); err != nil {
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

func (s *PeerSession) SendStream(ctx context.Context, meta StreamMeta, flags uint16, r io.Reader, onProgress func(sent int64)) (StreamAck, error) {
	sid := s.nextStreamID.Add(1)
	if sid == 0 {
		sid = s.nextStreamID.Add(1)
	}
	ackCh := make(chan StreamAck, 1)
	s.mu.Lock()
	s.ackWait[sid] = ackCh
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.ackWait, sid)
		s.mu.Unlock()
	}()

	if err := s.enqueueData(ctx, Frame{
		Type:     FrameStreamOpen,
		Flags:    flags,
		StreamID: sid,
		Payload:  mustJSON(meta),
	}); err != nil {
		return StreamAck{}, err
	}

	buf := make([]byte, ChunkSize)
	h := sha256.New()
	var sent int64
	lastTick := time.Time{}

	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			_, _ = h.Write(chunk)
			if err := s.enqueueData(ctx, Frame{
				Type:     FrameStreamData,
				StreamID: sid,
				Payload:  chunk,
			}); err != nil {
				return StreamAck{}, err
			}
			sent += int64(n)
			if onProgress != nil && (sent == meta.Size || time.Since(lastTick) >= 75*time.Millisecond) {
				lastTick = time.Now()
				onProgress(sent)
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = s.enqueueCtrl(context.Background(), Frame{Type: FrameStreamAbort, StreamID: sid})
			return StreamAck{}, rerr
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
