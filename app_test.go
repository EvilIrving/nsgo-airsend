package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"work.onecat.airsend/internal/drop"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

func TestAirSendZeroFrictionUIAndEndToEndFlow(t *testing.T) {
	t.Setenv("AIRSEND_OFFLINE", "1")
	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Size(440, 600))

	if !app.Exists("id:airsend-root") {
		t.Fatal("root view missing")
	}
	if !app.Exists("id:qr-card") {
		t.Fatal("QR card should auto-expand when 0 peers are online")
	}
	if !app.Exists("id:drop-hero") {
		t.Fatal("drop hero missing")
	}
	if !app.Exists("id:btn-send-clipboard") {
		t.Fatal("send clipboard button missing")
	}

	dirA := t.TempDir()
	dirB := t.TempDir()
	idA, err := drop.LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := drop.LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}
	recvB := filepath.Join(dirB, "downloads")
	gotText := make(chan string, 1)
	gotFile := make(chan drop.SessionResult, 1)

	nodeA, err := drop.StartNode(drop.NodeConfig{
		Identity:        idA,
		Alias:           func() string { return "Mac" },
		Addr:            "127.0.0.1:0",
		ReceiveDir:      func() string { return dirA },
		DisableMcast:    true,
		DisableWatchdog: true,
		OnPeersChanged: func(list []drop.Device) {
			inst.cx.Post(func() { inst.onPeersUpdated(list) })
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer nodeA.Stop(context.Background())

	nodeB, err := drop.StartNode(drop.NodeConfig{
		Identity:        idB,
		Alias:           func() string { return "iPhone" },
		Addr:            "127.0.0.1:0",
		ReceiveDir:      func() string { return recvB },
		DisableMcast:    true,
		DisableWatchdog: true,
		OnText:          func(_ drop.Device, txt string) { gotText <- txt },
		OnSessionEnd:    func(r drop.SessionResult) { gotFile <- r },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer nodeB.Stop(context.Background())

	inst.nodeMu.Lock()
	inst.node = nodeA
	inst.nodeMu.Unlock()

	nodeA.ProbeHost("127.0.0.1", nodeB.Port())

	app.WaitFor("id:peer-"+idB.Fingerprint, 5*time.Second)
	if app.Exists("id:qr-card") {
		t.Fatal("expected QR card to auto-collapse once a peer connects")
	}

	sample := filepath.Join(dirA, "hello.txt")
	if err := os.WriteFile(sample, []byte("zero-step-airdrop-test"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		inst.sendLocalPaths([]string{sample})
	})
	app.WaitFor("text:hello.txt >> nth=0", 5*time.Second)
	select {
	case res := <-gotFile:
		data, err := os.ReadFile(res.Files[0].Path)
		if err != nil || !bytes.Equal(data, []byte("zero-step-airdrop-test")) {
			t.Fatalf("unexpected received file bytes: %v %q", err, string(data))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for zero-step file delivery")
	}

	app.Post(func() {
		inst.draftText.Set("快速剪贴板同步 2026")
		inst.submitDraftText()
	})
	app.WaitFor("text:快速剪贴板同步 2026 >> nth=0", 5*time.Second)
	select {
	case txt := <-gotText:
		if txt != "快速剪贴板同步 2026" {
			t.Fatalf("unexpected text: %q", txt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for quick text delivery")
	}
}
