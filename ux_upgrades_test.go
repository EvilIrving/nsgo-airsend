package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"work.onecat.airsend/internal/airpipe"
)

func makeSamplePNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestSensitiveClipboardFilterAndManualEndpointParser(t *testing.T) {
	sensitive := []core.ClipboardItem{
		{
			Representations: []core.ClipboardRepresentation{
				{Type: "public.utf8-plain-text", Data: []byte("s3cr3t-password")},
				{Type: "org.nspasteboard.ConcealedType", Data: []byte{}},
			},
		},
	}
	if !isSensitiveClipboardItems(sensitive) {
		t.Fatal("expected ConcealedType clipboard item to be flagged sensitive")
	}

	onePass := []core.ClipboardItem{
		{
			Representations: []core.ClipboardRepresentation{
				{Type: "com.agilebits.onepassword", Data: []byte("1")},
			},
		},
	}
	if !isSensitiveClipboardItems(onePass) {
		t.Fatal("expected 1Password clipboard item to be flagged sensitive")
	}

	normal := []core.ClipboardItem{
		{
			Representations: []core.ClipboardRepresentation{
				{Type: "public.utf8-plain-text", Data: []byte("hello world")},
			},
		},
	}
	if isSensitiveClipboardItems(normal) {
		t.Fatal("ordinary plain text should not be flagged sensitive")
	}

	if got := extractSingleURL("https://airsend.onecat.work/docs"); got != "https://airsend.onecat.work/docs" {
		t.Fatalf("extractSingleURL valid = %q", got)
	}
	if got := extractSingleURL("visit https://airsend.onecat.work now"); got != "" {
		t.Fatalf("expected multi-word text to not be treated as standalone URL, got %q", got)
	}
	if got := extractSingleURL("javascript:alert(1)"); got != "" {
		t.Fatalf("expected non-http scheme rejected, got %q", got)
	}

	host, port, ok := parseManualEndpoint("192.168.1.42")
	if !ok || host != "192.168.1.42" || port != airpipe.DefaultPort {
		t.Fatalf("parseManualEndpoint bare IP = (%q, %d, %v)", host, port, ok)
	}
	host, port, ok = parseManualEndpoint("100.88.1.9:54000")
	if !ok || host != "100.88.1.9" || port != 54000 {
		t.Fatalf("parseManualEndpoint ip:port = (%q, %d, %v)", host, port, ok)
	}
	if _, _, ok := parseManualEndpoint("not valid"); ok {
		t.Fatal("expected invalid endpoint with space rejected")
	}
}

