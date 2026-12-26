package airpipe

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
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
