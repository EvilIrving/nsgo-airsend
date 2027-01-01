package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"work.onecat.airsend/internal/airpipe"
	"work.onecat.airsend/locales"
)

const peerReconnectGraceDuration = 2500 * time.Millisecond

// sleepingPeer represents an explicitly trusted device that is currently offline
// or suspended (e.g. backgrounded iPhone Air or locked Android phone) yet remains
// selectable so the user can drop items into the local outbox without dead buttons.
type sleepingPeer struct {
	HexID string
	Alias string
}

// outboxItem holds a text/link or local file batch queued for an explicitly trusted
// device that is temporarily reconnecting or sleeping. As soon as that peer wakes
// and reconnects, AirSend delivers it automatically.
type outboxItem struct {
	ID          string   `json:"id"`
	TargetHex   string   `json:"targetHex"`
	TargetAlias string   `json:"targetAlias"`
	Kind        string   `json:"kind"` // "text" | "files"
	Text        string   `json:"text,omitempty"`
	Paths       []string `json:"paths,omitempty"`
	Title       string   `json:"title"`
	Size        int64    `json:"size,omitempty"`
	At          int64    `json:"at"`
}

// failedTransferState drives the inline retry pill beneath the top peer bar so
// transient send failures can be retried in one tap without re-picking files.
type failedTransferState struct {
	Title  string
	Reason string
	Retry  func()
}

func (a *airApp) reconnectingPeersTracked() []airpipe.PeerInfo {
	m := a.reconnectingPeers.Get()
	if len(m) == 0 {
		return nil
	}
	out := make([]airpipe.PeerInfo, 0, len(m))
	for _, p := range m {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Alias != out[j].Alias {
			return out[i].Alias < out[j].Alias
		}
		return out[i].ID.Hex() < out[j].ID.Hex()
	})
	return out
}

func (a *airApp) isPeerReconnectingTracked(hexID string) bool {
	if hexID == "" {
		return false
	}
	_, ok := a.reconnectingPeers.Get()[hexID]
	return ok
}

func (a *airApp) isPeerReconnectingUntracked(hexID string) bool {
	if hexID == "" {
		return false
	}
	_, ok := a.reconnectingPeers.GetUntracked()[hexID]
	return ok
}

// visibleTrustedPeersTracked returns online trusted peers followed by peers inside
// the 2.5s reconnect grace window so top-bar pills never flicker on brief network hops.
func (a *airApp) visibleTrustedPeersTracked() []airpipe.PeerInfo {
	online := a.trustedPeersTracked()
	reconn := a.reconnectingPeersTracked()
	if len(reconn) == 0 {
		return online
	}
	seen := make(map[string]bool, len(online))
	out := make([]airpipe.PeerInfo, 0, len(online)+len(reconn))
	for _, p := range online {
		seen[p.ID.Hex()] = true
		out = append(out, p)
	}
	for _, p := range reconn {
		if !seen[p.ID.Hex()] {
			out = append(out, p)
		}
	}
	return out
}

func (a *airApp) sleepingTrustedPeersTracked() []sleepingPeer {
	trustedMap := a.prefs.Get().TrustedPeers
	if len(trustedMap) == 0 {
		return nil
	}
	active := make(map[string]bool)
	for _, p := range a.trustedPeersTracked() {
		active[p.ID.Hex()] = true
	}
	for hexID := range a.reconnectingPeers.Get() {
		active[hexID] = true
	}
	out := make([]sleepingPeer, 0, len(trustedMap))
	for hexID, alias := range trustedMap {
		if active[hexID] {
			continue
		}
		if strings.TrimSpace(alias) == "" {
			alias = shortPeerCode(hexID)
		}
		out = append(out, sleepingPeer{HexID: hexID, Alias: alias})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Alias != out[j].Alias {
			return out[i].Alias < out[j].Alias
		}
		return out[i].HexID < out[j].HexID
	})
	return out
}

