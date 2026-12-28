package airpipe

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAirPipeFullDuplexPreemptionAndCrossDialTieBreak(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()

	idA, err := LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	clipTextOnB := make(chan string, 4)
	clipImgOnA := make(chan []byte, 2)
	fileOnB := make(chan ReceivedFile, 2)
	fileOnA := make(chan ReceivedFile, 2)

	busA, err := StartBus(BusConfig{
		Identity:       idA,
		Alias:          func() string { return "MacBook-Pro" },
		Model:          "Mac17,8",
		Platform:       "macOS",
		Addr:           "127.0.0.1:0",
		ReceiveDir:     func() string { return filepath.Join(dirA, "downloads") },
		DisableRadar:   true,
		OnClipImage:    func(_ PeerInfo, png []byte) { clipImgOnA <- png },
		OnFileReceived: func(_ PeerInfo, rf ReceivedFile) { fileOnA <- rf },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := StartBus(BusConfig{
		Identity:       idB,
		Alias:          func() string { return "iPhone-Air" },
		Model:          "iPhone18,4",
		Platform:       "iOS",
		Addr:           "127.0.0.1:0",
		ReceiveDir:     func() string { return filepath.Join(dirB, "downloads") },
		DisableRadar:   true,
		OnClipText:     func(_ PeerInfo, txt string) { clipTextOnB <- txt },
		OnFileReceived: func(_ PeerInfo, rf ReceivedFile) { fileOnB <- rf },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	// Trigger simultaneous cross-dial from BOTH sides at once -> verify deterministic convergence to 1 tunnel!
	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	busB.ConnectEndpoint("127.0.0.1", busA.Port())

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if busA.PeerCount() == 1 && busB.PeerCount() == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if busA.PeerCount() != 1 || busB.PeerCount() != 1 {
		t.Fatalf("expected 1 converged tunnel on each side, got A=%d B=%d", busA.PeerCount(), busB.PeerCount())
	}

	ctx := context.Background()

	// Stream a multi-MB binary payload A -> B AND B -> A simultaneously over the SAME TLS 1.3 socket
	// while firing a high-priority clipboard text push in the middle!
	blobA := bytes.Repeat([]byte("A-to-B-64KB-multiplexed-stream-"), 16384) // ~512 KB
	blobB := bytes.Repeat([]byte("B-to-A-reverse-duplex-stream-"), 16384)

	errCh := make(chan error, 3)
	go func() {
		errCh <- busA.SendFiles(ctx, NodeID{}, []OutgoingFile{{
			Name: "video-clip.mov",
			Size: int64(len(blobA)),
			MIME: "video/quicktime",
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(blobA)), nil },
		}}, nil)
	}()
	go func() {
		errCh <- busB.SendFiles(ctx, NodeID{}, []OutgoingFile{{
			Name:      "photo.heic",
			Size:      int64(len(blobB)),
			MIME:      "image/heic",
			Clipboard: true,
			Open:      func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(blobB)), nil },
		}}, nil)
	}()
	go func() {
		errCh <- busA.PushClipText(ctx, NodeID{}, "实时抢占剪贴板 994812", false)
	}()

	for i := 0; i < 3; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent transfer error: %v", err)
		}
	}

	if got := <-clipTextOnB; got != "实时抢占剪贴板 994812" {
		t.Fatalf("unexpected clip text: %q", got)
	}
	rfB := <-fileOnB
	savedB, err := os.ReadFile(rfB.Path)
	if err != nil || !bytes.Equal(savedB, blobA) {
		t.Fatalf("A->B file corrupted: err=%v len=%d", err, len(savedB))
	}
	rfA := <-fileOnA
	savedA, err := os.ReadFile(rfA.Path)
	if err != nil || !bytes.Equal(savedA, blobB) || !rfA.Clipboard {
		t.Fatalf("B->A file corrupted: err=%v len=%d clip=%v", err, len(savedA), rfA.Clipboard)
	}

	// Verify clipboard PNG image streaming B -> A + wire-level anti-echo suppression
	fakePNG := bytes.Repeat([]byte{0x89, 'P', 'N', 'G', 1, 2, 3, 4}, 25000) // 200 KB (>3 chunks)
	if err := busB.PushClipImage(ctx, NodeID{}, fakePNG, false); err != nil {
		t.Fatalf("PushClipImage failed: %v", err)
	}
	gotPNG := <-clipImgOnA
	if !bytes.Equal(gotPNG, fakePNG) {
		t.Fatalf("clipboard PNG mismatch: got %d bytes", len(gotPNG))
	}
	// If A's auto-watcher tries to echo that received PNG back to B, Bus must return ErrEchoSuppressed!
	if err := busA.PushClipImage(ctx, NodeID{}, fakePNG, true); err != ErrEchoSuppressed {
		t.Fatalf("expected ErrEchoSuppressed on auto-echo of received PNG, got %v", err)
	}
	// If B's auto-watcher tries to echo the received text back to A, Bus must return ErrEchoSuppressed!
	if err := busB.PushClipText(ctx, NodeID{}, "实时抢占剪贴板 994812\r\n", true); err != ErrEchoSuppressed {
		t.Fatalf("expected ErrEchoSuppressed on auto-echo of received text, got %v", err)
	}
}

