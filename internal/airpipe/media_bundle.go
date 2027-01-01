package airpipe

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	MediaRoleSingle      = ""
	MediaRoleLiveStill   = "live_still"
	MediaRoleLiveVideo   = "live_video"
	MediaRoleMotionPhoto = "motion_photo"
	MediaRoleBurstFrame  = "burst"
)

// ExtractMotionPhotoVideo inspects an Android / Pixel / Samsung / Xiaomi / OPPO / OnePlus / vivo
// Motion Photo (JPEG or HEIC) and returns the byte offset and clean byte length of its
// embedded trailing MP4/MOV video stream, if present and structurally valid (`ftyp` ISO BMFF box header).
//
// Supported formats:
//  1. Google Pixel / Xiaomi (HyperOS/MIUI) / OPPO & OnePlus (ColorOS) Camera V1 XMP:
//     `GCamera:MicroVideoOffset` or `Camera:MicroVideoOffset`
//  2. Android 14+ UltraHDR & MotionPhoto V2 Container XMP:
//     `Container:Directory` (`Item:Semantic="MotionPhoto"` + `Item:Length`, including 3-item Primary+GainMap+MotionPhoto)
//  3. Samsung One UI SEF trailing box: `MotionPhoto_Data` marker immediately preceding `ftyp` MP4 payload.
func ExtractMotionPhotoVideo(r io.ReaderAt, totalSize int64) (videoOffset int64, videoSize int64, ok bool) {
	if totalSize < 512 {
		return 0, 0, false
	}

	// 1. Read up to the first 512 KiB to inspect XMP metadata packets (`<x:xmpmeta ... </x:xmpmeta>`),
	// covering UltraHDR GainMap headers as well as standard JPEG APP1 / HEIF meta boxes.
	headLen := int64(512 << 10)
	if totalSize < headLen {
		headLen = totalSize
	}
	head := make([]byte, headLen)
	n, _ := r.ReadAt(head, 0)
	head = head[:n]

	tryXMP := func(buf []byte) (int64, int64, bool) {
		if tailBytes := parseXMPMotionTailLength(buf); tailBytes > 32 && tailBytes < totalSize-64 {
			candOff := totalSize - tailBytes
			if candOff >= 0 && hasISOBMFFHeaderAt(r, candOff) {
				cleanLen := measureCleanISOBMFFSpan(r, candOff, totalSize)
				if cleanLen <= 0 {
					cleanLen = totalSize - candOff
				}
				if cleanLen > 32 {
					return candOff, cleanLen, true
				}
			}
			// Small alignment probe around candOff to tolerate minor vendor XMP padding discrepancies
			for delta := int64(-128); delta <= 128; delta++ {
				probe := candOff + delta
				if probe > 32 && probe+32 < totalSize && hasISOBMFFHeaderAt(r, probe) {
					if span := measureCleanISOBMFFSpan(r, probe, totalSize); span > 32 {
						return probe, span, true
					}
				}
			}
		}
		return 0, 0, false
	}

	if off, sz, ok := tryXMP(head); ok {
		return off, sz, true
	}

	// 2. Check Samsung One UI SEF `MotionPhoto_Data` marker AND trailing HEIF XMP boxes inside the last 16 MiB
	scanWin := int64(16 << 20)
	if totalSize < scanWin {
		scanWin = totalSize
	}
	scanStart := totalSize - scanWin
	tail := make([]byte, scanWin)
	tn, _ := r.ReadAt(tail, scanStart)
	tail = tail[:tn]

	if scanStart > 0 {
		if off, sz, ok := tryXMP(tail); ok {
			return off, sz, true
		}
	}

	const sefMarker = "MotionPhoto_Data"
	if idx := bytes.Index(tail, []byte(sefMarker)); idx >= 0 {
		candOff := scanStart + int64(idx+len(sefMarker))
		if candOff+32 < totalSize && hasISOBMFFHeaderAt(r, candOff) {
			cleanLen := measureCleanISOBMFFSpan(r, candOff, totalSize)
			if cleanLen <= 0 {
				cleanLen = totalSize - candOff
			}
			return candOff, cleanLen, true
		}
	}

	return 0, 0, false
}

// measureCleanISOBMFFSpan walks top-level ISO BMFF boxes starting at `startOff` (which must begin with `ftyp`)
// up to `maxEnd` and returns the exact byte length of valid contiguous ISO BMFF boxes (`ftyp`, `moov`, `mdat`,
// `free`, `skip`, `wide`, `meta`, `uuid`, etc.).
func measureCleanISOBMFFSpan(r io.ReaderAt, startOff, maxEnd int64) int64 {
	if startOff < 0 || startOff+16 > maxEnd {
		return 0
	}
	cur := startOff
	sawFtyp := false
	sawPayloadBox := false
	var hdr [16]byte

	for cur+8 <= maxEnd {
		want := int64(16)
		if maxEnd-cur < want {
			want = maxEnd - cur
		}
		n, err := r.ReadAt(hdr[:want], cur)
		if n < 8 {
			break
		}
		sz32 := binary.BigEndian.Uint32(hdr[0:4])
		typ := string(hdr[4:8])
		if !isPlausibleFourCC(typ) {
			break
		}
		var boxLen int64
		switch sz32 {
		case 1:
			if n < 16 {
				return 0
			}
			u64 := binary.BigEndian.Uint64(hdr[8:16])
			if u64 < 16 || u64 > uint64(maxEnd-cur) {
				return 0
			}
			boxLen = int64(u64)
		case 0:
			boxLen = maxEnd - cur
		default:
			if sz32 < 8 {
				if err != nil {
					break
				}
				return 0
			}
			boxLen = int64(sz32)
		}
		if cur == startOff {
			if typ != "ftyp" || boxLen < 16 || boxLen > 4096 {
				return 0
			}
			sawFtyp = true
		} else if typ == "moov" || typ == "mdat" || typ == "moof" {
			sawPayloadBox = true
		}
		if cur+boxLen > maxEnd {
			break
		}
		cur += boxLen
		if sz32 == 0 {
			break
		}
	}
	if !sawFtyp || !sawPayloadBox {
		return 0
	}
	return cur - startOff
}

func isPlausibleFourCC(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		c := s[i]
		if c < 0x20 || c > 0x7E {
			return false
		}
	}
	return true
}

