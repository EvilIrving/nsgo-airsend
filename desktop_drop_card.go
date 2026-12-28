package main

import (
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/locales"
)

const (
	portalEdgeMarginPt       = 18
	portalMinDragDistancePt  = 36
	portalEdgeDwellTime      = 140 * time.Millisecond
	portalReceiveStayFile    = 18 * time.Second
	portalReceiveStayLink    = 10 * time.Second
	portalSentConfirmStay    = 950 * time.Millisecond
	portalDropReleaseHide    = 1200 * time.Millisecond
	portalHoverLeaveHide     = 3000 * time.Millisecond
	portalMaxPeerDropTargets = 4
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

// portalEdgeIntent filters accidental edge sweeps and window title-bar clicks using
// drag-distance hysteresis (>= 36pt) and dwell timing (>= 140ms inside the edge zone).
type portalEdgeIntent struct {
	downActive   bool
	downOrigin   core.Point
	edgeEntered  bool
	edgeEnterAt  time.Duration
}

func (p *portalEdgeIntent) Reset() {
	p.downActive = false
	p.edgeEntered = false
	p.edgeEnterAt = 0
}

func (p *portalEdgeIntent) Feed(osKind core.OS, ev core.PointerEvent, monitors []core.DisplayInfo) bool {
	switch ev.Kind {
	case core.PointerDown:
		p.downActive = true
		p.downOrigin = ev.Point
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
		return core.PanelDock{Edge: core.PlaceTop, Margin: 10}
	}
	return core.PanelDock{Edge: core.PlaceRight, Margin: 10}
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
	if desktop.FullScreen(a.cx) || len(a.trustedPeersUntracked()) == 0 {
		return
	}
	if a.portalIntent.Feed(a.cx.Env().OS(), ev, desktop.Monitors(a.cx)) {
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

func (a *airApp) ensureDesktopDropPanel() {
	if a.dropPanel != nil || !desktop.IsAvailable(a.cx) {
		return
	}
	osKind := a.cx.Env().OS()
	w, h := core.Points(384), core.Points(168)
	if osKind != core.OSMacOS {
		h = 360
	}
	a.dropPanel = desktop.OpenPanel(a.cx, desktop.PanelOptions{
		Key:         "airsend-drop-card",
		Width:       w,
		Height:      h,
		FitContent:  true,
		Transparent: true,
		NoActivate:  true,
		Dock:        desktopPortalDockForOS(osKind),
	}, func(cx *core.Scope) core.Node {
		return a.renderDesktopDropCard(cx)
	})
}

func (a *airApp) scheduleDropCardHide(d time.Duration) {
	gen := a.dropCardGen.Add(1)
	a.cx.AfterFunc(d, func() {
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
	a.dropCard.Set(nil)
	if a.dropPanel != nil {
		a.dropPanel.Hide()
	}
}

func (a *airApp) renderDesktopDropCard(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if a.portalDropMode.Get() {
			return a.renderDesktopPortalOutbound(cx)
		}
		card := a.dropCard.Get()
		if card == nil {
			return core.View{}
		}
		return a.renderDesktopPortalInbound(cx, card)
	})
}

func (a *airApp) renderDesktopPortalOutbound(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	vertical := cx.Env().OS() != core.OSMacOS
	peers := a.trustedPeersTracked()
	if len(peers) > portalMaxPeerDropTargets {
		peers = peers[:portalMaxPeerDropTargets]
	}

	var body core.Node
	if sent := a.portalSentLabel.Get(); sent != "" {
		body = core.View{
			TestID: "portal-sent-confirm",
			Style:  core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 8, Padding: core.Symmetric(6, 0)},
			Children: []core.Node{
				ui.IconOf(lucide.Check, 16, func() core.Color { return core.RGB(0x28cd41) }),
				core.Text{
					Content:   sent,
					MaxLines:  1,
					Style:     core.Style{FontSize: 13, FontWeight: core.FontWeightSemibold},
					StyleFunc: ui.Colored(colors.Text),
				},
			},
		}
	} else if pr := a.transferring.Get(); pr != nil {
		meta := fmt.Sprintf("%s · %d%%", pr.Name, pr.Percent)
		if sp := formatSpeed(pr.SpeedBPS); sp != "" {
			meta += " · " + sp
		}
		body = core.View{
			Style: core.Style{Gap: 6, Width: core.Pct(100)},
			Children: []core.Node{
				core.Text{
					Content:   meta,
					MaxLines:  1,
					Style:     core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold, FontVariant: core.FontTabularNums},
					StyleFunc: ui.Colored(colors.Text),
				},
				ui.Progress{
					Value: func() float32 {
						if cur := a.transferring.Get(); cur != nil {
							return float32(cur.Percent)
						}
						return 0
					},
					Style: core.Style{Width: core.Pct(100), Height: core.Pt(5)},
				},
			},
		}
	} else if len(peers) == 0 {
		body = core.Text{
			ContentFunc: func() string { return locales.PortalEmptySub(cx) },
			MaxLines:    1,
			Style:       core.Style{FontSize: 12},
			StyleFunc:   ui.Colored(colors.Muted),
		}
	} else {
		hoveredHex := core.NewSignal(cx, "")
		slots := make([]core.Node, 0, len(peers))
		for _, p := range peers {
			peer := p
			hexID := peer.ID.Hex()
			slotChildren := []core.Node{
				renderPeerStatusDot(cx, peer, 7),
				ui.IconOf(peerIcon(peer), 15, colors.Accent),
				core.Text{
					Content:   peer.Alias,
					MaxLines:  1,
					Style:     core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc: ui.Colored(colors.Text),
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
					Padding:        core.Symmetric(10, 12),
					CornerRadius:   12,
					BorderCurve:    core.BorderCurveContinuous,
					BorderWidth:    1.5,
					FlexGrow:       1,
					Transition:     tactileTransition(cx),
				},
				StyleFunc: func() core.Style {
					curHover := hoveredHex.Get()
					if curHover == hexID {
						var tr core.Transform
						if !ui.ReduceMotion(cx) {
							tr = core.Transform{Scale: 1.015}
						}
						return core.Style{
							Background:  ui.TintsOf(cx).Accent().Over(colors.Surface()),
							BorderColor: colors.Accent(),
							BorderStyle: core.BorderSolid,
							Shadows:     ui.FinOf(cx).Raised().Shadows,
							Transform:   tr,
						}
					}
					var op core.Opacity
					if curHover != "" {
						op = core.Alpha(0.55)
					}
					return core.Style{
						Background:  colors.Inset().Faded(0.86),
						BorderColor: colors.Border(),
						BorderStyle: core.BorderDashed,
						Opacity:     op,
						Hover:       &core.Style{Shadows: ui.FinOf(cx).Raised().Shadows},
						Active:      &core.Style{Transform: tactilePressTransform(cx)},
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

	panelWidth := core.Points(368)
	if vertical {
		panelWidth = 248
	}
	return core.View{
		TestID: "desktop-portal-outbound",
		OnMouseEnter: func(core.MouseEvent) {
			a.dropCardHovered.Store(true)
		},
		OnMouseLeave: func(core.MouseEvent) {
			a.dropCardHovered.Store(false)
			a.scheduleDropCardHide(portalHoverLeaveHide)
		},
		Style: core.Style{
			Width:           core.Pt(panelWidth),
			Gap:             8,
			Padding:         core.Symmetric(10, 12),
			CornerRadius:    16,
			BorderCurve:     core.BorderCurveContinuous,
			BorderWidth:     1,
			GlassEffect:     core.GlassRegular,
			BackdropFilters: []core.Filter{core.Blur(24)},
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Background:  colors.Surface().Faded(0.80),
				BorderColor: colors.Border(),
				Shadows:     ui.FinOf(cx).Dialog().Shadows,
			}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return locales.PortalDropTitle(cx) },
						MaxLines:    1,
						Style:       core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold, FlexGrow: 1, FlexShrink: core.Shrink(1)},
						StyleFunc:   ui.Colored(colors.Muted),
					},
					ui.IconButton{
						TestID:    "portal-close",
						Icon:      lucide.X,
						Size:      24,
						LabelFunc: func() string { return locales.CancelBtn(cx) },
						OnPress:   a.hideDesktopDropCard,
					},
				},
			},
			body,
		},
	}
}

