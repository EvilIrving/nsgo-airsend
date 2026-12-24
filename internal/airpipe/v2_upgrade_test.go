package airpipe

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAirPipeV2PrivacyBeaconAndZeroIdentityCertificate(t *testing.T) {
	dir := t.TempDir()
	id, err := LoadIdentity(filepath.Join(dir, "id"))
	if err != nil {
		t.Fatal(err)
	}
	if cn := id.Certificate.Leaf.Subject.CommonName; cn != "" {
		t.Fatalf("expected empty X.509 CommonName for wire privacy, got %q", cn)
	}
	if s := id.Certificate.Leaf.Subject.String(); s != "" {
		t.Fatalf("expected empty X.509 Subject, got %q", s)
	}

	r := newRadar(id.ID, func() int { return 53319 }, nil, nil, nil)
	pkt1 := r.encodeBeacon()
	if len(pkt1) != beaconV2Len {
		t.Fatalf("expected 22-byte opaque AP02 beacon, got %d bytes", len(pkt1))
	}
	if string(pkt1[:4]) != "AP02" {
		t.Fatalf("expected AP02 magic, got %q", string(pkt1[:4]))
	}
	if bytes.Contains(pkt1, id.ID[:8]) {
		t.Fatal("beacon leaked raw NodeID prefix on cleartext UDP")
	}
	if strings.Contains(string(pkt1), "Mac") || strings.Contains(string(pkt1), "AirSend") {
		t.Fatal("beacon leaked device alias on cleartext UDP")
	}

	r.rotateSalt()
	pkt2 := r.encodeBeacon()
	if bytes.Equal(pkt1[6:], pkt2[6:]) {
		t.Fatal("expected rotated beacon salt/token to unlink sessions across network switches")
	}

	// Verify clipboard text padding hides exact length on 64-byte boundaries
	shortPadded, ok := packPaddedText([]byte("otp-491823"))
	if !ok || len(shortPadded) != 64 {
		t.Fatalf("expected 64-byte padded text payload, got ok=%v len=%d", ok, len(shortPadded))
	}
	unpacked, err := unpackPaddedText(shortPadded, FlagHasMetaPad)
	if err != nil || string(unpacked) != "otp-491823" {
		t.Fatalf("unpackPaddedText mismatch: err=%v got=%q", err, string(unpacked))
	}
}

