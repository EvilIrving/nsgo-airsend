package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

func TestAirPipeZeroQRAutoMeshAndZeroStepStream(t *testing.T) {
	t.Setenv("AIRSEND_OFFLINE", "1")
	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Size(430, 540))

	if !app.Exists("id:airsend-root") {
		t.Fatal("root view missing")
	}
	if !app.Exists("id:mesh-searching") {
		t.Fatal("searching pill missing")
	}
	if app.Exists("id:qr-card") {
		t.Fatal("QR card should never exist in AirPipe zero-scan architecture")
	}
	if shotDir := os.Getenv("AIRSEND_SCREENSHOT_DIR"); shotDir != "" {
		if png := app.CapturePNG(); len(png) > 0 {
			_ = os.WriteFile(filepath.Join(shotDir, "v2_standby.png"), png, 0o644)
		}
	}

	dirA := t.TempDir()
	dirB := t.TempDir()
	idA, err := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := airpipe.LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	gotClip := make(chan string, 2)
	gotFile := make(chan airpipe.ReceivedFile, 2)

	busA, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Mac" },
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
		Identity:       idB,
		Alias:          func() string { return "iPhone Air" },
		Addr:           "127.0.0.1:0",
		ReceiveDir:     func() string { return filepath.Join(dirB, "dl") },
		DisableRadar:   true,
		OnClipText:     func(_ airpipe.PeerInfo, txt string) { gotClip <- txt },
		OnFileReceived: func(_ airpipe.PeerInfo, rf airpipe.ReceivedFile) { gotFile <- rf },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	inst.busMu.Lock()
	inst.bus = busA
	inst.busMu.Unlock()

	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	app.WaitFor("id:peer-"+idB.ID.Hex(), 5*time.Second)
	app.Press("id:peer-" + idB.ID.Hex())
	app.Settle()

	// 1. Stream file at 0-RTT over the persistent binary tunnel
	sample := filepath.Join(dirA, "hotspot-note.md")
	if err := os.WriteFile(sample, []byte("airpipe-binary-stream-ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		inst.sendLocalPaths([]string{sample}, false, false)
	})
	app.WaitFor("text:hotspot-note.md >> nth=0", 5*time.Second)
	select {
	case rf := <-gotFile:
		raw, err := os.ReadFile(rf.Path)
		if err != nil || !bytes.Equal(raw, []byte("airpipe-binary-stream-ok")) {
			t.Fatalf("unexpected file payload: err=%v raw=%q", err, string(raw))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for binary file stream")
	}

	// 2. Push high-priority clipboard text frame
	app.Post(func() {
		inst.draftText.Set("零扫码全双工剪贴板直达")
		inst.submitDraftText()
	})
	app.WaitFor("text:零扫码全双工剪贴板直达 >> nth=0", 5*time.Second)
	select {
	case txt := <-gotClip:
		if txt != "零扫码全双工剪贴板直达" {
			t.Fatalf("unexpected clip text: %q", txt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for clip text")
	}

	if shotDir := os.Getenv("AIRSEND_SCREENSHOT_DIR"); shotDir != "" {
		if png := app.CapturePNG(); len(png) > 0 {
			_ = os.WriteFile(filepath.Join(shotDir, "v2_connected.png"), png, 0o644)
		}
	}
}

func TestMobileResidentToggleAndPermissionBanners(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless cross-OS environment simulation test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	// 1. Android: settings sheet contains resident foreground switch, and mobile hero shows Photos/Files/Paste
	var andInst *airApp
	andApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		andInst = newAirApp(cx)
		return andInst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(390, 780))

	if !andApp.Exists("id:btn-send-photos") || !andApp.Exists("id:btn-send-clipboard") {
		t.Fatal("mobile hero actions (photos & paste) missing on Android")
	}
	if !andInst.prefs.GetUntracked().saveMediaToGalleryEnabled() {
		t.Fatal("expected saveMediaToGalleryEnabled() default true on Android")
	}
	andApp.Post(func() {
		andInst.settingsOpen.Set(true)
	})
	andApp.WaitFor("id:switch-android-resident", 2*time.Second)
	andApp.WaitFor("id:switch-save-gallery", 2*time.Second)

	// 2. iOS: Local Network denied shows 1-tap settings jump banner, pause banner & transfer cancel work, plus save-gallery toggle
	var iosInst *airApp
	iosApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		iosInst = newAirApp(cx)
		return iosInst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS}), nsgotest.Size(390, 780))

	if !iosApp.Exists("id:btn-send-photos") {
		t.Fatal("mobile Photos picker button missing on iOS")
	}
	if !iosInst.prefs.GetUntracked().saveMediaToGalleryEnabled() {
		t.Fatal("expected saveMediaToGalleryEnabled() default true on iOS")
	}
	iosApp.Post(func() {
		iosInst.settingsOpen.Set(true)
	})
	iosApp.WaitFor("id:switch-save-gallery", 2*time.Second)
	iosApp.Post(func() {
		iosInst.settingsOpen.Set(false)
		iosInst.localNetDenied.Set(true)
		iosInst.prefs.Update(func(p prefs) prefs { p.AutoAccept = false; return p })
		iosInst.transferring.Set(&activeProgress{Name: "demo.mov", Percent: 42, Index: 1, Total: 2, Outgoing: true})
	})
	iosApp.WaitFor("id:banner-local-net", 2*time.Second)
	iosApp.WaitFor("id:banner-receive-paused", 2*time.Second)
	iosApp.WaitFor("id:btn-cancel-transfer", 2*time.Second)

	iosApp.Post(func() {
		iosInst.cancelTransfer()
	})
	iosApp.WaitFor("id:btn-send-photos", 2*time.Second)

	// Desktop (macOS): settings sheet must NOT display mobile-only switch-save-gallery
	var macInst *airApp
	macApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		macInst = newAirApp(cx)
		return macInst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(430, 540))
	macApp.Post(func() {
		macInst.settingsOpen.Set(true)
	})
	macApp.WaitFor("id:switch-auto-accept", 2*time.Second)
	if macApp.Exists("id:switch-save-gallery") {
		t.Fatal("switch-save-gallery should not appear on desktop")
	}

	// Legacy prefs_v2 JSON without saveMediaToGallery defaults to enabled; toggling off persists false
	var pLegacy prefs
	if pLegacy.saveMediaToGalleryEnabled() != true {
		t.Fatal("expected zero-value prefs.saveMediaToGalleryEnabled() == true")
	}
	iosApp.Post(func() {
		iosInst.settingsOpen.Set(true)
	})
	iosApp.WaitFor("id:switch-save-gallery", 2*time.Second)
	iosApp.Press("id:switch-save-gallery")
	iosApp.Settle()
	if iosInst.prefs.GetUntracked().saveMediaToGalleryEnabled() {
		t.Fatal("expected toggling switch-save-gallery to turn off auto-gallery save")
	}
	iosApp.Press("id:switch-save-gallery")
	iosApp.Settle()
	if !iosInst.prefs.GetUntracked().saveMediaToGalleryEnabled() {
		t.Fatal("expected toggling switch-save-gallery back on to restore true")
	}
	iosApp.Post(func() {
		iosInst.settingsOpen.Set(false)
	})
	iosApp.Settle()

	// 3. Feed actions: image copy + save photo on iOS, plus video save to Photos & Live Photo pairing
	sampleDir := t.TempDir()
	sampleImg := filepath.Join(sampleDir, "IMG_8888.HEIC")
	sampleLiveMov := filepath.Join(sampleDir, "IMG_8888.MOV")
	sampleVid := filepath.Join(sampleDir, "clip.mp4")
	_ = os.WriteFile(sampleImg, []byte{0x00, 0x00, 0x00, 0x18}, 0o644)
	_ = os.WriteFile(sampleLiveMov, []byte{0x00, 0x00, 0x00, 0x14}, 0o644)
	_ = os.WriteFile(sampleVid, []byte{0x00, 0x00, 0x00, 0x20}, 0o644)
	if gotPair := findPairedLivePhotoVideo(sampleImg); gotPair != sampleLiveMov {
		t.Fatalf("findPairedLivePhotoVideo(%q) = %q, want %q", sampleImg, gotPair, sampleLiveMov)
	}
	iosApp.Post(func() {
		iosInst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		iosInst.prependFeed(feedItem{
			ID:        "img1",
			Kind:      "image",
			Direction: "in",
			PeerAlias: "Mac",
			Title:     "IMG_8888.HEIC",
			Path:      sampleImg,
			Size:      4,
			At:        time.Now().Unix(),
		})
		iosInst.prependFeed(feedItem{
			ID:        "vid1",
			Kind:      "video",
			Direction: "in",
			PeerAlias: "Mac",
			Title:     "clip.mp4",
			Path:      sampleVid,
			Size:      4,
			At:        time.Now().Unix(),
		})
	})
	iosApp.WaitFor("id:act-share-img1", 2*time.Second)
	iosApp.WaitFor("id:act-share-vid1", 2*time.Second)
	if iosApp.Exists("id:act-copy-img-img1") {
		t.Fatal("mobile image row should stay uncluttered without redundant inline copy button")
	}
	if iosApp.Exists("id:act-save-photo-img1") || iosApp.Exists("id:act-save-photo-vid1") || iosApp.Exists("id:act-open-vid1") {
		t.Fatal("auto-gallery enabled should hide redundant manual save and folder open buttons on mobile")
	}
	iosApp.Post(func() {
		iosInst.prefs.Update(func(p prefs) prefs {
			off := false
			p.SaveMediaToGallery = &off
			return p
		})
	})
	iosApp.WaitFor("id:act-save-photo-img1", 2*time.Second)
	iosApp.WaitFor("id:act-save-photo-vid1", 2*time.Second)
}

