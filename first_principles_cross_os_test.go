package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
)

func makeTinyTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 0xff, G: 0x3b, B: 0x00, A: 0xff})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFirstPrinciplesNoIdleInputsAndTouchTargetsAcrossPlatforms(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless cross-OS first-principles UI geometry test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	// 1. Windows Desktop: no idle text input, shows Ctrl+V & Run at startup, purpose-built Files + Folder + Paste + Text deck
	var winInst *airApp
	winApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		winInst = newAirApp(cx)
		return winInst.renderSurface(cx, false)
	}, nsgotest.Locale("en-US"), nsgotest.Environment(core.Environment{OS: core.OSWindows}), nsgotest.Size(430, 540))

	if winApp.Exists("id:quick-text-input") || winApp.Exists("id:feed-search-input") {
		t.Fatal("desktop idle surface must not render permanent text inputs when user is not typing")
	}
	for _, id := range []string{"id:btn-send-files", "id:btn-send-folder", "id:btn-send-clipboard", "id:btn-open-text-composer"} {
		if !winApp.Exists(id) {
			t.Fatalf("Windows transfer deck missing %s", id)
		}
	}
	if !winApp.Exists("text:Ctrl+V") || winApp.Exists("text:⌘V") {
		t.Fatal("Windows transfer deck must display Ctrl+V instead of macOS ⌘V")
	}

	peerA := airpipe.NodeID{0x51}
	winApp.Post(func() {
		winInst.trustPeer(peerA.Hex(), "Pixel 9")
		winInst.onPeersUpdated([]airpipe.PeerInfo{{ID: peerA, Alias: "Pixel 9", Platform: "Android", IP: "192.168.1.9"}})
	})
	winApp.WaitFor("id:peer-"+peerA.Hex(), 2*time.Second)

	// Clicking Text button opens multiline quick-text-input on demand; Cancel closes it cleanly
	winApp.Press("id:btn-open-text-composer")
	winApp.WaitFor("id:quick-text-input", 2*time.Second)
	winApp.Press("id:btn-close-text-composer")
	winApp.Settle()
	if winApp.Exists("id:quick-text-input") {
		t.Fatal("expected quick-text-input dismissed after closing composer")
	}

	winApp.Press("id:btn-settings")
	winApp.WaitFor("id:settings-sheet", 2*time.Second)
	if !winApp.Exists("text:Run at startup") {
		t.Fatal("Windows settings must use 'Run at startup' terminology")
	}
	winApp.Press("id:btn-close-settings")
	winApp.Settle()

	// 2. iOS (>= 44pt) and Android (>= 48dp): verify zero idle text input, peer-all parity, and strict touch target bounds
	mobileCases := []struct {
		name  string
		os    core.OS
		minPt core.Points
	}{
		{name: "ios_44pt", os: core.OSIOS, minPt: 44},
		{name: "android_48dp", os: core.OSAndroid, minPt: 48},
	}
	for _, tc := range mobileCases {
		t.Run(tc.name, func(t *testing.T) {
			var mInst *airApp
			mApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				mInst = newAirApp(cx)
				return mInst.renderSurface(cx, false)
			}, nsgotest.Locale("en-US"), nsgotest.Environment(core.Environment{OS: tc.os}), nsgotest.Size(393, 852))

			if mApp.Exists("id:quick-text-input") {
				t.Fatalf("%s: mobile thumb zone must not render an idle text input that pops the keyboard accidentally", tc.name)
			}
			p1, p2 := airpipe.NodeID{0x61}, airpipe.NodeID{0x62}
			mApp.Post(func() {
				mInst.trustPeer(p1.Hex(), "MacBook Pro")
				mInst.trustPeer(p2.Hex(), "Studio PC")
				mInst.onPeersUpdated([]airpipe.PeerInfo{
					{ID: p1, Alias: "MacBook Pro", Platform: "macOS", IP: "192.168.1.2"},
					{ID: p2, Alias: "Studio PC", Platform: "Windows", IP: "192.168.1.3"},
				})
				mInst.prependFeed(feedItem{
					ID:        "lnk1",
					Kind:      "text",
					Direction: "in",
					PeerAlias: "MacBook Pro",
					Title:     "https://airsend.onecat.work",
					Text:      "https://airsend.onecat.work",
					URL:       "https://airsend.onecat.work",
					At:        time.Now().Unix(),
				})
			})
			// Multi-peer broadcast on mobile must visibly display peer-all so highlight matches actual broadcast target
			mApp.WaitFor("id:peer-all", 2*time.Second)

			for _, id := range []string{
				"id:btn-settings",
				"id:peer-all",
				"id:btn-send-photos",
				"id:btn-send-files",
				"id:btn-send-clipboard",
				"id:btn-open-text-composer",
				"id:act-copy-lnk1",
				"id:act-open-url-lnk1",
			} {
				f := mApp.Find(id).Frame
				if f.Size.Height < tc.minPt || f.Size.Width < tc.minPt {
					t.Fatalf("%s: control %s touch target %.1fx%.1f violates minimum %.0fpt/dp", tc.name, id, f.Size.Width, f.Size.Height, tc.minPt)
				}
			}
		})
	}
}

func TestWrongRecipientGuardAndDurablePersistedOutbox(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless wrong-recipient and persisted outbox test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	dataFile := filepath.Join(t.TempDir(), "doc.txt")
	if err := os.WriteFile(dataFile, []byte("confidential-for-peer-a"), 0o644); err != nil {
		t.Fatal(err)
	}

	var inst *airApp
	var sharedStore core.Storage
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		sharedStore = cx.Storage()
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(430, 540))

	idA := airpipe.NodeID{0x81}
	idB := airpipe.NodeID{0x82}

	app.Post(func() {
		inst.trustPeer(idA.Hex(), "Cain iPhone")
		inst.trustPeer(idB.Hex(), "Office PC")
		// Select Peer A explicitly, then simulate Peer A going offline while Peer B remains online!
		inst.selectPeer(idA.Hex())
		inst.onPeersUpdated([]airpipe.PeerInfo{
			{ID: idB, Alias: "Office PC", Platform: "Windows", IP: "192.168.1.22"},
		})
	})
	app.Settle()

	// Target resolution MUST NEVER fall through to Office PC (Peer B) when Cain iPhone (Peer A) is selected!
	if tid, _, ok := inst.resolveOutboundTarget(inst.trustedPeersUntracked(), inst.selectedHex.GetUntracked(), false); ok {
		t.Fatalf("resolveOutboundTarget leaked to %s while selected peer A was offline", tid.Hex())
	}

	// Sending text and files while selected Peer A is offline queues into Peer A's durable outbox
	app.Post(func() {
		inst.pushTextNow("secret-note-for-iphone", true, false)
		inst.sendLocalPaths([]string{dataFile}, false, false)
	})
	app.WaitFor("id:outbox-section", 2*time.Second)
	queued := inst.outbox.GetUntracked()
	if len(queued) != 2 || queued[0].TargetHex != idA.Hex() || queued[1].TargetHex != idA.Hex() {
		t.Fatalf("expected 2 outbox items strictly for Peer A, got %+v", queued)
	}
	rawSaved, ok := sharedStore.GetItem(outboxStorageKey)
	if !ok || !strings.Contains(rawSaved, "secret-note-for-iphone") {
		t.Fatalf("expected outbox persisted in storage, got ok=%v raw=%q", ok, rawSaved)
	}
}

