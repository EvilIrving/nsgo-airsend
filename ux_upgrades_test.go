package main

import (
	"bytes"
	"fmt"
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

	handoffRemote := []core.ClipboardItem{
		{
			Representations: []core.ClipboardRepresentation{
				{Type: "public.utf8-plain-text", Data: []byte("handoff-echo")},
				{Type: "com.apple.is-remote-clipboard", Data: []byte{}},
			},
		},
	}
	if !isSensitiveClipboardItems(handoffRemote) {
		t.Fatal("expected macOS Handoff com.apple.is-remote-clipboard item to be suppressed")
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

	// Simulate brief disconnect: v5 preserves selectedHex for trusted devices (outbox-ready) and restores cleanly on reconnect
	appA.Post(func() {
		instA.onPeersUpdated(nil)
	})
	appA.Settle()
	if got := instA.selectedHex.GetUntracked(); got != idB.ID.Hex() {
		t.Fatalf("expected trusted selectedHex %q preserved during brief sleep/reconnect, got %q", idB.ID.Hex(), got)
	}
	appA.Post(func() {
		instA.onPeersUpdated(busA.Peers())
	})
	appA.Settle()
	if got := instA.selectedHex.GetUntracked(); got != idB.ID.Hex() {
		t.Fatalf("expected LastTargetHex %q preserved on reconnect, got %q", idB.ID.Hex(), got)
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
	// Reclaimed sandbox original must not expose dead share/copy buttons or leak 240px thumbnails as originals,
	// while tapping the row still opens the preview sheet via retained ThumbPath.
	if app.Exists("id:act-share-"+afterReclaim.ID) || app.Exists("id:act-copy-img-"+afterReclaim.ID) {
		t.Fatal("expected share and copy buttons hidden once original sandbox file is reclaimed")
	}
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

	// 5. Device rename in Settings opens on demand (zero idle input box!) and persists immediately
	var savedAlias atomic.Value
	app.Press("id:btn-settings")
	app.WaitFor("id:btn-edit-alias", 2*time.Second)
	if app.Exists("id:input-device-alias") || app.Exists("id:input-manual-addr") {
		t.Fatal("settings must not mount permanent idle text input boxes before the user clicks Rename or Connect via IP")
	}
	app.Press("id:btn-edit-alias")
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
	if app.Exists("id:input-device-alias") {
		t.Fatal("expected alias input box to collapse back after saving")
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

	// Enable strict mode ("Only receive from trusted devices") to verify full isolation when opted in.
	appA.Post(func() {
		instA.prefs.Update(func(p prefs) prefs {
			on := true
			p.RequireTrust = &on
			return p
		})
		instA.syncTrustSnapshot(instA.prefs.GetUntracked())
	})
	appA.Settle()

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
	app.WaitFor("id:peer-"+idB.ID.Hex(), 3*time.Second)
	app.WaitFor("id:peer-"+idC.ID.Hex(), 3*time.Second)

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

func TestDesktopPortalEdgeHitAndPlatformDock(t *testing.T) {
	if got := desktopPortalDockForOS(core.OSMacOS).Edge; got != core.PlaceTop {
		t.Fatalf("macOS portal dock edge = %v, want PlaceTop", got)
	}
	if got := desktopPortalDockForOS(core.OSWindows).Edge; got != core.PlaceRight {
		t.Fatalf("Windows portal dock edge = %v, want PlaceRight", got)
	}

	// MacBook notched display (VisibleFrame starts 38pt below Frame top):
	// island must fuse directly into the physical top edge at y=0.
	notchedMonitors := []core.DisplayInfo{{
		Main:         true,
		Frame:        core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 1512, Height: 982}},
		VisibleFrame: core.Bounds{Origin: core.Point{X: 0, Y: 38}, Size: core.Size{Width: 1512, Height: 900}},
	}}
	if inset := desktopNotchTopInset(core.OSMacOS, notchedMonitors); inset != 38 {
		t.Fatalf("notched MacBook topInset = %v, want 38", inset)
	}
	notchedOpts := desktopPortalPanelOptions(core.OSMacOS, notchedMonitors)
	if notchedOpts.Frame.Y != 0 || notchedOpts.Frame.Width <= 0 {
		t.Fatalf("notched MacBook panel should use exact top frame at y=0, got %+v", notchedOpts.Frame)
	}
	if pad := portalShadowPaddingFor(core.OSMacOS, 38); pad != (core.Edges{}) {
		t.Fatalf("notched MacBook portal should use zero shadow padding, got %+v", pad)
	}
	if notchedOpts.Width != 428 || notchedOpts.Height != 196 {
		t.Fatalf("notched MacBook portal should keep tight 428x196 bounds, got %vx%v", notchedOpts.Width, notchedOpts.Height)
	}

	// Mac mini / Mac Studio / external display without physical notch (standard 25pt menu bar):
	// must NOT fake a notch; falls back to docked standalone top floating pill.
	studioMonitors := []core.DisplayInfo{{
		Main:         true,
		Frame:        core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 2560, Height: 1440}},
		VisibleFrame: core.Bounds{Origin: core.Point{X: 0, Y: 25}, Size: core.Size{Width: 2560, Height: 1365}},
	}}
	if inset := desktopNotchTopInset(core.OSMacOS, studioMonitors); inset != 0 {
		t.Fatalf("non-notched Mac Studio topInset = %v, want 0", inset)
	}
	studioOpts := desktopPortalPanelOptions(core.OSMacOS, studioMonitors)
	if studioOpts.Dock.Edge != core.PlaceTop || studioOpts.Frame.Width != 0 {
		t.Fatalf("non-notched Mac Studio panel should dock as floating pill, got dock=%+v frame=%+v", studioOpts.Dock, studioOpts.Frame)
	}
	macFloatPad := portalShadowPaddingFor(core.OSMacOS, 0)
	if macFloatPad.Left < 16 || macFloatPad.Right < 16 || macFloatPad.Bottom < 22 {
		t.Fatalf("non-notched macOS floating island needs shadow-bleed padding >= blur radius, got %+v", macFloatPad)
	}
	if studioOpts.Width != 428+macFloatPad.Left+macFloatPad.Right || studioOpts.Height != 196+macFloatPad.Top+macFloatPad.Bottom {
		t.Fatalf("non-notched macOS portal bounds should include shadow padding, got %vx%v", studioOpts.Width, studioOpts.Height)
	}
	winPad := portalShadowPaddingFor(core.OSWindows, 0)
	if winPad.Left < 16 || winPad.Top < 16 || winPad.Bottom < 22 || winPad.Right != 0 {
		t.Fatalf("Windows right-edge island should reserve left/top/bottom shadow padding with flush right edge, got %+v", winPad)
	}

	mons := []core.DisplayInfo{
		{ID: "main", Main: true, Frame: core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 1440, Height: 900}}},
	}
	// macOS hits center top notch area, ignores corners and right edge.
	if !pointerHitsPortalEdge(core.OSMacOS, core.Point{X: 720, Y: 6}, mons) {
		t.Fatal("expected macOS center top edge to trigger portal")
	}
	if pointerHitsPortalEdge(core.OSMacOS, core.Point{X: 40, Y: 6}, mons) {
		t.Fatal("expected macOS top-left corner to not trigger portal")
	}
	if pointerHitsPortalEdge(core.OSMacOS, core.Point{X: 1436, Y: 450}, mons) {
		t.Fatal("expected macOS right edge to not trigger portal")
	}

	// Windows hits middle right edge, ignores top browser tab strip.
	if !pointerHitsPortalEdge(core.OSWindows, core.Point{X: 1435, Y: 450}, mons) {
		t.Fatal("expected Windows right-middle edge to trigger portal")
	}
	if pointerHitsPortalEdge(core.OSWindows, core.Point{X: 720, Y: 6}, mons) {
		t.Fatal("expected Windows top tab-bar area to not trigger portal")
	}

	// Hysteresis & dwell guard: accidental sweep, tiny jitter, or unsupported OS raw drag must never pop the portal.
	origDragInspect := inspectDragPasteboard
	defer func() { inspectDragPasteboard = origDragInspect }()

	// Unsupported OS drag pasteboard (Windows/Linux raw pointer drag, e.g. scrollbar drag) never pops portal automatically.
	inspectDragPasteboard = func() (bool, int64, bool) { return false, 0, false }
	var winIntent portalEdgeIntent
	winIntent.Feed(core.OSWindows, core.PointerEvent{Kind: core.PointerDown, Point: core.Point{X: 1200, Y: 450}, Time: 0}, mons)
	winIntent.Feed(core.OSWindows, core.PointerEvent{Kind: core.PointerDrag, Point: core.Point{X: 1438, Y: 450}, Time: 50 * time.Millisecond}, mons)
	if winIntent.Feed(core.OSWindows, core.PointerEvent{Kind: core.PointerDrag, Point: core.Point{X: 1438, Y: 450}, Time: 400 * time.Millisecond}, mons) {
		t.Fatal("raw pointer drag without OS drag-pasteboard verification must not pop edge portal")
	}

	var dragSeq int64 = 1
	inspectDragPasteboard = func() (bool, int64, bool) { return true, dragSeq, true }
	var intent portalEdgeIntent
	intent.Feed(core.OSMacOS, core.PointerEvent{Kind: core.PointerDown, Point: core.Point{X: 720, Y: 200}, Time: 100 * time.Millisecond}, mons)
	dragSeq = 2
	// Tiny jitter near top does not satisfy drag distance.
	if intent.Feed(core.OSMacOS, core.PointerEvent{Kind: core.PointerDrag, Point: core.Point{X: 720, Y: 185}, Time: 250 * time.Millisecond}, mons) {
		t.Fatal("short drag must not trigger portal")
	}
	// First entry into top edge zone starts dwell timer, does not pop immediately.
	if intent.Feed(core.OSMacOS, core.PointerEvent{Kind: core.PointerDrag, Point: core.Point{X: 720, Y: 6}, Time: 300 * time.Millisecond}, mons) {
		t.Fatal("instant entry into edge zone must wait for dwell threshold")
	}
	// After 80ms still waiting.
	if intent.Feed(core.OSMacOS, core.PointerEvent{Kind: core.PointerDrag, Point: core.Point{X: 722, Y: 5}, Time: 380 * time.Millisecond}, mons) {
		t.Fatal("80ms dwell must not trigger portal yet")
	}
	// After >=140ms dwell with >=36pt drag distance, portal activates cleanly.
	if !intent.Feed(core.OSMacOS, core.PointerEvent{Kind: core.PointerDrag, Point: core.Point{X: 722, Y: 5}, Time: 450 * time.Millisecond}, mons) {
		t.Fatal("expected >=140ms dwell after >=36pt drag to trigger portal")
	}
}

