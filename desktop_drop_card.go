package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/locales"
)

const (
	portalEdgeMarginPt       = 18
	portalMinDragDistancePt  = 36
	portalEdgeDwellTime      = 120 * time.Millisecond
	portalReceiveStayFile    = 18 * time.Second
	portalReceiveStayLink    = 10 * time.Second
	portalSentConfirmStay    = 1150 * time.Millisecond
	portalDropReleaseHide    = 1400 * time.Millisecond
	portalHoverLeaveHide     = 2600 * time.Millisecond
	portalMaxPeerDropTargets = 4
	portalNotchMinInsetPt    = 30
)

type dropCardState struct {
	Title     string
	Meta      string
	Kind      string // "image", "video", "file", "batch", "link"
	ThumbPath string
	Paths     []string
	OpenPath  string
	URL       string
}

type largeClipPromptState struct {
	Paths       []string
	FileName    string
	TotalSize   int64
	TargetLabel string
}

// inspectDragPasteboard is a hook over platformDragPasteboardState so unit tests can
// deterministically verify anti-misfire behavior (window drag vs. real file drag).
var inspectDragPasteboard = platformDragPasteboardState

// portalEdgeIntent filters accidental edge sweeps, window title-bar drags, and browser
// tab splits using drag-distance hysteresis (>= 36pt), dwell timing (>= 120ms), and
// macOS NSDragPboard transferable-payload verification.
type portalEdgeIntent struct {
	downActive        bool
	downOrigin        core.Point
	downDragSupported bool
	downDragCount     int64
	edgeEntered       bool
	edgeEnterAt       time.Duration
}

func (p *portalEdgeIntent) Reset() {
	p.downActive = false
	p.downDragSupported = false
	p.downDragCount = 0
	p.edgeEntered = false
	p.edgeEnterAt = 0
}

func (p *portalEdgeIntent) Feed(osKind core.OS, ev core.PointerEvent, monitors []core.DisplayInfo) bool {
	switch ev.Kind {
	case core.PointerDown:
		p.downActive = true
		p.downOrigin = ev.Point
		p.downDragSupported, p.downDragCount, _ = inspectDragPasteboard()
		p.edgeEntered = false
		p.edgeEnterAt = 0
		return false
	case core.PointerUp:
		p.Reset()
		return false
	case core.PointerDrag:
		if !p.downActive {
			// Some OS hooks deliver drag directly without a prior PointerDown.
			p.downActive = true
			p.downOrigin = ev.Point
			p.downDragSupported, p.downDragCount, _ = inspectDragPasteboard()
		}
		dx := float64(ev.Point.X - p.downOrigin.X)
		dy := float64(ev.Point.Y - p.downOrigin.Y)
		if math.Hypot(dx, dy) < portalMinDragDistancePt {
			p.edgeEntered = false
			return false
		}
		if !pointerHitsPortalEdge(osKind, ev.Point, monitors) {
			p.edgeEntered = false
			return false
		}
		supported, curCnt, hasPayload := inspectDragPasteboard()
		if !supported {
			// Never pop an edge drop island on raw pointer movement without verified OS drag-pasteboard
			// state; otherwise dragging scrollbars, snapping windows, or selecting text near the right
			// screen edge on Windows / X11 triggers false popups under the cursor.
			p.edgeEntered = false
			return false
		}
		if !hasPayload || (p.downDragSupported && curCnt == p.downDragCount) {
			p.edgeEntered = false
			return false
		}
		if !p.edgeEntered {
			p.edgeEntered = true
			p.edgeEnterAt = ev.Time
			return false
		}
		return ev.Time-p.edgeEnterAt >= portalEdgeDwellTime
	default:
		return false
	}
}

func desktopPortalDockForOS(osKind core.OS) core.PanelDock {
	if osKind == core.OSMacOS {
		return core.PanelDock{Edge: core.PlaceTop, Margin: 8}
	}
	return core.PanelDock{Edge: core.PlaceRight, Margin: 0}
}

func desktopPrimaryDisplay(monitors []core.DisplayInfo) (core.DisplayInfo, bool) {
	for _, mon := range monitors {
		if mon.Main && mon.Frame.Size.Width > 0 && mon.Frame.Size.Height > 0 {
			return mon, true
		}
	}
	for _, mon := range monitors {
		if mon.Frame.Size.Width > 0 && mon.Frame.Size.Height > 0 {
			return mon, true
		}
	}
	return core.DisplayInfo{}, false
}