func (a *airApp) renderDesktopPortalInbound(cx *core.Scope, card *dropCardState) core.Node {
	colors := ui.ColorsOf(cx)
	dragPaths := slices.Clone(card.Paths)
	if len(dragPaths) == 0 && card.OpenPath != "" {
		dragPaths = []string{card.OpenPath}
	}

	var leading core.Node
	if card.ThumbPath != "" {
		if _, err := os.Stat(card.ThumbPath); err == nil {
			leading = core.Image{
				Source:     core.Src(card.ThumbPath),
				ResizeMode: core.Cover,
				Style:      core.Style{Width: core.Pt(42), Height: core.Pt(42), CornerRadius: 10, BorderCurve: core.BorderCurveContinuous, FlexShrink: core.NoShrink},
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
				Width:          core.Pt(42),
				Height:         core.Pt(42),
				CornerRadius:   10,
				BorderCurve:    core.BorderCurveContinuous,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
			},
			StyleFunc: ui.Filled(colors.Inset),
			Children:  []core.Node{ui.IconOf(iconFn, 20, colors.Accent)},
		}
	}

	openTarget := card.OpenPath
	if openTarget == "" && len(dragPaths) > 0 {
		openTarget = dragPaths[0]
	}

	hint := locales.DropCardDragHint(cx)
	if card.Kind == "link" {
		hint = locales.PortalLinkHint(cx)
	}
	subParts := []string{card.Meta, hint}
	subText := strings.Join(slices.DeleteFunc(subParts, func(s string) bool { return strings.TrimSpace(s) == "" }), " · ")

	var desktopProps core.DesktopViewProps
	if len(dragPaths) > 0 {
		desktopProps.DragFiles = func() []string { return dragPaths }
		desktopProps.OnDragFilesEnd = func(core.DragOperation) {
			a.scheduleDropCardHide(800 * time.Millisecond)
		}
	}

	var actionBtns []core.Node
	if card.Kind == "link" && card.URL != "" {
		u := card.URL
		actionBtns = append(actionBtns, ui.Button{
			TestID:   "drop-card-open-link",
			Variant:  ui.ButtonPrimary,
			Size:     ui.SizeSmall,
			TextFunc: func() string { return locales.OpenLinkBtn(cx) },
			OnPress: func() {
				a.openFeedURL(u)
				a.hideDesktopDropCard()
			},
		})
	} else {
		if card.Kind == "image" && openTarget != "" {
			imgPath := openTarget
			actionBtns = append(actionBtns, ui.IconButton{
				TestID:    "drop-card-copy-image",
				Icon:      lucide.Copy,
				Size:      28,
				LabelFunc: func() string { return locales.CopyImageBtn(cx) },
				OnPress: func() {
					a.copyFeedItem(feedItem{Kind: "image", Path: imgPath, Title: card.Title})
					a.hideDesktopDropCard()
				},
			})
		}
		if desktop.CanQuickLook(cx) && len(dragPaths) > 0 && !isExecutableOrInstallerPath(dragPaths[0]) {
			qlPaths := slices.Clone(dragPaths)
			actionBtns = append(actionBtns, ui.IconButton{
				TestID:    "drop-card-quicklook",
				Icon:      lucide.Eye,
				Size:      28,
				LabelFunc: func() string { return locales.PortalQuickLookBtn(cx) },
				OnPress: func() {
					desktop.QuickLook(cx, qlPaths, 0)
				},
			})
		}
		if openTarget != "" {
			actionBtns = append(actionBtns, ui.IconButton{
				TestID:    "drop-card-reveal",
				Icon:      lucide.FolderOpen,
				Size:      28,
				LabelFunc: func() string { return locales.RevealBtn(cx) },
				OnPress: func() {
					desktop.RevealFile(cx, openTarget, nil)
					a.hideDesktopDropCard()
				},
			})
		}
	}
	actionBtns = append(actionBtns, ui.IconButton{
		TestID:    "drop-card-close",
		Icon:      lucide.X,
		Size:      26,
		LabelFunc: func() string { return locales.CancelBtn(cx) },
		OnPress:   a.hideDesktopDropCard,
	})

	return core.View{
		TestID:  "desktop-drop-card",
		Desktop: desktopProps,
		OnMouseEnter: func(core.MouseEvent) {
			a.dropCardHovered.Store(true)
		},
		OnMouseLeave: func(core.MouseEvent) {
			a.dropCardHovered.Store(false)
			a.scheduleDropCardHide(portalHoverLeaveHide)
		},
		Style: core.Style{
			Width:           core.Pt(372),
			Direction:       core.Row,
			AlignItems:      core.AlignCenter,
			Gap:             10,
			Padding:         core.Symmetric(10, 12),
			CornerRadius:    16,
			BorderCurve:     core.BorderCurveContinuous,
			BorderWidth:     1,
			GlassEffect:     core.GlassRegular,
			BackdropFilters: []core.Filter{core.Blur(24)},
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Background:  colors.Surface().Faded(0.80),
				BorderColor: colors.Border(),
				Shadows:     ui.FinOf(cx).Dialog().Shadows,
			}
		},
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
						Content:   card.Title,
						MaxLines:  1,
						Style:     core.Style{FontSize: 13, FontWeight: core.FontWeightSemibold},
						StyleFunc: ui.Colored(colors.Text),
					},
					core.Text{
						Content:   subText,
						MaxLines:  1,
						Style:     core.Style{FontSize: 11, FontVariant: core.FontTabularNums},
						StyleFunc: ui.Colored(colors.Muted),
					},
				},
			},
			core.View{
				Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexShrink: core.NoShrink},
				Children: actionBtns,
			},
		},
	}
}