func TestAutoClipboardOffBlocksInboundOverwriteAndMixedBatchCollageExpands(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless inbound clipboard guard & mixed batch collage test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS}), nsgotest.Size(393, 852))

	// 1. Disable automatic inbound clipboard write on mobile
	app.Post(func() {
		inst.cx.SetClipboard("keep-my-local-password")
		inst.prefs.Update(func(p prefs) prefs {
			p.AutoClipboard = false
			return p
		})
		inst.onRemoteClipText(airpipe.PeerInfo{ID: airpipe.NodeID{0x91}, Alias: "Mac"}, "incoming-remote-note")
	})
	app.Settle()

	var currentClip string
	var clipDone atomic.Bool
	app.Post(func() {
		inst.cx.ReadClipboard(func(s string) {
			currentClip = s
			clipDone.Store(true)
		})
	})
	app.WaitUntil(2*time.Second, clipDone.Load)
	if currentClip != "keep-my-local-password" {
		t.Fatalf("expected local clipboard preserved when AutoClipboard=false, got %q", currentClip)
	}
	if len(inst.feed.GetUntracked()) != 1 || inst.feed.GetUntracked()[0].Text != "incoming-remote-note" {
		t.Fatal("incoming text must still be recorded in Recent Feed for manual copy when AutoClipboard=false")
	}

	// 2. Mixed batch (2 images + 1 PDF) on mobile renders photo collage AND keeps expand button active for PDF
	tmp := t.TempDir()
	pngBytes := makeTinyTestPNG(t)
	img1 := filepath.Join(tmp, "shot1.png")
	img2 := filepath.Join(tmp, "shot2.png")
	pdf1 := filepath.Join(tmp, "contract.pdf")
	_ = os.WriteFile(img1, pngBytes, 0o644)
	_ = os.WriteFile(img2, pngBytes, 0o644)
	_ = os.WriteFile(pdf1, []byte("%PDF-1.7"), 0o644)

	app.Post(func() {
		inst.prependFeed(feedItem{
			ID:         "mix1",
			Kind:       "image",
			Direction:  "in",
			PeerAlias:  "Mac",
			Title:      "contract.pdf · 3 items",
			BatchCount: 3,
			BatchChildren: []feedChild{
				{Title: "shot1.png", Path: img1, ThumbPath: img1, Kind: "image", Size: int64(len(pngBytes))},
				{Title: "shot2.png", Path: img2, ThumbPath: img2, Kind: "image", Size: int64(len(pngBytes))},
				{Title: "contract.pdf", Path: pdf1, Kind: "file", Size: 8},
			},
			At: time.Now().Unix(),
		})
	})
	app.WaitFor("id:batch-collage-mix1-0", 2*time.Second)
	app.WaitFor("id:act-expand-mix1", 2*time.Second)
	app.Press("id:act-expand-mix1")
	app.WaitFor("id:batch-child-mix1-2", 2*time.Second)

	// 3. Retained URI / AssetID after sandbox reclaim keeps Share active without leaking orphan thumbnails
	app.Post(func() {
		inst.prependFeed(feedItem{
			ID:        "gal1",
			Kind:      "image",
			Direction: "in",
			PeerAlias: "Mac",
			Title:     "IMG_2027.HEIC",
			Path:      "",
			AssetID:   "L0/001",
			ThumbPath: img1,
			Size:      4096,
			At:        time.Now().Unix(),
		})
	})
	app.WaitFor("id:act-share-gal1", 2*time.Second)

	// 4. Windows UNC fileURLToPath preservation
	gotUNC, ok := fileURLToPath("file://nas-box/design/specs%20final.pdf")
	if !ok || filepath.ToSlash(gotUNC) != "//nas-box/design/specs final.pdf" {
		t.Fatalf("unexpected UNC path from fileURLToPath: ok=%v path=%q", ok, gotUNC)
	}
}

func TestSingleUpfrontOfferCoversMixedPhotoAndLargeVideoChannel(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	idA, err := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := airpipe.LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	var offerCount atomic.Int32
	var receivedFiles atomic.Int32

	busA, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Sender Phone" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:      idB,
		Alias:         func() string { return "Untrusted Mac" },
		Addr:          "127.0.0.1:0",
		ReceiveDir:    func() string { return filepath.Join(dirB, "dl") },
		AutoAccept:    func() bool { return true },
		CanAcceptPeer: func(airpipe.PeerInfo) bool { return false }, // untrusted -> requires offer
		IsTrustedPeer: func(airpipe.PeerInfo) bool { return false },
		DisableRadar:  true,
		OnTransferOffer: func(_ airpipe.PeerInfo, _ airpipe.TransferOfferPayload, reply func(accept, trust bool, reason string)) {
			offerCount.Add(1)
			reply(true, false, "") // 1-time accept WITHOUT permanent trust upgrade
		},
		OnFileReceived: func(_ airpipe.PeerInfo, _ airpipe.ReceivedFile) {
			receivedFiles.Add(1)
		},
		OnBatchReceived: func(_ airpipe.PeerInfo, rfs []airpipe.ReceivedFile) {
			receivedFiles.Add(int32(len(rfs)))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	deadline := time.Now().Add(3 * time.Second)
	for (len(busA.Peers()) == 0 || len(busB.Peers()) == 0) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	smallPhoto := bytes.Repeat([]byte{0x42}, 32<<10)
	largeVideo := bytes.Repeat([]byte{0x7a}, (8<<20)+(512<<10)) // > 8 MiB forces pushOneLarge stream!

	ch := make(chan airpipe.OutgoingFile, 3)
	ch <- airpipe.OutgoingFile{
		Name: "IMG_0001.JPG",
		Size: int64(len(smallPhoto)),
		MIME: "image/jpeg",
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(smallPhoto)), nil },
	}
	ch <- airpipe.OutgoingFile{
		Name: "CLIP_4K.MOV",
		Size: int64(len(largeVideo)),
		MIME: "video/quicktime",
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(largeVideo)), nil },
	}
	ch <- airpipe.OutgoingFile{
		Name: "IMG_0002.JPG",
		Size: int64(len(smallPhoto)),
		MIME: "image/jpeg",
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(smallPhoto)), nil },
	}
	close(ch)

	err = busA.SendFileChannelWithOffer(context.Background(), idB.ID, &airpipe.TransferOfferPayload{
		Kind:  "photos",
		Count: 3,
	}, ch, nil)
	if err != nil {
		t.Fatalf("SendFileChannelWithOffer failed on mixed photos + >8MiB video to 1-time accepted peer: %v", err)
	}
	if got := offerCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 upfront transfer offer for whole album stream, got %d", got)
	}
	if got := receivedFiles.Load(); got != 3 {
		t.Fatalf("expected all 3 items (2 photos + 1 >8MiB video) delivered, got %d", got)
	}
}

func TestVisualRenderDesktopAndMobileSurfaces(t *testing.T) {
	shotDir := os.Getenv("AIRSEND_VERIFY_SHOTS")
	if shotDir == "" || nsgotest.Target() == "" {
		t.Skip("set AIRSEND_VERIFY_SHOTS under nsgo test -target macos_arm64 to capture real rendered PNGs")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")
	_ = os.MkdirAll(shotDir, 0o755)

	tmp := t.TempDir()
	thumb1 := filepath.Join(tmp, "t1.png")
	thumb2 := filepath.Join(tmp, "t2.png")
	thumb3 := filepath.Join(tmp, "t3.png")
	_ = os.WriteFile(thumb1, makeTinyTestPNG(t), 0o644)
	_ = os.WriteFile(thumb2, makeTinyTestPNG(t), 0o644)
	_ = os.WriteFile(thumb3, makeTinyTestPNG(t), 0o644)

	p1 := airpipe.NodeID{0xa1}
	p2 := airpipe.NodeID{0xa2}
	p3 := airpipe.NodeID{0xa3}

	// 1. Desktop macOS Surface (idle deck + trust banner, composer, settings panel)
	var dInst *airApp
	dApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOff, Compact: ui.CompactOff, System: ui.SystemOn})
		dInst = newAirApp(cx)
		return dInst.renderSurface(cx, false)
	}, nsgotest.Size(430, 540))

	dApp.Post(func() {
		dInst.trustPeer(p1.Hex(), "iPhone 17 Pro")
		dInst.onPeersUpdated([]airpipe.PeerInfo{
			{ID: p1, Alias: "iPhone 17 Pro", Platform: "iOS", IP: "fe80::1%awdl0", RTT: 2 * time.Millisecond},
			{ID: p2, Alias: "Pixel 9", Platform: "Android", IP: "192.168.1.18", RTT: 4 * time.Millisecond},
		})
		dInst.selectPeer(p2.Hex())
		dInst.prependFeed(feedItem{
			ID:        "d1",
			Kind:      "file",
			Direction: "in",
			PeerAlias: "iPhone 17 Pro",
			Title:     "Architecture-Spec.pdf",
			Size:      4_250_000,
			At:        time.Now().Unix(),
		})
		dInst.prependFeed(feedItem{
			ID:        "d2",
			Kind:      "text",
			Direction: "out",
			PeerAlias: "iPhone 17 Pro",
			Title:     "https://airsend.onecat.work",
			Text:      "https://airsend.onecat.work",
			URL:       "https://airsend.onecat.work",
			At:        time.Now().Unix(),
		})
	})
	dApp.Settle()
	time.Sleep(180 * time.Millisecond)
	_ = os.WriteFile(filepath.Join(shotDir, "desktop_main.png"), dApp.CapturePNG(), 0o644)

	dApp.Press("id:btn-open-text-composer")
	dApp.WaitFor("id:quick-text-input", 2*time.Second)
	time.Sleep(160 * time.Millisecond)
	_ = os.WriteFile(filepath.Join(shotDir, "desktop_composer.png"), dApp.CapturePNG(), 0o644)
	dApp.Press("id:btn-close-text-composer")
	dApp.Settle()

	dApp.Press("id:btn-settings")
	dApp.WaitFor("id:settings-sheet", 2*time.Second)
	time.Sleep(180 * time.Millisecond)
	_ = os.WriteFile(filepath.Join(shotDir, "desktop_settings.png"), dApp.CapturePNG(), 0o644)

	// 2. Mobile Touch Surface (3 compact peer pills + trust banner + incoming offer + recent photos + unified dock)
	var mInst *airApp
	mApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactAuto, System: ui.SystemOff})
		mInst = newAirApp(cx)
		return mInst.renderSurface(cx, false)
	}, nsgotest.Size(393, 852))

	mApp.Post(func() {
		mInst.trustPeer(p1.Hex(), "M5 Pro")
		mInst.trustPeer(p3.Hex(), "x200")
		mInst.onPeersUpdated([]airpipe.PeerInfo{
			{ID: p1, Alias: "M5 Pro", Platform: "macOS", IP: "127.0.0.1", RTT: 1 * time.Millisecond},
			{ID: p2, Alias: "iPhone", Platform: "iOS", IP: "192.168.3.12", RTT: 3 * time.Millisecond},
			{ID: p3, Alias: "x200", Platform: "Android", IP: "192.168.3.18", RTT: 4 * time.Millisecond},
		})
		mInst.selectPeer(p2.Hex())
		mInst.pendingOffers.Set([]pendingTransferOffer{
			{
				OfferID:   "of1",
				PeerHex:   p2.Hex(),
				PeerAlias: "iPhone",
				PeerPlat:  "iOS",
				Kind:      "photos",
				Count:     3,
				TotalSize: 8_400_000,
			},
		})
		mInst.recentPhotosPerm.Set("granted")
		mInst.recentPhotos.Set([]recentPhotoItem{
			{ID: "p1", ThumbPath: thumb1, Path: thumb1, Name: "IMG_01.JPG"},
			{ID: "p2", ThumbPath: thumb2, Path: thumb2, Name: "IMG_02.JPG"},
			{ID: "p3", ThumbPath: thumb3, Path: thumb3, Name: "IMG_03.JPG"},
		})
		mInst.prependFeed(feedItem{
			ID:        "m1",
			Kind:      "file",
			Direction: "in",
			PeerAlias: "M5 Pro",
			Title:     "Design-Tokens.zip",
			Size:      12_400_000,
			At:        time.Now().Unix(),
		})
		mInst.prependFeed(feedItem{
			ID:        "m2",
			Kind:      "text",
			Direction: "in",
			PeerAlias: "M5 Pro",
			Title:     "https://airsend.onecat.work",
			Text:      "https://airsend.onecat.work",
			URL:       "https://airsend.onecat.work",
			At:        time.Now().Unix(),
		})
	})
	mApp.Settle()
	time.Sleep(180 * time.Millisecond)
	_ = os.WriteFile(filepath.Join(shotDir, "mobile_main.png"), mApp.CapturePNG(), 0o644)

	mApp.Press("id:recent-photo-p1")
	mApp.Press("id:recent-photo-p2")
	mApp.Settle()
	time.Sleep(160 * time.Millisecond)
	_ = os.WriteFile(filepath.Join(shotDir, "mobile_photo_selected.png"), mApp.CapturePNG(), 0o644)

	mApp.Press("id:btn-clear-selected-photos")
	mApp.Settle()
	mApp.Post(func() {
		mInst.pendingOffers.Set(nil)
	})
	mApp.Settle()
	time.Sleep(160 * time.Millisecond)
	_ = os.WriteFile(filepath.Join(shotDir, "mobile_trust.png"), mApp.CapturePNG(), 0o644)

	mApp.Press("id:btn-open-text-composer")
	mApp.WaitFor("id:quick-text-input", 2*time.Second)
	time.Sleep(160 * time.Millisecond)
	_ = os.WriteFile(filepath.Join(shotDir, "mobile_composer.png"), mApp.CapturePNG(), 0o644)
}

