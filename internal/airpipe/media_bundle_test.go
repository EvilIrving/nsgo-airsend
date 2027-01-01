package airpipe

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func buildFakeISOBMFFVideo(size int) []byte {
	if size < 64 {
		size = 64
	}
	b := make([]byte, size)
	// [0..23]: 24-byte 'ftyp' box header (`00 00 00 18 'f' 't' 'y' 'p' 'm' 'p' '4' '2' \0\0\0\0 'm' 'p' '4' '2' 'i' 's' 'o' 'm'`)
	binary.BigEndian.PutUint32(b[0:4], 24)
	copy(b[4:12], "ftypmp42")
	binary.BigEndian.PutUint32(b[12:16], 0)
	copy(b[16:20], "mp42")
	copy(b[20:24], "isom")
	binary.BigEndian.PutUint32(b[24:28], uint32(size-24))
	copy(b[28:32], "mdat")
	for i := 32; i < size; i++ {
		b[i] = byte((i*17 + 5) & 0xff)
	}
	return b
}

func buildTrakBox(handlerType string, chunkOffset uint32) []byte {
	// hdlr FullBox: version/flags(4) + pre_defined("mhlr", 4) + handler_type(4) + reserved(12) + name("Track\x00")
	hdlrPayload := make([]byte, 30)
	copy(hdlrPayload[4:8], "mhlr")
	copy(hdlrPayload[8:12], handlerType)
	copy(hdlrPayload[24:], "Track\x00")
	hdlr := makeISOBox("hdlr", hdlrPayload)

	// stco FullBox: version/flags(4) + entry_count(4, =1) + chunk_offset(4)
	var stcoPayload [12]byte
	binary.BigEndian.PutUint32(stcoPayload[4:8], 1)
	binary.BigEndian.PutUint32(stcoPayload[8:12], chunkOffset)
	stco := makeISOBox("stco", stcoPayload[:])

	stbl := makeISOBox("stbl", stco)
	minf := makeISOBox("minf", stbl)
	mdia := makeISOBox("mdia", append(hdlr, minf...))
	tkhd := makeISOBox("tkhd", make([]byte, 24))
	return makeISOBox("trak", append(tkhd, mdia...))
}

// buildAppleLivePhotoQuickTimeMOV constructs a realistic QuickTime `.mov` box tree:
// `ftyp` ("qt  ", 20 bytes) -> `moov` (mvhd + `vide` trak + `soun` trak + `mett` trak + `tmcd` trak + `meta`) -> `mdat`
func buildAppleLivePhotoQuickTimeMOV() (mov []byte, origMdatOffset int, origSampleOffset int, sampleBytes []byte) {
	// 20-byte Apple QuickTime ftyp: size=20, "ftyp", major="qt  ", minor=0x00000200, compat="qt  "
	ftypPayload := make([]byte, 12)
	copy(ftypPayload[0:4], "qt  ")
	binary.BigEndian.PutUint32(ftypPayload[4:8], 0x00000200)
	copy(ftypPayload[8:12], "qt  ")
	ftyp := makeISOBox("ftyp", ftypPayload) // 20 bytes

	mvhd := makeISOBox("mvhd", make([]byte, 32))
	qtMeta := makeISOBox("meta", []byte("com.apple.quicktime.live-photo.auto-metadata-payload"))

	// First build moov with placeholder chunk offset 0 to measure exact mdat offset
	videPlaceholder := buildTrakBox("vide", 0)
	sounPlaceholder := buildTrakBox("soun", 0)
	mettTrak := buildTrakBox("mett", 0)
	tmcdTrak := buildTrakBox("tmcd", 0)

	moovBodyLen := len(mvhd) + len(videPlaceholder) + len(sounPlaceholder) + len(mettTrak) + len(tmcdTrak) + len(qtMeta)
	origMdatOffset = len(ftyp) + (8 + moovBodyLen)
	origSampleOffset = origMdatOffset + 8

	videTrak := buildTrakBox("vide", uint32(origSampleOffset))
	sounTrak := buildTrakBox("soun", uint32(origSampleOffset+64))

	var moovPayload []byte
	moovPayload = append(moovPayload, mvhd...)
	moovPayload = append(moovPayload, videTrak...)
	moovPayload = append(moovPayload, sounTrak...)
	moovPayload = append(moovPayload, mettTrak...)
	moovPayload = append(moovPayload, tmcdTrak...)
	moovPayload = append(moovPayload, qtMeta...)
	moov := makeISOBox("moov", moovPayload)

	sampleBytes = bytes.Repeat([]byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x21}, 32) // 256B H.264/HEVC IDR slice fixture
	mdat := makeISOBox("mdat", sampleBytes)

	mov = make([]byte, 0, len(ftyp)+len(moov)+len(mdat))
	mov = append(mov, ftyp...)
	mov = append(mov, moov...)
	mov = append(mov, mdat...)
	return mov, origMdatOffset, origSampleOffset, sampleBytes
}