func TestBidirectionalClipboardSyncZeroEcho(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless dual-instance bidirectional anti-echo test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var instA, instB *airApp
	appA := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		instA = newAirApp(cx)
		return instA.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, ClipboardItems: true, ClipboardFiles: true}), nsgotest.Size(420, 520))

	appB := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		instB = newAirApp(cx)
		return instB.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, ClipboardItems: true, ClipboardFiles: true}), nsgotest.Size(420, 520))

	// Pre-populate pre-connection clipboard on A and B; passive startup sync must prevent stale blast on connect!
	appA.Post(func() {
		instA.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		instA.cx.SetClipboard("连接前的旧密码")
		instA.pollClipboardOnce()
	})
	appB.Post(func() {
		instB.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		instB.cx.SetClipboard("B端旧剪贴板")
		instB.pollClipboardOnce()
	})
	appA.Settle()
	appB.Settle()

	dirA, dirB := t.TempDir(), t.TempDir()
	idA, err := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := airpipe.LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	var countInA, countInB int
	busA, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Mac-A" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		TrustsPeer:   instA.trustsPeerNodeID,
		DisableRadar: true,
		OnPeersChanged: func(list []airpipe.PeerInfo) {
			instA.cx.Post(func() { instA.onPeersUpdated(list) })
		},
		OnClipText: func(p airpipe.PeerInfo, txt string) {
			countInA++
			instA.cx.Post(func() { instA.onRemoteClipText(p, txt) })
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idB,
		Alias:        func() string { return "Mac-B" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirB, "dl") },
		TrustsPeer:   instB.trustsPeerNodeID,
		DisableRadar: true,
		OnPeersChanged: func(list []airpipe.PeerInfo) {
			instB.cx.Post(func() { instB.onPeersUpdated(list) })
		},
		OnClipText: func(p airpipe.PeerInfo, txt string) {
			countInB++
			instB.cx.Post(func() { instB.onRemoteClipText(p, txt) })
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	instA.busMu.Lock()
	instA.bus = busA
	instA.busMu.Unlock()
	instB.busMu.Lock()
	instB.bus = busB
	instB.busMu.Unlock()

	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	appA.WaitFor("id:peer-"+idB.ID.Hex(), 3*time.Second)
	appB.WaitFor("id:peer-"+idA.ID.Hex(), 3*time.Second)
	// A trusts B (granting clipboard sync privilege) -> B gets 1-tap mutual trust prompt and accepts.
	appA.Post(func() { instA.trustPeer(idB.ID.Hex(), "Mac-B") })
	appA.Settle()
	appB.WaitFor("id:btn-trust-"+idA.ID.Hex(), 3*time.Second)
	appB.Press("id:btn-trust-" + idA.ID.Hex())
	appB.Settle()

	// Poll right after connection -> pre-existing clipboards must NOT be blasted!
	appA.Post(func() { instA.pollClipboardOnce() })
	appB.Post(func() { instB.pollClipboardOnce() })
	appA.Settle()
	appB.Settle()
	time.Sleep(80 * time.Millisecond)
	if countInA != 0 || countInB != 0 {
		t.Fatalf("stale pre-connection clipboard leaked: inA=%d inB=%d", countInA, countInB)
	}

	// 1. User copies "双端同步零回环" on A + voice dictation immediate manualPushClipboard burst!
	appA.Post(func() {
		instA.cx.SetClipboard("双端同步零回环")
	})
	appA.Settle()
	appA.Post(func() {
		instA.pollClipboardOnce()
		instA.manualPushClipboard() // simulated Cmd+V burst right after copy
	})
	appA.Settle()

	appB.WaitFor("text:双端同步零回环 >> nth=0", 3*time.Second)
	appB.Settle()
	if appB.Clipboard != "双端同步零回环" {
		t.Fatalf("expected B clipboard updated, got %q", appB.Clipboard)
	}

	// Run multiple clipboard watcher ticks on B AND click Copy button on B's feed row -> MUST NEVER ECHO BACK TO A!
	for i := 0; i < 4; i++ {
		appB.Post(func() { instB.pollClipboardOnce() })
		appB.Settle()
	}
	appB.Post(func() {
		items := instB.feed.GetUntracked()
		if len(items) != 1 {
			t.Errorf("expected exactly 1 feed item on B, got %d", len(items))
			return
		}
		instB.copyFeedItem(items[0])
		instB.pollClipboardOnce()
	})
	appB.Settle()
	time.Sleep(120 * time.Millisecond)
	appA.Settle()

	if countInA != 0 {
		t.Fatalf("ECHO BUG DETECTED: B echoed back to A %d times!", countInA)
	}
	if countInB != 1 {
		t.Fatalf("DUPLICATE SEND BUG DETECTED: A sent to B %d times (expected 1)!", countInB)
	}
	if gotA := len(instA.feed.GetUntracked()); gotA != 1 {
		t.Fatalf("expected exactly 1 outbound feed row on A, got %d", gotA)
	}

	// 2. Now user genuinely copies a new message on B -> sends B -> A once, and A NEVER echoes back to B!
	appB.Post(func() {
		instB.cx.SetClipboard("B端回复消息")
	})
	appB.Settle()
	appB.Post(func() { instB.pollClipboardOnce() })
	appB.Settle()

	appA.WaitFor("text:B端回复消息 >> nth=0", 3*time.Second)
	appA.Settle()
	for i := 0; i < 4; i++ {
		appA.Post(func() { instA.pollClipboardOnce() })
		appA.Settle()
	}
	time.Sleep(120 * time.Millisecond)
	appB.Settle()

	if countInA != 1 || countInB != 1 {
		t.Fatalf("expected inA=1 inB=1 after B->A reply, got inA=%d inB=%d", countInA, countInB)
	}
}