func TestManualProactiveTrustFlowNeverAutoTrustsOnConnect(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless manual proactive trust test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var instA, instB *airApp
	appA := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		instA = newAirApp(cx)
		return instA.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS}), nsgotest.Size(393, 852))
	appB := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		instB = newAirApp(cx)
		return instB.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(412, 915))

	dirA, dirB := t.TempDir(), t.TempDir()
	idA, _ := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	idB, _ := airpipe.LoadIdentity(filepath.Join(dirB, "id"))

	busA, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:        idA,
		Alias:           func() string { return "iPhone Air" },
		Platform:        "iOS",
		Addr:            "127.0.0.1:0",
		ReceiveDir:      func() string { return filepath.Join(dirA, "dl") },
		AutoAccept:      func() bool { return true },
		CanAcceptPeer:   instA.canAcceptPeer,
		IsTrustedPeer:   instA.isExplicitlyTrustedPeer,
		TrustsPeer:      instA.trustsPeerNodeID,
		DisableRadar:    true,
		OnPeersChanged:  func(list []airpipe.PeerInfo) { appA.Post(func() { instA.onPeersUpdated(list) }) },
		OnTransferOffer: instA.onRemoteTransferOffer,
		OnPeerPaired:    func(p airpipe.PeerInfo) { appA.Post(func() { instA.trustPeer(p.ID.Hex(), p.Alias) }) },
		OnClipTextReq: func(p airpipe.PeerInfo, req airpipe.ClipTextRequest) {
			appA.Post(func() { instA.onRemoteClipTextReq(p, req) })
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:        idB,
		Alias:           func() string { return "Redmi K50 Pro" },
		Platform:        "Android",
		Addr:            "127.0.0.1:0",
		ReceiveDir:      func() string { return filepath.Join(dirB, "dl") },
		AutoAccept:      func() bool { return true },
		CanAcceptPeer:   instB.canAcceptPeer,
		IsTrustedPeer:   instB.isExplicitlyTrustedPeer,
		TrustsPeer:      instB.trustsPeerNodeID,
		DisableRadar:    true,
		OnPeersChanged:  func(list []airpipe.PeerInfo) { appB.Post(func() { instB.onPeersUpdated(list) }) },
		OnTransferOffer: instB.onRemoteTransferOffer,
		OnPeerPaired:    func(p airpipe.PeerInfo) { appB.Post(func() { instB.trustPeer(p.ID.Hex(), p.Alias) }) },
		OnClipTextReq: func(p airpipe.PeerInfo, req airpipe.ClipTextRequest) {
			appB.Post(func() { instB.onRemoteClipTextReq(p, req) })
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

	// 1. Merely connecting NEVER auto-trusts either phone and NEVER pops an unsolicited trust banner.
	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	appA.WaitFor("id:peer-"+idB.ID.Hex(), 3*time.Second)
	appB.WaitFor("id:peer-"+idA.ID.Hex(), 3*time.Second)
	if instA.isExplicitlyTrustedUntracked(idB.ID.Hex()) || instB.isExplicitlyTrustedUntracked(idA.ID.Hex()) {
		t.Fatal("connecting must never auto-trust a device without explicit user action")
	}
	if appA.Exists("id:banner-trust-"+idB.ID.Hex()) || appB.Exists("id:banner-trust-"+idA.ID.Hex()) {
		t.Fatal("connecting must never pop an unsolicited trust banner")
	}

	// 2. User proactively taps the nearby peer pill on Phone A -> reveals 1-tap manual Trust action bar (>= 44pt).
	appA.Press("id:peer-" + idB.ID.Hex())
	appA.WaitFor("id:btn-trust-"+idB.ID.Hex(), 2*time.Second)
	if f := appA.Find("id:btn-trust-" + idB.ID.Hex()).Frame; f.Size.Height < 43.5 {
		t.Fatalf("iOS manual trust button height = %.1fpt, want >= 44pt", f.Size.Height)
	}

	// 3. Also verify Settings -> Connected Devices provides an explicit manual Trust button (>= 48dp on Android).
	appB.Press("id:btn-settings")
	appB.WaitFor("id:btn-settings-trust-"+idA.ID.Hex(), 2*time.Second)
	if f := appB.Find("id:btn-settings-trust-" + idA.ID.Hex()).Frame; f.Size.Height < 47.5 {
		t.Fatalf("Android settings trust button height = %.1fdp, want >= 48dp", f.Size.Height)
	}
	appB.Press("id:btn-close-settings")
	appB.Settle()

	// 4. User taps "Add to My Devices" on Phone A -> A pairs immediately and notifies B via HELLO_UPDATE -> B taps "Link".
	appA.Press("id:btn-trust-" + idB.ID.Hex())
	appB.WaitFor("id:btn-trust-"+idA.ID.Hex(), 3*time.Second)
	appB.Press("id:btn-trust-" + idA.ID.Hex())
	appA.WaitUntil(3*time.Second, func() bool { return instA.isExplicitlyTrustedUntracked(idB.ID.Hex()) })
	appB.WaitUntil(3*time.Second, func() bool { return instB.isExplicitlyTrustedUntracked(idA.ID.Hex()) })

	// 5. After 1-tap bidirectional pairing, transfers require zero confirmation in BOTH directions.
	appA.Post(func() { instA.pushTextNow("manual-trust-zero-confirm", true, false) })
	appA.Settle()
	appB.WaitFor("text:manual-trust-zero-confirm >> nth=0", 3*time.Second)
	appB.Post(func() { instB.pushTextNow("reverse-pair-zero-confirm", true, false) })
	appB.Settle()
	appA.WaitFor("text:reverse-pair-zero-confirm >> nth=0", 3*time.Second)
	if len(instB.pendingOffers.GetUntracked()) != 0 || len(instA.pendingOffers.GetUntracked()) != 0 {
		t.Fatal("expected zero confirmation prompts in either direction after 1-tap bidirectional pairing")
	}
}

func TestTwoDeclineSpamAutoMuteAndDesktopIncomingFileClipboardPaste(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless spam mute & desktop file clipboard paste test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var macInst *airApp
	macApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		macInst = newAirApp(cx)
		return macInst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, ClipboardItems: true, ClipboardFiles: true}), nsgotest.Size(430, 560))

	// 1. Declining an unpaired stranger twice mutes further unsolicited offers for the rest of the session.
	strangerID := airpipe.NodeID{0xaa, 0xbb, 0xcc, 0x11}
	stranger := airpipe.PeerInfo{ID: strangerID, Alias: "CoffeeShopTroll", Platform: "Windows"}
	for i := 1; i <= 2; i++ {
		offerID := fmt.Sprintf("spam-%d", i)
		var declined atomic.Bool
		macInst.onRemoteTransferOffer(stranger, airpipe.TransferOfferPayload{
			OfferID: offerID,
			Kind:    "files",
			Count:   1,
			Preview: "spam.exe",
		}, func(accept, _ bool, _ string) {
			if !accept {
				declined.Store(true)
			}
		})
		macApp.WaitFor("id:btn-decline-offer-"+offerID, 2*time.Second)
		macApp.Press("id:btn-decline-offer-" + offerID)
		macApp.WaitUntil(2*time.Second, declined.Load)
	}
	// 3rd offer from the same NodeID must be silently auto-declined without mounting a banner.
	var thirdAutoDeclined atomic.Bool
	macInst.onRemoteTransferOffer(stranger, airpipe.TransferOfferPayload{
		OfferID: "spam-3",
		Kind:    "files",
		Count:   1,
		Preview: "spam3.exe",
	}, func(accept, _ bool, _ string) {
		if !accept {
			thirdAutoDeclined.Store(true)
		}
	})
	macApp.WaitUntil(2*time.Second, thirdAutoDeclined.Load)
	if macApp.Exists("id:banner-offer-spam-3") || len(macInst.pendingOffers.GetUntracked()) != 0 {
		t.Fatal("expected 3rd offer from twice-declined peer to be silently auto-muted")
	}

	// 2. Normal photo/file received on Desktop from "My Devices" automatically populates OS file clipboard for 0-click Cmd+V paste.
	myPhoneID := airpipe.NodeID{0x11, 0x22, 0x33, 0x44}
	myPhone := airpipe.PeerInfo{ID: myPhoneID, Alias: "iPhone Air", Platform: "iOS"}
	dlFile := filepath.Join(t.TempDir(), "Contract-Signed.pdf")
	if err := os.WriteFile(dlFile, []byte("%PDF-1.7 signed"), 0o644); err != nil {
		t.Fatal(err)
	}
	macApp.Post(func() {
		macInst.trustPeer(myPhoneID.Hex(), "iPhone Air")
		macInst.onRemoteFile(myPhone, airpipe.ReceivedFile{
			Name:      "Contract-Signed.pdf",
			Path:      dlFile,
			Relative:  "Contract-Signed.pdf",
			Size:      15,
			MIME:      "application/pdf",
			Clipboard: false, // sent normally from phone Files/Photos, NOT as clipboard copy
		})
	})
	macApp.Settle()

	var gotClipPath atomic.Value
	macApp.WaitUntil(2*time.Second, func() bool {
		macInst.cx.ReadClipboardFiles(func(uris []string) {
			for _, u := range uris {
				if p, ok := fileURLToPath(u); ok && filepath.Clean(p) == filepath.Clean(dlFile) {
					gotClipPath.Store(p)
				}
			}
		})
		v, _ := gotClipPath.Load().(string)
		return v != ""
	})
}