var (
	// Matches `GCamera:MicroVideoOffset="123"`, `Camera:MicroVideoOffset='123'`,
	// `<GCamera:MicroVideoOffset>123</GCamera:MicroVideoOffset>`, `<Camera:MicroVideoOffset>123</Camera:MicroVideoOffset>`.
	reMicroVideoOffset = regexp.MustCompile(`(?s)(?:GCamera:|Camera:)?MicroVideoOffset\s*=\s*["'](\d+)["']|<(?:GCamera|Camera):MicroVideoOffset>\s*(\d+)\s*</(?:GCamera|Camera):MicroVideoOffset>`)

	// Matches `<Container:Item .../>`, `<Container:Item ...>...</Container:Item>`, or `<rdf:li rdf:parseType="Resource">...</rdf:li>` blocks.
	reContainerItemElem = regexp.MustCompile(`(?s)<Container:Item\b[^>]*?(?:/>|>.*?</Container:Item>)|<rdf:li\b[^>]*?>.*?</rdf:li>`)
	reItemSemantic      = regexp.MustCompile(`(?s)Item:Semantic\s*=\s*["']([^"']+)["']|<Item:Semantic>\s*([^<\s]+)\s*</Item:Semantic>`)
	reItemLength        = regexp.MustCompile(`(?s)Item:Length\s*=\s*["'](\d+)["']|<Item:Length>\s*(\d+)\s*</Item:Length>`)
	reItemPadding       = regexp.MustCompile(`(?s)Item:Padding\s*=\s*["'](\d+)["']|<Item:Padding>\s*(\d+)\s*</Item:Padding>`)
)

func parseXMPMotionTailLength(head []byte) int64 {
	// A JPEG with UltraHDR or extended XMP may carry multiple `<x:xmpmeta>` packets in the first 128 KiB.
	search := head
	for len(search) > 0 {
		xmpStart := bytes.Index(search, []byte("<x:xmpmeta"))
		if xmpStart < 0 {
			xmpStart = bytes.Index(search, []byte("<rdf:RDF"))
		}
		if xmpStart < 0 {
			break
		}
		region := search[xmpStart:]
		advance := len(region)
		if xmpEnd := bytes.Index(region, []byte("</x:xmpmeta>")); xmpEnd >= 0 {
			endIdx := xmpEnd + len("</x:xmpmeta>")
			region = region[:endIdx]
			advance = endIdx
		} else if rdfEnd := bytes.Index(region, []byte("</rdf:RDF>")); rdfEnd >= 0 {
			endIdx := rdfEnd + len("</rdf:RDF>")
			region = region[:endIdx]
			advance = endIdx
		}
		if v := extractMotionLengthFromXMPRegion(region); v > 0 {
			return v
		}
		search = search[xmpStart+advance:]
	}
	return 0
}

func extractMotionLengthFromXMPRegion(region []byte) int64 {
	// Prefer Android 14+ / Google Container:Directory MotionPhoto item length when present,
	// supporting arbitrary attribute order, single or double quotes, child-element syntax,
	// Primary + GainMap + MotionPhoto (UltraHDR 3-item directory), and trailing Item:Padding
	// (such as Samsung One UI's 32-byte SEFH..SEFT trailer after the MP4 payload).
	items := reContainerItemElem.FindAll(region, -1)
	foundIdx := -1
	var motionLen int64
	for idx, item := range items {
		semMatch := reItemSemantic.FindSubmatch(item)
		if len(semMatch) < 3 {
			continue
		}
		sem := string(semMatch[1])
		if sem == "" {
			sem = string(semMatch[2])
		}
		if sem != "MotionPhoto" && sem != "MicroVideo" {
			continue
		}
		lenMatch := reItemLength.FindSubmatch(item)
		if len(lenMatch) < 3 {
			continue
		}
		lenStr := string(lenMatch[1])
		if lenStr == "" {
			lenStr = string(lenMatch[2])
		}
		if v, err := strconv.ParseInt(lenStr, 10, 64); err == nil && v > 0 {
			foundIdx = idx
			motionLen = v
			break
		}
	}
	if foundIdx >= 0 {
		tailFromEOF := motionLen
		if padMatch := reItemPadding.FindSubmatch(items[foundIdx]); len(padMatch) >= 3 {
			ps := string(padMatch[1])
			if ps == "" {
				ps = string(padMatch[2])
			}
			if pv, err := strconv.ParseInt(ps, 10, 64); err == nil && pv > 0 {
				tailFromEOF += pv
			}
		}
		for _, trailingItem := range items[foundIdx+1:] {
			if lm := reItemLength.FindSubmatch(trailingItem); len(lm) >= 3 {
				ls := string(lm[1])
				if ls == "" {
					ls = string(lm[2])
				}
				if lv, err := strconv.ParseInt(ls, 10, 64); err == nil && lv > 0 {
					tailFromEOF += lv
				}
			}
			if pm := reItemPadding.FindSubmatch(trailingItem); len(pm) >= 3 {
				ps := string(pm[1])
				if ps == "" {
					ps = string(pm[2])
				}
				if pv, err := strconv.ParseInt(ps, 10, 64); err == nil && pv > 0 {
					tailFromEOF += pv
				}
			}
		}
		return tailFromEOF
	}

	if m := reMicroVideoOffset.FindSubmatch(region); len(m) >= 3 {
		s := string(m[1])
		if s == "" {
			s = string(m[2])
		}
		if v, err := strconv.ParseInt(s, 10, 64); err == nil && v > 0 {
			return v
		}
	}
	return 0
}

func hasISOBMFFHeaderAt(r io.ReaderAt, offset int64) bool {
	if offset < 0 {
		return false
	}
	var hdr [12]byte
	if _, err := r.ReadAt(hdr[:], offset); err != nil {
		return false
	}
	boxSize := binary.BigEndian.Uint32(hdr[0:4])
	return boxSize >= 16 && boxSize <= 4096 && string(hdr[4:8]) == "ftyp"
}

type isoBox struct {
	offset     int
	headerSize int
	size       int
	typ        string
}