func (a *airApp) sleepingTrustedPeersUntracked() []sleepingPeer {
	trustedMap := a.prefs.GetUntracked().TrustedPeers
	if len(trustedMap) == 0 {
		return nil
	}
	active := make(map[string]bool)
	for _, p := range a.trustedPeersUntracked() {
		active[p.ID.Hex()] = true
	}
	for hexID := range a.reconnectingPeers.GetUntracked() {
		active[hexID] = true
	}
	out := make([]sleepingPeer, 0, len(trustedMap))
	for hexID, alias := range trustedMap {
		if active[hexID] {
			continue
		}
		if strings.TrimSpace(alias) == "" {
			alias = shortPeerCode(hexID)
		}
		out = append(out, sleepingPeer{HexID: hexID, Alias: alias})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Alias != out[j].Alias {
			return out[i].Alias < out[j].Alias
		}
		return out[i].HexID < out[j].HexID
	})
	return out
}

// resolveDormantTargetUntracked checks whether the currently selected peer (or sole
// trusted peer when no peer is online) is a trusted device in grace-reconnect or sleep
// mode, returning its hex ID and alias so manual sends can queue into the outbox.
func (a *airApp) resolveDormantTargetUntracked() (hexID, alias string, ok bool) {
	pr := a.prefs.GetUntracked()
	if len(pr.TrustedPeers) == 0 {
		return "", "", false
	}
	sel := a.selectedHex.GetUntracked()
	if sel != "" {
		// Ensure it is not already online.
		for _, p := range a.trustedPeersUntracked() {
			if p.ID.Hex() == sel {
				return "", "", false
			}
		}
		if name, trusted := pr.TrustedPeers[sel]; trusted {
			if strings.TrimSpace(name) == "" {
				name = shortPeerCode(sel)
			}
			return sel, name, true
		}
		return "", "", false
	}
	if len(a.trustedPeersUntracked()) > 0 || pr.ManualSingleTarget {
		return "", "", false
	}
	if len(pr.TrustedPeers) == 1 {
		for id, name := range pr.TrustedPeers {
			if strings.TrimSpace(name) == "" {
				name = shortPeerCode(id)
			}
			return id, name, true
		}
	}
	return "", "", false
}

func (a *airApp) hasDormantTargetTracked() bool {
	pr := a.prefs.Get()
	if len(pr.TrustedPeers) == 0 {
		return false
	}
	sel := a.selectedHex.Get()
	online := a.trustedPeersTracked()
	if sel != "" {
		for _, p := range online {
			if p.ID.Hex() == sel {
				return false
			}
		}
		_, trusted := pr.TrustedPeers[sel]
		return trusted
	}
	if len(online) > 0 || pr.ManualSingleTarget {
		return false
	}
	return len(pr.TrustedPeers) == 1
}

func (a *airApp) updateReconnectGrace(prevList, nextList []airpipe.PeerInfo) {
	if a.offline {
		return
	}
	nextSet := make(map[string]bool, len(nextList))
	for _, p := range nextList {
		nextSet[p.ID.Hex()] = true
	}

	// Remove peers that just came back online from the grace map.
	curGrace := a.reconnectingPeers.GetUntracked()
	if len(curGrace) > 0 {
		changed := false
		nextGrace := make(map[string]airpipe.PeerInfo, len(curGrace))
		for id, p := range curGrace {
			if nextSet[id] {
				changed = true
				continue
			}
			nextGrace[id] = p
		}
		if changed {
			a.reconnectingPeers.Set(nextGrace)
		}
	}

	// Add newly dropped explicitly trusted peers into the 2.5s grace window.
	trustedMap := a.prefs.GetUntracked().TrustedPeers
	for _, p := range prevList {
		hexID := p.ID.Hex()
		if nextSet[hexID] {
			continue
		}
		if _, trusted := trustedMap[hexID]; !trusted {
			continue
		}
		dropped := p
		a.reconnectingPeers.Update(func(m map[string]airpipe.PeerInfo) map[string]airpipe.PeerInfo {
			next := make(map[string]airpipe.PeerInfo, len(m)+1)
			for k, v := range m {
				next[k] = v
			}
			next[hexID] = dropped
			return next
		})
		gen := a.graceGen.Add(1)
		a.afterRoot(peerReconnectGraceDuration, func() {
			if a.shuttingDown.Load() {
				return
			}
			_ = gen
			a.reconnectingPeers.Update(func(m map[string]airpipe.PeerInfo) map[string]airpipe.PeerInfo {
				if _, exists := m[hexID]; !exists {
					return m
				}
				next := make(map[string]airpipe.PeerInfo, len(m))
				for k, v := range m {
					if k != hexID {
						next[k] = v
					}
				}
				return next
			})
		})
	}
}

