package main

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"work.onecat.airsend/internal/airpipe"
)

func TestV5SleepingPeerOutboxDeliversOnWake(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless outbox wake delivery test")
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

	gotB := make(chan string, 2)
	busA, _ := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idA,
		Alias:        func() string { return "MacBook" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
		TrustsPeer:   instA.trustsPeerNodeID,
		OnPeersChanged: func(list []airpipe.PeerInfo) {
			instA.cx.Post(func() { instA.onPeersUpdated(list) })
		},
	})
	defer busA.Stop()
	busB, _ := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idB,
		Alias:        func() string { return "iPhone Air" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirB, "dl") },
		DisableRadar: true,
		TrustsPeer:   func(id airpipe.NodeID) bool { return id == idA.ID },
		OnClipText:   func(_ airpipe.PeerInfo, txt string) { gotB <- txt },
	})
	defer busB.Stop()

	instA.busMu.Lock()
	instA.bus = busA
	instA.busMu.Unlock()

	// Trust iPhone Air while it is offline/sleeping -> pill renders as sleeping & send queues into outbox.
	appA.Post(func() {
		instA.trustPeer(idB.ID.Hex(), "iPhone Air")
	})
	appA.WaitFor("id:peer-sleep-"+idB.ID.Hex(), 2*time.Second)

	appA.Post(func() {
		instA.pushTextNow("wake-up-message", true, false)
	})
	appA.WaitFor("id:outbox-section", 2*time.Second)
	if len(instA.outbox.GetUntracked()) != 1 {
		t.Fatalf("expected 1 outbox item while sleeping, got %d", len(instA.outbox.GetUntracked()))
	}

	// Simulate iPhone Air waking up & reconnecting -> outbox drains automatically!
	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	var delivered string
	appA.WaitUntil(3*time.Second, func() bool {
		select {
		case delivered = <-gotB:
			return true
		default:
			return false
		}
	})
	if delivered != "wake-up-message" {
		t.Fatalf("unexpected delivered text: %q", delivered)
	}
	appA.WaitUntil(2*time.Second, func() bool {
		return len(instA.outbox.GetUntracked()) == 0
	})
}

