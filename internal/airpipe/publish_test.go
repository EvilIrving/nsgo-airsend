//go:build !js

package airpipe

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlanPublishPrefillsOnlyWebIntentTargets(t *testing.T) {
	d := PublishDraft{Target: "threads", Title: "标题", Body: "正文", Tags: []string{"#英语", "口语"}}
	plan := PlanPublish(d)
	if plan.Text != "标题\n\n正文\n\n#英语 #口语" {
		t.Fatalf("unexpected text: %q", plan.Text)
	}
	if !strings.HasPrefix(plan.OpenURL, "https://www.threads.net/intent/post?text=") || plan.Via != "scheme" {
		t.Fatalf("unexpected threads plan: %+v", plan)
	}

	plan = PlanPublish(PublishDraft{Target: "xhs", Title: "t"})
	if plan.OpenURL != "" || plan.Via != "clipboard" {
		t.Fatalf("xhs must fall back to clipboard, got %+v", plan)
	}
}

func TestPublishDraftValidate(t *testing.T) {
	if err := (PublishDraft{Target: "nope", Title: "x"}).Validate(); err == nil {
		t.Fatal("unknown target accepted")
	}
	if err := (PublishDraft{Target: "x"}).Validate(); err == nil {
		t.Fatal("empty draft accepted")
	}
	if err := (PublishDraft{Target: "ig", Media: []string{"m0"}}).Validate(); err != nil {
		t.Fatalf("media-only draft rejected: %v", err)
	}
}

func TestPublishMediaAndDraftEndToEnd(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	idA, err := LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	var received publishGot

	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Mac-Pub" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := StartBus(BusConfig{
		Identity:     idB,
		Alias:        func() string { return "V2454DA" },
		Platform:     "Android",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirB, "dl") },
		PublishDir:   func() string { return filepath.Join(dirB, "stage") },
		DisableRadar: true,
		OnPublish: func(p PeerInfo, req PublishRequest) {
			received.peer = p
			received.req = req
			for _, f := range req.Files {
				b, _ := os.ReadFile(f)
				received.files = append(received.files, filepath.Base(f))
				received.data = append(received.data, b)
			}
			req.Ack(PublishAck{Status: "clipboard_only", Via: "clipboard"})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	busA.ConnectEndpoint("127.0.0.1", busB.Port())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && busA.PeerCount() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if busA.PeerCount() != 1 {
		t.Fatalf("expected 1 peer, got %d", busA.PeerCount())
	}

	img1 := filepath.Join(dirA, "01.jpg")
	img2 := filepath.Join(dirA, "02.jpg")
	_ = os.WriteFile(img1, []byte("one"), 0o644)
	_ = os.WriteFile(img2, []byte("two"), 0o644)
	files, err := outgoingFiles([]string{img1, img2})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ack, err := busA.SendPublish(ctx, busB.NodeID(), PublishDraft{Target: "ig", Body: "正文"}, files)
	if err != nil {
		t.Fatalf("SendPublish failed: %v", err)
	}
	if ack.Status != "clipboard_only" {
		t.Fatalf("unexpected ack: %+v", ack)
	}
	if len(received.files) != 2 || received.files[0] != "01.jpg" || string(received.data[1]) != "two" {
		t.Fatalf("media not delivered in order: %+v", received.files)
	}
	if received.req.Draft.Target != "ig" || len(received.req.Draft.Media) != 2 {
		t.Fatalf("draft not delivered intact: %+v", received.req.Draft)
	}
	if len(received.req.Files) == 0 || !strings.HasPrefix(filepath.Dir(received.req.Files[0]), filepath.Join(dirB, "stage")) {
		t.Fatalf("media staged outside publish dir: %v", received.req.Files)
	}
}

type publishGot struct {
	req   PublishRequest
	peer  PeerInfo
	files []string
	data  [][]byte
}

func TestPublishCopyFieldAndMode(t *testing.T) {
	d := PublishDraft{Target: "xhs", Title: "标题", Body: "正文", Tags: []string{"#a"}, URL: "https://e.co"}
	if got := ComposePublishText(PublishDraft{Target: "xhs", Title: "标题", Body: "正文", CopyField: "title"}); got != "标题" {
		t.Fatalf("copyField title: %q", got)
	}
	if got := ComposePublishText(PublishDraft{Target: "xhs", Title: "标题", Body: "正文", CopyField: "body"}); got != "正文" {
		t.Fatalf("copyField body: %q", got)
	}
	if err := (PublishDraft{Target: "xhs", Title: "t", Mode: "weird"}).Validate(); err == nil {
		t.Fatal("bad mode accepted")
	}
	if err := d.Validate(); err != nil {
		t.Fatalf("valid draft rejected: %v", err)
	}
	if hint := ADBLaunchHint("xhs", 999); !strings.Contains(hint, "--user 999") || !strings.Contains(hint, "com.xingin.xhs") {
		t.Fatalf("bad adb hint: %q", hint)
	}
	if ADBLaunchHint("xhs", 0) != "" {
		t.Fatal("user 0 should not need adb hint")
	}
}