func buildFakeJPEG(size int) []byte {
	if size < 32 {
		size = 32
	}
	b := make([]byte, size)
	b[0], b[1] = 0xFF, 0xD8
	b[2], b[3] = 0xFF, 0xE0
	binary.BigEndian.PutUint16(b[4:6], 16)
	copy(b[6:11], "JFIF\x00")
	for i := 20; i < size-2; i++ {
		b[i] = byte((i*29 + 11) & 0xff)
	}
	b[size-2], b[size-1] = 0xFF, 0xD9
	return b
}

func injectJPEGXMP(jpegBytes []byte, xmpXML string) []byte {
	const xmpHeader = "http://ns.adobe.com/xap/1.0/\x00"
	app1Len := len(xmpHeader) + len(xmpXML) + 2
	out := make([]byte, 0, len(jpegBytes)+4+app1Len)
	out = append(out, 0xFF, 0xD8, 0xFF, 0xE1, byte(app1Len>>8), byte(app1Len))
	out = append(out, xmpHeader...)
	out = append(out, xmpXML...)
	out = append(out, jpegBytes[2:]...)
	return out
}

func TestCleanQuickTimeMOVForMotionPhotoPreservesMdatOffset(t *testing.T) {
	qtMOV, origMdatOff, origSampleOff, sampleBytes := buildAppleLivePhotoQuickTimeMOV()

	cleaned := CleanQuickTimeMOVForMotionPhoto(qtMOV)
	if len(cleaned) != len(qtMOV) {
		t.Fatalf("expected zero-shift equal byte length %d, got %d", len(qtMOV), len(cleaned))
	}

	topBoxes, ok := parseISOBoxes(cleaned)
	if !ok || len(topBoxes) < 3 {
		t.Fatalf("cleaned MP4 top-level ISO boxes invalid: ok=%v count=%d", ok, len(topBoxes))
	}

	// 1. Verify ftyp brand rewritten from "qt  " to "mp42" / "isom"
	ftyp := topBoxes[0]
	if ftyp.typ != "ftyp" {
		t.Fatalf("expected ftyp first box, got %q", ftyp.typ)
	}
	majorBrand := string(cleaned[ftyp.offset+8 : ftyp.offset+12])
	compatBrand := string(cleaned[ftyp.offset+16 : ftyp.offset+20])
	if majorBrand != "mp42" || (compatBrand != "mp42" && compatBrand != "isom") {
		t.Fatalf("expected mp42/isom brands, got major=%q compat=%q", majorBrand, compatBrand)
	}
	if bytes.Contains(cleaned[ftyp.offset:ftyp.offset+ftyp.size], []byte("qt  ")) {
		t.Fatal("cleaned ftyp still contains QuickTime 'qt  ' brand")
	}

	// 2. Verify moov retains vide & soun tracks, while mett, tmcd, and QuickTime meta were stripped
	var sawMoov, sawFree bool
	var cleanedMdatOff int
	var handlers []string
	var videStco uint32

	for _, b := range topBoxes {
		switch b.typ {
		case "moov":
			sawMoov = true
			children, ok := parseISOBoxes(cleaned[b.offset+b.headerSize : b.offset+b.size])
			if !ok {
				t.Fatal("failed to parse cleaned moov children")
			}
			for _, ch := range children {
				if ch.typ == "meta" {
					t.Fatal("expected QuickTime moov/meta box to be stripped")
				}
				if ch.typ == "trak" {
					trakSlice := cleaned[b.offset+b.headerSize+ch.offset : b.offset+b.headerSize+ch.offset+ch.size]
					h := extractTrakHandlerSubtype(trakSlice, ch.headerSize)
					handlers = append(handlers, h)
					if h == "vide" {
						// Read back stco chunk offset and verify it still points to exact H.264/HEVC IDR bytes!
						idx := bytes.Index(trakSlice, []byte("stco"))
						if idx < 0 {
							t.Fatal("missing stco in vide trak")
						}
						videStco = binary.BigEndian.Uint32(trakSlice[idx+12 : idx+16])
					}
				}
			}
		case "free":
			sawFree = true
		case "mdat":
			cleanedMdatOff = b.offset
		}
	}

	if !sawMoov || !sawFree {
		t.Fatalf("expected shrunk moov + compensating free padding box, sawMoov=%v sawFree=%v", sawMoov, sawFree)
	}
	if strings.Join(handlers, ",") != "vide,soun" {
		t.Fatalf("expected only vide,soun tracks to remain, got %v", handlers)
	}
	if cleanedMdatOff != origMdatOff {
		t.Fatalf("mdat start offset shifted! got %d, want exact %d", cleanedMdatOff, origMdatOff)
	}
	if int(videStco) != origSampleOff {
		t.Fatalf("vide stco chunk offset mismatch: got %d, want %d", videStco, origSampleOff)
	}
	if !bytes.Equal(cleaned[videStco:int(videStco)+len(sampleBytes)], sampleBytes) {
		t.Fatal("stco chunk offset no longer points to intact video sample payload")
	}

	// 3. Also test ComposeGoogleMotionPhotoJPEG end-to-end with Apple QuickTime .mov input
	still := buildFakeJPEG(24 << 10)
	muxed, ok := ComposeGoogleMotionPhotoJPEG(still, qtMOV, "video/quicktime")
	if !ok {
		t.Fatal("ComposeGoogleMotionPhotoJPEG failed on QuickTime MOV")
	}
	if !bytes.Contains(muxed[:2048], []byte(`Item:Mime="video/mp4"`)) {
		t.Fatal("expected ComposeGoogleMotionPhotoJPEG to normalize Item:Mime to video/mp4")
	}
	off, sz, ok := ExtractMotionPhotoVideo(bytes.NewReader(muxed), int64(len(muxed)))
	if !ok || !bytes.Equal(muxed[off:off+sz], cleaned) {
		t.Fatalf("extracted cleaned MP4 from composed Motion Photo mismatch: ok=%v off=%d sz=%d", ok, off, sz)
	}
}

