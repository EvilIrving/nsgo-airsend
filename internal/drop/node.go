package drop

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type OutgoingFile struct {
	ID        string
	Name      string
	Size      int64
	MIME      string
	LocalPath string
	RawBytes  []byte
	Open      func() (io.ReadCloser, error)
}

type NodeConfig struct {
	Identity        *Identity
	Alias           func() string
	Port            int
	Addr            string
	DeviceModel     string
	DeviceType      DeviceType
	ReceiveDir      func() string
	AutoAccept      func() bool
	VerifyChecksums bool
	DisableMcast    bool
	DisableWatchdog bool

	OnPeersChanged func([]Device)
	OnText         func(sender Device, text string)
	OnProgress     func(Progress)
	OnSessionEnd   func(SessionResult)
	OnError        func(error)
}

type Node struct {
	cfg       NodeConfig
	identity  *Identity
	client    *Client
	server    *Server
	discovery *Discovery
	port      atomic.Int64

	mu       sync.Mutex
	lanPeers map[string]Device
	webPeers []Device

	stopCtx    context.Context
	stopCancel context.CancelFunc
}

func StartNode(cfg NodeConfig) (*Node, error) {
	if cfg.Identity == nil {
		return nil, errors.New("drop: nil identity")
	}
	if cfg.Port < 0 {
		cfg.Port = DefaultPort
	}
	ctx, cancel := context.WithCancel(context.Background())
	n := &Node{
		cfg:        cfg,
		identity:   cfg.Identity,
		lanPeers:   map[string]Device{},
		stopCtx:    ctx,
		stopCancel: cancel,
	}
	n.port.Store(int64(cfg.Port))
	n.client = NewClient(cfg.Identity)
	addr := cfg.Addr
	if addr == "" {
		listenPort := cfg.Port
		if listenPort == 0 {
			listenPort = DefaultPort
		}
		addr = ":" + strconv.Itoa(listenPort)
	}
	n.server = NewServer(ServerConfig{
		Identity:        cfg.Identity,
		Addr:            addr,
		Info:            n.Self,
		ReceiveDir:      cfg.ReceiveDir,
		AutoAccept:      cfg.AutoAccept,
		VerifyChecksums: cfg.VerifyChecksums,
		OnRegister:      n.upsertLANPeer,
		OnWebPeers:      n.setWebPeers,
		OnText:          cfg.OnText,
		OnProgress:      cfg.OnProgress,
		OnSessionEnd:    cfg.OnSessionEnd,
		OnError:         cfg.OnError,
	})
	if err := n.server.Start(); err != nil {
		cancel()
		n.client.Close()
		return nil, err
	}
	n.port.Store(int64(n.server.Port()))

	n.discovery = NewDiscovery(DiscoveryConfig{
		Client:       n.client,
		Info:         n.Self,
		Port:         n.Port(),
		DisableMcast: cfg.DisableMcast,
		OnDevice:     n.upsertLANPeer,
		OnError:      cfg.OnError,
	})
	_ = n.discovery.Start(ctx)

	if !cfg.DisableWatchdog {
		go n.watchdogLoop(ctx)
	}
	return n, nil
}

func (n *Node) Self() Device {
	alias := "AirSend"
	if n.cfg.Alias != nil {
		if a := strings.TrimSpace(n.cfg.Alias()); a != "" {
			alias = a
		}
	}
	return Device{
		Alias:       alias,
		Version:     Version,
		DeviceModel: n.cfg.DeviceModel,
		DeviceType:  n.cfg.DeviceType,
		Fingerprint: n.identity.Fingerprint,
		Port:        int(n.port.Load()),
		Protocol:    ProtocolHTTPS,
	}
}

func (n *Node) Port() int       { return int(n.port.Load()) }
func (n *Node) Client() *Client { return n.client }

