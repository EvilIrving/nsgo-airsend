package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func makeBenchFixtures(tb testing.TB, count int) []feedItem {
	tb.Helper()
	dir := tb.TempDir()
	imgPath := filepath.Join(dir, "clip.png")
	thumbPath := filepath.Join(dir, "thumb.png")
	apkPath := filepath.Join(dir, "airsend-0.6.0-android-arm64.apk")

	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x * 4), G: uint8(y * 4), B: 180, A: 255})
		}
	}
	for _, p := range []string{imgPath, thumbPath} {
		f, err := os.Create(p)
		if err != nil {
			tb.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			tb.Fatal(err)
		}
		_ = f.Close()
	}
	if err := os.WriteFile(apkPath, make([]byte, 4096), 0o644); err != nil {
		tb.Fatal(err)
	}

	now := time.Now()
	items := make([]feedItem, 0, count)
	for i := 0; i < count; i++ {
		at := now.Add(-time.Duration(i+1) * time.Minute).UnixMilli()
		switch i % 4 {
		case 0:
			items = append(items, feedItem{
				ID:        fmt.Sprintf("apk-%03d", i),
				Kind:      "file",
				Direction: "out",
				PeerAlias: "x200",
				Title:     fmt.Sprintf("airsend-0.6.0-android-arm64-%03d.apk", i),
				Path:      apkPath,
				Size:      6_300_000,
				At:        at,
			})
		case 1:
			items = append(items, feedItem{
				ID:        fmt.Sprintf("img-%03d", i),
				Kind:      "image",
				Direction: "in",
				PeerAlias: "M5 Pro",
				Title:     fmt.Sprintf("剪贴板图片 (286.0 KB) #%d", i),
				Path:      imgPath,
				ThumbPath: thumbPath,
				Size:      286_000,
				At:        at,
			})
		case 2:
			items = append(items, feedItem{
				ID:        fmt.Sprintf("txt-%03d", i),
				Kind:      "text",
				Direction: "out",
				PeerAlias: "全部 (2)",
				Title:     fmt.Sprintf("把 GitHub 上这一批开源项目 (NectarLink、PasteFerry、Ferry...) #%d", i),
				Text:      "https://example.com/item",
				URL:       "https://example.com/item",
				At:        at,
			})
		default:
			items = append(items, feedItem{
				ID:         fmt.Sprintf("batch-%03d", i),
				Kind:       "file",
				Direction:  "in",
				PeerAlias:  "iPhone Air",
				Title:      fmt.Sprintf("4 个文件 #%d", i),
				Size:       18_400_000,
				At:         at,
				BatchCount: 4,
				BatchDir:   dir,
				BatchChildren: []feedChild{
					{Title: "IMG_0001.png", Path: imgPath, ThumbPath: thumbPath, Kind: "image", Size: 286_000},
					{Title: "IMG_0002.png", Path: imgPath, ThumbPath: thumbPath, Kind: "image", Size: 286_000},
					{Title: "report.apk", Path: apkPath, Kind: "file", Size: 6_300_000},
					{Title: "notes.txt", Path: apkPath, Kind: "file", Size: 4096},
				},
			})
		}
	}
	return items
}

func BenchmarkFeedOpenClose25(b *testing.B) {
	b.Setenv("AIRSEND_OFFLINE", "1")
	items := makeBenchFixtures(b, 25)
	var inst *airApp
	app := nsgotest.Start(b, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		inst.feed.Set(items)
		return inst.renderSurface(cx, false)
	}, nsgotest.Size(760, 560))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.Post(func() {
			inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		})
		app.Settle()
		app.Post(func() {
			inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = false; return p })
		})
		app.Settle()
	}
}

func BenchmarkFeedPrependItem25(b *testing.B) {
	b.Setenv("AIRSEND_OFFLINE", "1")
	baseItems := makeBenchFixtures(b, 25)
	var inst *airApp
	app := nsgotest.Start(b, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		inst.feed.Set(baseItems)
		return inst.renderSurface(cx, false)
	}, nsgotest.Size(760, 560))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		item := baseItems[i%len(baseItems)]
		item.ID = fmt.Sprintf("live-%d", i)
		item.Title = fmt.Sprintf("live-transfer-%d.apk", i)
		app.Post(func() {
			inst.prependFeed(item)
		})
		app.Settle()
	}
}