func TestMotionPhotoMultiVendorFormats(t *testing.T) {
	still := buildFakeJPEG(32 << 10)
	video := buildFakeISOBMFFVideo(120 << 10)

	t.Run("Xiaomi_Camera_MicroVideoOffset_ChildElement", func(t *testing.T) {
		xmp := fmt.Sprintf(
			`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">`+
				`<rdf:Description xmlns:Camera="http://ns.xiaomi.com/photos/1.0/camera/">`+
				`<Camera:MicroVideo>1</Camera:MicroVideo><Camera:MicroVideoOffset>%d</Camera:MicroVideoOffset>`+
				`</rdf:Description></rdf:RDF></x:xmpmeta>`,
			len(video),
		)
		fileBytes := append(injectJPEGXMP(still, xmp), video...)
		off, sz, ok := ExtractMotionPhotoVideo(bytes.NewReader(fileBytes), int64(len(fileBytes)))
		if !ok || sz != int64(len(video)) || !bytes.Equal(fileBytes[off:off+sz], video) {
			t.Fatalf("Xiaomi Camera:MicroVideoOffset extraction failed: ok=%v off=%d sz=%d", ok, off, sz)
		}
	})

	t.Run("Android14_UltraHDR_ThreeItem_ContainerDirectory", func(t *testing.T) {
		gainMap := buildFakeJPEG(12 << 10)
		// Reverse attribute order + single quotes + Primary + GainMap + MotionPhoto 3-segment directory
		xmp := fmt.Sprintf(
			`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">`+
				`<rdf:Description xmlns:Container="http://ns.google.com/photos/1.0/container/" xmlns:Item="http://ns.google.com/photos/1.0/container/item/">`+
				`<Container:Directory><rdf:Seq>`+
				`<rdf:li rdf:parseType="Resource"><Container:Item Item:Semantic="Primary" Item:Mime="image/jpeg" Item:Length="0"/></rdf:li>`+
				`<rdf:li rdf:parseType="Resource"><Container:Item Item:Length='%d' Item:Mime='image/jpeg' Item:Semantic='GainMap'/></rdf:li>`+
				`<rdf:li rdf:parseType="Resource"><Container:Item Item:Length='%d' Item:Padding='0' Item:Mime='video/mp4' Item:Semantic='MotionPhoto'/></rdf:li>`+
				`</rdf:Seq></Container:Directory></rdf:Description></rdf:RDF></x:xmpmeta>`,
			len(gainMap), len(video),
		)
		var fileBytes []byte
		fileBytes = append(fileBytes, injectJPEGXMP(still, xmp)...)
		fileBytes = append(fileBytes, gainMap...)
		fileBytes = append(fileBytes, video...)

		off, sz, ok := ExtractMotionPhotoVideo(bytes.NewReader(fileBytes), int64(len(fileBytes)))
		if !ok || sz != int64(len(video)) || !bytes.Equal(fileBytes[off:off+sz], video) {
			t.Fatalf("Android 14 UltraHDR 3-item Container:Directory extraction failed: ok=%v off=%d sz=%d want=%d", ok, off, sz, len(video))
		}
	})

	t.Run("Samsung_SEF_MotionPhoto_Data", func(t *testing.T) {
		var sefPhoto []byte
		sefPhoto = append(sefPhoto, still...)
		sefPhoto = append(sefPhoto, []byte("SEF_BOX\x00MotionPhoto_Data")...)
		sefPhoto = append(sefPhoto, video...)
		off, sz, ok := ExtractMotionPhotoVideo(bytes.NewReader(sefPhoto), int64(len(sefPhoto)))
		if !ok || sz != int64(len(video)) || !bytes.Equal(sefPhoto[off:off+sz], video) {
			t.Fatalf("Samsung SEF MotionPhoto_Data extraction failed: ok=%v off=%d sz=%d", ok, off, sz)
		}
	})
}

