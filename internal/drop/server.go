package drop

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	StatusCompleted = "completed"
	StatusCancelled = "cancelled"
	StatusFailed    = "failed"
)

type Progress struct {
	SessionID   string
	SenderAlias string
	FileID      string
	FileName    string
	Received    int64
	Size        int64
	Done        bool
}

type ReceivedFile struct {
	File
	Path     string
	Relative string
	Status   string
	Error    string
}

type SessionResult struct {
	SessionID string
	Sender    Device
	Status    string
	Files     []ReceivedFile
	Total     int64
	Started   time.Time
	Ended     time.Time
}

type ServerConfig struct {
	Identity        *Identity
	Addr            string
	Info            func() Device
	ReceiveDir      func() string
	AutoAccept      func() bool
	VerifyChecksums bool

	OnRegister   func(Device)
	OnWebPeers   func([]Device)
	OnText       func(sender Device, text string)
	OnProgress   func(Progress)
	OnSessionEnd func(SessionResult)
	OnError      func(error)
}

type Server struct {
	cfg ServerConfig
	web *webHub

	mu        sync.Mutex
	muxLn     *dualMux
	httpTLS   *http.Server
	httpPlain *http.Server
	port      int
	sessions  map[string]*receiveSession
	closed    bool
}

func NewServer(cfg ServerConfig) *Server {
	return &Server{
		cfg:      cfg,
		web:      newWebHub(cfg.OnWebPeers),
		sessions: map[string]*receiveSession{},
	}
}

func (s *Server) Start() error {
	addr := s.cfg.Addr
	if addr == "" {
		addr = ":" + strconv.Itoa(DefaultPort)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("drop: listen %s: %w", addr, err)
	}
	dm := newDualMux(ln)
	s.mu.Lock()
	s.muxLn = dm
	if tcp, ok := ln.Addr().(*net.TCPAddr); ok {
		s.port = tcp.Port
	}
	s.mu.Unlock()

	mux := http.NewServeMux()
	mux.HandleFunc(APIPrefix+"/register", s.handleRegister)
	mux.HandleFunc(APIPrefix+"/info", s.handleInfo)
	mux.HandleFunc(APIPrefix+"/prepare-upload", s.handlePrepareUpload)
	mux.HandleFunc(APIPrefix+"/upload", s.handleUpload)
	mux.HandleFunc(APIPrefix+"/cancel", s.handleCancel)
	mux.HandleFunc("/api/web/events", s.serveWebEvents)
	mux.HandleFunc("/api/web/text", s.serveWebText)
	mux.HandleFunc("/api/web/upload", s.serveWebUpload)
	mux.HandleFunc("/api/web/download/", s.serveWebDownload)
	mux.HandleFunc("/", s.serveWebIndex)

	makeHTTP := func() *http.Server {
		return &http.Server{
			Handler:           mux,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       2 * time.Minute,
			MaxHeaderBytes:    1 << 20,
			ErrorLog:          log.New(io.Discard, "", 0),
		}
	}
	tlsSrv := makeHTTP()
	plainSrv := makeHTTP()

	s.mu.Lock()
	s.httpTLS = tlsSrv
	s.httpPlain = plainSrv
	s.mu.Unlock()

	tlsListener := tls.NewListener(dm.tlsLn, s.cfg.Identity.ServerTLSConfig())
	go func() {
		if err := tlsSrv.Serve(tlsListener); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) && s.cfg.OnError != nil {
			s.cfg.OnError(err)
		}
	}()
	go func() {
		if err := plainSrv.Serve(dm.plainLn); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) && s.cfg.OnError != nil {
			s.cfg.OnError(err)
		}
	}()
	return nil
}

func (s *Server) Port() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.port
}

func (s *Server) WebHub() *webHub { return s.web }

func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	dm := s.muxLn
	tSrv, pSrv := s.httpTLS, s.httpPlain
	for _, sess := range s.sessions {
		sess.cancel()
	}
	s.sessions = map[string]*receiveSession{}
	s.mu.Unlock()

	if dm != nil {
		dm.Close()
	}
	if tSrv != nil {
		_ = tSrv.Shutdown(ctx)
	}
	if pSrv != nil {
		_ = pSrv.Shutdown(ctx)
	}
	return nil
}

func (s *Server) self() Device {
	var d Device
	if s.cfg.Info != nil {
		d = s.cfg.Info()
	}
	if d.Alias == "" {
		d.Alias = "AirSend"
	}
	if d.Version == "" {
		d.Version = Version
	}
	if d.Protocol == "" {
		d.Protocol = ProtocolHTTPS
	}
	if d.Port == 0 {
		d.Port = s.Port()
	}
	if d.Fingerprint == "" && s.cfg.Identity != nil {
		d.Fingerprint = s.cfg.Identity.ClaimedFingerprint(d.Protocol)
	}
	return d
}