func desktopMonitorAt(pt *core.Point, monitors []core.DisplayInfo) (core.DisplayInfo, bool) {
	if pt != nil {
		for _, mon := range monitors {
			f := mon.Frame
			if f.Size.Width <= 0 || f.Size.Height <= 0 {
				continue
			}
			if pt.X >= f.Origin.X-4 && pt.X <= f.Origin.X+f.Size.Width+4 &&
				pt.Y >= f.Origin.Y-4 && pt.Y <= f.Origin.Y+f.Size.Height+4 {
				return mon, true
			}
		}
	}
	return desktopPrimaryDisplay(monitors)
}

func desktopNotchTopInsetForMonitor(osKind core.OS, mon core.DisplayInfo) core.Points {
	if osKind != core.OSMacOS || mon.Frame.Size.Width <= 0 || mon.Frame.Size.Height <= 0 {
		return 0
	}
	topInset := mon.VisibleFrame.Origin.Y - mon.Frame.Origin.Y
	if topInset >= portalNotchMinInsetPt {
		return topInset
	}
	return 0
}

// desktopNotchTopInset returns the physical notch height in points on notched MacBooks
// (VisibleFrame starts >= 30pt below Frame top). On Mac mini, Mac Studio, or standard
// external displays without a hardware notch, it returns 0.
func desktopNotchTopInset(osKind core.OS, monitors []core.DisplayInfo) core.Points {
	mon, ok := desktopPrimaryDisplay(monitors)
	if !ok {
		return 0
	}
	return desktopNotchTopInsetForMonitor(osKind, mon)
}

func desktopPortalPanelOptions(osKind core.OS, monitors []core.DisplayInfo) desktop.PanelOptions {
	return desktopPortalPanelOptionsAt(osKind, monitors, nil, true)
}

func portalShadowPaddingFor(osKind core.OS, notchH core.Points) core.Edges {
	if osKind == core.OSMacOS && notchH > 0 {
		// Physically fused into the MacBook hardware notch: zero outer shadow and zero
		// transparent click-stealing padding beside menu-bar items or browser tabs.
		return core.Edges{}
	}
	if osKind == core.OSMacOS {
		return core.Edges{Top: 8, Right: 20, Bottom: 24, Left: 20}
	}
	return core.Edges{Top: 18, Right: 0, Bottom: 24, Left: 22}
}

func desktopPortalPanelOptionsAt(osKind core.OS, monitors []core.DisplayInfo, pt *core.Point, canDock bool) desktop.PanelOptions {
	mon, hasMon := desktopMonitorAt(pt, monitors)
	notchH := desktopNotchTopInsetForMonitor(osKind, mon)
	pad := portalShadowPaddingFor(osKind, notchH)
	w, h := core.Points(428)+pad.Left+pad.Right, core.Points(196)+pad.Top+pad.Bottom
	if osKind != core.OSMacOS {
		w, h = core.Points(356)+pad.Left+pad.Right, core.Points(360)+pad.Top+pad.Bottom
	}
	opts := desktop.PanelOptions{
		Key:         "airsend-drop-card",
		Width:       w,
		Height:      h,
		FitContent:  true,
		Transparent: true,
		NoActivate:  true,
	}
	if notchH > 0 && hasMon {
		opts.Frame = core.WindowFrame{
			X:      mon.Frame.Origin.X + (mon.Frame.Size.Width-w)/2,
			Y:      mon.Frame.Origin.Y,
			Width:  w,
			Height: h,
			Move:   true,
		}
		return opts
	}
	if hasMon && (pt != nil || !canDock) {
		if osKind == core.OSMacOS {
			topY := mon.VisibleFrame.Origin.Y + 8
			opts.Frame = core.WindowFrame{
				X:      mon.Frame.Origin.X + (mon.Frame.Size.Width-w)/2,
				Y:      topY,
				Width:  w,
				Height: h,
				Move:   true,
			}
			return opts
		}
		opts.Frame = core.WindowFrame{
			X:      mon.VisibleFrame.Origin.X + mon.VisibleFrame.Size.Width - w,
			Y:      mon.VisibleFrame.Origin.Y + (mon.VisibleFrame.Size.Height-h)/2,
			Width:  w,
			Height: h,
			Move:   true,
		}
		return opts
	}
	opts.Dock = desktopPortalDockForOS(osKind)
	return opts
}

