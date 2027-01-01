package airpipe

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

const (
	DefaultPort         = 53319
	MulticastGroup      = "239.255.77.77"
	MulticastGroupV6    = "ff02::4150"
	BonjourService      = "_airpipe._tcp"
	ProtocolVersion     = 3

	HeaderSize          = 14
	SmallFileMaxBytes   = 256 << 10 // <= 256 KiB files travel in FrameSmallFile or coalesced FrameSmallBatch over fastCh
	SmallBatchMaxBytes  = 768 << 10 // target coalesced payload size per FrameSmallBatch on fastCh
	SmallBatchMaxFiles  = 128       // max small files packed into one binary FrameSmallBatch
	MediaFileMaxBytes   = 8 << 20   // <= 8 MiB photos / Live Photo clips / Motion Photos eligible for coalesced FrameMediaBatch
	MediaBatchMaxBytes  = 12 << 20  // target coalesced payload size per FrameMediaBatch on dataCh (3-6 HEIC/JPG photos per frame)
	MediaBatchMaxFiles  = 64        // max photos/clips packed into one binary FrameMediaBatch
	ChunkSize           = 512 << 10 // 512 KiB v3 multiplexed bulk frame chunk
	MaxFramePayload     = 16 << 20  // 16 MiB ceiling per v3 frame (fits MediaBatchMaxBytes + headers)
	SocketBufferBytes   = 4 << 20   // 4 MiB TCP send/receive kernel buffer target for Wi-Fi 6/6E/7 BDP
	ResumeCheckpointMin = 4 << 20   // flush durable resume checkpoint every 4 MiB on large files
)

const (
	magic0 = 0x41 // 'A'
	magic1 = 0x50 // 'P'
)

type FrameType uint8

const (
	FrameHello        FrameType = 0x01
	FramePing         FrameType = 0x02
	FramePong         FrameType = 0x03
	FrameHelloUpdate  FrameType = 0x04
	FramePeerMesh     FrameType = 0x05
	FrameClipText     FrameType = 0x10
	FrameStreamOpen   FrameType = 0x20
	FrameStreamData   FrameType = 0x21
	FrameStreamClose  FrameType = 0x22
	FrameStreamAck    FrameType = 0x23
	FrameStreamAbort  FrameType = 0x24
	FrameStreamResume FrameType = 0x25
	FrameSmallFile    FrameType = 0x26
	FrameSmallBatch   FrameType = 0x27
	FrameMediaBatch   FrameType = 0x28
	FramePublishDraft  FrameType = 0x30
	FramePublishAck    FrameType = 0x31
	FrameTransferOffer FrameType = 0x32
	FrameTransferReply FrameType = 0x33
)

type StreamKind uint8

const (
	StreamFile         StreamKind = 1
	StreamClipImage    StreamKind = 2
	StreamClipFile     StreamKind = 3
	StreamGalleryPhoto StreamKind = 4
	StreamPublishMedia StreamKind = 5
)

const (
	FlagWantAck    uint16 = 1 << 0
	FlagQuiet      uint16 = 1 << 1
	FlagCanResume  uint16 = 1 << 2
	FlagHasMetaPad uint16 = 1 << 3
)

const (
	CapSmallFile   uint32 = 1 << 0
	CapResume      uint32 = 1 << 1
	CapLargeChunk  uint32 = 1 << 2
	CapSmallBatch  uint32 = 1 << 3
	CapMediaBatch  uint32 = 1 << 4
	CapEndpointMap uint32 = 1 << 5
	CapPeerMesh      uint32 = 1 << 6
	CapHelloUpdate   uint32 = 1 << 7
	CapTransferOffer uint32 = 1 << 8
)

const DefaultCapabilities = CapSmallFile | CapResume | CapLargeChunk | CapSmallBatch | CapMediaBatch | CapEndpointMap | CapPeerMesh | CapHelloUpdate | CapTransferOffer

type pooledSlice struct {
	buf  []byte
	pool *sync.Pool
}

