package main

import (
	"net/url"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"work.onecat.airsend/internal/airpipe"
)

func (a *airApp) syncAndroidShareTargets(peers []airpipe.PeerInfo) {
	if a.offline || a.cx.Env().OS() != core.OSAndroid {
		return
	}
	targets := make([]map[string]any, 0, min(len(peers), 4))
	for _, p := range peers {
		if len(targets) >= 4 {
			break
		}
		targets = append(targets, map[string]any{
			"hex":      p.ID.Hex(),
			"alias":    p.Alias,
			"platform": p.Platform,
		})
	}
	a.cx.CallHost("share.targets", map[string]any{"targets": targets}, nil)
}

func (a *airApp) handleIncomingDeepLink(raw string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || strings.ToLower(u.Scheme) != "airsend" {
		return
	}
	switch strings.ToLower(u.Host) {
	case "quick-clip":
		a.manualPushClipboard()
	case "target":
		hexID := strings.Trim(strings.TrimSpace(u.Path), "/")
		if hexID != "" {
			a.selectPeer(hexID)
		}
	}
}