func BenchmarkFeedThumbUpdate25(b *testing.B) {
	b.Setenv("AIRSEND_OFFLINE", "1")
	baseItems := makeBenchFixtures(b, 25)
	thumbA := baseItems[1].ThumbPath
	thumbB := baseItems[1].Path
	var inst *airApp
	app := nsgotest.Start(b, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		inst.feed.Set(baseItems)
		return inst.renderSurface(cx, false)
	}, nsgotest.Size(760, 560))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tp := thumbA
		if i%2 == 1 {
			tp = thumbB
		}
		app.Post(func() {
			cur := slices.Clone(inst.feed.GetUntracked())
			cur[1].ThumbPath = tp
			inst.feed.Set(cur)
		})
		app.Settle()
	}
}

func BenchmarkFeedUnrelatedPrefToggle25(b *testing.B) {
	b.Setenv("AIRSEND_OFFLINE", "1")
	baseItems := makeBenchFixtures(b, 25)
	var inst *airApp
	app := nsgotest.Start(b, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		inst.feed.Set(baseItems)
		return inst.renderSurface(cx, false)
	}, nsgotest.Size(760, 560))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.Post(func() {
			inst.prefs.Update(func(p prefs) prefs {
				p.AutoClipboard = !p.AutoClipboard
				return p
			})
		})
		app.Settle()
	}
}

func BenchmarkFeedDesktopOpenClose25(b *testing.B) {
	b.Setenv("AIRSEND_OFFLINE", "1")
	items := makeBenchFixtures(b, 25)
	var inst *airApp
	app := nsgotest.Start(b, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		inst.feed.Set(items)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(760, 560))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.Post(func() {
			inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		})
		app.Settle()
		app.Post(func() {
			inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = false; return p })
		})
		app.Settle()
	}
}

func TestFeedVirtualListCellReuseUpdatesTestIDsAndActions(t *testing.T) {
	t.Setenv("AIRSEND_OFFLINE", "1")
	items := makeBenchFixtures(t, 25)

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		inst.feed.Set(items)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(760, 560))

	if !app.Exists("id:recent-feed-list") {
		t.Fatal("expected virtualized recent-feed-list")
	}
	if !app.Exists("id:feed-apk-000") || !app.Exists("id:act-delete-btn-apk-000") {
		t.Fatal("expected first row and desktop delete button mounted")
	}
	if !app.Exists("id:thumb-img-001") {
		t.Fatal("expected thumbnail image mounted for image row")
	}
	// Prepend a new item and verify recycled/shifted rows keep accurate TestIDs and actions.
	newItem := items[0]
	newItem.ID = "fresh-top"
	newItem.Title = "fresh-upload.apk"
	app.Post(func() {
		inst.prependFeed(newItem)
	})
	app.Settle()
	app.WaitFor("id:feed-fresh-top", 2*time.Second)
	app.WaitFor("id:act-delete-btn-fresh-top", 2*time.Second)
	if !app.Exists("text:fresh-upload.apk") {
		t.Fatal("expected prepended row title rendered")
	}
	if shotPath := os.Getenv("AIRSEND_FEED_PREVIEW_PNG"); shotPath != "" {
		if pngBytes := app.CapturePNG(); len(pngBytes) > 0 {
			_ = os.WriteFile(shotPath, pngBytes, 0o644)
		}
	}
}

func BenchmarkFeedOpenClose100(b *testing.B) {
	b.Setenv("AIRSEND_OFFLINE", "1")
	items := makeBenchFixtures(b, 100)
	var inst *airApp
	app := nsgotest.Start(b, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		inst.feed.Set(items)
		return inst.renderSurface(cx, false)
	}, nsgotest.Size(760, 560))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.Post(func() {
			inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = true; return p })
		})
		app.Settle()
		app.Post(func() {
			inst.prefs.Update(func(p prefs) prefs { p.ShowRecent = false; return p })
		})
		app.Settle()
	}
}
