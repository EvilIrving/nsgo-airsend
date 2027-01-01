package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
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

func TestSupporterPatronageSectionAndPersistence(t *testing.T) {
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactOn, System: ui.SystemOff})
		inst = newAirApp(cx)
		inst.forceShowPatronage = true
		return inst.renderSurface(cx, false)
	},
		nsgotest.Locale("en-US"),
		nsgotest.Environment(core.Environment{OS: core.OSIOS}),
		nsgotest.Size(430, 932),
	)

	app.Post(func() {
		inst.prefs.Set(prefs{
			Alias:         "iPhone 16 Pro",
			AutoClipboard: true,
			AutoAccept:    true,
		})
		inst.lanIPs.Set([]string{"192.168.1.18"})
		inst.supporterPrices.Set(map[string]string{
			supporterProductCoffee: "$1.99",
			supporterProductMeal:   "$4.99",
			supporterProductPatron: "$9.99",
		})
		inst.settingsOpen.Set(true)
	})
	app.WaitFor("id:settings-sheet", 2*time.Second)
	app.WaitFor("id:settings-support-section", 2*time.Second)
	app.WaitFor("id:btn-supporter-coffee", 2*time.Second)
	app.WaitFor("id:btn-supporter-meal", 2*time.Second)
	app.WaitFor("id:btn-supporter-patron", 2*time.Second)
	app.WaitFor("id:btn-supporter-restore", 2*time.Second)

	if repoRoot := os.Getenv("AIRSEND_REPO_ROOT"); repoRoot != "" {
		app.Settle()
		time.Sleep(220 * time.Millisecond)
		app.Settle()
		rawPNG := app.CapturePNG()
		if len(rawPNG) == 0 {
			t.Fatal("empty capture for supporter review screenshot")
		}
		srcImg, err := png.Decode(bytes.NewReader(rawPNG))
		if err != nil {
			t.Fatalf("decode supporter png: %v", err)
		}
		targetW, targetH := 1290, 2796
		b := srcImg.Bounds()
		opaque := image.NewRGBA(image.Rect(0, 0, targetW, targetH))
		draw.Draw(opaque, opaque.Bounds(), &image.Uniform{C: color.RGBA{R: 250, G: 248, B: 246, A: 255}}, image.Point{}, draw.Src)
		for y := 0; y < targetH; y++ {
			sy := b.Min.Y + (y * b.Dy() / targetH)
			for x := 0; x < targetW; x++ {
				sx := b.Min.X + (x * b.Dx() / targetW)
				r, g, bl, a := srcImg.At(sx, sy).RGBA()
				if a == 0xffff {
					opaque.SetRGBA(x, y, color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(bl >> 8), A: 255})
				} else if a > 0 {
					bg := opaque.RGBAAt(x, y)
					af := uint32(a)
					inv := 0xffff - af
					nr := (r*af/0xffff + uint32(bg.R)*257*inv/0xffff) >> 8
					ng := (g*af/0xffff + uint32(bg.G)*257*inv/0xffff) >> 8
					nb := (bl*af/0xffff + uint32(bg.B)*257*inv/0xffff) >> 8
					opaque.SetRGBA(x, y, color.RGBA{R: uint8(nr), G: uint8(ng), B: uint8(nb), A: 255})
				}
			}
		}
		reviewDir := filepath.Join(repoRoot, "store", "app_store")
		if err := os.MkdirAll(reviewDir, 0o755); err != nil {
			t.Fatal(err)
		}
		var outBuf bytes.Buffer
		if err := png.Encode(&outBuf, opaque); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(reviewDir, "supporter-review.png"), outBuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	app.Post(func() {
		inst.buySupporterTier(supporterProductMeal)
	})
	app.WaitFor("id:supporter-active-badge", 2*time.Second)
	var got string
	app.Post(func() {
		got = inst.prefs.Get().SupporterTier
	})
	app.Settle()
	if got != supporterProductMeal {
		t.Fatalf("SupporterTier = %q, want %q", got, supporterProductMeal)
	}
}