func TestClipboardFileTargetSplitAndLastTargetMemory(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless multi-peer target split test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var instA *airApp
	appA := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		instA = newAirApp(cx)
		return instA.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, ClipboardItems: true, ClipboardFiles: true}), nsgotest.Size(430, 540))

	dirA, dirB, dirC := t.TempDir(), t.TempDir(), t.TempDir()
	idA, _ := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	idB, _ := airpipe.LoadIdentity(filepath.Join(dirB, "id"))
	idC, _ := airpipe.LoadIdentity(filepath.Join(dirC, "id"))

	clipB := make(chan string, 4)
	clipC := make(chan string, 4)
	fileB := make(chan airpipe.ReceivedFile, 4)
	fileC := make(chan airpipe.ReceivedFile, 4)

	busA, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Mac" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
		OnPeersChanged: func(list []airpipe.PeerInfo) {
			instA.cx.Post(func() { instA.onPeersUpdated(list) })
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:       idB,
		Alias:          func() string { return "iPhone" },
		Addr:           "127.0.0.1:0",
		ReceiveDir:     func() string { return filepath.Join(dirB, "dl") },
		DisableRadar:   true,
		OnClipText:     func(_ airpipe.PeerInfo, txt string) { clipB <- txt },
		OnFileReceived: func(_ airpipe.PeerInfo, rf airpipe.ReceivedFile) { fileB <- rf },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	busC, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:       idC,
		Alias:          func() string { return "Pixel" },
		Addr:           "127.0.0.1:0",
		ReceiveDir:     func() string { return filepath.Join(dirC, "dl") },
		DisableRadar:   true,
		OnClipText:     func(_ airpipe.PeerInfo, txt string) { clipC <- txt },
		OnFileReceived: func(_ airpipe.PeerInfo, rf airpipe.ReceivedFile) { fileC <- rf },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busC.Stop()

	instA.busMu.Lock()
	instA.bus = busA
	instA.busMu.Unlock()

	appA.Post(func() {
		instA.trustPeer(idB.ID.Hex(), "iPhone")
		instA.trustPeer(idC.ID.Hex(), "Pixel")
	})
	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	busA.ConnectEndpoint("127.0.0.1", busC.Port())
	appA.WaitFor("id:peer-"+idB.ID.Hex(), 3*time.Second)
	appA.WaitFor("id:peer-"+idC.ID.Hex(), 3*time.Second)

	// Select iPhone (B) on top bar pills for file sending
	appA.Press("id:peer-" + idB.ID.Hex())
	appA.Settle()

	if got := instA.prefs.GetUntracked().LastTargetHex; got != idB.ID.Hex() {
		t.Fatalf("expected LastTargetHex=%q persisted, got %q", idB.ID.Hex(), got)
	}

	// Send a file: goes ONLY to B (iPhone)
	doc := filepath.Join(dirA, "spec.txt")
	_ = os.WriteFile(doc, []byte("only-for-iphone"), 0o644)
	appA.Post(func() {
		instA.sendLocalPaths([]string{doc}, false, false)
	})
	var gotB airpipe.ReceivedFile
	appA.WaitUntil(3*time.Second, func() bool {
		select {
		case gotB = <-fileB:
			return true
		default:
			return false
		}
	})
	if gotB.Name != "spec.txt" {
		t.Fatalf("unexpected file on B: %+v", gotB)
	}
	time.Sleep(80 * time.Millisecond)
	if len(fileC) != 0 {
		t.Fatalf("expected file NOT sent to C, got %d", len(fileC))
	}

	// Auto clipboard sync (ManualSingleTarget=false): reaches BOTH B and C!
	appA.Post(func() {
		instA.pushTextNow("shared-clipboard-note", false, true)
	})
	var gotClipB, gotClipC string
	appA.WaitUntil(3*time.Second, func() bool {
		if gotClipB == "" {
			select {
			case gotClipB = <-clipB:
			default:
			}
		}
		if gotClipC == "" {
			select {
			case gotClipC = <-clipC:
			default:
			}
		}
		return gotClipB != "" && gotClipC != ""
	})
	if gotClipB != "shared-clipboard-note" || gotClipC != "shared-clipboard-note" {
		t.Fatalf("unexpected auto clip sync: B=%q C=%q", gotClipB, gotClipC)
	}

	// Simulate reconnect: selectedHex clears while offline and auto-restores LastTargetHex when B returns
	appA.Post(func() {
		instA.onPeersUpdated(nil)
	})
	appA.Settle()
	if got := instA.selectedHex.GetUntracked(); got != "" {
		t.Fatalf("expected selectedHex cleared when offline, got %q", got)
	}
	appA.Post(func() {
		instA.onPeersUpdated(busA.Peers())
	})
	appA.Settle()
	if got := instA.selectedHex.GetUntracked(); got != idB.ID.Hex() {
		t.Fatalf("expected LastTargetHex %q restored on reconnect, got %q", idB.ID.Hex(), got)
	}
}