func TestExecutablePathSafetyAndTempOpenReceive(t *testing.T) {
	for _, p := range []string{"Setup.exe", "App.dmg", "release.apk", "run.sh", "install.msi", "script.ps1"} {
		if !isExecutableOrInstallerPath(p) {
			t.Fatalf("expected %q to be classified as executable/installer", p)
		}
	}
	for _, p := range []string{"photo.heic", "report.pdf", "clip.mp4", "notes.txt", "archive.zip"} {
		if isExecutableOrInstallerPath(p) {
			t.Fatalf("expected %q to not be classified as executable/installer", p)
		}
	}

	if nsgotest.Target() != "" {
		return
	}
	t.Setenv("AIRSEND_OFFLINE", "1")
	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(430, 540))

	stranger := airpipe.PeerInfo{ID: airpipe.NodeID{0xde, 0xad, 0xbe, 0xef}, Alias: "Stranger"}
	if inst.canAcceptPeer(stranger) {
		t.Fatal("expected untrusted peer rejected by default")
	}

	app.Post(func() { inst.enableTempOpenReceive(5 * time.Minute) })
	app.WaitFor("id:banner-temp-open", 2*time.Second)
	if !inst.canAcceptPeer(stranger) {
		t.Fatal("expected untrusted peer accepted while temp-open is active")
	}

	app.Press("id:btn-temp-open-close")
	app.WaitUntil(2*time.Second, func() bool { return !inst.isTempOpenReceiveActive() })
	if inst.canAcceptPeer(stranger) {
		t.Fatal("expected untrusted peer rejected again after closing temp-open")
	}
}