func parseISOBoxes(buf []byte) ([]isoBox, bool) {
	var boxes []isoBox
	pos := 0
	for pos < len(buf) {
		if pos+8 > len(buf) {
			return nil, false
		}
		sz32 := binary.BigEndian.Uint32(buf[pos : pos+4])
		typ := string(buf[pos+4 : pos+8])
		if !isPlausibleFourCC(typ) {
			return nil, false
		}
		hdrSz := 8
		var boxSz int
		switch sz32 {
		case 1:
			if pos+16 > len(buf) {
				return nil, false
			}
			u64 := binary.BigEndian.Uint64(buf[pos+8 : pos+16])
			if u64 < 16 || u64 > uint64(len(buf)-pos) {
				return nil, false
			}
			hdrSz = 16
			boxSz = int(u64)
		case 0:
			boxSz = len(buf) - pos
		default:
			if sz32 < 8 || int(sz32) > len(buf)-pos {
				return nil, false
			}
			boxSz = int(sz32)
		}
		boxes = append(boxes, isoBox{
			offset:     pos,
			headerSize: hdrSz,
			size:       boxSz,
			typ:        typ,
		})
		pos += boxSz
	}
	return boxes, len(boxes) > 0
}

// CleanQuickTimeMOVForMotionPhoto losslessly sanitizes an Apple QuickTime Live Photo `.mov` into a
// standard Android-compatible ISO BMFF MP4 stream without re-encoding or shifting `mdat` sample offsets:
//  1. Rewrites the top-level `ftyp` box to standard MP4 brands (`major_brand = "mp42"`, `minor_version = 0`,
//     `compatible_brands = ["mp42", "isom", "mp41"]`), adjusting `stco`/`co64` chunk offsets only if `ftyp` size changes;
//     when kept equal-length or padded, `mdat` stays byte-aligned.
//  2. Strips non-AV QuickTime auxiliary tracks (`mett`, `tmcd`, `meta`, `camm`, etc.) and QuickTime `meta` boxes
//     inside `moov`, retaining only `"vide"` and `"soun"` tracks.
//  3. Replaces any bytes removed from `moov` (or top-level `meta` before `mdat`) with an exact-sized ISO BMFF `free`
//     padding box so every `mdat` payload byte remains at 100% its original file offset (`stco` / `co64` stay exact).
func CleanQuickTimeMOVForMotionPhoto(raw []byte) []byte {
	if len(raw) < 16 {
		return raw
	}
	topBoxes, ok := parseISOBoxes(raw)
	if !ok || len(topBoxes) == 0 || topBoxes[0].typ != "ftyp" || topBoxes[0].size < 16 {
		return raw
	}

	// Build standard 28-byte MP4 `ftyp` box: size(4) + "ftyp"(4) + "mp42"(4) + minor(4) + "mp42"(4) + "isom"(4) + "mp41"(4)
	var stdFtyp [28]byte
	binary.BigEndian.PutUint32(stdFtyp[0:4], 28)
	copy(stdFtyp[4:8], "ftyp")
	copy(stdFtyp[8:12], "mp42")
	binary.BigEndian.PutUint32(stdFtyp[12:16], 0)
	copy(stdFtyp[16:20], "mp42")
	copy(stdFtyp[20:24], "isom")
	copy(stdFtyp[24:28], "mp41")

	origFtyp := topBoxes[0]
	var newFtypSection []byte
	ftypDelta := 0

	switch {
	case origFtyp.size == 28:
		newFtypSection = stdFtyp[:]
	case origFtyp.size >= 36:
		// Keep exact original byte footprint: 28-byte standard MP4 ftyp + trailing `free` box of (origFtyp.size - 28) bytes (>= 8 bytes).
		padLen := origFtyp.size - 28
		newFtypSection = make([]byte, origFtyp.size)
		copy(newFtypSection[0:28], stdFtyp[:])
		binary.BigEndian.PutUint32(newFtypSection[28:32], uint32(padLen))
		copy(newFtypSection[32:36], "free")
	case origFtyp.size >= 16 && origFtyp.size%4 == 0:
		// For 16, 20, 24, or 32-byte ftyp boxes, rewrite in-place at the exact original byte length so mdat offset delta == 0!
		newFtypSection = make([]byte, origFtyp.size)
		binary.BigEndian.PutUint32(newFtypSection[0:4], uint32(origFtyp.size))
		copy(newFtypSection[4:8], "ftyp")
		copy(newFtypSection[8:12], "mp42")
		binary.BigEndian.PutUint32(newFtypSection[12:16], 0)
		brands := []string{"mp42", "isom", "mp41", "iso2"}
		bi := 0
		for off := 16; off+4 <= origFtyp.size; off += 4 {
			copy(newFtypSection[off:off+4], brands[bi%len(brands)])
			bi++
		}
	default:
		// Unusual non-4-byte-aligned ftyp: emit standard 28-byte ftyp and apply exact delta to all stco/co64 tables.
		newFtypSection = stdFtyp[:]
		ftypDelta = len(newFtypSection) - origFtyp.size
	}

	// Locate last `mdat` index so we know whether any box sits before `mdat`.
	lastMdatIdx := -1
	for i, b := range topBoxes {
		if b.typ == "mdat" {
			lastMdatIdx = i
		}
	}

	out := make([]byte, 0, len(raw)+32)
	out = append(out, newFtypSection...)

	for i := 1; i < len(topBoxes); i++ {
		tb := topBoxes[i]
		boxBytes := raw[tb.offset : tb.offset+tb.size]
		beforeMdat := i < lastMdatIdx

		switch tb.typ {
		case "meta":
			// Strip top-level QuickTime metadata box; preserve byte offset with `free` if positioned before `mdat`.
			if beforeMdat {
				if tb.size >= 8 {
					out = appendFreeBox(out, tb.size)
				} else {
					out = append(out, boxBytes...)
				}
			}
		case "moov":
			cleanedMoov := cleanMoovBox(boxBytes, tb.headerSize, ftypDelta, beforeMdat)
			out = append(out, cleanedMoov...)
		default:
			out = append(out, boxBytes...)
		}
	}
	return out
}

func appendFreeBox(dst []byte, size int) []byte {
	if size < 8 {
		return dst
	}
	start := len(dst)
	dst = append(dst, make([]byte, size)...)
	binary.BigEndian.PutUint32(dst[start:start+4], uint32(size))
	copy(dst[start+4:start+8], "free")
	return dst
}