func pointerHitsPortalEdge(osKind core.OS, pt core.Point, monitors []core.DisplayInfo) bool {
	if len(monitors) == 0 {
		if osKind == core.OSMacOS {
			return pt.Y <= portalEdgeMarginPt && pt.X >= 0
		}
		return pt.X >= 1000 && pt.Y >= 0
	}
	for _, mon := range monitors {
		f := mon.Frame
		if f.Size.Width <= 0 || f.Size.Height <= 0 {
			continue
		}
		x0, y0 := f.Origin.X, f.Origin.Y
		w, h := f.Size.Width, f.Size.Height
		if pt.X < x0-4 || pt.X > x0+w+4 || pt.Y < y0-4 || pt.Y > y0+h+4 {
			continue
		}
		if osKind == core.OSMacOS {
			// Center 64% of the top edge (notch / menu-bar anchor zone).
			left := x0 + w*0.18
			right := x0 + w*0.82
			return pt.Y <= y0+portalEdgeMarginPt && pt.X >= left && pt.X <= right
		}
		// Windows / Linux: middle 64% of the right edge to avoid top browser tabs.
		top := y0 + h*0.18
		bottom := y0 + h*0.82
		return pt.X >= x0+w-portalEdgeMarginPt && pt.Y >= top && pt.Y <= bottom
	}
	return false
}

func (a *airApp) startDesktopPortalWatcher(cx *core.Scope) {
	if a.offline || !desktop.IsAvailable(cx) || !desktop.CanWatchPointer(cx) {
		return
	}
	if a.portalPointerStop != nil {
		a.portalPointerStop()
	}
	a.portalPointerStop = desktop.WatchPointer(cx, a.handleDesktopPointerEvent)
}

func (a *airApp) handleDesktopPointerEvent(ev core.PointerEvent) {
	if a.shuttingDown.Load() {
		return
	}
	if ev.Kind == core.PointerUp {
		a.portalIntent.Reset()
		if a.portalDropMode.GetUntracked() && !a.dropCardHovered.Load() && a.transferring.GetUntracked() == nil {
			a.scheduleDropCardHide(portalDropReleaseHide)
		}
		return
	}
	if a.portalDropMode.GetUntracked() {
		return
	}
	if desktop.FullScreen(a.cx) || desktop.FrontmostApp(a.cx).FullScreen || len(a.trustedPeersUntracked()) == 0 {
		return
	}
	if a.portalIntent.Feed(a.cx.Env().OS(), ev, desktop.Monitors(a.cx)) {
		pt := ev.Point
		a.lastPortalTriggerPt = &pt
		a.showDesktopPortalDropMode()
	}
}

func (a *airApp) notifyDesktopPortalSent(targetLabel string) {
	if !a.portalDropMode.GetUntracked() {
		return
	}
	a.portalSentLabel.Set(locales.DirOut(a.cx, targetLabel))
	a.scheduleDropCardHide(portalSentConfirmStay)
}

func (a *airApp) toggleDesktopPortalDropMode() {
	if a.portalDropMode.GetUntracked() {
		a.hideDesktopDropCard()
		return
	}
	a.showDesktopPortalDropMode()
}

func (a *airApp) showDesktopPortalDropMode() {
	if a.offline || !desktop.IsAvailable(a.cx) || a.shuttingDown.Load() {
		return
	}
	a.dropCard.Set(nil)
	a.portalSentLabel.Set("")
	a.portalDropMode.Set(true)
	a.ensureDesktopDropPanel()
	if a.dropPanel != nil {
		a.dropPanel.Show()
	}
	a.scheduleDropCardHide(8 * time.Second)
}

func (a *airApp) showDesktopDropCard(card dropCardState) {
	if a.offline || !desktop.IsAvailable(a.cx) || a.shuttingDown.Load() {
		return
	}
	if len(card.Paths) == 0 && card.OpenPath == "" && card.URL == "" {
		return
	}
	// Do not interrupt when the user is already actively looking at AirSend.
	if core.Untracked(a.cx, a.cx.Env().Lifecycle) == core.LifecycleActive {
		return
	}
	a.portalDropMode.Set(false)
	a.portalSentLabel.Set("")
	a.largeClipPrompt.Set(nil)
	a.dropCardHistory = append([]dropCardState{card}, a.dropCardHistory...)
	if len(a.dropCardHistory) > 5 {
		a.dropCardHistory = a.dropCardHistory[:5]
	}
	a.dropCardIdx.Set(0)
	a.dropCard.Set(&card)
	a.ensureDesktopDropPanel()
	if a.dropPanel != nil {
		a.dropPanel.Show()
	}
	stay := portalReceiveStayFile
	if card.Kind == "link" {
		stay = portalReceiveStayLink
	}
	a.scheduleDropCardHide(stay)
}