func TestV5BidirectionalTrustRequestNegotiation(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	idA, _ := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	idB, _ := airpipe.LoadIdentity(filepath.Join(dirB, "id"))

	var trustMu sync.RWMutex
	aTrustsB := false
	gotTrustRequest := make(chan bool, 4)

	busA, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Mac" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
		TrustsPeer: func(id airpipe.NodeID) bool {
			trustMu.RLock()
			defer trustMu.RUnlock()
			return id == idB.ID && aTrustsB
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     idB,
		Alias:        func() string { return "Xiaomi" },
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirB, "dl") },
		DisableRadar: true,
		OnPeersChanged: func(list []airpipe.PeerInfo) {
			for _, p := range list {
				if p.ID == idA.ID && p.HasTrustInfo && p.TrustsMe {
					select {
					case gotTrustRequest <- true:
					default:
					}
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	deadline := time.Now().Add(3 * time.Second)
	for len(busB.Peers()) == 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if len(busB.Peers()) == 0 {
		t.Fatal("expected A and B connected")
	}

	// A trusts B and notifies live over tunnel -> B sees TrustsMe=true immediately.
	trustMu.Lock()
	aTrustsB = true
	trustMu.Unlock()
	busA.NotifyHelloUpdate()

	select {
	case <-gotTrustRequest:
	case <-time.After(2 * time.Second):
		t.Fatal("expected B to receive live TrustsMe=true update from A")
	}
}

func TestV5PerTargetIsolatedTransferQueuesRunInParallel(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless queue isolation test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	_ = nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(430, 540))

	unblockA := make(chan struct{})
	startedA := make(chan struct{})
	doneB := make(chan struct{})

	inst.enqueueTransferJobFor("peer-xiaomi", func(ctx context.Context) {
		close(startedA)
		select {
		case <-unblockA:
		case <-ctx.Done():
		}
	})
	<-startedA

	// Sending to iPhone Air while Xiaomi has an active job must complete immediately without waiting!
	inst.enqueueTransferJobFor("peer-iphone-air", func(ctx context.Context) {
		close(doneB)
	})
	select {
	case <-doneB:
	case <-time.After(1 * time.Second):
		t.Fatal("peer-iphone-air queue was blocked by peer-xiaomi transfer")
	}
	close(unblockA)
}

func TestV5PortalDragAntiMisfireIgnoresWindowDragAndAllowsFileDrag(t *testing.T) {
	orig := inspectDragPasteboard
	defer func() { inspectDragPasteboard = orig }()

	mon := []core.DisplayInfo{{
		Main:         true,
		Frame:        core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 1440, Height: 900}},
		VisibleFrame: core.Bounds{Origin: core.Point{X: 0, Y: 37}, Size: core.Size{Width: 1440, Height: 863}},
	}}

	// 1. Dragging a regular app window (NSDragPboard changeCount unchanged, no transferable file) -> NEVER fires!
	var changeCnt int64 = 10
	hasFile := false
	inspectDragPasteboard = func() (bool, int64, bool) { return true, changeCnt, hasFile }

	var intent portalEdgeIntent
	intent.Feed(core.OSMacOS, core.PointerEvent{Kind: core.PointerDown, Point: core.Point{X: 720, Y: 300}, Time: 0}, mon)
	if intent.Feed(core.OSMacOS, core.PointerEvent{Kind: core.PointerDrag, Point: core.Point{X: 720, Y: 8}, Time: 50 * time.Millisecond}, mon) {
		t.Fatal("window drag should not trigger portal on first entry")
	}
	if intent.Feed(core.OSMacOS, core.PointerEvent{Kind: core.PointerDrag, Point: core.Point{X: 720, Y: 8}, Time: 400 * time.Millisecond}, mon) {
		t.Fatal("window drag near notch must never trigger file drop island")
	}

	// 2. Real Finder file drag (NSDragPboard changeCount bumps + hasTransferable=true) -> triggers after dwell!
	intent.Reset()
	intent.Feed(core.OSMacOS, core.PointerEvent{Kind: core.PointerDown, Point: core.Point{X: 720, Y: 300}, Time: 0}, mon)
	changeCnt = 11
	hasFile = true
	if intent.Feed(core.OSMacOS, core.PointerEvent{Kind: core.PointerDrag, Point: core.Point{X: 720, Y: 8}, Time: 50 * time.Millisecond}, mon) {
		t.Fatal("file drag should still respect dwell time")
	}
	if !intent.Feed(core.OSMacOS, core.PointerEvent{Kind: core.PointerDrag, Point: core.Point{X: 720, Y: 8}, Time: 250 * time.Millisecond}, mon) {
		t.Fatal("real file drag near notch must open drop island after dwell")
	}
}

func TestV5RecentPhotosMultiSelectAndInboundEchoFilter(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless recent photos filter test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS}), nsgotest.Size(393, 852))

	// Recently received gallery photo must be filtered out from the filmstrip.
	inst.markRecentReceivedMedia("IMG_INBOUND_001.HEIC")
	filtered := inst.filterRecentPhotos([]recentPhotoItem{
		{ID: "in1", Name: "IMG_INBOUND_001.HEIC"},
		{ID: "loc1", Name: "IMG_LOCAL_002.HEIC"},
	})
	if len(filtered) != 1 || filtered[0].ID != "loc1" {
		t.Fatalf("expected inbound photo filtered out, got %+v", filtered)
	}

	// Selecting photos toggles ordered multi-select instead of immediately firing on accidental tap.
	app.Post(func() {
		inst.toggleRecentPhotoSelection("p1")
		inst.toggleRecentPhotoSelection("p2")
	})
	app.Settle()
	sel := inst.selectedRecentIDs.GetUntracked()
	if len(sel) != 2 || sel[0] != "p1" || sel[1] != "p2" {
		t.Fatalf("expected ordered selection [p1 p2], got %v", sel)
	}
	app.Post(func() {
		inst.toggleRecentPhotoSelection("p1")
	})
	app.Settle()
	sel = inst.selectedRecentIDs.GetUntracked()
	if len(sel) != 1 || sel[0] != "p2" {
		t.Fatalf("expected [p2] after unselecting p1, got %v", sel)
	}
}