func cleanMoovBox(moovBytes []byte, hdrSize int, chunkOffsetDelta int, preserveTotalLen bool) []byte {
	payload := moovBytes[hdrSize:]
	children, ok := parseISOBoxes(payload)
	if !ok {
		return moovBytes
	}

	keptChildren := make([][]byte, 0, len(children))
	removedBytes := 0

	for _, ch := range children {
		chRaw := payload[ch.offset : ch.offset+ch.size]
		switch ch.typ {
		case "trak":
			handler := extractTrakHandlerSubtype(chRaw, ch.headerSize)
			if handler != "vide" && handler != "soun" {
				removedBytes += ch.size
				continue
			}
			trakCopy := append([]byte(nil), chRaw...)
			if chunkOffsetDelta != 0 {
				if !shiftTrakChunkOffsets(trakCopy, ch.headerSize, chunkOffsetDelta) {
					return moovBytes
				}
			}
			keptChildren = append(keptChildren, trakCopy)
		case "meta":
			// Drop QuickTime `moov/meta` keys (`com.apple.quicktime.content.identifier` etc.) that confuse strict Android galleries
			removedBytes += ch.size
		default:
			keptChildren = append(keptChildren, chRaw)
		}
	}

	if preserveTotalLen && removedBytes > 0 && removedBytes < 8 {
		return moovBytes
	}

	bodyLen := 0
	for _, kc := range keptChildren {
		bodyLen += len(kc)
	}
	newMoovLen := 8 + bodyLen

	totalOutLen := newMoovLen
	trailingFree := 0
	if preserveTotalLen && removedBytes >= 8 {
		trailingFree = len(moovBytes) - newMoovLen
		if trailingFree < 8 {
			return moovBytes
		}
		totalOutLen = len(moovBytes)
	}

	res := make([]byte, 0, totalOutLen)
	var hdr [8]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(newMoovLen))
	copy(hdr[4:8], "moov")
	res = append(res, hdr[:]...)
	for _, kc := range keptChildren {
		res = append(res, kc...)
	}
	if trailingFree >= 8 {
		res = appendFreeBox(res, trailingFree)
	}
	return res
}

// extractTrakHandlerSubtype inspects `trak -> mdia -> hdlr` and returns the 4-byte handler_type
// (`"vide"`, `"soun"`, `"mett"`, `"tmcd"`, `"meta"`, `"camm"`, etc.).
func extractTrakHandlerSubtype(trakBytes []byte, trakHdrSize int) string {
	trakChildren, ok := parseISOBoxes(trakBytes[trakHdrSize:])
	if !ok {
		return ""
	}
	for _, tc := range trakChildren {
		if tc.typ != "mdia" {
			continue
		}
		mdiaPayload := trakBytes[trakHdrSize+tc.offset+tc.headerSize : trakHdrSize+tc.offset+tc.size]
		mdiaChildren, ok := parseISOBoxes(mdiaPayload)
		if !ok {
			return ""
		}
		for _, mc := range mdiaChildren {
			if mc.typ != "hdlr" {
				continue
			}
			hdlrPayload := mdiaPayload[mc.offset+mc.headerSize : mc.offset+mc.size]
			// ISO 14496-12 / QuickTime `hdlr` FullBox payload:
			// [0..3]: version(1) + flags(3)
			// [4..7]: pre_defined / component_type ("mhlr" or 0x00000000)
			// [8..11]: handler_type / component_subtype ("vide", "soun", "mett", "tmcd", ...)
			if len(hdlrPayload) >= 12 {
				return string(hdlrPayload[8:12])
			}
		}
	}
	return ""
}

// shiftTrakChunkOffsets updates `stco` (32-bit) and `co64` (64-bit) sample table chunk offsets in-place
// inside `trak -> mdia -> minf -> stbl` when `ftyp` length changes before `mdat`.
func shiftTrakChunkOffsets(boxPayload []byte, hdrSize int, delta int) bool {
	children, ok := parseISOBoxes(boxPayload[hdrSize:])
	if !ok {
		return false
	}
	base := hdrSize
	for _, ch := range children {
		chSlice := boxPayload[base+ch.offset : base+ch.offset+ch.size]
		switch ch.typ {
		case "mdia", "minf", "stbl":
			if !shiftTrakChunkOffsets(chSlice, ch.headerSize, delta) {
				return false
			}
		case "stco":
			p := chSlice[ch.headerSize:]
			if len(p) < 8 {
				return false
			}
			count := int(binary.BigEndian.Uint32(p[4:8]))
			if 8+count*4 > len(p) {
				return false
			}
			for i := 0; i < count; i++ {
				off := 8 + i*4
				cur := int64(binary.BigEndian.Uint32(p[off : off+4]))
				next := cur + int64(delta)
				if next < 0 || next > 0xFFFFFFFF {
					return false
				}
				binary.BigEndian.PutUint32(p[off:off+4], uint32(next))
			}
		case "co64":
			p := chSlice[ch.headerSize:]
			if len(p) < 8 {
				return false
			}
			count := int(binary.BigEndian.Uint32(p[4:8]))
			if 8+count*8 > len(p) {
				return false
			}
			for i := 0; i < count; i++ {
				off := 8 + i*8
				cur := int64(binary.BigEndian.Uint64(p[off : off+8]))
				next := cur + int64(delta)
				if next < 0 {
					return false
				}
				binary.BigEndian.PutUint64(p[off:off+8], uint64(next))
			}
		}
	}
	return true
}