func (n *Node) Stop(ctx context.Context) {
	n.stopCancel()
	if n.discovery != nil {
		n.discovery.Stop()
	}
	if n.server != nil {
		_ = n.server.Stop(ctx)
	}
	if n.client != nil {
		n.client.Close()
	}
}

func (n *Node) WakeNow() {
	if n.discovery == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(n.stopCtx, 8*time.Second)
		defer cancel()
		go n.discovery.AnnounceBurst(ctx)
		n.discovery.FastSweep(ctx)
	}()
}

func (n *Node) ProbeHost(host string, port int) {
	if n.discovery == nil || host == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(n.stopCtx, 2500*time.Millisecond)
		defer cancel()
		if _, ok := n.discovery.Probe(ctx, host, port, ProtocolHTTPS); !ok {
			_, _ = n.discovery.Probe(ctx, host, port, ProtocolHTTP)
		}
	}()
}

func (n *Node) watchdogLoop(ctx context.Context) {
	lastAddrSig := strings.Join(LANAddresses(), ",")
	n.WakeNow()

	ifaceTick := time.NewTicker(3 * time.Second)
	heartbeatTick := time.NewTicker(5 * time.Second)
	sweepTick := time.NewTicker(10 * time.Second)
	defer ifaceTick.Stop()
	defer heartbeatTick.Stop()
	defer sweepTick.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ifaceTick.C:
			sig := strings.Join(LANAddresses(), ",")
			if sig != lastAddrSig {
				lastAddrSig = sig
				n.WakeNow()
			}
			n.checkPeerLiveness(ctx)
		case <-heartbeatTick.C:
			if n.discovery != nil {
				_ = n.discovery.Announce(ctx)
			}
		case <-sweepTick.C:
			n.mu.Lock()
			lanCount := len(n.lanPeers)
			n.mu.Unlock()
			if lanCount == 0 && n.discovery != nil {
				go func() {
					sctx, cancel := context.WithTimeout(ctx, 6*time.Second)
					defer cancel()
					n.discovery.FastSweep(sctx)
				}()
			}
		}
	}
}

func (n *Node) checkPeerLiveness(ctx context.Context) {
	now := time.Now()
	n.mu.Lock()
	var stale []Device
	changed := false
	for fp, d := range n.lanPeers {
		age := now.Sub(d.LastSeen)
		if age > 20*time.Second {
			delete(n.lanPeers, fp)
			changed = true
			continue
		}
		if age > 7*time.Second {
			stale = append(stale, d)
		}
	}
	peers := n.mergedPeersLocked()
	n.mu.Unlock()

	if changed && n.cfg.OnPeersChanged != nil {
		n.cfg.OnPeersChanged(peers)
	}
	for _, d := range stale {
		peer := d
		go func() {
			pctx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
			defer cancel()
			_, _ = n.discovery.Probe(pctx, peer.IP, peer.Port, peer.Protocol)
		}()
	}
}

func (n *Node) upsertLANPeer(d Device) {
	if d.Fingerprint == "" || strings.EqualFold(d.Fingerprint, n.identity.Fingerprint) || strings.EqualFold(d.Fingerprint, n.identity.HTTPFingerprint) {
		return
	}
	d.LastSeen = time.Now()
	key := strings.ToUpper(d.Fingerprint)

	n.mu.Lock()
	prev, exists := n.lanPeers[key]
	n.lanPeers[key] = d
	visualChanged := !exists || prev.Alias != d.Alias || prev.IP != d.IP || prev.Port != d.Port || prev.Protocol != d.Protocol
	peers := n.mergedPeersLocked()
	n.mu.Unlock()

	if visualChanged && n.cfg.OnPeersChanged != nil {
		n.cfg.OnPeersChanged(peers)
	}
}

func (n *Node) setWebPeers(list []Device) {
	n.mu.Lock()
	n.webPeers = append([]Device(nil), list...)
	peers := n.mergedPeersLocked()
	n.mu.Unlock()
	if n.cfg.OnPeersChanged != nil {
		n.cfg.OnPeersChanged(peers)
	}
}