func TestRecentPhotoStripZeroSquishZeroJumpAndInputCaretCenterline(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless recent photo stability & input centerline geometry test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	tmp := t.TempDir()
	img1 := filepath.Join(tmp, "p1.png")
	img2 := filepath.Join(tmp, "p2.png")
	_ = os.WriteFile(img1, makeTinyTestPNG(t), 0o644)
	_ = os.WriteFile(img2, makeTinyTestPNG(t), 0o644)

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(412, 915))

	peerID := airpipe.NodeID{0x77}
	app.Post(func() {
		inst.trustPeer(peerID.Hex(), "M5 Pro")
		inst.onPeersUpdated([]airpipe.PeerInfo{{ID: peerID, Alias: "M5 Pro", Platform: "macOS", IP: "127.0.0.1"}})
		inst.recentPhotosPerm.Set("granted")
		inst.recentPhotos.Set([]recentPhotoItem{
			{ID: "p1", ThumbPath: img1, Path: img1, Name: "p1.png"},
			{ID: "p2", ThumbPath: img2, Path: img2, Name: "p2.png"},
		})
	})
	app.WaitFor("id:recent-photos-strip", 2*time.Second)
	app.WaitFor("id:recent-photo-img-p1", 2*time.Second)

	stripBefore := app.Find("id:recent-photos-strip").Frame
	imgBefore := app.Find("id:recent-photo-img-p1").Frame
	dockBefore := app.Find("id:mobile-composer-dock").Frame

	// Selecting a photo must NEVER push the strip upward and must NEVER squish the thumbnail image!
	app.Press("id:recent-photo-p1")
	app.WaitFor("id:recent-photo-selected-p1", 2*time.Second)
	app.WaitFor("id:btn-send-selected-photos", 2*time.Second)

	stripAfter := app.Find("id:recent-photos-strip").Frame
	imgAfter := app.Find("id:recent-photo-img-p1").Frame
	dockAfter := app.Find("id:mobile-composer-dock").Frame

	if stripAfter.Origin.Y != stripBefore.Origin.Y || stripAfter.Size.Height != stripBefore.Size.Height {
		t.Fatalf("recent-photos-strip jumped vertically on selection: before=%+v after=%+v", stripBefore, stripAfter)
	}
	if imgAfter != imgBefore {
		t.Fatalf("recent-photo-img-p1 squished or shifted when selected: before=%+v after=%+v", imgBefore, imgAfter)
	}
	if dockAfter.Size.Height != dockBefore.Size.Height {
		t.Fatalf("mobile-composer-dock changed height during photo selection morph: before=%.1f after=%.1f", dockBefore.Size.Height, dockAfter.Size.Height)
	}

	// Clearing photo selection restores the default 4-action dock with zero vertical jump.
	app.Press("id:btn-clear-selected-photos")
	app.WaitFor("id:btn-open-text-composer", 2*time.Second)
	stripCleared := app.Find("id:recent-photos-strip").Frame
	if stripCleared.Origin.Y != stripBefore.Origin.Y {
		t.Fatalf("recent-photos-strip jumped on clear: before=%.1f cleared=%.1f", stripBefore.Origin.Y, stripCleared.Origin.Y)
	}

	// Opening text composer must align [✕], multiline input 1st-line box, and [↑] on the exact same centerline!
	app.Press("id:btn-open-text-composer")
	app.WaitFor("id:quick-text-input", 2*time.Second)
	inFrame := app.Find("id:quick-text-input").Frame
	closeFrame := app.Find("id:btn-close-text-composer").Frame
	sendFrame := app.Find("id:btn-send-text").Frame
	inCenterY := inFrame.Origin.Y + inFrame.Size.Height/2
	closeCenterY := closeFrame.Origin.Y + closeFrame.Size.Height/2
	sendCenterY := sendFrame.Origin.Y + sendFrame.Size.Height/2
	if diff := inCenterY - sendCenterY; diff < -1.0 || diff > 1.0 {
		t.Fatalf("quick-text-input centerline %.1f misaligned with send button %.1f (in=%+v send=%+v)", inCenterY, sendCenterY, inFrame, sendFrame)
	}
	if diff := inCenterY - closeCenterY; diff < -1.0 || diff > 1.0 {
		t.Fatalf("quick-text-input centerline %.1f misaligned with close button %.1f (in=%+v close=%+v)", inCenterY, closeCenterY, inFrame, closeFrame)
	}
}