func TestBatchPhotoGridAndRecentPhotoStripAndDeepLink(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless mobile photo grid and recent strip test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "shot1.png")
	_ = os.WriteFile(imgPath, makeSamplePNG(24, 24), 0o644)

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(390, 844))

	peerID := airpipe.NodeID{0x11, 0x22, 0x33, 0x44}
	peerHex := peerID.Hex()
	app.Post(func() {
		inst.trustPeer(peerHex, "Studio Mac")
		inst.onPeersUpdated([]airpipe.PeerInfo{{ID: peerID, Alias: "Studio Mac", Platform: "macos"}})
		inst.recentPhotos.Set([]recentPhotoItem{
			{ID: "p1", ThumbPath: imgPath, Path: imgPath, Name: "shot1.png"},
		})
		inst.prependFeed(feedItem{
			ID:         "batch-img-1",
			Kind:       "image",
			Direction:  "in",
			PeerAlias:  "Studio Mac",
			Title:      "shot1.png 等 2 项",
			ThumbPath:  imgPath,
			BatchCount: 2,
			BatchChildren: []feedChild{
				{Title: "shot1.png", Path: imgPath, ThumbPath: imgPath, Kind: "image", Size: 120},
				{Title: "shot2.png", Path: imgPath, ThumbPath: imgPath, Kind: "image", Size: 140},
			},
			At: time.Now().Unix(),
		})
	})

	app.WaitFor("id:recent-photos-strip", 2*time.Second)
	app.WaitFor("id:recent-photo-p1", 2*time.Second)

	// Mobile cardless v4 stream renders multi-photo batch inline as a collage grid immediately (0 clicks to expand).
	app.WaitFor("id:batch-collage-batch-img-1-0", 2*time.Second)
	app.WaitFor("id:batch-collage-batch-img-1-1", 2*time.Second)

	// Android Direct Share deep link selects target peer.
	app.Post(func() {
		inst.selectedHex.Set("")
		inst.handleIncomingDeepLink("airsend://target/" + peerHex)
	})
	app.WaitUntil(2*time.Second, func() bool { return inst.selectedHex.GetUntracked() == peerHex })

	// Desktop-only settings must never leak onto Android.
	app.Press("id:btn-settings")
	app.WaitFor("id:settings-sheet", 2*time.Second)
	if app.Exists("id:switch-clip-sync") || app.Exists("id:switch-save-clip-img") || app.Exists("id:switch-context-menu") {
		t.Fatal("desktop-only settings leaked onto Android settings sheet")
	}
}