func (a *airApp) showDesktopLargeFilePrompt(paths []string, totalBytes int64) {
	if a.offline || !desktop.IsAvailable(a.cx) || a.shuttingDown.Load() || len(paths) == 0 {
		return
	}
	_, targetLabel, ok := a.requireReadyTargetFor(false, false)
	if !ok {
		if _, dormAlias, dormOK := a.resolveDormantTargetUntracked(); dormOK {
			targetLabel = dormAlias
		} else {
			return
		}
	}
	name := filepath.Base(paths[0])
	if len(paths) > 1 {
		name = locales.BatchFilesTitle(a.cx, name, fmt.Sprintf("%d", len(paths)))
	}
	a.portalDropMode.Set(false)
	a.portalSentLabel.Set("")
	a.dropCard.Set(nil)
	a.largeClipPrompt.Set(&largeClipPromptState{
		Paths:       slices.Clone(paths),
		FileName:    name,
		TotalSize:   totalBytes,
		TargetLabel: targetLabel,
	})
	a.ensureDesktopDropPanel()
	if a.dropPanel != nil {
		a.dropPanel.Show()
	}
	a.scheduleDropCardHide(6 * time.Second)
}

func (a *airApp) ensureDesktopDropPanel() {
	if !desktop.IsAvailable(a.cx) {
		return
	}
	canDock := desktop.Capabilities(a.cx).DockPanels
	opts := desktopPortalPanelOptionsAt(a.cx.Env().OS(), desktop.Monitors(a.cx), a.lastPortalTriggerPt, canDock)
	if a.dropPanel != nil {
		a.dropPanel.Close()
		a.dropPanel = nil
	}
	a.dropPanel = desktop.OpenPanel(a.cx, opts, func(cx *core.Scope) core.Node {
		return a.renderDesktopDropCard(cx)
	})
}

func (a *airApp) scheduleDropCardHide(d time.Duration) {
	gen := a.dropCardGen.Add(1)
	a.afterRoot(d, func() {
		if a.shuttingDown.Load() || a.dropCardGen.Load() != gen {
			return
		}
		if a.dropCardHovered.Load() {
			return
		}
		if a.transferring.GetUntracked() != nil {
			a.scheduleDropCardHide(1500 * time.Millisecond)
			return
		}
		a.hideDesktopDropCard()
	})
}

func (a *airApp) hideDesktopDropCard() {
	a.dropCardGen.Add(1)
	a.dropCardHovered.Store(false)
	a.portalDropMode.Set(false)
	a.portalSentLabel.Set("")
	a.largeClipPrompt.Set(nil)
	a.dropCard.Set(nil)
	if a.dropPanel != nil {
		a.dropPanel.Hide()
	}
}

func (a *airApp) renderDesktopDropCard(cx *core.Scope) core.Node {
	return core.View{
		TestID: "desktop-portal-slot",
		Style:  core.Style{AlignItems: core.AlignCenter},
		StyleFunc: func() core.Style {
			osKind := cx.Env().OS()
			notchH := desktopNotchTopInset(osKind, desktop.Monitors(cx))
			return core.Style{Padding: portalShadowPaddingFor(osKind, notchH)}
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				if prompt := a.largeClipPrompt.Get(); prompt != nil {
					return a.renderDesktopLargeFilePrompt(cx, prompt)
				}
				if a.portalDropMode.Get() {
					return a.renderDesktopPortalOutbound(cx)
				}
				card := a.dropCard.Get()
				if card == nil {
					return core.View{}
				}
				return a.renderDesktopPortalInbound(cx, card)
			}),
		},
	}
}