func (n *Node) Peers() []Device {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.mergedPeersLocked()
}

func (n *Node) mergedPeersLocked() []Device {
	out := make([]Device, 0, len(n.lanPeers)+len(n.webPeers))
	for _, d := range n.lanPeers {
		out = append(out, d)
	}
	out = append(out, n.webPeers...)
	sort.Slice(out, func(i, j int) bool {
		wi, wj := out[i].Protocol == ProtocolWeb, out[j].Protocol == ProtocolWeb
		if wi != wj {
			return !wi
		}
		if out[i].Alias != out[j].Alias {
			return out[i].Alias < out[j].Alias
		}
		return out[i].Fingerprint < out[j].Fingerprint
	})
	return out
}

func (n *Node) SendText(ctx context.Context, target Device, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if target.Protocol == ProtocolWeb {
		n.server.WebHub().PublishText(target.WebID, text)
		return nil
	}
	raw := []byte(text)
	file := File{
		ID:       NewID(8),
		FileName: "clipboard.txt",
		Size:     int64(len(raw)),
		FileType: "text/plain",
		Preview:  text,
	}
	ans, err := n.client.PrepareUpload(ctx, target, n.Self(), []File{file})
	if errors.Is(err, ErrNoFiles) {
		return nil
	}
	if err != nil {
		return err
	}
	tok, ok := ans.Files[file.ID]
	if !ok {
		return nil
	}
	return n.client.Upload(ctx, target, ans.SessionID, file.ID, tok, io.NopCloser(bytes.NewReader(raw)), int64(len(raw)), nil)
}

func (n *Node) SendFiles(ctx context.Context, target Device, files []OutgoingFile, onProgress func(sent, total int64)) error {
	if len(files) == 0 {
		return nil
	}
	var total int64
	for _, f := range files {
		total += f.Size
	}
	if target.Protocol == ProtocolWeb {
		var done int64
		for _, f := range files {
			raw := f.RawBytes
			if len(raw) == 0 && f.LocalPath == "" && f.Open != nil {
				rc, err := f.Open()
				if err != nil {
					return err
				}
				raw, err = io.ReadAll(rc)
				_ = rc.Close()
				if err != nil {
					return err
				}
			}
			n.server.WebHub().PublishFile(target.WebID, f.Name, f.MIME, f.LocalPath, raw, f.Size)
			done += f.Size
			if onProgress != nil {
				onProgress(done, total)
			}
		}
		return nil
	}

	wireFiles := make([]File, 0, len(files))
	for i := range files {
		if files[i].ID == "" {
			files[i].ID = NewID(8)
		}
		if files[i].MIME == "" {
			files[i].MIME = MIMEForName(files[i].Name)
		}
		wireFiles = append(wireFiles, File{
			ID:       files[i].ID,
			FileName: files[i].Name,
			Size:     files[i].Size,
			FileType: files[i].MIME,
		})
	}
	ans, err := n.client.PrepareUpload(ctx, target, n.Self(), wireFiles)
	if errors.Is(err, ErrNoFiles) {
		return nil
	}
	if err != nil {
		return err
	}
	var completedBytes int64
	for _, f := range files {
		tok, ok := ans.Files[f.ID]
		if !ok {
			continue
		}
		var rc io.ReadCloser
		if f.Open != nil {
			rc, err = f.Open()
			if err != nil {
				return err
			}
		} else {
			rc = io.NopCloser(bytes.NewReader(f.RawBytes))
		}
		base := completedBytes
		if err := n.client.Upload(ctx, target, ans.SessionID, f.ID, tok, rc, f.Size, func(sent int64) {
			if onProgress != nil {
				onProgress(base+sent, total)
			}
		}); err != nil {
			_ = n.client.Cancel(context.Background(), target, ans.SessionID)
			return err
		}
		completedBytes += f.Size
		if onProgress != nil {
			onProgress(completedBytes, total)
		}
	}
	return nil
}