func (s *Server) receiveDir() string {
	if s.cfg.ReceiveDir != nil {
		if dir := s.cfg.ReceiveDir(); dir != "" {
			return dir
		}
	}
	return os.TempDir()
}

func (s *Server) autoAccept() bool {
	if s.cfg.AutoAccept == nil {
		return true
	}
	return s.cfg.AutoAccept()
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var peer Device
	if err := decodeJSON(w, r, &peer, 1<<20); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	peer.IP = clientIP(r)
	if peer.Protocol != ProtocolHTTP && peer.Protocol != ProtocolHTTPS {
		if r.TLS != nil {
			peer.Protocol = ProtocolHTTPS
		} else {
			peer.Protocol = ProtocolHTTP
		}
	}
	if peer.Port < 1 || peer.Port > 65535 {
		peer.Port = DefaultPort
	}
	if fp := clientFingerprint(r); fp != "" {
		peer.Fingerprint = fp
	}
	peer.LastSeen = time.Now()
	if peer.Fingerprint != "" && s.cfg.OnRegister != nil {
		s.cfg.OnRegister(peer)
	}
	resp := s.self().WireResponse()
	if r.TLS == nil && s.cfg.Identity != nil {
		resp.Fingerprint = s.cfg.Identity.HTTPFingerprint
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, s.self().WireResponse())
}

