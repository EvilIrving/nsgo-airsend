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

// requireTrustEnabled reports whether strict privacy mode ("Only receive from trusted devices")
// is enabled. Default is false: untrusted nearby devices are visible and directly usable
// with one-tap acceptance on the receiver, while trusted devices enjoy zero-confirm privileges.
func (p prefs) requireTrustEnabled() bool {
	return p.RequireTrust != nil && *p.RequireTrust
}

func (p prefs) trustedDirectSendEnabled() bool {
	return p.TrustedDirectSend == nil || *p.TrustedDirectSend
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

// canAcceptPeer is called from airpipe network goroutines to decide whether incoming frames
// auto-accept silently (0-tap privilege for trusted devices or temporary open window).
// Untrusted peers return false so airpipe routes their FrameTransferOffer to the 1-tap UI prompt
// and blocks unsolicited silent clipboard/disk writes.
func (a *airApp) canAcceptPeer(peer airpipe.PeerInfo) bool {
	if a.isTempOpenReceiveActive() {
		return true
	}
	a.trustMu.RLock()
	trusted := a.trustedSnap[peer.ID.Hex()]
	a.trustMu.RUnlock()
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
	a.afterRoot(d, func() {
		if a.shuttingDown.Load() || a.tempOpenGen.Load() != gen {
			return
		}
		a.disableTempOpenReceive()
	})
	a.haptic(core.HapticSelection)
	a.startLiveCountdownTicker()
	if b := a.currentBus(); b != nil {
		b.NotifyHelloUpdate()
	}
	a.onPeersUpdated(a.peers.GetUntracked())
}

func (a *airApp) disableTempOpenReceive() {
	a.tempOpenGen.Add(1)
	a.tempOpenUntilUnix.Store(0)
	a.tempOpenUntil.Set(0)
	a.haptic(core.HapticSelection)
	if b := a.currentBus(); b != nil {
		b.NotifyHelloUpdate()
	}
	a.onPeersUpdated(a.peers.GetUntracked())
}

func (a *airApp) isExplicitlyTrustedPeer(peer airpipe.PeerInfo) bool {
	return a.trustsPeerNodeID(peer.ID)
}

func (a *airApp) trustsPeerNodeID(id airpipe.NodeID) bool {
	a.trustMu.RLock()
	trusted := a.trustedSnap[id.Hex()]
	a.trustMu.RUnlock()
	return trusted
}

func (a *airApp) isExplicitlyTrustedTracked(hexID string) bool {
	_, ok := a.prefs.Get().TrustedPeers[hexID]
	return ok
}

func (a *airApp) isExplicitlyTrustedUntracked(hexID string) bool {
	_, ok := a.prefs.GetUntracked().TrustedPeers[hexID]
	return ok
}

func filterExplicitTrusted(list []airpipe.PeerInfo, trusted map[string]string) []airpipe.PeerInfo {
	if len(list) == 0 || len(trusted) == 0 {
		return nil
	}
	out := make([]airpipe.PeerInfo, 0, len(list))
	for _, p := range list {
		if _, ok := trusted[p.ID.Hex()]; ok {
			out = append(out, p)
		}
	}
	return out
}

func (a *airApp) explicitTrustedPeersTracked() []airpipe.PeerInfo {
	return filterExplicitTrusted(a.peers.Get(), a.prefs.Get().TrustedPeers)
}

func (a *airApp) explicitTrustedPeersUntracked() []airpipe.PeerInfo {
	return filterExplicitTrusted(a.peers.GetUntracked(), a.prefs.GetUntracked().TrustedPeers)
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

func sortPeersTrustedFirst(all []airpipe.PeerInfo, trusted map[string]string) []airpipe.PeerInfo {
	if len(all) <= 1 || len(trusted) == 0 {
		return all
	}
	out := make([]airpipe.PeerInfo, 0, len(all))
	for _, p := range all {
		if _, ok := trusted[p.ID.Hex()]; ok {
			out = append(out, p)
		}
	}
	for _, p := range all {
		if _, ok := trusted[p.ID.Hex()]; !ok {
			out = append(out, p)
		}
	}
	return out
}

func (a *airApp) trustedPeersTracked() []airpipe.PeerInfo {
	all := a.peers.Get()
	p := a.prefs.Get()
	if a.isTempOpenReceiveTracked() || !p.requireTrustEnabled() {
		return sortPeersTrustedFirst(all, p.TrustedPeers)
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
	p := a.prefs.GetUntracked()
	if a.isTempOpenReceiveActive() || !p.requireTrustEnabled() {
		return sortPeersTrustedFirst(all, p.TrustedPeers)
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
	strict := p.requireTrustEnabled()
	sel := a.selectedHex.Get()
	ignored := a.ignoredPeers.Get()
	activeOfferPeers := map[string]bool{}
	for _, of := range a.pendingOffers.Get() {
		activeOfferPeers[of.PeerHex] = true
	}
	out := make([]airpipe.PeerInfo, 0, len(all))
	for _, peer := range all {
		hexID := peer.ID.Hex()
		if _, ok := p.TrustedPeers[hexID]; ok {
			continue
		}
		if ignored[hexID] || activeOfferPeers[hexID] {
			continue
		}
		// Never auto-trust or nag on mere LAN discovery. Only surface the manual trust action bar when:
		// 1. The user proactively selected this untrusted peer pill (`sel == hexID`),
		// 2. The remote user already manually triggered trust on their device (`peer.TrustsMe`), or
		// 3. Strict mode ("Only receive from trusted devices") is enabled (hiding untrusted pills from top bar).
		if !strict && !peer.TrustsMe && sel != hexID {
			continue
		}
		out = append(out, peer)
	}
	return out
}

func (a *airApp) wasUnpairedInSession(hexID string) bool {
	a.trustMu.RLock()
	v := a.unpairedInSession[hexID]
	a.trustMu.RUnlock()
	return v
}

func (a *airApp) isPeerOfferMuted(hexID string) bool {
	a.trustMu.RLock()
	v := a.mutedOfferPeers[hexID]
	a.trustMu.RUnlock()
	return v
}

func (a *airApp) recordPeerOfferDecline(hexID string) {
	if hexID == "" {
		return
	}
	a.trustMu.Lock()
	if a.offerDeclineCount == nil {
		a.offerDeclineCount = map[string]int{}
	}
	if a.mutedOfferPeers == nil {
		a.mutedOfferPeers = map[string]bool{}
	}
	a.offerDeclineCount[hexID]++
	if a.offerDeclineCount[hexID] >= 2 {
		a.mutedOfferPeers[hexID] = true
	}
	a.trustMu.Unlock()
}

func (a *airApp) trustPeer(hexID, alias string) {
	if hexID == "" {
		return
	}
	if strings.TrimSpace(alias) == "" {
		alias = shortPeerCode(hexID)
	}
	a.trustMu.Lock()
	delete(a.unpairedInSession, hexID)
	delete(a.mutedOfferPeers, hexID)
	delete(a.offerDeclineCount, hexID)
	a.trustMu.Unlock()
	a.prefs.Update(func(p prefs) prefs {
		next := make(map[string]string, len(p.TrustedPeers)+1)
		maps.Copy(next, p.TrustedPeers)
		next[hexID] = alias
		p.TrustedPeers = next
		return p
	})
	a.syncTrustSnapshot(a.prefs.GetUntracked())
	a.ignoredPeers.Update(func(m map[string]bool) map[string]bool {
		if !m[hexID] {
			return m
		}
		next := maps.Clone(m)
		delete(next, hexID)
		return next
	})
	a.cx.CloseNotification("trust-req-" + hexID)
	a.haptic(core.HapticSuccess)
	if b := a.currentBus(); b != nil {
		b.NotifyHelloUpdate()
	}
	a.onPeersUpdated(a.peers.GetUntracked())
}

func (a *airApp) requestPairPeer(hexID, alias string) {
	a.trustPeer(hexID, alias)
}

func (a *airApp) untrustPeer(hexID string) {
	if hexID == "" {
		return
	}
	a.trustMu.Lock()
	if a.unpairedInSession == nil {
		a.unpairedInSession = map[string]bool{}
	}
	a.unpairedInSession[hexID] = true
	a.trustMu.Unlock()
	a.cx.CloseNotification("trust-req-" + hexID)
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
	a.syncTrustSnapshot(a.prefs.GetUntracked())
	if a.selectedHex.GetUntracked() == hexID {
		a.selectedHex.Set("")
	}
	if b := a.currentBus(); b != nil {
		b.NotifyHelloUpdate()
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

func (a *airApp) peerDisplayLabel(peer airpipe.PeerInfo) string {
	dup := 0
	for _, p := range a.peers.GetUntracked() {
		if p.Alias == peer.Alias {
			dup++
		}
	}
	if dup > 1 {
		return fmt.Sprintf("%s · %s", peer.Alias, shortPeerCode(peer.ID.Hex()))
	}
	return peer.Alias
}

func (a *airApp) renderUntrustedBanner(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	bannerKey := core.NewMemo(cx, func() string {
		now := a.liveNowTick.Get()
		if cur := time.Now().Unix(); cur > now {
			now = cur
		}
		if until := a.tempOpenUntil.Get(); until > now {
			rem := max(1, int((until-now+59)/60))
			return fmt.Sprintf("open:%d", rem)
		}
		pending := a.untrustedPeersTracked()
		if len(pending) == 0 {
			return ""
		}
		sel := a.selectedHex.Get()
		peer := pending[0]
		matched := false
		for _, cand := range pending {
			if cand.TrustsMe {
				peer = cand
				matched = true
				break
			}
		}
		if !matched && sel != "" {
			for _, cand := range pending {
				if cand.ID.Hex() == sel {
					peer = cand
					break
				}
			}
		}
		modeTag := "strict"
		if peer.TrustsMe {
			modeTag = "req"
		} else if !a.prefs.Get().requireTrustEnabled() {
			modeTag = "manual"
		}
		return "trust:" + peer.ID.Hex() + ":" + peer.Alias + ":" + modeTag
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		key := bannerKey.Get()
		if key == "" {
			return nil
		}
		now := time.Now().Unix()
		if until := a.tempOpenUntil.GetUntracked(); until > now {
			rem := max(1, int((until-now+59)/60))
			return core.View{
				TestID: "banner-temp-open",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Padding:      core.Symmetric(6, 10),
					CornerRadius: 10,
					BorderCurve:  core.BorderCurveContinuous,
					BorderWidth:  1,
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  ui.TintsOf(cx).Accent().Over(colors.Surface()),
						BorderColor: colors.Accent().Faded(0.45),
					}
				},
				Children: []core.Node{
					ui.IconOf(lucide.Wifi, 14, colors.Accent),
					core.Text{
						ContentFunc: func() string { return locales.TempOpenActiveLabel(cx, fmt.Sprintf("%d", rem)) },
						MaxLines:    1,
						Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightMedium, FontVariant: core.FontTabularNums, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						StyleFunc:   ui.Colored(colors.Text),
					},
					modernBtn(cx, m, modernBtnSpec{
						TestID:   "btn-temp-open-close",
						Variant:  modernBtnSecondary,
						TextFunc: func() string { return locales.TempOpenCloseBtn(cx) },
						OnPress:  a.disableTempOpenReceive,
					}),
				},
			}
		}
		pending := core.Untracked(cx, a.untrustedPeersTracked)
		if len(pending) == 0 {
			return nil
		}
		sel := a.selectedHex.GetUntracked()
		peer := pending[0]
		matched := false
		for _, cand := range pending {
			if cand.TrustsMe {
				peer = cand
				matched = true
				break
			}
		}
		if !matched && sel != "" {
			for _, cand := range pending {
				if cand.ID.Hex() == sel {
					peer = cand
					break
				}
			}
		}
		hexID := peer.ID.Hex()
		label := a.peerDisplayLabel(peer)
		bannerTitle := func() string {
			if peer.TrustsMe {
				return locales.TrustRequestPeerTitle(cx, label)
			}
			if !a.prefs.Get().requireTrustEnabled() {
				return locales.TrustManualPeerTitle(cx, label)
			}
			return locales.TrustNewPeerTitle(cx, label)
		}
		bannerPadV := core.Points(5)
		if m.touch {
			bannerPadV = 0
		}
		return core.View{
			TestID: "banner-trust-" + hexID,
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          7,
				Padding:      core.Edges{Top: bannerPadV, Bottom: bannerPadV, Left: 10, Right: 4},
				CornerRadius: 10,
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
				ui.IconOf(peerIcon(peer), 14, func() core.Color {
					if peer.TrustsMe {
						return colors.Accent()
					}
					return colors.Muted()
				}),
				core.Text{
					ContentFunc: bannerTitle,
					MaxLines:    1,
					Style:       core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightMedium, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc:   ui.Colored(colors.Text),
				},
				modernBtn(cx, m, modernBtnSpec{
					TestID:  "btn-trust-" + hexID,
					Variant: modernBtnPrimary,
					TextFunc: func() string {
						if peer.TrustsMe {
							return locales.PairAcceptBtn(cx)
						}
						return locales.TrustBtn(cx)
					},
					OnPress: func() {
						if peer.TrustsMe {
							a.trustPeer(hexID, peer.Alias)
						} else {
							a.requestPairPeer(hexID, peer.Alias)
						}
					},
				}),
				tactileIconButton(
					cx,
					m,
					"btn-ignore-"+hexID,
					lucide.X,
					func() string { return locales.IgnoreBtn(cx) },
					func() { a.ignorePeerSession(hexID) },
				),
			},
		}
	})
}

func (a *airApp) renderConnectedPeersTrustList(cx *core.Scope, m uiMetrics, peers []airpipe.PeerInfo) core.Node {
	colors := ui.ColorsOf(cx)
	trusted := a.prefs.Get().TrustedPeers
	aliasCounts := make(map[string]int, len(peers))
	for _, p := range peers {
		aliasCounts[p.Alias]++
	}
	rowMinH := core.Points(26)
	if m.touch {
		rowMinH = 38
	}
	rows := make([]core.Node, 0, len(peers)+1)
	rows = append(rows, core.Text{
		ContentFunc: func() string { return locales.ConnectedPeersLabel(cx) },
		Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightMedium},
		StyleFunc:   ui.Colored(colors.Muted),
	})
	for _, p := range peers {
		peer := p
		hexID := peer.ID.Hex()
		_, isTrusted := trusted[hexID]
		display := peer.Alias
		if aliasCounts[peer.Alias] > 1 {
			display = peer.Alias + " · " + shortPeerCode(hexID)
		}
		meta := pairLinkBadgeLabel(cx, airpipe.PeerLinkKind(peer))
		if meta == "" {
			meta = formatRTT(peer.RTT)
		}

		var trailing []core.Node
		if isTrusted {
			trailing = append(trailing,
				core.Text{
					ContentFunc: func() string { return locales.PeerTrustedBadge(cx) },
					MaxLines:    1,
					Style:       core.Style{FontSize: m.subSize - 1, FontWeight: core.FontWeightMedium},
					StyleFunc:   ui.Colored(colors.Muted),
				},
				tactileIconButton(
					cx,
					m,
					"btn-untrust-"+hexID,
					lucide.Trash,
					func() string { return locales.UntrustBtn(cx) },
					func() { a.untrustPeer(hexID) },
				),
			)
		} else {
			trailing = append(trailing, modernBtn(cx, m, modernBtnSpec{
				TestID:    "btn-settings-trust-" + hexID,
				Variant:   modernBtnPrimary,
				StackSafe: true,
				TextFunc:  func() string { return locales.TrustBtn(cx) },
				OnPress:   func() { a.requestPairPeer(hexID, peer.Alias) },
			}))
		}

		rowChildren := []core.Node{
			renderPeerStatusDot(cx, peer, 6),
			core.Text{
				Content:   display,
				MaxLines:  1,
				Style:     core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightMedium, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				StyleFunc: ui.Colored(colors.Text),
			},
		}
		if meta != "" {
			rowChildren = append(rowChildren, core.Text{
				Content:   meta,
				MaxLines:  1,
				Style:     core.Style{FontSize: m.subSize - 1, FontVariant: core.FontTabularNums, FlexShrink: core.NoShrink},
				StyleFunc: ui.Colored(colors.Muted),
			})
		}
		rowChildren = append(rowChildren, core.View{Style: core.Style{FlexGrow: 1}})
		rowChildren = append(rowChildren, trailing...)
		rows = append(rows, core.View{
			TestID:   "connected-peer-" + hexID,
			Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, MinHeight: core.Pt(rowMinH)},
			Children: rowChildren,
		})
	}
	return core.View{Style: core.Style{Gap: 4}, Children: rows}
}

func (a *airApp) renderTrustedDevicesList(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		trusted := a.prefs.Get().TrustedPeers
		if len(trusted) == 0 {
			return nil
		}
		online := map[string]bool{}
		for _, p := range a.peers.Get() {
			online[p.ID.Hex()] = true
		}
		type entry struct {
			hexID string
			alias string
		}
		items := make([]entry, 0, len(trusted))
		for id, name := range trusted {
			if online[id] {
				continue
			}
			items = append(items, entry{hexID: id, alias: name})
		}
		if len(items) == 0 {
			return nil
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].alias != items[j].alias {
				return items[i].alias < items[j].alias
			}
			return items[i].hexID < items[j].hexID
		})
		aliasCounts := make(map[string]int, len(items))
		for _, it := range items {
			aliasCounts[it.alias]++
		}
		rowMinH := core.Points(26)
		if m.touch {
			rowMinH = 36
		}
		rows := make([]core.Node, 0, len(items)+1)
		rows = append(rows, core.Text{
			ContentFunc: func() string { return locales.TrustedDevicesLabel(cx) },
			Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightMedium},
			StyleFunc:   ui.Colored(colors.Muted),
		})
		for _, it := range items {
			hexID := it.hexID
			display := it.alias
			if aliasCounts[it.alias] > 1 {
				display = fmt.Sprintf("%s · %s", it.alias, shortPeerCode(hexID))
			}
			rows = append(rows, core.View{
				TestID: "trusted-row-" + hexID,
				Style:  core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, MinHeight: core.Pt(rowMinH)},
				Children: []core.Node{
					core.Text{
						Content:   display,
						MaxLines:  1,
						Style:     core.Style{FontSize: m.bodySize, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						StyleFunc: ui.Colored(colors.Text),
					},
					tactileIconButton(
						cx,
						m,
						"btn-untrust-"+hexID,
						lucide.Trash,
						func() string { return locales.UntrustBtn(cx) },
						func() { a.untrustPeer(hexID) },
					),
				},
			})
		}
		return core.View{Style: core.Style{Gap: 4}, Children: rows}
	})
}