func TestTimedClipboardPause15mSuppressesSyncAndResumesCleanly(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless desktop timed clipboard pause test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var instA *airApp
	appA := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		instA = newAirApp(cx)
		return instA.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, ClipboardItems: true, ClipboardFiles: true}), nsgotest.Size(430, 540))

	dirA, dirB := t.TempDir(), t.TempDir()
	idA, _ := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	idB, _ := airpipe.LoadIdentity(filepath.Join(dirB, "id"))

	gotOnB := make(chan string, 4)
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
		Identity:     idB,
		Alias:        func() string { return "iPhone" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirB, "dl") },
		DisableRadar: true,
		OnClipText:   func(_ airpipe.PeerInfo, txt string) { gotOnB <- txt },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	instA.busMu.Lock()
	instA.bus = busA
	instA.busMu.Unlock()

	appA.Post(func() {
		instA.trustPeer(idB.ID.Hex(), "iPhone")
		instA.pollClipboardOnce()
	})
	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	appA.WaitFor("id:peer-"+idB.ID.Hex(), 3*time.Second)

	// 1. Activate 15-minute clipboard pause via the desktop hero quick button
	appA.WaitFor("id:btn-pause-clip-15m", 2*time.Second)
	appA.Press("id:btn-pause-clip-15m")
	appA.WaitFor("id:banner-clip-paused", 2*time.Second)
	appA.WaitFor("id:btn-send-clipboard", 2*time.Second)

	// 2. Copy private text locally while paused -> must NOT sync outbound
	appA.Post(func() {
		instA.cx.SetClipboard("private-api-secret")
	})
	appA.Settle()
	appA.Post(func() {
		instA.pollClipboardOnce()
	})
	appA.Settle()
	time.Sleep(80 * time.Millisecond)
	if len(gotOnB) != 0 {
		t.Fatalf("expected 0 outbound clipboard messages during 15m pause, got %d", len(gotOnB))
	}

	// 3. Incoming remote clipboard during pause stays in Recent feed without overwriting local pasteboard
	peerB := airpipe.PeerInfo{ID: idB.ID, Alias: "iPhone", Platform: "iOS"}
	appA.Post(func() {
		instA.onRemoteClipText(peerB, "remote-note-during-pause")
	})
	appA.Settle()
	if appA.Clipboard != "private-api-secret" {
		t.Fatalf("expected private local clipboard preserved during pause, got %q", appA.Clipboard)
	}
	feed := instA.feed.GetUntracked()
	if len(feed) == 0 || feed[0].Text != "remote-note-during-pause" {
		t.Fatalf("expected remote item recorded in Recent feed during pause, got %+v", feed)
	}

	// 4. Resume sync -> private clipboard copied during pause must NOT blast out, while subsequent new copies sync cleanly
	appA.Press("id:btn-resume-clip")
	appA.WaitForGone("id:banner-clip-paused", 2*time.Second)
	appA.Post(func() {
		instA.pollClipboardOnce()
	})
	appA.Settle()
	time.Sleep(80 * time.Millisecond)
	if len(gotOnB) != 0 {
		t.Fatalf("expected pre-resume clipboard not blasted on resume, got %d", len(gotOnB))
	}

	appA.Post(func() {
		instA.cx.SetClipboard("fresh-post-resume-copy")
	})
	appA.Settle()
	appA.Post(func() {
		instA.pollClipboardOnce()
	})
	appA.Settle()
	select {
	case txt := <-gotOnB:
		if txt != "fresh-post-resume-copy" {
			t.Fatalf("unexpected post-resume synced text: %q", txt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for post-resume clipboard sync")
	}
}

func TestIncomingClipboardImageAndFileRaceGuardPreservesFreshLocalCopy(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless incoming clipboard race guard test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, ClipboardItems: true, ClipboardFiles: true}), nsgotest.Size(430, 540))

	peer := airpipe.PeerInfo{ID: airpipe.NodeID{0x55, 0x66}, Alias: "iPhone 17 Pro", Platform: "iOS"}

	// Seed initial pasteboard changeCount at "baseline-text"
	app.Post(func() {
		inst.cx.SetClipboard("baseline-text")
		inst.pollClipboardOnce()
	})
	app.Settle()

	// 1. Normal incoming remote clipboard image (no local copy race) updates clipboard image and Recent feed
	png1 := makeSamplePNG(32, 32)
	app.Post(func() {
		inst.onRemoteClipImage(peer, png1)
	})
	app.WaitUntil(2*time.Second, func() bool {
		return len(inst.feed.GetUntracked()) == 1 && len(app.ClipboardImage) > 0
	})

	// 2. Race condition: user copies fresh local text right before a large remote clipboard image finishes arriving
	png2 := makeSamplePNG(48, 48)
	app.Post(func() {
		inst.cx.SetClipboard("fresh-local-copy-win")
	})
	app.Settle()
	// Note: pollClipboardOnce has NOT run yet when remote image arrives!
	app.Post(func() {
		inst.onRemoteClipImage(peer, png2)
	})
	app.WaitUntil(2*time.Second, func() bool {
		return len(inst.feed.GetUntracked()) == 2
	})
	app.Settle()

	if app.Clipboard != "fresh-local-copy-win" {
		t.Fatalf("race guard failed: incoming remote image overwrote fresh local text clipboard (%q)", app.Clipboard)
	}
	latestImg := inst.feed.GetUntracked()[0]
	if latestImg.Kind != "image" || latestImg.Path == "" {
		t.Fatalf("expected raced remote image still saved in Recent feed, got %+v", latestImg)
	}

	// 3. Race condition on incoming clipboard file: user copies fresh local text while clipboard file lands
	tmpFile := filepath.Join(t.TempDir(), "diagram.pdf")
	_ = os.WriteFile(tmpFile, []byte("%PDF-1.7"), 0o644)
	app.Post(func() {
		inst.pollClipboardOnce() // aligns changeCount to current state
	})
	app.Settle()
	app.Post(func() {
		inst.cx.SetClipboard("local-text-beats-remote-file")
	})
	app.Settle()
	app.Post(func() {
		inst.onRemoteFile(peer, airpipe.ReceivedFile{
			Name:      "diagram.pdf",
			Path:      tmpFile,
			Relative:  "diagram.pdf",
			Size:      8,
			Clipboard: true,
		})
	})
	app.WaitUntil(2*time.Second, func() bool {
		return len(inst.feed.GetUntracked()) == 3
	})
	app.Settle()
	if app.Clipboard != "local-text-beats-remote-file" || len(app.ClipboardFiles) != 0 {
		t.Fatalf("race guard failed: incoming clipboard file overwrote fresh local copy (clip=%q files=%v)", app.Clipboard, app.ClipboardFiles)
	}
	if got := inst.feed.GetUntracked()[0].Title; got != "diagram.pdf" {
		t.Fatalf("expected diagram.pdf recorded in Recent feed, got %q", got)
	}
}

