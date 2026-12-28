package main

import (
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
	"work.onecat.airsend/locales"
)

func (p prefs) requireTrustEnabled() bool {
	return p.RequireTrust == nil || *p.RequireTrust
}

func (a *airApp) syncTrustSnapshot(p prefs) {
	a.trustMu.Lock()
	a.requireTrustSnap = p.requireTrustEnabled()
	a.trustedSnap = make(map[string]bool, len(p.TrustedPeers))
	for hexID := range p.TrustedPeers {
		a.trustedSnap[hexID] = true
	}
	a.trustMu.Unlock()
}

// canAcceptPeer is called from airpipe network goroutines to enforce trusted-circle
// isolation at the protocol layer before any clipboard write or disk staging occurs.
func (a *airApp) canAcceptPeer(peer airpipe.PeerInfo) bool {
	if a.isTempOpenReceiveActive() {
		return true
	}
	a.trustMu.RLock()
	req := a.requireTrustSnap
	trusted := a.trustedSnap[peer.ID.Hex()]
	a.trustMu.RUnlock()
	if !req {
		return true
	}
	return trusted
}

func (a *airApp) isTempOpenReceiveActive() bool {
	until := a.tempOpenUntilUnix.Load()
	return until > 0 && time.Now().Unix() < until
}

func (a *airApp) isTempOpenReceiveTracked() bool {
	until := a.tempOpenUntil.Get()
	return until > 0 && time.Now().Unix() < until
}

func (a *airApp) enableTempOpenReceive(d time.Duration) {
	if d <= 0 {
		a.disableTempOpenReceive()
		return
	}
	until := time.Now().Add(d).Unix()
	a.tempOpenUntilUnix.Store(until)
	a.tempOpenUntil.Set(until)
	gen := a.tempOpenGen.Add(1)
	a.cx.AfterFunc(d, func() {
		if a.shuttingDown.Load() || a.tempOpenGen.Load() != gen {
			return
		}
		a.disableTempOpenReceive()
	})
	a.haptic(core.HapticSelection)
	a.onPeersUpdated(a.peers.GetUntracked())
}

func (a *airApp) disableTempOpenReceive() {
	a.tempOpenGen.Add(1)
	a.tempOpenUntilUnix.Store(0)
	a.tempOpenUntil.Set(0)
	a.haptic(core.HapticSelection)
	a.onPeersUpdated(a.peers.GetUntracked())
}

func (a *airApp) isPeerTrustedTracked(hexID string) bool {
	if a.isTempOpenReceiveTracked() {
		return true
	}
	p := a.prefs.Get()
	if !p.requireTrustEnabled() {
		return true
	}
	_, ok := p.TrustedPeers[hexID]
	return ok
}

func (a *airApp) isPeerTrustedUntracked(hexID string) bool {
	if a.isTempOpenReceiveActive() {
		return true
	}
	p := a.prefs.GetUntracked()
	if !p.requireTrustEnabled() {
		return true
	}
	_, ok := p.TrustedPeers[hexID]
	return ok
}

func (a *airApp) trustedPeersTracked() []airpipe.PeerInfo {
	all := a.peers.Get()
	if a.isTempOpenReceiveTracked() {
		return all
	}
	p := a.prefs.Get()
	if !p.requireTrustEnabled() {
		return all
	}
	out := make([]airpipe.PeerInfo, 0, len(all))
	for _, peer := range all {
		if _, ok := p.TrustedPeers[peer.ID.Hex()]; ok {
			out = append(out, peer)
		}
	}
	return out
}

func (a *airApp) trustedPeersUntracked() []airpipe.PeerInfo {
	all := a.peers.GetUntracked()
	if a.isTempOpenReceiveActive() {
		return all
	}
	p := a.prefs.GetUntracked()
	if !p.requireTrustEnabled() {
		return all
	}
	out := make([]airpipe.PeerInfo, 0, len(all))
	for _, peer := range all {
		if _, ok := p.TrustedPeers[peer.ID.Hex()]; ok {
			out = append(out, peer)
		}
	}
	return out
}

func (a *airApp) untrustedPeersTracked() []airpipe.PeerInfo {
	if a.isTempOpenReceiveTracked() {
		return nil
	}
	all := a.peers.Get()
	p := a.prefs.Get()
	if !p.requireTrustEnabled() {
		return nil
	}
	ignored := a.ignoredPeers.Get()
	out := make([]airpipe.PeerInfo, 0, len(all))
	for _, peer := range all {
		hexID := peer.ID.Hex()
		if _, ok := p.TrustedPeers[hexID]; ok {
			continue
		}
		if ignored[hexID] {
			continue
		}
		out = append(out, peer)
	}
	return out
}

func (a *airApp) trustPeer(hexID, alias string) {
	if hexID == "" {
		return
	}
	if strings.TrimSpace(alias) == "" {
		alias = shortPeerCode(hexID)
	}
	a.prefs.Update(func(p prefs) prefs {
		next := make(map[string]string, len(p.TrustedPeers)+1)
		maps.Copy(next, p.TrustedPeers)
		next[hexID] = alias
		p.TrustedPeers = next
		return p
	})
	a.ignoredPeers.Update(func(m map[string]bool) map[string]bool {
		if !m[hexID] {
			return m
		}
		next := maps.Clone(m)
		delete(next, hexID)
		return next
	})
	a.haptic(core.HapticSuccess)
	a.onPeersUpdated(a.peers.GetUntracked())
}

