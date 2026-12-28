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
)

func TestClipGuardBlocksEchoReencodedPNGInFlightEpochAndDoubleSend(t *testing.T) {
	guardA := newClipGuard()
	guardB := newClipGuard()

	// Seed initial pasteboard changeCounts on both A and B at startup
	epA0, ok := guardA.TryBeginRead()
	if !ok || guardA.ShouldInspectChangeCount(epA0, 10) {
		t.Fatal("initial seed on A must never trigger an outbound send")
	}
	guardA.EndRead()

	epB0, ok := guardB.TryBeginRead()
	if !ok || guardB.ShouldInspectChangeCount(epB0, 20) {
		t.Fatal("initial seed on B must never trigger an outbound send")
	}
	guardB.EndRead()

	// 1. User copies "你好" on A (changeCount 10 -> 11)
	epA1, ok := guardA.TryBeginRead()
	if !ok || !guardA.ShouldInspectChangeCount(epA1, 11) {
		t.Fatal("genuine local copy on A should inspect")
	}
	sigHello := canonicalTextDigest("你好")
	if !guardA.ClaimAutoOutbound(epA1, sigHello) {
		t.Fatal("A should claim outbound '你好'")
	}
	guardA.EndRead()

	// Voice dictation Copy + immediate Cmd+V / double-submit within 1.8s on A must NOT double-send!
	if guardA.AllowManualSend(sigHello, true) {
		t.Fatal("expected <1.8s duplicate manual send of identical clipboard text to be suppressed")
	}

	// 2. Simulate an in-flight async watcher read on B (epoch epBStale) interrupted by incoming remote write
	epBStale, ok := guardB.TryBeginRead()
	if !ok {
		t.Fatal("expected TryBeginRead on B")
	}
	guardB.BeginProgrammaticWrite(canonicalTextDigest("你好\r\n"))
	// Stale in-flight callback must be deterministically rejected by writeEpoch mismatch!
	if guardB.ShouldInspectChangeCount(epBStale, 21) || guardB.ClaimAutoOutbound(epBStale, sigHello) {
		t.Fatal("stale in-flight read across BeginProgrammaticWrite must be invalidated")
	}
	guardB.EndRead()

	// While native main-thread write is still queued (pendingWrites > 0), new watcher ticks cannot start
	if _, ok := guardB.TryBeginRead(); ok {
		t.Fatal("watcher must remain paused while pendingWrites > 0")
	}

	// FIFO post-write ClipboardChangeCount callback reports post-write sequence count 21
	guardB.FinishProgrammaticWrite(21)

	epB1, ok := guardB.TryBeginRead()
	if !ok {
		t.Fatal("watcher should resume cleanly after FinishProgrammaticWrite")
	}
	if guardB.ShouldInspectChangeCount(epB1, 21) {
		t.Fatal("post-write changeCount 21 must already be absorbed")
	}
	// Even if a 3rd-party clipboard manager bumps changeCount 21 -> 22 while content stays "你好", zero echo!
	if !guardB.ShouldInspectChangeCount(epB1, 22) {
		t.Fatal("expected 22 != 21 to inspect content")
	}
	if guardB.ClaimAutoOutbound(epB1, sigHello) {
		t.Fatal("B must NEVER echo '你好' even after 3rd-party clipboard manager bumps changeCount")
	}
	guardB.EndRead()

	// 3. Re-encoded PNG image anti-echo test (simulating macOS NSPasteboard / Android Bitmap.compress)
	img := image.NewNRGBA(image.Rect(0, 0, 48, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 48; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 4), G: uint8(y * 6), B: 140, A: 255})
		}
	}
	var encFast, encBest bytes.Buffer
	_ = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&encFast, img)
	_ = (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&encBest, img)
	if bytes.Equal(encFast.Bytes(), encBest.Bytes()) {
		t.Fatal("expected raw PNG byte streams to differ across compression levels")
	}
	sigFast := canonicalImageDigest(encFast.Bytes())
	sigBest := canonicalImageDigest(encBest.Bytes())
	if sigFast == "" || sigFast != sigBest {
		t.Fatalf("canonical pixel digest mismatch across PNG re-encoding: %s vs %s", sigFast, sigBest)
	}
	guardB.BeginProgrammaticWrite(sigFast)
	guardB.FinishProgrammaticWrite(23)
	epB2, _ := guardB.TryBeginRead()
	if guardB.ClaimAutoOutbound(epB2, sigBest) {
		t.Fatal("B must NEVER echo re-encoded PNG back to A")
	}
	guardB.EndRead()

	// 4. Cross-path copied file anti-echo test (/dirA/doc.bin == /dirB/Downloads/doc.bin)
	d1, d2 := t.TempDir(), t.TempDir()
	p1 := filepath.Join(d1, "doc.bin")
	p2 := filepath.Join(d2, "doc (1).bin")
	payload := bytes.Repeat([]byte("file-anti-echo-"), 2048)
	_ = os.WriteFile(p1, payload, 0o644)
	_ = os.WriteFile(p2, payload, 0o644)
	if canonicalFilesDigest([]string{p1}) != canonicalFilesDigest([]string{p2}) {
		t.Fatal("file content digest must match regardless of local path or deduplicated filename")
	}

	// 5. Genuine new copy on B ("收到，没问题") DOES send cleanly from B -> A, AND subsequent re-copy of "你好" works too!
	epB3, _ := guardB.TryBeginRead()
	if !guardB.ShouldInspectChangeCount(epB3, 24) {
		t.Fatal("B should inspect genuine new copy count 24")
	}
	sigReply := canonicalTextDigest("收到，没问题")
	if !guardB.ClaimAutoOutbound(epB3, sigReply) {
		t.Fatal("B should send genuine new copy '收到，没问题' to A")
	}
	guardB.EndRead()
}

