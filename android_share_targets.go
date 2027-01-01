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
	a.callHostRoot("share.targets", map[string]any{"targets": targets}, nil)
}

func (a *airApp) handleIncomingDeepLink(raw string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "airsend") {
		return
	}
	action := strings.ToLower(strings.TrimSpace(u.Host))
	pathArg := strings.Trim(strings.TrimSpace(u.Path), "/")
	if action == "" && pathArg != "" {
		parts := strings.SplitN(pathArg, "/", 2)
		action = strings.ToLower(parts[0])
		if len(parts) == 2 {
			pathArg = parts[1]
		} else {
			pathArg = ""
		}
	}
	switch action {
	case "quick-clip":
		a.manualPushClipboard()
	case "target":
		if pathArg != "" {
			a.selectPeer(pathArg)
		}
	case "send-text":
		q := u.Query()
		if targetHex := strings.TrimSpace(q.Get("target")); targetHex != "" {
			a.selectPeer(targetHex)
		}
		txt := strings.TrimSpace(q.Get("text"))
		if txt != "" {
			a.handleSharedItems([]core.SharedItem{{Text: txt}})
		}
	}
}
