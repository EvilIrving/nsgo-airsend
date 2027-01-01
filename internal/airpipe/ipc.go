//go:build !js

package airpipe

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

type ipcEndpointMeta struct {
	Network string `json:"network"`
	Addr    string `json:"addr"`
	Token   string `json:"token,omitempty"`
}

type IPCServer struct {
	path         string
	endpointFile string
	token        string
	requireToken bool
	ln           net.Listener
	bus          *Bus

	hooksMu sync.RWMutex
	hooks   IPCHooks
}

// StartIPCServer exposes a local-only control endpoint (`0600` Unix domain socket on macOS/Linux,
// falling back to a `127.0.0.1:0` loopback socket protected by a 256-bit `0600` secret token on Windows)
// and writes `<DataDir>/ctl.endpoint.json` (`0600`) so `airsend-ctl` works identically across macOS, Linux, and Windows.
func (b *Bus) StartIPCServer(sockPath string) (*IPCServer, error) {
	if sockPath == "" {
		return nil, errors.New("airpipe: empty ipc socket path")
	}
	baseDir := filepath.Dir(sockPath)
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return nil, err
	}
	endpointFile := filepath.Join(baseDir, "ctl.endpoint.json")
	token := RandomHex(32)

	var (
		ln           net.Listener
		err          error
		netKind      string
		addr         string
		requireToken bool
	)
	if runtime.GOOS != "windows" {
		_ = os.Remove(sockPath)
		ln, err = net.Listen("unix", sockPath)
		if err == nil {
			_ = os.Chmod(sockPath, 0o600)
			netKind = "unix"
			addr = sockPath
		}
	}
	if ln == nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("airpipe: listen ipc endpoint: %w", err)
		}
		netKind = "tcp"
		addr = ln.Addr().String()
		requireToken = true
	}

	metaBytes, _ := json.Marshal(ipcEndpointMeta{
		Network: netKind,
		Addr:    addr,
		Token:   token,
	})
	_ = os.WriteFile(endpointFile, metaBytes, 0o600)
	_ = os.Chmod(endpointFile, 0o600)

	s := &IPCServer{
		path:         sockPath,
		endpointFile: endpointFile,
		token:        token,
		requireToken: requireToken,
		ln:           ln,
		bus:          b,
	}
	go s.serve()
	return s, nil
}

func (s *IPCServer) SetHooks(h IPCHooks) {
	if s == nil {
		return
	}
	s.hooksMu.Lock()
	s.hooks = h
	s.hooksMu.Unlock()
}

func (s *IPCServer) getHooks() IPCHooks {
	if s == nil {
		return IPCHooks{}
	}
	s.hooksMu.RLock()
	h := s.hooks
	s.hooksMu.RUnlock()
	return h
}

func (s *IPCServer) Path() string { return s.path }

func (s *IPCServer) Close() {
	if s == nil {
		return
	}
	_ = s.ln.Close()
	_ = os.Remove(s.path)
	if s.endpointFile != "" {
		_ = os.Remove(s.endpointFile)
	}
}

func (s *IPCServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *IPCServer) handleConn(conn net.Conn) {
	defer conn.Close()

	reader := bufio.NewReaderSize(conn, 1<<20)
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	line, err := reader.ReadBytes('\n')
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil && !errors.Is(err, io.EOF) {
		s.writeResp(conn, IPCResponse{Error: err.Error()})
		return
	}
	var req IPCRequest
	if err := json.Unmarshal(line, &req); err != nil {
		s.writeResp(conn, IPCResponse{Error: "invalid json request: " + err.Error()})
		return
	}
	if s.requireToken || req.Token != "" {
		if subtle.ConstantTimeCompare([]byte(req.Token), []byte(s.token)) != 1 {
			s.writeResp(conn, IPCResponse{Error: "unauthorized ipc token"})
			return
		}
	}
	start := time.Now()
	resp := s.dispatch(req)
	resp.ElapsedMs = float64(time.Since(start).Microseconds()) / 1000.0
	_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	s.writeResp(conn, resp)
}

func (s *IPCServer) writeResp(conn net.Conn, resp IPCResponse) {
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}
	b = append(b, '\n')
	_, _ = conn.Write(b)
}

func (s *IPCServer) snapshotPeers() []IPCPeer {
	list := s.bus.Peers()
	out := make([]IPCPeer, 0, len(list))
	for _, p := range list {
		out = append(out, s.toIPCPeer(p))
	}
	return out
}