func TestAndroidSendTextDeepLinkAndMobileLifecycleLowPower(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless Android PROCESS_TEXT deep link & lifecycle low-power test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid, Lifecycle: core.LifecycleActive}), nsgotest.Size(390, 844))

	dirA, dirB := t.TempDir(), t.TempDir()
	idA, _ := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	idB, _ := airpipe.LoadIdentity(filepath.Join(dirB, "id"))

	gotOnMac := make(chan string, 4)
	busA, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Pixel 9" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
		OnPeersChanged: func(list []airpipe.PeerInfo) {
			inst.cx.Post(func() { inst.onPeersUpdated(list) })
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idB,
		Alias:        func() string { return "MacBook Pro" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirB, "dl") },
		DisableRadar: true,
		OnClipText:   func(_ airpipe.PeerInfo, txt string) { gotOnMac <- txt },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	inst.busMu.Lock()
	inst.bus = busA
	inst.busMu.Unlock()

	app.Post(func() {
		inst.trustPeer(idB.ID.Hex(), "MacBook Pro")
	})
	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	app.WaitFor("id:peer-"+idB.ID.Hex(), 3*time.Second)

	// 1. Android PROCESS_TEXT deep link delivers URL-encoded highlighted text directly to Mac
	app.OpenLinks("airsend://send-text?text=%E9%80%89%E4%B8%AD%E6%96%87%E5%AD%97%20C%2B%2B%2020")
	select {
	case got := <-gotOnMac:
		if got != "选中文字 C++ 20" {
			t.Fatalf("unexpected PROCESS_TEXT payload delivered: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for airsend://send-text payload on Mac")
	}

	// 2. Mobile lifecycle transitions toggle bus.LowPowerMode() automatically
	if busA.LowPowerMode() {
		t.Fatal("expected LowPowerMode() false while LifecycleActive")
	}
	app.SetEnvironment(core.Environment{OS: core.OSAndroid, Lifecycle: core.LifecycleBackground})
	app.Settle()
	if !busA.LowPowerMode() {
		t.Fatal("expected LowPowerMode() true when mobile enters LifecycleBackground")
	}
	app.SetEnvironment(core.Environment{OS: core.OSAndroid, Lifecycle: core.LifecycleActive})
	app.Settle()
	if busA.LowPowerMode() {
		t.Fatal("expected LowPowerMode() restored to false when mobile returns to LifecycleActive")
	}
}