func TestComposerSharedElementHeroTransitionAcrossAllPlatforms(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless ManualFrames mid-flight Shared Element Hero interpolation test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	cases := []struct {
		name           string
		os             core.OS
		w, h           core.Points
		mobile         bool
		wantOpenCurve  core.LayoutCurve
		wantCloseCurve core.LayoutCurve
		wantOpenDamp   float64
	}{
		{name: "ios_uikit_spring", os: core.OSIOS, w: 393, h: 852, mobile: true, wantOpenCurve: core.LayoutSpring, wantCloseCurve: core.LayoutSpring, wantOpenDamp: 0.84},
		{name: "android_m3_container_transform", os: core.OSAndroid, w: 412, h: 915, mobile: true, wantOpenCurve: core.LayoutSpring, wantCloseCurve: core.LayoutSpring, wantOpenDamp: 0.86},
		{name: "macos_appkit_spring", os: core.OSMacOS, w: 430, h: 540, mobile: false, wantOpenCurve: core.LayoutSpring, wantCloseCurve: core.LayoutSpring, wantOpenDamp: 0.88},
		{name: "windows_fluent_decel", os: core.OSWindows, w: 430, h: 540, mobile: false, wantOpenCurve: core.LayoutSpring, wantCloseCurve: core.LayoutSpring, wantOpenDamp: 1.08},
		{name: "linux_adwaita_ease", os: core.OSLinux, w: 430, h: 540, mobile: false, wantOpenCurve: core.LayoutEaseOut, wantCloseCurve: core.LayoutEaseInEaseOut, wantOpenDamp: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var inst *airApp
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				inst = newAirApp(cx)
				return inst.renderSurface(cx, false)
			}, nsgotest.Environment(core.Environment{OS: tc.os}), nsgotest.Size(tc.w, tc.h), nsgotest.ManualFrames())

			peerID := airpipe.NodeID{0x88}
			app.Post(func() {
				inst.trustPeer(peerID.Hex(), "Peer")
				inst.onPeersUpdated([]airpipe.PeerInfo{{ID: peerID, Alias: "Peer", Platform: "macOS", IP: "127.0.0.1"}})
			})
			app.Settle()

			idleHeroSel := "id:btn-open-text-composer"
			if tc.mobile {
				idleHeroSel = "id:composer-hero-pill"
			}
			pillBefore := app.Find(idleHeroSel).ShownFrame
			if pillBefore.Size.Width <= 0 || pillBefore.Size.Height <= 0 {
				t.Fatalf("%s: expected non-empty idle hero pill frame, got %+v", tc.name, pillBefore)
			}

			// 1. Open composer: t=0ms ShownFrame must match idle hero pill bounds; t=80ms must interpolate smoothly leftward/wider.
			app.Press("id:btn-open-text-composer")
			if app.LayoutAnimation == nil || app.LayoutAnimation.Update == nil {
				t.Fatalf("%s: opening composer did not trigger LayoutAnimation", tc.name)
			}
			if app.LayoutAnimation.Update.Curve != tc.wantOpenCurve {
				t.Fatalf("%s: open curve = %v, want %v", tc.name, app.LayoutAnimation.Update.Curve, tc.wantOpenCurve)
			}
			if tc.wantOpenDamp > 0 && app.LayoutAnimation.Update.DampingRatio != tc.wantOpenDamp {
				t.Fatalf("%s: open damping ratio = %v, want %v", tc.name, app.LayoutAnimation.Update.DampingRatio, tc.wantOpenDamp)
			}
			cardNode := app.Find("id:composer-hero-card")
			cardAtZero := cardNode.ShownFrame
			cardTarget := cardNode.Frame
			if diffW := cardAtZero.Size.Width - pillBefore.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%s: hero card at t=0ms width %.1f did not start from pill width %.1f", tc.name, cardAtZero.Size.Width, pillBefore.Size.Width)
			}
			if diffX := cardAtZero.Origin.X - pillBefore.Origin.X; diffX < -1.0 || diffX > 1.0 {
				t.Fatalf("%s: hero card at t=0ms X %.1f did not start from pill X %.1f", tc.name, cardAtZero.Origin.X, pillBefore.Origin.X)
			}

			app.Advance(80 * time.Millisecond)
			cardMid := app.Find("id:composer-hero-card").ShownFrame
			if !(cardMid.Size.Width > pillBefore.Size.Width+10 && cardMid.Size.Width < cardTarget.Size.Width-5) {
				t.Fatalf("%s: expected smooth mid-flight width interpolation at t=80ms: pill=%.1f mid=%.1f target=%.1f",
					tc.name, pillBefore.Size.Width, cardMid.Size.Width, cardTarget.Size.Width)
			}
			if !(cardMid.Origin.X < pillBefore.Origin.X-10 && cardMid.Origin.X > cardTarget.Origin.X+2) {
				t.Fatalf("%s: expected smooth mid-flight X interpolation at t=80ms: pillX=%.1f midX=%.1f targetX=%.1f",
					tc.name, pillBefore.Origin.X, cardMid.Origin.X, cardTarget.Origin.X)
			}

			app.Advance(900 * time.Millisecond)
			cardSettled := app.Find("id:composer-hero-card").ShownFrame
			if diffW := cardSettled.Size.Width - cardTarget.Size.Width; diffW < -0.5 || diffW > 0.5 {
				t.Fatalf("%s: settled card width %.1f != target %.1f", tc.name, cardSettled.Size.Width, cardTarget.Size.Width)
			}

			// 2. Close via Cancel / ✕: t=0ms ShownFrame of restored pill starts at full card width and contracts smoothly at t=70ms.
			app.Press("id:btn-close-text-composer")
			if app.LayoutAnimation == nil || app.LayoutAnimation.Update == nil || app.LayoutAnimation.Update.Curve != tc.wantCloseCurve {
				t.Fatalf("%s: close curve mismatch: %+v", tc.name, app.LayoutAnimation)
			}
			pillCloseZero := app.Find(idleHeroSel).ShownFrame
			if diffW := pillCloseZero.Size.Width - cardTarget.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%s: closing hero pill at t=0ms width %.1f did not start from expanded card width %.1f", tc.name, pillCloseZero.Size.Width, cardTarget.Size.Width)
			}
			app.Advance(70 * time.Millisecond)
			pillCloseMid := app.Find(idleHeroSel).ShownFrame
			if !(pillCloseMid.Size.Width < cardTarget.Size.Width-10 && pillCloseMid.Size.Width > pillBefore.Size.Width+4) {
				t.Fatalf("%s: expected smooth reverse contraction at t=70ms: full=%.1f mid=%.1f pill=%.1f",
					tc.name, cardTarget.Size.Width, pillCloseMid.Size.Width, pillBefore.Size.Width)
			}
			app.Advance(900 * time.Millisecond)

			// 3. Re-open via programmatic setDraftText and close via Send (submitDraftText) + Escape/Back.
			app.Post(func() { inst.setDraftText("shared-element-msg") })
			app.Settle()
			if openMidW := app.Find("id:composer-hero-card").ShownFrame.Size.Width; openMidW > pillBefore.Size.Width+2 {
				t.Fatalf("%s: programmatic setDraftText skipped t=0 hero start: got %.1f want %.1f", tc.name, openMidW, pillBefore.Size.Width)
			}
			app.Advance(900 * time.Millisecond)

			app.Press("id:btn-send-text")
			sendCloseZero := app.Find(idleHeroSel).ShownFrame
			if diffW := sendCloseZero.Size.Width - cardTarget.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%s: submitting draft skipped reverse hero start: got %.1f want %.1f", tc.name, sendCloseZero.Size.Width, cardTarget.Size.Width)
			}
			app.Advance(1200 * time.Millisecond)

			// Verify Escape (Desktop) and System Back (Android/Mobile) also trigger reverse Hero transition.
			app.Press("id:btn-open-text-composer")
			app.Advance(900 * time.Millisecond)
			if tc.mobile {
				app.Back()
			} else {
				app.Key("Escape")
			}
			backCloseZero := app.Find(idleHeroSel).ShownFrame
			if diffW := backCloseZero.Size.Width - cardTarget.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%s: Escape/Back dismiss skipped reverse hero start: got %.1f want %.1f", tc.name, backCloseZero.Size.Width, cardTarget.Size.Width)
			}
			app.Advance(900 * time.Millisecond)
		})
	}

	// 4. ReduceMotion must snap immediately with zero mid-flight motion.
	t.Run("reduce_motion_snaps_cleanly", func(t *testing.T) {
		var inst *airApp
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			inst = newAirApp(cx)
			return inst.renderSurface(cx, false)
		}, nsgotest.Environment(core.Environment{OS: core.OSIOS, ReduceMotion: true}), nsgotest.Size(393, 852), nsgotest.ManualFrames())

		peerID := airpipe.NodeID{0x89}
		app.Post(func() {
			inst.trustPeer(peerID.Hex(), "Mac")
			inst.onPeersUpdated([]airpipe.PeerInfo{{ID: peerID, Alias: "Mac", Platform: "macOS", IP: "127.0.0.1"}})
		})
		app.Settle()

		app.Press("id:btn-open-text-composer")
		card := app.Find("id:composer-hero-card")
		if card.ShownFrame != card.Frame {
			t.Fatalf("ReduceMotion must snap ShownFrame %+v directly to target Frame %+v", card.ShownFrame, card.Frame)
		}
	})
}