func (s *IPCServer) peerEndpoints(id NodeID) []string {
	s.bus.mu.Lock()
	sess := s.bus.sessions[id]
	s.bus.mu.Unlock()
	if sess == nil {
		return nil
	}
	return sess.peerEndpoints()
}

func (s *IPCServer) toIPCPeer(p PeerInfo) IPCPeer {
	return IPCPeer{
		ID:         p.ID.Hex(),
		Alias:      p.Alias,
		Model:      p.Model,
		Platform:   p.Platform,
		IP:         p.IP,
		Port:       p.ListenPort,
		LinkKind:   PeerLinkKind(p),
		Endpoints:  s.peerEndpoints(p.ID),
		RTTMs:      float64(p.RTT.Microseconds()) / 1000.0,
		Trusted:    s.bus.IsPeerTrusted(p),
		TrustsMe:   p.TrustsMe,
		AutoAccept: p.AutoAccept,
	}
}

func (s *IPCServer) snapshotSleeping() []IPCSleepingPeer {
	hooks := s.getHooks()
	if hooks.SleepingPeers == nil {
		return nil
	}
	return hooks.SleepingPeers()
}

func (s *IPCServer) waitForPeers(waitMs int, peerQuery string, matchHost string, matchPort int) *PeerInfo {
	if waitMs <= 0 {
		return nil
	}
	d := time.Duration(waitMs) * time.Millisecond
	if d > 2*time.Minute {
		d = 2 * time.Minute
	}
	deadline := time.Now().Add(d)
	for {
		if matchHost != "" {
			for _, p := range s.bus.Peers() {
				if peerMatchesEndpoint(p, s.peerEndpoints(p.ID), matchHost, matchPort) {
					cp := p
					return &cp
				}
			}
		} else if strings.TrimSpace(peerQuery) != "" {
			if p, err := s.resolvePeer(peerQuery); err == nil {
				return &p
			}
		} else if list := s.eligiblePeers(); len(list) > 0 {
			cp := list[0]
			return &cp
		}
		if time.Now().After(deadline) {
			return nil
		}
		select {
		case <-s.bus.ctx.Done():
			return nil
		case <-time.After(40 * time.Millisecond):
		}
	}
}

func peerMatchesEndpoint(p PeerInfo, endpoints []string, host string, port int) bool {
	cleanWant := strings.Trim(host, "[]")
	if i := strings.IndexByte(cleanWant, '%'); i >= 0 {
		cleanWant = cleanWant[:i]
	}
	cleanObs := p.IP
	if i := strings.IndexByte(cleanObs, '%'); i >= 0 {
		cleanObs = cleanObs[:i]
	}
	if strings.EqualFold(cleanObs, cleanWant) && (port <= 0 || p.ListenPort == 0 || p.ListenPort == port) {
		return true
	}
	if strings.EqualFold(cleanWant, "localhost") && net.ParseIP(cleanObs) != nil && net.ParseIP(cleanObs).IsLoopback() {
		if port <= 0 || p.ListenPort == port {
			return true
		}
	}
	wantFull := net.JoinHostPort(host, strconv.Itoa(port))
	for _, ep := range endpoints {
		if strings.EqualFold(ep, wantFull) {
			return true
		}
	}
	return false
}

func (s *IPCServer) defaultStatus() IPCStatus {
	ips := LANAddresses()
	for _, ov := range OverlayAddresses() {
		if !slices.Contains(ips, ov) {
			ips = append(ips, ov)
		}
	}
	recvDir := ""
	if s.bus.cfg.ReceiveDir != nil {
		recvDir = s.bus.cfg.ReceiveDir()
	}
	autoAccept := true
	if s.bus.cfg.AutoAccept != nil {
		autoAccept = s.bus.cfg.AutoAccept()
	}
	reqTrust := false
	if s.bus.cfg.RequireExplicitTrust != nil {
		reqTrust = s.bus.cfg.RequireExplicitTrust()
	}
	return IPCStatus{
		NodeID:         s.bus.NodeID().Hex(),
		Alias:          s.bus.alias(),
		Platform:       s.bus.cfg.Platform,
		Model:          s.bus.cfg.Model,
		Port:           s.bus.Port(),
		Addresses:      ips,
		ReceiveDir:     recvDir,
		AutoAccept:     autoAccept,
		RequireTrust:   reqTrust,
		ConnectedPeers: s.bus.PeerCount(),
	}
}

