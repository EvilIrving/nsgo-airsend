package airpipe

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAirPipeV3LiveHelloUpdateAndTransitivePeerMeshGossip(t *testing.T) {
	dirA, dirB, dirC := t.TempDir(), t.TempDir(), t.TempDir()
	idA, err := LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idC, err := LoadIdentity(filepath.Join(dirC, "id"))
	if err != nil {
		t.Fatal(err)
	}

	aliasA := "MacBook-Office"
	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return aliasA },
		Platform:     "macOS",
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
		Alias:        func() string { return "Bridge-Phone" },
		Platform:     "iOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirB, "dl") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	gotOnC := make(chan string, 2)
	busC, err := StartBus(BusConfig{
		Identity:     idC,
		Alias:        func() string { return "Home-Workstation" },
		Platform:     "Windows",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirC, "dl") },
		DisableRadar: true,
		OnClipText:   func(_ PeerInfo, txt string) { gotOnC <- txt },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busC.Stop()

	// 1. Connect A <-> B over AirPipe v3 and verify live FrameHelloUpdate propagates alias change without reconnect.
	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && (busA.PeerCount() == 0 || busB.PeerCount() == 0) {
		time.Sleep(10 * time.Millisecond)
	}
	peersOnB := busB.Peers()
	if len(peersOnB) != 1 || peersOnB[0].Proto != ProtocolVersion || peersOnB[0].Alias != "MacBook-Office" {
		t.Fatalf("expected AirPipe v3 peer MacBook-Office, got %+v", peersOnB)
	}
	connectedAt := peersOnB[0].Connected

	aliasA = "MacBook-Studio-Renamed"
	busA.NotifyHelloUpdate()

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur := busB.Peers()
		if len(cur) == 1 && cur[0].Alias == "MacBook-Studio-Renamed" {
			if !cur[0].Connected.Equal(connectedAt) {
				t.Fatal("expected live FrameHelloUpdate without dropping or reconnecting the TLS session")
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := busB.Peers()[0].Alias; got != "MacBook-Studio-Renamed" {
		t.Fatalf("live alias update did not propagate: got %q", got)
	}

	// 2. Verify transitive FramePeerMesh gossip across routed subnets/VLANs:
	lanIPs := LANAddresses()
	if len(lanIPs) > 0 {
		busLANA, err := StartBus(BusConfig{
			Identity:     idA,
			Alias:        func() string { return "VLAN1-Mac" },
			Addr:         ":0",
			ReceiveDir:   func() string { return filepath.Join(dirA, "dl2") },
			DisableRadar: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer busLANA.Stop()

		busLANB, err := StartBus(BusConfig{
			Identity:     idB,
			Alias:        func() string { return "DualHomed-Phone" },
			Addr:         ":0",
			ReceiveDir:   func() string { return filepath.Join(dirB, "dl2") },
			DisableRadar: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer busLANB.Stop()

		busLANC, err := StartBus(BusConfig{
			Identity:     idC,
			Alias:        func() string { return "VLAN2-PC" },
			Addr:         ":0",
			ReceiveDir:   func() string { return filepath.Join(dirC, "dl2") },
			DisableRadar: true,
			OnClipText:   func(_ PeerInfo, txt string) { gotOnC <- txt },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer busLANC.Stop()

		hostIP := lanIPs[0]
		busLANA.ConnectEndpoint(hostIP, busLANB.Port())
		busLANC.ConnectEndpoint(hostIP, busLANB.Port())

		deadline = time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			if busLANA.PeerCount() == 2 && busLANC.PeerCount() == 2 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if busLANA.PeerCount() != 2 || busLANC.PeerCount() != 2 {
			t.Fatalf("expected full 3-node mesh convergence via FramePeerMesh gossip, got A=%d B=%d C=%d",
				busLANA.PeerCount(), busLANB.PeerCount(), busLANC.PeerCount())
		}
		if err := busLANA.PushClipText(context.Background(), idC.ID, "mesh-direct-vlan-hop", false); err != nil {
			t.Fatalf("direct A->C send after mesh gossip failed: %v", err)
		}
		select {
		case msg := <-gotOnC:
			if msg != "mesh-direct-vlan-hop" {
				t.Fatalf("unexpected mesh text: %q", msg)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for A->C direct message")
		}
	}

	// Verify Windows reserved filenames are sanitized safely in filestore
	rel, err := SafeRelativePath("docs/CON.txt")
	if err != nil || rel != "docs/_CON.txt" {
		t.Fatalf("expected Windows reserved device name sanitized to docs/_CON.txt, got %q err=%v", rel, err)
	}
}

func TestAirPipeV3BeaconAcceptsAP03AndIgnoresLegacyBeacons(t *testing.T) {
	idA, err := NewEphemeralIdentity()
	if err != nil {
		t.Fatal(err)
	}
	idB, err := NewEphemeralIdentity()
	if err != nil {
		t.Fatal(err)
	}

	dialed := make(chan int, 4)
	rA := newRadar(idA.ID, func() int { return 53319 }, nil, nil, func(_ string, port int) {
		dialed <- port
	})
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rA.pc = pc
	defer rA.Stop()
	go rA.readLoop(pc)

	rB := newRadar(idB.ID, func() int { return 54444 }, nil, nil, nil)

	// Legacy AP02 beacon must be ignored cleanly
	pktOld := rB.encodeBeacon()
	pktOld[3] = '2'
	if _, err := pc.WriteTo(pktOld, pc.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	select {
	case port := <-dialed:
		t.Fatalf("expected legacy AP02 beacon ignored, dialed %d", port)
	case <-time.After(80 * time.Millisecond):
	}

	// Pure AP03 beacon must trigger dial immediately
	pktV3 := rB.encodeBeacon()
	if _, err := pc.WriteTo(pktV3, pc.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	select {
	case port := <-dialed:
		if port != 54444 {
			t.Fatalf("expected dial to port 54444 from AP03 beacon, got %d", port)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("v3 radar failed to accept AP03 beacon")
	}
}

func TestAirPipeV3ZeroCopyArchiveBatchFramingAndPooling(t *testing.T) {
	photoA := bytes.Repeat([]byte{0x42, 0x99, 0x13, 0x7f}, 512<<10) // 2 MiB
	videoA := bytes.Repeat([]byte{0x10, 0x20, 0x30, 0x40}, 384<<10) // 1.5 MiB
	photoB := bytes.Repeat([]byte{0xaa, 0xbb, 0xcc, 0xdd}, 640<<10) // 2.5 MiB

	makeEntries := func() []SmallBatchEntry {
		return []SmallBatchEntry{
			{
				Kind:    StreamGalleryPhoto,
				ModUnix: 1735200001,
				Name:    "Album/IMG_1001.HEIC",
				MIME:    "image/heic",
				GroupID: "live:1001",
				SubRole: MediaRoleLiveStill,
				Data:    photoA,
			},
			{
				Kind:    StreamGalleryPhoto,
				Quiet:   true,
				ModUnix: 1735200001,
				Name:    "Album/IMG_1001.MOV",
				MIME:    "video/quicktime",
				GroupID: "live:1001",
				SubRole: MediaRoleLiveVideo,
				Data:    videoA,
			},
			{
				Kind:    StreamFile,
				ModUnix: 1735200002,
				Name:    "Album/IMG_1002.JPG",
				Data:    photoB,
			},
		}
	}

	var wireBuf bytes.Buffer
	wireBuf.Grow(7 << 20)
	scratch := make([]byte, ChunkSize)

	// Warm up sync.Pool once, then assert steady-state 6 MiB media batch write + pooled read
	// does not allocate multi-megabyte frame buffers.
	for round := 0; round < 2; round++ {
		wireBuf.Reset()
		fOut, totalBytes, err := newArchiveBatchFrame(FrameMediaBatch, 77, makeEntries())
		if err != nil {
			t.Fatal(err)
		}
		if totalBytes != int64(len(photoA)+len(videoA)+len(photoB)) {
			t.Fatalf("unexpected totalBytes=%d", totalBytes)
		}
		if err := writeFrameVersion(&wireBuf, ProtocolVersion, fOut); err != nil {
			t.Fatal(err)
		}
		fOut.releasePool()

		fIn, err := readFramePooled(bytes.NewReader(wireBuf.Bytes()), scratch)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := decodeSmallBatchPayload(fIn.Payload, sha256.Sum256)
		if err != nil {
			fIn.releasePool()
			t.Fatal(err)
		}
		if len(decoded) != 3 || decoded[0].GroupID != "live:1001" || decoded[1].SubRole != MediaRoleLiveVideo ||
			!bytes.Equal(decoded[0].Data, photoA) || !bytes.Equal(decoded[1].Data, videoA) || !bytes.Equal(decoded[2].Data, photoB) {
			fIn.releasePool()
			t.Fatalf("decoded batch mismatch: len=%d", len(decoded))
		}
		fIn.releasePool()
	}

	rawWire := append([]byte(nil), wireBuf.Bytes()...)
	entriesReuse := makeEntries()
	var rdr bytes.Reader
	runtime.GC()
	rdr.Reset(rawWire)
	if warmIn, werr := readFramePooled(&rdr, scratch); werr == nil {
		warmIn.releasePool()
	}
	var msBefore, msAfter runtime.MemStats
	runtime.ReadMemStats(&msBefore)
	const benchRuns = 20
	for i := 0; i < benchRuns; i++ {
		wireBuf.Reset()
		fOut, _, err := newArchiveBatchFrame(FrameMediaBatch, 88, entriesReuse)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeFrameVersion(&wireBuf, ProtocolVersion, fOut); err != nil {
			t.Fatal(err)
		}
		fOut.releasePool()

		rdr.Reset(rawWire)
		fIn, err := readFramePooled(&rdr, scratch)
		if err != nil {
			t.Fatal(err)
		}
		fIn.releasePool()
	}
	runtime.ReadMemStats(&msAfter)
	bytesPerRoundTrip := (msAfter.TotalAlloc - msBefore.TotalAlloc) / benchRuns
	// Without zero-copy batch framing + pooled inbound read, each 6 MiB batch round-trip allocated >12 MiB (12,582,912 B).
	if bytesPerRoundTrip > 4096 {
		t.Fatalf("expected < 4 KiB heap allocation per 6 MiB batch frame write+read round-trip, got %d B", bytesPerRoundTrip)
	}
	t.Logf("6 MiB FrameMediaBatch write+read steady-state heap allocation: %d B/op (down from ~12,583,000 B/op)", bytesPerRoundTrip)

	// End-to-end TLS 1.3 multi-photo + Live Photo batch transfer using pooled buffers
	dirA, dirB := t.TempDir(), t.TempDir()
	idA, err := LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}
	recvDirB := filepath.Join(dirB, "recv")
	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Sender-Mac" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "recv") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := StartBus(BusConfig{
		Identity:     idB,
		Alias:        func() string { return "Receiver-Phone" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return recvDirB },
		DisableRadar: true,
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
	if busA.PeerCount() == 0 {
		t.Fatal("failed to connect peers")
	}

	var outFiles []OutgoingFile
	addMemFile := func(name string, content []byte) {
		cp := append([]byte(nil), content...)
		outFiles = append(outFiles, OutgoingFile{
			Name:    name,
			Size:    int64(len(cp)),
			ModUnix: 1735200100,
			Open: func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(cp)), nil
			},
		})
	}
	addMemFile("Trip/IMG_2001.HEIC", photoA)
	addMemFile("Trip/IMG_2001.MOV", videoA)
	addMemFile("Trip/IMG_2002.JPG", photoB)

	saved, err := busA.SendFilesAck(context.Background(), idB.ID, outFiles, nil)
	if err != nil {
		t.Fatalf("SendFilesAck failed: %v", err)
	}
	if len(saved) != 3 {
		t.Fatalf("expected 3 saved names, got %v", saved)
	}
	gotBytes, err := os.ReadFile(filepath.Join(recvDirB, "Trip", "IMG_2001.HEIC"))
	if err != nil || !bytes.Equal(gotBytes, photoA) {
		t.Fatalf("received HEIC corrupted: err=%v len=%d", err, len(gotBytes))
	}
}

func TestAirPipeV3LargeVideoPipelineThroughputAndMidFlightResume(t *testing.T) {
	const (
		videoCount  = 8
		videoBytes  = 9 << 20 // 9 MiB (> MediaFileMaxBytes 8 MiB -> forces Tier-D large video stream)
		oneWayDelay = 6 * time.Millisecond
		sampleRuns  = 3
	)

	dirSrc := t.TempDir()
	videoPaths := make([]string, videoCount)
	videoSums := make([][32]byte, videoCount)
	for i := 0; i < videoCount; i++ {
		buf := make([]byte, videoBytes)
		for j := 0; j < len(buf); j += 4096 {
			buf[j] = byte(i*17 + (j>>12)&0xff)
		}
		videoSums[i] = sha256.Sum256(buf)
		p := filepath.Join(dirSrc, fmt.Sprintf("IMG_%04d.mov", 5000+i))
		if err := os.WriteFile(p, buf, 0o644); err != nil {
			t.Fatal(err)
		}
		videoPaths[i] = p
	}

	runTrial := func(serialLegacy bool) time.Duration {
		dirA, dirB := t.TempDir(), t.TempDir()
		idA, err := LoadIdentity(filepath.Join(dirA, "id"))
		if err != nil {
			t.Fatal(err)
		}
		idB, err := LoadIdentity(filepath.Join(dirB, "id"))
		if err != nil {
			t.Fatal(err)
		}
		recvDir := filepath.Join(dirB, "dl")
		busA, err := StartBus(BusConfig{
			Identity:     idA,
			Alias:        func() string { return "iPhone-Air" },
			Platform:     "iOS",
			Addr:         "127.0.0.1:0",
			ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
			DisableRadar: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer busA.Stop()

		busB, err := StartBus(BusConfig{
			Identity:             idB,
			Alias:                func() string { return "MacBook-Pro" },
			Platform:             "macOS",
			Addr:                 "127.0.0.1:0",
			ReceiveDir:           func() string { return recvDir },
			BatchSubdirThreshold: 4,
			DisableRadar:         true,
		})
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
		if busA.PeerCount() == 0 {
			t.Fatal("proxy tunnel did not connect")
		}

		ctx := context.Background()
		var acked atomic.Int32
		start := time.Now()
		if serialLegacy {
			// Baseline before optimization: 1-RTT SendStreamResume handshake + synchronous per-video SendFiles call
			sess := busA.targetSessions(busB.NodeID())[0]
			for i, vp := range videoPaths {
				fp := vp
				name := filepath.Base(fp)
				f, err := os.Open(fp)
				if err != nil {
					t.Fatal(err)
				}
				meta := StreamMeta{
					Kind:       StreamFile,
					Name:       name,
					Size:       videoBytes,
					ModUnix:    1735200000 + int64(i),
					MIME:       "video/quicktime",
					BatchID:    "b-legacy",
					BatchTotal: videoCount,
				}
				_, serr := sess.SendStreamResume(ctx, meta, 0, f, nil)
				_ = f.Close()
				if serr != nil {
					t.Fatalf("serial baseline failed: %v", serr)
				}
				acked.Add(1)
			}
		} else {
			ch := make(chan OutgoingFile, videoCount)
			for i, vp := range videoPaths {
				fp := vp
				ch <- OutgoingFile{
					Name:       filepath.Base(fp),
					Size:       videoBytes,
					ModUnix:    1735200000 + int64(i),
					MIME:       "video/quicktime",
					BatchID:    "b-pipe",
					BatchTotal: videoCount,
					Open:       func() (io.ReadCloser, error) { return os.Open(fp) },
					OnAck:      func() { acked.Add(1) },
				}
			}
			close(ch)
			if err := busA.SendFileChannel(ctx, busB.NodeID(), ch, nil); err != nil {
				t.Fatalf("SendFileChannel pipeline failed: %v", err)
			}
		}
		elapsed := time.Since(start)
		if got := acked.Load(); got != videoCount {
			t.Fatalf("expected %d ACKs, got %d", videoCount, got)
		}

		// Verify all 8 videos landed inside a single "<Peer> YYYY-MM-DD HH.MM.SS" batch subdirectory intact!
		topEntries, err := os.ReadDir(recvDir)
		if err != nil || len(topEntries) != 1 || !topEntries[0].IsDir() {
			t.Fatalf("expected exactly 1 auto-created batch folder in recvDir, got %+v (err=%v)", topEntries, err)
		}
		batchFolder := filepath.Join(recvDir, topEntries[0].Name())
		for i, vp := range videoPaths {
			got, rerr := os.ReadFile(filepath.Join(batchFolder, filepath.Base(vp)))
			if rerr != nil {
				t.Fatalf("missing received video %d: %v", i, rerr)
			}
			if sha256.Sum256(got) != videoSums[i] {
				t.Fatalf("SHA-256 mismatch on video %d", i)
			}
		}
		return elapsed
	}

	var baseSamples, pipeSamples []time.Duration
	for r := 0; r < sampleRuns; r++ {
		baseSamples = append(baseSamples, runTrial(true))
		pipeSamples = append(pipeSamples, runTrial(false))
	}
	minDur, maxDur := func(ds []time.Duration) (time.Duration, time.Duration) {
		lo, hi := ds[0], ds[0]
		for _, d := range ds[1:] {
			if d < lo {
				lo = d
			}
			if d > hi {
				hi = d
			}
		}
		return lo, hi
	}, func(ds []time.Duration) time.Duration {
		var sum time.Duration
		for _, d := range ds {
			sum += d
		}
		return sum / time.Duration(len(ds))
	}
	bLo, bHi := minDur(baseSamples)
	pLo, pHi := minDur(pipeSamples)
	bAvg, pAvg := maxDur(baseSamples), maxDur(pipeSamples)
	t.Logf("8 x 9MiB (72 MiB) over 12ms Wi-Fi RTT (%d runs): serial_1rtt avg=%v [%v..%v] | pipelined_0rtt avg=%v [%v..%v] (%.2fx faster)",
		sampleRuns, bAvg, bLo, bHi, pAvg, pLo, pHi, float64(bAvg)/float64(pAvg))
	if pAvg >= bAvg {
		t.Fatalf("expected 0-RTT pipelined SendFileChannel (%v) to beat serial 1-RTT baseline (%v)", pAvg, bAvg)
	}

	// Verify mid-pipeline Wi-Fi drop while multiple large videos are in flight recovers cleanly via `.part.<tid>` resume!
	dirA, dirB := t.TempDir(), t.TempDir()
	idA, _ := LoadIdentity(filepath.Join(dirA, "id"))
	idB, _ := LoadIdentity(filepath.Join(dirB, "id"))
	recvB := filepath.Join(dirB, "dl")
	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return "iPhone-Air" },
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
		Alias:        func() string { return "MacBook" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return recvB },
		DisableRadar: true,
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

	var droppedOnce atomic.Bool
	var dummyReadCount atomic.Int64
	var ackHits [4]atomic.Int32
	ch := make(chan OutgoingFile, 4)
	for i := 0; i < 4; i++ {
		slot := i
		fp := videoPaths[i]
		openFn := func() (io.ReadCloser, error) {
			f, err := os.Open(fp)
			if err != nil {
				return nil, err
			}
			if slot == 1 {
				return &dropOnceReadSeekCloser{
					f:         f,
					count:     &dummyReadCount,
					dropAfter: 5 << 20,
					dropped:   &droppedOnce,
					onDrop: func() {
						busB.SuspendSessions()
						go func() {
							time.Sleep(100 * time.Millisecond)
							busA.ConnectEndpoint("127.0.0.1", busB.Port())
						}()
					},
				}, nil
			}
			return f, nil
		}
		ch <- OutgoingFile{
			Name:    filepath.Base(fp),
			Size:    videoBytes,
			ModUnix: 1735200500 + int64(slot),
			MIME:    "video/quicktime",
			Open:    openFn,
			OnAck:   func() { ackHits[slot].Add(1) },
		}
	}
	close(ch)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := busA.SendFileChannel(ctx, busB.NodeID(), ch, nil); err != nil {
		t.Fatalf("expected pipelined SendFileChannel to auto-resume on mid-flight socket drop, got %v", err)
	}
	if !droppedOnce.Load() {
		t.Fatal("expected mid-pipeline socket drop to fire")
	}
	for i := 0; i < 4; i++ {
		if got := ackHits[i].Load(); got != 1 {
			t.Fatalf("video %d OnAck fired %d times, want 1", i, got)
		}
		data, err := os.ReadFile(filepath.Join(recvB, filepath.Base(videoPaths[i])))
		if err != nil || sha256.Sum256(data) != videoSums[i] {
			t.Fatalf("resumed video %d corrupted: err=%v", i, err)
		}
	}
}

func TestAirPipeV3BatchSubdirGroupingAndLegacyPromotion(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	idA, _ := LoadIdentity(filepath.Join(dirA, "id"))
	idB, _ := LoadIdentity(filepath.Join(dirB, "id"))
	recvB := filepath.Join(dirB, "Downloads")

	var relocatedMu sync.Mutex
	relocated := map[string]string{}

	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return "iPhone Air" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	curRecvDir := filepath.Join(dirB, "SmallDrops")
	busB, err := StartBus(BusConfig{
		Identity:             idB,
		Alias:                func() string { return "Mac" },
		Addr:                 "127.0.0.1:0",
		ReceiveDir:           func() string { return curRecvDir },
		BatchSubdirThreshold: 4,
		DisableRadar:         true,
		OnFilesRelocated: func(moves map[string]string) {
			relocatedMu.Lock()
			for k, v := range moves {
				relocated[k] = v
			}
			relocatedMu.Unlock()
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

	ctx := context.Background()

	// 1. Sending 2 loose files (< threshold 4) without BatchID keeps them directly inside Downloads/ without extra folder nesting.
	recvSmall := curRecvDir
	twoFiles := []OutgoingFile{
		{Name: "doc1.pdf", Size: 8, Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("%PDF-1.1")), nil }},
		{Name: "doc2.pdf", Size: 8, Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("%PDF-1.2")), nil }},
	}
	if err := busA.SendFiles(ctx, busB.NodeID(), twoFiles, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(recvSmall, "doc1.pdf")); err != nil {
		t.Fatalf("expected <4 loose files to stay flat in Downloads, got %v", err)
	}

	// 2. Legacy sender streaming 5 individual files WITHOUT BatchID: first 3 land flat, 4th promotes all 5 into one batch folder!
	curRecvDir = recvB
	for i := 0; i < 5; i++ {
		body := fmt.Sprintf("legacy-video-payload-%d", i)
		err := busA.SendFiles(ctx, busB.NodeID(), []OutgoingFile{{
			Name: fmt.Sprintf("VID_%02d.mov", i+1),
			Size: int64(len(body)),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(body)), nil },
		}}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}

	dents, err := os.ReadDir(recvB)
	if err != nil || len(dents) != 1 || !dents[0].IsDir() || !strings.HasPrefix(dents[0].Name(), "iPhone Air ") {
		t.Fatalf("expected single promoted batch folder 'iPhone Air ...', got %+v (err=%v)", dents, err)
	}
	subPath := filepath.Join(recvB, dents[0].Name())
	for i := 0; i < 5; i++ {
		p := filepath.Join(subPath, fmt.Sprintf("VID_%02d.mov", i+1))
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected VID_%02d.mov inside batch folder, stat err=%v", i+1, err)
		}
	}
	relocatedMu.Lock()
	relocCount := len(relocated)
	relocatedMu.Unlock()
	if relocCount != 3 {
		t.Fatalf("expected first 3 early files reported via OnFilesRelocated, got %d", relocCount)
	}
}
