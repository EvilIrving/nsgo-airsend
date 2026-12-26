package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"work.onecat.airsend/internal/airpipe"
)

func TestIOSReceivedFolderAutoPacksToSingleZip(t *testing.T) {
	baseDir := t.TempDir()
	subA := filepath.Join(baseDir, "DesignKit", "icons", "logo.svg")
	subB := filepath.Join(baseDir, "DesignKit", "README.md")
	flat := filepath.Join(baseDir, "standalone.pdf")
	if err := os.MkdirAll(filepath.Dir(subA), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(subA, []byte("<svg/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(subB, []byte("# Kit"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flat, []byte("%PDF-1.7"), 0o644); err != nil {
		t.Fatal(err)
	}

	rfs := []airpipe.ReceivedFile{
		{Name: "DesignKit/icons/logo.svg", Path: subA, Relative: "DesignKit/icons/logo.svg", Size: 6},
		{Name: "DesignKit/README.md", Path: subB, Relative: "DesignKit/README.md", Size: 5},
		{Name: "standalone.pdf", Path: flat, Relative: "standalone.pdf", Size: 8},
	}

	zipPath, zipSize, packed := packIOSReceivedFolders(baseDir, rfs)
	if zipPath == "" || zipSize <= 0 {
		t.Fatalf("expected non-empty zip archive, got path=%q size=%d", zipPath, zipSize)
	}
	if filepath.Base(zipPath) != "DesignKit.zip" {
		t.Fatalf("expected DesignKit.zip, got %s", filepath.Base(zipPath))
	}
	if !packed[subA] || !packed[subB] || packed[flat] {
		t.Fatalf("unexpected packed set: %+v", packed)
	}
	// Nested directory must be pruned cleanly while standalone file stays intact
	if _, err := os.Stat(filepath.Join(baseDir, "DesignKit")); !os.IsNotExist(err) {
		t.Fatalf("expected unpacked folder DesignKit pruned after zipping, stat err=%v", err)
	}
	if _, err := os.Stat(flat); err != nil {
		t.Fatalf("expected standalone.pdf untouched: %v", err)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	if !names["DesignKit/icons/logo.svg"] || !names["DesignKit/README.md"] || len(names) != 2 {
		t.Fatalf("unexpected zip entries: %+v", names)
	}
}

func TestCustomReceiveFolderPickerAndReset(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless directory picker simulation test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")
	pickedDir := t.TempDir()

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(430, 540))

	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		return []core.Directory{{Name: filepath.Base(pickedDir), Path: pickedDir, Writable: true}}
	}

	app.Press("id:btn-settings")
	app.WaitFor("id:btn-choose-folder", 2*time.Second)
	app.Press("id:btn-choose-folder")
	app.WaitFor("id:btn-reset-folder", 2*time.Second)

	if got := inst.receiveDir(); got != pickedDir {
		t.Fatalf("receiveDir() = %q, want %q", got, pickedDir)
	}

	app.Press("id:btn-reset-folder")
	app.Settle()
	if got := inst.prefs.GetUntracked().ReceiveDir; got != "" {
		t.Fatalf("expected ReceiveDir cleared on reset, got %q", got)
	}
}

func TestMobileSandboxDuplicateReclaimAndStagingProtection(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless mobile sandbox storage reclaim test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	recvDir := t.TempDir()
	stagingDir := t.TempDir()

	nestedPhoto := filepath.Join(recvDir, "CameraRoll", "2026", "IMG_9001.JPG")
	nestedLiveMov := filepath.Join(recvDir, "CameraRoll", "2026", "IMG_9001.MOV")
	stagedPostImg := filepath.Join(stagingDir, "post-cover.jpg")
	if err := os.MkdirAll(filepath.Dir(nestedPhoto), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedPhoto, []byte("jpeg-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedLiveMov, []byte("mov-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stagedPostImg, []byte("staged-cover"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Files outside recvDir (such as publish-staging) must never be deleted by recvDir cleanup.
	if removeSandboxFileAndEmptyParents(recvDir, stagedPostImg) {
		t.Fatal("expected file outside recvDir to be rejected")
	}
	if _, err := os.Stat(stagedPostImg); err != nil {
		t.Fatalf("staged publish file must remain intact: %v", err)
	}

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(390, 780))

	app.Post(func() {
		inst.prependFeed(feedItem{
			ID:        "f1",
			Kind:      "image",
			Direction: "in",
			PeerAlias: "Mac",
			Title:     "IMG_9001.JPG",
			Path:      nestedPhoto,
			Size:      10,
			At:        time.Now().Unix(),
		})
		inst.reclaimMigratedSandboxFiles(recvDir, nestedPhoto, nestedLiveMov)
	})
	app.Settle()

	if _, err := os.Stat(nestedPhoto); !os.IsNotExist(err) {
		t.Fatalf("expected nestedPhoto reclaimed, err=%v", err)
	}
	if _, err := os.Stat(nestedLiveMov); !os.IsNotExist(err) {
		t.Fatalf("expected paired Live Photo video reclaimed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(recvDir, "CameraRoll")); !os.IsNotExist(err) {
		t.Fatalf("expected empty parent directories under recvDir pruned, err=%v", err)
	}
	if _, err := os.Stat(recvDir); err != nil {
		t.Fatalf("recvDir root itself must remain intact: %v", err)
	}
	gotFeed := inst.feed.GetUntracked()
	if len(gotFeed) != 1 || gotFeed[0].Title != "IMG_9001.JPG" || gotFeed[0].Path != "" {
		t.Fatalf("expected feed item retained with cleared Path after reclaim, got %+v", gotFeed)
	}
}