func TestV5LongTextOpensFullTextSheet(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless full text sheet test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS}), nsgotest.Size(393, 852))

	longTxt := "Line one of a detailed cross-device meeting note\nLine two with extra details that exceed forty-eight characters."
	app.Post(func() {
		inst.prependFeed(feedItem{
			ID:        "long1",
			Kind:      "text",
			Direction: "in",
			PeerAlias: "MacBook",
			Title:     singleLinePreview(longTxt, 48),
			Text:      longTxt,
			At:        time.Now().Unix(),
		})
	})
	app.WaitFor("id:feed-body-long1", 2*time.Second)
	app.Press("id:feed-body-long1")
	app.WaitFor("id:full-text-sheet", 2*time.Second)
	app.WaitFor("id:btn-fulltext-copy", 2*time.Second)
}

func TestV5UntrustedDefaultVisibleAndOneTapAcceptAndTrustUpgrade(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless untrusted offer acceptance test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var instA, instB *airApp
	appA := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		instA = newAirApp(cx)
		return instA.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(430, 560))
	appB := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		instB = newAirApp(cx)
		return instB.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS}), nsgotest.Size(393, 852))

	dirA, dirB := t.TempDir(), t.TempDir()
	idA, _ := airpipe.LoadIdentity(filepath.Join(dirA, "id"))
	idB, _ := airpipe.LoadIdentity(filepath.Join(dirB, "id"))

	busA, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:        idA,
		Alias:           func() string { return "Mac-A" },
		Platform:        "macOS",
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
		OnClipTextReq:   func(p airpipe.PeerInfo, req airpipe.ClipTextRequest) { appA.Post(func() { instA.onRemoteClipTextReq(p, req) }) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:        idB,
		Alias:           func() string { return "iPhone-B" },
		Platform:        "iOS",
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
		OnClipTextReq:   func(p airpipe.PeerInfo, req airpipe.ClipTextRequest) { appB.Post(func() { instB.onRemoteClipTextReq(p, req) }) },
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

	// 1. Untrusted peers connect: BOTH immediately see each other as selectable pills with NO idle nag banner.
	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	appA.WaitFor("id:peer-"+idB.ID.Hex(), 3*time.Second)
	appB.WaitFor("id:peer-"+idA.ID.Hex(), 3*time.Second)
	if appA.Exists("id:banner-trust-"+idB.ID.Hex()) || appB.Exists("id:banner-trust-"+idA.ID.Hex()) {
		t.Fatal("default untrusted peers must not show unsolicited trust nag banner")
	}

	// 2. A taps B in 1 tap and sends text -> B pops incoming offer card; tapping Accept delivers without permanent trust.
	appA.Press("id:peer-" + idB.ID.Hex())
	appA.Settle()
	appA.Post(func() { instA.pushTextNow("hello-once-accept", true, false) })
	appA.Settle()

	appB.WaitUntil(3*time.Second, func() bool { return len(instB.pendingOffers.GetUntracked()) == 1 })
	offer1 := instB.pendingOffers.GetUntracked()[0]
	appB.WaitFor("id:btn-accept-offer-"+offer1.OfferID, 2*time.Second)
	appB.Press("id:btn-accept-offer-" + offer1.OfferID)

	appB.WaitFor("text:hello-once-accept >> nth=0", 3*time.Second)
	if instB.isExplicitlyTrustedUntracked(idA.ID.Hex()) {
		t.Fatal("one-tap Accept must not permanently add sender to trusted devices")
	}

	// 3. A sends again -> B taps Trust & Accept -> delivers AND upgrades A to Trusted Privilege!
	appA.Post(func() { instA.pushTextNow("upgrade-to-trusted", true, false) })
	appA.Settle()
	appB.WaitUntil(3*time.Second, func() bool { return len(instB.pendingOffers.GetUntracked()) == 1 })
	offer2 := instB.pendingOffers.GetUntracked()[0]
	appB.WaitFor("id:btn-trust-offer-"+offer2.OfferID, 2*time.Second)
	appB.Press("id:btn-trust-offer-" + offer2.OfferID)

	appB.WaitFor("text:upgrade-to-trusted >> nth=0", 3*time.Second)
	if !instB.isExplicitlyTrustedUntracked(idA.ID.Hex()) {
		t.Fatal("Always Accept must permanently upgrade sender to My Devices on receiver")
	}
	appA.WaitUntil(3*time.Second, func() bool { return instA.isExplicitlyTrustedUntracked(idB.ID.Hex()) })

	// 4. Subsequent sends in BOTH directions (A->B and B->A) land with 0 taps (bidirectional 1-tap pairing!).
	appA.Post(func() { instA.pushTextNow("zero-confirm-privileged", true, false) })
	appA.Settle()
	appB.WaitFor("text:zero-confirm-privileged >> nth=0", 3*time.Second)
	appB.Post(func() { instB.pushTextNow("reverse-zero-confirm", true, false) })
	appB.Settle()
	appA.WaitFor("text:reverse-zero-confirm >> nth=0", 3*time.Second)
	if len(instB.pendingOffers.GetUntracked()) != 0 || len(instA.pendingOffers.GetUntracked()) != 0 {
		t.Fatalf("expected zero offer popups in either direction after 1-tap bidirectional pairing")
	}
}

