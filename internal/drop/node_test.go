package drop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDualPortMutualTLSAndWebCompanion(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	recvA := filepath.Join(dirA, "recv")
	recvB := filepath.Join(dirB, "recv")

	idA, err := LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	gotTextB := make(chan string, 2)
	gotFilesB := make(chan SessionResult, 2)
	gotTextA := make(chan string, 2)
	gotFilesA := make(chan SessionResult, 2)
	peersA := make(chan []Device, 8)

	nodeA, err := StartNode(NodeConfig{
		Identity:        idA,
		Alias:           func() string { return "Mac-A" },
		Addr:            "127.0.0.1:0",
		DeviceModel:     "macOS",
		DeviceType:      DeviceDesktop,
		ReceiveDir:      func() string { return recvA },
		VerifyChecksums: true,
		DisableMcast:    true,
		DisableWatchdog: true,
		OnPeersChanged: func(p []Device) {
			select {
			case peersA <- p:
			default:
			}
		},
		OnText:       func(_ Device, txt string) { gotTextA <- txt },
		OnSessionEnd: func(r SessionResult) { gotFilesA <- r },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer nodeA.Stop(context.Background())

	nodeB, err := StartNode(NodeConfig{
		Identity:        idB,
		Alias:           func() string { return "Phone-B" },
		Addr:            "127.0.0.1:0",
		DeviceModel:     "iOS",
		DeviceType:      DeviceMobile,
		ReceiveDir:      func() string { return recvB },
		VerifyChecksums: true,
		DisableMcast:    true,
		DisableWatchdog: true,
		OnText:          func(_ Device, txt string) { gotTextB <- txt },
		OnSessionEnd:    func(r SessionResult) { gotFilesB <- r },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer nodeB.Stop(context.Background())

	nodeA.ProbeHost("127.0.0.1", nodeB.Port())
	var targetB Device
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		list := nodeA.Peers()
		if len(list) == 1 && list[0].Alias == "Phone-B" {
			targetB = list[0]
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if targetB.Fingerprint == "" {
		t.Fatalf("expected Phone-B discovered via HTTPS probe, peers=%v", nodeA.Peers())
	}

	ctx := context.Background()
	if err := nodeA.SendText(ctx, targetB, "验证码 839201"); err != nil {
		t.Fatalf("SendText failed: %v", err)
	}
	select {
	case txt := <-gotTextB:
		if txt != "验证码 839201" {
			t.Fatalf("unexpected text: %q", txt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for inline text on Phone-B")
	}

	payload := bytes.Repeat([]byte("airsend-fast-hotspot-block-"), 1024)
	err = nodeA.SendFiles(ctx, targetB, []OutgoingFile{{
		Name:     "report.pdf",
		Size:     int64(len(payload)),
		MIME:     "application/pdf",
		RawBytes: payload,
	}}, nil)
	if err != nil {
		t.Fatalf("SendFiles failed: %v", err)
	}
	select {
	case res := <-gotFilesB:
		if res.Status != StatusCompleted || len(res.Files) != 1 {
			t.Fatalf("unexpected file result: %+v", res)
		}
		diskBytes, err := os.ReadFile(res.Files[0].Path)
		if err != nil || !bytes.Equal(diskBytes, payload) {
			t.Fatalf("saved file mismatch: err=%v len=%d", err, len(diskBytes))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for file receive on Phone-B")
	}

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", nodeA.Port())
	resp, err := http.Get(baseURL + "/")
	if err != nil {
		t.Fatalf("plain HTTP GET / on dual-mux port failed: %v", err)
	}
	htmlBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(htmlBytes), "Mac-A") {
		t.Fatalf("unexpected web index status=%d", resp.StatusCode)
	}

	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+"/api/web/events?id=iphone1&name=iPhoneSafari", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer sseResp.Body.Close()

	var webPeer Device
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range nodeA.Peers() {
			if p.Protocol == ProtocolWeb && p.Alias == "iPhoneSafari" {
				webPeer = p
				break
			}
		}
		if webPeer.WebID != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if webPeer.WebID == "" {
		t.Fatalf("expected SSE browser to appear as live peer on nodeA, got %v", nodeA.Peers())
	}

	if err := nodeA.SendText(ctx, webPeer, "https://onecat.work"); err != nil {
		t.Fatalf("SendText to webPeer failed: %v", err)
	}
	reader := bufio.NewReader(sseResp.Body)
	foundPush := false
	for i := 0; i < 20; i++ {
		line, err := reader.ReadString('\n')
		if err != nil {
			break
		}
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, "https://onecat.work") {
			foundPush = true
			break
		}
	}
	if !foundPush {
		t.Fatal("expected SSE push event containing https://onecat.work")
	}

	txtBody, _ := json.Marshal(map[string]string{"text": "手机浏览器发来的文字", "id": "iphone1", "alias": "iPhoneSafari"})
	r1, err := http.Post(baseURL+"/api/web/text", "application/json", bytes.NewReader(txtBody))
	if err != nil || r1.StatusCode != 200 {
		t.Fatalf("web text post failed: %v", err)
	}
	_ = r1.Body.Close()
	if got := <-gotTextA; got != "手机浏览器发来的文字" {
		t.Fatalf("unexpected web text: %q", got)
	}

	r2, err := http.Post(baseURL+"/api/web/upload?id=iphone1&name=photo.jpg", "image/jpeg", bytes.NewReader([]byte("jpeg-bytes-123")))
	if err != nil || r2.StatusCode != 200 {
		t.Fatalf("web file upload failed: %v", err)
	}
	_ = r2.Body.Close()
	webRes := <-gotFilesA
	if len(webRes.Files) != 1 || filepath.Base(webRes.Files[0].Path) != "photo.jpg" {
		t.Fatalf("unexpected web upload result: %+v", webRes)
	}
}
