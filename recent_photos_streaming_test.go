package main

import (
	"bytes"
	"crypto/sha256"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
)

func TestAndroidRecentPhotosRefreshVersionAndSize(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless Android MediaStore version/unchanged test")
	}

	var calls atomic.Int32
	var sawKnownVersion atomic.Value
	thumbPath := filepath.Join(t.TempDir(), "t_42_1700000000.jpg")
	if err := os.WriteFile(thumbPath, makeTinyTestPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}

	host := core.NewHost()
	host.Handle("media.recent", func(call *core.HostCall) {
		n := calls.Add(1)
		m, _ := call.Data.(map[string]any)
		if kv, _ := m["knownVersion"].(string); kv != "" {
			sawKnownVersion.Store(kv)
		}
		if n == 1 {
			call.Resolve(map[string]any{
				"ok":         true,
				"permission": "granted",
				"version":    "full|12|ext-v1|99",
				"items": []any{
					map[string]any{
						"id":        "42",
						"uri":       "content://media/external/images/media/42",
						"thumbPath": thumbPath,
						"name":      "IMG_0042.jpg",
						"modUnix":   float64(1700000000),
						"size":      float64(204800),
					},
				},
			})
			return
		}
		call.Resolve(map[string]any{
			"ok":         true,
			"permission": "granted",
			"unchanged":  true,
			"version":    "full|12|ext-v1|99",
		})
	})

	t.Setenv("AIRSEND_OFFLINE", "1")
	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactAuto, System: ui.SystemOff})
		inst = newAirApp(cx)
		return core.View{}
	}, nsgotest.Host(host), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}), nsgotest.Size(412, 915))

	app.Post(func() {
		inst.offline = false // allow refreshRecentPhotos to invoke mock host
		inst.refreshRecentPhotos()
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		app.Settle()
		if len(inst.recentPhotos.GetUntracked()) == 1 && !inst.recentRefreshBusy.Load() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	items := inst.recentPhotos.GetUntracked()
	if len(items) != 1 || items[0].Size != 204800 || items[0].ID != "42" {
		t.Fatalf("unexpected recent photos after initial refresh: %+v", items)
	}

	app.Post(func() {
		inst.refreshRecentPhotos()
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		app.Settle()
		if calls.Load() >= 2 && !inst.recentRefreshBusy.Load() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got, _ := sawKnownVersion.Load().(string); got != "full|12|ext-v1|99" {
		t.Fatalf("expected second refresh to send knownVersion %q, got %q", "full|12|ext-v1|99", got)
	}
	if len(inst.recentPhotos.GetUntracked()) != 1 {
		t.Fatal("unchanged refresh must preserve existing recent photo items")
	}
}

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
			Size:      0,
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

func TestAndroidRecentPhotosZeroCopyLoopbackStreamAndNoFlash(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless Android loopback stream recent-photo test")
	}

	dir := t.TempDir()
	payload := bytes.Repeat([]byte("AIRSEND-LOOPBACK-200KB-"), 9000)
	wantHash := sha256.Sum256(payload)
	thumbPath := filepath.Join(dir, "t_101_1700000000.jpg")
	if err := os.WriteFile(thumbPath, makeTinyTestPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}

	// Start a mock loopback TCP stream server implementing MediaHost.openUriStreamHandler's protocol.
	const wantToken = "0123456789abcdef0123456789abcdef"
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer conn.Close()
		var buf [128]byte
		n := 0
		for n < len(buf) {
			var b [1]byte
			if _, rerr := conn.Read(b[:]); rerr != nil {
				return
			}
			if b[0] == '\n' {
				break
			}
			buf[n] = b[0]
			n++
		}
		if strings.TrimSpace(string(buf[:n])) != wantToken {
			_, _ = conn.Write([]byte{1})
			_, _ = conn.Write([]byte("bad token"))
			return
		}
		_, _ = conn.Write([]byte{0})
		_, _ = io.Copy(conn, bytes.NewReader(payload))
	}()

	// Start a real loopback receiver Bus.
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
		Alias:        func() string { return "MacBook Receiver" },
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

	var streamCalls atomic.Int32
	var exportCalls atomic.Int32
	host := core.NewHost()
	host.Handle("media.open_uri_stream", func(call *core.HostCall) {
		streamCalls.Add(1)
		call.Resolve(map[string]any{
			"ok":    true,
			"addr":  ln.Addr().String(),
			"token": wantToken,
		})
	})
	host.Handle("media.export_uri", func(call *core.HostCall) {
		exportCalls.Add(1)
		call.Resolve(map[string]any{"ok": false, "error": "should not fall back when stream succeeds"})
	})

	t.Setenv("AIRSEND_OFFLINE", "1")
	var inst *airApp
	var sawTransferring atomic.Bool
	var sawPreparing atomic.Bool
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactAuto, System: ui.SystemOff})
		inst = newAirApp(cx)
		core.Watch(cx, func() bool {
			return inst.transferring.Get() != nil
		}, func(active bool) {
			if active {
				sawTransferring.Store(true)
				if pr := inst.transferring.GetUntracked(); pr != nil && pr.Preparing {
					sawPreparing.Store(true)
				}
			}
		})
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
		Alias:        func() string { return "vivo Test" },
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
		inst.trustPeer(recvID.ID.Hex(), "MacBook Receiver")
		inst.recentPhotos.Set([]recentPhotoItem{{
			ID:        "101",
			URI:       "content://media/external/images/media/101",
			ThumbPath: thumbPath,
			Name:      "IMG_200KB.jpg",
			ModUnix:   1700000000,
			Size:      int64(len(payload)),
		}})
		inst.selectedRecentIDs.Set([]string{"101"})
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
	// Immediately after tap, before ACK arrives, sentRecentIDs must still be false and composerSentOK must be false.
	if inst.sentRecentIDs.GetUntracked()["101"] {
		t.Fatal("sentRecentIDs must not be marked before delivery ACK")
	}
	if inst.composerSentOK.GetUntracked() {
		t.Fatal("composerSentOK must not flash green immediately on photo send tap")
	}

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
		t.Fatal("timed out waiting for loopback streamed recent photo delivery")
	}
	raw, rerr := os.ReadFile(rf.Path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if sha256.Sum256(raw) != wantHash {
		t.Fatalf("received payload hash mismatch (got %d bytes, want %d)", len(raw), len(payload))
	}

	feedDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(feedDeadline) {
		app.Settle()
		if len(inst.feed.GetUntracked()) > 0 && inst.sentRecentIDs.GetUntracked()["101"] {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if sawPreparing.Load() {
		t.Fatal("streaming Android recent photo send must never enter Preparing=true")
	}
	if sawTransferring.Load() {
		t.Fatal("fast 200KB send must not flash transferring progress pill")
	}
	if streamCalls.Load() != 1 {
		t.Fatalf("expected 1 media.open_uri_stream call, got %d", streamCalls.Load())
	}
	if exportCalls.Load() != 0 {
		t.Fatalf("expected 0 media.export_uri calls on loopback stream fast path, got %d", exportCalls.Load())
	}
	if !inst.sentRecentIDs.GetUntracked()["101"] {
		t.Fatal("expected sentRecentIDs[101] marked via OnAck after delivery")
	}
	feed := inst.feed.GetUntracked()
	if len(feed) == 0 {
		t.Fatal("expected outgoing feed item")
	}
	if feed[0].ThumbPath != thumbPath {
		t.Fatalf("expected outgoing feed ThumbPath %q, got %q", thumbPath, feed[0].ThumbPath)
	}
	if feed[0].URI != "content://media/external/images/media/101" {
		t.Fatalf("expected outgoing feed URI preserved, got %q", feed[0].URI)
	}
	if feed[0].Path != "" {
		t.Fatalf("expected zero disk-copy Path to be empty, got %q", feed[0].Path)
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

func TestIOSRecentPhotosConcurrentStreamingPipelineAndAck(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless iOS concurrent recent-photo streaming pipeline test")
	}

	dir := t.TempDir()
	still1 := filepath.Join(dir, "IMG_0001.jpg")
	still2 := filepath.Join(dir, "IMG_0002.jpg")
	vid2 := filepath.Join(dir, "IMG_0002.mov")
	thumb1 := filepath.Join(dir, "thumb1.png")
	thumb2 := filepath.Join(dir, "thumb2.png")
	data1 := bytes.Repeat([]byte("IOS-STILL-1-"), 4000)
	data2 := bytes.Repeat([]byte("IOS-STILL-2-"), 4000)
	vidData2 := bytes.Repeat([]byte("IOS-LIVE-MOV-"), 2000)
	for p, b := range map[string][]byte{
		still1:   data1,
		still2:   data2,
		vid2:     vidData2,
		thumb1:   makeTinyTestPNG(t),
		thumb2:   makeTinyTestPNG(t),
	} {
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	origExport := exportRecentPhotoByIDFn
	defer func() { exportRecentPhotoByIDFn = origExport }()
	var cleaned atomic.Int32
	exportRecentPhotoByIDFn = func(localID, _ string) []pickedMediaFile {
		switch localID {
		case "ios-1":
			return []pickedMediaFile{{
				Path:    still1,
				Name:    "IMG_0001.jpg",
				MIME:    "image/jpeg",
				Size:    int64(len(data1)),
				ModUnix: 1700000001,
				Cleanup: func() { cleaned.Add(1) },
			}}
		case "ios-2":
			return []pickedMediaFile{
				{
					Path:    still2,
					Name:    "IMG_0002.jpg",
					MIME:    "image/jpeg",
					Size:    int64(len(data2)),
					ModUnix: 1700000002,
					GroupID: "live:abc123",
					SubRole: airpipe.MediaRoleLiveStill,
					Cleanup: func() { cleaned.Add(1) },
				},
				{
					Path:    vid2,
					Name:    "IMG_0002.mov",
					MIME:    "video/quicktime",
					Size:    int64(len(vidData2)),
					ModUnix: 1700000002,
					GroupID: "live:abc123",
					SubRole: airpipe.MediaRoleLiveVideo,
				},
			}
		default:
			return nil
		}
	}

	recvDir := filepath.Join(dir, "recv")
	if err := os.MkdirAll(recvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	recvID, err := airpipe.LoadIdentity(filepath.Join(dir, "recv-id"))
	if err != nil {
		t.Fatal(err)
	}
	var recvCount atomic.Int32
	recvBus, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     recvID,
		Alias:        func() string { return "Mac Receiver" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return recvDir },
		AutoAccept:   func() bool { return true },
		DisableRadar: true,
		OnFileReceived: func(_ airpipe.PeerInfo, _ airpipe.ReceivedFile) {
			recvCount.Add(1)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer recvBus.Stop()

	t.Setenv("AIRSEND_OFFLINE", "1")
	var inst *airApp
	var sawPreparing atomic.Bool
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactAuto, System: ui.SystemOff})
		inst = newAirApp(cx)
		core.Watch(cx, func() bool {
			pr := inst.transferring.Get()
			return pr != nil && pr.Preparing
		}, func(prep bool) {
			if prep {
				sawPreparing.Store(true)
			}
		})
		return core.View{}
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}), nsgotest.Size(393, 852))

	sendID, err := airpipe.LoadIdentity(filepath.Join(dir, "send-id"))
	if err != nil {
		t.Fatal(err)
	}
	sendBus, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     sendID,
		Alias:        func() string { return "iPhone Air" },
		Platform:     "iOS",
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

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(sendBus.Peers()) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(sendBus.Peers()) == 0 {
		t.Fatal("iOS sender bus failed to connect to receiver bus")
	}

	app.Post(func() {
		inst.busMu.Lock()
		inst.bus = sendBus
		inst.busMu.Unlock()
		inst.trustPeer(recvID.ID.Hex(), "Mac Receiver")
		inst.onPeersUpdated(sendBus.Peers())
		inst.recentPhotos.Set([]recentPhotoItem{
			{ID: "ios-1", ThumbPath: thumb1, Name: "IMG_0001.jpg", ModUnix: 1700000001},
			{ID: "ios-2", ThumbPath: thumb2, Name: "IMG_0002.jpg", ModUnix: 1700000002},
		})
		inst.selectedRecentIDs.Set([]string{"ios-1", "ios-2"})
		inst.sendSelectedRecentPhotos()
	})

	waitDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitDeadline) {
		app.Settle()
		if recvCount.Load() >= 3 && len(inst.feed.GetUntracked()) > 0 && inst.sentRecentIDs.GetUntracked()["ios-1"] && inst.sentRecentIDs.GetUntracked()["ios-2"] {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if recvCount.Load() != 3 {
		t.Fatalf("expected 3 streamed files (2 stills + 1 live video), got %d", recvCount.Load())
	}
	if sawPreparing.Load() {
		t.Fatal("fast iOS recent photo streaming must never flash Preparing=true")
	}
	if !inst.sentRecentIDs.GetUntracked()["ios-1"] || !inst.sentRecentIDs.GetUntracked()["ios-2"] {
		t.Fatalf("expected both iOS recent photos marked sent via OnAck, got %+v", inst.sentRecentIDs.GetUntracked())
	}
	if cleaned.Load() != 2 {
		t.Fatalf("expected both temp export cleanups invoked upon ACK, got %d", cleaned.Load())
	}
	feed := inst.feed.GetUntracked()
	if len(feed) == 0 || len(feed[0].BatchChildren) != 2 {
		t.Fatalf("expected batch feed with 2 primary children (excluding live companion video), got %+v", feed)
	}
	foundThumb1, foundAsset2 := false, false
	for _, ch := range feed[0].BatchChildren {
		if ch.AssetID == "ios-1" && ch.ThumbPath == thumb1 {
			foundThumb1 = true
		}
		if ch.AssetID == "ios-2" && ch.ThumbPath == thumb2 {
			foundAsset2 = true
		}
	}
	if !foundThumb1 || !foundAsset2 {
		t.Fatalf("expected cached ThumbPath and AssetID preserved on outgoing batch children, got %+v", feed[0].BatchChildren)
	}
}

func TestAndroidPhotoPickerURIStreamingZeroCopy(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless Android photo picker zero-copy URI streaming test")
	}

	dir := t.TempDir()
	payload := bytes.Repeat([]byte("ANDROID-PICKER-URI-STREAM-"), 3000)
	wantHash := sha256.Sum256(payload)

	const wantToken = "fedcba9876543210fedcba9876543210"
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer conn.Close()
		var buf [128]byte
		n := 0
		for n < len(buf) {
			var b [1]byte
			if _, rerr := conn.Read(b[:]); rerr != nil {
				return
			}
			if b[0] == '\n' {
				break
			}
			buf[n] = b[0]
			n++
		}
		if strings.TrimSpace(string(buf[:n])) != wantToken {
			_, _ = conn.Write([]byte{1})
			return
		}
		_, _ = conn.Write([]byte{0})
		_, _ = io.Copy(conn, bytes.NewReader(payload))
	}()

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

	const pickedURI = "content://media/picker/0/com.android.providers.media.photopicker/media/999"
	host := core.NewHost()
	host.Handle("media.pick", func(call *core.HostCall) {
		call.Resolve(map[string]any{
			"ok": true,
			"files": []any{
				map[string]any{
					"uri":     pickedURI,
					"name":    "PICKED_999.jpg",
					"mime":    "image/jpeg",
					"size":    float64(len(payload)),
					"modUnix": float64(1700000099),
				},
			},
		})
	})
	host.Handle("media.open_uri_stream", func(call *core.HostCall) {
		call.Resolve(map[string]any{"ok": true, "addr": ln.Addr().String(), "token": wantToken})
	})

	t.Setenv("AIRSEND_OFFLINE", "1")
	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactAuto, System: ui.SystemOff})
		inst = newAirApp(cx)
		return core.View{}
	}, nsgotest.Host(host), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}), nsgotest.Size(412, 915))

	sendID, err := airpipe.LoadIdentity(filepath.Join(dir, "send-id"))
	if err != nil {
		t.Fatal(err)
	}
	sendBus, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     sendID,
		Alias:        func() string { return "vivo Test" },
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

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(sendBus.Peers()) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(sendBus.Peers()) == 0 {
		t.Fatal("Android sender bus failed to connect")
	}

	app.Post(func() {
		inst.busMu.Lock()
		inst.bus = sendBus
		inst.busMu.Unlock()
		inst.trustPeer(recvID.ID.Hex(), "Mac Receiver")
		inst.onPeersUpdated(sendBus.Peers())
		inst.pickAndSendPhotos()
	})

	var rf airpipe.ReceivedFile
	got := false
	waitDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitDeadline) {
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
		t.Fatal("timed out waiting for zero-copy picked photo stream")
	}
	raw, rerr := os.ReadFile(rf.Path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if sha256.Sum256(raw) != wantHash {
		t.Fatalf("picked photo stream hash mismatch")
	}
	feedDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(feedDeadline) {
		app.Settle()
		if len(inst.feed.GetUntracked()) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	feed := inst.feed.GetUntracked()
	if len(feed) == 0 || feed[0].URI != pickedURI {
		t.Fatalf("expected outgoing feed URI %q preserved, got %+v", pickedURI, feed)
	}
}