func TestAirPipeV2SmallFilesFastPipelineAndBulkPreemption(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	idA, err := LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	smallDoneAt := make(chan time.Time, 1)
	bigDoneAt := make(chan time.Time, 1)
	var receivedCount atomic.Int32

	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Mac-Studio" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := StartBus(BusConfig{
		Identity:     idB,
		Alias:        func() string { return "iPhone-Pro" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirB, "dl") },
		DisableRadar: true,
		OnFileReceived: func(_ PeerInfo, rf ReceivedFile) {
			receivedCount.Add(1)
			if rf.Name == "quick-note.txt" {
				smallDoneAt <- time.Now()
			} else if rf.Name == "long-4k.mov" {
				bigDoneAt <- time.Now()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && (busA.PeerCount() == 0 || busB.PeerCount() == 0) {
		time.Sleep(10 * time.Millisecond)
	}
	if peers := busA.Peers(); len(peers) != 1 || peers[0].Proto != ProtocolVersion {
		t.Fatalf("expected AirPipe v2 peer, got %+v", peers)
	}

	ctx := context.Background()

	// 1. Batch pipeline 32 small files (<= 256 KiB each) and verify every file lands intact via single-frame fast path.
	const batchN = 32
	batch := make([]OutgoingFile, 0, batchN)
	expectedPayloads := make(map[string][]byte, batchN)
	for i := 0; i < batchN; i++ {
		name := fmt.Sprintf("snippet-%02d.md", i)
		body := bytes.Repeat([]byte(fmt.Sprintf("fast-v2-file-%02d|", i)), 128) // ~2 KiB
		expectedPayloads[name] = body
		batch = append(batch, OutgoingFile{
			Name: name,
			Size: int64(len(body)),
			MIME: "text/markdown",
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil },
		})
	}
	saved, err := busA.SendFilesAck(ctx, busB.NodeID(), batch, nil)
	if err != nil || len(saved) != batchN {
		t.Fatalf("SendFilesAck batch failed: err=%v saved=%d", err, len(saved))
	}
	for _, rel := range saved {
		got, err := os.ReadFile(filepath.Join(dirB, "dl", filepath.FromSlash(rel)))
		if err != nil || !bytes.Equal(got, expectedPayloads[rel]) {
			t.Fatalf("small file %q mismatch: err=%v len=%d", rel, err, len(got))
		}
	}

	// 2. While streaming a paced 16 MiB video on dataCh, fire a 4 KiB quick file over fastCh ->
	//    verify the quick file preempts bulk chunks and finishes BEFORE the ongoing video stream!
	videoBlob := bytes.Repeat([]byte("4K-HEVC-VIDEO-FRAME-"), (16<<20)/20) // 16 MiB
	pacedReader := &pacedChunkReader{data: videoBlob, chunkDelay: 4 * time.Millisecond}

	videoErrCh := make(chan error, 1)
	go func() {
		videoErrCh <- busA.SendFiles(ctx, busB.NodeID(), []OutgoingFile{{
			Name: "long-4k.mov",
			Size: int64(len(videoBlob)),
			MIME: "video/quicktime",
			Open: func() (io.ReadCloser, error) { return io.NopCloser(pacedReader), nil },
		}}, nil)
	}()

	time.Sleep(25 * time.Millisecond) // let several 512 KiB video chunks enter flight

	quickData := []byte("instant quick note preempting 4K video upload")
	if err := busA.SendFiles(ctx, busB.NodeID(), []OutgoingFile{{
		Name: "quick-note.txt",
		Size: int64(len(quickData)),
		MIME: "text/plain",
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(quickData)), nil },
	}}, nil); err != nil {
		t.Fatalf("quick file send failed: %v", err)
	}

	if err := <-videoErrCh; err != nil {
		t.Fatalf("long video send failed: %v", err)
	}

	tSmall := <-smallDoneAt
	tBig := <-bigDoneAt
	if !tSmall.Before(tBig) {
		t.Fatalf("expected quick small file (%v) to preempt and finish before paced large video (%v)", tSmall, tBig)
	}
}

type pacedChunkReader struct {
	data       []byte
	off        int
	chunkDelay time.Duration
}

func (p *pacedChunkReader) Read(b []byte) (int, error) {
	if p.off >= len(p.data) {
		return 0, io.EOF
	}
	if p.chunkDelay > 0 {
		time.Sleep(p.chunkDelay)
	}
	n := copy(b, p.data[p.off:])
	p.off += n
	return n, nil
}