func TestAdditionalSharedElementAndFollowerTransitionsAcrossPlatforms(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless ManualFrames mid-flight Shared Element & Follower verification")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	tmp := t.TempDir()
	img1 := filepath.Join(tmp, "s1.png")
	img2 := filepath.Join(tmp, "s2.png")
	_ = os.WriteFile(img1, makeTinyTestPNG(t), 0o644)
	_ = os.WriteFile(img2, makeTinyTestPNG(t), 0o644)

	// 1. Mobile (Android & iOS): peer follower slide, photo-selection dock morph, paste<->ok morph, in-row search hero (0pt list jump), and settings disclosures.
	for _, osKind := range []core.OS{core.OSAndroid, core.OSIOS} {
		t.Run("mobile_"+normalizeLocalOSName(osKind), func(t *testing.T) {
			var inst *airApp
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				inst = newAirApp(cx)
				return inst.renderSurface(cx, false)
			}, nsgotest.Environment(core.Environment{OS: osKind}), nsgotest.Size(393, 852), nsgotest.ManualFrames())

			p1, p2 := airpipe.NodeID{0x91}, airpipe.NodeID{0x92}
			nowUnix := time.Now().Unix()
			app.Post(func() {
				inst.trustPeer(p1.Hex(), "M5 Pro")
				inst.trustPeer(p2.Hex(), "Studio PC")
				inst.onPeersUpdated([]airpipe.PeerInfo{
					{ID: p1, Alias: "M5 Pro", Platform: "macOS", IP: "127.0.0.1"},
					{ID: p2, Alias: "Studio PC", Platform: "Windows", IP: "192.168.1.9"},
				})
				inst.recentPhotosPerm.Set("granted")
				inst.recentPhotos.Set([]recentPhotoItem{
					{ID: "p1", ThumbPath: img1, Path: img1, Name: "s1.png"},
					{ID: "p2", ThumbPath: img2, Path: img2, Name: "s2.png"},
				})
				for i := 0; i < 4; i++ {
					inst.prependFeed(feedItem{
						ID:        fmt.Sprintf("f%d", i),
						Kind:      "text",
						Direction: "in",
						PeerAlias: "M5 Pro",
						Title:     fmt.Sprintf("note-%d", i),
						Text:      fmt.Sprintf("note-%d", i),
						At:        nowUnix,
					})
				}
			})
			app.Settle()
			app.Advance(500 * time.Millisecond)

			// (a) Top-bar peer selection indicator slides smoothly from peer-all to peer-p2 via FollowTransition.
			indStart := app.Find("id:mesh-active-indicator").ShownFrame
			app.Press("id:peer-" + p2.Hex())
			indTarget := app.Find("id:mesh-active-indicator").Frame
			indAtZero := app.Find("id:mesh-active-indicator").ShownFrame
			if diffX := indAtZero.Origin.X - indStart.Origin.X; diffX < -1.0 || diffX > 1.0 {
				t.Fatalf("%v: follower indicator jumped at t=0: start=%.1f atZero=%.1f", osKind, indStart.Origin.X, indAtZero.Origin.X)
			}
			app.Advance(80 * time.Millisecond)
			indMid := app.Find("id:mesh-active-indicator").ShownFrame
			if !(indMid.Origin.X > indStart.Origin.X+15 && indMid.Origin.X < indTarget.Origin.X-5) {
				t.Fatalf("%v: follower indicator did not glide mid-flight at t=80ms: start=%.1f mid=%.1f target=%.1f",
					osKind, indStart.Origin.X, indMid.Origin.X, indTarget.Origin.X)
			}
			app.Advance(700 * time.Millisecond)

			// (b) Mobile photo selection dock morph: expands smoothly with 0.0pt photo strip jump, and contracts smoothly on clear.
			stripYBefore := app.Find("id:recent-photos-strip").ShownFrame.Origin.Y
			dockActionsBefore := app.Find("id:mobile-dock-actions").ShownFrame
			app.Press("id:recent-photo-p1")
			selBarZero := app.Find("id:mobile-photo-sel-bar").ShownFrame
			selBarTarget := app.Find("id:mobile-photo-sel-bar").Frame
			if diffW := selBarZero.Size.Width - dockActionsBefore.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%v: photo selection bar skipped t=0 hero width: got %.1f want %.1f", osKind, selBarZero.Size.Width, dockActionsBefore.Size.Width)
			}
			app.Advance(80 * time.Millisecond)
			selBarMid := app.Find("id:mobile-photo-sel-bar").ShownFrame
			if !(selBarMid.Size.Width > dockActionsBefore.Size.Width+8 && selBarMid.Size.Width < selBarTarget.Size.Width-2) {
				t.Fatalf("%v: photo selection bar did not interpolate mid-flight: before=%.1f mid=%.1f target=%.1f",
					osKind, dockActionsBefore.Size.Width, selBarMid.Size.Width, selBarTarget.Size.Width)
			}
			if stripYMid := app.Find("id:recent-photos-strip").ShownFrame.Origin.Y; stripYMid != stripYBefore {
				t.Fatalf("%v: recent-photos-strip jumped mid-flight: before=%.1f mid=%.1f", osKind, stripYBefore, stripYMid)
			}
			app.Advance(700 * time.Millisecond)

			app.Press("id:btn-clear-selected-photos")
			dockCloseZero := app.Find("id:mobile-dock-actions").ShownFrame
			if diffW := dockCloseZero.Size.Width - selBarTarget.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%v: clearing photo selection skipped reverse hero width: got %.1f want %.1f", osKind, dockCloseZero.Size.Width, selBarTarget.Size.Width)
			}
			app.Advance(700 * time.Millisecond)

			// (c) Recent feed header in-row search expansion: expands leftward from magnifying glass with 0.0pt vertical list jump; Back closes it smoothly.
			listYBefore := app.Find("id:recent-feed-list").Frame.Origin.Y
			searchPillBefore := app.Find("id:feed-search-pill").ShownFrame
			app.Press("id:btn-toggle-feed-search")
			if listYAfter := app.Find("id:recent-feed-list").Frame.Origin.Y; listYAfter != listYBefore {
				t.Fatalf("%v: opening feed search shifted recent-feed-list vertically: before=%.1f after=%.1f", osKind, listYBefore, listYAfter)
			}
			searchBarZero := app.Find("id:feed-search-bar").ShownFrame
			searchBarTarget := app.Find("id:feed-search-bar").Frame
			if diffW := searchBarZero.Size.Width - searchPillBefore.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%v: feed-search-bar at t=0 width %.1f != pill width %.1f", osKind, searchBarZero.Size.Width, searchPillBefore.Size.Width)
			}
			app.Advance(80 * time.Millisecond)
			searchBarMid := app.Find("id:feed-search-bar").ShownFrame
			if !(searchBarMid.Size.Width > searchPillBefore.Size.Width+20 && searchBarMid.Size.Width < searchBarTarget.Size.Width-10) {
				t.Fatalf("%v: feed-search-bar did not interpolate mid-flight: pill=%.1f mid=%.1f target=%.1f",
					osKind, searchPillBefore.Size.Width, searchBarMid.Size.Width, searchBarTarget.Size.Width)
			}
			app.Advance(700 * time.Millisecond)

			app.Back()
			searchCloseZero := app.Find("id:feed-search-pill").ShownFrame
			if diffW := searchCloseZero.Size.Width - searchBarTarget.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%v: Back closing feed search skipped reverse hero start: got %.1f want %.1f", osKind, searchCloseZero.Size.Width, searchBarTarget.Size.Width)
			}
			app.Advance(700 * time.Millisecond)
		})
	}

	// 2. Desktop (macOS, Windows, Linux): peer follower, paste<->ok checkmark morph, in-row search + Escape, Settings alias & manual IP hero disclosures.
	for _, osKind := range []core.OS{core.OSMacOS, core.OSWindows, core.OSLinux} {
		t.Run("desktop_"+normalizeLocalOSName(osKind), func(t *testing.T) {
			var inst *airApp
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				inst = newAirApp(cx)
				return inst.renderSurface(cx, false)
			}, nsgotest.Environment(core.Environment{OS: osKind}), nsgotest.Size(430, 540), nsgotest.ManualFrames())

			p1, p2 := airpipe.NodeID{0xa1}, airpipe.NodeID{0xa2}
			nowUnix := time.Now().Unix()
			app.Post(func() {
				inst.trustPeer(p1.Hex(), "iPhone Air")
				inst.trustPeer(p2.Hex(), "vivo x200")
				inst.onPeersUpdated([]airpipe.PeerInfo{
					{ID: p1, Alias: "iPhone Air", Platform: "iOS", IP: "127.0.0.1"},
					{ID: p2, Alias: "vivo x200", Platform: "Android", IP: "192.168.1.18"},
				})
				for i := 0; i < 3; i++ {
					inst.prependFeed(feedItem{
						ID:        fmt.Sprintf("df%d", i),
						Kind:      "text",
						Direction: "in",
						PeerAlias: "iPhone Air",
						Title:     fmt.Sprintf("clip-%d", i),
						Text:      fmt.Sprintf("clip-%d", i),
						At:        nowUnix,
					})
				}
			})
			app.Settle()
			app.Advance(500 * time.Millisecond)

			// (a) Top-bar peer follower slide
			indStart := app.Find("id:mesh-active-indicator").ShownFrame
			app.Press("id:peer-" + p2.Hex())
			indTarget := app.Find("id:mesh-active-indicator").Frame
			app.Advance(75 * time.Millisecond)
			indMid := app.Find("id:mesh-active-indicator").ShownFrame
			if !(indMid.Origin.X > indStart.Origin.X+15 && indMid.Origin.X < indTarget.Origin.X-4) {
				t.Fatalf("%v: desktop peer follower did not glide mid-flight: start=%.1f mid=%.1f target=%.1f",
					osKind, indStart.Origin.X, indMid.Origin.X, indTarget.Origin.X)
			}
			app.Advance(700 * time.Millisecond)

			// (b) Paste pill <-> green send-ok checkmark Shared Element morph
			pasteBefore := app.Find("id:btn-send-clipboard").ShownFrame
			app.Post(func() { inst.flashComposerSent() })
			app.Settle()
			okZero := app.Find("id:btn-send-ok").ShownFrame
			okTarget := app.Find("id:btn-send-ok").Frame
			if diffW := okZero.Size.Width - pasteBefore.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%v: btn-send-ok skipped t=0 hero start from paste width: got %.1f want %.1f", osKind, okZero.Size.Width, pasteBefore.Size.Width)
			}
			app.Advance(960 * time.Millisecond) // crosses 950ms reset timer
			pasteRestoreZero := app.Find("id:btn-send-clipboard").ShownFrame
			if !(pasteRestoreZero.Size.Width < pasteBefore.Size.Width-5 && pasteRestoreZero.Size.Width >= okTarget.Size.Width-1) {
				t.Fatalf("%v: btn-send-clipboard did not morph back from btn-send-ok width: restore=%.1f ok=%.1f full=%.1f",
					osKind, pasteRestoreZero.Size.Width, okTarget.Size.Width, pasteBefore.Size.Width)
			}
			app.Advance(700 * time.Millisecond)

			// (c) In-row feed search + Escape reverse Hero contraction
			listYBefore := app.Find("id:recent-feed-list").Frame.Origin.Y
			pillBefore := app.Find("id:feed-search-pill").ShownFrame
			app.Press("id:btn-toggle-feed-search")
			if gotY := app.Find("id:recent-feed-list").Frame.Origin.Y; gotY != listYBefore {
				t.Fatalf("%v: desktop feed search shifted list vertically: %.1f -> %.1f", osKind, listYBefore, gotY)
			}
			barTarget := app.Find("id:feed-search-bar").Frame
			if diffW := app.Find("id:feed-search-bar").ShownFrame.Size.Width - pillBefore.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%v: desktop feed-search-bar skipped t=0 hero start", osKind)
			}
			app.Advance(700 * time.Millisecond)
			app.Key("Escape")
			if diffW := app.Find("id:feed-search-pill").ShownFrame.Size.Width - barTarget.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%v: Escape closing desktop feed search skipped reverse hero start", osKind)
			}
			app.Advance(700 * time.Millisecond)

			// (d) Settings inline disclosures: Alias Edit & Manual IP Connect Shared Element Hero
			app.Press("id:btn-settings")
			app.Advance(400 * time.Millisecond)

			aliasPill := app.Find("id:alias-hero-pill").ShownFrame
			app.Press("id:btn-edit-alias")
			aliasEdZero := app.Find("id:alias-hero-editor").ShownFrame
			aliasEdTarget := app.Find("id:alias-hero-editor").Frame
			if diffW := aliasEdZero.Size.Width - aliasPill.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%v: alias-hero-editor skipped t=0 hero width: got %.1f want %.1f", osKind, aliasEdZero.Size.Width, aliasPill.Size.Width)
			}
			app.Advance(70 * time.Millisecond)
			if midW := app.Find("id:alias-hero-editor").ShownFrame.Size.Width; !(midW > aliasPill.Size.Width+15 && midW < aliasEdTarget.Size.Width-5) {
				t.Fatalf("%v: alias-hero-editor did not interpolate mid-flight: pill=%.1f mid=%.1f target=%.1f", osKind, aliasPill.Size.Width, midW, aliasEdTarget.Size.Width)
			}
			app.Advance(700 * time.Millisecond)
			app.Press("id:btn-save-alias")
			if diffW := app.Find("id:alias-hero-pill").ShownFrame.Size.Width - aliasEdTarget.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%v: saving alias skipped reverse hero contraction", osKind)
			}
			app.Advance(700 * time.Millisecond)

			manualPill := app.Find("id:manual-addr-hero-pill").ShownFrame
			app.Press("id:btn-open-manual-addr")
			manualEdZero := app.Find("id:manual-addr-hero-editor").ShownFrame
			manualEdTarget := app.Find("id:manual-addr-hero-editor").Frame
			if diffW := manualEdZero.Size.Width - manualPill.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%v: manual-addr-hero-editor skipped t=0 hero width: got %.1f want %.1f", osKind, manualEdZero.Size.Width, manualPill.Size.Width)
			}
			app.Advance(70 * time.Millisecond)
			if midW := app.Find("id:manual-addr-hero-editor").ShownFrame.Size.Width; !(midW > manualPill.Size.Width+15 && midW < manualEdTarget.Size.Width-5) {
				t.Fatalf("%v: manual-addr-hero-editor did not interpolate mid-flight: pill=%.1f mid=%.1f target=%.1f", osKind, manualPill.Size.Width, midW, manualEdTarget.Size.Width)
			}
			app.Advance(700 * time.Millisecond)
			app.Press("id:btn-close-manual-addr")
			if diffW := app.Find("id:manual-addr-hero-pill").ShownFrame.Size.Width - manualEdTarget.Size.Width; diffW < -1.0 || diffW > 1.0 {
				t.Fatalf("%v: closing manual addr skipped reverse hero contraction", osKind)
			}
			app.Advance(700 * time.Millisecond)
		})
	}

	// 3. Desktop Top Floating Obsidian Portal Island: 412pt large-file prompt -> 384pt outbound island morph.
	t.Run("desktop_portal_island_morph", func(t *testing.T) {
		bigFile := filepath.Join(tmp, "Archive-4K.mov")
		_ = os.WriteFile(bigFile, []byte("video-payload"), 0o644)

		var inst *airApp
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			inst = newAirApp(cx)
			return inst.renderDesktopDropCard(cx)
		}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(440, 180), nsgotest.ManualFrames())

		p1 := airpipe.NodeID{0xb1}
		app.Post(func() {
			inst.trustPeer(p1.Hex(), "iPhone 17 Pro")
			inst.onPeersUpdated([]airpipe.PeerInfo{{ID: p1, Alias: "iPhone 17 Pro", Platform: "iOS", IP: "127.0.0.1"}})
			inst.largeClipPrompt.Set(&largeClipPromptState{
				Paths:       []string{bigFile},
				FileName:    "Archive-4K.mov",
				TotalSize:   52_000_000,
				TargetLabel: "iPhone 17 Pro",
			})
		})
		app.Settle()

		promptBefore := app.Find("id:desktop-large-clip-prompt").ShownFrame
		app.Press("id:btn-large-clip-send")
		outZero := app.Find("id:desktop-portal-outbound").ShownFrame
		outTarget := app.Find("id:desktop-portal-outbound").Frame
		if diffW := outZero.Size.Width - promptBefore.Size.Width; diffW < -1.0 || diffW > 1.0 {
			t.Fatalf("portal outbound island skipped t=0 hero start width: got %.1f want %.1f", outZero.Size.Width, promptBefore.Size.Width)
		}
		app.Advance(70 * time.Millisecond)
		outMid := app.Find("id:desktop-portal-outbound").ShownFrame
		if !(outMid.Size.Width < promptBefore.Size.Width-2 && outMid.Size.Width > outTarget.Size.Width+1) {
			t.Fatalf("portal outbound island did not smoothly narrow mid-flight: prompt=%.1f mid=%.1f target=%.1f",
				promptBefore.Size.Width, outMid.Size.Width, outTarget.Size.Width)
		}
		app.Advance(700 * time.Millisecond)
	})
}

