package main

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
)

func TestCallHostRootPreventsHangOnUnmountedDynamicTrigger(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless callHostRoot unmounted-trigger regression test")
	}

	dir := t.TempDir()
	payload := bytes.Repeat([]byte("FALLBACK-EXPORT-BYTES-"), 4000)
	wantHash := sha256.Sum256(payload)
	thumbPath := filepath.Join(dir, "t_77_1700000000.jpg")
	if err := os.WriteFile(thumbPath, makeTinyTestPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}

	recvDir := filepath.Join(dir, "recv")
	if err := os.MkdirAll(recvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	recvID, err := airpipe.LoadIdentity(filepath.Join(dir, "recv-id"))
	if err != nil {
		t.Fatal(err)
	}
	gotFile := make(chan airpipe.ReceivedFile, 1)
	recvBus, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     recvID,
		Alias:        func() string { return "Mac Receiver" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return recvDir },
		AutoAccept:   func() bool { return true },
		DisableRadar: true,
		OnFileReceived: func(_ airpipe.PeerInfo, rf airpipe.ReceivedFile) {
			gotFile <- rf
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer recvBus.Stop()

	// Async host reply simulates Java replying after the Dynamic selection bar unmounts.
	host := core.NewHost()
	host.Handle("media.export_uri", func(call *core.HostCall) {
		go func() {
			time.Sleep(40 * time.Millisecond)
			dst := filepath.Join(dir, "exported_77.jpg")
			if werr := os.WriteFile(dst, payload, 0o600); werr != nil {
				call.Resolve(map[string]any{"ok": false, "error": werr.Error()})
				return
			}
			call.Resolve(map[string]any{"ok": true, "path": dst, "name": "IMG_77.jpg"})
		}()
	})

	t.Setenv("AIRSEND_OFFLINE", "1")
	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactAuto, System: ui.SystemOff})
		inst = newAirApp(cx)
		return core.View{
			Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					if len(inst.selectedRecentIDs.Get()) == 0 {
						return nil
					}
					return core.View{
						TestID:  "btn-send-selected-photos",
						Style:   core.Style{Width: core.Pt(88), Height: core.Pt(48)},
						OnPress: func(core.PressEvent) { inst.sendSelectedRecentPhotos() },
					}
				}),
			},
		}
	}, nsgotest.Host(host), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}), nsgotest.Size(412, 915))

	sendID, err := airpipe.LoadIdentity(filepath.Join(dir, "send-id"))
	if err != nil {
		t.Fatal(err)
	}
	sendBus, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     sendID,
		Alias:        func() string { return "Android Sender" },
		Platform:     "Android",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dir, "send-recv") },
		AutoAccept:   func() bool { return true },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sendBus.Stop()
	sendBus.ConnectEndpoint("127.0.0.1", recvBus.Port())

	app.Post(func() {
		inst.busMu.Lock()
		inst.bus = sendBus
		inst.busMu.Unlock()
		inst.trustPeer(recvID.ID.Hex(), "Mac Receiver")
		// Size: 0 intentionally exercises the media.export_uri fallback path.
		inst.recentPhotos.Set([]recentPhotoItem{{
			ID:        "77",
			URI:       "content://media/external/images/media/77",
			ThumbPath: thumbPath,
			Name:      "IMG_77.jpg",
			ModUnix:   1700000000,
		}})
		inst.selectedRecentIDs.Set([]string{"77"})
	})
	app.WaitFor("id:btn-send-selected-photos", 2*time.Second)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(sendBus.Peers()) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(sendBus.Peers()) == 0 {
		t.Fatal("sender bus failed to connect to receiver bus")
	}
	app.Post(func() { inst.onPeersUpdated(sendBus.Peers()) })
	app.Settle()

	app.Press("id:btn-send-selected-photos")

	var rf airpipe.ReceivedFile
	got := false
	recvDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(recvDeadline) {
		app.Settle()
		select {
		case rf = <-gotFile:
			got = true
		default:
			time.Sleep(10 * time.Millisecond)
		}
		if got {
			break
		}
	}
	if !got {
		t.Fatal("media.export_uri fallback hung after Dynamic scope unmounted")
	}
	raw, rerr := os.ReadFile(rf.Path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if sha256.Sum256(raw) != wantHash {
		t.Fatalf("fallback payload hash mismatch")
	}
}