func TestMultiPeerTopBarSwitcherNoHorizontalScroll(t *testing.T) {
	t.Setenv("AIRSEND_OFFLINE", "1")

	idMac := airpipe.NodeID{0x01, 0x02, 0x03, 0x04}
	idPhone := airpipe.NodeID{0x11, 0x22, 0x33, 0x44}
	idAndroid := airpipe.NodeID{0xaa, 0xbb, 0xcc, 0xdd}

	peers3 := []airpipe.PeerInfo{
		{ID: idMac, Alias: "MacBook Pro (16-inch)", Model: "Mac17,8", Platform: "macOS", RTT: 2 * time.Millisecond},
		{ID: idPhone, Alias: "iPhone Air", Model: "iPhone18,4", Platform: "iOS", RTT: 3 * time.Millisecond},
		{ID: idAndroid, Alias: "Pixel 9 Pro XL", Model: "Pixel 9 Pro XL", Platform: "Android", RTT: 5 * time.Millisecond},
	}

	saveShot := func(app *nsgotest.App, name string) {
		if shotDir := os.Getenv("AIRSEND_SCREENSHOT_DIR"); shotDir != "" && nsgotest.Target() != "" {
			if png := app.CapturePNG(); len(png) > 0 {
				_ = os.WriteFile(filepath.Join(shotDir, name), png, 0o644)
			}
		}
	}

	// 1. Compact menu bar panel (376x470): pill fits cleanly inside top bar and opens anchored popup
	var panelOpts []nsgotest.Option
	if nsgotest.Target() == "" {
		panelOpts = append(panelOpts, nsgotest.Environment(core.Environment{OS: core.OSMacOS}))
	}
	panelOpts = append(panelOpts, nsgotest.Size(376, 470))

	var panelInst *airApp
	panel := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		panelInst = newAirApp(cx)
		return panelInst.renderSurface(cx, true)
	}, panelOpts...)

	panel.Post(func() {
		for _, p := range peers3 {
			panelInst.trustPeer(p.ID.Hex(), p.Alias)
		}
		panelInst.onPeersUpdated(peers3)
	})
	panel.WaitFor("id:mesh-pills", 2*time.Second)
	panel.Settle()

	pillsFrame := panel.Find("id:mesh-pills").Frame
	gearFrame := panel.Find("id:btn-settings").Frame
	if pillsFrame.Origin.X+pillsFrame.Size.Width > gearFrame.Origin.X {
		t.Fatalf("pills %v overlaps settings button %v", pillsFrame, gearFrame)
	}
	saveShot(panel, "panel_3peers_pills.png")

	readSelected := func(app *nsgotest.App, inst *airApp) string {
		var got string
		app.Post(func() { got = inst.selectedHex.GetUntracked() })
		app.Settle()
		return got
	}

	// 1-tap direct switch to iPhone Air without opening a dropdown menu
	panel.WaitFor("id:peer-all", 2*time.Second)
	panel.WaitFor("id:peer-"+idPhone.Hex(), 2*time.Second)
	panel.Press("id:peer-" + idPhone.Hex())
	panel.Settle()
	if got := readSelected(panel, panelInst); got != idPhone.Hex() {
		t.Fatalf("selectedHex = %q, want %q", got, idPhone.Hex())
	}
	saveShot(panel, "panel_3peers_selected_iphone.png")

	// 1-tap switch back to All (3)
	panel.Press("id:peer-all")
	panel.Settle()
	if got := readSelected(panel, panelInst); got != "" {
		t.Fatalf("selectedHex after choosing All = %q, want empty", got)
	}

	// 5+ peers stay on direct horizontal scrollable pills on desktop too (no dropdown menu), never overlapping settings.
	var idPad, idLinux airpipe.NodeID
	copy(idPad[:], []byte{5, 6, 7, 8})
	copy(idLinux[:], []byte{9, 10, 11, 12})
	peers5 := append(append([]airpipe.PeerInfo(nil), peers3...),
		airpipe.PeerInfo{ID: idPad, Alias: "iPad Pro", Model: "iPad16,6", Platform: "iOS", RTT: 4 * time.Millisecond},
		airpipe.PeerInfo{ID: idLinux, Alias: "Workstation", Model: "Linux", Platform: "Linux", RTT: 6 * time.Millisecond},
	)
	panel.Post(func() {
		for _, p := range peers5 {
			panelInst.trustPeer(p.ID.Hex(), p.Alias)
		}
		panelInst.onPeersUpdated(peers5)
	})
	panel.WaitFor("id:mesh-pills", 2*time.Second)
	panel.Settle()
	if panel.Exists("id:mesh-picker") {
		t.Fatal("desktop must stay on direct horizontal pills instead of dropdown menu even with 5 peers")
	}

	pillsFrame = panel.Find("id:mesh-pills").Frame
	gearFrame = panel.Find("id:btn-settings").Frame
	if pillsFrame.Origin.X+pillsFrame.Size.Width > gearFrame.Origin.X {
		t.Fatalf("pills %v overlaps settings button %v", pillsFrame, gearFrame)
	}

	panel.WaitFor("id:peer-all", 2*time.Second)
	panel.WaitFor("id:peer-"+idPhone.Hex(), 2*time.Second)
	saveShot(panel, "panel_5peers_pills.png")

	// Simulate 4s PING/PONG RTT heartbeat: direct peer pills remain intact and clickable.
	panel.Post(func() {
		updated := append([]airpipe.PeerInfo(nil), peers5...)
		updated[1].RTT = 7 * time.Millisecond
		panelInst.onPeersUpdated(updated)
	})
	panel.Settle()
	if !panel.Exists("id:peer-" + idPhone.Hex()) {
		t.Fatal("RTT update unexpectedly removed direct peer pills")
	}

	panel.Press("id:peer-" + idPhone.Hex())
	panel.Settle()
	if got := readSelected(panel, panelInst); got != idPhone.Hex() {
		t.Fatalf("selectedHex = %q, want %q", got, idPhone.Hex())
	}

	if nsgotest.Target() != "" {
		return
	}

	// 2. iOS touch form (390x780): 3 peers show 1-tap direct pills, 5 peers show picker sheet
	var iosInst *airApp
	iosApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		iosInst = newAirApp(cx)
		return iosInst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS, SafeArea: core.Edges{Top: 54, Bottom: 34}}), nsgotest.Size(390, 780))

	iosApp.Post(func() {
		for _, p := range peers3 {
			iosInst.trustPeer(p.ID.Hex(), p.Alias)
		}
		iosInst.onPeersUpdated(peers3)
	})
	iosApp.WaitFor("id:mesh-pills", 2*time.Second)
	iosApp.WaitFor("id:peer-"+idMac.Hex(), 2*time.Second)
	iosApp.Press("id:peer-" + idMac.Hex())
	iosApp.Settle()
	if got := iosInst.selectedHex.GetUntracked(); got != idMac.Hex() {
		t.Fatalf("iOS 3-peer direct selectedHex = %q, want %q", got, idMac.Hex())
	}

	iosApp.Post(func() {
		for _, p := range peers5 {
			iosInst.trustPeer(p.ID.Hex(), p.Alias)
		}
		iosInst.onPeersUpdated(peers5)
	})
	iosApp.WaitFor("id:mesh-pills", 2*time.Second)
	if iosApp.Exists("id:mesh-picker") {
		t.Fatal("iOS must stay on direct horizontal pills instead of dropdown picker even with 5 peers")
	}
	iosApp.WaitFor("id:peer-"+idPhone.Hex(), 2*time.Second)
	iosApp.Press("id:peer-" + idPhone.Hex())
	iosApp.Settle()
	if got := iosInst.selectedHex.GetUntracked(); got != idPhone.Hex() {
		t.Fatalf("iOS 5-peer direct pill selectedHex = %q, want %q", got, idPhone.Hex())
	}
}