func (a *airApp) untrustPeer(hexID string) {
	if hexID == "" {
		return
	}
	a.prefs.Update(func(p prefs) prefs {
		if _, ok := p.TrustedPeers[hexID]; !ok {
			return p
		}
		next := maps.Clone(p.TrustedPeers)
		delete(next, hexID)
		p.TrustedPeers = next
		if p.LastTargetHex == hexID {
			p.LastTargetHex = ""
		}
		return p
	})
	if a.selectedHex.GetUntracked() == hexID {
		a.selectedHex.Set("")
	}
	a.haptic(core.HapticSelection)
}

func (a *airApp) ignorePeerSession(hexID string) {
	if hexID == "" {
		return
	}
	a.ignoredPeers.Update(func(m map[string]bool) map[string]bool {
		next := make(map[string]bool, len(m)+1)
		maps.Copy(next, m)
		next[hexID] = true
		return next
	})
	a.haptic(core.HapticSelection)
}

func shortPeerCode(hexID string) string {
	if len(hexID) >= 4 {
		return strings.ToUpper(hexID[:4])
	}
	return strings.ToUpper(hexID)
}

func (a *airApp) renderUntrustedBanner(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		now := time.Now().Unix()
		if until := a.tempOpenUntil.Get(); until > now {
			rem := max(1, int((until-now+59)/60))
			return core.View{
				TestID: "banner-temp-open",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Padding:      core.Symmetric(8, 12),
					CornerRadius: 12,
					BorderCurve:  core.BorderCurveContinuous,
					BorderWidth:  1,
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  ui.TintsOf(cx).Accent().Over(colors.Surface()),
						BorderColor: colors.Accent(),
					}
				},
				Children: []core.Node{
					ui.IconOf(lucide.Wifi, 15, colors.Accent),
					core.Text{
						ContentFunc: func() string { return locales.TempOpenActiveLabel(cx, fmt.Sprintf("%d", rem)) },
						MaxLines:    1,
						Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightMedium, FontVariant: core.FontTabularNums, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						StyleFunc:   ui.Colored(colors.Text),
					},
					ui.Button{
						TestID:   "btn-temp-open-close",
						Variant:  ui.ButtonSecondary,
						Size:     ui.SizeSmall,
						TextFunc: func() string { return locales.TempOpenCloseBtn(cx) },
						OnPress:  a.disableTempOpenReceive,
					},
				},
			}
		}
		pending := a.untrustedPeersTracked()
		if len(pending) == 0 {
			return nil
		}
		peer := pending[0]
		hexID := peer.ID.Hex()
		label := fmt.Sprintf("%s · %s", peer.Alias, shortPeerCode(hexID))
		return core.View{
			TestID: "banner-trust-" + hexID,
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          8,
				Padding:      core.Symmetric(8, 12),
				CornerRadius: 12,
				BorderCurve:  core.BorderCurveContinuous,
				BorderWidth:  1,
			},
			StyleFunc: func() core.Style {
				return core.Style{
					Background:  colors.Surface(),
					BorderColor: colors.Border(),
				}
			},
			Children: []core.Node{
				ui.IconOf(peerIcon(peer), 16, colors.Accent),
				core.Text{
					ContentFunc: func() string { return locales.TrustNewPeerTitle(cx, label) },
					MaxLines:    1,
					Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightMedium, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc:   ui.Colored(colors.Text),
				},
				ui.Button{
					TestID:   "btn-trust-" + hexID,
					Variant:  ui.ButtonPrimary,
					Size:     ui.SizeSmall,
					TextFunc: func() string { return locales.TrustBtn(cx) },
					OnPress:  func() { a.trustPeer(hexID, peer.Alias) },
				},
				ui.Button{
					TestID:   "btn-ignore-" + hexID,
					Variant:  ui.ButtonSecondary,
					Size:     ui.SizeSmall,
					TextFunc: func() string { return locales.IgnoreBtn(cx) },
					OnPress:  func() { a.ignorePeerSession(hexID) },
				},
			},
		}
	})
}

func (a *airApp) renderTrustedDevicesList(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		trusted := a.prefs.Get().TrustedPeers
		if len(trusted) == 0 {
			return nil
		}
		type entry struct {
			hexID string
			alias string
		}
		items := make([]entry, 0, len(trusted))
		for id, name := range trusted {
			items = append(items, entry{hexID: id, alias: name})
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].alias != items[j].alias {
				return items[i].alias < items[j].alias
			}
			return items[i].hexID < items[j].hexID
		})
		rows := make([]core.Node, 0, len(items)+1)
		rows = append(rows, core.Text{
			ContentFunc: func() string { return locales.TrustedDevicesLabel(cx) },
			Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightMedium},
			StyleFunc:   ui.Colored(colors.Muted),
		})
		for _, it := range items {
			hexID := it.hexID
			display := fmt.Sprintf("%s · %s", it.alias, shortPeerCode(hexID))
			rows = append(rows, core.View{
				TestID: "trusted-row-" + hexID,
				Style:  core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
				Children: []core.Node{
					core.Text{
						Content:   display,
						MaxLines:  1,
						Style:     core.Style{FontSize: m.subSize, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						StyleFunc: ui.Colored(colors.Text),
					},
					ui.IconButton{
						TestID:    "btn-untrust-" + hexID,
						Icon:      lucide.Trash,
						Size:      26,
						LabelFunc: func() string { return locales.UntrustBtn(cx) },
						OnPress:   func() { a.untrustPeer(hexID) },
					},
				},
			})
		}
		return core.View{Style: core.Style{Gap: 6}, Children: rows}
	})
}