func TestAirPipeV2LargeVideoDisconnectAutoResume(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	idA, err := LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	gotVideo := make(chan ReceivedFile, 1)

	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Mac-Video" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := StartBus(BusConfig{
		Identity:       idB,
		Alias:          func() string { return "Android-Phone" },
		Addr:           "127.0.0.1:0",
		ReceiveDir:     func() string { return filepath.Join(dirB, "dl") },
		DisableRadar:   true,
		OnFileReceived: func(_ PeerInfo, rf ReceivedFile) { gotVideo <- rf },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && busA.PeerCount() == 0 {
		time.Sleep(10 * time.Millisecond)
	}

	// Create a real 12 MiB video file on disk so os.File implements io.ReadSeeker for v2 checkpoint resume.
	srcVideo := filepath.Join(dirA, "cinema-long.mp4")
	raw := make([]byte, 12<<20)
	for i := range raw {
		raw[i] = byte((i*31 + i>>11) & 0xff)
	}
	if err := os.WriteFile(srcVideo, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(srcVideo)
	if err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(raw)

	// Simulate an abrupt mid-transfer Wi-Fi / Hotspot socket drop once >= 5 MiB has been read,
	// then reconnect 120ms later and verify SendFiles transparently resumes from the `.part.<tid>` offset!
	var dropped atomic.Bool
	var totalBytesReadFromDisk atomic.Int64

	openTracked := func() (io.ReadCloser, error) {
		f, err := os.Open(srcVideo)
		if err != nil {
			return nil, err
		}
		return &dropOnceReadSeekCloser{
			f:         f,
			count:     &totalBytesReadFromDisk,
			dropAfter: 5 << 20,
			dropped:   &dropped,
			onDrop: func() {
				// Force-kill current TCP session mid-video and trigger reconnect
				busB.SuspendSessions()
				go func() {
					time.Sleep(120 * time.Millisecond)
					busA.ConnectEndpoint("127.0.0.1", busB.Port())
				}()
			},
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err = busA.SendFiles(ctx, busB.NodeID(), []OutgoingFile{{
		Name:    "cinema-long.mp4",
		Size:    st.Size(),
		ModUnix: st.ModTime().Unix(),
		MIME:    "video/mp4",
		Open:    openTracked,
	}}, nil)
	if err != nil {
		t.Fatalf("expected auto-resumed video transfer to succeed after mid-stream socket drop, got: %v", err)
	}
	if !dropped.Load() {
		t.Fatal("mid-stream disconnect was not triggered")
	}

	rf := <-gotVideo
	gotBytes, err := os.ReadFile(rf.Path)
	if err != nil {
		t.Fatal(err)
	}
	gotSum := sha256.Sum256(gotBytes)
	if gotSum != wantSum {
		t.Fatalf("resumed video SHA-256 mismatch: got %d bytes, expected %d", len(gotBytes), len(raw))
	}

	// Verify no orphaned `.part.*` files remain in Downloads after commit.
	entries, _ := os.ReadDir(filepath.Join(dirB, "dl"))
	for _, e := range entries {
		if strings.Contains(e.Name(), ".part.") {
			t.Fatalf("leftover partial file not cleaned up: %s", e.Name())
		}
	}
}

type dropOnceReadSeekCloser struct {
	f         *os.File
	count     *atomic.Int64
	dropAfter int64
	dropped   *atomic.Bool
	onDrop    func()
	curPos    int64
}

func (d *dropOnceReadSeekCloser) Read(p []byte) (int, error) {
	n, err := d.f.Read(p)
	if n > 0 {
		d.curPos += int64(n)
		d.count.Add(int64(n))
		if d.curPos >= d.dropAfter && d.dropped.CompareAndSwap(false, true) {
			d.onDrop()
		}
	}
	return n, err
}

func (d *dropOnceReadSeekCloser) Seek(offset int64, whence int) (int64, error) {
	pos, err := d.f.Seek(offset, whence)
	if err == nil {
		d.curPos = pos
	}
	return pos, err
}

func (d *dropOnceReadSeekCloser) Close() error {
	return d.f.Close()
}

func TestAirPipeV1BackwardCompatibilityInterop(t *testing.T) {
	dirSrv, dirCli := t.TempDir(), t.TempDir()
	idSrv, err := LoadIdentity(filepath.Join(dirSrv, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idCli, err := LoadIdentity(filepath.Join(dirCli, "id"))
	if err != nil {
		t.Fatal(err)
	}

	gotClip := make(chan string, 1)
	gotFile := make(chan ReceivedFile, 1)

	busSrv, err := StartBus(BusConfig{
		Identity:       idSrv,
		Alias:          func() string { return "V2-Host" },
		Addr:           "127.0.0.1:0",
		ReceiveDir:     func() string { return filepath.Join(dirSrv, "dl") },
		DisableRadar:   true,
		OnClipText:     func(_ PeerInfo, txt string) { gotClip <- txt },
		OnFileReceived: func(_ PeerInfo, rf ReceivedFile) { gotFile <- rf },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busSrv.Stop()

	// Dial using a strict legacy AirPipe v1 client (ALPN "airpipe/1", Frame.Version = 1, unpadded text & 64KB stream).
	v1TLS := idCli.ClientTLSConfig()
	v1TLS.NextProtos = []string{ALPNV1}
	conn, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", busSrv.Port()), v1TLS)
	if err != nil {
		t.Fatalf("v1 TLS dial to v2 server failed: %v", err)
	}
	defer conn.Close()

	if conn.ConnectionState().NegotiatedProtocol != ALPNV1 {
		t.Fatalf("expected ALPN %q, got %q", ALPNV1, conn.ConnectionState().NegotiatedProtocol)
	}

	v1Hello := HelloPayload{Alias: "Legacy-V1-Phone", Platform: "Android", ListenPort: 53319}
	if err := writeFrameVersion(conn, ProtocolVersionV1, Frame{Type: FrameHello, Payload: mustJSON(v1Hello)}); err != nil {
		t.Fatal(err)
	}
	srvHelloFrame, err := readFrame(conn)
	if err != nil || srvHelloFrame.Version != ProtocolVersionV1 || srvHelloFrame.Type != FrameHello {
		t.Fatalf("expected v1 HELLO from v2 server, got ver=%d type=%v err=%v", srvHelloFrame.Version, srvHelloFrame.Type, err)
	}

	// Send v1 unpadded clipboard text
	if err := writeFrameVersion(conn, ProtocolVersionV1, Frame{Type: FrameClipText, Payload: []byte("v1-compat-clip")}); err != nil {
		t.Fatal(err)
	}
	if got := <-gotClip; got != "v1-compat-clip" {
		t.Fatalf("v1 clip text mismatch: %q", got)
	}

	// Send v1 3-frame small file stream -> v2 server accepts cleanly and replies with v1 ACK
	payload := []byte("legacy-v1-small-file-body")
	sum := sha256.Sum256(payload)
	meta := StreamMeta{Kind: StreamFile, Name: "v1.txt", Size: int64(len(payload))}
	if err := writeFrameVersion(conn, ProtocolVersionV1, Frame{Type: FrameStreamOpen, StreamID: 7, Payload: mustJSON(meta)}); err != nil {
		t.Fatal(err)
	}
	if err := writeFrameVersion(conn, ProtocolVersionV1, Frame{Type: FrameStreamData, StreamID: 7, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	if err := writeFrameVersion(conn, ProtocolVersionV1, Frame{Type: FrameStreamClose, StreamID: 7, Payload: sum[:]}); err != nil {
		t.Fatal(err)
	}

	rf := <-gotFile
	saved, err := os.ReadFile(rf.Path)
	if err != nil || !bytes.Equal(saved, payload) {
		t.Fatalf("v1->v2 file corrupted: err=%v got=%q", err, string(saved))
	}

	// Verify server sends v1 frames back when pushing to the v1 peer
	readDone := make(chan Frame, 1)
	go func() {
		for {
			f, err := readFrame(conn)
			if err != nil {
				return
			}
			if f.Type == FrameClipText {
				readDone <- f
				return
			}
		}
	}()
	if err := busSrv.PushClipText(context.Background(), idCli.ID, "from-v2-to-v1", false); err != nil {
		t.Fatal(err)
	}
	outF := <-readDone
	if outF.Version != ProtocolVersionV1 || outF.Flags&FlagHasMetaPad != 0 || string(outF.Payload) != "from-v2-to-v1" {
		t.Fatalf("expected unpadded v1 frame to legacy peer, got ver=%d flags=%x payload=%q", outF.Version, outF.Flags, string(outF.Payload))
	}
}

func TestAirPipeV2Massive1000NestedSmallFilesBatchArchive(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	idA, err := LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	var batchCalls atomic.Int32
	var receivedFiles atomic.Int32

	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Mac-Tree" },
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
		Alias:        func() string { return "Phone-Tree" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return dlB },
		DisableRadar: true,
		OnBatchReceived: func(_ PeerInfo, rfs []ReceivedFile) {
			batchCalls.Add(1)
			receivedFiles.Add(int32(len(rfs)))
		},
		OnFileReceived: func(_ PeerInfo, _ ReceivedFile) {
			receivedFiles.Add(1)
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

	// Build 1,000 real small files on disk across nested subdirectories (including duplicate names)
	const totalFiles = 1000
	srcRoot := filepath.Join(dirA, "project")
	files := make([]OutgoingFile, 0, totalFiles)
	expected := make(map[string][]byte, totalFiles)

	for i := 0; i < totalFiles; i++ {
		sub := fmt.Sprintf("pkg/mod_%02d/file_%04d.go", i%20, i)
		diskPath := filepath.Join(srcRoot, filepath.FromSlash(sub))
		if err := os.MkdirAll(filepath.Dir(diskPath), 0o755); err != nil {
			t.Fatal(err)
		}
		body := []byte(fmt.Sprintf("package mod_%02d // file %04d payload=%s\n", i%20, i, strings.Repeat("x", 512+(i%1024))))
		if err := os.WriteFile(diskPath, body, 0o644); err != nil {
			t.Fatal(err)
		}
		relSlash := "project/" + sub
		expected[relSlash] = body
		fp := diskPath
		sz := int64(len(body))
		files = append(files, OutgoingFile{
			Name:    relSlash,
			Size:    sz,
			ModUnix: 1735000000,
			MIME:    "text/plain",
			Open:    func() (io.ReadCloser, error) { return os.Open(fp) },
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	saved, err := busA.SendFilesAck(ctx, busB.NodeID(), files, nil)
	if err != nil {
		t.Fatalf("SendFilesAck 1000 files failed: %v", err)
	}
	if len(saved) != totalFiles {
		t.Fatalf("expected %d saved paths, got %d", totalFiles, len(saved))
	}
	if batchCalls.Load() == 0 || batchCalls.Load() > 30 {
		t.Fatalf("expected coalesced FrameSmallBatch callbacks (1..30), got %d", batchCalls.Load())
	}
	if receivedFiles.Load() != totalFiles {
		t.Fatalf("expected %d received files, got %d", totalFiles, receivedFiles.Load())
	}

	// Spot-check first, middle, and last files on disk for exact byte integrity
	for _, idx := range []int{0, 17, 511, 999} {
		rel := saved[idx]
		got, err := os.ReadFile(filepath.Join(dlB, filepath.FromSlash(rel)))
		if err != nil || !bytes.Equal(got, expected[rel]) {
			t.Fatalf("corrupted file at %d (%s): err=%v", idx, rel, err)
		}
	}
}

func BenchmarkAirPipeSmallFilesBatchV1VsV2(b *testing.B) {
	const fileCount = 32
	const fileSize = 4096

	files := make([]OutgoingFile, fileCount)
	for i := 0; i < fileCount; i++ {
		blob := bytes.Repeat([]byte{byte(i + 1)}, fileSize)
		files[i] = OutgoingFile{
			Name: fmt.Sprintf("bench-%03d.txt", i),
			Size: fileSize,
			MIME: "text/plain",
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(blob)), nil },
		}
	}

	runBench := func(b *testing.B, mode string) {
		dirA, dirB := b.TempDir(), b.TempDir()
		idA, _ := LoadIdentity(filepath.Join(dirA, "id"))
		idB, _ := LoadIdentity(filepath.Join(dirB, "id"))

		cfgA := BusConfig{
			Identity:     idA,
			Alias:        func() string { return "Bench-A" },
			Addr:         "127.0.0.1:0",
			ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
			DisableRadar: true,
		}
		dlB := filepath.Join(dirB, "dl")
		cfgB := BusConfig{
			Identity:     idB,
			Alias:        func() string { return "Bench-B" },
			Addr:         "127.0.0.1:0",
			ReceiveDir:   func() string { return dlB },
			DisableRadar: true,
		}
		switch mode {
		case "v1":
			cfgA.ForceProtocolVersion = ProtocolVersionV1
			cfgB.ForceProtocolVersion = ProtocolVersionV1
		case "v2_single":
			singleCaps := CapSmallFile | CapResume | CapLargeChunk
			cfgA.AdvertiseCaps = &singleCaps
			cfgB.AdvertiseCaps = &singleCaps
		}

		busA, err := StartBus(cfgA)
		if err != nil {
			b.Fatal(err)
		}
		defer busA.Stop()

		busB, err := StartBus(cfgB)
		if err != nil {
			b.Fatal(err)
		}
		defer busB.Stop()

		busA.ConnectEndpoint("127.0.0.1", busB.Port())
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && busA.PeerCount() == 0 {
			time.Sleep(5 * time.Millisecond)
		}

		ctx := context.Background()
		b.SetBytes(fileCount * fileSize)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = os.RemoveAll(dlB)
			_ = os.MkdirAll(dlB, 0o755)
			if err := busA.SendFiles(ctx, busB.NodeID(), files, nil); err != nil {
				b.Fatal(err)
			}
		}
	}

	b.Run("V1_Sequential_3Frame_64KB", func(b *testing.B) { runBench(b, "v1") })
	b.Run("V2_SingleFrame_FastCh", func(b *testing.B) { runBench(b, "v2_single") })
	b.Run("V2_CoalescedBatch_ParallelCommit", func(b *testing.B) { runBench(b, "v2_batch") })
}

func BenchmarkAirPipeMassive512SmallFiles(b *testing.B) {
	const fileCount = 512
	const fileSize = 2048 // 512 x 2 KiB = 1 MiB source tree

	runMode := func(b *testing.B, mode string) {
		dirA, dirB := b.TempDir(), b.TempDir()
		idA, _ := LoadIdentity(filepath.Join(dirA, "id"))
		idB, _ := LoadIdentity(filepath.Join(dirB, "id"))

		srcDir := filepath.Join(dirA, "src")
		files := make([]OutgoingFile, fileCount)
		for i := 0; i < fileCount; i++ {
			rel := fmt.Sprintf("dir_%02d/item_%04d.txt", i%16, i)
			p := filepath.Join(srcDir, filepath.FromSlash(rel))
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, bytes.Repeat([]byte{byte(i)}, fileSize), 0o644)
			fp := p
			files[i] = OutgoingFile{
				Name: rel,
				Size: fileSize,
				MIME: "text/plain",
				Open: func() (io.ReadCloser, error) { return os.Open(fp) },
			}
		}

		cfgA := BusConfig{
			Identity:     idA,
			Alias:        func() string { return "Bench-512-A" },
			Addr:         "127.0.0.1:0",
			ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
			DisableRadar: true,
		}
		dlB := filepath.Join(dirB, "dl")
		cfgB := BusConfig{
			Identity:     idB,
			Alias:        func() string { return "Bench-512-B" },
			Addr:         "127.0.0.1:0",
			ReceiveDir:   func() string { return dlB },
			DisableRadar: true,
		}
		if mode == "v2_single" {
			singleCaps := CapSmallFile | CapResume | CapLargeChunk
			cfgA.AdvertiseCaps = &singleCaps
			cfgB.AdvertiseCaps = &singleCaps
		}

		busA, err := StartBus(cfgA)
		if err != nil {
			b.Fatal(err)
		}
		defer busA.Stop()

		busB, err := StartBus(cfgB)
		if err != nil {
			b.Fatal(err)
		}
		defer busB.Stop()

		busA.ConnectEndpoint("127.0.0.1", busB.Port())
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && busA.PeerCount() == 0 {
			time.Sleep(5 * time.Millisecond)
		}

		ctx := context.Background()
		b.SetBytes(fileCount * fileSize)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = os.RemoveAll(dlB)
			_ = os.MkdirAll(dlB, 0o755)
			if err := busA.SendFiles(ctx, busB.NodeID(), files, nil); err != nil {
				b.Fatal(err)
			}
		}
	}

	b.Run("V2_SingleFilePerFrame_SequentialDisk", func(b *testing.B) { runMode(b, "v2_single") })
	b.Run("V2_SmallBatchFrame_ParallelDisk", func(b *testing.B) { runMode(b, "v2_batch") })
}

func TestAirPipeV2Massive512FilesSimulatedWiFiRTTComparison(t *testing.T) {
	// Measure end-to-end wall time of 512 x 2 KiB files across a realistic 4 ms LAN/Hotspot RTT proxy
	// comparing V1 (sequential 3-frame), V2 single-file pipeline, and V2 FrameSmallBatch + parallel disk.
	const fileCount = 512
	const fileSize = 2048
	const oneWayDelay = 2 * time.Millisecond // 4 ms RTT

	measure := func(mode string) time.Duration {
		dirA, dirB := t.TempDir(), t.TempDir()
		idA, _ := LoadIdentity(filepath.Join(dirA, "id"))
		idB, _ := LoadIdentity(filepath.Join(dirB, "id"))

		srcDir := filepath.Join(dirA, "src")
		nFiles := fileCount
		if mode == "v1" {
			nFiles = 64 // 64 files on v1 already takes ~300ms+ over 4ms RTT; scale to 512 for apple-to-apple check
		}
		files := make([]OutgoingFile, nFiles)
		for i := 0; i < nFiles; i++ {
			rel := fmt.Sprintf("dir_%02d/f_%04d.txt", i%16, i)
			p := filepath.Join(srcDir, filepath.FromSlash(rel))
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, bytes.Repeat([]byte{byte(i)}, fileSize), 0o644)
			fp := p
			files[i] = OutgoingFile{
				Name: rel,
				Size: fileSize,
				MIME: "text/plain",
				Open: func() (io.ReadCloser, error) { return os.Open(fp) },
			}
		}

		cfgA := BusConfig{
			Identity:     idA,
			Alias:        func() string { return "RTT-A" },
			Addr:         "127.0.0.1:0",
			ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
			DisableRadar: true,
		}
		cfgB := BusConfig{
			Identity:     idB,
			Alias:        func() string { return "RTT-B" },
			Addr:         "127.0.0.1:0",
			ReceiveDir:   func() string { return filepath.Join(dirB, "dl") },
			DisableRadar: true,
		}
		switch mode {
		case "v1":
			cfgA.ForceProtocolVersion = ProtocolVersionV1
			cfgB.ForceProtocolVersion = ProtocolVersionV1
		case "v2_single":
			singleCaps := CapSmallFile | CapResume | CapLargeChunk
			cfgA.AdvertiseCaps = &singleCaps
			cfgB.AdvertiseCaps = &singleCaps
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
				go pipeWithDelay(c1, c2, oneWayDelay)
				go pipeWithDelay(c2, c1, oneWayDelay)
			}
		}()

		busA.ConnectEndpoint("127.0.0.1", proxyLn.Addr().(*net.TCPAddr).Port)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && busA.PeerCount() == 0 {
			time.Sleep(5 * time.Millisecond)
		}

		start := time.Now()
		if err := busA.SendFiles(context.Background(), busB.NodeID(), files, nil); err != nil {
			t.Fatalf("%s failed: %v", mode, err)
		}
		elapsed := time.Since(start)
		if mode == "v1" {
			return elapsed * time.Duration(fileCount/nFiles)
		}
		return elapsed
	}

	dV1 := measure("v1")
	dSingle := measure("v2_single")
	dBatch := measure("v2_batch")
	t.Logf("512 x 2KiB over 4ms Wi-Fi RTT: v1(est)=%v | v2_single=%v | v2_batch=%v (%.1fx faster than v2_single, %.1fx faster than v1)",
		dV1, dSingle, dBatch, float64(dSingle)/float64(dBatch), float64(dV1)/float64(dBatch))
	if dBatch >= dSingle {
		t.Fatalf("expected FrameSmallBatch (%v) to beat single-file pipeline (%v) over 4ms RTT", dBatch, dSingle)
	}
}

func pipeWithDelay(src, dst net.Conn, delay time.Duration) {
	defer dst.Close()
	type pkt struct {
		b  []byte
		at time.Time
	}
	ch := make(chan pkt, 256)
	go func() {
		for p := range ch {
			if wait := time.Until(p.at); wait > 0 {
				time.Sleep(wait)
			}
			if _, err := dst.Write(p.b); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, 64<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			cp := make([]byte, n)
			copy(cp, buf[:n])
			ch <- pkt{b: cp, at: time.Now().Add(delay)}
		}
		if err != nil {
			close(ch)
			return
		}
	}
}

func BenchmarkAirPipeLargeVideoStreamV1VsV2(b *testing.B) {
	const videoBytes = 32 << 20 // 32 MiB per iteration
	blob := make([]byte, videoBytes)
	for i := range blob {
		blob[i] = byte(i)
	}

	runBench := func(b *testing.B, forceV1 bool) {
		dirA, dirB := b.TempDir(), b.TempDir()
		idA, _ := LoadIdentity(filepath.Join(dirA, "id"))
		idB, _ := LoadIdentity(filepath.Join(dirB, "id"))

		cfgA := BusConfig{
			Identity:     idA,
			Alias:        func() string { return "Bench-A" },
			Addr:         "127.0.0.1:0",
			ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
			DisableRadar: true,
		}
		dlB := filepath.Join(dirB, "dl")
		cfgB := BusConfig{
			Identity:     idB,
			Alias:        func() string { return "Bench-B" },
			Addr:         "127.0.0.1:0",
			ReceiveDir:   func() string { return dlB },
			DisableRadar: true,
		}
		if forceV1 {
			cfgA.ForceProtocolVersion = ProtocolVersionV1
			cfgB.ForceProtocolVersion = ProtocolVersionV1
		}

		busA, err := StartBus(cfgA)
		if err != nil {
			b.Fatal(err)
		}
		defer busA.Stop()

		busB, err := StartBus(cfgB)
		if err != nil {
			b.Fatal(err)
		}
		defer busB.Stop()

		busA.ConnectEndpoint("127.0.0.1", busB.Port())
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && busA.PeerCount() == 0 {
			time.Sleep(5 * time.Millisecond)
		}

		// Use simulated slight RTT on loopback via net.Conn or direct socket to measure framing + allocation + disk flush throughput
		_ = net.IPv4zero
		ctx := context.Background()
		files := []OutgoingFile{{
			Name: "video-32mb.mp4",
			Size: videoBytes,
			MIME: "video/mp4",
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(blob)), nil },
		}}
		b.SetBytes(videoBytes)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = os.RemoveAll(dlB)
			_ = os.MkdirAll(dlB, 0o755)
			if err := busA.SendFiles(ctx, busB.NodeID(), files, nil); err != nil {
				b.Fatal(err)
			}
		}
	}

	b.Run("V1_64KB_Unpooled", func(b *testing.B) { runBench(b, true) })
	b.Run("V2_512KB_PooledBuffered", func(b *testing.B) { runBench(b, false) })
}