func (a *airApp) renderDesktopLargeFilePrompt(cx *core.Scope, prompt *largeClipPromptState) core.Node {
	islandText := core.RGB(0xf5f5f7)
	islandMuted := core.RGBA(0xf5f5f7, 0.56)
	islandAccent := core.RGB(0xff3b00)
	panelWidth := core.Points(412)
	if cx.Env().OS() != core.OSMacOS {
		panelWidth = 340
	}
	st := islandContainerStyle(cx, panelWidth)
	st.Direction = core.Row
	st.AlignItems = core.AlignCenter
	st.Gap = 12

	pathsCopy := slices.Clone(prompt.Paths)
	return core.View{
		TestID:  "desktop-large-clip-prompt",
		MatchID: desktopPortalIslandMatchID,
		OnMouseEnter: func(core.MouseEvent) {
			a.dropCardHovered.Store(true)
		},
		OnMouseLeave: func(core.MouseEvent) {
			a.dropCardHovered.Store(false)
			a.scheduleDropCardHide(portalHoverLeaveHide)
		},
		Style: st,
		Children: []core.Node{
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							return locales.LargeClipCopiedTitle(cx, prompt.FileName, formatSize(prompt.TotalSize))
						},
						MaxLines: 1,
						Style:    core.Style{FontSize: 13, FontWeight: core.FontWeightSemibold, Color: islandText},
					},
					core.Text{
						ContentFunc: func() string { return locales.LargeClipPromptSub(cx) },
						MaxLines:    1,
						Style:       core.Style{FontSize: 11, Color: islandMuted},
					},
				},
			},
			base.Button{
				TestID:    "btn-large-clip-send",
				LabelFunc: func() string { return locales.SendToPeerBtn(cx, prompt.TargetLabel) },
				OnPress: func(core.PressEvent) {
					triggerSurfaceHeroTransition(cx, heroPortalMorph)
					a.largeClipPrompt.Set(nil)
					a.portalDropMode.Set(true)
					a.sendLocalPaths(pathsCopy, false, false)
				},
				Style: core.Style{
					Padding:      core.Symmetric(7, 13),
					CornerRadius: 999,
					FlexShrink:   core.NoShrink,
					Background:   islandAccent,
					Transition:   tactileTransition(cx),
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Active: &core.Style{Transform: tactilePressTransform(cx)},
					}
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return locales.SendToPeerBtn(cx, prompt.TargetLabel) },
						MaxLines:    1,
						Style:       core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold, Color: core.RGB(0xffffff)},
					},
				},
			},
		},
	}
}

func islandContainerStyle(cx *core.Scope, width core.Points) core.Style {
	osKind := cx.Env().OS()
	notchH := desktopNotchTopInset(osKind, desktop.Monitors(cx))
	st := core.Style{
		Width:       core.Pt(width),
		BorderCurve: core.BorderCurveContinuous,
		Background:  core.RGB(0x000000),
		Overflow:    core.Hidden,
		Transition:  expressiveTransition(cx),
	}
	if osKind == core.OSMacOS && notchH > 0 {
		// Physically fused into the MacBook hardware notch: flat top edge at y=0,
		// continuous 26pt bottom corners, camera-safe top clearance, and zero outer
		// shadow bleed so nothing clips into corner triangles at the transparent frame.
		st.Padding = core.Edges{Top: notchH + 6, Right: 14, Bottom: 14, Left: 14}
		st.CornerRadii = core.Corners{BottomLeft: 26, BottomRight: 26}
		st.BorderWidth = 0
		return st
	}
	floatingShadows := []core.BoxShadow{
		{Offset: core.Point{Y: 6}, Blur: 16, Color: core.RGBA(0x000000, 0.28)},
		{Offset: core.Point{Y: 1}, Blur: 4, Color: core.RGBA(0x000000, 0.18)},
	}
	if osKind == core.OSMacOS {
		// Mac mini / Mac Studio / external display without a notch:
		// standalone top-center obsidian floating pill with crisp specular rim.
		st.Padding = core.Symmetric(12, 14)
		st.CornerRadius = 24
		st.BorderWidth = 1
		st.BorderColor = core.RGBA(0xffffff, 0.12)
		st.Shadows = floatingShadows
		return st
	}
	// Windows / Linux: right-edge obsidian island with flat right edge.
	st.Background = core.RGB(0x0b0b0d)
	st.Padding = core.Symmetric(12, 14)
	st.CornerRadii = core.Corners{TopLeft: 22, BottomLeft: 22}
	st.BorderWidth = 1
	st.BorderColor = core.RGBA(0xffffff, 0.10)
	st.Shadows = floatingShadows
	return st
}

func appleGreenCheckBadge(cx *core.Scope, size core.Points) core.Node {
	iconSz := size * 0.56
	return core.View{
		Style: core.Style{
			Width:          core.Pt(size),
			Height:         core.Pt(size),
			CornerRadius:   999,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			FlexShrink:     core.NoShrink,
			Background:     core.RGB(0x28cd41),
			Transition:     expressiveTransition(cx),
		},
		Children: []core.Node{
			ui.IconOf(lucide.Check, iconSz, func() core.Color { return core.RGB(0xffffff) }),
		},
	}
}