func TestUntrustedRequiresExplicitSelectionWhileTrustedSendsDirectly(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless trust target selection test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var instA *airApp
	appA := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		instA = newAirApp(cx)
		return instA.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, ClipboardItems: true}), nsgotest.Size(430, 540))

	dirA, dirU, dirT := t.TempDir(), t.TempDir(), t.TempDir()
	idA, _ := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	idU, _ := airpipe.LoadIdentity(filepath.Join(dirU, "id"))
	idT, _ := airpipe.LoadIdentity(filepath.Join(dirT, "id"))

	gotU := make(chan string, 4)
	gotT := make(chan string, 4)

	busA, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:      idA,
		Alias:         func() string { return "My Mac" },
		Addr:          "127.0.0.1:0",
		ReceiveDir:    func() string { return filepath.Join(dirA, "dl") },
		CanAcceptPeer: instA.canAcceptPeer,
		IsTrustedPeer: instA.isExplicitlyTrustedPeer,
		DisableRadar:  true,
		OnPeersChanged: func(list []airpipe.PeerInfo) {
			instA.cx.Post(func() { instA.onPeersUpdated(list) })
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busU, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idU,
		Alias:        func() string { return "Guest Phone" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirU, "dl") },
		DisableRadar: true,
		OnClipText:   func(_ airpipe.PeerInfo, txt string) { gotU <- txt },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busU.Stop()

	busT, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idT,
		Alias:        func() string { return "My iPhone" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirT, "dl") },
		DisableRadar: true,
		OnClipText:   func(_ airpipe.PeerInfo, txt string) { gotT <- txt },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busT.Stop()

	instA.busMu.Lock()
	instA.bus = busA
	instA.busMu.Unlock()

	// Disable RequireTrust so untrusted peer U is visible in picker, while still untrusted.
	appA.Post(func() {
		instA.prefs.Update(func(p prefs) prefs {
			off := false
			p.RequireTrust = &off
			p.AutoClipboard = true
			return p
		})
	})
	appA.Settle()

	// 1. Connect untrusted peer U only: visible as a direct pill (1 tap to select), unselected send & auto-clip are blocked.
	busA.ConnectEndpoint("127.0.0.1", busU.Port())
	appA.WaitFor("id:peer-"+idU.ID.Hex(), 3*time.Second)
	if appA.Exists("id:peer-all") {
		t.Fatal("peer-all must not appear when only untrusted peers are connected")
	}

	appA.Post(func() {
		instA.pushTextNow("unselected-to-untrusted", true, false)
		instA.pushTextNow("auto-clip-to-untrusted", false, true)
	})
	appA.Settle()
	time.Sleep(80 * time.Millisecond)
	if len(gotU) != 0 {
		t.Fatalf("untrusted peer must not receive unselected or auto-clip transfers, got %d", len(gotU))
	}

	// 2. Explicitly select untrusted peer U in 1 tap -> manual send succeeds, auto-clip still stays blocked.
	appA.Press("id:peer-" + idU.ID.Hex())
	appA.Settle()
	appA.Post(func() {
		instA.pushTextNow("auto-clip-still-blocked", false, true)
		instA.pushTextNow("manual-selected-untrusted", true, false)
	})
	appA.Settle()
	select {
	case got := <-gotU:
		if got != "manual-selected-untrusted" {
			t.Fatalf("unexpected text on U: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for explicitly selected send to U")
	}

	// 3. Connect trusted peer T and clear selection -> direct send & auto-clip go immediately to T only (never U).
	appA.Post(func() {
		instA.trustPeer(idT.ID.Hex(), "My iPhone")
		instA.selectPeer("")
	})
	appA.Settle()
	busA.ConnectEndpoint("127.0.0.1", busT.Port())
	appA.WaitUntil(3*time.Second, func() bool {
		return len(instA.explicitTrustedPeersUntracked()) == 1
	})

	appA.Post(func() {
		instA.pushTextNow("direct-to-trusted", true, false)
		instA.pushTextNow("auto-clip-to-trusted", false, true)
	})
	appA.Settle()
	for i, want := range []string{"direct-to-trusted", "auto-clip-to-trusted"} {
		select {
		case got := <-gotT:
			if got != want {
				t.Fatalf("msg %d on T: got %q, want %q", i, got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %q on trusted peer T", want)
		}
	}
	time.Sleep(80 * time.Millisecond)
	if len(gotU) != 0 {
		t.Fatalf("untrusted peer U received %d messages meant for trusted peer T", len(gotU))
	}

	// 4. Settings exposes the streamlined My Devices Only toggle without redundant switches
	// and disabling TrustedDirectSend blocks unselected send & auto-clip.
	appA.Press("id:btn-settings")
	appA.WaitFor("id:switch-require-trust", 2*time.Second)
	if appA.Exists("id:switch-auto-accept") || appA.Exists("id:switch-manual-single-target") || appA.Exists("id:switch-save-clip-img") {
		t.Fatal("redundant overlapping settings switches must not appear in Settings UI")
	}
	appA.Post(func() {
		instA.prefs.Update(func(p prefs) prefs {
			off := false
			p.TrustedDirectSend = &off
			return p
		})
		instA.selectPeer("")
	})
	appA.Press("id:btn-close-settings")
	appA.Settle()

	appA.Post(func() {
		instA.pushTextNow("blocked-when-trusted-direct-off", true, false)
		instA.pushTextNow("blocked-auto-clip-when-off", false, true)
	})
	appA.Settle()
	time.Sleep(80 * time.Millisecond)
	if len(gotT) != 0 {
		t.Fatalf("expected 0 unselected/auto-clip messages on T when TrustedDirectSend is off, got %d", len(gotT))
	}

	// Explicitly selecting trusted peer T still delivers manual send.
	appA.Post(func() {
		instA.selectPeer(idT.ID.Hex())
		instA.pushTextNow("explicit-send-when-off", true, false)
	})
	appA.Settle()
	select {
	case got := <-gotT:
		if got != "explicit-send-when-off" {
			t.Fatalf("unexpected explicit text on T: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for explicit send to T when TrustedDirectSend is off")
	}
}

func TestFeedListAutoScrollsToTopOnIncomingItem(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless feed auto-scroll test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(420, 420))

	// Populate enough rows to make recent-feed-list scroll.
	seed := make([]feedItem, 0, 18)
	for i := 0; i < 18; i++ {
		seed = append(seed, feedItem{
			ID:        fmt.Sprintf("seed-%d", i),
			Kind:      "text",
			Direction: "in",
			PeerAlias: "iPhone",
			Title:     fmt.Sprintf("Message %d", i),
			Text:      fmt.Sprintf("Message %d", i),
			At:        time.Now().Add(-time.Duration(i) * time.Minute).Unix(),
		})
	}
	app.Post(func() {
		inst.feed.Set(seed)
	})
	app.WaitFor("id:recent-feed-list", 2*time.Second)

	// Scroll down away from top.
	app.Scroll("id:recent-feed-list", 400)
	app.Settle()

	beforeSeq := inst.feedTopSeq.GetUntracked()
	app.Post(func() {
		inst.prependFeed(feedItem{
			ID:        "fresh-in",
			Kind:      "text",
			Direction: "in",
			PeerAlias: "iPhone",
			Title:     "Newest arrived message",
			Text:      "Newest arrived message",
			At:        time.Now().Unix(),
		})
	})
	app.Settle()
	app.WaitFor("id:feed-fresh-in", 2*time.Second)

	if inst.feedTopSeq.GetUntracked() <= beforeSeq {
		t.Fatalf("expected feedTopSeq to increment on incoming item (before=%d after=%d)", beforeSeq, inst.feedTopSeq.GetUntracked())
	}
}

func TestAndroidBatteryOptAndBackgroundPermissionUI(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless android battery permission UI test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(390, 780))

	// Restricted battery optimization shows inline banner on main screen when KeepRunning is on.
	app.Post(func() {
		inst.batteryOptRestricted.Set(true)
	})
	app.WaitFor("id:banner-battery-opt", 2*time.Second)
	app.WaitFor("id:btn-banner-battery-opt", 2*time.Second)

	// Settings exposes KeepRunning toggle + battery optimization + background autostart actions.
	app.Press("id:btn-settings")
	app.WaitFor("id:switch-android-resident", 2*time.Second)
	app.WaitFor("id:btn-battery-opt", 2*time.Second)
	app.WaitFor("id:btn-bg-autostart", 2*time.Second)

	// Closing settings and granting battery exemption removes the banner.
	app.Press("id:btn-close-settings")
	app.Post(func() {
		inst.batteryOptRestricted.Set(false)
	})
	app.Settle()
	if app.Exists("id:banner-battery-opt") {
		t.Fatal("banner-battery-opt must disappear once battery optimization is ignored")
	}
}