func TestMotionPhotoRoundTripMuxAndExtract(t *testing.T) {
	still := buildFakeJPEG(48 << 10)
	video := buildFakeISOBMFFVideo(180 << 10)
	expectedCleanVideo := CleanQuickTimeMOVForMotionPhoto(video)

	// 1. Compose Google/Samsung-standard Motion Photo JPEG from iOS Live Photo JPEG + paired video
	muxed, ok := ComposeGoogleMotionPhotoJPEG(still, video, "video/quicktime")
	if !ok {
		t.Fatal("ComposeGoogleMotionPhotoJPEG failed")
	}
	if muxed[0] != 0xFF || muxed[1] != 0xD8 {
		t.Fatal("invalid JPEG SOI header")
	}

	// 2. Extract embedded trailing MP4/MOV video back out (Android Motion Photo -> iOS Live Photo path)
	off, sz, ok := ExtractMotionPhotoVideo(bytes.NewReader(muxed), int64(len(muxed)))
	if !ok {
		t.Fatal("ExtractMotionPhotoVideo failed to locate embedded video in muxed Motion Photo")
	}
	if sz != int64(len(expectedCleanVideo)) || !bytes.Equal(muxed[off:off+sz], expectedCleanVideo) {
		t.Fatalf("extracted Motion Photo video mismatch: off=%d sz=%d want=%d", off, sz, len(expectedCleanVideo))
	}

	// 3. Also verify Samsung SEF `MotionPhoto_Data` trailing box format without XMP MicroVideoOffset
	sefPhoto := append([]byte(nil), still...)
	sefPhoto = append(sefPhoto, []byte("SEF_HDR_MotionPhoto_Data")...)
	sefPhoto = append(sefPhoto, expectedCleanVideo...)
	sefOff, sefSz, sefOK := ExtractMotionPhotoVideo(bytes.NewReader(sefPhoto), int64(len(sefPhoto)))
	if !sefOK || sefSz != int64(len(expectedCleanVideo)) || !bytes.Equal(sefPhoto[sefOff:sefOff+sefSz], expectedCleanVideo) {
		t.Fatalf("Samsung SEF MotionPhoto_Data extraction failed: ok=%v off=%d sz=%d", sefOK, sefOff, sefSz)
	}

	// 4. Verify SplitMotionPhotoToTempFile writes clean standalone video file on disk
	dir := t.TempDir()
	mpPath := filepath.Join(dir, "MVIMG_20261225_01.jpg")
	if err := os.WriteFile(mpPath, muxed, 0o644); err != nil {
		t.Fatal(err)
	}
	outVid, ok := SplitMotionPhotoToTempFile(mpPath, "")
	if !ok {
		t.Fatal("SplitMotionPhotoToTempFile failed")
	}
	gotVid, err := os.ReadFile(outVid)
	if err != nil || !bytes.Equal(gotVid, expectedCleanVideo) {
		t.Fatalf("SplitMotionPhotoToTempFile content mismatch: err=%v len=%d", err, len(gotVid))
	}
}

