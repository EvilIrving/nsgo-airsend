package airpipe

import (
	"net"
	"strconv"
	"strings"
)

type IPCRequest struct {
	Token       string        `json:"token,omitempty"`
	Op          string        `json:"op"` // "status", "peers", "connect", "roam", "pair", "untrust", "send_text", "send_clip_image", "send_files", "send_photos", "feed", "outbox", "publish"
	Peer        string        `json:"peer,omitempty"`
	Addr        string        `json:"addr,omitempty"`
	WaitMs      int           `json:"waitMs,omitempty"`
	Text        string        `json:"text,omitempty"`
	Paths       []string      `json:"paths,omitempty"`
	ImageBase64 string        `json:"imageBase64,omitempty"`
	Reverse     *bool         `json:"reverse,omitempty"`
	Quiet       *bool         `json:"quiet,omitempty"`
	Clipboard   bool          `json:"clipboard,omitempty"`
	Queue       bool          `json:"queue,omitempty"`
	Direction   string        `json:"direction,omitempty"`
	Kind        string        `json:"kind,omitempty"`
	Limit       int           `json:"limit,omitempty"`
	CancelID    string        `json:"cancelId,omitempty"`
	Draft       *PublishDraft `json:"draft,omitempty"`
}

type IPCPeer struct {
	ID         string   `json:"id"`
	Alias      string   `json:"alias"`
	Model      string   `json:"model,omitempty"`
	Platform   string   `json:"platform,omitempty"`
	IP         string   `json:"ip"`
	Port       int      `json:"port"`
	LinkKind   string   `json:"linkKind,omitempty"`
	Endpoints  []string `json:"endpoints,omitempty"`
	RTTMs      float64  `json:"rttMs"`
	Trusted    bool     `json:"trusted"`
	TrustsMe   bool     `json:"trustsMe"`
	AutoAccept bool     `json:"autoAccept"`
}

type IPCSleepingPeer struct {
	ID    string `json:"id"`
	Alias string `json:"alias"`
}

type IPCStatus struct {
	NodeID               string   `json:"nodeId"`
	Alias                string   `json:"alias"`
	Platform             string   `json:"platform,omitempty"`
	Model                string   `json:"model,omitempty"`
	Port                 int      `json:"port"`
	Addresses            []string `json:"addresses,omitempty"`
	ReceiveDir           string   `json:"receiveDir,omitempty"`
	AutoAccept           bool     `json:"autoAccept"`
	AutoClipboard        bool     `json:"autoClipboard"`
	ClipboardPausedUntil int64    `json:"clipboardPausedUntil,omitempty"`
	RequireTrust         bool     `json:"requireTrust"`
	TempOpenUntil        int64    `json:"tempOpenUntil,omitempty"`
	ConnectedPeers       int      `json:"connectedPeers"`
	OutboxCount          int      `json:"outboxCount"`
}

type IPCFeedChild struct {
	Title string `json:"title"`
	Kind  string `json:"kind,omitempty"`
	Path  string `json:"path,omitempty"`
	URI   string `json:"uri,omitempty"`
	Size  int64  `json:"size,omitempty"`
}

type IPCFeedItem struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Direction  string         `json:"direction"`
	PeerAlias  string         `json:"peerAlias"`
	Title      string         `json:"title"`
	Text       string         `json:"text,omitempty"`
	URL        string         `json:"url,omitempty"`
	Path       string         `json:"path,omitempty"`
	URI        string         `json:"uri,omitempty"`
	Size       int64          `json:"size,omitempty"`
	At         int64          `json:"at"`
	BatchCount int            `json:"batchCount,omitempty"`
	BatchDir   string         `json:"batchDir,omitempty"`
	AutoClip   bool           `json:"autoClip,omitempty"`
	Children   []IPCFeedChild `json:"children,omitempty"`
}

type IPCOutboxItem struct {
	ID          string   `json:"id"`
	TargetID    string   `json:"targetId"`
	TargetAlias string   `json:"targetAlias"`
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Text        string   `json:"text,omitempty"`
	Paths       []string `json:"paths,omitempty"`
	Size        int64    `json:"size,omitempty"`
	At          int64    `json:"at"`
}

type IPCResponse struct {
	OK        bool              `json:"ok"`
	Error     string            `json:"error,omitempty"`
	Status    *IPCStatus        `json:"status,omitempty"`
	Peers     []IPCPeer         `json:"peers,omitempty"`
	Sleeping  []IPCSleepingPeer `json:"sleeping,omitempty"`
	PeerID    string            `json:"peerId,omitempty"`
	PeerAlias string            `json:"peerAlias,omitempty"`
	Trusted   *bool             `json:"trusted,omitempty"`
	Queued    bool              `json:"queued,omitempty"`
	OutboxID  string            `json:"outboxId,omitempty"`
	Removed   bool              `json:"removed,omitempty"`
	Saved     []string          `json:"saved,omitempty"`
	Feed      []IPCFeedItem     `json:"feed,omitempty"`
	Outbox    []IPCOutboxItem   `json:"outbox,omitempty"`
	ElapsedMs float64           `json:"elapsedMs,omitempty"`
	Publish   *PublishAck       `json:"publish,omitempty"`
}

type IPCHooks struct {
	Status             func() IPCStatus
	SleepingPeers      func() []IPCSleepingPeer
	RememberEndpoint   func(addr string)
	UntrustPeer        func(query string) (peerID, alias string, err error)
	EnqueueOutboxText  func(peerQuery, text string) (peerID, alias, outboxID string, err error)
	EnqueueOutboxFiles func(peerQuery string, files []OutgoingFile, localPaths []string) (peerID, alias, outboxID string, err error)
	ListFeed           func() []IPCFeedItem
	ListOutbox         func() []IPCOutboxItem
	CancelOutbox       func(id string) (removed bool, err error)
}

// ParseEndpoint parses LAN, overlay, or mDNS targets such as "192.168.1.23",
// "100.64.0.5:53319", "[fd7a:115c:a1e0::1]:53319", or "my-phone.local".
func ParseEndpoint(raw string) (host string, port int, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n/") {
		return "", 0, false
	}
	port = DefaultPort
	if h, p, err := net.SplitHostPort(s); err == nil {
		pn, perr := strconv.Atoi(p)
		if perr != nil || pn < 1 || pn > 65535 || strings.TrimSpace(h) == "" {
			return "", 0, false
		}
		host = strings.TrimSpace(h)
		port = pn
	} else {
		host = strings.Trim(s, "[]")
		if host == "" {
			return "", 0, false
		}
		testHost := host
		if i := strings.IndexByte(testHost, '%'); i >= 0 {
			testHost = testHost[:i]
		}
		if ip := net.ParseIP(testHost); ip == nil {
			if strings.Contains(host, ":") || (!strings.Contains(host, ".") && !strings.EqualFold(host, "localhost")) {
				return "", 0, false
			}
		}
	}
	return host, port, true
}