func TestWriteAgentKit(t *testing.T) {
	skillDir := filepath.Join(t.TempDir(), "skill")
	binDir := filepath.Join(t.TempDir(), "bin")
	if err := writeAgentKit(skillDir, binDir, []byte("skill"), []byte("cli")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(skillDir, "SKILL.md"),
		filepath.Join(skillDir, "scripts", "airsend-ctl"),
		filepath.Join(binDir, "airsend-ctl"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("missing %s: %v", p, err)
		}
	}
}

func TestStreamingMediaPipelineDeletesEachStagedFileImmediately(t *testing.T) {
	t.Setenv("AIRSEND_OFFLINE", "1")
	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Size(390, 780))

	dirA, dirB := t.TempDir(), t.TempDir()
	idA, err := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := airpipe.LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	gotFiles := make(chan airpipe.ReceivedFile, 8)
	busA, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idA,
		Alias:        func() string { return "iPhone 17 Pro" },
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
		Identity:       idB,
		Alias:          func() string { return "Mac" },
		Addr:           "127.0.0.1:0",
		ReceiveDir:     func() string { return filepath.Join(dirB, "dl") },
		DisableRadar:   true,
		OnFileReceived: func(_ airpipe.PeerInfo, rf airpipe.ReceivedFile) { gotFiles <- rf },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	inst.busMu.Lock()
	inst.bus = busA
	inst.busMu.Unlock()

	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	// Wait for busA <-> busB TLS 1.3 handshake and select peer directly in 1 tap (no forced trust needed)
	app.WaitFor("id:peer-"+idB.ID.Hex(), 3*time.Second)
	app.Press("id:peer-" + idB.ID.Hex())
	app.Settle()

	stageDir := t.TempDir()
	var liveOnDisk atomic.Int32
	var peakOnDisk atomic.Int32
	var sendFailed atomic.Value

	app.Post(func() {
		inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		inst.sendPickedMediaPipeline(5, func(ctx context.Context) <-chan pickedMediaFile {
			ch := make(chan pickedMediaFile, 1)
			slots := make(chan struct{}, 2)
			go func() {
				defer close(ch)
				for i := 0; i < 5; i++ {
					slots <- struct{}{}
					fp := filepath.Join(stageDir, fmt.Sprintf("VID_%04d.MOV", i+1))
					// 320 KiB exercises >256 KiB large-video streaming path
					payload := bytes.Repeat([]byte{byte('A' + i)}, 320<<10)
					if err := os.WriteFile(fp, payload, 0o600); err != nil {
						sendFailed.Store(err)
						return
					}
					cur := liveOnDisk.Add(1)
					for {
						old := peakOnDisk.Load()
						if cur <= old || peakOnDisk.CompareAndSwap(old, cur) {
							break
						}
					}
					cleanPath := fp
					ch <- pickedMediaFile{
						Path:    cleanPath,
						Name:    filepath.Base(cleanPath),
						MIME:    "video/quicktime",
						Size:    int64(len(payload)),
						ModUnix: time.Now().Unix(),
						Cleanup: func() {
							_ = os.Remove(cleanPath)
							liveOnDisk.Add(-1)
							<-slots
						},
					}
				}
			}()
			return ch
		})
	})
	app.Settle()

	for i := 0; i < 5; i++ {
		select {
		case <-gotFiles:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for streamed video %d (peersA=%d peersB=%d err=%v)",
				i+1, len(busA.Peers()), len(busB.Peers()), sendFailed.Load())
		}
	}
	app.WaitFor("text:VID_0005.MOV >> nth=0", 3*time.Second)

	if rem := liveOnDisk.Load(); rem != 0 {
		t.Fatalf("expected 0 staged files remaining on disk, got %d", rem)
	}
	if peak := peakOnDisk.Load(); peak > 2 {
		t.Fatalf("expected peak staged files <= 2, got %d", peak)
	}
}