func TestCrossPlatformZeroRecycledCellGhostingAndIOSKeyboardSync(t *testing.T) {
	t.Setenv("AIRSEND_OFFLINE", "1")
	items := makeBenchFixtures(t, 25)

	type osTarget struct {
		name string
		env  core.Environment
		w, h core.Points
	}
	allTargets := []osTarget{
		{name: "ios", env: core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, SafeArea: core.Edges{Top: 59, Bottom: 34}}, w: 393, h: 720},
		{name: "android", env: core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, SafeArea: core.Edges{Top: 40, Bottom: 24}}, w: 412, h: 760},
		{name: "macos", env: core.Environment{OS: core.OSMacOS}, w: 420, h: 520},
		{name: "windows", env: core.Environment{OS: core.OSWindows}, w: 420, h: 520},
		{name: "linux", env: core.Environment{OS: core.OSLinux}, w: 420, h: 520},
	}

	for _, tc := range allTargets {
		t.Run("zero_ghost_"+tc.name, func(t *testing.T) {
			for _, opening := range []bool{true, false} {
				anim := composerHeroAnimationForOS(tc.env.OS, opening)
				if anim.Delete != nil {
					t.Fatalf("%s (opening=%v): Delete transition must be nil to prevent sibling ghost overlays on top of expanding hero cards", tc.name, opening)
				}
				if anim.Create == nil || anim.Create.Delay != 0 {
					t.Fatalf("%s (opening=%v): Create.Delay must be 0 so returning controls never leave a blank frame, got %+v", tc.name, opening, anim.Create)
				}
			}

			var inst *airApp
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				inst = newAirApp(cx)
				inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
				inst.feed.Set(slices.Clone(items))
				return inst.renderSurface(cx, false)
			}, nsgotest.Environment(tc.env), nsgotest.Size(tc.w, tc.h), nsgotest.ManualFrames())

			p1 := airpipe.NodeID{0xc1}
			app.Post(func() {
				inst.trustPeer(p1.Hex(), "Peer One")
				inst.onPeersUpdated([]airpipe.PeerInfo{{ID: p1, Alias: "Peer One", Platform: "macOS", IP: "127.0.0.1"}})
			})
			app.Settle()

			// Scroll down and back up to populate core.List's ln.free pool with cells parked at deep Y offsets.
			app.Scroll("id:recent-feed-list", 700)
			app.Settle()
			app.Scroll("id:recent-feed-list", -700)
			app.Settle()

			// (a) Filter feed via feed-search (25 -> 1 item, parking 10+ cells in ln.free), then close search.
			app.Press("id:btn-toggle-feed-search")
			app.Advance(400 * time.Millisecond)
			app.Type("id:feed-search-input", "apk-000")
			app.Settle()
			if app.Exists("id:feed-img-001") {
				t.Fatalf("%s: expected feed-img-001 filtered out", tc.name)
			}

			app.Press("id:btn-close-feed-search")
			app.Advance(24 * time.Millisecond)
			for i := 1; i <= 4; i++ {
				rowID := items[i].ID
				sel := "id:feed-" + rowID
				if !app.Exists(sel) {
					continue
				}
				v := app.Find(sel)
				cell := v.Parent
				if cell == nil {
					continue
				}
				dy := cell.ShownFrame.Origin.Y - cell.Frame.Origin.Y
				if dy < 0 {
					dy = -dy
				}
				if dy > 2.0 {
					t.Fatalf("%s: newly revealed row %s flew from stale recycled coordinate mid-flight: ShownY=%.1f TargetY=%.1f (|dy|=%.1f)",
						tc.name, rowID, cell.ShownFrame.Origin.Y, cell.Frame.Origin.Y, dy)
				}
			}
			app.Advance(600 * time.Millisecond)

			// (b) Open composer, enter multiline draft (shrinking recent-feed-list & parking bottom cell),
			// then submit draft (simultaneously growing recent-feed-list AND prepending fresh row 0).
			app.Press("id:btn-open-text-composer")
			app.Advance(400 * time.Millisecond)
			app.Type("id:quick-text-input", "first line\nsecond line\nthird line")
			app.Settle()

			app.Press("id:btn-send-text")
			app.Advance(24 * time.Millisecond)
			topID := inst.feed.GetUntracked()[0].ID
			topCell := app.Find("id:feed-" + topID).Parent
			if topCell != nil {
				dy := topCell.ShownFrame.Origin.Y - topCell.Frame.Origin.Y
				if dy < 0 {
					dy = -dy
				}
				if dy > 2.0 {
					t.Fatalf("%s: newly prepended top row %s flew from recycled Y=%.1f instead of appearing at Y=%.1f",
						tc.name, topID, topCell.ShownFrame.Origin.Y, topCell.Frame.Origin.Y)
				}
			}
			app.Advance(1200 * time.Millisecond)
		})
	}

	t.Run("ios_keyboard_lockstep_and_zero_multiline_lag", func(t *testing.T) {
		iosEnv := core.Environment{
			OS:       core.OSIOS,
			Idiom:    core.IdiomPhone,
			SafeArea: core.Edges{Top: 59, Bottom: 34},
		}
		var inst *airApp
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			inst = newAirApp(cx)
			inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
			inst.feed.Set(slices.Clone(items))
			return inst.renderSurface(cx, false)
		}, nsgotest.Environment(iosEnv), nsgotest.Size(393, 760), nsgotest.ManualFrames())

		p1 := airpipe.NodeID{0xc2}
		app.Post(func() {
			inst.trustPeer(p1.Hex(), "Mac Studio")
			inst.onPeersUpdated([]airpipe.PeerInfo{{ID: p1, Alias: "Mac Studio", Platform: "macOS", IP: "127.0.0.1"}})
		})
		app.Settle()

		app.Scroll("id:recent-feed-list", 650)
		app.Settle()
		app.Scroll("id:recent-feed-list", -650)
		app.Settle()

		app.Press("id:btn-open-text-composer")
		app.Advance(450 * time.Millisecond)

		shownGap := func() core.Points {
			listV := app.Find("id:recent-feed-list")
			dockV := app.Find("id:mobile-composer-dock")
			listBottom := listV.ShownFrame.Origin.Y + listV.ShownFrame.Size.Height
			for p := listV.Parent; p != nil; p = p.Parent {
				listBottom += p.ShownFrame.Origin.Y - p.Offset.Y
			}
			dockTop := dockV.ShownFrame.Origin.Y
			for p := dockV.Parent; p != nil; p = p.Parent {
				dockTop += p.ShownFrame.Origin.Y - p.Offset.Y
			}
			return dockTop - listBottom
		}

		gapRest := shownGap()

		// (a) iOS Keyboard rises (0 -> 336pt over 250ms).
		kbOpen := iosEnv
		kbOpen.KeyboardHeight = 336
		kbOpen.KeyboardDuration = 250 * time.Millisecond
		app.SetEnvironment(kbOpen)
		app.Advance(60 * time.Millisecond)
		gapMidRise := shownGap()
		if diff := gapMidRise - gapRest; diff < -3.0 || diff > 3.0 {
			t.Fatalf("iOS keyboard rise desynchronized recent-feed-list and dock (void gap): rest=%.1f midRise=%.1f", gapRest, gapMidRise)
		}
		dockMidRiseY := app.Find("id:mobile-composer-dock").Parent.ShownFrame.Origin.Y
		dockTargetRiseY := app.Find("id:mobile-composer-dock").Parent.Frame.Origin.Y
		if !(dockMidRiseY > dockTargetRiseY+15) {
			t.Fatalf("iOS dock did not animate smoothly during keyboard rise: midY=%.1f targetY=%.1f", dockMidRiseY, dockTargetRiseY)
		}
		app.Advance(400 * time.Millisecond)

		// (b) Multiline typing while iOS keyboard height stays 336pt must NOT lag behind a 250ms transition.
		app.Post(func() {
			inst.setDraftText("line 1\nline 2\nline 3\nline 4")
		})
		app.Settle()
		dockWrap := app.Find("id:mobile-composer-dock").Parent
		if dockWrap.ShownFrame != dockWrap.Frame {
			t.Fatalf("iOS multiline typing while keyboard open unexpectedly lagged: Shown=%+v Target=%+v", dockWrap.ShownFrame, dockWrap.Frame)
		}

		// (c) iOS Keyboard dismisses (336pt -> 0 over 250ms): lockstep glide + zero recycled-cell ghosting.
		kbClose := iosEnv
		kbClose.KeyboardHeight = 0
		kbClose.KeyboardDuration = 250 * time.Millisecond
		app.SetEnvironment(kbClose)
		app.Advance(60 * time.Millisecond)
		gapMidClose := shownGap()
		if diff := gapMidClose - gapRest; diff < -3.0 || diff > 3.0 {
			t.Fatalf("iOS keyboard dismiss desynchronized recent-feed-list and dock (bleed-through): rest=%.1f midClose=%.1f", gapRest, gapMidClose)
		}
		for _, it := range items[:10] {
			sel := "id:feed-" + it.ID
			if !app.Exists(sel) {
				continue
			}
			cell := app.Find(sel).Parent
			if cell == nil {
				continue
			}
			dy := cell.ShownFrame.Origin.Y - cell.Frame.Origin.Y
			if dy < 0 {
				dy = -dy
			}
			if dy > 2.0 {
				t.Fatalf("iOS keyboard dismiss animated recycled cell %s from stale Y=%.1f to Y=%.1f",
					it.ID, cell.ShownFrame.Origin.Y, cell.Frame.Origin.Y)
			}
		}
		app.Advance(400 * time.Millisecond)
	})
}
