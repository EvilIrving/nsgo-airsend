package drop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

var (
	ErrPINRequired  = errors.New("drop: receiver requires PIN")
	ErrRejected     = errors.New("drop: receiver declined transfer")
	ErrBusy         = errors.New("drop: receiver busy")
	ErrNoFiles      = errors.New("drop: inline payload accepted (204)")
	ErrChecksum     = errors.New("drop: checksum mismatch")
	ErrInvalidToken = errors.New("drop: invalid upload token")
)

type Client struct {
	id     *Identity
	plain  *http.Client
	mu     sync.Mutex
	secure map[string]*http.Client
}

func NewClient(id *Identity) *Client {
	dialer := &net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}
	c := &Client{id: id, secure: map[string]*http.Client{}}
	c.plain = &http.Client{Transport: &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableCompression:    true,
	}}
	return c
}

func (c *Client) Close() {
	c.plain.CloseIdleConnections()
	c.mu.Lock()
	for _, hc := range c.secure {
		hc.CloseIdleConnections()
	}
	c.mu.Unlock()
}

func (c *Client) HTTP(at Device) *http.Client {
	if at.Protocol != ProtocolHTTPS {
		return c.plain
	}
	key := strings.ToUpper(strings.TrimSpace(at.Fingerprint))
	c.mu.Lock()
	defer c.mu.Unlock()
	if hc := c.secure[key]; hc != nil {
		return hc
	}
	dialer := &net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}
	hc := &http.Client{Transport: &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		TLSClientConfig:       c.id.ClientTLSConfig(key),
		ForceAttemptHTTP2:     false,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableCompression:    true,
	}}
	c.secure[key] = hc
	return hc
}

func (c *Client) Register(ctx context.Context, at, self Device) (Device, error) {
	if at.Port == 0 {
		at.Port = DefaultPort
	}
	body, err := json.Marshal(self)
	if err != nil {
		return Device{}, err
	}
	res, err := c.request(ctx, at, http.MethodPost, "/register", nil, bytes.NewReader(body), "application/json")
	if err != nil {
		return Device{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Device{}, fmt.Errorf("drop: register status %d", res.StatusCode)
	}
	var peer Device
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&peer); err != nil {
		return Device{}, err
	}
	if at.Protocol == ProtocolHTTPS && res.TLS != nil && len(res.TLS.PeerCertificates) > 0 {
		peer.Fingerprint = FingerprintOf(res.TLS.PeerCertificates[0].Raw)
	}
	peer.IP, peer.Port, peer.Protocol = at.IP, at.Port, at.Protocol
	peer.LastSeen = time.Now()
	return peer, nil
}

func (c *Client) PrepareUpload(ctx context.Context, at, self Device, files []File) (PrepareUploadResponse, error) {
	if at.Port == 0 {
		at.Port = DefaultPort
	}
	byID := make(map[string]File, len(files))
	for _, f := range files {
		byID[f.ID] = f
	}
	body, err := json.Marshal(PrepareUploadRequest{Info: self, Files: byID})
	if err != nil {
		return PrepareUploadResponse{}, err
	}
	res, err := c.request(ctx, at, http.MethodPost, "/prepare-upload", nil, bytes.NewReader(body), "application/json")
	if err != nil {
		return PrepareUploadResponse{}, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNoContent:
		return PrepareUploadResponse{}, ErrNoFiles
	case http.StatusUnauthorized:
		return PrepareUploadResponse{}, ErrPINRequired
	case http.StatusForbidden:
		return PrepareUploadResponse{}, ErrRejected
	case http.StatusConflict:
		return PrepareUploadResponse{}, ErrBusy
	default:
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return PrepareUploadResponse{}, fmt.Errorf("drop: prepare-upload %d: %s", res.StatusCode, strings.TrimSpace(string(msg)))
	}
	var ans PrepareUploadResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&ans); err != nil {
		return PrepareUploadResponse{}, err
	}
	return ans, nil
}

func (c *Client) Upload(ctx context.Context, at Device, sessionID, fileID, token string, content io.ReadCloser, size int64, progress func(sent int64)) error {
	if at.Port == 0 {
		at.Port = DefaultPort
	}
	defer content.Close()
	q := url.Values{"sessionId": {sessionID}, "fileId": {fileID}, "token": {token}}
	var body io.Reader = content
	if progress != nil {
		body = &progressReader{r: content, total: size, report: progress}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, at.URLBase()+APIPrefix+"/upload?"+q.Encode(), body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := c.HTTP(at).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusForbidden:
		return ErrInvalidToken
	case http.StatusUnprocessableEntity:
		return ErrChecksum
	default:
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return fmt.Errorf("drop: upload %d: %s", res.StatusCode, strings.TrimSpace(string(msg)))
	}
}

func (c *Client) Cancel(ctx context.Context, at Device, sessionID string) error {
	if at.Port == 0 {
		at.Port = DefaultPort
	}
	res, err := c.request(ctx, at, http.MethodPost, "/cancel", url.Values{"sessionId": {sessionID}}, nil, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return nil
}

func (c *Client) request(ctx context.Context, at Device, method, route string, query url.Values, body io.Reader, contentType string) (*http.Response, error) {
	addr := at.URLBase() + APIPrefix + route
	if len(query) > 0 {
		addr += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, addr, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("User-Agent", "AirSend/"+Version)
	return c.HTTP(at).Do(req)
}

type progressReader struct {
	r      io.Reader
	sent   int64
	total  int64
	report func(int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.sent += int64(n)
		if p.total > 0 && p.sent > p.total {
			p.sent = p.total
		}
		p.report(p.sent)
	}
	return n, err
}