func TestManualSingleTargetBlocksDefaultAndAllBroadcast(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless single-target safety guard test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var instA *airApp
	appA := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		instA = newAirApp(cx)
		return instA.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, ClipboardItems: true, ClipboardFiles: true}), nsgotest.Size(420, 540))

	dirA, dirB, dirC := t.TempDir(), t.TempDir(), t.TempDir()
	idA, err := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := airpipe.LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idC, err := airpipe.LoadIdentity(filepath.Join(dirC, "id"))
	if err != nil {
		t.Fatal(err)
	}

	gotOnB := make(chan string, 4)
	gotOnC := make(chan string, 4)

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
		Alias:        func() string { return "V2454DA" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirB, "dl") },
		DisableRadar: true,
		OnClipText:   func(_ airpipe.PeerInfo, txt string) { gotOnB <- txt },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	busC, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idC,
		Alias:        func() string { return "iPhone 17 Pro" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirC, "dl") },
		DisableRadar: true,
		OnClipText:   func(_ airpipe.PeerInfo, txt string) { gotOnC <- txt },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busC.Stop()

	instA.busMu.Lock()
	instA.bus = busA
	instA.busMu.Unlock()

	// Enable ManualSingleTarget in Settings
	appA.Post(func() {
		instA.prefs.Update(func(p prefs) prefs {
			p.ManualSingleTarget = true
			p.AutoClipboard = true
			p.ShowRecent = true
			return p
		})
	})
	appA.Settle()

	// 1. Even when ONLY 1 trusted peer (V2454DA) is online, picker must require explicit selection (no default send!)
	appA.Post(func() {
		instA.trustPeer(idB.ID.Hex(), "V2454DA")
		instA.trustPeer(idC.ID.Hex(), "iPhone 17 Pro")
	})
	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	appA.WaitFor("id:mesh-pills", 3*time.Second)
	if appA.Exists("id:mesh-picker") {
		t.Fatal("desktop must use direct peer pills instead of dropdown picker even with ManualSingleTarget")
	}

	appA.Post(func() {
		instA.cx.SetClipboard("未选设备前的敏感密码")
		instA.pollClipboardOnce()
		instA.pushTextNow("尝试未选直发", true, false)
	})
	appA.Settle()
	time.Sleep(80 * time.Millisecond)
	if len(gotOnB) != 0 {
		t.Fatalf("expected 0 messages sent before choosing a target device, got %d", len(gotOnB))
	}

	// 2. Connect second peer (iPhone 17 Pro): direct pills must NOT offer "peer-all" broadcast option
	busA.ConnectEndpoint("127.0.0.1", busC.Port())
	deadline := time.Now().Add(3 * time.Second)
	for len(busA.Peers()) < 2 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	appA.Settle()

	appA.WaitFor("id:peer-"+idB.ID.Hex(), 2*time.Second)
	appA.WaitFor("id:peer-"+idC.ID.Hex(), 2*time.Second)
	if appA.Exists("id:peer-all") {
		t.Fatal("peer-all broadcast option must be hidden when ManualSingleTarget is enabled")
	}

	// 3. Explicitly pick V2454DA: previous pre-selection clipboard must NOT leak, new copies go ONLY to V2454DA (never iPhone!)
	appA.Press("id:peer-" + idB.ID.Hex())
	appA.Settle()
	appA.Post(func() { instA.pollClipboardOnce() })
	appA.Settle()
	time.Sleep(60 * time.Millisecond)
	if len(gotOnB) != 0 || len(gotOnC) != 0 {
		t.Fatalf("pre-selection clipboard leaked after picking peer: B=%d C=%d", len(gotOnB), len(gotOnC))
	}

	appA.Post(func() {
		instA.cx.SetClipboard("只发给安卓手机的内容")
	})
	appA.Settle()
	appA.Post(func() { instA.pollClipboardOnce() })
	appA.Settle()

	select {
	case txt := <-gotOnB:
		if txt != "只发给安卓手机的内容" {
			t.Fatalf("unexpected text on B: %q", txt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for targeted send to B")
	}
	time.Sleep(80 * time.Millisecond)
	if len(gotOnC) != 0 {
		t.Fatalf("iPhone C received message meant solely for Android B!")
	}
}

func TestSettingsSheetSwitchAndCloseInCompactPanel(t *testing.T) {
	t.Setenv("AIRSEND_OFFLINE", "1")
	var manualOn atomic.Bool
	var sheetOpen atomic.Bool
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactAuto, System: ui.SystemOn})
		inst := newAirApp(cx)
		cx.Effect(func() { manualOn.Store(inst.prefs.Get().ManualSingleTarget) })
		cx.Effect(func() { sheetOpen.Store(inst.settingsOpen.Get()) })
		return inst.renderSurface(cx, true)
	}, nsgotest.Size(376, 470))

	app.Press("id:btn-settings")
	app.WaitFor("id:settings-sheet", 2*time.Second)
	app.WaitFor("id:btn-close-settings", 2*time.Second)
	app.WaitUntil(2*time.Second, func() bool {
		return app.Exists("text:每次发送前确认目标") || app.Exists("text:Confirm target before sending")
	})

	sheetBounds := app.Find("id:settings-sheet").Frame
	if sheetBounds.Origin.Y < 0 {
		t.Fatalf("settings sheet overflowed above window top: y=%v height=%v", sheetBounds.Origin.Y, sheetBounds.Size.Height)
	}
	closeBounds := app.Find("id:btn-close-settings").Frame
	if closeBounds.Origin.Y < 0 || closeBounds.Origin.Y+closeBounds.Size.Height > 470 {
		t.Fatalf("close button out of viewport in 376x470 compact panel: %+v", closeBounds)
	}

	if manualOn.Load() {
		t.Fatal("expected ManualSingleTarget default false")
	}

	// Wait for sheet slide-in animation (280ms) to settle before clicking native controls on real macOS target.
	time.Sleep(320 * time.Millisecond)

	// 1. Click native NSSwitch / ui.Switch directly
	app.Press("id:switch-manual-single-target")
	app.WaitUntil(2*time.Second, manualOn.Load)

	// 2. Click the row label text directly
	if app.Exists("text:每次发送前确认目标") {
		app.Press("text:每次发送前确认目标")
	} else {
		app.Press("text:Confirm target before sending")
	}
	app.WaitUntil(2*time.Second, func() bool { return !manualOn.Load() })

	// 3. Close settings sheet
	app.Press("id:btn-close-settings")
	app.WaitUntil(2*time.Second, func() bool { return !sheetOpen.Load() })
}

