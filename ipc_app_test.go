package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
)

func TestAirSendCtlCLIStatusFeedOutboxAndUntrustEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	var inst *airApp
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOff, Compact: ui.CompactOff, System: ui.SystemOn})
		inst = newAirApp(cx)
		return inst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(430, 540))

	tmpDir := t.TempDir()
	id, err := airpipe.LoadIdentity(filepath.Join(tmpDir, "id"))
	if err != nil {
		t.Fatal(err)
	}
	bus, err := airpipe.StartBus(airpipe.BusConfig{
		Identity:     id,
		Alias:        func() string { return "MacStudio" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(tmpDir, "dl") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Stop()

	sockDir, err := os.MkdirTemp("/tmp", "airsend-cli-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockDir)
	sockPath := filepath.Join(sockDir, "ctl.sock")

	srv, err := bus.StartIPCServer(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	inst.busMu.Lock()
	inst.bus = bus
	inst.ipc = srv
	inst.busMu.Unlock()
	srv.SetHooks(inst.ipcHooks())

	// Seed a sleeping trusted iPhone and an incoming feed item on the UI thread.
	sleepHex := "0123456789abcdef0123456789abcdef"
	incomingShot := filepath.Join(tmpDir, "IMG_8899.PNG")
	if err := os.WriteFile(incomingShot, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	seeded := false
	inst.cx.Post(func() {
		inst.trustPeer(sleepHex, "Cain-iPhone")
		inst.prependFeed(feedItem{
			ID:        "f-in-1",
			Kind:      "image",
			Direction: "in",
			PeerAlias: "Cain-iPhone",
			Title:     "IMG_8899.PNG",
			Path:      incomingShot,
			Size:      3,
			At:        time.Now().Unix(),
		})
		inst.prependFeed(feedItem{
			ID:        "f-out-1",
			Kind:      "text",
			Direction: "out",
			PeerAlias: "Cain-iPhone",
			Title:     "sent note",
			Text:      "sent note",
			At:        time.Now().Unix(),
		})
		seeded = true
	})
	app.WaitUntil(2*time.Second, func() bool { return seeded })

	cliScript := filepath.Join("resources", "airsend-skill", "scripts", "airsend-ctl")
	runCLI := func(args ...string) airpipe.IPCResponse {
		t.Helper()
		fullArgs := append([]string{cliScript, "--sock", sockPath}, args...)
		type cliRes struct {
			out []byte
			err error
		}
		done := make(chan cliRes, 1)
		go func() {
			out, err := exec.Command("python3", fullArgs...).CombinedOutput()
			done <- cliRes{out: out, err: err}
		}()
		var res cliRes
		app.WaitUntil(5*time.Second, func() bool {
			select {
			case res = <-done:
				return true
			default:
				return false
			}
		})
		if res.err != nil {
			t.Fatalf("airsend-ctl %v failed: %v\noutput: %s", args, res.err, string(res.out))
		}
		var resp airpipe.IPCResponse
		if jerr := json.Unmarshal(res.out, &resp); jerr != nil {
			t.Fatalf("unmarshal airsend-ctl %v output: %v\nraw: %s", args, jerr, string(res.out))
		}
		return resp
	}

	// 1. status & peers report the sleeping trusted iPhone.
	stResp := runCLI("status")
	if !stResp.OK || stResp.Status == nil || len(stResp.Sleeping) != 1 || stResp.Sleeping[0].Alias != "Cain-iPhone" {
		t.Fatalf("unexpected status CLI response: %+v", stResp)
	}

	// 2. feed --direction in returns only the incoming phone screenshot path.
	feedResp := runCLI("feed", "--direction", "in", "--limit", "5")
	if !feedResp.OK || len(feedResp.Feed) != 1 || feedResp.Feed[0].Path != incomingShot {
		t.Fatalf("unexpected feed CLI response: %+v", feedResp)
	}

	// 3. text --queue and files --queue (with a folder) stage into durable sleeping-device outbox.
	qTextResp := runCLI("text", "锁屏期间排队的链接 https://airsend.onecat.work", "--peer", "Cain-iPhone", "--queue")
	if !qTextResp.OK || !qTextResp.Queued || qTextResp.OutboxID == "" {
		t.Fatalf("expected queued text in outbox, got %+v", qTextResp)
	}

	folderToQueue := filepath.Join(tmpDir, "docs")
	_ = os.MkdirAll(filepath.Join(folderToQueue, "nested"), 0o755)
	_ = os.WriteFile(filepath.Join(folderToQueue, "nested", "spec.md"), []byte("# spec"), 0o644)
	qFileResp := runCLI("files", folderToQueue, "--peer", "01234567", "--queue")
	if !qFileResp.OK || !qFileResp.Queued || qFileResp.OutboxID == "" {
		t.Fatalf("expected queued folder in outbox, got %+v", qFileResp)
	}

	// 4. outbox lists 2 queued items and --cancel removes the first one.
	obList := runCLI("outbox")
	if !obList.OK || len(obList.Outbox) != 2 {
		t.Fatalf("expected 2 outbox items, got %+v", obList)
	}
	obCancel := runCLI("outbox", "--cancel", qTextResp.OutboxID)
	if !obCancel.OK || !obCancel.Removed || len(obCancel.Outbox) != 1 {
		t.Fatalf("expected 1 remaining outbox item after cancel, got %+v", obCancel)
	}

	// 5. pair --untrust removes Cain-iPhone from My Devices.
	untrustResp := runCLI("pair", "--peer", "Cain-iPhone", "--untrust")
	if !untrustResp.OK || untrustResp.Trusted == nil || *untrustResp.Trusted {
		t.Fatalf("expected untrust to succeed, got %+v", untrustResp)
	}
	stAfter := runCLI("status")
	if len(stAfter.Sleeping) != 0 {
		t.Fatalf("expected 0 sleeping trusted peers after untrust, got %+v", stAfter.Sleeping)
	}
}