func TestGenerateGitHubAndOGScreenshots(t *testing.T) {
	repoRoot := os.Getenv("AIRSEND_REPO_ROOT")
	if repoRoot == "" {
		t.Skip("AIRSEND_REPO_ROOT not set")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var idPhone, idAndroid, idWin airpipe.NodeID
	copy(idPhone[:], []byte("iphone16pro-node"))
	copy(idAndroid[:], []byte("pixel9pro-node02"))
	copy(idWin[:], []byte("workstation-node"))

	now := time.Now().Unix()
	tmpDir := t.TempDir()
	samplePhoto := filepath.Join(tmpDir, "IMG_4821.HEIC")
	samplePhoto2 := filepath.Join(tmpDir, "MVIMG_2048.JPG")
	writePhoto := func(p string, r0, g0, b0 uint8) {
		img := image.NewRGBA(image.Rect(0, 0, 160, 160))
		for y := 0; y < 160; y++ {
			for x := 0; x < 160; x++ {
				img.SetRGBA(x, y, color.RGBA{
					R: uint8((int(r0) + x/3) % 256),
					G: uint8((int(g0) + y/3) % 256),
					B: uint8((int(b0) + (x+y)/5) % 256),
					A: 255,
				})
			}
		}
		var b bytes.Buffer
		_ = png.Encode(&b, img)
		_ = os.WriteFile(p, b.Bytes(), 0o644)
	}
	writePhoto(samplePhoto, 245, 95, 48)
	writePhoto(samplePhoto2, 46, 134, 222)

	var deskInst *airApp
	deskApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOff, Compact: ui.CompactOff, System: ui.SystemOff})
		deskInst = newAirApp(cx)
		return deskInst.renderSurface(cx, false)
	},
		nsgotest.Locale("en-US"),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS}),
		nsgotest.Size(430, 540),
	)

	deskApp.Post(func() {
		deskInst.prefs.Set(prefs{
			Alias:         "MacBook Pro",
			AutoClipboard: true,
			AutoAccept:    true,
			TrustedPeers:  map[string]string{idPhone.Hex(): "iPhone Air", idAndroid.Hex(): "Pixel 9 Pro"},
			ShowRecent:    true,
		})
		deskInst.peers.Set([]airpipe.PeerInfo{
			{ID: idPhone, Alias: "iPhone Air", Platform: "ios", Model: "iPhone", IP: "fe80::1%awdl0", RTT: 2 * time.Millisecond},
			{ID: idAndroid, Alias: "Pixel 9 Pro", Platform: "Android", Model: "Pixel", IP: "127.0.0.1", RTT: 1 * time.Millisecond},
		})
		deskInst.selectedHex.Set(idPhone.Hex())
		deskInst.feed.Set([]feedItem{
			{ID: "g1", Kind: "image", Direction: "in", PeerAlias: "iPhone Air", Title: "IMG_4821.HEIC", Path: samplePhoto, ThumbPath: samplePhoto, Size: 3_840_000, At: now - 15},
			{ID: "g2", Kind: "image", Direction: "in", PeerAlias: "Pixel 9 Pro", Title: "MVIMG_2048.JPG", Path: samplePhoto2, ThumbPath: samplePhoto2, Size: 6_420_000, At: now - 75},
			{ID: "g3", Kind: "text", Direction: "out", PeerAlias: "iPhone Air", Title: "https://airsend.onecat.work", Text: "https://airsend.onecat.work", AutoClip: true, At: now - 180},
			{ID: "g4", Kind: "file", Direction: "out", PeerAlias: "Pixel 9 Pro", Title: "Release_4K60.MOV", Size: 184_500_000, At: now - 420},
		})
	})
	deskApp.Settle()
	time.Sleep(220 * time.Millisecond)
	deskApp.Settle()
	shotConnected := deskApp.CapturePNG()
	if err := os.WriteFile(filepath.Join(repoRoot, ".github", "screenshots", "app-connected.png"), shotConnected, 0o644); err != nil {
		t.Fatal(err)
	}

	deskApp.Post(func() {
		deskInst.peers.Set([]airpipe.PeerInfo{
			{ID: idPhone, Alias: "iPhone Air", Platform: "ios", Model: "iPhone", IP: "fe80::1%awdl0", RTT: 2 * time.Millisecond},
			{ID: idAndroid, Alias: "Pixel 9 Pro", Platform: "Android", Model: "Pixel", IP: "127.0.0.1", RTT: 1 * time.Millisecond},
			{ID: idWin, Alias: "Studio PC", Platform: "windows", Model: "Desktop", IP: "192.168.1.28", RTT: 3 * time.Millisecond},
		})
		deskInst.pendingOffers.Set([]pendingTransferOffer{
			{
				OfferID:   "off-1",
				PeerHex:   idWin.Hex(),
				PeerAlias: "Studio PC",
				PeerPlat:  "windows",
				Kind:      "photos",
				Count:     4,
				TotalSize: 18_400_000,
				Reply:     func(bool, bool, string) {},
			},
		})
	})
	deskApp.Settle()
	time.Sleep(220 * time.Millisecond)
	deskApp.Settle()
	shotMulti := deskApp.CapturePNG()
	if err := os.WriteFile(filepath.Join(repoRoot, ".github", "screenshots", "app-multipeer.png"), shotMulti, 0o644); err != nil {
		t.Fatal(err)
	}

	// Compose clean 1200x630 Open Graph preview image from the two real v5 UI surfaces
	imgA, err := png.Decode(bytes.NewReader(shotConnected))
	if err != nil {
		t.Fatal(err)
	}
	imgB, err := png.Decode(bytes.NewReader(shotMulti))
	if err != nil {
		t.Fatal(err)
	}
	og := image.NewRGBA(image.Rect(0, 0, 1200, 630))
	draw.Draw(og, og.Bounds(), &image.Uniform{C: color.RGBA{R: 247, G: 245, B: 242, A: 255}}, image.Point{}, draw.Src)
	inRounded := func(x, y, w, h, rad int) bool {
		cx, cy := -1, -1
		if x < rad && y < rad {
			cx, cy = rad, rad
		} else if x >= w-rad && y < rad {
			cx, cy = w-rad-1, rad
		} else if x < rad && y >= h-rad {
			cx, cy = rad, h-rad-1
		} else if x >= w-rad && y >= h-rad {
			cx, cy = w-rad-1, h-rad-1
		}
		if cx < 0 {
			return true
		}
		dx, dy := x-cx, y-cy
		return dx*dx+dy*dy <= rad*rad
	}
	blitScaled := func(dst *image.RGBA, src image.Image, dx, dy, dw, dh int) {
		sb := src.Bounds()
		for y := 0; y < dh; y++ {
			sy := sb.Min.Y + y*sb.Dy()/dh
			for x := 0; x < dw; x++ {
				if !inRounded(x, y, dw, dh, 16) {
					continue
				}
				sx := sb.Min.X + x*sb.Dx()/dw
				if dx+x >= 0 && dx+x < dst.Bounds().Dx() && dy+y >= 0 && dy+y < dst.Bounds().Dy() {
					r, g, b, a := src.At(sx, sy).RGBA()
					if a > 0 {
						dst.SetRGBA(dx+x, dy+y, color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 255})
					}
				}
			}
		}
	}
	blitScaled(og, imgA, 120, 45, 430, 540)
	blitScaled(og, imgB, 650, 45, 430, 540)
	var ogBuf bytes.Buffer
	if err := png.Encode(&ogBuf, og); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, "site", "assets", "og-1200x630.png"), ogBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
