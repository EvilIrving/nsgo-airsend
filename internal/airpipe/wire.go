package airpipe

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const (
	DefaultPort     = 53319
	MulticastGroup  = "239.255.77.77"
	BonjourService  = "_airpipe._tcp"
	ProtocolVersion = 1

	HeaderSize      = 14
	ChunkSize       = 64 << 10  // 64 KiB multiplexed frame chunk
	MaxFramePayload = 256 << 10 // 256 KiB ceiling per frame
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
	FrameClipText     FrameType = 0x10
	FrameStreamOpen   FrameType = 0x20
	FrameStreamData   FrameType = 0x21
	FrameStreamClose  FrameType = 0x22
	FrameStreamAck    FrameType = 0x23
	FrameStreamAbort  FrameType = 0x24
	FramePublishDraft FrameType = 0x30
	FramePublishAck   FrameType = 0x31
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
	FlagWantAck uint16 = 1 << 0
	FlagQuiet   uint16 = 1 << 1
)

type Frame struct {
	Type     FrameType
	Flags    uint16
	StreamID uint32
	Payload  []byte
}

type HelloPayload struct {
	Alias      string `json:"alias"`
	Model      string `json:"model"`
	Platform   string `json:"platform"`
	ListenPort int    `json:"port"`
}

type StreamMeta struct {
	Kind    StreamKind `json:"kind"`
	Name    string     `json:"name"`
	Size    int64      `json:"size"`
	ModUnix int64      `json:"modUnix,omitempty"`
	MIME    string     `json:"mime,omitempty"`
	Ref     string     `json:"ref,omitempty"`
}

type StreamAck struct {
	OK        bool   `json:"ok"`
	SavedName string `json:"savedName,omitempty"`
	Error     string `json:"error,omitempty"`
}

func writeFrame(w io.Writer, f Frame) error {
	if len(f.Payload) > MaxFramePayload {
		return fmt.Errorf("airpipe: frame payload %d exceeds limit %d", len(f.Payload), MaxFramePayload)
	}
	var hdr [HeaderSize]byte
	hdr[0] = magic0
	hdr[1] = magic1
	hdr[2] = ProtocolVersion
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

func readFrame(r io.Reader) (Frame, error) {
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	if hdr[0] != magic0 || hdr[1] != magic1 {
		return Frame{}, errors.New("airpipe: invalid frame magic")
	}
	if hdr[2] != ProtocolVersion {
		return Frame{}, fmt.Errorf("airpipe: unsupported protocol version %d", hdr[2])
	}
	length := binary.BigEndian.Uint32(hdr[10:14])
	if length > MaxFramePayload {
		return Frame{}, fmt.Errorf("airpipe: oversized frame %d", length)
	}
	var payload []byte
	if length > 0 {
		payload = make([]byte, length)
		if _, err := io.ReadFull(r, payload); err != nil {
			return Frame{}, err
		}
	}
	return Frame{
		Type:     FrameType(hdr[3]),
		Flags:    binary.BigEndian.Uint16(hdr[4:6]),
		StreamID: binary.BigEndian.Uint32(hdr[6:10]),
		Payload:  payload,
	}, nil
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