func (a *airApp) renderDesktopPortalOutbound(cx *core.Scope) core.Node {
	vertical := cx.Env().OS() != core.OSMacOS
	peers := a.trustedPeersTracked()
	if len(peers) > portalMaxPeerDropTargets {
		peers = peers[:portalMaxPeerDropTargets]
	}

	islandText := core.RGB(0xf5f5f7)
	islandMuted := core.RGBA(0xf5f5f7, 0.58)
	islandAccent := core.RGB(0xff3b00)
	islandSlotBg := core.RGB(0x18181a)
	islandSlotRim := core.RGBA(0xffffff, 0.11)

	var body core.Node
	if sent := a.portalSentLabel.Get(); sent != "" {
		body = core.View{
			TestID: "portal-sent-confirm",
			Style:  core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 10, Padding: core.Symmetric(6, 4)},
			Children: []core.Node{
				appleGreenCheckBadge(cx, 24),
				core.Text{
					Content:  sent,
					MaxLines: 1,
					Style:    core.Style{FontSize: 13, FontWeight: core.FontWeightSemibold, Color: islandText},
				},
			},
		}
	} else if pr := a.transferring.Get(); pr != nil {
		pctText := fmt.Sprintf("%d%%", pr.Percent)
		if sp := formatSpeed(pr.SpeedBPS); sp != "" {
			pctText += " · " + sp
		}
		body = core.View{
			Style: core.Style{Gap: 8, Width: core.Pct(100), Padding: core.Symmetric(2, 2)},
			Children: []core.Node{
				core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 9},
					Children: []core.Node{
						core.View{
							Style: core.Style{
								Width:          core.Pt(24),
								Height:         core.Pt(24),
								CornerRadius:   7,
								BorderCurve:    core.BorderCurveContinuous,
								AlignItems:     core.AlignCenter,
								JustifyContent: core.JustifyCenter,
								FlexShrink:     core.NoShrink,
								Background:     islandAccent,
							},
							Children: []core.Node{ui.IconOf(lucide.ArrowUp, 13, func() core.Color { return core.RGB(0xffffff) })},
						},
						core.Text{
							Content:  pr.Name,
							MaxLines: 1,
							Style:    core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold, Color: islandText, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						},
						core.Text{
							Content:  pctText,
							MaxLines: 1,
							Style:    core.Style{FontSize: 11, FontWeight: core.FontWeightSemibold, FontVariant: core.FontTabularNums, Color: islandAccent, FlexShrink: core.NoShrink},
						},
					},
				},
				core.View{
					Style: core.Style{
						Width:        core.Pct(100),
						Height:       core.Pt(4),
						CornerRadius: 999,
						Background:   core.RGBA(0xffffff, 0.14),
						Overflow:     core.Hidden,
					},
					Children: []core.Node{
						core.View{
							Style: core.Style{
								Width:        core.Pct(float32(max(2, min(100, pr.Percent)))),
								Height:       core.Pt(4),
								CornerRadius: 999,
								Background:   islandAccent,
								Transition:   tactileTransition(cx),
							},
						},
					},
				},
			},
		}
	} else if len(peers) == 0 {
		body = core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 8, Padding: core.Symmetric(6, 0)},
			Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 99, Background: core.RGB(0xff9f0a)}},
				core.Text{
					ContentFunc: func() string { return locales.PortalEmptySub(cx) },
					MaxLines:    1,
					Style:       core.Style{FontSize: 12, Color: islandMuted},
				},
			},
		}
	} else {
		hoveredHex := core.NewSignal(cx, "")
		slots := make([]core.Node, 0, len(peers))
		for _, p := range peers {
			peer := p
			hexID := peer.ID.Hex()
			slotChildren := []core.Node{
				renderPeerStatusDot(cx, peer, 7),
				ui.IconOf(peerIcon(peer), 15, func() core.Color {
					if hoveredHex.Get() == hexID {
						return islandAccent
					}
					return islandText
				}),
				core.Text{
					Content:  peer.Alias,
					MaxLines: 1,
					Style:    core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold, Color: islandText, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				},
			}
			if badge := renderPeerLinkBadge(cx, peer); badge != nil {
				slotChildren = append(slotChildren, badge)
			}
			slots = append(slots, core.View{
				TestID: "portal-slot-" + hexID,
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					Gap:            6,
					Padding:        core.Symmetric(8, 10),
					CornerRadius:   12,
					BorderCurve:    core.BorderCurveContinuous,
					BorderWidth:    1,
					FlexGrow:       1,
					Transition:     tactileTransition(cx),
				},
				StyleFunc: func() core.Style {
					curHover := hoveredHex.Get()
					if curHover == hexID {
						var tr core.Transform
						if !ui.ReduceMotion(cx) {
							tr = core.Transform{Scale: 1.02}
						}
						return core.Style{
							Background:  islandAccent.Faded(0.22).Over(islandSlotBg),
							BorderColor: islandAccent,
							Transform:   tr,
						}
					}
					var op core.Opacity
					if curHover != "" {
						op = core.Alpha(0.45)
					}
					return core.Style{
						Background:  islandSlotBg,
						BorderColor: islandSlotRim,
						Opacity:     op,
					}
				},
				OnFileDragEnter: func() {
					a.dropCardHovered.Store(true)
					hoveredHex.Set(hexID)
				},
				OnFileDragLeave: func() {
					if hoveredHex.GetUntracked() == hexID {
						hoveredHex.Set("")
					}
				},
				OnFileDrop: func(uris []string) {
					hoveredHex.Set("")
					a.dropCardHovered.Store(false)
					a.dropURIsToPeer(uris, hexID)
				},
				Children: slotChildren,
			})
		}
		dir := core.Row
		if vertical {
			dir = core.Column
		}
		body = core.View{
			Style:    core.Style{Direction: dir, Gap: 8, Width: core.Pct(100)},
			Children: slots,
		}
	}

	panelWidth := core.Points(384)
	if vertical {
		panelWidth = 256
	}
	return core.View{
		TestID:  "desktop-portal-outbound",
		MatchID: desktopPortalIslandMatchID,
		OnMouseEnter: func(core.MouseEvent) {
			a.dropCardHovered.Store(true)
		},
		OnMouseLeave: func(core.MouseEvent) {
			a.dropCardHovered.Store(false)
			a.scheduleDropCardHide(portalHoverLeaveHide)
		},
		Style:    islandContainerStyle(cx, panelWidth),
		Children: []core.Node{body},
	}
}