func TestConsecutiveTransfersQueueWithoutCancelingInFlight(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless transfer queue test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var instA *airApp
	appA := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		instA = newAirApp(cx)
		return instA.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(430, 540))

	dirA, dirB := t.TempDir(), t.TempDir()
	idA, _ := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	idB, _ := airpipe.LoadIdentity(filepath.Join(dirB, "id"))

	gotFiles := make(chan string, 8)
	busA, _ := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Mac" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
		OnPeersChanged: func(list []airpipe.PeerInfo) {
			instA.cx.Post(func() { instA.onPeersUpdated(list) })
		},
	})
	defer busA.Stop()
	busB, _ := airpipe.StartBus(airpipe.BusConfig{
		Identity:       idB,
		Alias:          func() string { return "Phone" },
		Addr:           "127.0.0.1:0",
		ReceiveDir:     func() string { return filepath.Join(dirB, "dl") },
		DisableRadar:   true,
		OnFileReceived: func(_ airpipe.PeerInfo, rf airpipe.ReceivedFile) { gotFiles <- rf.Name },
	})
	defer busB.Stop()

	instA.busMu.Lock()
	instA.bus = busA
	instA.busMu.Unlock()
	appA.Post(func() {
		instA.trustPeer(idB.ID.Hex(), "Phone")
	})
	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	appA.WaitFor("id:peer-"+idB.ID.Hex(), 3*time.Second)

	f1 := filepath.Join(dirA, "first.bin")
	f2 := filepath.Join(dirA, "second.bin")
	_ = os.WriteFile(f1, bytes.Repeat([]byte("A"), 256<<10), 0o644)
	_ = os.WriteFile(f2, bytes.Repeat([]byte("B"), 256<<10), 0o644)

	// Trigger two separate sends back-to-back: both must complete without cancelling the first!
	appA.Post(func() {
		instA.sendLocalPaths([]string{f1}, false, false)
		instA.sendLocalPaths([]string{f2}, false, false)
	})

	seen := map[string]bool{}
	appA.WaitUntil(4*time.Second, func() bool {
		for {
			select {
			case name := <-gotFiles:
				seen[name] = true
			default:
				return len(seen) >= 2
			}
		}
	})
	if !seen["first.bin"] || !seen["second.bin"] {
		t.Fatalf("unexpected received files: %+v", seen)
	}
}