// SplitMotionPhotoToTempFile extracts the embedded MP4 video from a Motion Photo file into dstVideoPath
// so iOS `PHAssetCreationRequest` or macOS Photos can import the still + paired video as a native Live Photo.
func SplitMotionPhotoToTempFile(motionPhotoPath, dstVideoPath string) (string, bool) {
	f, err := os.Open(motionPhotoPath)
	if err != nil {
		return "", false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	off, sz, ok := ExtractMotionPhotoVideo(f, st.Size())
	if !ok {
		return "", false
	}
	if dstVideoPath == "" {
		ext := filepath.Ext(motionPhotoPath)
		dstVideoPath = strings.TrimSuffix(motionPhotoPath, ext) + ".paired.mp4"
	}
	out, err := os.OpenFile(dstVideoPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", false
	}
	_, cerr := io.Copy(out, io.NewSectionReader(f, off, sz))
	closeErr := out.Close()
	if cerr != nil || closeErr != nil {
		_ = os.Remove(dstVideoPath)
		return "", false
	}
	return dstVideoPath, true
}

// stripPrimaryXMPFromJPEG removes any pre-existing standard XMP APP1 (`http://ns.adobe.com/xap/1.0/\x00`)
// segment from a JPEG byte stream while keeping SOI (`FF D8`), EXIF APP1, ICC APP2, GainMap MPF, and scan data
// untouched, ensuring the composed Motion Photo contains a single valid primary XMP directory.
func stripPrimaryXMPFromJPEG(jpegBytes []byte) []byte {
	if len(jpegBytes) < 4 || jpegBytes[0] != 0xFF || jpegBytes[1] != 0xD8 {
		return jpegBytes
	}
	const xmpSig = "http://ns.adobe.com/xap/1.0/\x00"
	var out []byte
	pos := 2
	copiedUpTo := 0
	for pos+4 <= len(jpegBytes) {
		if jpegBytes[pos] != 0xFF {
			break
		}
		marker := jpegBytes[pos+1]
		if marker == 0xFF {
			pos++
			continue
		}
		// SOS (Start of Scan) or EOI: entropy-coded image stream begins; stop marker scanning.
		if marker == 0xDA || marker == 0xD9 {
			break
		}
		// Standalone markers without length
		if marker == 0xD8 || (marker >= 0xD0 && marker <= 0xD7) || marker == 0x01 {
			pos += 2
			continue
		}
		segLen := int(binary.BigEndian.Uint16(jpegBytes[pos+2 : pos+4]))
		if segLen < 2 || pos+2+segLen > len(jpegBytes) {
			break
		}
		segEnd := pos + 2 + segLen
		if marker == 0xE1 && segLen >= 2+len(xmpSig) && string(jpegBytes[pos+4:pos+4+len(xmpSig)]) == xmpSig {
			if out == nil {
				out = make([]byte, 0, len(jpegBytes))
			}
			out = append(out, jpegBytes[copiedUpTo:pos]...)
			copiedUpTo = segEnd
		}
		pos = segEnd
	}
	if out == nil {
		return jpegBytes
	}
	out = append(out, jpegBytes[copiedUpTo:]...)
	return out
}

// RewriteHEV1ToHVC1InPlace rewrites any ISO BMFF `hev1` video sample entry FourCC inside
// `moov -> trak -> mdia -> minf -> stbl -> stsd` to `hvc1` when an `hvcC` configuration box is present.
// Many Android cameras (Samsung, Xiaomi, OPPO, vivo) tag Motion Photo HEVC clips as `hev1`, whereas
// Apple AVFoundation / PhotoKit Live Photo validation requires `hvc1`. Rewriting the 4-byte sample entry
// tag preserves exact box sizes and `mdat` chunk offsets without re-encoding.
func RewriteHEV1ToHVC1InPlace(mp4 []byte) []byte {
	top, ok := parseISOBoxes(mp4)
	if !ok {
		return mp4
	}
	out := append([]byte(nil), mp4...)
	for _, b := range top {
		if b.typ == "moov" {
			rewriteHEV1Walk(out[b.offset:b.offset+b.size], b.headerSize)
		}
	}
	return out
}

func rewriteHEV1Walk(box []byte, hdrSize int) {
	children, ok := parseISOBoxes(box[hdrSize:])
	if !ok {
		return
	}
	base := hdrSize
	for _, ch := range children {
		slice := box[base+ch.offset : base+ch.offset+ch.size]
		switch ch.typ {
		case "trak", "mdia", "minf", "stbl":
			rewriteHEV1Walk(slice, ch.headerSize)
		case "stsd":
			// FullBox: 4B version/flags + 4B entry_count = 8 bytes before sample entries
			if ch.headerSize+8 >= len(slice) {
				continue
			}
			entries, ok := parseISOBoxes(slice[ch.headerSize+8:])
			if !ok {
				continue
			}
			ebase := ch.headerSize + 8
			for _, ent := range entries {
				if ent.typ != "hev1" || ent.headerSize != 8 || ent.size < 86 {
					continue
				}
				entSlice := slice[ebase+ent.offset : ebase+ent.offset+ent.size]
				// VisualSampleEntry has a 78-byte fixed payload after its 8-byte box header (total 86 bytes)
				if bytes.Contains(entSlice[86:], []byte("hvcC")) {
					copy(entSlice[4:8], "hvc1")
				}
			}
		}
	}
}

// InjectQuickTimeStillImageTimeTrack losslessly appends Apple's mandatory Live Photo timed metadata track
// (`mdta/com.apple.quicktime.still-image-time`, `SInt8 = 0` at `t = 0`) to a QuickTime `.mov` container
// when absent, eliminating PhotoKit Live Photo pairing error 3302 on remuxed Android Motion Photo videos.
func InjectQuickTimeStillImageTimeTrack(mov []byte) ([]byte, bool) {
	if len(mov) < 32 {
		return nil, false
	}
	if bytes.Contains(mov, []byte("com.apple.quicktime.still-image-time")) {
		return mov, true
	}
	top, ok := parseISOBoxes(mov)
	if !ok {
		return nil, false
	}
	moovIdx := -1
	for i, b := range top {
		if b.typ == "moov" && b.headerSize == 8 {
			moovIdx = i
			break
		}
	}
	if moovIdx < 0 {
		return nil, false
	}
	moovBox := top[moovIdx]
	moovPayload := mov[moovBox.offset+8 : moovBox.offset+moovBox.size]
	moovChildren, ok := parseISOBoxes(moovPayload)
	if !ok {
		return nil, false
	}

	var maxTrackID uint32 = 1
	for _, ch := range moovChildren {
		chRaw := moovPayload[ch.offset : ch.offset+ch.size]
		switch ch.typ {
		case "mvhd":
			p := chRaw[ch.headerSize:]
			if len(p) >= 100 && p[0] == 0 {
				if nxt := binary.BigEndian.Uint32(p[96:100]); nxt > maxTrackID {
					maxTrackID = nxt - 1
				}
			} else if len(p) >= 112 && p[0] == 1 {
				if nxt := binary.BigEndian.Uint32(p[108:112]); nxt > maxTrackID {
					maxTrackID = nxt - 1
				}
			}
		case "trak":
			tChildren, tok := parseISOBoxes(chRaw[ch.headerSize:])
			if !tok {
				continue
			}
			for _, tc := range tChildren {
				if tc.typ == "tkhd" {
					tp := chRaw[ch.headerSize+tc.offset+tc.headerSize : ch.headerSize+tc.offset+tc.size]
					if len(tp) >= 16 && tp[0] == 0 {
						if tid := binary.BigEndian.Uint32(tp[12:16]); tid > maxTrackID {
							maxTrackID = tid
						}
					} else if len(tp) >= 24 && tp[0] == 1 {
						if tid := binary.BigEndian.Uint32(tp[20:24]); tid > maxTrackID {
							maxTrackID = tid
						}
					}
				}
			}
		}
	}
	newTrackID := maxTrackID + 1

	// Build a placeholder still-image-time `trak` first to know its exact byte size (572 bytes for 32-bit stco).
	placeholderTrak := buildStillImageTimeTrak(newTrackID, 0)
	trakDelta := len(placeholderTrak)

	// Any existing `mdat` positioned AFTER `moov` shifts forward by `trakDelta` bytes when `moov` grows.
	hasMdatAfterMoov := false
	for i := moovIdx + 1; i < len(top); i++ {
		if top[i].typ == "mdat" {
			hasMdatAfterMoov = true
			break
		}
	}

	// Trailing 17-byte `mdat` box carrying the 9-byte boxed timed-metadata sample `[00 00 00 09][00 00 00 01][00]`.
	trailingMdat := []byte{
		0x00, 0x00, 0x00, 0x11, 'm', 'd', 'a', 't',
		0x00, 0x00, 0x00, 0x09, 0x00, 0x00, 0x00, 0x01, 0x00,
	}
	finalBeforeTrailingMdat := len(mov) + trakDelta
	sampleOffset := int64(finalBeforeTrailingMdat + 8)
	if sampleOffset > 0x7FFFFFFF {
		return nil, false
	}
	finalTrak := buildStillImageTimeTrak(newTrackID, uint32(sampleOffset))

	// Rebuild `moov` with updated `mvhd.next_track_ID`, shifted `stco/co64` (if `moov` precedes `mdat`), and `finalTrak`.
	updatedChildren := make([][]byte, 0, len(moovChildren)+1)
	for _, ch := range moovChildren {
		chCopy := append([]byte(nil), moovPayload[ch.offset:ch.offset+ch.size]...)
		if ch.typ == "mvhd" {
			p := chCopy[ch.headerSize:]
			if len(p) >= 100 && p[0] == 0 {
				binary.BigEndian.PutUint32(p[96:100], newTrackID+1)
			} else if len(p) >= 112 && p[0] == 1 {
				binary.BigEndian.PutUint32(p[108:112], newTrackID+1)
			}
		} else if ch.typ == "trak" && hasMdatAfterMoov {
			if !shiftTrakChunkOffsets(chCopy, ch.headerSize, trakDelta) {
				return nil, false
			}
		}
		updatedChildren = append(updatedChildren, chCopy)
	}
	updatedChildren = append(updatedChildren, finalTrak)

	newMoovSize := 8
	for _, c := range updatedChildren {
		newMoovSize += len(c)
	}
	out := make([]byte, 0, finalBeforeTrailingMdat+len(trailingMdat))
	out = append(out, mov[:moovBox.offset]...)
	var moovHdr [8]byte
	binary.BigEndian.PutUint32(moovHdr[0:4], uint32(newMoovSize))
	copy(moovHdr[4:8], "moov")
	out = append(out, moovHdr[:]...)
	for _, c := range updatedChildren {
		out = append(out, c...)
	}
	out = append(out, mov[moovBox.offset+moovBox.size:]...)
	out = append(out, trailingMdat...)
	return out, true
}

func makeISOBox(typ string, payload ...[]byte) []byte {
	sz := 8
	for _, p := range payload {
		sz += len(p)
	}
	b := make([]byte, 8, sz)
	binary.BigEndian.PutUint32(b[0:4], uint32(sz))
	copy(b[4:8], typ)
	for _, p := range payload {
		b = append(b, p...)
	}
	return b
}

// buildStillImageTimeTrak constructs the exact QuickTime `mebx` timed metadata `trak`
// emitted by Apple CoreMedia / AVAssetWriter for `mdta/com.apple.quicktime.still-image-time` (`SInt8`).
func buildStillImageTimeTrak(trackID uint32, sampleChunkOffset uint32) []byte {
	var tkhdPayload [84]byte
	tkhdPayload[3] = 0x0f // enabled | inMovie | inPreview | inPoster
	binary.BigEndian.PutUint32(tkhdPayload[12:16], trackID)
	binary.BigEndian.PutUint32(tkhdPayload[20:24], 1) // duration = 1 tick
	binary.BigEndian.PutUint32(tkhdPayload[36:40], 0x00010000)
	binary.BigEndian.PutUint32(tkhdPayload[52:56], 0x00010000)
	binary.BigEndian.PutUint32(tkhdPayload[68:72], 0x40000000)
	tkhd := makeISOBox("tkhd", tkhdPayload[:])

	elstPayload := []byte{
		0x00, 0x00, 0x00, 0x00, // version/flags
		0x00, 0x00, 0x00, 0x01, // entry_count = 1
		0x00, 0x00, 0x00, 0x01, // segment_duration = 1
		0x00, 0x00, 0x00, 0x00, // media_time = 0
		0x00, 0x01, 0x00, 0x00, // media_rate = 1.0
	}
	edts := makeISOBox("edts", makeISOBox("elst", elstPayload))

	var mdhdPayload [24]byte
	binary.BigEndian.PutUint32(mdhdPayload[12:16], 600) // timescale = 600
	binary.BigEndian.PutUint32(mdhdPayload[16:20], 1)   // duration = 1
	binary.BigEndian.PutUint16(mdhdPayload[20:22], 0x55c4)
	mdhd := makeISOBox("mdhd", mdhdPayload[:])

	mhlrName := "\x13Core Media Metadata"
	mhlrPayload := make([]byte, 24+len(mhlrName))
	copy(mhlrPayload[4:8], "mhlr")
	copy(mhlrPayload[8:12], "meta")
	copy(mhlrPayload[12:16], "appl")
	copy(mhlrPayload[24:], mhlrName)
	hdlrMedia := makeISOBox("hdlr", mhlrPayload)

	gminPayload := []byte{
		0x00, 0x00, 0x00, 0x00,
		0x00, 0x40,
		0x80, 0x00, 0x80, 0x00, 0x80, 0x00,
		0x00, 0x00, 0x00, 0x00,
	}
	gmhd := makeISOBox("gmhd", makeISOBox("gmin", gminPayload))

	dhlrName := "\x17Core Media Data Handler"
	dhlrPayload := make([]byte, 24+len(dhlrName))
	copy(dhlrPayload[4:8], "dhlr")
	copy(dhlrPayload[8:12], "alis")
	copy(dhlrPayload[12:16], "appl")
	copy(dhlrPayload[24:], dhlrName)
	hdlrData := makeISOBox("hdlr", dhlrPayload)

	alisBox := makeISOBox("alis", []byte{0x00, 0x00, 0x00, 0x01})
	drefPayload := make([]byte, 8, 8+len(alisBox))
	binary.BigEndian.PutUint32(drefPayload[4:8], 1)
	drefPayload = append(drefPayload, alisBox...)
	dinf := makeISOBox("dinf", makeISOBox("dref", drefPayload))

	keyd := makeISOBox("keyd", []byte("mdtacom.apple.quicktime.still-image-time"))
	dtyp := makeISOBox("dtyp", []byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x41}) // SInt8 (65)
	keyEntryLen := 8 + len(keyd) + len(dtyp)
	keyEntry := make([]byte, 8, keyEntryLen)
	binary.BigEndian.PutUint32(keyEntry[0:4], uint32(keyEntryLen))
	binary.BigEndian.PutUint32(keyEntry[4:8], 1) // local_key_id = 1
	keyEntry = append(keyEntry, keyd...)
	keyEntry = append(keyEntry, dtyp...)
	keysBox := makeISOBox("keys", keyEntry)

	mebxPayload := make([]byte, 8, 8+len(keysBox))
	binary.BigEndian.PutUint16(mebxPayload[6:8], 1) // data_reference_index = 1
	mebxPayload = append(mebxPayload, keysBox...)
	mebx := makeISOBox("mebx", mebxPayload)

	stsdPayload := make([]byte, 8, 8+len(mebx))
	binary.BigEndian.PutUint32(stsdPayload[4:8], 1)
	stsdPayload = append(stsdPayload, mebx...)
	stsd := makeISOBox("stsd", stsdPayload)

	stts := makeISOBox("stts", []byte{
		0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x01,
		0x00, 0x00, 0x00, 0x01,
		0x00, 0x00, 0x00, 0x01,
	})
	stsc := makeISOBox("stsc", []byte{
		0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x01,
		0x00, 0x00, 0x00, 0x01,
		0x00, 0x00, 0x00, 0x01,
		0x00, 0x00, 0x00, 0x01,
	})
	stsz := makeISOBox("stsz", []byte{
		0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x09, // constant sample_size = 9 bytes
		0x00, 0x00, 0x00, 0x01, // sample_count = 1
	})
	var stcoPayload [12]byte
	binary.BigEndian.PutUint32(stcoPayload[4:8], 1)
	binary.BigEndian.PutUint32(stcoPayload[8:12], sampleChunkOffset)
	stco := makeISOBox("stco", stcoPayload[:])

	stbl := makeISOBox("stbl", stsd, stts, stsc, stsz, stco)
	minf := makeISOBox("minf", gmhd, hdlrData, dinf, stbl)
	mdia := makeISOBox("mdia", mdhd, hdlrMedia, minf)
	return makeISOBox("trak", tkhd, edts, mdia)
}