func TestRollingPhotoSendCountTransition(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless rolling photo send count transition test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")
	thumbPath := filepath.Join(t.TempDir(), "t.png")
	if err := os.WriteFile(thumbPath, makeTinyTestPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}

	// Normal motion: 1 -> 2 -> 3 -> 2 populates outgoing ghost and settles cleanly.
	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactAuto, System: ui.SystemOff})
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Locale("zh-CN"), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}), nsgotest.Size(412, 915), nsgotest.ManualFrames())

	peer := airpipe.NodeID{0x61}
	app.Post(func() {
		inst.trustPeer(peer.Hex(), "MacBook")
		inst.onPeersUpdated([]airpipe.PeerInfo{{ID: peer, Alias: "MacBook", Platform: "macOS", IP: "127.0.0.1"}})
		inst.recentPhotosPerm.Set("granted")
		inst.recentPhotos.Set([]recentPhotoItem{
			{ID: "p1", ThumbPath: thumbPath, Name: "1.jpg"},
			{ID: "p2", ThumbPath: thumbPath, Name: "2.jpg"},
			{ID: "p3", ThumbPath: thumbPath, Name: "3.jpg"},
		})
	})
	app.WaitFor("id:recent-photo-p1", 2*time.Second)

	app.Press("id:recent-photo-p1")
	app.WaitFor("id:send-photos-count-roller", 2*time.Second)
	if cur := app.Find("id:send-photos-count-cur").Text; cur != "1" {
		t.Fatalf("initial count cur = %q, want 1", cur)
	}
	if old := app.Find("id:send-photos-count-old").Text; old != "" {
		t.Fatalf("initial count old = %q, want empty", old)
	}

	app.Press("id:recent-photo-p2")
	if cur := app.Find("id:send-photos-count-cur").Text; cur != "2" {
		t.Fatalf("after 2nd photo cur = %q, want 2", cur)
	}
	if old := app.Find("id:send-photos-count-old").Text; old != "1" {
		t.Fatalf("after 2nd photo old = %q, want 1", old)
	}
	if !strings.Contains(app.Find("id:btn-send-selected-photos").Props.Label, "2") {
		t.Fatalf("button label mismatch for 2: %q", app.Find("id:btn-send-selected-photos").Props.Label)
	}

	app.Press("id:recent-photo-p3")
	if cur := app.Find("id:send-photos-count-cur").Text; cur != "3" {
		t.Fatalf("after 3rd photo cur = %q, want 3", cur)
	}
	if old := app.Find("id:send-photos-count-old").Text; old != "2" {
		t.Fatalf("after 3rd photo old = %q, want 2", old)
	}

	app.Press("id:recent-photo-p3")
	if cur := app.Find("id:send-photos-count-cur").Text; cur != "2" {
		t.Fatalf("after unselect cur = %q, want 2", cur)
	}
	if old := app.Find("id:send-photos-count-old").Text; old != "3" {
		t.Fatalf("after unselect old = %q, want 3", old)
	}
	if !strings.Contains(app.Find("id:btn-send-selected-photos").Props.Label, "2") {
		t.Fatalf("button label mismatch after unselect: %q", app.Find("id:btn-send-selected-photos").Props.Label)
	}

	app.Advance(600 * time.Millisecond)
	if old := app.Find("id:send-photos-count-old").Text; old != "" {
		t.Fatalf("expected outgoing ghost cleared after settle, got %q", old)
	}

	// ReduceMotion: skips outgoing ghost completely.
	var rmInst *airApp
	rmApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactAuto, System: ui.SystemOff})
		rmInst = newAirApp(cx)
		return rmInst.renderSurface(cx, false)
	}, nsgotest.Locale("zh-CN"), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}), nsgotest.Size(412, 915), nsgotest.ManualFrames())

	rmApp.Post(func() {
		rmInst.trustPeer(peer.Hex(), "MacBook")
		rmInst.onPeersUpdated([]airpipe.PeerInfo{{ID: peer, Alias: "MacBook", Platform: "macOS", IP: "127.0.0.1"}})
		rmInst.recentPhotosPerm.Set("granted")
		rmInst.recentPhotos.Set([]recentPhotoItem{
			{ID: "p1", ThumbPath: thumbPath, Name: "1.jpg"},
			{ID: "p2", ThumbPath: thumbPath, Name: "2.jpg"},
		})
	})
	rmApp.WaitFor("id:recent-photo-p1", 2*time.Second)
	rmApp.Press("id:recent-photo-p1")
	rmApp.WaitFor("id:send-photos-count-roller", 2*time.Second)
	rmApp.Press("id:recent-photo-p2")
	if cur := rmApp.Find("id:send-photos-count-cur").Text; cur != "2" {
		t.Fatalf("ReduceMotion cur = %q, want 2", cur)
	}
	if old := rmApp.Find("id:send-photos-count-old").Text; old != "" {
		t.Fatalf("ReduceMotion must skip outgoing ghost, got %q", old)
	}
}