func newSizedPool(capBytes int) *sync.Pool {
	var p sync.Pool
	p.New = func() any {
		return &pooledSlice{
			buf:  make([]byte, capBytes),
			pool: &p,
		}
	}
	return &p
}

var (
	pool64K  = newSizedPool(64 << 10)
	pool256K = newSizedPool(SmallFileMaxBytes)
	pool512K = newSizedPool(ChunkSize)
	pool1M   = newSizedPool(1 << 20)
	pool4M   = newSizedPool(4 << 20)
	pool8M   = newSizedPool(MediaFileMaxBytes)
	pool16M  = newSizedPool(MaxFramePayload)
)

func borrowSizedBuf(size int) ([]byte, *pooledSlice) {
	if size <= 0 {
		return nil, nil
	}
	var p *sync.Pool
	switch {
	case size <= 64<<10:
		p = pool64K
	case size <= SmallFileMaxBytes:
		p = pool256K
	case size <= ChunkSize:
		p = pool512K
	case size <= 1<<20:
		p = pool1M
	case size <= 4<<20:
		p = pool4M
	case size <= MediaFileMaxBytes:
		p = pool8M
	case size <= MaxFramePayload:
		p = pool16M
	default:
		return make([]byte, size), nil
	}
	ps := p.Get().(*pooledSlice)
	return ps.buf[:size], ps
}

func releaseSizedBuf(ps *pooledSlice) {
	if ps != nil && ps.pool != nil {
		ps.pool.Put(ps)
	}
}

type Frame struct {
	Version  uint8
	Type     FrameType
	Flags    uint16
	StreamID uint32
	Payload  []byte

	poolBuf      *[]byte
	sizedPoolBuf *pooledSlice

	// Outbound zero-copy batch archive payload (FrameSmallBatch / FrameMediaBatch).
	// writeFrameVersion streams entry headers + e.Data + batchSum directly to the socket writer
	// without allocating or copying into a second 12-16 MiB contiguous frame slice.
	batchEntries []SmallBatchEntry
	batchLen     uint32
	batchSum     [32]byte
}

func (f *Frame) releasePool() {
	if f.poolBuf != nil {
		b := f.poolBuf
		f.poolBuf = nil
		f.Payload = nil
		chunkPool.Put(b)
	}
	if f.sizedPoolBuf != nil {
		ps := f.sizedPoolBuf
		f.sizedPoolBuf = nil
		f.Payload = nil
		releaseSizedBuf(ps)
	}
	if len(f.batchEntries) > 0 {
		for i := range f.batchEntries {
			f.batchEntries[i].releasePool()
			f.batchEntries[i] = SmallBatchEntry{}
		}
		f.batchEntries = nil
	}
}

var chunkPool = sync.Pool{
	New: func() any {
		b := make([]byte, ChunkSize)
		return &b
	},
}

func borrowChunkBuf() *[]byte {
	return chunkPool.Get().(*[]byte)
}

type HelloPayload struct {
	Proto      int      `json:"proto,omitempty"`
	Caps       uint32   `json:"caps,omitempty"`
	MaxChunk   int      `json:"maxChunk,omitempty"`
	Alias      string   `json:"alias"`
	Model      string   `json:"model"`
	Platform   string   `json:"platform"`
	ListenPort int      `json:"port"`
	Endpoints  []string `json:"endpoints,omitempty"`  // v3: self physical LAN + overlay/Tailnet/ULA "host:port" addresses
	AutoAccept *bool    `json:"autoAccept,omitempty"` // v3.1: whether receiver is currently accepting incoming items
	TrustsPeer *bool    `json:"trustsPeer,omitempty"` // v3.1: whether sender currently trusts receiver (enables single-side trust request)
}

// HelloUpdatePayload carries live alias, receive-pause, trust state, or newly learned local interface endpoints
// over ctrlCh without tearing down or restarting the persistent TLS 1.3 tunnel (AirPipe v3).
type HelloUpdatePayload struct {
	Alias      string   `json:"alias,omitempty"`
	Endpoints  []string `json:"endpoints,omitempty"`
	AutoAccept *bool    `json:"autoAccept,omitempty"`
	TrustsPeer *bool    `json:"trustsPeer,omitempty"`
}

