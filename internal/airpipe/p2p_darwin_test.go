//go:build darwin

package airpipe

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/apple"
)

func TestAppleNetworkFrameworkP2PBridgeStreamEndToEnd(t *testing.T) {
	if !initAppleNetworkFramework() {
		t.Fatal("Network.framework initialization failed on Darwin")
	}

	dirA, dirB := t.TempDir(), t.TempDir()
	idA, err := LoadIdentity(filepath.Join(dirA, "id"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := LoadIdentity(filepath.Join(dirB, "id"))
	if err != nil {
		t.Fatal(err)
	}

	recvB := filepath.Join(dirB, "recv")
	busA, err := StartBus(BusConfig{
		Identity:     idA,
		Alias:        func() string { return "iPhone-AWDL" },
		Platform:     "iOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return filepath.Join(dirA, "recv") },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busA.Stop()

	busB, err := StartBus(BusConfig{
		Identity:     idB,
		Alias:        func() string { return "Mac-AWDL" },
		Platform:     "macOS",
		Addr:         "127.0.0.1:0",
		ReceiveDir:   func() string { return recvB },
		DisableRadar: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer busB.Stop()

	// Spin up an isolated Network.framework listener with include_peer_to_peer=true on busB
	// and connect to its Bonjour endpoint via nw_connection_t -> nwConn -> TLS 1.3 -> AirPipe v3!
	queueB := nwQueueCreate("work.onecat.airsend.test.ln", 0)
	queueA := nwQueueCreate("work.onecat.airsend.test.cli", 0)
	if queueA == 0 || queueB == 0 {
		t.Fatal("dispatch_queue_create returned 0")
	}

	const testBonjourType = "_airpipe-nwtest._tcp"
	svcName := "ap3test-" + RandomHex(6)
	paramsLn := newP2PTCPParameters()
	ln := nwListenerCreate(paramsLn)
	nwRelease(paramsLn)
	if ln == 0 {
		t.Fatal("nw_listener_create returned 0")
	}
	adv := nwAdvertiseCreateBonjour(svcName, testBonjourType, "local.")
	nwListenerSetAdvertiseDescriptor(ln, adv)
	nwRelease(adv)
	nwListenerSetQueue(ln, queueB)

	readyLn := make(chan struct{}, 1)
	newConnBlk := apple.NewBlock(func(_ objc.Block, conn uintptr) {
		if conn == 0 {
			return
		}
		nwRetain(conn)
		go func() {
			nc, err := startAndAwaitNWConn(conn, queueB, 4*time.Second)
			if err == nil {
				busB.admitExternalConn(nc, false, "")
			}
		}()
	})
	var stateBlk objc.Block
	stateBlk = apple.NewBlock(func(_ objc.Block, state int32, _ uintptr) {
		if state == 2 { // nw_listener_state_ready
			select {
			case readyLn <- struct{}{}:
			default:
			}
		} else if state == nwListenerStateCancelled {
			newConnBlk.Release()
			stateBlk.Release()
			nwRelease(ln)
		}
	})
	nwListenerSetNewConnHandler(ln, newConnBlk)
	nwListenerSetStateHandler(ln, stateBlk)
	nwListenerStart(ln)
	defer nwListenerCancel(ln)

	select {
	case <-readyLn:
	case <-time.After(3 * time.Second):
		t.Fatal("nw_listener failed to become ready")
	}

	// Connect via Bonjour service endpoint through Network.framework
	var epCreate func(name, typ, domain string) uintptr
	nwLib, _ := purego.Dlopen("/System/Library/Frameworks/Network.framework/Network", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	sym, err := purego.Dlsym(nwLib, "nw_endpoint_create_bonjour_service")
	if err != nil || sym == 0 {
		t.Fatal("missing nw_endpoint_create_bonjour_service")
	}
	purego.RegisterFunc(&epCreate, sym)

	ep := epCreate(svcName, testBonjourType, "local.")
	if ep == 0 {
		t.Fatal("nw_endpoint_create_bonjour_service returned 0")
	}
	paramsCli := newP2PTCPParameters()
	rawCli := nwConnectionCreate(ep, paramsCli)
	nwRelease(paramsCli)
	nwRelease(ep)

	ncCli, err := startAndAwaitNWConn(rawCli, queueA, 5*time.Second)
	if err != nil {
		t.Fatalf("outbound nwConn failed to connect: %v", err)
	}
	go busA.admitExternalConn(ncCli, true, svcName)

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) && (busA.PeerCount() == 0 || busB.PeerCount() == 0) {
		time.Sleep(10 * time.Millisecond)
	}
	if busA.PeerCount() != 1 || busB.PeerCount() != 1 {
		t.Fatalf("expected mutual TLS 1.3 handshake over Network.framework nwConn, peers A=%d B=%d", busA.PeerCount(), busB.PeerCount())
	}

	// Stream a 10 MiB video over the live Network.framework + TLS 1.3 tunnel and verify SHA-256 integrity
	payload := bytes.Repeat([]byte("AWDL-DIRECT-4K-VIDEO-STREAM-32B!"), (10<<20)/32)
	wantSHA := sha256.Sum256(payload)
	ch := make(chan OutgoingFile, 1)
	ch <- OutgoingFile{
		Name: "AWDL_4K.mov",
		Size: int64(len(payload)),
		MIME: "video/quicktime",
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil },
	}
	close(ch)

	if err := busA.SendFileChannel(context.Background(), busB.NodeID(), ch, nil); err != nil {
		t.Fatalf("SendFileChannel over nwConn failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(recvB, "AWDL_4K.mov"))
	if err != nil || sha256.Sum256(got) != wantSHA {
		t.Fatalf("received video over nwConn mismatch: err=%v len=%d", err, len(got))
	}
}
