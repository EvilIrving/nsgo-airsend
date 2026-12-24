//go:build !js

package airpipe

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAirPipeIPCCtlSocketAndAckedClipAndGallery(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	idA, err := LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	var gotTexts []ClipTextRequest
	var gotGallery []string

	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Mac-Ctl" },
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
		DisableRadar: true,
		OnClipTextReq: func(_ PeerInfo, req ClipTextRequest) {
			gotTexts = append(gotTexts, req)
			if req.Ack != nil {
				req.Ack(nil)
			}
		},
		OnFileReceived: func(_ PeerInfo, rf ReceivedFile) {
			if rf.Gallery {
				gotGallery = append(gotGallery, rf.Name)
				if rf.Ack != nil {
					rf.Ack("content://media/external/images/media/"+rf.Name, nil)
				}
			}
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

	// Short /tmp path keeps Unix domain socket sun_path under macOS's 104-byte cap.
	sockDir, err := os.MkdirTemp("/tmp", "ap-ctl-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockDir)
	sockPath := filepath.Join(sockDir, "ctl.sock")
	srv, err := busA.StartIPCServer(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	conn, err := net.DialTimeout("unix", sockPath, time.Second)
	if err != nil {
		t.Fatalf("dial unix ctl.sock failed: %v", err)
	}
	_, _ = conn.Write([]byte("{\"op\":\"peers\"}\n"))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	_ = conn.Close()
	if err != nil {
		t.Fatalf("read unix ctl.sock response failed: %v", err)
	}
	var respPeers IPCResponse
	if err := json.Unmarshal(line, &respPeers); err != nil {
		t.Fatalf("invalid json from ctl.sock: %v (%q)", err, string(line))
	}
	if !respPeers.OK || len(respPeers.Peers) != 1 || respPeers.Peers[0].Platform != "Android" {
		t.Fatalf("unexpected peers response: %+v", respPeers)
	}

	for i := 0; i < 2; i++ {
		resp := srv.dispatch(IPCRequest{Op: "send_text", Peer: "android", Text: "重复推送正文 #英语口语"})
		if !resp.OK || resp.PeerAlias != "V2454DA" {
			t.Fatalf("send_text #%d failed: %+v", i, resp)
		}
	}
	if len(gotTexts) != 2 || !gotTexts[0].Quiet || gotTexts[0].Text != "重复推送正文 #英语口语" {
		t.Fatalf("expected 2 quiet ACKed clipboard deliveries, got %+v", gotTexts)
	}

	img1 := filepath.Join(dirA, "01.jpg")
	img2 := filepath.Join(dirA, "02.jpg")
	_ = os.WriteFile(img1, []byte{0xff, 0xd8, 0xff, 0xe0, 1}, 0o644)
	_ = os.WriteFile(img2, []byte{0xff, 0xd8, 0xff, 0xe0, 2}, 0o644)
	start := time.Now()
	respPhotos := srv.dispatch(IPCRequest{Op: "send_photos", Peer: "android", Paths: []string{img1, img2}})
	if !respPhotos.OK || len(respPhotos.Saved) != 2 || respPhotos.Saved[0] != "content://media/external/images/media/02.jpg" {
		t.Fatalf("unexpected send_photos response: %+v", respPhotos)
	}
	if elapsed := time.Since(start); elapsed > 900*time.Millisecond {
		t.Fatalf("expected instant v2 MediaBatch gallery insertion without legacy 1.1s sleep, got %v", elapsed)
	}
	if len(gotGallery) != 2 || gotGallery[0] != "02.jpg" || gotGallery[1] != "01.jpg" {
		t.Fatalf("expected reversed gallery insertion [02.jpg, 01.jpg], got %v", gotGallery)
	}
}
