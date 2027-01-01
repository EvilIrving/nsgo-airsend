//go:build !js

package airpipe

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type IPCRequest struct {
	Op      string        `json:"op"` // "peers", "send_text", "send_files", "send_photos"
	Peer    string        `json:"peer,omitempty"`
	Text    string        `json:"text,omitempty"`
	Paths   []string      `json:"paths,omitempty"`
	Reverse *bool         `json:"reverse,omitempty"`
	Quiet   *bool         `json:"quiet,omitempty"`
	Draft   *PublishDraft `json:"draft,omitempty"`
}

type IPCPeer struct {
	ID       string  `json:"id"`
	Alias    string  `json:"alias"`
	Model    string  `json:"model,omitempty"`
	Platform string  `json:"platform,omitempty"`
	IP       string  `json:"ip"`
	Port     int     `json:"port"`
	RTTMs    float64 `json:"rttMs"`
	Trusted  bool    `json:"trusted"`
}

type IPCResponse struct {
	OK        bool        `json:"ok"`
	Error     string      `json:"error,omitempty"`
	Peers     []IPCPeer   `json:"peers,omitempty"`
	PeerID    string      `json:"peerId,omitempty"`
	PeerAlias string      `json:"peerAlias,omitempty"`
	Saved     []string    `json:"saved,omitempty"`
	ElapsedMs float64     `json:"elapsedMs,omitempty"`
	Publish   *PublishAck `json:"publish,omitempty"`
}

type IPCServer struct {
	path string
	ln   net.Listener
	bus  *Bus
}

// StartIPCServer exposes a local-only (0600) Unix domain socket so CLI scripts
// (such as mobile community posting automation) can push clipboard text, files,
// and ordered gallery photos over AirSend's already-connected TLS 1.3 tunnels.
func (b *Bus) StartIPCServer(sockPath string) (*IPCServer, error) {
	if sockPath == "" {
		return nil, errors.New("airpipe: empty ipc socket path")
	}
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("airpipe: listen ipc socket: %w", err)
	}
	_ = os.Chmod(sockPath, 0o600)
	s := &IPCServer{path: sockPath, ln: ln, bus: b}
	go s.serve()
	return s, nil
}

func (s *IPCServer) Path() string { return s.path }

func (s *IPCServer) Close() {
	if s == nil {
		return
	}
	_ = s.ln.Close()
	_ = os.Remove(s.path)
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

func (s *IPCServer) dispatch(req IPCRequest) IPCResponse {
	switch req.Op {
	case "peers":
		list := s.bus.Peers()
		out := make([]IPCPeer, 0, len(list))
		for _, p := range list {
			out = append(out, IPCPeer{
				ID:       p.ID.Hex(),
				Alias:    p.Alias,
				Model:    p.Model,
				Platform: p.Platform,
				IP:       p.IP,
				Port:     p.ListenPort,
				RTTMs:    float64(p.RTT.Microseconds()) / 1000.0,
				Trusted:  s.bus.IsPeerTrusted(p),
			})
		}
		return IPCResponse{OK: true, Peers: out}

	case "send_text":
		if req.Text == "" {
			return IPCResponse{Error: "empty text"}
		}
		peer, err := s.resolvePeer(req.Peer)
		if err != nil {
			return IPCResponse{Error: err.Error()}
		}
		quiet := true
		if req.Quiet != nil {
			quiet = *req.Quiet
		}
		timeout := 8 * time.Second
		if !peer.TrustsMe {
			timeout = 65 * time.Second
		}
		ctx, cancel := context.WithTimeout(s.bus.ctx, timeout)
		defer cancel()
		if err := s.bus.PushClipTextWait(ctx, peer.ID, req.Text, quiet); err != nil {
			return IPCResponse{Error: err.Error(), PeerID: peer.ID.Hex(), PeerAlias: peer.Alias}
		}
		return IPCResponse{OK: true, PeerID: peer.ID.Hex(), PeerAlias: peer.Alias}

	case "send_files", "send_photos":
		if len(req.Paths) == 0 {
			return IPCResponse{Error: "no file paths provided"}
		}
		peer, err := s.resolvePeer(req.Peer)
		if err != nil {
			return IPCResponse{Error: err.Error()}
		}
		gallery := req.Op == "send_photos"
		quiet := true
		if req.Quiet != nil {
			quiet = *req.Quiet
		}
		paths := slices.Clone(req.Paths)
		if gallery {
			rev := true
			if req.Reverse != nil {
				rev = *req.Reverse
			}
			if rev {
				slices.Reverse(paths)
			}
		}
		files := make([]OutgoingFile, 0, len(paths))
		for _, p := range paths {
			absPath := p
			st, err := os.Stat(absPath)
			if err != nil || !st.Mode().IsRegular() {
				return IPCResponse{Error: fmt.Sprintf("missing or non-regular file: %s", p)}
			}
			if gallery {
				mime := GuessMIME(absPath)
				if !strings.HasPrefix(mime, "image/") && !strings.HasPrefix(mime, "video/") {
					return IPCResponse{Error: fmt.Sprintf("send_photos only supports images or videos (got %s for %s)", mime, filepath.Base(absPath))}
				}
			}
			name := filepath.Base(absPath)
			files = append(files, OutgoingFile{
				Name:    name,
				Size:    st.Size(),
				ModUnix: st.ModTime().Unix(),
				MIME:    GuessMIME(name),
				Gallery: gallery,
				Quiet:   quiet,
				Open:    func() (io.ReadCloser, error) { return os.Open(absPath) },
			})
		}
		timeout := transferBudgetForFiles(files)
		ctx, cancel := context.WithTimeout(s.bus.ctx, timeout)
		defer cancel()
		saved, err := s.bus.SendFilesAck(ctx, peer.ID, files, nil)
		if err != nil {
			return IPCResponse{Error: err.Error(), PeerID: peer.ID.Hex(), PeerAlias: peer.Alias, Saved: saved}
		}
		return IPCResponse{OK: true, PeerID: peer.ID.Hex(), PeerAlias: peer.Alias, Saved: saved}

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

// transferBudgetForFiles scales IPC timeout with total byte volume (assuming conservative >= 1.5 MiB/s
// worst-case hotspot speed plus per-file overhead) so 4K/ProRes long videos never hit an artificial 45s cap.
func transferBudgetForFiles(files []OutgoingFile) time.Duration {
	var totalBytes int64
	for _, f := range files {
		if f.Size > 0 {
			totalBytes += f.Size
		}
	}
	const minBytesPerSec = 1536 << 10 // 1.5 MiB/s conservative floor
	byteSeconds := time.Duration(totalBytes/minBytesPerSec) * time.Second
	budget := 45*time.Second + time.Duration(len(files))*10*time.Second + byteSeconds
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
		name := filepath.Base(p)
		files = append(files, OutgoingFile{
			Name:    name,
			Size:    st.Size(),
			ModUnix: st.ModTime().Unix(),
			MIME:    GuessMIME(name),
			Quiet:   true,
			Open:    func() (io.ReadCloser, error) { return os.Open(p) },
		})
	}
	return files, nil
}

func (s *IPCServer) resolvePeer(query string) (PeerInfo, error) {
	list := s.bus.Peers()
	if len(list) == 0 {
		return PeerInfo{}, errors.New("no connected peers")
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		if len(list) == 1 {
			return list[0], nil
		}
		trusted := s.bus.TrustedPeers()
		if len(trusted) == 1 {
			return trusted[0], nil
		}
		return PeerInfo{}, fmt.Errorf("multiple peers connected (%s); specify peer", formatPeerNames(list))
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