func TestFeedBatchAggregationUndoPreviewThumbnailAndSettingsRename(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless UX feed & settings test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(390, 780))

	// Recent feed defaults to expanded!
	if !inst.prefs.GetUntracked().ShowRecent {
		t.Fatal("expected ShowRecent to default to true")
	}

	// 1. Incoming URL text renders Open Link action
	peer := airpipe.PeerInfo{Alias: "MacBook Pro"}
	app.Post(func() {
		inst.onRemoteClipTextReq(peer, airpipe.ClipTextRequest{Text: "https://airsend.onecat.work"})
	})
	app.Settle()
	feed := inst.feed.GetUntracked()
	if len(feed) != 1 || feed[0].URL != "https://airsend.onecat.work" {
		t.Fatalf("expected URL detected in feed item, got %+v", feed)
	}
	app.WaitFor("id:act-open-url-"+feed[0].ID, 2*time.Second)

	// 2. Incoming image generates thumbnail that survives mobile sandbox reclaim, and clicking row opens preview sheet
	recvDir := t.TempDir()
	imgPath := filepath.Join(recvDir, "photo.png")
	_ = os.WriteFile(imgPath, makeSamplePNG(400, 300), 0o644)
	app.Post(func() {
		inst.recordIncomingFile(peer, airpipe.ReceivedFile{
			Name: "photo.png",
			Path: imgPath,
			Size: 1200,
		})
	})
	app.Settle()
	imgItem := inst.feed.GetUntracked()[0]
	if imgItem.ThumbPath == "" {
		t.Fatal("expected image thumbnail generated")
	}
	app.Post(func() {
		inst.reclaimMigratedSandboxFiles(recvDir, imgPath)
	})
	app.Settle()
	afterReclaim := inst.feed.GetUntracked()[0]
	if afterReclaim.Path != "" {
		t.Fatalf("expected sandbox Path cleared after reclaim, got %q", afterReclaim.Path)
	}
	if afterReclaim.ThumbPath == "" {
		t.Fatal("expected ThumbPath retained after sandbox reclaim")
	}
	// Action buttons stay usable via ThumbPath and tapping row opens preview sheet
	app.WaitFor("id:act-share-"+afterReclaim.ID, 2*time.Second)
	app.Press("id:feed-body-" + afterReclaim.ID)
	app.WaitFor("id:image-preview-sheet", 2*time.Second)
	app.Press("id:btn-close-preview")
	app.Settle()

	// 3. Multi-file batch collapses into 1 expandable row instead of flushing earlier history
	batchDir := t.TempDir()
	var rfs []airpipe.ReceivedFile
	for i := 1; i <= 4; i++ {
		p := filepath.Join(batchDir, "doc-"+string(rune('0'+i))+".pdf")
		_ = os.WriteFile(p, []byte("pdf"), 0o644)
		rfs = append(rfs, airpipe.ReceivedFile{Name: filepath.Base(p), Path: p, Size: 1024})
	}
	app.Post(func() {
		inst.onRemoteFileBatch(peer, rfs)
	})
	app.Settle()
	gotFeed := inst.feed.GetUntracked()
	if len(gotFeed) != 3 {
		t.Fatalf("expected batch aggregated into 1 row (total 3 feed items), got %d", len(gotFeed))
	}
	batchItem := gotFeed[0]
	if batchItem.BatchCount != 4 || len(batchItem.BatchChildren) != 4 {
		t.Fatalf("unexpected batch item metadata: %+v", batchItem)
	}
	app.Press("id:feed-body-" + batchItem.ID)
	app.WaitFor("id:batch-children-"+batchItem.ID, 2*time.Second)

	// 4. Undo feed removal and clear
	app.Post(func() {
		inst.removeFeedItem(batchItem.ID)
	})
	app.Settle()
	if len(inst.feed.GetUntracked()) != 2 {
		t.Fatalf("expected 2 items after delete, got %d", len(inst.feed.GetUntracked()))
	}
	// Press Undo button inside toast
	if app.Exists("text:撤销") {
		app.Press("text:撤销")
	} else {
		app.Press("text:Undo")
	}
	app.Settle()
	if len(inst.feed.GetUntracked()) != 3 {
		t.Fatalf("expected 3 items restored after undo, got %d", len(inst.feed.GetUntracked()))
	}

	// 5. Device rename in Settings persists immediately
	var savedAlias atomic.Value
	app.Press("id:btn-settings")
	app.WaitFor("id:input-device-alias", 2*time.Second)
	app.Post(func() {
		inst.aliasDraft.Set("Cain Pixel")
		inst.saveDeviceAlias()
		savedAlias.Store(inst.prefs.GetUntracked().Alias)
	})
	app.Settle()
	if got, _ := savedAlias.Load().(string); got != "Cain Pixel" {
		t.Fatalf("expected alias saved as %q, got %q", "Cain Pixel", got)
	}
}

func TestTransferSpeedMeterComputesThroughputAndETA(t *testing.T) {
	var m transferSpeedMeter
	t0 := time.Now()
	bps, eta := m.Sample("out:video.mp4", 0, 100<<20, t0)
	if bps != 0 || eta != 0 {
		t.Fatalf("initial sample should be zero, got bps=%d eta=%d", bps, eta)
	}
	bps, eta = m.Sample("out:video.mp4", 20<<20, 100<<20, t0.Add(1*time.Second))
	if bps < 18<<20 || bps > 22<<20 {
		t.Fatalf("expected ~20 MiB/s throughput, got %d B/s", bps)
	}
	if eta < 3 || eta > 5 {
		t.Fatalf("expected ~4s ETA for remaining 80 MiB, got %ds", eta)
	}
}