func (a *airApp) enqueueOutboxText(targetHex, targetAlias, text string) {
	item := outboxItem{
		ID:          "ob-" + airpipe.RandomHex(6),
		TargetHex:   targetHex,
		TargetAlias: targetAlias,
		Kind:        "text",
		Text:        text,
		Title:       singleLinePreview(text, 48),
		At:          time.Now().Unix(),
	}
	a.outbox.Update(func(cur []outboxItem) []outboxItem {
		return append([]outboxItem{item}, cur...)
	})
	a.haptic(core.HapticSuccess)
	a.flashComposerSent()
}

func (a *airApp) enqueueOutboxFiles(targetHex, targetAlias string, paths []string, totalSize int64) {
	if len(paths) == 0 {
		return
	}
	title := filepath.Base(paths[0])
	if len(paths) > 1 {
		title = locales.BatchFilesTitle(a.cx, title, fmt.Sprintf("%d", len(paths)))
	}
	item := outboxItem{
		ID:          "ob-" + airpipe.RandomHex(6),
		TargetHex:   targetHex,
		TargetAlias: targetAlias,
		Kind:        "files",
		Paths:       slices.Clone(paths),
		Title:       title,
		Size:        totalSize,
		At:          time.Now().Unix(),
	}
	a.outbox.Update(func(cur []outboxItem) []outboxItem {
		return append([]outboxItem{item}, cur...)
	})
	a.haptic(core.HapticSuccess)
	a.flashComposerSent()
}

func (a *airApp) cancelOutboxItem(id string) {
	if id == "" {
		return
	}
	a.outbox.Update(func(cur []outboxItem) []outboxItem {
		next := make([]outboxItem, 0, len(cur))
		for _, it := range cur {
			if it.ID != id {
				next = append(next, it)
			}
		}
		return next
	})
	a.haptic(core.HapticSelection)
}

func (a *airApp) flushOutboxForOnlinePeers(list []airpipe.PeerInfo) {
	if len(list) == 0 || a.currentBus() == nil {
		return
	}
	cur := a.outbox.GetUntracked()
	if len(cur) == 0 {
		return
	}
	onlineByHex := make(map[string]airpipe.PeerInfo, len(list))
	for _, p := range list {
		// Wait until peer either doesn't advertise trust info (legacy) or explicitly trusts us.
		if p.HasTrustInfo && !p.TrustsMe {
			continue
		}
		onlineByHex[p.ID.Hex()] = p
	}
	if len(onlineByHex) == 0 {
		return
	}
	var ready []outboxItem
	var remaining []outboxItem
	for _, it := range cur {
		if _, ok := onlineByHex[it.TargetHex]; ok {
			ready = append(ready, it)
		} else {
			remaining = append(remaining, it)
		}
	}
	if len(ready) == 0 {
		return
	}
	a.outbox.Set(remaining)
	// Deliver in chronological FIFO order (oldest first).
	for i := len(ready) - 1; i >= 0; i-- {
		it := ready[i]
		peer := onlineByHex[it.TargetHex]
		switch it.Kind {
		case "text":
			a.pushTextToTarget(peer.ID, peer.Alias, it.Text, true, false)
		case "files":
			a.sendLocalPathsToTarget(peer.ID, peer.Alias, it.Paths)
		}
	}
}