// ComposeGoogleMotionPhotoJPEG losslessly muxes a JPEG still image and a short MP4/MOV Live Photo clip
// into a single Google/Samsung/Android-standard Motion Photo JPEG (`GCamera:MicroVideo="1"` + `Container:Directory` XMP
// injected as the sole primary XMP APP1 right after SOI `FF D8`, plus a Samsung SEF `MotionPhoto_Data` prefix
// immediately preceding the sanitized MP4 `ftyp` at EOF so Google Photos, Xiaomi, OPPO, vivo, AND Samsung Gallery play it).
func ComposeGoogleMotionPhotoJPEG(jpegBytes, videoBytes []byte, videoMIME string) ([]byte, bool) {
	if len(jpegBytes) < 4 || jpegBytes[0] != 0xFF || jpegBytes[1] != 0xD8 || len(videoBytes) < 32 {
		return nil, false
	}
	cleanJPEG := stripPrimaryXMPFromJPEG(jpegBytes)
	cleanedVideo := CleanQuickTimeMOVForMotionPhoto(videoBytes)
	_ = videoMIME
	normMIME := "video/mp4"

	// Samsung SEF v1.07 `MotionPhoto_Data` item header (24 bytes LE) sits right after JPEG EOI (FF D9)
	// and right before MP4 `ftyp`, paired with a 32-byte `SEFH..SEFT` directory trailer after `mdat`.
	// Advertising `Item:Padding="24"` on Primary, `Item:Padding="32"` on MotionPhoto, and
	// `GCamera:MicroVideoOffset = len(cleanedVideo) + 32` ensures `EOF - MicroVideoOffset` and
	// `Container:Directory` both land on byte 0 of `ftyp` while Samsung Gallery parses `SEFT` -> `SEFH` -> `MotionPhoto_Data`.
	var sefPrefix [24]byte
	binary.LittleEndian.PutUint16(sefPrefix[0:2], 0x0000) // sub_data = 0
	binary.LittleEndian.PutUint16(sefPrefix[2:4], 0x0a30) // data_type = 0x0A30 (MotionPhoto_Data)
	binary.LittleEndian.PutUint32(sefPrefix[4:8], 16)     // key_length = 16
	copy(sefPrefix[8:24], "MotionPhoto_Data")

	sefItemSpan := uint32(len(sefPrefix) + len(cleanedVideo))
	var sefTrailer [32]byte
	copy(sefTrailer[0:4], "SEFH")
	binary.LittleEndian.PutUint32(sefTrailer[4:8], 107)          // SEF version 1.07
	binary.LittleEndian.PutUint32(sefTrailer[8:12], 1)           // 1 directory entry
	binary.LittleEndian.PutUint16(sefTrailer[12:14], 0x0000)     // entry.sub_data = 0
	binary.LittleEndian.PutUint16(sefTrailer[14:16], 0x0a30)     // entry.data_type = 0x0A30
	binary.LittleEndian.PutUint32(sefTrailer[16:20], sefItemSpan) // backwards offset from SEFH to MotionPhoto_Data item
	binary.LittleEndian.PutUint32(sefTrailer[20:24], sefItemSpan) // total byte length of MotionPhoto_Data item
	binary.LittleEndian.PutUint32(sefTrailer[24:28], 24)         // distance backwards from seh_len to SEFH
	copy(sefTrailer[28:32], "SEFT")

	microVideoOffset := len(cleanedVideo) + len(sefTrailer)
	xmpXML := fmt.Sprintf(
		`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">`+
			`<rdf:Description rdf:about="" xmlns:GCamera="http://ns.google.com/photos/1.0/camera/" `+
			`xmlns:Container="http://ns.google.com/photos/1.0/container/" `+
			`xmlns:Item="http://ns.google.com/photos/1.0/container/item/" `+
			`GCamera:MotionPhoto="1" GCamera:MotionPhotoVersion="1" GCamera:MotionPhotoPresentationTimestampUs="-1" `+
			`GCamera:MicroVideo="1" GCamera:MicroVideoVersion="1" GCamera:MicroVideoOffset="%d" GCamera:MicroVideoPresentationTimestampUs="-1">`+
			`<Container:Directory><rdf:Seq>`+
			`<rdf:li rdf:parseType="Resource"><Container:Item Item:Mime="image/jpeg" Item:Semantic="Primary" Item:Length="0" Item:Padding="%d"/></rdf:li>`+
			`<rdf:li rdf:parseType="Resource"><Container:Item Item:Mime="%s" Item:Semantic="MotionPhoto" Item:Length="%d" Item:Padding="%d"/></rdf:li>`+
			`</rdf:Seq></Container:Directory></rdf:Description></rdf:RDF></x:xmpmeta>`,
		microVideoOffset, len(sefPrefix), normMIME, len(cleanedVideo), len(sefTrailer),
	)
	const xmpHeader = "http://ns.adobe.com/xap/1.0/\x00"
	app1PayloadLen := len(xmpHeader) + len(xmpXML)
	if app1PayloadLen+2 > 65535 {
		return nil, false
	}
	segLen := uint16(app1PayloadLen + 2)

	out := make([]byte, 0, len(cleanJPEG)+4+app1PayloadLen+len(sefPrefix)+len(cleanedVideo)+len(sefTrailer))
	out = append(out, 0xFF, 0xD8, 0xFF, 0xE1, byte(segLen>>8), byte(segLen))
	out = append(out, xmpHeader...)
	out = append(out, xmpXML...)
	out = append(out, cleanJPEG[2:]...)
	out = append(out, sefPrefix[:]...)
	out = append(out, cleanedVideo...)
	out = append(out, sefTrailer[:]...)
	return out, true
}