func TestTrustedCircleIsolatesUntrustedPeersAtProtocolAndUILayer(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless trust isolation test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var instA *airApp
	appA := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		instA = newAirApp(cx)
		return instA.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(430, 540))

	dirA, dirB := t.TempDir(), t.TempDir()
	idA, _ := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	idB, _ := airpipe.LoadIdentity(filepath.Join(dirB, "id"))

	inA := make(chan string, 4)
	inB := make(chan string, 4)

	busA, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:      idA,
		Alias:         func() string { return "My Mac" },
		Addr:          "127.0.0.1:0",
		ReceiveDir:    func() string { return filepath.Join(dirA, "dl") },
		AutoAccept:    instA.autoAtomic.Load,
		CanAcceptPeer: instA.canAcceptPeer,
		DisableRadar:  true,
		OnPeersChanged: func(list []airpipe.PeerInfo) {
			instA.cx.Post(func() { instA.onPeersUpdated(list) })
		},
		OnClipTextReq: func(p airpipe.PeerInfo, req airpipe.ClipTextRequest) {
			inA <- req.Text
			if req.Ack != nil {
				req.Ack(nil)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idB,
		Alias:        func() string { return "Cafe Stranger" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirB, "dl") },
		DisableRadar: true,
		OnClipText:   func(_ airpipe.PeerInfo, txt string) { inB <- txt },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	instA.busMu.Lock()
	instA.bus = busA
	instA.busMu.Unlock()

	busA.ConnectEndpoint("127.0.0.1", busB.Port())

	// Untrusted peer appears in inline trust banner, NOT as an active send target pill
	appA.WaitFor("id:banner-trust-"+idB.ID.Hex(), 3*time.Second)
	if appA.Exists("id:peer-" + idB.ID.Hex()) {
		t.Fatal("untrusted stranger must not appear as active send pill")
	}

	// Stranger attempting to push clipboard into A must be rejected at protocol layer ("peer not trusted")
	if err := busB.PushClipTextWait(t.Context(), idA.ID, "spam-from-stranger", false); err == nil {
		t.Fatal("expected protocol rejection when untrusted peer pushes clipboard text")
	}
	if len(inA) != 0 {
		t.Fatalf("untrusted clipboard payload leaked into A: %d", len(inA))
	}

	// A's broadcast auto-clipboard must NOT leak to untrusted stranger B
	_ = busA.PushClipText(t.Context(), airpipe.NodeID{}, "my-private-clipboard", true)
	time.Sleep(80 * time.Millisecond)
	if len(inB) != 0 {
		t.Fatalf("broadcast clipboard leaked to untrusted peer B: %d", len(inB))
	}

	// Trust peer once -> banner disappears, peer enters active bar, bidirectional sync succeeds immediately
	appA.Press("id:btn-trust-" + idB.ID.Hex())
	appA.WaitFor("id:peer-"+idB.ID.Hex(), 3*time.Second)

	if err := busB.PushClipTextWait(t.Context(), idA.ID, "trusted-hello", false); err != nil {
		t.Fatalf("expected trusted peer push to succeed, got %v", err)
	}
	select {
	case got := <-inA:
		if got != "trusted-hello" {
			t.Fatalf("unexpected text on A: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for trusted text on A")
	}

	// Revoking trust blocks inbound again immediately
	appA.Post(func() { instA.untrustPeer(idB.ID.Hex()) })
	appA.Settle()
	if err := busB.PushClipTextWait(t.Context(), idA.ID, "after-untrust", false); err == nil {
		t.Fatal("expected rejection after untrusting peer")
	}
}

func TestMobileShareTargetSheetDirectPickAndSend(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless mobile share target sheet test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS}), nsgotest.Size(390, 780))

	dirA, dirB, dirC := t.TempDir(), t.TempDir(), t.TempDir()
	idA, _ := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	idB, _ := airpipe.LoadIdentity(filepath.Join(dirB, "id"))
	idC, _ := airpipe.LoadIdentity(filepath.Join(dirC, "id"))

	gotB := make(chan string, 2)
	busA, _ := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idA,
		Alias:        func() string { return "iPhone" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
		OnPeersChanged: func(list []airpipe.PeerInfo) {
			inst.cx.Post(func() { inst.onPeersUpdated(list) })
		},
	})
	defer busA.Stop()
	busB, _ := airpipe.StartBus(airpipe.BusConfig{
		Identity:       idB,
		Alias:          func() string { return "MacBook Pro" },
		Addr:           "127.0.0.1:0",
		ReceiveDir:     func() string { return filepath.Join(dirB, "dl") },
		DisableRadar:   true,
		OnFileReceived: func(_ airpipe.PeerInfo, rf airpipe.ReceivedFile) { gotB <- rf.Name },
	})
	defer busB.Stop()
	busC, _ := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idC,
		Alias:        func() string { return "Mac mini" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirC, "dl") },
		DisableRadar: true,
	})
	defer busC.Stop()

	inst.busMu.Lock()
	inst.bus = busA
	inst.busMu.Unlock()

	app.Post(func() {
		inst.prefs.Update(func(p prefs) prefs { p.ManualSingleTarget = true; return p })
		inst.trustPeer(idB.ID.Hex(), "MacBook Pro")
		inst.trustPeer(idC.ID.Hex(), "Mac mini")
	})
	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	busA.ConnectEndpoint("127.0.0.1", busC.Port())
	app.WaitFor("id:mesh-picker", 3*time.Second)

	sharedFile := filepath.Join(dirA, "receipt.pdf")
	_ = os.WriteFile(sharedFile, []byte("%PDF-1.7"), 0o644)

	app.Post(func() {
		inst.handleSharedItems([]core.SharedItem{{Path: sharedFile, Name: "receipt.pdf", MIME: "application/pdf"}})
	})
	app.WaitFor("id:share-target-sheet", 2*time.Second)
	app.WaitFor("id:share-target-"+idB.ID.Hex(), 2*time.Second)
	app.Press("id:share-target-" + idB.ID.Hex())

	var gotName string
	app.WaitUntil(3*time.Second, func() bool {
		select {
		case gotName = <-gotB:
			return true
		default:
			return false
		}
	})
	if gotName != "receipt.pdf" {
		t.Fatalf("expected receipt.pdf delivered to MacBook Pro, got %q", gotName)
	}
	if inst.sharePickerOpen.GetUntracked() {
		t.Fatal("expected share target sheet closed after picking device")
	}
}