func TestEndpointTierPrefersPhysicalLANOverLinkLocalAndVPN(t *testing.T) {
	lanNet := InterfaceNetwork{
		IP: net.IPv4(192, 168, 3, 181),
		IPNet: &net.IPNet{
			IP:   net.IPv4(192, 168, 3, 0),
			Mask: net.CIDRMask(24, 32),
		},
	}
	nets := []InterfaceNetwork{lanNet}

	tierLoop := endpointTierWithNets("127.0.0.1", nets)
	tierAWDL := endpointTierWithNets("fe80::1%awdl0", nets)
	tierLLW := endpointTierWithNets("fe80::2%llw0", nets)
	tierLAN := endpointTierWithNets("192.168.3.18", nets)
	tierRoutedPriv := endpointTierWithNets("10.20.30.40", nets)
	tierOverlay := endpointTierWithNets("100.65.117.57", nets)
	tierLinkLocal := endpointTierWithNets("169.254.123.72", nets)
	tierIPv6LL := endpointTierWithNets("fe80::1%en0", nets)

	if !(tierLoop > tierAWDL && tierAWDL == tierLLW && tierAWDL > tierLAN && tierLAN > tierRoutedPriv && tierRoutedPriv > tierOverlay && tierOverlay > tierLinkLocal) {
		t.Fatalf("unexpected tier order: loop=%d awdl=%d lan=%d priv=%d overlay=%d ll=%d",
			tierLoop, tierAWDL, tierLAN, tierRoutedPriv, tierOverlay, tierLinkLocal)
	}
	if tierLinkLocal != 0 || tierIPv6LL != 0 {
		t.Fatalf("expected non-AWDL link-local tier 0, got v4=%d v6=%d", tierLinkLocal, tierIPv6LL)
	}
}

func TestSameTierDualStackRedialNeverDropsHealthySessionOrTransfer(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	idA, err := LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}
	// Ensure idSmall < idLarge so idSmall owns the outbound tie-breaker (matching Mac mini -> MacBook).
	idSmall, idLarge := idA, idB
	dirSmall, dirLarge := dirA, dirB
	if bytes.Compare(idA.ID[:], idB.ID[:]) > 0 {
		idSmall, idLarge = idB, idA
		dirSmall, dirLarge = dirB, dirA
	}

	busSmall, err := StartBus(BusConfig{
		Identity:     idSmall,
		Alias:        func() string { return "Mac mini" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirSmall, "dl") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busSmall.Stop()

	busLarge, err := StartBus(BusConfig{
		Identity:     idLarge,
		Alias:        func() string { return "MacBook" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirLarge, "dl") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busLarge.Stop()

	// Establish initial healthy connection initiated by the smaller-ID owner.
	busSmall.ConnectEndpoint("127.0.0.1", busLarge.Port())
	deadline := time.Now().Add(3 * time.Second)
	for (len(busSmall.Peers()) == 0 || len(busLarge.Peers()) == 0) && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if len(busSmall.Peers()) == 0 || len(busLarge.Peers()) == 0 {
		t.Fatal("initial handshake did not complete")
	}

	busLarge.mu.Lock()
	origLargeSess := busLarge.sessions[idSmall.ID]
	busLarge.mu.Unlock()
	busSmall.mu.Lock()
	origSmallSess := busSmall.sessions[idLarge.ID]
	busSmall.mu.Unlock()
	if origLargeSess == nil || origSmallSess == nil {
		t.Fatal("missing initial sessions")
	}

	// Simulate a dual-stack radar sweep where the smaller-ID owner dials a second same-tier
	// TCP+TLS connection directly into the already-healthy receiver.
	for i := 0; i < 3; i++ {
		rawConn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", busLarge.Port()), 2*time.Second)
		if dialErr != nil {
			t.Fatalf("duplicate dial %d failed: %v", i, dialErr)
		}
		busSmall.admitExternalConn(rawConn, true, "127.0.0.1")
		time.Sleep(40 * time.Millisecond)
	}

	busLarge.mu.Lock()
	curLargeSess := busLarge.sessions[idSmall.ID]
	busLarge.mu.Unlock()
	busSmall.mu.Lock()
	curSmallSess := busSmall.sessions[idLarge.ID]
	busSmall.mu.Unlock()

	if curLargeSess != origLargeSess {
		t.Fatal("same-tier duplicate redial replaced healthy inbound session on receiver")
	}
	if curSmallSess != origSmallSess {
		t.Fatal("same-tier duplicate redial replaced healthy outbound session on sender")
	}
	if origLargeSess.retiring.Load() || origSmallSess.retiring.Load() {
		t.Fatal("healthy sessions must not be retired by same-tier duplicate redials")
	}
}