func (s *Server) handlePrepareUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.autoAccept() {
		http.Error(w, "auto-receive paused", http.StatusForbidden)
		return
	}
	var body PrepareUploadRequest
	if err := decodeJSON(w, r, &body, 32<<20); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(body.Files) == 0 {
		http.Error(w, "no files", http.StatusBadRequest)
		return
	}
	sender := body.Info
	sender.IP = clientIP(r)
	if fp := clientFingerprint(r); fp != "" {
		sender.Fingerprint = fp
	}
	if sender.Alias == "" {
		sender.Alias = sender.IP
	}
	sender.LastSeen = time.Now()
	if sender.Fingerprint != "" && s.cfg.OnRegister != nil {
		s.cfg.OnRegister(sender)
	}

	allFiles := SortedFiles(body.Files)
	var diskFiles []File
	for _, f := range allFiles {
		if f.IsInlineText() {
			if s.cfg.OnText != nil {
				s.cfg.OnText(sender, f.Preview)
			}
			continue
		}
		diskFiles = append(diskFiles, f)
	}
	if len(diskFiles) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	targets, err := PlanReceive(s.receiveDir(), diskFiles, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sess := newReceiveSession(NewID(16), sender, diskFiles, targets)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		http.Error(w, "closed", http.StatusInternalServerError)
		return
	}
	s.sessions[sess.id] = sess
	s.mu.Unlock()

	tokens := make(map[string]string, len(diskFiles))
	for _, f := range diskFiles {
		tokens[f.ID] = sess.files[f.ID].token
	}
	writeJSON(w, http.StatusOK, PrepareUploadResponse{SessionID: sess.id, Files: tokens})
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	sessionID, fileID, token := q.Get("sessionId"), q.Get("fileId"), q.Get("token")
	if sessionID == "" || fileID == "" || token == "" {
		http.Error(w, "missing parameters", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	sess := s.sessions[sessionID]
	s.mu.Unlock()
	if sess == nil || !sameIP(sess.sender.IP, clientIP(r)) {
		http.Error(w, "invalid session", http.StatusForbidden)
		return
	}
	rf, ok := sess.begin(fileID, token)
	if !ok {
		http.Error(w, "invalid token", http.StatusForbidden)
		return
	}
	var reader io.Reader = r.Body
	if rf.dto.Size >= 0 {
		reader = http.MaxBytesReader(w, r.Body, rf.dto.Size+1)
	}
	written, hash, err := WriteFileAtomic(rf.target.Path, reader, rf.dto.Size, func(n int64) {
		sess.progress(rf, n)
		if s.cfg.OnProgress != nil {
			s.cfg.OnProgress(Progress{
				SessionID:   sess.id,
				SenderAlias: sess.sender.Alias,
				FileID:      rf.dto.ID,
				FileName:    rf.dto.FileName,
				Received:    n,
				Size:        rf.dto.Size,
			})
		}
	})
	if err != nil {
		sess.failed(rf, err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		s.maybeFinish(sess)
		return
	}
	if s.cfg.VerifyChecksums && rf.dto.SHA256 != "" && !strings.EqualFold(rf.dto.SHA256, hash) {
		_ = os.Remove(rf.target.Path)
		sess.failed(rf, "checksum mismatch")
		http.Error(w, "checksum mismatch", http.StatusUnprocessableEntity)
		s.maybeFinish(sess)
		return
	}
	sess.done(rf, written)
	if s.cfg.OnProgress != nil {
		s.cfg.OnProgress(Progress{
			SessionID:   sess.id,
			SenderAlias: sess.sender.Alias,
			FileID:      rf.dto.ID,
			FileName:    rf.dto.FileName,
			Received:    written,
			Size:        rf.dto.Size,
			Done:        true,
		})
	}
	s.maybeFinish(sess)
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	sessionID := r.URL.Query().Get("sessionId")
	s.mu.Lock()
	sess := s.sessions[sessionID]
	if sess != nil && sameIP(sess.sender.IP, clientIP(r)) {
		delete(s.sessions, sessionID)
	} else {
		sess = nil
	}
	s.mu.Unlock()
	if sess != nil {
		sess.cancel()
		if sess.markEnded() && s.cfg.OnSessionEnd != nil {
			s.cfg.OnSessionEnd(sess.result(StatusCancelled))
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) maybeFinish(sess *receiveSession) {
	if sess.remaining() > 0 {
		return
	}
	s.mu.Lock()
	delete(s.sessions, sess.id)
	s.mu.Unlock()
	if sess.markEnded() && s.cfg.OnSessionEnd != nil {
		s.cfg.OnSessionEnd(sess.result(sess.outcome()))
	}
}

type receiveSession struct {
	id      string
	sender  Device
	files   map[string]*receiveFile
	order   []string
	started time.Time

	mu      sync.Mutex
	ended   bool
	ctx     context.Context
	cancel_ context.CancelFunc
}

type receiveFile struct {
	dto    File
	token  string
	target ReceiveTarget
	status string
	got    int64
	err    string
}

func newReceiveSession(id string, sender Device, files []File, targets []ReceiveTarget) *receiveSession {
	ctx, cancel := context.WithCancel(context.Background())
	rs := &receiveSession{
		id:      id,
		sender:  sender,
		files:   map[string]*receiveFile{},
		started: time.Now(),
		ctx:     ctx,
		cancel_: cancel,
	}
	for i, f := range files {
		rs.files[f.ID] = &receiveFile{dto: f, token: NewID(16), target: targets[i], status: "pending"}
		rs.order = append(rs.order, f.ID)
	}
	return rs
}

func (s *receiveSession) cancel() { s.cancel_() }

func (s *receiveSession) begin(fileID, token string) (*receiveFile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return nil, false
	}
	f := s.files[fileID]
	if f == nil || f.token != token || f.status != "pending" {
		return nil, false
	}
	f.status = "uploading"
	return f, true
}

func (s *receiveSession) progress(f *receiveFile, n int64) {
	s.mu.Lock()
	f.got = n
	s.mu.Unlock()
}

func (s *receiveSession) done(f *receiveFile, n int64) {
	s.mu.Lock()
	f.got, f.status = n, "done"
	s.mu.Unlock()
}

func (s *receiveSession) failed(f *receiveFile, reason string) {
	s.mu.Lock()
	f.status, f.err = "failed", reason
	s.mu.Unlock()
}

func (s *receiveSession) remaining() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, id := range s.order {
		if f := s.files[id]; f != nil && (f.status == "pending" || f.status == "uploading") {
			n++
		}
	}
	return n
}

func (s *receiveSession) outcome() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.files {
		if f.status != "done" {
			return StatusFailed
		}
	}
	return StatusCompleted
}

func (s *receiveSession) markEnded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return false
	}
	s.ended = true
	return true
}

func (s *receiveSession) result(status string) SessionResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	res := SessionResult{SessionID: s.id, Sender: s.sender, Status: status, Started: s.started, Ended: time.Now()}
	for _, id := range s.order {
		f := s.files[id]
		if f == nil {
			continue
		}
		p := ""
		if f.status == "done" {
			p = f.target.Path
		}
		res.Files = append(res.Files, ReceivedFile{File: f.dto, Path: p, Relative: f.target.Relative, Status: f.status, Error: f.err})
		res.Total += f.got
	}
	return res
}

func decodeJSON(w http.ResponseWriter, r *http.Request, into any, limit int64) error {
	if r.Body == nil {
		return errors.New("empty body")
	}
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(into)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func clientFingerprint(r *http.Request) string {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return ""
	}
	sum := sha256.Sum256(r.TLS.PeerCertificates[0].Raw)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func sameIP(a, b string) bool {
	ipA, ipB := net.ParseIP(a), net.ParseIP(b)
	if ipA != nil && ipB != nil {
		return ipA.Equal(ipB)
	}
	return a == b
}