func TestRemoteHandoffFilterAndPreWriteChangeCountRaceGuard(t *testing.T) {
	handoffItems := []core.ClipboardItem{
		{
			Representations: []core.ClipboardRepresentation{
				{Type: "public.utf8-plain-text", Data: []byte("from-iphone-universal-clipboard")},
				{Type: "com.apple.is-remote-clipboard", Data: []byte{1}},
			},
		},
	}
	if !isSensitiveClipboardItems(handoffItems) {
		t.Fatal("expected macOS Handoff com.apple.is-remote-clipboard item to be filtered out")
	}

	g := newClipGuard()
	// 1. Unseeded guard allows clean write when preCnt == postCnt, blocks when preCnt != postCnt (async staging race)
	if !g.CanWriteRemoteClipboard(4, 4, time.Time{}) {
		t.Fatal("expected unseeded guard to allow remote write when changeCount did not move")
	}
	if g.CanWriteRemoteClipboard(4, 5, time.Time{}) {
		t.Fatal("expected guard to block remote write when user copied locally during async staging (4 -> 5)")
	}

	// 2. Seed guard at changeCount = 10
	ep0, _ := g.TryBeginRead()
	_ = g.ShouldInspectChangeCount(ep0, 10)
	g.EndRead()

	if !g.CanWriteRemoteClipboard(10, 10, time.Time{}) {
		t.Fatal("expected seeded guard to allow remote write when changeCount remained 10")
	}

	// 3. Unpolled local copy race: OS pasteboard moved 10 -> 11 right before remote image/file landed
	if g.CanWriteRemoteClipboard(11, 11, time.Time{}) {
		t.Fatal("expected guard to block remote overwrite when OS changeCount (11) advanced past seeded count (10)")
	}
	// Crucially, blocking the overwrite must preserve the unpolled local copy so the next watcher poll still inspects 11!
	ep1, ok := g.TryBeginRead()
	if !ok || !g.ShouldInspectChangeCount(ep1, 11) {
		t.Fatal("expected watcher poll after blocked remote overwrite to still detect local copy at count 11")
	}
	g.EndRead()

	// 4. In-flight stream race: remote stream started BEFORE the user copied locally at count 11
	streamStartedBeforeCopy := time.Now().Add(-500 * time.Millisecond)
	if g.CanWriteRemoteClipboard(11, 11, streamStartedBeforeCopy) {
		t.Fatal("expected guard to block remote overwrite when local copy happened after incoming stream started")
	}
}