// MeshPeerHint shares encrypted peer-to-peer endpoint hints across connected AirPipe v3 nodes
// so devices separated by VLANs, AP isolation, or subnets discover each other automatically.
type MeshPeerHint struct {
	ID        string   `json:"id"`
	Endpoints []string `json:"endpoints"`
}

type PeerMeshPayload struct {
	Peers []MeshPeerHint `json:"peers"`
}

// TransferOfferPayload asks an untrusted receiver for one-tap confirmation before
// streaming bytes or touching clipboard/disk. Trusted peers skip this round-trip (0-RTT).
type TransferOfferPayload struct {
	OfferID   string `json:"offerId"`
	Kind      string `json:"kind"` // "text", "files", "photos", "image"
	Count     int    `json:"count"`
	TotalSize int64  `json:"totalSize,omitempty"`
	Preview   string `json:"preview,omitempty"`
}

// TransferReplyPayload carries the receiver's decision on a TransferOfferPayload.
// Setting Trust=true upgrades the sender to a trusted peer for future zero-confirm transfers.
type TransferReplyPayload struct {
	OfferID string `json:"offerId"`
	Accept  bool   `json:"accept"`
	Trust   bool   `json:"trust,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

type StreamMeta struct {
	Kind       StreamKind `json:"kind"`
	Name       string     `json:"name"`
	Size       int64      `json:"size"`
	ModUnix    int64      `json:"modUnix,omitempty"`
	MIME       string     `json:"mime,omitempty"`
	Ref        string     `json:"ref,omitempty"`
	TransferID string     `json:"tid,omitempty"`
	Offset     int64      `json:"offset,omitempty"`
	GroupID    string     `json:"gid,omitempty"`  // links Live Photo pair (still + mov) or burst sequence
	SubRole    string     `json:"role,omitempty"` // "live_still" | "live_video" | "motion_photo" | "burst"
	BatchID    string     `json:"bid,omitempty"`  // sender batch token for grouping multi-file drops
	BatchTotal int        `json:"btot,omitempty"` // total loose top-level files in sender's batch
}

type StreamResume struct {
	Offset     int64  `json:"offset"`
	HeadSHA256 []byte `json:"headSha256,omitempty"`
}

type StreamAck struct {
	OK         bool     `json:"ok"`
	SavedName  string   `json:"savedName,omitempty"`
	SavedNames []string `json:"savedNames,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// SmallBatchEntry is a zero-JSON compact binary entry inside FrameSmallBatch (0x27):
// [1B kind][1B flags][8B modUnix][2B nameLen][2B mimeLen][4B dataLen][name][mime][data]
// followed by a single 32-byte whole-batch SHA-256 trailer covering all entries at once.
type SmallBatchEntry struct {
	Kind    StreamKind
	Quiet   bool
	ModUnix int64
	Name    string
	MIME    string
	GroupID string
	SubRole string
	Data    []byte
	poolBuf *pooledSlice
}

func (e *SmallBatchEntry) releasePool() {
	if e.poolBuf != nil {
		ps := e.poolBuf
		e.poolBuf = nil
		e.Data = nil
		releaseSizedBuf(ps)
	}
}

const batchEntryFlagHasGroup = 1 << 1

func smallBatchEntryWireSize(e SmallBatchEntry) int {
	sz := 18 + len(e.Name) + len(e.MIME) + len(e.Data)
	if e.GroupID != "" || e.SubRole != "" {
		sz += 2 + len(e.GroupID) + len(e.SubRole)
	}
	return sz
}

func maxPayloadForVersion(_ uint8) int {
	return MaxFramePayload
}

func writeFrameVersion(w io.Writer, ver uint8, f Frame) error {
	if ver == 0 {
		ver = ProtocolVersion
	}
	limit := maxPayloadForVersion(ver)
	if len(f.batchEntries) > 0 {
		if int(f.batchLen) > limit {
			return fmt.Errorf("airpipe: batch frame payload %d exceeds v%d limit %d", f.batchLen, ver, limit)
		}
		var hdr16 [HeaderSize + 2]byte
		hdr16[0] = magic0
		hdr16[1] = magic1
		hdr16[2] = ver
		hdr16[3] = byte(f.Type)
		binary.BigEndian.PutUint16(hdr16[4:6], f.Flags)
		binary.BigEndian.PutUint32(hdr16[6:10], f.StreamID)
		binary.BigEndian.PutUint32(hdr16[10:14], f.batchLen)
		binary.BigEndian.PutUint16(hdr16[14:16], uint16(len(f.batchEntries)))
		if _, err := w.Write(hdr16[:]); err != nil {
			return err
		}
		var ehdr [18]byte
		var ghdr [2]byte
		for _, e := range f.batchEntries {
			var ef byte
			if e.Quiet {
				ef |= 1
			}
			hasGroup := e.GroupID != "" || e.SubRole != ""
			if hasGroup {
				ef |= batchEntryFlagHasGroup
			}
			ehdr[0] = byte(e.Kind)
			ehdr[1] = ef
			binary.BigEndian.PutUint64(ehdr[2:10], uint64(e.ModUnix))
			binary.BigEndian.PutUint16(ehdr[10:12], uint16(len(e.Name)))
			binary.BigEndian.PutUint16(ehdr[12:14], uint16(len(e.MIME)))
			binary.BigEndian.PutUint32(ehdr[14:18], uint32(len(e.Data)))
			if _, err := w.Write(ehdr[:]); err != nil {
				return err
			}
			if _, err := io.WriteString(w, e.Name); err != nil {
				return err
			}
			if len(e.MIME) > 0 {
				if _, err := io.WriteString(w, e.MIME); err != nil {
					return err
				}
			}
			if hasGroup {
				ghdr[0] = byte(len(e.GroupID))
				ghdr[1] = byte(len(e.SubRole))
				if _, err := w.Write(ghdr[:]); err != nil {
					return err
				}
				if len(e.GroupID) > 0 {
					if _, err := io.WriteString(w, e.GroupID); err != nil {
						return err
					}
				}
				if len(e.SubRole) > 0 {
					if _, err := io.WriteString(w, e.SubRole); err != nil {
						return err
					}
				}
			}
			if len(e.Data) > 0 {
				if _, err := w.Write(e.Data); err != nil {
					return err
				}
			}
		}
		_, err := w.Write(f.batchSum[:])
		return err
	}

	if len(f.Payload) > limit {
		return fmt.Errorf("airpipe: frame payload %d exceeds v%d limit %d", len(f.Payload), ver, limit)
	}
	var hdr [HeaderSize]byte
	hdr[0] = magic0
	hdr[1] = magic1
	hdr[2] = ver
	hdr[3] = byte(f.Type)
	binary.BigEndian.PutUint16(hdr[4:6], f.Flags)
	binary.BigEndian.PutUint32(hdr[6:10], f.StreamID)
	binary.BigEndian.PutUint32(hdr[10:14], uint32(len(f.Payload)))

	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(f.Payload) > 0 {
		if _, err := w.Write(f.Payload); err != nil {
			return err
		}
	}
	return nil
}

func writeFrame(w io.Writer, f Frame) error {
	ver := f.Version
	if ver == 0 {
		ver = ProtocolVersion
	}
	return writeFrameVersion(w, ver, f)
}

func readFrame(r io.Reader) (Frame, error) {
	return readFrameInternal(r, nil, false)
}

func readFrameInto(r io.Reader, scratch []byte) (Frame, error) {
	return readFrameInternal(r, scratch, false)
}

// readFramePooled reads the next multiplexed frame, reusing scratch for all frames <= cap(scratch)
// and borrowing a pooled buffer for larger archive frames (FrameSmallBatch / FrameMediaBatch)
// so multi-hundred-photo album transfers allocate 0 heap buffers per received batch.
// The caller MUST invoke f.releasePool() once synchronous frame handling finishes.
func readFramePooled(r io.Reader, scratch []byte) (Frame, error) {
	return readFrameInternal(r, scratch, true)
}

func readFrameInternal(r io.Reader, scratch []byte, allowPool bool) (Frame, error) {
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	if hdr[0] != magic0 || hdr[1] != magic1 {
		return Frame{}, errors.New("airpipe: invalid frame magic")
	}
	ver := hdr[2]
	if ver != ProtocolVersion {
		return Frame{}, fmt.Errorf("airpipe: unsupported protocol version %d (expected v%d)", ver, ProtocolVersion)
	}
	ft := FrameType(hdr[3])
	length := binary.BigEndian.Uint32(hdr[10:14])
	limit := uint32(maxPayloadForVersion(ver))
	if length > limit {
		return Frame{}, fmt.Errorf("airpipe: oversized v%d frame %d (limit %d)", ver, length, limit)
	}
	var (
		payload []byte
		pooled  *pooledSlice
	)
	if length > 0 {
		if allowPool && int(length) <= cap(scratch) {
			payload = scratch[:length]
		} else if !allowPool && ft == FrameStreamData && int(length) <= cap(scratch) {
			payload = scratch[:length]
		} else if allowPool {
			payload, pooled = borrowSizedBuf(int(length))
		} else {
			payload = make([]byte, length)
		}
		if _, err := io.ReadFull(r, payload); err != nil {
			releaseSizedBuf(pooled)
			return Frame{}, err
		}
	}
	return Frame{
		Version:      ver,
		Type:         ft,
		Flags:        binary.BigEndian.Uint16(hdr[4:6]),
		StreamID:     binary.BigEndian.Uint32(hdr[6:10]),
		Payload:      payload,
		sizedPoolBuf: pooled,
	}, nil
}

// newSmallFileFrame packs [uint16 metaLen][metaJSON][32B sha256][rawBytes] into a pooled FrameSmallFile.
func newSmallFileFrame(sid uint32, flags uint16, meta StreamMeta, shaSum []byte, data []byte) (Frame, error) {
	if len(shaSum) != 32 {
		return Frame{}, errors.New("airpipe: small file requires 32-byte SHA-256")
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return Frame{}, err
	}
	if len(metaJSON) > 32767 {
		return Frame{}, errors.New("airpipe: small file metadata too large")
	}
	total := 2 + len(metaJSON) + 32 + len(data)
	if total > MaxFramePayload {
		return Frame{}, fmt.Errorf("airpipe: small file frame %d exceeds limit %d", total, MaxFramePayload)
	}
	out, pooled := borrowSizedBuf(total)
	binary.BigEndian.PutUint16(out[0:2], uint16(len(metaJSON)))
	off := 2
	copy(out[off:], metaJSON)
	off += len(metaJSON)
	copy(out[off:], shaSum)
	off += 32
	copy(out[off:], data)
	return Frame{
		Type:         FrameSmallFile,
		Flags:        flags,
		StreamID:     sid,
		Payload:      out,
		sizedPoolBuf: pooled,
	}, nil
}

// newArchiveBatchFrame prepares an outbound FrameSmallBatch or FrameMediaBatch by streaming
// the whole-batch SHA-256 directly over entry headers and entry Data slices without allocating
// or copying a second 12-16 MiB contiguous frame buffer.
func newArchiveBatchFrame(ft FrameType, sid uint32, entries []SmallBatchEntry) (Frame, int64, error) {
	if len(entries) == 0 || len(entries) > 65535 {
		return Frame{}, 0, errors.New("airpipe: invalid small batch entry count")
	}
	total := 2 + 32
	var totalDataBytes int64
	for _, e := range entries {
		if len(e.Name) == 0 || len(e.Name) > 4096 || len(e.MIME) > 512 || len(e.GroupID) > 255 || len(e.SubRole) > 255 {
			return Frame{}, 0, errors.New("airpipe: small batch entry metadata out of bounds")
		}
		total += smallBatchEntryWireSize(e)
		totalDataBytes += int64(len(e.Data))
	}
	if total > MaxFramePayload {
		return Frame{}, 0, fmt.Errorf("airpipe: small batch frame %d exceeds limit %d", total, MaxFramePayload)
	}

	h := sha256.New()
	var hdr [18]byte
	var strScratch [512]byte
	writeHashStr := func(s string) {
		if len(s) == 0 {
			return
		}
		for pos := 0; pos < len(s); pos += len(strScratch) {
			n := copy(strScratch[:], s[pos:])
			_, _ = h.Write(strScratch[:n])
		}
	}

	binary.BigEndian.PutUint16(hdr[0:2], uint16(len(entries)))
	_, _ = h.Write(hdr[0:2])
	for _, e := range entries {
		var ef byte
		if e.Quiet {
			ef |= 1
		}
		hasGroup := e.GroupID != "" || e.SubRole != ""
		if hasGroup {
			ef |= batchEntryFlagHasGroup
		}
		hdr[0] = byte(e.Kind)
		hdr[1] = ef
		binary.BigEndian.PutUint64(hdr[2:10], uint64(e.ModUnix))
		binary.BigEndian.PutUint16(hdr[10:12], uint16(len(e.Name)))
		binary.BigEndian.PutUint16(hdr[12:14], uint16(len(e.MIME)))
		binary.BigEndian.PutUint32(hdr[14:18], uint32(len(e.Data)))
		_, _ = h.Write(hdr[0:18])
		writeHashStr(e.Name)
		writeHashStr(e.MIME)
		if hasGroup {
			hdr[0] = byte(len(e.GroupID))
			hdr[1] = byte(len(e.SubRole))
			_, _ = h.Write(hdr[0:2])
			writeHashStr(e.GroupID)
			writeHashStr(e.SubRole)
		}
		if len(e.Data) > 0 {
			_, _ = h.Write(e.Data)
		}
	}
	var sum [32]byte
	h.Sum(sum[:0])

	owned := make([]SmallBatchEntry, len(entries))
	copy(owned, entries)
	return Frame{
		Type:         ft,
		StreamID:     sid,
		batchEntries: owned,
		batchLen:     uint32(total),
		batchSum:     sum,
	}, totalDataBytes, nil
}

func decodeSmallFilePayload(raw []byte) (meta StreamMeta, shaSum []byte, data []byte, err error) {
	if len(raw) < 2+32 {
		return StreamMeta{}, nil, nil, errors.New("airpipe: truncated small file frame")
	}
	metaLen := int(binary.BigEndian.Uint16(raw[0:2]))
	if metaLen <= 0 || 2+metaLen+32 > len(raw) {
		return StreamMeta{}, nil, nil, errors.New("airpipe: invalid small file metadata length")
	}
	if err := json.Unmarshal(raw[2:2+metaLen], &meta); err != nil {
		return StreamMeta{}, nil, nil, err
	}
	off := 2 + metaLen
	shaSum = raw[off : off+32]
	data = raw[off+32:]
	return meta, shaSum, data, nil
}

func decodeSmallBatchPayload(raw []byte, shaFn func([]byte) [32]byte) ([]SmallBatchEntry, error) {
	if len(raw) < 2+32 {
		return nil, errors.New("airpipe: truncated small batch frame")
	}
	bodyEnd := len(raw) - 32
	wantSum := raw[bodyEnd:]
	gotSum := shaFn(raw[:bodyEnd])
	var diff byte
	for i := 0; i < 32; i++ {
		diff |= gotSum[i] ^ wantSum[i]
	}
	if diff != 0 {
		return nil, errors.New("airpipe: small batch SHA-256 checksum mismatch")
	}
	count := int(binary.BigEndian.Uint16(raw[0:2]))
	if count <= 0 || count > 4096 {
		return nil, errors.New("airpipe: invalid small batch count")
	}
	entries := make([]SmallBatchEntry, 0, count)
	off := 2
	for i := 0; i < count; i++ {
		if off+18 > bodyEnd {
			return nil, errors.New("airpipe: truncated small batch entry header")
		}
		kind := StreamKind(raw[off])
		ef := raw[off+1]
		modUnix := int64(binary.BigEndian.Uint64(raw[off+2 : off+10]))
		nameLen := int(binary.BigEndian.Uint16(raw[off+10 : off+12]))
		mimeLen := int(binary.BigEndian.Uint16(raw[off+12 : off+14]))
		dataLen := int(binary.BigEndian.Uint32(raw[off+14 : off+18]))
		off += 18
		if nameLen <= 0 || mimeLen < 0 || dataLen < 0 || off+nameLen+mimeLen > bodyEnd {
			return nil, errors.New("airpipe: truncated small batch entry body")
		}
		name := string(raw[off : off+nameLen])
		off += nameLen
		mimeStr := ""
		if mimeLen > 0 {
			mimeStr = string(raw[off : off+mimeLen])
			off += mimeLen
		}
		groupID, subRole := "", ""
		if ef&batchEntryFlagHasGroup != 0 {
			if off+2 > bodyEnd {
				return nil, errors.New("airpipe: truncated small batch group header")
			}
			gLen := int(raw[off])
			rLen := int(raw[off+1])
			off += 2
			if off+gLen+rLen > bodyEnd {
				return nil, errors.New("airpipe: truncated small batch group fields")
			}
			if gLen > 0 {
				groupID = string(raw[off : off+gLen])
				off += gLen
			}
			if rLen > 0 {
				subRole = string(raw[off : off+rLen])
				off += rLen
			}
		}
		if off+dataLen > bodyEnd {
			return nil, errors.New("airpipe: truncated small batch entry payload")
		}
		data := raw[off : off+dataLen]
		off += dataLen
		entries = append(entries, SmallBatchEntry{
			Kind:    kind,
			Quiet:   ef&1 != 0,
			ModUnix: modUnix,
			Name:    name,
			MIME:    mimeStr,
			GroupID: groupID,
			SubRole: subRole,
			Data:    data,
		})
	}
	if off != bodyEnd {
		return nil, errors.New("airpipe: trailing bytes in small batch frame")
	}
	return entries, nil
}

// padControlPayload pads short control/metadata JSON payloads with trailing spaces (valid JSON whitespace)
// up to a 64-byte boundary so encrypted TLS record lengths do not leak short clipboard/filename lengths.
func padJSONPayload(raw []byte) []byte {
	const block = 64
	rem := len(raw) % block
	if rem == 0 {
		return raw
	}
	pad := block - rem
	out := make([]byte, len(raw)+pad)
	copy(out, raw)
	for i := len(raw); i < len(out); i++ {
		out[i] = ' '
	}
	return out
}

// packPaddedText prepends a 4-byte uint32 length and pads to a 64-byte boundary so encrypted
// FrameClipText TLS records hide exact password/OTP character lengths from LAN packet sniffers.
func packPaddedText(raw []byte) ([]byte, bool) {
	const block = 64
	base := 4 + len(raw)
	padded := ((base + block - 1) / block) * block
	if padded > MaxFramePayload {
		return raw, false
	}
	out := make([]byte, padded)
	binary.BigEndian.PutUint32(out[0:4], uint32(len(raw)))
	copy(out[4:], raw)
	return out, true
}

func unpackPaddedText(payload []byte, flags uint16) ([]byte, error) {
	if flags&FlagHasMetaPad == 0 {
		return payload, nil
	}
	if len(payload) < 4 {
		return nil, errors.New("airpipe: malformed padded clipboard frame")
	}
	n := binary.BigEndian.Uint32(payload[0:4])
	if uint64(n) > uint64(len(payload)-4) {
		return nil, errors.New("airpipe: padded clipboard length out of bounds")
	}
	return payload[4 : 4+n], nil
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func mustPaddedJSON(v any) []byte {
	return padJSONPayload(mustJSON(v))
}
