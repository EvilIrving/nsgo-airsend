package airpipe

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
)

// localAPITarget describes how to reach the local Tailscale daemon's LocalAPI.
// The HTTP request always uses http://local-tailscaled.sock/... which is the
// only Host header Tailscale's LocalAPI accepts without port validation; the
// target supplies the actual socket/port and Basic Auth password when needed.
type localAPITarget struct {
	network string // "tcp" or "unix"
	address string
	token   string // Basic Auth password; empty when socket permissions suffice
}

const (
	localAPIHost        = "local-tailscaled.sock"
	localAPIStatusURL   = "http://" + localAPIHost + "/localapi/v0/status"
	localAPIQueryBudget = 400 * time.Millisecond
)

// discoverLocalTailnetPeerIPs enumerates online same-account Tailnet peers by
// querying the local Tailscale LocalAPI (or the tailscale CLI as a fallback)
// only when a local 100.64/10 overlay interface is active. Zero user input and
// zero network leak: the request never leaves the machine.
func discoverLocalTailnetPeerIPs(ctx context.Context) []string {
	if !hasLocalTailnetIPv4() {
		return nil
	}
	for _, t := range localTailnetAPITargets(ctx) {
		if ips, ok := fetchTailnetPeers(ctx, t); ok {
			return ips
		}
	}
	return localTailnetCLIPeers(ctx)
}

func hasLocalTailnetIPv4() bool {
	for _, ipStr := range OverlayAddresses() {
		if ip := net.ParseIP(ipStr); ip != nil && isCGNATOrTailnetIPv4(ip.To4()) {
			return true
		}
	}
	return false
}

func fetchTailnetPeers(ctx context.Context, t localAPITarget) ([]string, bool) {
	if t.network == "" || t.address == "" {
		return nil, false
	}
	qctx, cancel := context.WithTimeout(ctx, localAPIQueryBudget)
	defer cancel()
	dialer := &net.Dialer{Timeout: localAPIQueryBudget}
	tr := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(dctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(dctx, t.network, t.address)
		},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		Timeout:   localAPIQueryBudget,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(qctx, http.MethodGet, localAPIStatusURL, nil)
	if err != nil {
		return nil, false
	}
	if t.token != "" {
		req.SetBasicAuth("tailscale", t.token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	return parseTailnetStatus(resp.Body)
}

func parseTailnetStatus(r io.Reader) ([]string, bool) {
	var doc struct {
		Peer map[string]struct {
			Online       bool     `json:"Online"`
			TailscaleIPs []string `json:"TailscaleIPs"`
		} `json:"Peer"`
	}
	if err := json.NewDecoder(io.LimitReader(r, 4<<20)).Decode(&doc); err != nil {
		return nil, false
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range doc.Peer {
		if !p.Online {
			continue
		}
		for _, ipStr := range p.TailscaleIPs {
			ip := net.ParseIP(strings.TrimSpace(ipStr))
			if ip == nil {
				continue
			}
			if ip4 := ip.To4(); ip4 != nil && isCGNATOrTailnetIPv4(ip4) {
				s := ip4.String()
				if !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
			}
		}
	}
	sort.Strings(out)
	if len(out) > 32 {
		out = out[:32]
	}
	return out, true
}