func TestAirPipeV2Mixed300PhotosLivePhotosRAWAndBurstsEndToEnd(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	idA, err := LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu          sync.Mutex
		batchCount  int
		receivedAll []ReceivedFile
	)

	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return "iPhone-17-Pro" },
		Platform:     "iOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	dlB := filepath.Join(dirB, "dl")
	busB, err := StartBus(BusConfig{
		Identity:     idB,
		Alias:        func() string { return "MacBook-Pro" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return dlB },
		DisableRadar: true,
		OnBatchReceived: func(_ PeerInfo, rfs []ReceivedFile) {
			mu.Lock()
			batchCount++
			receivedAll = append(receivedAll, rfs...)
			mu.Unlock()
		},
		OnFileReceived: func(_ PeerInfo, rf ReceivedFile) {
			mu.Lock()
			receivedAll = append(receivedAll, rf)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && busA.PeerCount() == 0 {
		time.Sleep(5 * time.Millisecond)
	}

	// Build a realistic 300-file mixed camera roll selection:
	// - 215 HEIC/JPEG photos (~340 KiB each, >256 KiB SmallFileMaxBytes so they exercise FrameMediaBatch!)
	// - 5 sequential camera shots DSC_0001..0005.JPG (must NOT be misclassified as burst!)
	// - 25 Live Photo pairs = 50 files (24 iOS HEIC+MOV pairs + 1 vivo dual-file .jpg+.mp4 pair)
	// - 10 Apple ProRAW / Camera RAW files (.DNG / .CR3 / .ARW, ~512 KiB each)
	// - 20 explicit Burst shots across 2 camera bursts (IMG_20261225_120001_BURST001..010.JPG & PXL_20261225_093000.BURST-01..10.jpg)
	heicBlob := bytes.Repeat([]byte("HEIC-HDR-GAINMAP-"), 20000) // ~340 KiB
	movBlob := buildFakeISOBMFFVideo(420 << 10)                  // 420 KiB
	rawBlob := bytes.Repeat([]byte("DNG-PRORAW-14BIT"), 32768)   // 512 KiB
	jpgBlob := buildFakeJPEG(300 << 10)                          // 300 KiB

	var outgoing []OutgoingFile
	addMem := func(name string, body []byte) {
		b := body
		outgoing = append(outgoing, OutgoingFile{
			Name:    name,
			Size:    int64(len(b)),
			ModUnix: 1735080000,
			MIME:    GuessMIME(name),
			Open:    func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil },
		})
	}

	for i := 0; i < 215; i++ {
		ext := ".HEIC"
		if i%5 == 0 {
			ext = ".JPG"
		}
		addMem(fmt.Sprintf("IMG_%04d%s", 1000+i, ext), heicBlob)
	}
	for i := 1; i <= 5; i++ {
		addMem(fmt.Sprintf("DSC_%04d.JPG", i), jpgBlob)
	}
	for i := 0; i < 24; i++ {
		stem := fmt.Sprintf("IMG_%04d", 8000+i)
		addMem(stem+".HEIC", heicBlob)
		addMem(stem+".MOV", movBlob)
	}
	// vivo dual-file Live Photo pair (.jpg + .mp4)
	addMem("IMG_20261225_VIVO01.jpg", jpgBlob)
	addMem("IMG_20261225_VIVO01.mp4", movBlob)

	rawExts := []string{".DNG", ".CR3", ".ARW", ".NEF", ".RAF"}
	for i := 0; i < 10; i++ {
		addMem(fmt.Sprintf("RAW_%04d%s", 9000+i, rawExts[i%len(rawExts)]), rawBlob)
	}
	for i := 1; i <= 10; i++ {
		addMem(fmt.Sprintf("IMG_20261225_120001_BURST%03d.JPG", i), jpgBlob)
	}
	for i := 1; i <= 10; i++ {
		addMem(fmt.Sprintf("PXL_20261225_093000.BURST-%02d.jpg", i), jpgBlob)
	}

	if len(outgoing) != 300 {
		t.Fatalf("expected 300 mixed media items, built %d", len(outgoing))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	saved, err := busA.SendFilesAck(ctx, busB.NodeID(), outgoing, nil)
	if err != nil {
		t.Fatalf("SendFilesAck 300 mixed media files failed: %v", err)
	}
	if len(saved) != 300 {
		t.Fatalf("expected 300 saved files, got %d", len(saved))
	}

	mu.Lock()
	gotTotal := len(receivedAll)
	batches := batchCount
	snapshot := append([]ReceivedFile(nil), receivedAll...)
	mu.Unlock()

	if gotTotal != 300 {
		t.Fatalf("expected 300 received items on Mac, got %d", gotTotal)
	}
	if batches == 0 || batches > 20 {
		t.Fatalf("expected 300 ~340KB media files (~103 MB total) to coalesce into ~9-12 FrameMediaBatch packets, got %d batches", batches)
	}

	// Verify:
	// - Live Photo pairs (24 HEIC+MOV + 1 vivo JPG+MP4) preserved GroupID + SubRole
	// - Explicit _BURST frames keep flat original paths (never rewritten into Burst_<stem>/ subdirs!) while SubRole == MediaRoleBurstFrame
	// - Sequential camera shots DSC_0001..0005.JPG are NOT misclassified as MediaRoleBurstFrame
	// - RAW files preserved camera RAW MIME types
	liveStills, liveVids, burstFlat, dscCount, rawCount := 0, 0, 0, 0, 0
	for _, rf := range snapshot {
		if strings.HasPrefix(rf.Relative, "Burst_") || strings.Contains(rf.Relative, "/") {
			t.Fatalf("expected flat original path without Burst_<stem>/ subfolder rewrite, got Relative=%q Name=%q", rf.Relative, rf.Name)
		}
		if strings.HasPrefix(rf.Name, "DSC_000") {
			dscCount++
			if rf.SubRole == MediaRoleBurstFrame {
				t.Fatalf("ordinary sequential camera shot %q must not be misclassified as burst", rf.Name)
			}
		}
		switch rf.SubRole {
		case MediaRoleLiveStill:
			liveStills++
		case MediaRoleLiveVideo:
			liveVids++
		case MediaRoleBurstFrame:
			burstFlat++
		}
		if IsRAWExtension(filepath.Ext(rf.Name)) && strings.HasPrefix(rf.MIME, "image/x-") {
			rawCount++
		}
	}
	if liveStills != 25 || liveVids != 25 {
		t.Fatalf("expected 25 paired Live Photo stills & 25 videos, got stills=%d vids=%d", liveStills, liveVids)
	}
	if burstFlat != 20 {
		t.Fatalf("expected 20 explicit _BURST frames kept flat with MediaRoleBurstFrame metadata, got %d", burstFlat)
	}
	if dscCount != 5 {
		t.Fatalf("expected 5 DSC_0001..0005.JPG sequential shots, got %d", dscCount)
	}
	if rawCount != 10 {
		t.Fatalf("expected 10 RAW photos with camera RAW MIME types, got %d", rawCount)
	}
}

func TestAirPipeV2200MixedPhotosOverSimulatedWiFiRTT(t *testing.T) {
	// Compare transferring 200 x 350 KiB HEIC/Live Photo assets (70 MiB camera roll selection)
	// over a 4 ms Wi-Fi RTT link:
	// - Legacy V2 without CapMediaBatch (200 sequential 3-frame streams + 200 RTT handshakes)
	// - V2 with CapMediaBatch (coalesced 12 MiB FrameMediaBatch + 4-wide pipeline + zero-sleep timestamps)
	const count = 200
	const photoSize = 350 << 10 // 350 KiB (> 256 KiB SmallFileMaxBytes)
	const oneWay = 2 * time.Millisecond

	blob := bytes.Repeat([]byte("HEIC-PHOTO-350KB"), photoSize/16)
	files := make([]OutgoingFile, count)
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("IMG_%04d.HEIC", 3000+i)
		if i%6 == 5 {
			name = fmt.Sprintf("IMG_%04d.MOV", 3000+i-1)
		}
		files[i] = OutgoingFile{
			Name: name,
			Size: int64(len(blob)),
			MIME: GuessMIME(name),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(blob)), nil },
		}
	}

	measure := func(enableMediaBatch bool) time.Duration {
		dirA, dirB := t.TempDir(), t.TempDir()
		idA, _ := LoadIdentity(filepath.Join(dirA, "id"))
		idB, _ := LoadIdentity(filepath.Join(dirB, "id"))

		cfgA := BusConfig{
			Identity:     idA,
			Alias:        func() string { return "Phone-200" },
			Platform:     "iOS",
			Addr:         "127.0.0.1:0",
			ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
			DisableRadar: true,
		}
		cfgB := BusConfig{
			Identity:     idB,
			Alias:        func() string { return "Mac-200" },
			Platform:     "macOS",
			Addr:         "127.0.0.1:0",
			ReceiveDir:   func() string { return filepath.Join(dirB, "dl") },
			DisableRadar: true,
		}
		if !enableMediaBatch {
			noMediaCaps := CapSmallFile | CapResume | CapLargeChunk | CapSmallBatch
			cfgA.AdvertiseCaps = &noMediaCaps
			cfgB.AdvertiseCaps = &noMediaCaps
		}

		busA, err := StartBus(cfgA)
		if err != nil {
			t.Fatal(err)
		}
		defer busA.Stop()

		busB, err := StartBus(cfgB)
		if err != nil {
			t.Fatal(err)
		}
		defer busB.Stop()

		proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer proxyLn.Close()
		go func() {
			for {
				c1, err := proxyLn.Accept()
				if err != nil {
					return
				}
				c2, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", busB.Port()))
				if err != nil {
					_ = c1.Close()
					return
				}
				go pipeWithDelay(c1, c2, oneWay)
				go pipeWithDelay(c2, c1, oneWay)
			}
		}()

		busA.ConnectEndpoint("127.0.0.1", proxyLn.Addr().(*net.TCPAddr).Port)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && busA.PeerCount() == 0 {
			time.Sleep(5 * time.Millisecond)
		}

		start := time.Now()
		if err := busA.SendFiles(context.Background(), busB.NodeID(), files, nil); err != nil {
			t.Fatalf("enableMediaBatch=%v failed: %v", enableMediaBatch, err)
		}
		return time.Since(start)
	}

	dStream := measure(false)
	dMediaBatch := measure(true)
	t.Logf("200 x 350KiB mixed HEIC+LivePhoto (70 MiB) over 4ms Wi-Fi RTT: per-photo-stream=%v | FrameMediaBatch=%v (%.1fx faster)",
		dStream, dMediaBatch, float64(dStream)/float64(dMediaBatch))
	if dMediaBatch >= dStream {
		t.Fatalf("expected FrameMediaBatch (%v) to beat per-photo stream (%v)", dMediaBatch, dStream)
	}
}