func TestDesktopQuitEntryAndCleanShutdown(t *testing.T) {
	t.Setenv("AIRSEND_OFFLINE", "1")

	opts := []nsgotest.Option{nsgotest.Size(376, 470)}
	if nsgotest.Target() == "" {
		opts = append(opts, nsgotest.Environment(core.Environment{OS: core.OSMacOS}))
	}
	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactAuto, System: ui.SystemOn})
		inst = newAirApp(cx)
		return inst.renderSurface(cx, true)
	}, opts...)

	// Attach a real local Bus + IPC ctl.sock to verify clean teardown on quit.
	tmpDir := t.TempDir()
	id, err := airpipe.LoadIdentity(filepath.Join(tmpDir, "id"))
	if err != nil {
		t.Fatal(err)
	}
	bus, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     id,
		Alias:        func() string { return "DesktopQuitHost" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(tmpDir, "dl") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Stop()
	port := bus.Port()

	// Use /tmp short path so Unix domain socket stays well under 104-byte sun_path limit on macOS.
	sockDir, err := os.MkdirTemp("/tmp", "airsend-q-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockDir)
	sockPath := filepath.Join(sockDir, "ctl.sock")
	ipc, err := bus.StartIPCServer(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sockPath); err != nil {
		t.Fatalf("expected ctl.sock to exist before quit: %v", err)
	}

	canceled := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-ctx.Done()
		close(canceled)
	}()

	inst.transferMu.Lock()
	inst.transferCancel = cancel
	inst.transferMu.Unlock()
	inst.busMu.Lock()
	inst.bus = bus
	inst.ipc = ipc
	inst.busMu.Unlock()

	app.Press("id:btn-settings")
	app.WaitFor("id:btn-quit-app", 2*time.Second)

	// Verify the quit button is immediately visible inside the 376x470 compact tray popover without scrolling.
	quitBounds := app.Find("id:btn-quit-app").Frame
	if quitBounds.Origin.Y < 0 || quitBounds.Origin.Y+quitBounds.Size.Height > 470 {
		t.Fatalf("btn-quit-app out of viewport in 376x470 compact panel: %+v", quitBounds)
	}

	if shotDir := os.Getenv("AIRSEND_SCREENSHOT_DIR"); shotDir != "" {
		time.Sleep(320 * time.Millisecond)
		if png := app.CapturePNG(); len(png) > 0 {
			_ = os.WriteFile(filepath.Join(shotDir, "desktop_settings_quit.png"), png, 0o644)
		}
	} else {
		time.Sleep(320 * time.Millisecond)
	}

	app.Press("id:btn-quit-app")
	app.WaitUntil(2*time.Second, func() bool { return app.Quits == 1 })

	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("expected in-flight transfer context to be canceled on quit")
	}
	if _, err := os.Stat(sockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ctl.sock removed on quit, stat err=%v", err)
	}
	if conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		t.Fatal("expected AirPipe TCP listener closed after quit")
	}

	if nsgotest.Target() == "" {
		// Verify mobile surfaces do not expose a desktop quit button, while Windows/Linux mod+q shortcut quits cleanly.
		iosApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			mInst := newAirApp(cx)
			return mInst.renderSurface(cx, false)
		}, nsgotest.Environment(core.Environment{OS: core.OSIOS}), nsgotest.Size(390, 780))
		iosApp.Press("id:btn-settings")
		iosApp.WaitFor("id:settings-sheet", 2*time.Second)
		if iosApp.Exists("id:btn-quit-app") {
			t.Fatal("btn-quit-app must not appear on iOS")
		}

		winApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			wInst := newAirApp(cx)
			return wInst.renderSurface(cx, false)
		}, nsgotest.Environment(core.Environment{OS: core.OSWindows}), nsgotest.Size(430, 540))
		winApp.Key("mod+q")
		winApp.WaitUntil(2*time.Second, func() bool { return winApp.Quits == 1 })
	}
}
