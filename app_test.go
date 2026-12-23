package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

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
	andApp.Post(func() {
		andInst.settingsOpen.Set(true)
	})
	andApp.WaitFor("id:switch-android-resident", 2*time.Second)

	// 2. iOS: Local Network denied shows 1-tap settings jump banner, pause banner & transfer cancel work
	var iosInst *airApp
	iosApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		iosInst = newAirApp(cx)
		return iosInst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS}), nsgotest.Size(390, 780))

	if !iosApp.Exists("id:btn-send-photos") {
		t.Fatal("mobile Photos picker button missing on iOS")
	}
	iosApp.Post(func() {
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

	// 3. Feed actions: image copy + save photo on iOS
	sampleImg := filepath.Join(t.TempDir(), "shot.png")
	_ = os.WriteFile(sampleImg, []byte{0x89, 0x50, 0x4e, 0x47}, 0o644)
	iosApp.Post(func() {
		iosInst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		iosInst.prependFeed(feedItem{
			ID:        "img1",
			Kind:      "image",
			Direction: "in",
			PeerAlias: "Mac",
			Title:     "shot.png",
			Path:      sampleImg,
			Size:      4,
			At:        time.Now().Unix(),
		})
	})
	iosApp.WaitFor("id:act-copy-img-img1", 2*time.Second)
	iosApp.WaitFor("id:act-save-photo-img1", 2*time.Second)
	iosApp.WaitFor("id:act-share-img1", 2*time.Second)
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
		instA.cx.SetClipboard("连接前的旧密码")
		instA.pollClipboardOnce()
	})
	appB.Post(func() {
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
		panelInst.onPeersUpdated(peers3)
	})
	panel.WaitFor("id:mesh-picker", 2*time.Second)
	panel.Settle()

	pickerFrame := panel.Find("id:mesh-picker").Frame
	gearFrame := panel.Find("id:btn-settings").Frame
	if pickerFrame.Origin.X+pickerFrame.Size.Width > gearFrame.Origin.X {
		t.Fatalf("picker %v overlaps settings button %v", pickerFrame, gearFrame)
	}
	saveShot(panel, "panel_3peers_closed.png")

	panel.Press("id:mesh-picker")
	panel.WaitFor("id:peer-all", 2*time.Second)
	panel.WaitFor("id:peer-"+idPhone.Hex(), 2*time.Second)
	saveShot(panel, "panel_3peers_menu_open.png")

	// Simulate 4s PING/PONG RTT heartbeat while menu is open: menu must remain open!
	panel.Post(func() {
		updated := append([]airpipe.PeerInfo(nil), peers3...)
		updated[1].RTT = 4 * time.Millisecond
		panelInst.onPeersUpdated(updated)
	})
	panel.Settle()
	if !panel.Exists("id:peer-" + idPhone.Hex()) {
		t.Fatal("RTT update unexpectedly closed the open multi-peer menu")
	}

	readSelected := func(app *nsgotest.App, inst *airApp) string {
		var got string
		app.Post(func() { got = inst.selectedHex.GetUntracked() })
		app.Settle()
		return got
	}

	// Select iPhone Air
	panel.Press("id:peer-" + idPhone.Hex())
	panel.Settle()
	if got := readSelected(panel, panelInst); got != idPhone.Hex() {
		t.Fatalf("selectedHex = %q, want %q", got, idPhone.Hex())
	}
	if panel.Exists("id:peer-all") {
		t.Fatal("expected menu to close after selecting peer")
	}
	saveShot(panel, "panel_3peers_selected_iphone.png")

	// Re-open and switch back to All (3)
	panel.Press("id:mesh-picker")
	panel.WaitFor("id:peer-all", 2*time.Second)
	panel.Press("id:peer-all")
	panel.Settle()
	if got := readSelected(panel, panelInst); got != "" {
		t.Fatalf("selectedHex after choosing All = %q, want empty", got)
	}

	if nsgotest.Target() != "" {
		return
	}

	// 2. iOS touch form (390x780): tapping picker opens bottom sheet cleanly
	var iosInst *airApp
	iosApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		iosInst = newAirApp(cx)
		return iosInst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS, SafeArea: core.Edges{Top: 54, Bottom: 34}}), nsgotest.Size(390, 780))

	iosApp.Post(func() {
		iosInst.onPeersUpdated(peers3)
	})
	iosApp.WaitFor("id:mesh-picker", 2*time.Second)
	iosApp.Settle()

	iosApp.Press("id:mesh-picker")
	iosApp.WaitFor("id:peer-"+idMac.Hex(), 2*time.Second)
	iosApp.Press("id:peer-" + idMac.Hex())
	iosApp.Settle()
	if got := iosInst.selectedHex.GetUntracked(); got != idMac.Hex() {
		t.Fatalf("iOS selectedHex = %q, want %q", got, idMac.Hex())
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