func TestV5CompactUndoPillRestoresRemovedFeedItem(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless compact undo pill test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS}), nsgotest.Size(393, 852))

	app.Post(func() {
		inst.prependFeed(feedItem{
			ID:        "del1",
			Kind:      "file",
			Direction: "in",
			PeerAlias: "MacBook",
			Title:     "notes.md",
			Size:      420,
			At:        time.Now().Unix(),
		})
	})
	app.WaitFor("id:feed-del1", 2*time.Second)

	app.Post(func() { inst.removeFeedItem("del1") })
	app.WaitFor("id:banner-undo-feed", 2*time.Second)
	app.WaitFor("id:btn-undo-feed", 2*time.Second)
	if f := app.Find("id:banner-undo-feed").Frame; f.Size.Height > 40 {
		t.Fatalf("expected compact undo pill <= 40pt tall, got %.1fpt", f.Size.Height)
	}
	app.Press("id:btn-undo-feed")
	app.WaitFor("id:feed-del1", 2*time.Second)
}

func TestV5ComposerSendCheckmarkRecoversAfterSendAndOnNewInput(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless composer checkmark recovery test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	cases := []struct {
		name string
		os   core.OS
		w, h core.Points
	}{
		{name: "desktop_macos", os: core.OSMacOS, w: 420, h: 620},
		{name: "mobile_ios", os: core.OSIOS, w: 393, h: 852},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var inst *airApp
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				inst = newAirApp(cx)
				return inst.renderSurface(cx, false)
			}, nsgotest.Environment(core.Environment{OS: tc.os}), nsgotest.Size(tc.w, tc.h))

			peerID := airpipe.NodeID{0x71}
			app.Post(func() {
				inst.trustPeer(peerID.Hex(), "Redmi K50 Pro")
				inst.onPeersUpdated([]airpipe.PeerInfo{
					{ID: peerID, Alias: "Redmi K50 Pro", Platform: "Android", IP: "192.168.3.18"},
				})
				inst.setDraftText("hello-first")
			})

			app.WaitFor("id:btn-send-text", 2*time.Second)
			// Press triggers OnPress inside the Dynamic owner; the 950ms reset timer must survive the Dynamic rerun.
			app.Press("id:btn-send-text")
			app.WaitFor("id:btn-send-ok", 2*time.Second)
			app.WaitFor("id:btn-send-clipboard", 2500*time.Millisecond)
			if app.Exists("id:btn-send-ok") {
				t.Fatal("green send checkmark stayed stuck instead of returning to paste/send button")
			}

			// Typing new text during the checkmark flash must immediately restore the clickable send button.
			app.Post(func() { inst.setDraftText("hello-second") })
			app.WaitFor("id:btn-send-text", 2*time.Second)
			app.Press("id:btn-send-text")
			app.WaitFor("id:btn-send-ok", 2*time.Second)

			app.Post(func() { inst.setDraftText("发 反思") })
			app.WaitFor("id:btn-send-text", 2*time.Second)
			if app.Exists("id:btn-send-ok") {
				t.Fatal("typing new text did not immediately replace the green checkmark with the send button")
			}
		})
	}
}
