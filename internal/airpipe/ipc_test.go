//go:build !js

package airpipe

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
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

	var (
		mu          sync.Mutex
		gotTexts    []ClipTextRequest
		gotGallery  []string
		gotFiles    []ReceivedFile
		gotClipPNGs [][]byte
		pairedOnA   bool
	)

	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return "Mac-Ctl" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "dl") },
		DisableRadar: true,
		OnPeerPaired: func(PeerInfo) {
			mu.Lock()
			pairedOnA = true
			mu.Unlock()
		},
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
		TrustsPeer:   func(NodeID) bool { return false },
		OnTransferOffer: func(_ PeerInfo, _ TransferOfferPayload, reply func(accept, trust bool, reason string)) {
			reply(true, true, "")
		},
		OnClipTextReq: func(_ PeerInfo, req ClipTextRequest) {
			mu.Lock()
			gotTexts = append(gotTexts, req)
			mu.Unlock()
			if req.Ack != nil {
				req.Ack(nil)
			}
		},
		OnClipImage: func(_ PeerInfo, pngBytes []byte) {
			mu.Lock()
			gotClipPNGs = append(gotClipPNGs, slices.Clone(pngBytes))
			mu.Unlock()
		},
		OnFileReceived: func(_ PeerInfo, rf ReceivedFile) {
			mu.Lock()
			if rf.Gallery {
				gotGallery = append(gotGallery, rf.Name)
			} else {
				gotFiles = append(gotFiles, rf)
			}
			mu.Unlock()
			if rf.Gallery && rf.Ack != nil {
				rf.Ack("content://media/external/images/media/"+rf.Name, nil)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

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

	// 1. Connect via IPC "connect" op and verify "status" + "peers" enrichments (linkKind).
	respConn := srv.dispatch(IPCRequest{
		Op:     "connect",
		Addr:   net.JoinHostPort("127.0.0.1", strconvItoa(busB.Port())),
		WaitMs: 3000,
	})
	if !respConn.OK || respConn.PeerAlias != "V2454DA" || len(respConn.Peers) != 1 {
		t.Fatalf("connect via IPC failed: %+v", respConn)
	}
	if respConn.Peers[0].LinkKind == "" {
		t.Fatalf("expected linkKind populated on IPCPeer, got %+v", respConn.Peers[0])
	}

	respStatus := srv.dispatch(IPCRequest{Op: "status"})
	if !respStatus.OK || respStatus.Status == nil || respStatus.Status.Alias != "Mac-Ctl" || respStatus.Status.ConnectedPeers != 1 {
		t.Fatalf("unexpected status response: %+v", respStatus)
	}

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

	// 2. Pair via IPC "pair" op.
	respPair := srv.dispatch(IPCRequest{Op: "pair", Peer: "android", WaitMs: 3000})
	if !respPair.OK || respPair.Trusted == nil || !*respPair.Trusted {
		t.Fatalf("pair via IPC failed: %+v", respPair)
	}
	mu.Lock()
	wasPaired := pairedOnA
	mu.Unlock()
	if !wasPaired {
		t.Fatal("expected OnPeerPaired triggered after IPC pair")
	}

	// 3. Quiet ACKed clipboard text.
	for i := 0; i < 2; i++ {
		resp := srv.dispatch(IPCRequest{Op: "send_text", Peer: "android", Text: "重复推送正文 #英语口语"})
		if !resp.OK || resp.PeerAlias != "V2454DA" {
			t.Fatalf("send_text #%d failed: %+v", i, resp)
		}
	}
	mu.Lock()
	if len(gotTexts) != 2 || !gotTexts[0].Quiet || gotTexts[0].Text != "重复推送正文 #英语口语" {
		t.Fatalf("expected 2 quiet ACKed clipboard deliveries, got %+v", gotTexts)
	}
	mu.Unlock()

	// 4. Clipboard image push (JPEG transcoded to PNG + inline base64 PNG).
	jpgPath := filepath.Join(dirA, "shot.jpg")
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 255, G: 60, B: 0, A: 255})
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jpgPath, jpgBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	respImg := srv.dispatch(IPCRequest{Op: "send_clip_image", Peer: "android", Paths: []string{jpgPath}})
	if !respImg.OK {
		t.Fatalf("send_clip_image from JPEG failed: %+v", respImg)
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	respImgB64 := srv.dispatch(IPCRequest{
		Op:          "send_clip_image",
		Peer:        "android",
		ImageBase64: base64.StdEncoding.EncodeToString(pngBuf.Bytes()),
	})
	if !respImgB64.OK {
		t.Fatalf("send_clip_image from base64 failed: %+v", respImgB64)
	}
	mu.Lock()
	if len(gotClipPNGs) != 2 {
		t.Fatalf("expected 2 clipboard PNGs delivered, got %d", len(gotClipPNGs))
	}
	if _, decErr := png.Decode(bytes.NewReader(gotClipPNGs[0])); decErr != nil {
		t.Fatalf("transcoded clipboard image is not valid PNG: %v", decErr)
	}
	mu.Unlock()

	// 5. Ordered gallery photos including Live Photo still+video pairs keep [still, video] together on reverse.
	liveDir := filepath.Join(dirA, "live")
	_ = os.MkdirAll(liveDir, 0o755)
	p1Still := filepath.Join(liveDir, "01.jpg")
	p1Video := filepath.Join(liveDir, "01.mov")
	p2Still := filepath.Join(liveDir, "02.jpg")
	p2Video := filepath.Join(liveDir, "02.mov")
	_ = os.WriteFile(p1Still, []byte{0xff, 0xd8, 0xff, 0xe0, 1}, 0o644)
	_ = os.WriteFile(p1Video, []byte("mov1"), 0o644)
	_ = os.WriteFile(p2Still, []byte{0xff, 0xd8, 0xff, 0xe0, 2}, 0o644)
	_ = os.WriteFile(p2Video, []byte("mov2"), 0o644)

	start := time.Now()
	respPhotos := srv.dispatch(IPCRequest{
		Op:    "send_photos",
		Peer:  "android",
		Paths: []string{p1Still, p1Video, p2Still, p2Video},
	})
	if !respPhotos.OK || len(respPhotos.Saved) != 4 {
		t.Fatalf("unexpected send_photos response: %+v", respPhotos)
	}
	if elapsed := time.Since(start); elapsed > 900*time.Millisecond {
		t.Fatalf("expected instant MediaBatch gallery insertion without legacy 1.1s sleep, got %v", elapsed)
	}
	wantOrder := []string{"02.jpg", "02.mov", "01.jpg", "01.mov"}
	mu.Lock()
	if !slices.Equal(gotGallery, wantOrder) {
		t.Fatalf("expected Live Photo unit-reversed order %v, got %v", wantOrder, gotGallery)
	}
	mu.Unlock()

	// 6. Recursive folder + clipboard file flag in send_files (traverses .app bundle, skips .DS_Store and .git).
	projDir := filepath.Join(dirA, "proj")
	_ = os.MkdirAll(filepath.Join(projDir, "sub"), 0o755)
	_ = os.MkdirAll(filepath.Join(projDir, "Demo.app", "Contents"), 0o755)
	_ = os.MkdirAll(filepath.Join(projDir, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(projDir, ".DS_Store"), []byte("junk"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, "._note.txt"), []byte("appledouble"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, ".git", "config"), []byte("git"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, "sub", "note.txt"), []byte("hello folder"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, "Demo.app", "Contents", "Info.plist"), []byte("<plist/>"), 0o644)

	respFolder := srv.dispatch(IPCRequest{
		Op:        "send_files",
		Peer:      "android",
		Paths:     []string{projDir},
		Clipboard: true,
	})
	if !respFolder.OK || len(respFolder.Saved) != 2 {
		t.Fatalf("recursive folder send_files failed: %+v", respFolder)
	}
	mu.Lock()
	var rels []string
	allClip := len(gotFiles) == 2
	for _, rf := range gotFiles {
		rels = append(rels, filepath.ToSlash(rf.Relative))
		if !rf.Clipboard {
			allClip = false
		}
	}
	mu.Unlock()
	slices.Sort(rels)
	wantRels := []string{"proj/Demo.app/Contents/Info.plist", "proj/sub/note.txt"}
	if !slices.Equal(rels, wantRels) || !allClip {
		t.Fatalf("unexpected folder delivery rels=%v allClip=%v", rels, allClip)
	}
}

func strconvItoa(n int) string {
	var buf [20]byte
	i := len(buf)
	if n == 0 {
		return "0"
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
