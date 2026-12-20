package airpipe

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image/png"
	"io"
	"os"
	"strings"
)

// ErrEchoSuppressed indicates an automatic clipboard push was suppressed because
// the exact canonical payload recently arrived from a remote peer on the mesh.
var ErrEchoSuppressed = errors.New("airpipe: clipboard echo suppressed")

// CanonicalTextKey normalizes CRLF/LF and outer whitespace so cross-platform pasteboards hash identically.
func CanonicalTextKey(txt string) string {
	norm := strings.TrimSpace(strings.ReplaceAll(txt, "\r\n", "\n"))
	if norm == "" {
		return ""
	}
	h := sha256.New()
	_, _ = h.Write([]byte("txt:"))
	_, _ = h.Write([]byte(norm))
	return hex.EncodeToString(h.Sum(nil))
}

// CanonicalImageKey hashes image dimensions plus a 128x128 grid of decoded 8-bit RGBA pixels
// so macOS NSPasteboard and Android Bitmap.compress PNG zlib re-encoding produce the exact same key.
func CanonicalImageKey(pngBytes []byte) string {
	if len(pngBytes) == 0 {
		return ""
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		h := sha256.New()
		_, _ = h.Write([]byte("imgraw:"))
		_, _ = h.Write(pngBytes)
		return hex.EncodeToString(h.Sum(nil))
	}
	b := img.Bounds()
	w, hgt := b.Dx(), b.Dy()
	h := sha256.New()
	_, _ = h.Write([]byte("imgpx:"))
	var dims [8]byte
	binary.BigEndian.PutUint32(dims[0:4], uint32(w))
	binary.BigEndian.PutUint32(dims[4:8], uint32(hgt))
	_, _ = h.Write(dims[:])

	stepX := max(w/128, 1)
	stepY := max(hgt/128, 1)
	var px [4]byte
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			r, g, bl, a := img.At(x, y).RGBA()
			px[0] = byte(r >> 8)
			px[1] = byte(g >> 8)
			px[2] = byte(bl >> 8)
			px[3] = byte(a >> 8)
			_, _ = h.Write(px[:])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// CanonicalFilesKey hashes each file's byte length plus head/tail 32 KiB content bytes
// rather than local filesystem paths or Unicode NFC/NFD filenames.
func CanonicalFilesKey(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	h := sha256.New()
	_, _ = h.Write([]byte("files:"))
	buf := make([]byte, 32<<10)
	valid := 0
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			_ = f.Close()
			continue
		}
		valid++
		var sz [8]byte
		binary.BigEndian.PutUint64(sz[:], uint64(st.Size()))
		_, _ = h.Write(sz[:])
		n, _ := io.ReadFull(f, buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if st.Size() > int64(len(buf)) {
			if _, err := f.Seek(st.Size()-int64(len(buf)), io.SeekStart); err == nil {
				n2, _ := io.ReadFull(f, buf)
				if n2 > 0 {
					_, _ = h.Write(buf[:n2])
				}
			}
		}
		_ = f.Close()
	}
	if valid == 0 {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}