func TestQuickTimeStillImageTimeInjectionAndHEV1ToHVC1AndPairedStemCollision(t *testing.T) {
	// 1. Build a synthetic MP4 with moov before mdat and an hev1 video sample entry
	mvhd := makeISOBox("mvhd", make([]byte, 100))
	vTrak := buildTrakBox("vide", 0)
	moov := makeISOBox("moov", append(mvhd, vTrak...))
	ftyp := makeISOBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42isom"))
	mdatPayload := []byte("video-sample-payload-1234567890")
	// Patch stco offset inside moov so we can verify InjectQuickTimeStillImageTimeTrack shifts it accurately
	origVideoOffset := uint32(len(ftyp) + len(moov) + 8)
	vTrakPatched := buildTrakBox("vide", origVideoOffset)
	// Inject a real ISO BMFF VisualSampleEntry ("hev1", 78B header + "hvcC" child box) inside stsd
	hev1Entry := makeISOBox("hev1", append(make([]byte, 78), makeISOBox("hvcC", make([]byte, 23))...))
	var stsdHdr [8]byte
	binary.BigEndian.PutUint32(stsdHdr[4:8], 1)
	stblWithHev1 := makeISOBox("stbl", makeISOBox("stsd", append(stsdHdr[:], hev1Entry...)))
	rawMP4 := append([]byte(nil), ftyp...)
	rawMP4 = append(rawMP4, makeISOBox("moov", append(append(mvhd, vTrakPatched...), makeISOBox("trak", makeISOBox("mdia", makeISOBox("minf", stblWithHev1)))...))...)
	// Recompute exact video offset after adding the second trak
	origVideoOffset = uint32(len(rawMP4) + 8)
	rawMP4 = append(ftyp[:0:0], ftyp...)
	moovBody := append([]byte(nil), mvhd...)
	moovBody = append(moovBody, buildTrakBox("vide", origVideoOffset)...)
	moovBody = append(moovBody, makeISOBox("trak", makeISOBox("mdia", makeISOBox("minf", stblWithHev1)))...)
	rawMP4 = append(rawMP4, makeISOBox("moov", moovBody)...)
	// Fix offset one final time now that moov size is fixed
	origVideoOffset = uint32(len(rawMP4) + 8)
	moovBody = append([]byte(nil), mvhd...)
	moovBody = append(moovBody, buildTrakBox("vide", origVideoOffset)...)
	moovBody = append(moovBody, makeISOBox("trak", makeISOBox("mdia", makeISOBox("minf", stblWithHev1)))...)
	rawMP4 = append(append([]byte(nil), ftyp...), makeISOBox("moov", moovBody)...)
	rawMP4 = append(rawMP4, makeISOBox("mdat", mdatPayload)...)

	rewritten := RewriteHEV1ToHVC1InPlace(append([]byte(nil), rawMP4...))
	if !bytes.Contains(rewritten, []byte("hvc1")) || bytes.Contains(rewritten, []byte("hev1")) {
		t.Fatal("expected hev1 replaced with hvc1 in stsd")
	}

	injected, ok := InjectQuickTimeStillImageTimeTrack(rewritten)
	if !ok {
		t.Fatal("InjectQuickTimeStillImageTimeTrack returned ok=false")
	}
	if !bytes.Contains(injected, []byte("mdtacom.apple.quicktime.still-image-time")) {
		t.Fatal("injected MOV missing Apple still-image-time timed metadata key")
	}
	if !bytes.Contains(injected, []byte("mebx")) || !bytes.Contains(injected, []byte("dtyp")) {
		t.Fatal("injected MOV missing mebx / dtyp boxes")
	}
	// Idempotency: calling InjectQuickTimeStillImageTimeTrack again leaves bytes unchanged
	again, ok := InjectQuickTimeStillImageTimeTrack(injected)
	if !ok || !bytes.Equal(again, injected) {
		t.Fatal("expected InjectQuickTimeStillImageTimeTrack to be idempotent when track already exists")
	}

	// 2. Dual Google MicroVideoOffset + Samsung SEF MotionPhoto_Data compatibility
	jpegBase := []byte{0xFF, 0xD8, 0xFF, 0xDB, 0x00, 0x04, 0x00, 0x10, 0xFF, 0xDA, 0x00, 0x02, 0x11, 0x22, 0xFF, 0xD9}
	composed, ok := ComposeGoogleMotionPhotoJPEG(jpegBase, rawMP4, "video/mp4")
	if !ok {
		t.Fatal("ComposeGoogleMotionPhotoJPEG returned ok=false")
	}
	if !bytes.Contains(composed, []byte("MotionPhoto_Data")) || !bytes.Contains(composed, []byte("SEFT")) {
		t.Fatal("expected Samsung SEF MotionPhoto_Data directory embedded alongside Google XMP")
	}
	extOff, extSz, ok := ExtractMotionPhotoVideo(bytes.NewReader(composed), int64(len(composed)))
	if !ok || extSz <= 0 || !bytes.HasPrefix(composed[extOff:extOff+extSz], ftyp) {
		t.Fatal("expected ExtractMotionPhotoVideo to extract clean ISO BMFF video starting at ftyp")
	}

	// 3. Paired Live Photo stem collision synchronization in CommitSmallBatch
	recvDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(recvDir, "IMG_1234.HEIC"), []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	prepared, err := CommitSmallBatch(recvDir, []SmallBatchEntry{
		{Name: "IMG_1234.HEIC", Data: []byte("new-still"), GroupID: "live:1234"},
		{Name: "IMG_1234.MOV", Data: []byte("new-video"), GroupID: "live:1234", SubRole: MediaRoleLiveVideo},
	})
	if err != nil {
		t.Fatalf("CommitSmallBatch failed: %v", err)
	}
	if len(prepared) != 2 {
		t.Fatalf("expected 2 prepared items, got %d", len(prepared))
	}
	if filepath.Base(prepared[0].FullPath) != "IMG_1234 (1).HEIC" || filepath.Base(prepared[1].FullPath) != "IMG_1234 (1).MOV" {
		t.Fatalf("expected synchronized Live Photo collision stems, got %q and %q", prepared[0].FullPath, prepared[1].FullPath)
	}
}
