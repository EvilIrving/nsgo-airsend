package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
)

func TestGenerateAppStoreRawScreens(t *testing.T) {
	outDir := os.Getenv("AIRSEND_ASC_RAW_DIR")
	if outDir == "" {
		t.Skip("AIRSEND_ASC_RAW_DIR not set")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var idMac, idPad, idPix airpipe.NodeID
	copy(idMac[:], []byte("macbookpro-node1"))
	copy(idPad[:], []byte("ipadpro13-node02"))
	copy(idPix[:], []byte("pixel9pro-node03"))

	now := time.Now().Unix()
	tmpDir := t.TempDir()
	samplePhoto := filepath.Join(tmpDir, "IMG_4821.HEIC")
	samplePhoto2 := filepath.Join(tmpDir, "IMG_4822.HEIC")
	samplePhoto3 := filepath.Join(tmpDir, "IMG_4823.HEIC")
	sampleVideo := filepath.Join(tmpDir, "Trip_4K60.MOV")
	sampleDoc := filepath.Join(tmpDir, "SlideDeck.pdf")
	writeTonePhoto := func(path string, r0, g0, b0 int) {
		img := image.NewRGBA(image.Rect(0, 0, 120, 120))
		for y := 0; y < 120; y++ {
			for x := 0; x < 120; x++ {
				img.SetRGBA(x, y, color.RGBA{
					R: uint8(min(255, max(0, r0+(x-y)/4))),
					G: uint8(min(255, max(0, g0+(x+y)/6))),
					B: uint8(min(255, max(0, b0+(y-x)/4))),
					A: 255,
				})
			}
		}
		var buf bytes.Buffer
		_ = png.Encode(&buf, img)
		_ = os.WriteFile(path, buf.Bytes(), 0o644)
	}
	writeTonePhoto(samplePhoto, 118, 126, 140)
	writeTonePhoto(samplePhoto2, 132, 98, 76)
	writeTonePhoto(samplePhoto3, 72, 92, 102)
	for _, p := range []string{sampleVideo, sampleDoc} {
		_ = os.WriteFile(p, []byte("sample"), 0o644)
	}

	type localeSpec struct {
		tag        string
		dir        string
		aliasPhone string
		aliasPad   string
		peerMac    string
		peerPix    string
		batchTitle string
		clipIn     string
		clipOut    string
		draft      string
	}

	specs := []localeSpec{
		{
			tag:        "en-US",
			dir:        "en-US",
			aliasPhone: "iPhone",
			aliasPad:   "iPad Pro",
			peerMac:    "MacBook Pro",
			peerPix:    "Studio PC",
			batchTitle: "6 photos",
			clipIn:     "https://airsend.onecat.work",
			clipOut:    "Wi-Fi passcode: Oak-7429",
			draft:      "Meeting link ready on Mac",
		},
		{
			tag:        "zh-CN",
			dir:        "zh-Hans",
			aliasPhone: "iPhone",
			aliasPad:   "iPad Pro",
			peerMac:    "MacBook Pro",
			peerPix:    "工作台电脑",
			batchTitle: "6 张照片",
			clipIn:     "https://airsend.onecat.work",
			clipOut:    "热点密码：Oak-7429",
			draft:      "设计稿原图已发到电脑",
		},
		{
			tag:        "zh-TW",
			dir:        "zh-Hant",
			aliasPhone: "iPhone",
			aliasPad:   "iPad Pro",
			peerMac:    "MacBook Pro",
			peerPix:    "工作台電腦",
			batchTitle: "6 張照片",
			clipIn:     "https://airsend.onecat.work",
			clipOut:    "熱點密碼：Oak-7429",
			draft:      "設計稿原圖已傳到電腦",
		},
		{
			tag:        "ja-JP",
			dir:        "ja",
			aliasPhone: "iPhone",
			aliasPad:   "iPad Pro",
			peerMac:    "MacBook Pro",
			peerPix:    "デスクPC",
			batchTitle: "6 枚の写真",
			clipIn:     "https://airsend.onecat.work",
			clipOut:    "Wi-Fi パスワード: Oak-7429",
			draft:      "会議リンクを Mac に送りました",
		},
		{
			tag:        "ko-KR",
			dir:        "ko",
			aliasPhone: "iPhone",
			aliasPad:   "iPad Pro",
			peerMac:    "MacBook Pro",
			peerPix:    "작업실 PC",
			batchTitle: "사진 6장",
			clipIn:     "https://airsend.onecat.work",
			clipOut:    "Wi-Fi 비밀번호: Oak-7429",
			draft:      "회의 링크를 Mac으로 보냈습니다",
		},
		{
			tag:        "de-DE",
			dir:        "de-DE",
			aliasPhone: "iPhone",
			aliasPad:   "iPad Pro",
			peerMac:    "MacBook Pro",
			peerPix:    "Studio-PC",
			batchTitle: "6 Fotos",
			clipIn:     "https://airsend.onecat.work",
			clipOut:    "WLAN-Passwort: Oak-7429",
			draft:      "Besprechungslink am Mac bereit",
		},
		{
			tag:        "fr-FR",
			dir:        "fr-FR",
			aliasPhone: "iPhone",
			aliasPad:   "iPad Pro",
			peerMac:    "MacBook Pro",
			peerPix:    "PC Studio",
			batchTitle: "6 photos",
			clipIn:     "https://airsend.onecat.work",
			clipOut:    "Code Wi-Fi : Oak-7429",
			draft:      "Lien de réunion prêt sur le Mac",
		},
		{
			tag:        "es-ES",
			dir:        "es-ES",
			aliasPhone: "iPhone",
			aliasPad:   "iPad Pro",
			peerMac:    "MacBook Pro",
			peerPix:    "PC Estudio",
			batchTitle: "6 fotos",
			clipIn:     "https://airsend.onecat.work",
			clipOut:    "Clave Wi-Fi: Oak-7429",
			draft:      "Enlace de reunión listo en Mac",
		},
	}

	type deviceKind struct {
		prefix string
		w, h   core.Points
		isPad  bool
	}
	devices := []deviceKind{
		{prefix: "iphone", w: 430, h: 932, isPad: false},
		{prefix: "ipad", w: 512, h: 683, isPad: true},
	}

	save := func(app *nsgotest.App, dir, name string) {
		app.Settle()
		time.Sleep(180 * time.Millisecond)
		app.Settle()
		png := app.CapturePNG()
		if len(png) == 0 {
			t.Fatalf("empty capture for %s/%s", dir, name)
		}
		if err := os.WriteFile(filepath.Join(dir, name), png, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	for _, sp := range specs {
		locDir := filepath.Join(outDir, sp.dir)
		if err := os.MkdirAll(locDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, dv := range devices {
			alias := sp.aliasPhone
			if dv.isPad {
				alias = sp.aliasPad
			}
			var inst *airApp
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactOn, System: ui.SystemOff})
				inst = newAirApp(cx)
				return inst.renderSurface(cx, false)
			},
				nsgotest.Locale(sp.tag),
				nsgotest.Environment(core.Environment{
					OS: core.OSIOS,
				}),
				nsgotest.Size(dv.w, dv.h),
			)

			// Screen 1: Connected to MacBook Pro with recent Live Photo, 4K video, PDF & clipboard
			app.Post(func() {
				vTrue := true
				inst.prefs.Set(prefs{
					Alias:              alias,
					AutoClipboard:      true,
					AutoAccept:         true,
					TrustedPeers:       map[string]string{idMac.Hex(): sp.peerMac, idPix.Hex(): sp.peerPix},
					SaveMediaToGallery: &vTrue,
					ShowRecent:         true,
				})
				inst.lanIPs.Set([]string{"192.168.31.18"})
				inst.peers.Set([]airpipe.PeerInfo{
					{ID: idMac, Alias: sp.peerMac, Platform: "macos", Model: "MacBookPro", RTT: 2 * time.Millisecond},
					{ID: idPix, Alias: sp.peerPix, Platform: "windows", Model: "Desktop", RTT: 3 * time.Millisecond},
				})
				inst.selectedHex.Set(idMac.Hex())
				inst.recentPhotos.Set([]recentPhotoItem{
					{ID: "rp1", ThumbPath: samplePhoto2, Path: samplePhoto2, Name: "IMG_4822.HEIC"},
					{ID: "rp2", ThumbPath: samplePhoto3, Path: samplePhoto3, Name: "IMG_4823.HEIC"},
					{ID: "rp3", ThumbPath: samplePhoto, Path: samplePhoto, Name: "IMG_4821.HEIC"},
					{ID: "rp4", ThumbPath: samplePhoto2, Path: samplePhoto2, Name: "IMG_4824.HEIC"},
					{ID: "rp5", ThumbPath: samplePhoto3, Path: samplePhoto3, Name: "IMG_4825.HEIC"},
				})
				inst.feed.Set([]feedItem{
					{
						ID:         "f1",
						Kind:       "batch",
						Direction:  "in",
						PeerAlias:  sp.peerMac,
						Title:      sp.batchTitle,
						BatchCount: 6,
						BatchChildren: []feedChild{
							{Kind: "image", Title: "IMG_4821.HEIC", Path: samplePhoto, ThumbPath: samplePhoto, Size: 3_840_000},
							{Kind: "image", Title: "IMG_4822.HEIC", Path: samplePhoto2, ThumbPath: samplePhoto2, Size: 4_120_000},
							{Kind: "image", Title: "IMG_4823.HEIC", Path: samplePhoto3, ThumbPath: samplePhoto3, Size: 3_560_000},
							{Kind: "image", Title: "IMG_4824.HEIC", Path: samplePhoto, ThumbPath: samplePhoto, Size: 3_900_000},
							{Kind: "image", Title: "IMG_4825.HEIC", Path: samplePhoto2, ThumbPath: samplePhoto2, Size: 4_010_000},
							{Kind: "image", Title: "IMG_4826.HEIC", Path: samplePhoto3, ThumbPath: samplePhoto3, Size: 3_780_000},
						},
						At: now - 20,
					},
					{ID: "f2", Kind: "text", Direction: "out", PeerAlias: sp.peerMac, Title: sp.clipOut, Text: sp.clipOut, At: now - 60},
					{ID: "f3", Kind: "video", Direction: "out", PeerAlias: sp.peerMac, Title: "Trip_4K60.MOV", Path: sampleVideo, Size: 184_500_000, At: now - 120},
					{ID: "f4", Kind: "file", Direction: "in", PeerAlias: sp.peerMac, Title: "SlideDeck.pdf", Path: sampleDoc, Size: 12_600_000, At: now - 540},
					{ID: "f5", Kind: "text", Direction: "in", PeerAlias: sp.peerPix, Title: sp.clipIn, Text: sp.clipIn, At: now - 840},
				})
			})
			save(app, locDir, dv.prefix+"-01.png")

			// Screen 2: Active high-speed batch media / video transfer progress
			app.Post(func() {
				inst.transferring.Set(&activeProgress{
					Name:     "IMG_4821.HEIC",
					Percent:  68,
					Index:    24,
					Total:    36,
					Outgoing: true,
				})
			})
			save(app, locDir, dv.prefix+"-02.png")

			// Screen 3: Multi-device mesh (MacBook Pro + Pixel 9 + iPad/iPhone) & quick text composer
			app.Post(func() {
				inst.transferring.Set(nil)
				inst.peers.Set([]airpipe.PeerInfo{
					{ID: idMac, Alias: sp.peerMac, Platform: "macos", Model: "MacBookPro", RTT: 2 * time.Millisecond},
					{ID: idPix, Alias: sp.peerPix, Platform: "windows", Model: "Desktop", RTT: 3 * time.Millisecond},
				})
				inst.selectedHex.Set(idPix.Hex())
				inst.draftText.Set(sp.draft)
				inst.feed.Set([]feedItem{
					{ID: "m1", Kind: "text", Direction: "out", PeerAlias: sp.peerPix, Title: sp.clipOut, Text: sp.clipOut, At: now - 15},
					{ID: "m2", Kind: "image", Direction: "in", PeerAlias: sp.peerPix, Title: "MVIMG_2048.JPG", Path: samplePhoto, Size: 6_420_000, At: now - 90},
					{ID: "m3", Kind: "file", Direction: "out", PeerAlias: sp.peerMac, Title: "Archive.zip", Path: sampleDoc, Size: 48_200_000, At: now - 300},
				})
			})
			save(app, locDir, dv.prefix+"-03.png")

			// Screen 4: In-place Apple green checkmark feedback loop (copied text + sent recent photo + sent composer)
			app.Post(func() {
				inst.draftText.Set("")
				inst.copiedFeedID.Set("m1")
				inst.composerSentOK.Set(true)
				inst.sentRecentIDs.Set(map[string]bool{"rp1": true})
			})
			save(app, locDir, dv.prefix+"-04.png")
			app.Post(func() {
				inst.copiedFeedID.Set("")
				inst.composerSentOK.Set(false)
				inst.sentRecentIDs.Set(nil)
			})

			// Screen 5: iOS Settings sheet (auto-save to Photo Library, choose target, local IP)
			app.Post(func() {
				inst.settingsOpen.Set(true)
			})
			app.WaitFor("id:settings-sheet", 2*time.Second)
			time.Sleep(260 * time.Millisecond)
			save(app, locDir, dv.prefix+"-05.png")
		}

		// Desktop Surface Snapshot: Swift brand mark, AWDL Direct & USB ADB link badges, Recent thumbnails
		var deskInst *airApp
		deskApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOff, Compact: ui.CompactOff, System: ui.SystemOff})
			deskInst = newAirApp(cx)
			return deskInst.renderSurface(cx, false)
		},
			nsgotest.Locale(sp.tag),
			nsgotest.Environment(core.Environment{OS: core.OSMacOS}),
			nsgotest.Size(430, 560),
		)
		deskApp.Post(func() {
			deskInst.prefs.Set(prefs{
				Alias:         sp.peerMac,
				AutoClipboard: true,
				AutoAccept:    true,
				TrustedPeers:  map[string]string{idPad.Hex(): sp.aliasPhone, idPix.Hex(): "Pixel 9 Pro"},
				ShowRecent:    true,
			})
			deskInst.peers.Set([]airpipe.PeerInfo{
				{ID: idPad, Alias: sp.aliasPhone, Platform: "ios", Model: "iPhone", IP: "fe80::1%awdl0", RTT: 2 * time.Millisecond},
				{ID: idPix, Alias: "Pixel 9 Pro", Platform: "Android", Model: "Pixel", IP: "127.0.0.1", RTT: 1 * time.Millisecond},
			})
			deskInst.feed.Set([]feedItem{
				{ID: "d1", Kind: "image", Direction: "in", PeerAlias: sp.aliasPhone, Title: "IMG_4821.HEIC", Path: samplePhoto, Size: 3_840_000, At: now - 20},
				{ID: "d2", Kind: "file", Direction: "out", PeerAlias: "Pixel 9 Pro", Title: "SlideDeck.pdf", Path: sampleDoc, Size: 12_600_000, At: now - 180},
			})
		})
		save(deskApp, locDir, "desktop-01.png")
	}
}