func (s *IPCServer) dispatch(req IPCRequest) IPCResponse {
	hooks := s.getHooks()

	switch req.Op {
	case "status":
		var st IPCStatus
		if hooks.Status != nil {
			st = hooks.Status()
		} else {
			st = s.defaultStatus()
		}
		peers := s.snapshotPeers()
		st.ConnectedPeers = len(peers)
		return IPCResponse{
			OK:       true,
			Status:   &st,
			Peers:    peers,
			Sleeping: s.snapshotSleeping(),
		}

	case "peers":
		if req.WaitMs > 0 {
			hasMatch := false
			if strings.TrimSpace(req.Peer) != "" {
				_, err := s.resolvePeer(req.Peer)
				hasMatch = err == nil
			} else {
				hasMatch = len(s.eligiblePeers()) > 0
			}
			if !hasMatch {
				s.bus.RoamNow()
				s.waitForPeers(req.WaitMs, req.Peer, "", 0)
			}
		}
		return IPCResponse{
			OK:       true,
			Peers:    s.snapshotPeers(),
			Sleeping: s.snapshotSleeping(),
		}

	case "roam":
		s.bus.RoamNow()
		if req.WaitMs > 0 {
			s.waitForPeers(req.WaitMs, req.Peer, "", 0)
		}
		return IPCResponse{
			OK:       true,
			Peers:    s.snapshotPeers(),
			Sleeping: s.snapshotSleeping(),
		}

	case "connect":
		host, port, ok := ParseEndpoint(req.Addr)
		if !ok {
			return IPCResponse{Error: fmt.Sprintf("invalid endpoint address %q (expected host or host:port)", req.Addr)}
		}
		ep := net.JoinHostPort(host, strconv.Itoa(port))
		if hooks.RememberEndpoint != nil {
			hooks.RememberEndpoint(ep)
		}
		s.bus.ConnectEndpoint(host, port)
		waitMs := req.WaitMs
		if waitMs < 0 {
			waitMs = 0
		}
		matched := s.waitForPeers(waitMs, req.Peer, host, port)
		resp := IPCResponse{
			OK:       true,
			Peers:    s.snapshotPeers(),
			Sleeping: s.snapshotSleeping(),
		}
		if matched != nil {
			resp.PeerID = matched.ID.Hex()
			resp.PeerAlias = matched.Alias
		}
		return resp

	case "pair":
		peer, err := s.resolveAnyOnlinePeer(req.Peer)
		if err != nil {
			return IPCResponse{Error: err.Error()}
		}
		if s.bus.IsPeerTrusted(peer) && peer.TrustsMe {
			tr := true
			return IPCResponse{OK: true, PeerID: peer.ID.Hex(), PeerAlias: peer.Alias, Trusted: &tr}
		}
		waitSec := 65 * time.Second
		if req.WaitMs > 0 {
			waitSec = time.Duration(req.WaitMs) * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(s.bus.ctx, waitSec)
		defer cancel()
		if err := s.bus.RequestPair(ctx, peer.ID); err != nil {
			return IPCResponse{Error: err.Error(), PeerID: peer.ID.Hex(), PeerAlias: peer.Alias}
		}
		tr := true
		return IPCResponse{OK: true, PeerID: peer.ID.Hex(), PeerAlias: peer.Alias, Trusted: &tr}

	case "untrust":
		if strings.TrimSpace(req.Peer) == "" {
			return IPCResponse{Error: "peer is required for untrust"}
		}
		if hooks.UntrustPeer == nil {
			return IPCResponse{Error: "trust management unavailable in standalone bus mode"}
		}
		peerID, alias, err := hooks.UntrustPeer(req.Peer)
		if err != nil {
			return IPCResponse{Error: err.Error()}
		}
		tr := false
		return IPCResponse{OK: true, PeerID: peerID, PeerAlias: alias, Trusted: &tr}

	case "send_text":
		if req.Text == "" {
			return IPCResponse{Error: "empty text"}
		}
		peer, err := s.resolvePeer(req.Peer)
		if err != nil {
			if req.Queue && hooks.EnqueueOutboxText != nil {
				if peerID, alias, obID, qerr := hooks.EnqueueOutboxText(req.Peer, req.Text); qerr == nil {
					return IPCResponse{OK: true, Queued: true, OutboxID: obID, PeerID: peerID, PeerAlias: alias}
				}
			}
			return IPCResponse{Error: err.Error()}
		}
		quiet := true
		if req.Quiet != nil {
			quiet = *req.Quiet
		}
		timeout := 12 * time.Second
		if !peer.TrustsMe {
			timeout = 65 * time.Second
		}
		ctx, cancel := context.WithTimeout(s.bus.ctx, timeout)
		defer cancel()
		if err := s.bus.PushClipTextWait(ctx, peer.ID, req.Text, quiet); err != nil {
			return IPCResponse{Error: err.Error(), PeerID: peer.ID.Hex(), PeerAlias: peer.Alias}
		}
		return IPCResponse{OK: true, PeerID: peer.ID.Hex(), PeerAlias: peer.Alias}

	case "send_clip_image":
		pngBytes, err := loadIPCImageAsPNG(req.Paths, req.ImageBase64)
		if err != nil {
			return IPCResponse{Error: err.Error()}
		}
		peer, err := s.resolvePeer(req.Peer)
		if err != nil {
			return IPCResponse{Error: err.Error()}
		}
		timeout := 35 * time.Second
		if !peer.TrustsMe {
			timeout = 75 * time.Second
		}
		ctx, cancel := context.WithTimeout(s.bus.ctx, timeout)
		defer cancel()
		if err := s.bus.PushClipImage(ctx, peer.ID, pngBytes, false); err != nil {
			return IPCResponse{Error: err.Error(), PeerID: peer.ID.Hex(), PeerAlias: peer.Alias}
		}
		return IPCResponse{OK: true, PeerID: peer.ID.Hex(), PeerAlias: peer.Alias}

	case "send_files", "send_photos":
		if len(req.Paths) == 0 {
			return IPCResponse{Error: "no file paths provided"}
		}
		gallery := req.Op == "send_photos"
		quiet := true
		if req.Quiet != nil {
			quiet = *req.Quiet
		}
		rev := true
		if req.Reverse != nil {
			rev = *req.Reverse
		}
		var (
			files      []OutgoingFile
			localPaths []string
			buildErr   error
		)
		if gallery {
			files, localPaths, buildErr = collectGalleryOutgoingFiles(req.Paths, rev, quiet)
		} else {
			files, localPaths, buildErr = collectGeneralOutgoingFiles(req.Paths, req.Clipboard, quiet)
		}
		if buildErr != nil {
			return IPCResponse{Error: buildErr.Error()}
		}
		peer, err := s.resolvePeer(req.Peer)
		if err != nil {
			if !gallery && req.Queue && hooks.EnqueueOutboxFiles != nil {
				if peerID, alias, obID, qerr := hooks.EnqueueOutboxFiles(req.Peer, files, localPaths); qerr == nil {
					return IPCResponse{OK: true, Queued: true, OutboxID: obID, PeerID: peerID, PeerAlias: alias}
				}
			}
			return IPCResponse{Error: err.Error()}
		}
		timeout := transferBudgetForFiles(files)
		ctx, cancel := context.WithTimeout(s.bus.ctx, timeout)
		defer cancel()
		saved, err := s.bus.SendFilesAck(ctx, peer.ID, files, nil)
		if err != nil {
			return IPCResponse{Error: err.Error(), PeerID: peer.ID.Hex(), PeerAlias: peer.Alias, Saved: saved}
		}
		return IPCResponse{OK: true, PeerID: peer.ID.Hex(), PeerAlias: peer.Alias, Saved: saved}

	case "feed":
		if hooks.ListFeed == nil {
			return IPCResponse{OK: true, Feed: []IPCFeedItem{}}
		}
		items := filterIPCFeed(hooks.ListFeed(), req.Direction, req.Kind, req.Peer, req.Limit)
		return IPCResponse{OK: true, Feed: items}

	case "outbox":
		if strings.TrimSpace(req.CancelID) != "" {
			if hooks.CancelOutbox == nil {
				return IPCResponse{Error: "outbox unavailable in standalone bus mode"}
			}
			removed, err := hooks.CancelOutbox(strings.TrimSpace(req.CancelID))
			if err != nil {
				return IPCResponse{Error: err.Error()}
			}
			var rest []IPCOutboxItem
			if hooks.ListOutbox != nil {
				rest = hooks.ListOutbox()
			}
			return IPCResponse{OK: true, Removed: removed, Outbox: rest}
		}
		if hooks.ListOutbox == nil {
			return IPCResponse{OK: true, Outbox: []IPCOutboxItem{}}
		}
		return IPCResponse{OK: true, Outbox: hooks.ListOutbox()}

	case "publish":
		if req.Draft == nil {
			return IPCResponse{Error: "missing draft"}
		}
		peer, err := s.resolvePeer(req.Peer)
		if err != nil {
			return IPCResponse{Error: err.Error()}
		}
		files, err := outgoingFiles(req.Paths)
		if err != nil {
			return IPCResponse{Error: err.Error()}
		}
		ctx, cancel := context.WithTimeout(s.bus.ctx, transferBudgetForFiles(files))
		defer cancel()
		ack, err := s.bus.SendPublish(ctx, peer.ID, *req.Draft, files)
		resp := IPCResponse{PeerID: peer.ID.Hex(), PeerAlias: peer.Alias, Publish: &ack}
		if err != nil {
			resp.Error = err.Error()
			return resp
		}
		resp.OK = true
		return resp

	default:
		return IPCResponse{Error: "unknown op: " + req.Op}
	}
}

func filterIPCFeed(all []IPCFeedItem, direction, kind, peerQuery string, limit int) []IPCFeedItem {
	dirFilter := strings.ToLower(strings.TrimSpace(direction))
	kindFilter := strings.ToLower(strings.TrimSpace(kind))
	peerFilter := strings.ToLower(strings.TrimSpace(peerQuery))
	if limit <= 0 || limit > 100 {
		limit = len(all)
	}
	out := make([]IPCFeedItem, 0, min(len(all), max(limit, 1)))
	for _, it := range all {
		if dirFilter != "" && strings.ToLower(it.Direction) != dirFilter {
			continue
		}
		if kindFilter != "" && strings.ToLower(it.Kind) != kindFilter {
			continue
		}
		if peerFilter != "" && !strings.Contains(strings.ToLower(it.PeerAlias), peerFilter) {
			continue
		}
		out = append(out, it)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func loadIPCImageAsPNG(paths []string, b64 string) ([]byte, error) {
	var raw []byte
	var err error
	switch {
	case strings.TrimSpace(b64) != "":
		raw, err = base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil {
			return nil, fmt.Errorf("invalid imageBase64: %w", err)
		}
	case len(paths) == 1:
		raw, err = os.ReadFile(paths[0])
		if err != nil {
			return nil, fmt.Errorf("read image %s: %w", paths[0], err)
		}
	case len(paths) == 0:
		return nil, errors.New("no image path or imageBase64 provided")
	default:
		return nil, errors.New("send_clip_image accepts a single image")
	}
	if len(raw) == 0 {
		return nil, errors.New("empty image data")
	}
	if len(raw) > len(pngSignature) && bytes.Equal(raw[:len(pngSignature)], pngSignature) {
		return raw, nil
	}
	img, _, decErr := image.Decode(bytes.NewReader(raw))
	if decErr != nil {
		return nil, fmt.Errorf("unsupported clipboard image format (expected PNG, JPEG, or GIF): %w", decErr)
	}
	var buf bytes.Buffer
	if encErr := png.Encode(&buf, img); encErr != nil {
		return nil, fmt.Errorf("encode clipboard png: %w", encErr)
	}
	return buf.Bytes(), nil
}

func shouldSkipIPCWalkEntry(d fs.DirEntry) (skip bool, skipDir bool) {
	if d == nil {
		return true, false
	}
	name := d.Name()
	lower := strings.ToLower(name)
	switch lower {
	case ".ds_store", "thumbs.db", "desktop.ini":
		return true, false
	}
	if strings.HasPrefix(name, "._") {
		return true, false
	}
	if d.IsDir() {
		switch lower {
		case ".git", ".svn", ".hg":
			return true, true
		}
	}
	return false, false
}

func collectGeneralOutgoingFiles(paths []string, asClipboard, quiet bool) ([]OutgoingFile, []string, error) {
	var files []OutgoingFile
	var localPaths []string

	for _, rawPath := range paths {
		st, err := os.Stat(rawPath)
		if err != nil {
			return nil, nil, fmt.Errorf("missing file or directory: %s", rawPath)
		}
		if st.IsDir() {
			cleanRoot := filepath.Clean(rawPath)
			rootBase := filepath.Base(cleanRoot)
			if rootBase == "." || rootBase == string(filepath.Separator) || rootBase == "" {
				rootBase = "Folder"
			}
			beforeCount := len(files)
			walkErr := filepath.WalkDir(cleanRoot, func(cur string, d fs.DirEntry, werr error) error {
				if werr != nil {
					return werr
				}
				skip, skipDir := shouldSkipIPCWalkEntry(d)
				if skipDir {
					return filepath.SkipDir
				}
				if skip || d.IsDir() {
					return nil
				}
				info, ierr := d.Info()
				if ierr != nil || !info.Mode().IsRegular() {
					return nil
				}
				rel, rerr := filepath.Rel(cleanRoot, cur)
				if rerr != nil {
					return nil
				}
				fp := cur
				slashName := rootBase + "/" + filepath.ToSlash(rel)
				localPaths = append(localPaths, fp)
				files = append(files, OutgoingFile{
					Name:      slashName,
					Size:      info.Size(),
					ModUnix:   info.ModTime().Unix(),
					MIME:      GuessMIME(slashName),
					Clipboard: asClipboard,
					Quiet:     quiet,
					Open:      func() (io.ReadCloser, error) { return os.Open(fp) },
				})
				return nil
			})
			if walkErr != nil {
				return nil, nil, fmt.Errorf("scan directory %s: %w", rawPath, walkErr)
			}
			if len(files) == beforeCount {
				return nil, nil, fmt.Errorf("directory contains no regular files: %s", rawPath)
			}
			continue
		}
		if !st.Mode().IsRegular() {
			return nil, nil, fmt.Errorf("non-regular file: %s", rawPath)
		}
		fp := rawPath
		name := filepath.Base(fp)
		localPaths = append(localPaths, fp)
		files = append(files, OutgoingFile{
			Name:      name,
			Size:      st.Size(),
			ModUnix:   st.ModTime().Unix(),
			MIME:      GuessMIME(name),
			Clipboard: asClipboard,
			Quiet:     quiet,
			Open:      func() (io.ReadCloser, error) { return os.Open(fp) },
		})
	}

	if !asClipboard {
		looseCount := 0
		for i := range files {
			if !strings.Contains(filepath.ToSlash(files[i].Name), "/") {
				looseCount++
			}
		}
		if looseCount >= 2 {
			bid := "b-" + RandomHex(6)
			for i := range files {
				if !strings.Contains(filepath.ToSlash(files[i].Name), "/") {
					files[i].BatchID = bid
					files[i].BatchTotal = looseCount
				}
			}
		}
	}
	return files, localPaths, nil
}

func isSupportedGalleryMediaPath(p string) (string, bool) {
	ext := filepath.Ext(p)
	mime := GuessMIME(p)
	if IsImageOrRAWExtension(ext) || IsVideoExtension(ext) || strings.HasPrefix(mime, "image/") || strings.HasPrefix(mime, "video/") {
		return mime, true
	}
	return mime, false
}

func collectGalleryOutgoingFiles(paths []string, reverse, quiet bool) ([]OutgoingFile, []string, error) {
	type diskMedia struct {
		absPath string
		name    string
		mime    string
		size    int64
		modUnix int64
	}
	var flat []diskMedia
	for _, rawPath := range paths {
		st, err := os.Stat(rawPath)
		if err != nil {
			return nil, nil, fmt.Errorf("missing file or directory: %s", rawPath)
		}
		if st.IsDir() {
			cleanRoot := filepath.Clean(rawPath)
			var dirEntries []string
			walkErr := filepath.WalkDir(cleanRoot, func(cur string, d fs.DirEntry, werr error) error {
				if werr != nil {
					return werr
				}
				skip, skipDir := shouldSkipIPCWalkEntry(d)
				if skipDir {
					return filepath.SkipDir
				}
				if skip || d.IsDir() {
					return nil
				}
				if _, ok := isSupportedGalleryMediaPath(cur); ok {
					dirEntries = append(dirEntries, cur)
				}
				return nil
			})
			if walkErr != nil {
				return nil, nil, fmt.Errorf("scan directory %s: %w", rawPath, walkErr)
			}
			sort.Strings(dirEntries)
			if len(dirEntries) == 0 {
				return nil, nil, fmt.Errorf("directory contains no images or videos: %s", rawPath)
			}
			for _, cur := range dirEntries {
				info, ierr := os.Stat(cur)
				if ierr != nil || !info.Mode().IsRegular() {
					continue
				}
				mime, _ := isSupportedGalleryMediaPath(cur)
				flat = append(flat, diskMedia{
					absPath: cur,
					name:    filepath.Base(cur),
					mime:    mime,
					size:    info.Size(),
					modUnix: info.ModTime().Unix(),
				})
			}
			continue
		}
		if !st.Mode().IsRegular() {
			return nil, nil, fmt.Errorf("missing or non-regular file: %s", rawPath)
		}
		mime, ok := isSupportedGalleryMediaPath(rawPath)
		if !ok {
			return nil, nil, fmt.Errorf("send_photos only supports images or videos (got %s for %s)", mime, filepath.Base(rawPath))
		}
		flat = append(flat, diskMedia{
			absPath: rawPath,
			name:    filepath.Base(rawPath),
			mime:    mime,
			size:    st.Size(),
			modUnix: st.ModTime().Unix(),
		})
	}

	// Group Live Photo pairs (still image + <=25 MiB companion video sharing directory & stem)
	// into atomic [still, video] units before reversing gallery insertion order.
	if reverse && len(flat) > 1 {
		type stemIndex struct {
			stillIdx []int
			videoIdx []int
		}
		byStem := make(map[string]*stemIndex, len(flat))
		for i, m := range flat {
			ext := filepath.Ext(m.absPath)
			stem := strings.TrimSuffix(filepath.Base(m.absPath), ext)
			key := strings.ToLower(filepath.Clean(filepath.Dir(m.absPath)) + "/" + stem)
			g := byStem[key]
			if g == nil {
				g = &stemIndex{}
				byStem[key] = g
			}
			if IsImageOrRAWExtension(ext) {
				g.stillIdx = append(g.stillIdx, i)
			} else if IsVideoExtension(ext) {
				g.videoIdx = append(g.videoIdx, i)
			}
		}
		videoCompanionOf := make(map[int]int)
		stillCompanionVideo := make(map[int]int)
		for _, g := range byStem {
			if len(g.stillIdx) == 1 && len(g.videoIdx) == 1 {
				sIdx, vIdx := g.stillIdx[0], g.videoIdx[0]
				if flat[vIdx].size > 0 && flat[vIdx].size <= 25<<20 {
					stillCompanionVideo[sIdx] = vIdx
					videoCompanionOf[vIdx] = sIdx
				}
			}
		}
		visited := make([]bool, len(flat))
		var units [][]diskMedia
		for i := range flat {
			if visited[i] {
				continue
			}
			if sIdx, isCompVid := videoCompanionOf[i]; isCompVid && !visited[sIdx] {
				visited[sIdx] = true
				visited[i] = true
				units = append(units, []diskMedia{flat[sIdx], flat[i]})
				continue
			}
			visited[i] = true
			if vIdx, hasVid := stillCompanionVideo[i]; hasVid && !visited[vIdx] {
				visited[vIdx] = true
				units = append(units, []diskMedia{flat[i], flat[vIdx]})
				continue
			}
			units = append(units, []diskMedia{flat[i]})
		}
		slices.Reverse(units)
		reordered := make([]diskMedia, 0, len(flat))
		for _, u := range units {
			reordered = append(reordered, u...)
		}
		flat = reordered
	}

	files := make([]OutgoingFile, 0, len(flat))
	localPaths := make([]string, 0, len(flat))
	for _, m := range flat {
		fp := m.absPath
		localPaths = append(localPaths, fp)
		files = append(files, OutgoingFile{
			Name:    m.name,
			Size:    m.size,
			ModUnix: m.modUnix,
			MIME:    m.mime,
			Gallery: true,
			Quiet:   quiet,
			Open:    func() (io.ReadCloser, error) { return os.Open(fp) },
		})
	}
	return files, localPaths, nil
}

// transferBudgetForFiles scales IPC timeout with total byte volume (assuming conservative >= 1.5 MiB/s
// worst-case hotspot speed plus per-file overhead and 65s untrusted-peer confirmation headroom).
func transferBudgetForFiles(files []OutgoingFile) time.Duration {
	var totalBytes int64
	for _, f := range files {
		if f.Size > 0 {
			totalBytes += f.Size
		}
	}
	const minBytesPerSec = 1536 << 10 // 1.5 MiB/s conservative floor
	byteSeconds := time.Duration(totalBytes/minBytesPerSec) * time.Second
	perFileHeadroom := min(time.Duration(len(files))*2*time.Second, 20*time.Minute)
	if len(files) <= 16 {
		perFileHeadroom = time.Duration(len(files)) * 10 * time.Second
	}
	budget := 70*time.Second + perFileHeadroom + byteSeconds
	if budget > 6*time.Hour {
		return 6 * time.Hour
	}
	return budget
}

func outgoingFiles(paths []string) ([]OutgoingFile, error) {
	files := make([]OutgoingFile, 0, len(paths))
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("missing or non-regular file: %s", p)
		}
		fp := p
		name := filepath.Base(fp)
		files = append(files, OutgoingFile{
			Name:    name,
			Size:    st.Size(),
			ModUnix: st.ModTime().Unix(),
			MIME:    GuessMIME(name),
			Quiet:   true,
			Open:    func() (io.ReadCloser, error) { return os.Open(fp) },
		})
	}
	return files, nil
}

func (s *IPCServer) eligiblePeers() []PeerInfo {
	all := s.bus.Peers()
	if s.bus.cfg.RequireExplicitTrust != nil && s.bus.cfg.RequireExplicitTrust() {
		out := make([]PeerInfo, 0, len(all))
		for _, p := range all {
			if s.bus.IsPeerTrusted(p) {
				out = append(out, p)
			}
		}
		return out
	}
	return all
}

func (s *IPCServer) resolveAnyOnlinePeer(query string) (PeerInfo, error) {
	return s.resolvePeerFromList(s.bus.Peers(), query, false)
}

func (s *IPCServer) resolvePeer(query string) (PeerInfo, error) {
	list := s.eligiblePeers()
	if len(list) == 0 {
		if len(s.bus.Peers()) > 0 {
			return PeerInfo{}, errors.New("no trusted peers connected (strict trust mode active)")
		}
		return PeerInfo{}, errors.New("no connected peers")
	}
	return s.resolvePeerFromList(list, query, true)
}

func (s *IPCServer) resolvePeerFromList(list []PeerInfo, query string, checkConfirm bool) (PeerInfo, error) {
	if len(list) == 0 {
		return PeerInfo{}, errors.New("no connected peers")
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		if checkConfirm && s.bus.cfg.RequireTargetConfirm != nil && s.bus.cfg.RequireTargetConfirm() {
			return PeerInfo{}, fmt.Errorf("target confirmation required; pass --peer (%s)", formatPeerNames(list))
		}
		var trusted []PeerInfo
		for _, p := range list {
			if s.bus.IsPeerTrusted(p) {
				trusted = append(trusted, p)
			}
		}
		if len(trusted) == 1 {
			return trusted[0], nil
		}
		if len(list) == 1 {
			return list[0], nil
		}
		return PeerInfo{}, fmt.Errorf("multiple peers connected (%s); specify --peer", formatPeerNames(list))
	}
	var exact, plat, sub []PeerInfo
	for _, p := range list {
		idHex := strings.ToLower(p.ID.Hex())
		alias := strings.ToLower(p.Alias)
		platform := strings.ToLower(p.Platform)
		if idHex == q || (len(q) >= 6 && strings.HasPrefix(idHex, q)) || alias == q {
			exact = append(exact, p)
		} else if platform == q {
			plat = append(plat, p)
		} else if strings.Contains(alias, q) || strings.Contains(platform, q) {
			sub = append(sub, p)
		}
	}
	for _, bucket := range [][]PeerInfo{exact, plat, sub} {
		if len(bucket) == 1 {
			return bucket[0], nil
		}
		if len(bucket) > 1 {
			return PeerInfo{}, fmt.Errorf("ambiguous peer %q matched multiple devices (%s)", query, formatPeerNames(bucket))
		}
	}
	return PeerInfo{}, fmt.Errorf("peer %q not connected (online: %s)", query, formatPeerNames(list))
}

func formatPeerNames(list []PeerInfo) string {
	parts := make([]string, 0, len(list))
	for _, p := range list {
		parts = append(parts, fmt.Sprintf("%s[%s]", p.Alias, p.Platform))
	}
	return strings.Join(parts, ", ")
}