func (a *airApp) renderDesktopPortalInbound(cx *core.Scope, card *dropCardState) core.Node {
	dragPaths := slices.Clone(card.Paths)
	if len(dragPaths) == 0 && card.OpenPath != "" {
		dragPaths = []string{card.OpenPath}
	}

	islandText := core.RGB(0xf5f5f7)
	islandMuted := core.RGBA(0xf5f5f7, 0.56)
	islandAccent := core.RGB(0xff3b00)
	islandSlotBg := core.RGB(0x18181a)
	copiedImg := core.NewSignal(cx, false)

	var leading core.Node
	if card.ThumbPath != "" {
		if _, err := os.Stat(card.ThumbPath); err == nil {
			leading = core.Image{
				Source:     core.Src(card.ThumbPath),
				ResizeMode: core.Cover,
				Style:      core.Style{Width: core.Pt(44), Height: core.Pt(44), CornerRadius: 12, BorderCurve: core.BorderCurveContinuous, FlexShrink: core.NoShrink},
			}
		}
	}
	if leading == nil {
		iconFn := lucide.File
		switch card.Kind {
		case "image":
			iconFn = lucide.Image
		case "video":
			iconFn = lucide.Video
		case "batch":
			iconFn = lucide.Layers
		case "link":
			iconFn = lucide.ExternalLink
		}
		leading = core.View{
			Style: core.Style{
				Width:          core.Pt(44),
				Height:         core.Pt(44),
				CornerRadius:   12,
				BorderCurve:    core.BorderCurveContinuous,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
				Background:     islandSlotBg,
			},
			Children: []core.Node{ui.IconOf(iconFn, 20, func() core.Color { return islandAccent })},
		}
	}

	openTarget := card.OpenPath
	if openTarget == "" && len(dragPaths) > 0 {
		openTarget = dragPaths[0]
	}

	var desktopProps core.DesktopViewProps
	if len(dragPaths) > 0 {
		desktopProps.DragFiles = func() []string { return dragPaths }
		desktopProps.OnDragFilesEnd = func(core.DragOperation) {
			a.scheduleDropCardHide(750 * time.Millisecond)
		}
	}

	islandCircleAction := func(testID string, icon func() *core.SVG, labelFn func() string, accent bool, onPress func()) core.Node {
		return base.Button{
			TestID:    testID,
			LabelFunc: labelFn,
			OnPress:   func(core.PressEvent) { onPress() },
			Style: core.Style{
				Width:          core.Pt(32),
				Height:         core.Pt(32),
				CornerRadius:   999,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
				Transition:     tactileTransition(cx),
			},
			StyleFunc: func() core.Style {
				bg := core.RGBA(0xffffff, 0.11)
				if accent {
					bg = islandAccent
				}
				return core.Style{
					Background: bg,
					Hover:      &core.Style{Background: core.RGBA(0xffffff, 0.18)},
					Active:     &core.Style{Transform: tactilePressTransform(cx)},
				}
			},
			Children: []core.Node{
				ui.IconOf(icon, 15, func() core.Color { return core.RGB(0xffffff) }),
			},
		}
	}

	var actionBtns []core.Node
	if card.Kind == "link" && card.URL != "" {
		u := card.URL
		actionBtns = append(actionBtns, islandCircleAction(
			"drop-card-open-link",
			lucide.ExternalLink,
			func() string { return locales.OpenLinkBtn(cx) },
			true,
			func() {
				a.openFeedURL(u)
				a.hideDesktopDropCard()
			},
		))
	} else {
		if card.Kind == "image" && openTarget != "" {
			imgPath := openTarget
			actionBtns = append(actionBtns, core.Dynamic(func(cx *core.Scope) core.Node {
				if copiedImg.Get() {
					return appleGreenCheckBadge(cx, 32)
				}
				return islandCircleAction(
					"drop-card-copy-image",
					lucide.Copy,
					func() string { return locales.CopyImageBtn(cx) },
					false,
					func() {
						a.copyFeedItem(feedItem{Kind: "image", Path: imgPath, Title: card.Title})
						copiedImg.Set(true)
						a.scheduleDropCardHide(750 * time.Millisecond)
					},
				)
			}))
		}
		if cx.Env().OS() == core.OSMacOS && desktop.CanQuickLook(cx) && len(dragPaths) > 0 && !isExecutableOrInstallerPath(dragPaths[0]) {
			qlPaths := slices.Clone(dragPaths)
			actionBtns = append(actionBtns, islandCircleAction(
				"drop-card-quicklook",
				lucide.Eye,
				func() string { return locales.PortalQuickLookBtn(cx) },
				false,
				func() {
					desktop.QuickLook(cx, qlPaths, 0)
				},
			))
		}
		if openTarget != "" {
			actionBtns = append(actionBtns, islandCircleAction(
				"drop-card-reveal",
				lucide.FolderOpen,
				func() string { return locales.RevealBtn(cx) },
				false,
				func() {
					desktop.RevealFile(cx, openTarget, nil)
					a.hideDesktopDropCard()
				},
			))
		}
	}

	panelWidth := core.Points(384)
	if cx.Env().OS() != core.OSMacOS {
		panelWidth = 340
	}
	st := islandContainerStyle(cx, panelWidth)
	st.Direction = core.Row
	st.AlignItems = core.AlignCenter
	st.Gap = 11

	return core.View{
		TestID:  "desktop-drop-card",
		MatchID: desktopPortalIslandMatchID,
		Desktop: desktopProps,
		OnMouseEnter: func(core.MouseEvent) {
			a.dropCardHovered.Store(true)
		},
		OnMouseLeave: func(core.MouseEvent) {
			a.dropCardHovered.Store(false)
			a.scheduleDropCardHide(portalHoverLeaveHide)
		},
		Style: st,
		Children: []core.Node{
			leading,
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2, Cursor: core.CursorPointer},
				OnPress: func(core.PressEvent) {
					if card.Kind == "link" && card.URL != "" {
						a.openFeedURL(card.URL)
					} else if openTarget != "" {
						a.openLocalFileOrDir(openTarget)
					}
					a.hideDesktopDropCard()
				},
				Children: []core.Node{
					core.Text{
						Content:  card.Title,
						MaxLines: 1,
						Style:    core.Style{FontSize: 13, FontWeight: core.FontWeightSemibold, Color: islandText},
					},
					core.Text{
						Content:  card.Meta,
						MaxLines: 1,
						Style:    core.Style{FontSize: 11, FontVariant: core.FontTabularNums, Color: islandMuted},
					},
				},
			},
			core.View{
				Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, FlexShrink: core.NoShrink},
				Children: actionBtns,
			},
		},
	}
}