// Explicit camera burst filename markers only (never matches ordinary sequential camera shots like DSC_0001..0005):
// - IMG_20261225_120001_BURST001.jpg / _BURST002_COVER.jpg
// - PXL_20261225_120001234.BURST-01.COVER.jpg
var reExplicitBurst = regexp.MustCompile(`(?i)^(.*?)[._-]BURST[_-]?(\d+)(?:[_.-]COVER)?$`)

// ClassifyMediaFiles inspects a mixed selection of photos, Live Photos (HEIC/JPG + sibling MOV/MP4, including vivo JPG+MP4),
// RAW+JPEG pairs, and explicit `_BURST` shots, annotating `GroupID` and `SubRole` metadata while strictly preserving
// every file's original relative path (`Name`) untouched (following LocalSend / KDE Connect / Blip flat path conventions).
func ClassifyMediaFiles(files []OutgoingFile, _ bool) []OutgoingFile {
	if len(files) <= 1 {
		return files
	}
	out := make([]OutgoingFile, len(files))
	copy(out, files)

	type stemGroup struct {
		imageIdx []int
		videoIdx []int
	}
	byDirStem := make(map[string]*stemGroup, len(out))
	burstGroups := make(map[string][]int)

	for i := range out {
		slash := strings.ReplaceAll(out[i].Name, `\`, "/")
		dir := path.Dir(slash)
		base := path.Base(slash)
		ext := path.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		key := strings.ToLower(dir + "/" + stem)

		g := byDirStem[key]
		if g == nil {
			g = &stemGroup{}
			byDirStem[key] = g
		}
		if IsImageOrRAWExtension(ext) {
			g.imageIdx = append(g.imageIdx, i)
		} else if IsVideoExtension(ext) {
			g.videoIdx = append(g.videoIdx, i)
		}

		if out[i].GroupID == "" && IsImageOrRAWExtension(ext) {
			if m := reExplicitBurst.FindStringSubmatch(stem); len(m) == 3 {
				bkey := strings.ToLower(dir + "/" + m[1])
				burstGroups[bkey] = append(burstGroups[bkey], i)
			}
		}
	}

	// 1. Pair Live Photos (still image/RAW + short companion <= 25 MiB .MOV/.MP4 sharing exact directory & stem, including vivo .jpg+.mp4)
	for key, g := range byDirStem {
		if len(g.imageIdx) > 0 && len(g.videoIdx) == 1 {
			vIdx := g.videoIdx[0]
			if out[vIdx].Size > 0 && out[vIdx].Size <= 25<<20 {
				gid := "live:" + ShortHashHex(key)
				for _, imgI := range g.imageIdx {
					if out[imgI].GroupID == "" {
						out[imgI].GroupID = gid
						out[imgI].SubRole = MediaRoleLiveStill
					}
				}
				if out[vIdx].GroupID == "" {
					out[vIdx].GroupID = gid
					out[vIdx].SubRole = MediaRoleLiveVideo
				}
			}
		}
	}

	// 2. Annotate explicit camera bursts (>= 2 frames with explicit `_BURST` marker) without altering `Name` or directory layout.
	for bkey, idxs := range burstGroups {
		if len(idxs) < 2 {
			continue
		}
		gid := "burst:" + ShortHashHex(bkey)
		for _, idx := range idxs {
			if out[idx].GroupID == "" {
				out[idx].GroupID = gid
				out[idx].SubRole = MediaRoleBurstFrame
			}
		}
	}

	return out
}

func ShortHashHex(s string) string {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], h)
	const hexDigits = "0123456789abcdef"
	var out [12]byte
	for i := 0; i < 6; i++ {
		out[i*2] = hexDigits[b[i]>>4]
		out[i*2+1] = hexDigits[b[i]&0x0f]
	}
	return string(out[:])
}

func IsRAWExtension(ext string) bool {
	switch strings.ToLower(ext) {
	case ".dng", ".raw", ".cr2", ".cr3", ".nef", ".nrw", ".arw", ".srf", ".sr2", ".orf", ".rw2", ".raf", ".pef", ".srw", ".3fr", ".iiq":
		return true
	}
	return false
}

func IsImageOrRAWExtension(ext string) bool {
	if IsRAWExtension(ext) {
		return true
	}
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".jpe", ".webp", ".gif", ".heic", ".heif", ".hif", ".avif", ".jxl", ".bmp", ".tif", ".tiff":
		return true
	}
	return false
}

func IsVideoExtension(ext string) bool {
	switch strings.ToLower(ext) {
	case ".mov", ".mp4", ".m4v", ".qt", ".webm", ".mkv", ".avi", ".3gp", ".3g2", ".mts", ".m2ts", ".ts":
		return true
	}
	return false
}