func TestFailedSendShowsRetryActionAndResends(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless send retry test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(430, 540))

	dirA, dirB := t.TempDir(), t.TempDir()
	idA, _ := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	idB, _ := airpipe.LoadIdentity(filepath.Join(dirB, "id"))

	var acceptB atomic.Bool
	acceptB.Store(false) // Initially paused on B to force a failure
	gotB := make(chan string, 2)

	busA, _ := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Mac" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
		OnPeersChanged: func(list []airpipe.PeerInfo) {
			inst.cx.Post(func() { inst.onPeersUpdated(list) })
		},
	})
	defer busA.Stop()
	busB, _ := airpipe.StartBus(airpipe.BusConfig{
		Identity:       idB,
		Alias:          func() string { return "Phone" },
		Addr:           "127.0.0.1:0",
		ReceiveDir:     func() string { return filepath.Join(dirB, "dl") },
		AutoAccept:     acceptB.Load,
		DisableRadar:   true,
		OnFileReceived: func(_ airpipe.PeerInfo, rf airpipe.ReceivedFile) { gotB <- rf.Name },
	})
	defer busB.Stop()

	inst.busMu.Lock()
	inst.bus = busA
	inst.busMu.Unlock()
	app.Post(func() { inst.trustPeer(idB.ID.Hex(), "Phone") })
	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	app.WaitFor("id:peer-"+idB.ID.Hex(), 3*time.Second)

	doc := filepath.Join(dirA, "retry-note.txt")
	_ = os.WriteFile(doc, []byte("retry-ok"), 0o644)
	app.Post(func() { inst.sendLocalPaths([]string{doc}, false, false) })

	// Error toast appears with Retry action
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("text:重试") || app.Exists("text:Retry")
	})

	// Resume receiver and click Retry without re-picking the file
	acceptB.Store(true)
	if app.Exists("text:重试") {
		app.Press("text:重试")
	} else {
		app.Press("text:Retry")
	}

	var gotName string
	app.WaitUntil(3*time.Second, func() bool {
		select {
		case gotName = <-gotB:
			return true
		default:
			return false
		}
	})
	if gotName != "retry-note.txt" {
		t.Fatalf("expected retry-note.txt delivered after retry, got %q", gotName)
	}
}
