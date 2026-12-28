package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
	"work.onecat.airsend/locales"
)

type uiMetrics struct {
	touch     bool
	pad       core.Points
	titleSize core.Points
	bodySize  core.Points
	subSize   core.Points
	pillPadV  core.Points
	pillPadH  core.Points
	iconBtnSz core.Points
}

func isForcedTouch(cx *core.Scope) bool {
	return ui.AdaptOf(cx).Touch == ui.TouchOn
}

func isDesktopSurface(cx *core.Scope) bool {
	return desktop.IsAvailable(cx) && !isForcedTouch(cx)
}

func isMobileSurface(cx *core.Scope) bool {
	return mobile.IsAvailable(cx) || (ui.Touch(cx) && !desktop.IsAvailable(cx)) || isForcedTouch(cx)
}

func isIOSSurface(cx *core.Scope) bool {
	return cx.Env().OS() == core.OSIOS || (isForcedTouch(cx) && cx.Env().OS() != core.OSAndroid)
}

func metricsFor(cx *core.Scope, compactPanel bool) uiMetrics {
	touch := isMobileSurface(cx)
	if touch {
		return uiMetrics{
			touch:     true,
			pad:       16,
			titleSize: 17,
			bodySize:  15,
			subSize:   13,
			pillPadV:  10,
			pillPadH:  14,
			iconBtnSz: 44,
		}
	}
	pad := core.Points(16)
	if compactPanel {
		pad = 12
	}
	return uiMetrics{
		touch:     false,
		pad:       pad,
		titleSize: 15,
		bodySize:  13,
		subSize:   12,
		pillPadV:  6,
		pillPadH:  12,
		iconBtnSz: 28,
	}
}

func (a *airApp) renderSurface(cx *core.Scope, compactPanel bool) core.Node {
	colors := ui.ColorsOf(cx)
	m := metricsFor(cx, compactPanel)
	dragOver := core.NewSignal(cx, false)

	prof := surfaceProfileOf(cx)
	if prof.IsDesktop {
		// Allow Cmd+V / Ctrl+V anywhere outside focused text inputs to paste & send files, images, or text.
		cx.OnKey("mod+v", a.manualPushClipboard)
		cx.OnKeyWith("mod+q", core.KeyOptions{When: core.KeyAlways, OverModals: true}, a.quitApp)
	}

	rootView := core.View{
		TestID: "airsend-root",
		Style: core.Style{
			FlexGrow:   1,
			Padding:    core.All(m.pad),
			PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea, Bottom: core.EnvSafeArea},
			Gap:        12,
		},
		StyleFunc: ui.Filled(colors.Background),
		Children: []core.Node{
			a.renderPermissionBanner(cx, m),
			a.renderTopBar(cx, m),
			a.renderUntrustedBanner(cx, m),
			a.renderPausedBanner(cx, m),
			a.renderClipPausedBanner(cx, m),
			a.renderHero(cx, m, dragOver),
			a.renderQuickComposer(cx, m),
			a.renderRecentFeed(cx, m),
			a.renderImagePreviewSheet(cx, m),
			a.renderShareTargetSheet(cx, m),
			a.renderSettingsSheet(cx, m),
			ui.Toasts{Toaster: a.toaster, Placement: ui.ToastBottom},
		},
	}
	if prof.CanDragFiles {
		rootView.OnFileDragEnter = func() { dragOver.Set(true) }
		rootView.OnFileDragLeave = func() { dragOver.Set(false) }
		rootView.OnFileDrop = func(uris []string) {
			dragOver.Set(false)
			a.dropURIsAndSend(uris, false)
		}
	}
	return rootView
}

func (a *airApp) renderPermissionBanner(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if a.localNetDenied.Get() {
			return core.View{
				TestID: "banner-local-net",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Padding:      core.Symmetric(8, 12),
					CornerRadius: 12,
					BorderCurve:  core.BorderCurveContinuous,
				},
				StyleFunc: ui.Filled(colors.Inset),
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return locales.PermLocalNetDenied(cx) },
						MaxLines:    2,
						Style:       core.Style{FontSize: m.subSize, FlexGrow: 1, FlexShrink: core.Shrink(1)},
						StyleFunc:   ui.Colored(colors.Text),
					},
					ui.Button{
						Variant:  ui.ButtonSecondary,
						Size:     ui.SizeSmall,
						TextFunc: func() string { return locales.PermOpenSettingsBtn(cx) },
						OnPress: func() {
							cx.OpenPermissionSettings(core.PermissionLocalNetwork, nil)
						},
					},
				},
			}
		}
		if surfaceProfileOf(cx).SupportsAndroidResidentService && a.prefs.Get().KeepRunning && a.notifDenied.Get() {
			return core.View{
				TestID: "banner-notif",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Padding:      core.Symmetric(8, 12),
					CornerRadius: 12,
					BorderCurve:  core.BorderCurveContinuous,
				},
				StyleFunc: ui.Filled(colors.Inset),
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return locales.PermNotifDenied(cx) },
						MaxLines:    2,
						Style:       core.Style{FontSize: m.subSize, FlexGrow: 1, FlexShrink: core.Shrink(1)},
						StyleFunc:   ui.Colored(colors.Text),
					},
					ui.Button{
						Variant:  ui.ButtonSecondary,
						Size:     ui.SizeSmall,
						TextFunc: func() string { return locales.PermOpenSettingsBtn(cx) },
						OnPress: func() {
							cx.OpenPermissionSettings(core.PermissionNotifications, nil)
						},
					},
				},
			}
		}
		return nil
	})
}

func (a *airApp) renderTopBar(cx *core.Scope, m uiMetrics) core.Node {
	return core.View{
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        8,
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					FlexGrow:   1,
					FlexShrink: core.Shrink(1),
					MinWidth:   core.Pt(0),
				},
				Children: []core.Node{a.renderMeshBar(cx, m)},
			},
			ui.IconButton{
				TestID:    "btn-settings",
				Icon:      lucide.Settings,
				Size:      m.iconBtnSz,
				LabelFunc: func() string { return locales.SettingsTitle(cx) },
				OnPress: func() {
					a.haptic(core.HapticSelection)
					a.aliasDraft.Set(a.prefs.GetUntracked().Alias)
					a.settingsOpen.Set(true)
				},
			},
		},
	}
}

func (a *airApp) renderPausedBanner(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if a.prefs.Get().AutoAccept {
			return nil
		}
		return core.View{
			TestID: "banner-receive-paused",
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          8,
				Padding:      core.Symmetric(7, 12),
				CornerRadius: 12,
				BorderCurve:  core.BorderCurveContinuous,
			},
			StyleFunc: ui.Filled(colors.Inset),
			Children: []core.Node{
				ui.IconOf(lucide.Pause, 14, colors.Muted),
				core.Text{
					ContentFunc: func() string { return locales.ReceivePausedSub(cx) },
					MaxLines:    1,
					Style:       core.Style{FontSize: m.subSize, FlexGrow: 1, FlexShrink: core.Shrink(1)},
					StyleFunc:   ui.Colored(colors.Muted),
				},
			},
		}
	})
}

func (a *airApp) renderClipPausedBanner(cx *core.Scope, m uiMetrics) core.Node {
	if !surfaceProfileOf(cx).SupportsTimedClipboardPause {
		return nil
	}
	colors := ui.ColorsOf(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		until := a.clipPauseUntil.Get()
		if until <= 0 || time.Now().Unix() >= until {
			return nil
		}
		rem := max(1, int((until-time.Now().Unix()+59)/60))
		return core.View{
			TestID: "banner-clip-paused",
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          8,
				Padding:      core.Symmetric(7, 12),
				CornerRadius: 12,
				BorderCurve:  core.BorderCurveContinuous,
				BorderWidth:  1,
			},
			StyleFunc: func() core.Style {
				return core.Style{
					Background:  colors.Inset(),
					BorderColor: colors.Border(),
				}
			},
			Children: []core.Node{
				ui.IconOf(lucide.Clock, 14, colors.Accent),
				core.Text{
					ContentFunc: func() string { return locales.ClipPausedActiveLabel(cx, fmt.Sprintf("%d", rem)) },
					MaxLines:    1,
					Style:       core.Style{FontSize: m.subSize, FontVariant: core.FontTabularNums, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc:   ui.Colored(colors.Text),
				},
				ui.Button{
					TestID:   "btn-resume-clip",
					Variant:  ui.ButtonSecondary,
					Size:     ui.SizeSmall,
					TextFunc: func() string { return locales.ClipResumeBtn(cx) },
					OnPress:  a.resumeClipboardSync,
				},
			},
		}
	})
}

func (a *airApp) renderMeshBar(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	mode := core.NewMemo(cx, func() int {
		n := len(a.trustedPeersTracked())
		if n == 0 {
			return 0
		}
		if a.prefs.Get().ManualSingleTarget || n > 4 {
			return 3
		}
		if n == 1 {
			return 1
		}
		return 2
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		switch mode.Get() {
		case 0:
			return core.View{
				TestID: "mesh-searching",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Padding:      core.Symmetric(m.pillPadV, m.pillPadH),
					CornerRadius: 999,
					BorderWidth:  1,
					FlexShrink:   core.Shrink(1),
					MinWidth:     core.Pt(0),
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  colors.Surface(),
						BorderColor: colors.Border(),
					}
				},
				Children: []core.Node{
					core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 99, Background: core.RGB(0xff9f0a), FlexShrink: core.NoShrink}},
					core.Text{
						ContentFunc: func() string { return locales.SearchingPeers(cx) },
						MaxLines:    1,
						Style:       core.Style{FontSize: m.bodySize, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						StyleFunc:   ui.Colored(colors.Muted),
					},
				},
			}
		case 1:
			return a.renderSinglePeerPill(cx, m)
		case 2:
			return a.renderDirectPeerPills(cx, m)
		default:
			return a.renderMultiPeerPicker(cx, m)
		}
	})
}

func (a *airApp) renderDirectPeerPills(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	iconSz := core.Points(13)
	if m.touch {
		iconSz = 14
	}
	peerTopology := core.NewMemo(cx, func() string {
		var b strings.Builder
		for _, p := range a.trustedPeersTracked() {
			b.WriteString(p.ID.Hex())
			b.WriteByte(0)
			b.WriteString(p.Alias)
			b.WriteByte(0)
			b.WriteString(p.Platform)
			b.WriteByte(0)
			b.WriteString(p.Model)
			b.WriteByte(0)
			b.WriteString(airpipe.PeerLinkKind(p))
			b.WriteByte('\n')
		}
		return b.String()
	})

	pill := func(testID, dropTargetHex string, icon func() *core.SVG, labelFn func() string, activeFn func() bool, peer *airpipe.PeerInfo, onPress func()) core.Node {
		dragHover := core.NewSignal(cx, false)
		var children []core.Node
		if peer != nil {
			children = append(children, renderPeerStatusDot(cx, *peer, 6))
		}
		children = append(children,
			ui.IconOf(icon, iconSz, func() core.Color {
				if activeFn() || dragHover.Get() {
					return colors.Accent()
				}
				return colors.Muted()
			}),
			core.Text{
				ContentFunc: labelFn,
				MaxLines:    1,
				Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold, FontVariant: core.FontTabularNums, MaxWidth: core.Pt(118)},
				StyleFunc: func() core.Style {
					if activeFn() || dragHover.Get() {
						return core.Style{Color: colors.Text()}
					}
					return core.Style{Color: colors.Muted()}
				},
			},
		)
		if peer != nil {
			if badge := renderPeerLinkBadge(cx, *peer); badge != nil {
				children = append(children, badge)
			}
		}
		btn := base.Button{
			TestID:    testID,
			LabelFunc: labelFn,
			OnPress:   func(core.PressEvent) { onPress() },
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          5,
				Padding:      core.Symmetric(m.pillPadV, m.pillPadH-2),
				CornerRadius: 999,
				BorderWidth:  1,
				FlexShrink:   core.NoShrink,
				Transition:   tactileTransition(cx),
			},
			StyleFunc: func() core.Style {
				if activeFn() || dragHover.Get() {
					return core.Style{
						Background:  ui.TintsOf(cx).Accent().Over(colors.Surface()),
						BorderColor: colors.Accent(),
						Hover:       &core.Style{Shadows: ui.FinOf(cx).Raised().Shadows},
						Active:      &core.Style{Transform: tactilePressTransform(cx)},
					}
				}
				return core.Style{
					Background:  colors.Surface(),
					BorderColor: colors.Border(),
					Hover:       &core.Style{Background: colors.Hover().Over(colors.Surface()), Shadows: ui.FinOf(cx).Raised().Shadows},
					Active:      &core.Style{Transform: tactilePressTransform(cx)},
				}
			},
			Children: children,
		}
		if !surfaceProfileOf(cx).CanDragFiles {
			return btn
		}
		return core.View{
			Style:           core.Style{FlexShrink: core.NoShrink},
			OnFileDragEnter: func() { dragHover.Set(true) },
			OnFileDragLeave: func() { dragHover.Set(false) },
			OnFileDrop: func(uris []string) {
				dragHover.Set(false)
				a.dropURIsToPeer(uris, dropTargetHex)
			},
			Children: []core.Node{btn},
		}
	}

	return core.Scroll{
		TestID:        "mesh-pills",
		Horizontal:    true,
		HideIndicator: true,
		Style:         core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				_ = peerTopology.Get()
				list := core.Untracked(cx, a.trustedPeersUntracked)
				pills := make([]core.Node, 0, len(list)+1)
				pills = append(pills, pill(
					"peer-all",
					"",
					lucide.Layers,
					func() string { return locales.AllPeersChip(cx, fmt.Sprintf("%d", len(a.trustedPeersTracked()))) },
					func() bool { return a.selectedHex.Get() == "" },
					nil,
					func() { a.selectPeer("") },
				))
				for _, p := range list {
					peer := p
					hexID := peer.ID.Hex()
					pills = append(pills, pill(
						"peer-"+hexID,
						hexID,
						peerIcon(peer),
						func() string { return peer.Alias },
						func() bool { return a.selectedHex.Get() == hexID },
						&peer,
						func() { a.selectPeer(hexID) },
					))
				}
				return core.View{
					Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
					Children: pills,
				}
			}),
		},
	}
}

func (a *airApp) renderSinglePeerPill(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	iconSz := core.Points(14)
	if m.touch {
		iconSz = 15
	}
	singleKey := core.NewMemo(cx, func() string {
		list := a.trustedPeersTracked()
		if len(list) == 0 {
			return ""
		}
		p := list[0]
		return p.ID.Hex() + "\x00" + p.Platform + "\x00" + p.Model + "\x00" + airpipe.PeerLinkKind(p)
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if singleKey.Get() == "" {
			return nil
		}
		list := core.Untracked(cx, a.trustedPeersUntracked)
		if len(list) == 0 {
			return nil
		}
		peer := list[0]
		hexID := peer.ID.Hex()
		children := []core.Node{
			renderPeerStatusDot(cx, peer, 8),
			core.View{
				Style:    core.Style{FlexShrink: core.NoShrink},
				Children: []core.Node{ui.IconOf(peerIcon(peer), iconSz, colors.Accent)},
			},
			core.Text{
				ContentFunc: func() string {
					if cur := a.trustedPeersTracked(); len(cur) > 0 {
						return cur[0].Alias
					}
					return peer.Alias
				},
				MaxLines:  1,
				Style:     core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightSemibold, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				StyleFunc: ui.Colored(colors.Text),
			},
		}
		if badge := renderPeerLinkBadge(cx, peer); badge != nil {
			children = append(children, badge)
		}
		children = append(children, core.Show{
			When: func() bool { return a.peerRTTLabel(hexID) != "" },
			Then: func(cx *core.Scope) core.Node {
				return core.Text{
					ContentFunc: func() string { return a.peerRTTLabel(hexID) },
					MaxLines:    1,
					Style:       core.Style{FontSize: m.subSize - 1, FontVariant: core.FontTabularNums, FlexShrink: core.NoShrink},
					StyleFunc:   ui.Colored(colors.Muted),
				}
			},
		})
		return core.View{
			TestID: "peer-" + hexID,
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          7,
				Padding:      core.Symmetric(m.pillPadV, m.pillPadH),
				CornerRadius: 999,
				BorderWidth:  1,
				FlexShrink:   core.Shrink(1),
				MinWidth:     core.Pt(0),
				Transition:   tactileTransition(cx),
			},
			StyleFunc: func() core.Style {
				return core.Style{
					Background:  ui.TintsOf(cx).Accent().Over(colors.Surface()),
					BorderColor: colors.Accent(),
				}
			},
			Children: children,
		}
	})
}

func (a *airApp) renderMultiPeerPicker(cx *core.Scope, m uiMetrics) core.Node {
	buildMenu := func(cx *core.Scope) core.Node {
		colors := ui.ColorsOf(cx)
		iconSz := core.Points(14)
		if m.touch {
			iconSz = 15
		}

		activeLabel := func() string {
			list := a.trustedPeersTracked()
			sel := a.selectedHex.Get()
			if sel != "" {
				for _, p := range list {
					if p.ID.Hex() == sel {
						return p.Alias
					}
				}
			}
			if a.prefs.Get().ManualSingleTarget {
				return locales.SelectPeerChip(cx, fmt.Sprintf("%d", len(list)))
			}
			return locales.AllPeersChip(cx, fmt.Sprintf("%d", len(list)))
		}

		needsManualPick := func() bool {
			return a.prefs.Get().ManualSingleTarget && !a.hasReadyTargetTracked()
		}

		hasSpecificTarget := func() bool {
			sel := a.selectedHex.Get()
			if sel == "" {
				return false
			}
			for _, p := range a.trustedPeersTracked() {
				if p.ID.Hex() == sel {
					return true
				}
			}
			return false
		}

		activeIconKind := core.NewMemo(cx, func() string {
			sel := a.selectedHex.Get()
			if sel != "" {
				for _, p := range a.trustedPeersTracked() {
					if p.ID.Hex() == sel {
						return peerIconKind(p)
					}
				}
			}
			return "all"
		})

		face := core.View{
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          7,
				Padding:      core.Symmetric(m.pillPadV, m.pillPadH),
				CornerRadius: 999,
				BorderWidth:  1,
				FlexShrink:   core.Shrink(1),
				MinWidth:     core.Pt(0),
				Transition:   tactileTransition(cx),
			},
			StyleFunc: func() core.Style {
				if needsManualPick() {
					warn := core.RGB(0xff9f0a)
					rest := warn.Faded(0.14).Over(colors.Surface())
					hover := warn.Faded(0.22).Over(colors.Surface())
					press := warn.Faded(0.30).Over(colors.Surface())
					return core.Style{
						Background:  rest,
						BorderColor: warn,
						GroupStyle: &core.GroupStyle{
							Hover:    &core.Style{Background: hover, Shadows: ui.FinOf(cx).Raised().Shadows},
							Active:   &core.Style{Background: press, Transform: tactilePressTransform(cx)},
							Expanded: &core.Style{Background: hover},
						},
					}
				}
				rest := ui.TintsOf(cx).Accent().Over(colors.Surface())
				hover := colors.Accent().Faded(0.18).Over(colors.Surface())
				press := colors.Accent().Faded(0.25).Over(colors.Surface())
				return core.Style{
					Background:  rest,
					BorderColor: colors.Accent(),
					GroupStyle: &core.GroupStyle{
						Hover:    &core.Style{Background: hover, Shadows: ui.FinOf(cx).Raised().Shadows},
						Active:   &core.Style{Background: press, Transform: tactilePressTransform(cx)},
						Expanded: &core.Style{Background: hover},
					},
				}
			},
			Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					if needsManualPick() {
						return core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 99, Background: core.RGB(0xff9f0a), FlexShrink: core.NoShrink}}
					}
					sel := a.selectedHex.Get()
					if sel != "" {
						for _, p := range a.trustedPeersTracked() {
							if p.ID.Hex() == sel {
								return renderPeerStatusDot(cx, p, 8)
							}
						}
					}
					return core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 99, Background: core.RGB(0x28cd41), FlexShrink: core.NoShrink}}
				}),
				core.Dynamic(func(cx *core.Scope) core.Node {
					icon := iconForKind(activeIconKind.Get())
					return core.View{
						Style: core.Style{FlexShrink: core.NoShrink},
						Children: []core.Node{ui.IconOf(icon, iconSz, func() core.Color {
							if needsManualPick() {
								return core.RGB(0xff9f0a)
							}
							return colors.Accent()
						})},
					}
				}),
				core.Text{
					ContentFunc: activeLabel,
					MaxLines:    1,
					Style:       core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightSemibold, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc:   ui.Colored(colors.Text),
				},
				core.Show{
					When: hasSpecificTarget,
					Then: func(cx *core.Scope) core.Node {
						return core.View{
							Style:     core.Style{Padding: core.Symmetric(1, 6), CornerRadius: 999, FlexShrink: core.NoShrink},
							StyleFunc: ui.Filled(colors.Surface),
							Children: []core.Node{
								core.Text{
									ContentFunc: func() string { return fmt.Sprintf("%d", len(a.trustedPeersTracked())) },
									MaxLines:    1,
									Style:       core.Style{FontSize: m.subSize - 1, FontWeight: core.FontWeightSemibold, FontVariant: core.FontTabularNums},
									StyleFunc:   ui.Colored(colors.Muted),
								},
							},
						}
					},
				},
				core.View{
					Style:    core.Style{FlexShrink: core.NoShrink},
					Children: []core.Node{ui.IconOf(lucide.ChevronDown, 14, colors.Muted)},
				},
			},
		}

		peerTopology := core.NewMemo(cx, func() string {
			var b strings.Builder
			for _, p := range a.trustedPeersTracked() {
				b.WriteString(p.ID.Hex())
				b.WriteByte(0)
				b.WriteString(p.Alias)
				b.WriteByte(0)
				b.WriteString(p.Platform)
				b.WriteByte(0)
				b.WriteString(p.Model)
				b.WriteByte(0)
				b.WriteString(airpipe.PeerLinkKind(p))
				b.WriteByte('\n')
			}
			return b.String()
		})

		return ui.Menu{
			TestID:    "mesh-picker",
			LabelFunc: activeLabel,
			Placement: core.PlaceBottom,
			Align:     core.AlignStart,
			MaxHeight: 300,
			Trigger: ui.Button{
				Style: core.Style{
					CornerRadius: 999,
					FlexShrink:   core.Shrink(1),
					MinWidth:     core.Pt(0),
				},
			},
			Face: face,
			Children: []core.Node{
				core.Show{
					When: func() bool { return !a.prefs.Get().ManualSingleTarget },
					Then: func(cx *core.Scope) core.Node {
						return core.Group{
							ui.MenuItem{
								TestID:   "peer-all",
								Icon:     lucide.Layers,
								TextFunc: func() string { return locales.AllPeersChip(cx, fmt.Sprintf("%d", len(a.trustedPeersTracked()))) },
								Checked:  func() bool { return a.selectedHex.Get() == "" },
								OnSelect: func() {
									a.selectPeer("")
								},
							},
							ui.MenuSeparator{},
						}
					},
				},
				core.Dynamic(func(cx *core.Scope) core.Node {
					_ = peerTopology.Get()
					list := core.Untracked(cx, a.trustedPeersUntracked)
					items := make(core.Group, 0, len(list))
					for _, p := range list {
						peer := p
						hexID := peer.ID.Hex()
						var trailChildren []core.Node
						if badge := renderPeerLinkBadge(cx, peer); badge != nil {
							trailChildren = append(trailChildren, badge)
						}
						trailChildren = append(trailChildren,
							core.Text{
								ContentFunc: func() string { return a.peerRTTLabel(hexID) },
								MaxLines:    1,
								Style:       core.Style{FontSize: m.subSize - 1, FontVariant: core.FontTabularNums},
								StyleFunc:   ui.Colored(colors.Muted),
							},
							renderPeerStatusDot(cx, peer, 7),
						)
						items = append(items, ui.MenuItem{
							TestID:  "peer-" + hexID,
							Icon:    peerIcon(peer),
							Text:    peer.Alias,
							Checked: func() bool { return a.selectedHex.Get() == hexID },
							Trailing: core.View{
								Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Margin: core.Edges{Left: 12}, FlexShrink: core.NoShrink},
								Children: trailChildren,
							},
							OnSelect: func() {
								a.selectPeer(hexID)
							},
						})
					}
					return items
				}),
			},
		}
	}

	if !m.touch {
		return core.Func(func(cx *core.Scope) core.Node {
			adapt := ui.AdaptOf(cx)
			adapt.Compact = ui.CompactOff
			ui.SetAdapt(cx, adapt)
			return buildMenu(cx)
		})
	}
	return buildMenu(cx)
}

func (a *airApp) peerRTTLabel(hexID string) string {
	for _, p := range a.peers.Get() {
		if p.ID.Hex() == hexID {
			return formatRTT(p.RTT)
		}
	}
	return ""
}

func peerIconKind(p airpipe.PeerInfo) string {
	lower := strings.ToLower(p.Model + " " + p.Alias)
	if strings.Contains(lower, "ipad") || strings.Contains(lower, "tablet") {
		return "tablet"
	}
	switch strings.ToLower(p.Platform) {
	case "ios", "android":
		return "phone"
	case "macos":
		if strings.Contains(lower, "mini") || strings.Contains(lower, "studio") || strings.Contains(lower, "imac") || strings.Contains(lower, "mac pro") {
			return "monitor"
		}
		return "laptop"
	case "windows", "linux":
		return "monitor"
	default:
		return "laptop"
	}
}

func iconForKind(kind string) func() *core.SVG {
	switch kind {
	case "phone":
		return lucide.Smartphone
	case "tablet":
		return lucide.Tablet
	case "monitor":
		return lucide.Monitor
	case "laptop":
		return lucide.Laptop
	default:
		return lucide.Layers
	}
}

func peerIcon(p airpipe.PeerInfo) func() *core.SVG {
	return iconForKind(peerIconKind(p))
}

func (a *airApp) renderHero(cx *core.Scope, m uiMetrics, dragOver *core.Signal[bool]) core.Node {
	colors := ui.ColorsOf(cx)
	if m.touch {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			if pr := a.transferring.Get(); pr != nil {
				return core.View{
					TestID: "drop-hero",
					Style: core.Style{
						Padding:      core.Symmetric(14, 16),
						CornerRadius: 20,
						BorderCurve:  core.BorderCurveContinuous,
						AlignItems:   core.AlignCenter,
						Gap:          10,
					},
					StyleFunc: ui.Filled(colors.Surface),
					Children:  []core.Node{a.renderTransferProgress(cx, m, pr)},
				}
			}
			return a.renderMobileActions(cx, m)
		})
	}

	return core.View{
		TestID: "drop-hero",
		Style: core.Style{
			Padding:        core.Symmetric(20, 16),
			CornerRadius:   20,
			BorderCurve:    core.BorderCurveContinuous,
			BorderWidth:    1.5,
			BorderStyle:    core.BorderDashed,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Gap:            10,
			Transition:     tactileTransition(cx),
		},
		StyleFunc: func() core.Style {
			if dragOver.Get() {
				return core.Style{
					Background:  ui.TintsOf(cx).Accent().Over(colors.Surface()),
					BorderColor: colors.Accent(),
				}
			}
			return core.Style{
				Background:  colors.Surface(),
				BorderColor: colors.Border(),
			}
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				if pr := a.transferring.Get(); pr != nil {
					return a.renderTransferProgress(cx, m, pr)
				}
				return a.renderHeroIdle(cx, m)
			}),
		},
	}
}

func (a *airApp) renderMobileActions(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	peers := a.trustedPeersTracked()
	noPeer := len(peers) == 0
	noTarget := !a.hasReadyTargetTracked()

	tile := func(testID string, icon func() *core.SVG, label string, primary bool, onPress func()) core.Node {
		return base.Button{
			TestID:   testID,
			Label:    label,
			Disabled: func() bool { return noTarget },
			OnPress: func(core.PressEvent) {
				if noTarget {
					return
				}
				onPress()
			},
			Style: core.Style{
				FlexGrow:       1,
				FlexBasis:      core.Pt(0),
				MinHeight:      core.Pt(72),
				Direction:      core.Column,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Gap:            6,
				Padding:        core.Symmetric(12, 8),
				CornerRadius:   14,
				BorderCurve:    core.BorderCurveContinuous,
				Transition:     tactileTransition(cx),
			},
			StyleFunc: func() core.Style {
				if primary {
					bg := colors.Accent()
					if noTarget {
						return core.Style{Background: bg.Faded(0.4)}
					}
					return core.Style{
						Background: bg,
						Hover:      &core.Style{Shadows: ui.FinOf(cx).Raised().Shadows},
						Active:     &core.Style{Transform: tactilePressTransform(cx)},
					}
				}
				if noTarget {
					return core.Style{Background: colors.Inset()}
				}
				return core.Style{
					Background: colors.Surface(),
					Hover:      &core.Style{Shadows: ui.FinOf(cx).Raised().Shadows},
					Active:     &core.Style{Transform: tactilePressTransform(cx)},
				}
			},
			Children: []core.Node{
				ui.IconOf(icon, 20, func() core.Color {
					if primary {
						return core.RGB(0xffffff)
					}
					if noTarget {
						return colors.Muted()
					}
					return colors.Accent()
				}),
				core.Text{
					Content:  label,
					MaxLines: 1,
					Style:    core.Style{FontSize: 13, FontWeight: core.FontWeightSemibold},
					StyleFunc: func() core.Style {
						if primary {
							return core.Style{Color: core.RGB(0xffffff)}
						}
						if noTarget {
							return core.Style{Color: colors.Muted()}
						}
						return core.Style{Color: colors.Text()}
					},
				},
			},
		}
	}

	children := []core.Node{
		core.View{
			TestID: "drop-hero",
			Style:  core.Style{Direction: core.Row, Gap: 10},
			Children: []core.Node{
				tile("btn-send-photos", lucide.Images, locales.MobilePhotosBtn(cx), true, a.pickAndSendPhotos),
				tile("btn-send-files", lucide.FolderOpen, locales.MobileFilesBtn(cx), false, a.pickAndSendFiles),
				tile("btn-send-clipboard", lucide.ClipboardPaste, locales.MobilePasteBtn(cx), false, a.manualPushClipboard),
			},
		},
	}
	if noPeer {
		children = append(children, core.Text{
			ContentFunc: func() string { return locales.WaitingPeerSub(cx) },
			MaxLines:    1,
			Style:       core.Style{FontSize: 12, TextAlign: core.TextAlignCenter},
			StyleFunc:   ui.Colored(colors.Muted),
		})
	} else if noTarget {
		children = append(children, core.Text{
			ContentFunc: func() string { return locales.SelectTargetSub(cx) },
			MaxLines:    1,
			Style:       core.Style{FontSize: 12, TextAlign: core.TextAlignCenter},
			StyleFunc:   ui.Colored(func() core.Color { return core.RGB(0xff9f0a) }),
		})
	} else {
		children = append(children, a.renderRecentPhotosStrip(cx, m))
	}
	return core.View{
		Style:    core.Style{Gap: 8},
		Children: children,
	}
}

func (a *airApp) renderTransferProgress(cx *core.Scope, m uiMetrics, pr *activeProgress) core.Node {
	colors := ui.ColorsOf(cx)
	if pr.Preparing {
		return core.View{
			TestID: "transfer-progress",
			Style:  core.Style{Width: core.Pct(100), AlignItems: core.AlignCenter, Padding: core.Symmetric(10, 0)},
			Children: []core.Node{
				core.Text{
					Content:   locales.PreparingMedia(cx),
					MaxLines:  1,
					Style:     core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightSemibold, TextAlign: core.TextAlignCenter},
					StyleFunc: ui.Colored(colors.Text),
				},
			},
		}
	}
	var label string
	if !pr.Outgoing {
		label = locales.ReceivingProgress(cx, pr.Name, fmt.Sprintf("%d", pr.Percent))
	} else if pr.Total > 1 {
		label = locales.SendingMultiProgress(cx, fmt.Sprintf("%d", pr.Index), fmt.Sprintf("%d", pr.Total), pr.Name, fmt.Sprintf("%d", pr.Percent))
	} else {
		label = locales.SendingProgress(cx, pr.Name, fmt.Sprintf("%d", pr.Percent))
	}
	if pr.Queued > 0 {
		label += locales.QueuedSuffix(cx, fmt.Sprintf("%d", pr.Queued))
	}
	var speedParts []string
	if sp := formatSpeed(pr.SpeedBPS); sp != "" {
		speedParts = append(speedParts, sp)
	}
	if eta := formatETA(cx, pr.ETASec); eta != "" {
		speedParts = append(speedParts, eta)
	}
	speedMeta := strings.Join(speedParts, " · ")

	children := []core.Node{
		core.Text{
			Content:   label,
			MaxLines:  1,
			Style:     core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightSemibold, FontVariant: core.FontTabularNums, TextAlign: core.TextAlignCenter},
			StyleFunc: ui.Colored(colors.Text),
		},
		ui.Progress{
			TestID: "progress-bar",
			Value: func() float32 {
				if cur := a.transferring.Get(); cur != nil {
					return float32(cur.Percent)
				}
				return 0
			},
			Label: label,
			Style: core.Style{Width: core.Pct(100), Height: core.Pt(6)},
		},
	}
	if speedMeta != "" {
		children = append(children, core.Text{
			TestID:    "transfer-speed",
			Content:   speedMeta,
			MaxLines:  1,
			Style:     core.Style{FontSize: m.subSize - 1, FontVariant: core.FontTabularNums, TextAlign: core.TextAlignCenter},
			StyleFunc: ui.Colored(colors.Muted),
		})
	}
	children = append(children, ui.Button{
		TestID:   "btn-cancel-transfer",
		Variant:  ui.ButtonSecondary,
		Size:     ui.SizeSmall,
		Icon:     lucide.X,
		TextFunc: func() string { return locales.CancelBtn(cx) },
		OnPress:  a.cancelTransfer,
	})
	return core.View{
		TestID:   "transfer-progress",
		Style:    core.Style{Width: core.Pct(100), AlignItems: core.AlignCenter, Gap: 8},
		Children: children,
	}
}

func (a *airApp) renderHeroIdle(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	noTarget := func() bool { return !a.hasReadyTargetTracked() }

	titleFn := func() string { return locales.DropHereTitle(cx) }
	if m.touch {
		titleFn = func() string { return locales.MobileHeroTitle(cx) }
	}

	var actionButtons []core.Node
	if m.touch {
		actionButtons = []core.Node{
			ui.Button{
				TestID:   "btn-send-photos",
				Variant:  ui.ButtonPrimary,
				Icon:     lucide.Images,
				TextFunc: func() string { return locales.SendPhotos(cx) },
				Disabled: noTarget,
				OnPress:  a.pickAndSendPhotos,
			},
			ui.Button{
				TestID:   "btn-send-files",
				Variant:  ui.ButtonSecondary,
				Icon:     lucide.FolderOpen,
				TextFunc: func() string { return locales.SendFiles(cx) },
				Disabled: noTarget,
				OnPress:  a.pickAndSendFiles,
			},
			ui.Button{
				TestID:   "btn-send-clipboard",
				Variant:  ui.ButtonSecondary,
				Icon:     lucide.ClipboardPaste,
				TextFunc: func() string { return locales.PasteSend(cx) },
				Disabled: noTarget,
				OnPress:  a.manualPushClipboard,
			},
		}
	} else {
		prof := surfaceProfileOf(cx)
		actionButtons = append(actionButtons, ui.Button{
			TestID:   "btn-send-files",
			Variant:  ui.ButtonPrimary,
			Icon:     lucide.Plus,
			TextFunc: func() string { return locales.SendFiles(cx) },
			Disabled: noTarget,
			OnPress:  a.pickAndSendFiles,
		})
		if !a.prefs.Get().AutoClipboard || a.isClipboardPauseTracked() {
			actionButtons = append(actionButtons, ui.Button{
				TestID:   "btn-send-clipboard",
				Variant:  ui.ButtonSecondary,
				Icon:     lucide.ClipboardPaste,
				TextFunc: func() string { return locales.PasteSend(cx) },
				Disabled: noTarget,
				OnPress:  a.manualPushClipboard,
			})
		} else if prof.SupportsTimedClipboardPause {
			actionButtons = append(actionButtons, ui.Button{
				TestID:   "btn-pause-clip-15m",
				Variant:  ui.ButtonSecondary,
				Icon:     lucide.Clock,
				TextFunc: func() string { return locales.ClipPause15mBtn(cx) },
				OnPress:  func() { a.pauseClipboardSyncFor(15 * time.Minute) },
			})
		}
	}

	return core.View{
		Style: core.Style{AlignItems: core.AlignCenter, Gap: 8, Width: core.Pct(100)},
		Children: []core.Node{
			core.Image{
				Source: core.ImageSource{Data: brandLogoPNG},
				Style:  core.Style{Width: core.Pt(40), Height: core.Pt(40)},
			},
			core.Text{
				ContentFunc: titleFn,
				Style:       core.Style{FontSize: m.titleSize, FontWeight: core.FontWeightSemibold, TextAlign: core.TextAlignCenter},
				StyleFunc:   ui.Colored(colors.Text),
			},
			core.Text{
				ContentFunc: func() string {
					list := a.trustedPeersTracked()
					if len(list) == 0 {
						return locales.WaitingPeerSub(cx)
					}
					sel := a.selectedHex.Get()
					for _, p := range list {
						if p.ID.Hex() == sel {
							return locales.SendingToSub(cx, p.Alias)
						}
					}
					if a.prefs.Get().ManualSingleTarget {
						return locales.SelectTargetSub(cx)
					}
					if len(list) == 1 {
						return locales.SendingToSub(cx, list[0].Alias)
					}
					return locales.SendingToSub(cx, locales.AllPeersChip(cx, fmt.Sprintf("%d", len(list))))
				},
				MaxLines: 1,
				Style:    core.Style{FontSize: m.subSize, TextAlign: core.TextAlignCenter},
				StyleFunc: func() core.Style {
					if len(a.trustedPeersTracked()) > 0 && a.prefs.Get().ManualSingleTarget && !a.hasReadyTargetTracked() {
						return core.Style{Color: core.RGB(0xff9f0a)}
					}
					return core.Style{Color: colors.Muted()}
				},
			},
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					Wrap:           core.Wrap,
					JustifyContent: core.JustifyCenter,
					Gap:            8,
					Margin:         core.Edges{Top: 4},
				},
				Children: actionButtons,
			},
		},
	}
}

func (a *airApp) renderQuickComposer(cx *core.Scope, m uiMetrics) core.Node {
	placeholderFn := func() string { return locales.QuickTextPlaceholder(cx) }
	if m.touch {
		placeholderFn = func() string { return locales.QuickTextPlaceholderMobile(cx) }
	}
	sendDisabled := func() bool {
		return strings.TrimSpace(a.draftText.Get()) == "" || !a.hasReadyTargetTracked()
	}
	var sendBtn core.Node
	if m.touch {
		sendBtn = ui.IconButton{
			TestID:    "btn-send-text",
			Variant:   ui.IconButtonFilled,
			Icon:      lucide.Send,
			Size:      44,
			IconSize:  18,
			LabelFunc: func() string { return locales.SendBtn(cx) },
			Disabled:  sendDisabled,
			OnPress:   a.submitDraftText,
		}
	} else {
		sendBtn = ui.Button{
			TestID:   "btn-send-text",
			Variant:  ui.ButtonSecondary,
			Icon:     lucide.Send,
			TextFunc: func() string { return locales.SendBtn(cx) },
			Disabled: sendDisabled,
			OnPress:  a.submitDraftText,
		}
	}

	return core.View{
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        8,
			MarginEnv:  core.EnvEdges{Bottom: core.EnvKeyboard},
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				Children: []core.Node{
					ui.Input{
						TestID:          "quick-text-input",
						Value:           a.draftText.Get,
						OnChange:        a.draftText.Set,
						PlaceholderFunc: placeholderFn,
						LabelFunc:       placeholderFn,
						OnSubmit:        func(string) { a.submitDraftText() },
					},
				},
			},
			sendBtn,
		},
	}
}

type feedRowKind uint8

const (
	feedRowText feedRowKind = iota
	feedRowLink
	feedRowImageThumb
	feedRowImageThumbNoOrig
	feedRowImageIcon
	feedRowFile
	feedRowFileNoLocal
	feedRowBatch
)

func classifyFeedRow(item feedItem) feedRowKind {
	switch {
	case item.BatchCount > 1:
		return feedRowBatch
	case item.Kind == "text" && item.URL != "":
		return feedRowLink
	case item.Kind == "text":
		return feedRowText
	case resolveFeedThumbPath(item) != "":
		if hasLocalFile(item.Path) {
			return feedRowImageThumb
		}
		return feedRowImageThumbNoOrig
	case isImageFeedItem(item):
		return feedRowImageIcon
	case hasLocalFile(item.Path):
		return feedRowFile
	default:
		return feedRowFileNoLocal
	}
}

func feedItemLeadingIcon(item feedItem) *core.SVG {
	switch {
	case item.BatchCount > 1:
		return lucide.Layers()
	case item.Kind == "text" && item.URL != "":
		return lucide.Link()
	case item.Kind == "text":
		return lucide.ClipboardCheck()
	case isImageFeedItem(item):
		return lucide.Image()
	case isVideoFeedItem(item):
		return lucide.Video()
	default:
		return lucide.File()
	}
}

func formatFeedSub(cx *core.Scope, touch bool, item feedItem) string {
	var dirText string
	if touch {
		dirText = item.PeerAlias
	} else if item.Direction == "out" {
		dirText = locales.DirOut(cx, item.PeerAlias)
	} else {
		dirText = locales.DirIn(cx, item.PeerAlias)
	}
	var b strings.Builder
	b.WriteString(dirText)
	if item.Size > 0 {
		b.WriteString(" · ")
		b.WriteString(formatSize(item.Size))
	}
	if rel := formatRelativeTime(cx, item.At); rel != "" {
		b.WriteString(" · ")
		b.WriteString(rel)
	}
	return b.String()
}

func feedPillButton(cx *core.Scope, primary bool, icon func() *core.SVG, textFn func() string, testIDFn func() string, onPress func()) core.Node {
	colors := ui.ColorsOf(cx)
	fg := colors.Text
	if primary {
		fg = func() core.Color { return core.RGB(0xffffff) }
	}
	return core.View{
		TestIDFunc: testIDFn,
		Role:       core.RoleButton,
		LabelFunc:  textFn,
		NoFocus:    true,
		OnPress:    func(core.PressEvent) { onPress() },
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Gap:            5,
			Height:         core.Pt(28),
			Padding:        core.Symmetric(0, 10),
			CornerRadius:   8,
			BorderCurve:    core.BorderCurveContinuous,
			BorderWidth:    1,
			Cursor:         core.CursorPointer,
			FlexShrink:     core.NoShrink,
			Transition:     tactileTransition(cx),
		},
		StyleFunc: func() core.Style {
			if primary {
				bg := colors.Accent()
				return core.Style{
					Background:  bg,
					BorderColor: bg,
					Hover:       &core.Style{Background: bg.Faded(0.90), Shadows: ui.FinOf(cx).Raised().Shadows},
					Active:      &core.Style{Background: bg.Faded(0.78), Transform: tactilePressTransform(cx)},
				}
			}
			bg := colors.Inset()
			return core.Style{
				Background:  bg,
				BorderColor: colors.Border(),
				Hover:       &core.Style{Background: colors.Text().Faded(0.08).Over(bg), Shadows: ui.FinOf(cx).Raised().Shadows},
				Active:      &core.Style{Background: colors.Text().Faded(0.14).Over(bg), Transform: tactilePressTransform(cx)},
			}
		},
		Children: []core.Node{
			ui.IconOf(icon, 13, fg),
			core.Text{
				ContentFunc: textFn,
				MaxLines:    1,
				Style:       core.Style{FontSize: 12, FontWeight: core.FontWeightMedium},
				StyleFunc:   ui.Colored(fg),
			},
		},
	}
}

func feedIconButton(cx *core.Scope, filled bool, size, iconSize core.Points, icon func() *core.SVG, labelFn func() string, testIDFn func() string, onPress func()) core.Node {
	colors := ui.ColorsOf(cx)
	if iconSize == 0 {
		iconSize = size * 0.56
	}
	radius := core.Points(8)
	if filled {
		radius = 999
	}
	return core.View{
		TestIDFunc: testIDFn,
		Role:       core.RoleButton,
		LabelFunc:  labelFn,
		NoFocus:    true,
		OnPress:    func(core.PressEvent) { onPress() },
		Style: core.Style{
			Width:          core.Pt(size),
			Height:         core.Pt(size),
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			CornerRadius:   radius,
			BorderCurve:    core.BorderCurveContinuous,
			Cursor:         core.CursorPointer,
			FlexShrink:     core.NoShrink,
			Transition:     tactileTransition(cx),
		},
		StyleFunc: func() core.Style {
			if filled {
				bg := colors.Inset()
				return core.Style{
					Background: bg,
					Hover:      &core.Style{Background: colors.Text().Faded(0.08).Over(bg)},
					Active:     &core.Style{Background: colors.Text().Faded(0.14).Over(bg), Transform: tactilePressTransform(cx)},
				}
			}
			return core.Style{
				Hover:  &core.Style{Background: colors.Text().Faded(0.07)},
				Active: &core.Style{Background: colors.Text().Faded(0.13), Transform: tactilePressTransform(cx)},
			}
		},
		Children: []core.Node{
			ui.IconOf(icon, iconSize, colors.Text),
		},
	}
}

func (a *airApp) renderRecentFeed(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	emptyFn := func() string { return locales.RecentEmptyDesktop(cx) }
	if m.touch {
		emptyFn = func() string { return locales.RecentEmptyMobile(cx) }
	}
	open := core.NewMemo(cx, func() bool { return a.prefs.Get().ShowRecent })
	saveToGallery := core.NewMemo(cx, func() bool { return a.prefs.Get().saveMediaToGalleryEnabled() })
	showClear := core.NewMemo(cx, func() bool { return open.Get() && len(a.feed.Get()) > 0 })

	header := core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
		Children: []core.Node{
			ui.Button{
				TestID:  "btn-toggle-recent",
				Variant: ui.ButtonSecondary,
				Size:    ui.SizeSmall,
				Icon: func() *core.SVG {
					if open.Get() {
						return lucide.ChevronUp()
					}
					return lucide.ChevronDown()
				},
				TextFunc: func() string {
					if open.Get() {
						return locales.RecentTitle(cx) + " · " + locales.RecentHideBtn(cx)
					}
					return locales.RecentTitle(cx) + " · " + locales.RecentShowBtn(cx)
				},
				OnPress: a.toggleRecentOpen,
			},
			core.View{Style: core.Style{FlexGrow: 1}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				if !showClear.Get() {
					return core.View{}
				}
				return ui.Button{
					TestID:   "btn-clear-recent",
					Variant:  ui.ButtonSecondary,
					Size:     ui.SizeSmall,
					Icon:     lucide.Trash,
					TextFunc: func() string { return locales.RecentClearBtn(cx) },
					OnPress:  a.clearFeed,
				}
			}),
		},
	}

	emptyView := core.View{
		Style: core.Style{
			FlexGrow:       1,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Padding:        core.All(16),
			CornerRadius:   14,
			BorderCurve:    core.BorderCurveContinuous,
		},
		StyleFunc: ui.Filled(colors.Inset),
		Children: []core.Node{
			core.Text{
				ContentFunc: emptyFn,
				MaxLines:    2,
				Style:       core.Style{FontSize: m.subSize, TextAlign: core.TextAlignCenter},
				StyleFunc:   ui.Colored(colors.Muted),
			},
		},
	}

	estimatedRowHeight := core.Points(58)
	if m.touch {
		estimatedRowHeight = 62
	}

	return core.View{
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Gap: 6},
		Children: []core.Node{
			header,
			core.Dynamic(func(cx *core.Scope) core.Node {
				if !open.Get() {
					return core.View{}
				}
				return core.List{
					TestID:        "recent-feed-list",
					HideIndicator: m.touch,
					EstimatedSize: estimatedRowHeight,
					Gap:           6,
					MaxCells:      16,
					Style:         core.Style{FlexGrow: 1},
					Empty:         emptyView,
					Count: func() int {
						return len(a.feed.Get())
					},
					Key: func(i int) any {
						items := a.feed.Get()
						if i < 0 || i >= len(items) {
							return i
						}
						return items[i].ID
					},
					RowType: func(i int) any {
						items := a.feed.Get()
						if i < 0 || i >= len(items) {
							return feedRowFile
						}
						return classifyFeedRow(items[i])
					},
					Row: func(cx *core.Scope, row core.ListRow) core.Node {
						return a.renderFeedCell(cx, m, row, saveToGallery)
					},
				}
			}),
		},
	}
}

func (a *airApp) renderFeedCell(cx *core.Scope, m uiMetrics, row core.ListRow, saveToGallery *core.Memo[bool]) core.Node {
	colors := ui.ColorsOf(cx)
	prof := surfaceProfileOf(cx)
	desktopMode := prof.IsDesktop
	kind, _ := row.Type().(feedRowKind)

	itemMemo := core.NewMemoFunc(cx, func() feedItem {
		items := a.feed.Get()
		idx := row.Index()
		if idx < 0 || idx >= len(items) {
			return feedItem{}
		}
		return items[idx]
	}, feedItemEqual)

	subMemo := core.NewMemo(cx, func() string {
		return formatFeedSub(cx, m.touch, itemMemo.Get())
	})

	idOf := func() string { return itemMemo.Get().ID }

	var actions []core.Node
	switch kind {
	case feedRowBatch:
		if prof.CanRevealInFileManager {
			actions = append(actions, core.Show{
				When: func() bool { return itemMemo.Get().BatchDir != "" },
				Then: func(cx *core.Scope) core.Node {
					return feedIconButton(
						cx,
						false,
						m.iconBtnSz,
						0,
						lucide.FolderOpen,
						func() string { return locales.OpenBatchFolderBtn(cx) },
						func() string { return "act-reveal-" + idOf() },
						func() {
							if dir := itemMemo.Get().BatchDir; dir != "" {
								desktop.RevealFile(cx, dir, nil)
							}
						},
					)
				},
			})
		}
		actions = append(actions, feedIconButton(
			cx,
			false,
			m.iconBtnSz,
			0,
			func() *core.SVG {
				if a.expandedBatches.Get()[idOf()] {
					return lucide.ChevronUp()
				}
				return lucide.ChevronDown()
			},
			func() string {
				if a.expandedBatches.Get()[idOf()] {
					return locales.BatchCollapseBtn(cx)
				}
				return locales.BatchExpandBtn(cx)
			},
			func() string { return "act-expand-" + idOf() },
			func() { a.toggleBatchExpanded(idOf()) },
		))

	case feedRowLink:
		if m.touch {
			actions = append(actions,
				feedIconButton(
					cx,
					true,
					36,
					16,
					lucide.ExternalLink,
					func() string { return locales.OpenLinkBtn(cx) },
					func() string { return "act-open-url-" + idOf() },
					func() { a.openFeedURL(itemMemo.Get().URL) },
				),
				feedIconButton(
					cx,
					false,
					36,
					16,
					lucide.Copy,
					func() string { return locales.CopyBtn(cx) },
					func() string { return "act-copy-" + idOf() },
					func() { a.copyFeedItem(itemMemo.Get()) },
				),
			)
		} else {
			actions = append(actions,
				feedPillButton(
					cx,
					true,
					lucide.ExternalLink,
					func() string { return locales.OpenBtn(cx) },
					func() string { return "act-open-url-" + idOf() },
					func() { a.openFeedURL(itemMemo.Get().URL) },
				),
				feedPillButton(
					cx,
					false,
					lucide.Copy,
					func() string { return locales.CopyBtn(cx) },
					func() string { return "act-copy-" + idOf() },
					func() { a.copyFeedItem(itemMemo.Get()) },
				),
			)
		}

	case feedRowText:
		if m.touch {
			actions = append(actions, feedIconButton(
				cx,
				true,
				36,
				16,
				lucide.Copy,
				func() string { return locales.CopyBtn(cx) },
				func() string { return "act-copy-" + idOf() },
				func() { a.copyFeedItem(itemMemo.Get()) },
			))
		} else {
			actions = append(actions, feedPillButton(
				cx,
				false,
				lucide.Copy,
				func() string { return locales.CopyBtn(cx) },
				func() string { return "act-copy-" + idOf() },
				func() { a.copyFeedItem(itemMemo.Get()) },
			))
		}

	case feedRowImageThumb, feedRowImageIcon:
		if m.touch {
			canSave := core.NewMemo(cx, func() bool {
				it := itemMemo.Get()
				return it.Direction == "in" && hasLocalFile(it.Path) && !saveToGallery.Get()
			})
			actions = append(actions,
				feedIconButton(
					cx,
					true,
					36,
					16,
					lucide.Copy,
					func() string { return locales.CopyImageBtn(cx) },
					func() string { return "act-copy-img-" + idOf() },
					func() { a.copyFeedItem(itemMemo.Get()) },
				),
				core.Show{
					When: canSave.Get,
					Then: func(cx *core.Scope) core.Node {
						return feedIconButton(
							cx,
							false,
							36,
							16,
							lucide.Download,
							func() string { return locales.SavePhotoBtn(cx) },
							func() string { return "act-save-photo-" + idOf() },
							func() { a.saveFeedImageToPhotos(itemMemo.Get()) },
						)
					},
				},
				feedIconButton(
					cx,
					false,
					36,
					16,
					lucide.Share,
					func() string { return locales.ShareBtn(cx) },
					func() string { return "act-share-" + idOf() },
					func() { a.shareFeedItem(itemMemo.Get()) },
				),
			)
		} else {
			actions = append(actions, feedPillButton(
				cx,
				false,
				lucide.Copy,
				func() string { return locales.CopyImageBtn(cx) },
				func() string { return "act-copy-img-" + idOf() },
				func() { a.copyFeedItem(itemMemo.Get()) },
			))
			if prof.CanRevealInFileManager {
				actions = append(actions, feedIconButton(
					cx,
					false,
					m.iconBtnSz,
					0,
					lucide.FolderOpen,
					func() string { return locales.RevealBtn(cx) },
					func() string { return "act-reveal-" + idOf() },
					func() {
						if p := itemMemo.Get().Path; p != "" {
							desktop.RevealFile(cx, p, nil)
						}
					},
				))
			}
		}

	case feedRowFile:
		if desktopMode {
			actions = append(actions,
				feedPillButton(
					cx,
					false,
					lucide.Copy,
					func() string { return locales.CopyFileBtn(cx) },
					func() string { return "act-copy-file-" + idOf() },
					func() { a.copyFeedItem(itemMemo.Get()) },
				),
				feedIconButton(
					cx,
					false,
					m.iconBtnSz,
					0,
					lucide.FolderOpen,
					func() string { return locales.RevealBtn(cx) },
					func() string { return "act-reveal-" + idOf() },
					func() {
						if p := itemMemo.Get().Path; p != "" {
							desktop.RevealFile(cx, p, nil)
						}
					},
				),
			)
		} else {
			canSaveVideo := core.NewMemo(cx, func() bool {
				it := itemMemo.Get()
				return isVideoFeedItem(it) && it.Direction == "in" && !saveToGallery.Get()
			})
			actions = append(actions,
				core.Show{
					When: canSaveVideo.Get,
					Then: func(cx *core.Scope) core.Node {
						return feedIconButton(
							cx,
							false,
							36,
							16,
							lucide.Download,
							func() string { return locales.SavePhotoBtn(cx) },
							func() string { return "act-save-photo-" + idOf() },
							func() { a.saveFeedImageToPhotos(itemMemo.Get()) },
						)
					},
				},
				feedIconButton(
					cx,
					true,
					36,
					16,
					lucide.Share,
					func() string { return locales.ShareBtn(cx) },
					func() string { return "act-share-" + idOf() },
					func() { a.shareFeedItem(itemMemo.Get()) },
				),
			)
		}

	case feedRowImageThumbNoOrig, feedRowFileNoLocal:
		// No local original file on disk: keep preview/delete actions only.
	}

	var dragProps core.DesktopViewProps
	if prof.CanDragFiles {
		dragProps.DragFiles = func() []string {
			it := itemMemo.Get()
			if it.BatchCount > 1 {
				var paths []string
				for _, ch := range it.BatchChildren {
					if ch.Path != "" {
						paths = append(paths, ch.Path)
					}
				}
				return paths
			}
			if it.Path != "" {
				return []string{it.Path}
			}
			return nil
		}
	}

	subSize := m.subSize
	if m.touch {
		subSize = 12
	}

	var leading core.Node
	if kind == feedRowImageThumb || kind == feedRowImageThumbNoOrig {
		leading = core.View{
			Style: core.Style{
				Width:          core.Pt(36),
				Height:         core.Pt(36),
				CornerRadius:   10,
				BorderCurve:    core.BorderCurveContinuous,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
			},
			StyleFunc: ui.Filled(colors.Inset),
			Children: []core.Node{
				ui.IconOf(lucide.Image, 16, colors.Muted),
				core.Image{
					TestIDFunc: func() string { return "thumb-" + idOf() },
					SourceFunc: func() core.ImageSource {
						if p := resolveFeedThumbPath(itemMemo.Get()); p != "" {
							return core.Src(p)
						}
						return core.ImageSource{}
					},
					ResizeMode: core.Cover,
					MaxPixels:  128,
					Still:      true,
					Style: core.Style{
						Position:     core.Absolute,
						Top:          core.Pt(0),
						Left:         core.Pt(0),
						Width:        core.Pt(36),
						Height:       core.Pt(36),
						CornerRadius: 10,
						BorderCurve:  core.BorderCurveContinuous,
					},
				},
			},
		}
	} else {
		leading = ui.IconOf(func() *core.SVG { return feedItemLeadingIcon(itemMemo.Get()) }, 18, colors.Accent)
	}

	mainBody := core.View{
		TestIDFunc: func() string { return "feed-body-" + idOf() },
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        10,
			FlexGrow:   1,
			FlexShrink: core.Shrink(1),
			MinWidth:   core.Pt(0),
			Cursor:     core.CursorPointer,
		},
		NoFocus: true,
		OnPress: func(core.PressEvent) {
			it := itemMemo.Get()
			if it.BatchCount > 1 || it.Kind == "text" || isImageFeedItem(it) || it.Path != "" {
				a.activateFeedItem(it)
			}
		},
		Children: []core.Node{
			leading,
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return itemMemo.Get().Title },
						MaxLines:    1,
						Style:       core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightMedium},
						StyleFunc:   ui.Colored(colors.Text),
					},
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4},
						Children: []core.Node{
							ui.IconOf(func() *core.SVG {
								if itemMemo.Get().Direction == "out" {
									return lucide.ArrowUpRight()
								}
								return lucide.ArrowDownLeft()
							}, 12, colors.Muted),
							core.Text{
								ContentFunc: subMemo.Get,
								MaxLines:    1,
								Style:       core.Style{FontSize: subSize, FontVariant: core.FontTabularNums, FlexShrink: core.Shrink(1)},
								StyleFunc:   ui.Colored(colors.Muted),
							},
						},
					},
				},
			},
		},
	}

	rowChildren := []core.Node{mainBody}
	if len(actions) > 0 {
		rowChildren = append(rowChildren, core.View{
			Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexShrink: core.NoShrink},
			Children: actions,
		})
	}
	if !m.touch {
		rowChildren = append(rowChildren, feedIconButton(
			cx,
			false,
			m.iconBtnSz,
			0,
			lucide.Trash,
			func() string { return locales.DeleteBtn(cx) },
			func() string { return "act-delete-btn-" + idOf() },
			func() { a.removeFeedItem(idOf()) },
		))
	}

	borderWidth := core.Points(1)
	if m.touch {
		borderWidth = 0
	}

	rowView := core.View{
		TestIDFunc: func() string { return "feed-" + idOf() },
		Desktop:    dragProps,
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          8,
			Padding:      core.Symmetric(10, 12),
			CornerRadius: 12,
			BorderCurve:  core.BorderCurveContinuous,
			BorderWidth:  borderWidth,
			Transition:   tactileTransition(cx),
		},
		StyleFunc: func() core.Style {
			if borderWidth == 0 {
				return core.Style{Background: colors.Surface()}
			}
			return core.Style{Background: colors.Surface(), BorderColor: colors.Border()}
		},
		Children: rowChildren,
	}

	var topNode core.Node = rowView
	if m.touch {
		topNode = ui.SwipeActions{
			Group:    a.swipeGroup,
			ResetKey: func() any { return idOf() },
			Trailing: []ui.SwipeAction{
				{
					Name:      "delete",
					Icon:      lucide.Trash,
					LabelFunc: func() string { return locales.DeleteBtn(cx) },
					Variant:   ui.SwipeActionDanger,
					OnPress:   func() { a.removeFeedItem(idOf()) },
				},
			},
			FullSwipeTrailing: true,
			Child:             rowView,
		}
	}

	if kind != feedRowBatch {
		return topNode
	}

	expanded := core.NewMemo(cx, func() bool {
		return a.expandedBatches.Get()[idOf()]
	})

	return core.View{
		Style: core.Style{Gap: 4},
		Children: []core.Node{
			topNode,
			core.Dynamic(func(cx *core.Scope) core.Node {
				if !expanded.Get() {
					return nil
				}
				item := itemMemo.Get()
				if len(item.BatchChildren) == 0 {
					return nil
				}
				var photoTiles []core.Node
				var otherRows []core.Node
				for idx, ch := range item.BatchChildren {
					child := ch
					thumbSrc := child.ThumbPath
					if thumbSrc == "" && child.Kind == "image" && child.Path != "" {
						thumbSrc = child.Path
					}
					if thumbSrc != "" && !hasLocalFile(thumbSrc) {
						thumbSrc = ""
					}
					if thumbSrc != "" {
						var tileDrag core.DesktopViewProps
						if child.Path != "" {
							p := child.Path
							tileDrag.DragFiles = func() []string { return []string{p} }
						}
						photoTiles = append(photoTiles, core.View{
							TestID:  fmt.Sprintf("batch-child-%s-%d", item.ID, idx),
							Desktop: tileDrag,
							NoFocus: true,
							Style: core.Style{
								Width:        core.Pt(72),
								Height:       core.Pt(72),
								CornerRadius: 10,
								BorderCurve:  core.BorderCurveContinuous,
								Cursor:       core.CursorPointer,
								FlexShrink:   core.NoShrink,
								Transition:   tactileTransition(cx),
							},
							OnPress: func(core.PressEvent) {
								preview := feedItem{
									ID:        fmt.Sprintf("%s-%d", item.ID, idx),
									Kind:      "image",
									Direction: item.Direction,
									PeerAlias: item.PeerAlias,
									Title:     child.Title,
									Path:      child.Path,
									ThumbPath: child.ThumbPath,
									Size:      child.Size,
									At:        item.At,
								}
								a.previewItem.Set(&preview)
							},
							Children: []core.Node{
								core.Image{
									Source:     core.Src(thumbSrc),
									ResizeMode: core.Cover,
									MaxPixels:  240,
									Still:      true,
									Style:      core.Style{Width: core.Pt(72), Height: core.Pt(72), CornerRadius: 10, BorderCurve: core.BorderCurveContinuous},
								},
							},
						})
						continue
					}

					childMeta := formatSize(child.Size)
					canOpen := child.Path != "" || child.ThumbPath != ""
					st := core.Style{
						Direction:    core.Row,
						AlignItems:   core.AlignCenter,
						Gap:          8,
						Padding:      core.Symmetric(7, 10),
						CornerRadius: 10,
						BorderCurve:  core.BorderCurveContinuous,
					}
					if canOpen {
						st.Cursor = core.CursorPointer
					}
					var rowDrag core.DesktopViewProps
					if child.Path != "" {
						p := child.Path
						rowDrag.DragFiles = func() []string { return []string{p} }
					}
					otherRows = append(otherRows, core.View{
						TestID:    fmt.Sprintf("batch-child-%s-%d", item.ID, idx),
						Desktop:   rowDrag,
						Style:     st,
						NoFocus:   true,
						StyleFunc: ui.Filled(colors.Inset),
						OnPress: func(core.PressEvent) {
							if child.Kind == "image" && (child.Path != "" || child.ThumbPath != "") {
								preview := feedItem{
									ID:        fmt.Sprintf("%s-%d", item.ID, idx),
									Kind:      "image",
									Direction: item.Direction,
									PeerAlias: item.PeerAlias,
									Title:     child.Title,
									Path:      child.Path,
									ThumbPath: child.ThumbPath,
									Size:      child.Size,
									At:        item.At,
								}
								a.previewItem.Set(&preview)
								return
							}
							if child.Path != "" {
								a.openLocalFileOrDir(child.Path)
							}
						},
						Children: []core.Node{
							core.Text{
								Content:   child.Title,
								MaxLines:  1,
								Style:     core.Style{FontSize: m.subSize, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
								StyleFunc: ui.Colored(colors.Text),
							},
							core.Text{
								Content:   childMeta,
								MaxLines:  1,
								Style:     core.Style{FontSize: m.subSize - 1, FontVariant: core.FontTabularNums, FlexShrink: core.NoShrink},
								StyleFunc: ui.Colored(colors.Muted),
							},
						},
					})
				}
				var sections []core.Node
				if len(photoTiles) > 0 {
					sections = append(sections, core.View{
						TestID:   "batch-photo-grid-" + item.ID,
						Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
						Children: photoTiles,
					})
				}
				sections = append(sections, otherRows...)
				return core.View{
					TestID:   "batch-children-" + item.ID,
					Style:    core.Style{Gap: 6, Padding: core.Edges{Left: 14}},
					Children: sections,
				}
			}),
		},
	}
}

func (a *airApp) renderImagePreviewSheet(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return ui.Sheet{
		TestID:       "image-preview-sheet",
		Open:         func() bool { return a.previewItem.Get() != nil },
		OnClose:      func() { a.previewItem.Set(nil) },
		CloseOnSwipe: m.touch,
		LabelFunc:    func() string { return locales.PreviewTitle(cx) },
		Style: core.Style{
			MaxHeight:   core.Pct(86),
			Padding:     core.All(16),
			PaddingEnv:  core.EnvEdges{Bottom: core.EnvSafeArea},
			CornerRadii: core.Corners{TopLeft: 20, TopRight: 20},
			BorderCurve: core.BorderCurveContinuous,
			Gap:         12,
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				item := a.previewItem.Get()
				if item == nil {
					return core.View{}
				}
				srcPath := item.Path
				if srcPath == "" {
					srcPath = item.ThumbPath
				}
				var previewNode core.Node
				if srcPath != "" {
					previewNode = core.Image{
						TestID:     "preview-image",
						Source:     core.Src(srcPath),
						ResizeMode: core.Contain,
						Style:      core.Style{Width: core.Pct(100), Height: core.Pt(280), CornerRadius: 12, BorderCurve: core.BorderCurveContinuous},
					}
				}
				var btns []core.Node
				origExists := hasLocalFile(item.Path)
				if origExists {
					btns = append(btns, ui.Button{
						TestID:   "preview-copy",
						Variant:  ui.ButtonPrimary,
						Size:     ui.SizeSmall,
						Icon:     lucide.Copy,
						TextFunc: func() string { return locales.CopyImageBtn(cx) },
						OnPress:  func() { a.copyFeedItem(*item) },
					})
				}
				if m.touch {
					if a.canManualSaveToGallery(*item) {
						btns = append(btns, ui.Button{
							TestID:   "preview-save",
							Variant:  ui.ButtonSecondary,
							Size:     ui.SizeSmall,
							Icon:     lucide.Download,
							TextFunc: func() string { return locales.SavePhotoBtn(cx) },
							OnPress:  func() { a.saveFeedImageToPhotos(*item) },
						})
					}
					if origExists {
						btns = append(btns, ui.Button{
							TestID:   "preview-share",
							Variant:  ui.ButtonSecondary,
							Size:     ui.SizeSmall,
							Icon:     lucide.Share,
							TextFunc: func() string { return locales.ShareBtn(cx) },
							OnPress:  func() { a.shareFeedItem(*item) },
						})
					}
				} else if origExists {
					btns = append(btns, ui.Button{
						TestID:   "preview-reveal",
						Variant:  ui.ButtonSecondary,
						Size:     ui.SizeSmall,
						Icon:     lucide.FolderOpen,
						TextFunc: func() string { return locales.RevealBtn(cx) },
						OnPress:  func() { desktop.RevealFile(cx, item.Path, nil) },
					})
				}
				nodes := []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							core.Text{
								Content:   item.Title,
								MaxLines:  1,
								Style:     core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightSemibold, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
								StyleFunc: ui.Colored(colors.Text),
							},
							ui.IconButton{
								TestID:    "btn-close-preview",
								Icon:      lucide.X,
								Size:      m.iconBtnSz,
								LabelFunc: func() string { return locales.CancelBtn(cx) },
								OnPress:   func() { a.previewItem.Set(nil) },
							},
						},
					},
				}
				if previewNode != nil {
					nodes = append(nodes, previewNode)
				}
				nodes = append(nodes, core.View{
					Style:    core.Style{Direction: core.Row, JustifyContent: core.JustifyCenter, Gap: 8, Wrap: core.Wrap},
					Children: btns,
				})
				return core.View{Style: core.Style{Gap: 12}, Children: nodes}
			}),
		},
	}
}

func (a *airApp) renderShareTargetSheet(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return ui.Sheet{
		TestID:       "share-target-sheet",
		Open:         a.sharePickerOpen.Get,
		OnClose:      a.cancelPendingShares,
		CloseOnSwipe: m.touch,
		LabelFunc:    func() string { return locales.ShareChooseTargetTitle(cx) },
		Style: core.Style{
			MaxHeight:   core.Pct(70),
			Padding:     core.All(16),
			PaddingEnv:  core.EnvEdges{Bottom: core.EnvSafeArea},
			CornerRadii: core.Corners{TopLeft: 20, TopRight: 20},
			BorderCurve: core.BorderCurveContinuous,
			Gap:         12,
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
				Children: []core.Node{
					core.View{
						Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2},
						Children: []core.Node{
							core.Text{
								ContentFunc: func() string { return locales.ShareChooseTargetTitle(cx) },
								MaxLines:    1,
								Style:       core.Style{FontSize: m.titleSize, FontWeight: core.FontWeightSemibold},
								StyleFunc:   ui.Colored(colors.Text),
							},
							core.Show{
								When: func() bool { return a.sharePickerLabel.Get() != "" },
								Then: func(cx *core.Scope) core.Node {
									return core.Text{
										ContentFunc: a.sharePickerLabel.Get,
										MaxLines:    1,
										Style:       core.Style{FontSize: m.subSize},
										StyleFunc:   ui.Colored(colors.Muted),
									}
								},
							},
						},
					},
					ui.IconButton{
						TestID:    "btn-close-share-target",
						Icon:      lucide.X,
						Size:      m.iconBtnSz,
						LabelFunc: func() string { return locales.CancelBtn(cx) },
						OnPress:   a.cancelPendingShares,
					},
				},
			},
			core.Dynamic(func(cx *core.Scope) core.Node {
				list := a.trustedPeersTracked()
				btns := make([]core.Node, 0, len(list))
				for _, p := range list {
					peer := p
					hexID := peer.ID.Hex()
					btns = append(btns, ui.Button{
						TestID:   "share-target-" + hexID,
						Variant:  ui.ButtonSecondary,
						Icon:     peerIcon(peer),
						Style:    core.Style{Width: core.Pct(100)},
						TextFunc: func() string { return peer.Alias },
						OnPress: func() {
							a.selectPeer(hexID)
						},
					})
				}
				return core.View{Style: core.Style{Gap: 8}, Children: btns}
			}),
		},
	}
}

func (a *airApp) renderSettingsSheet(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	children := []core.Node{
		core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink},
			Children: []core.Node{
				core.Text{
					ContentFunc: func() string { return locales.SettingsTitle(cx) },
					Style:       core.Style{FontSize: m.titleSize, FontWeight: core.FontWeightSemibold, FlexGrow: 1},
					StyleFunc:   ui.Colored(colors.Text),
				},
				ui.IconButton{
					TestID:    "btn-close-settings",
					Icon:      lucide.X,
					Size:      m.iconBtnSz,
					LabelFunc: func() string { return locales.CancelBtn(cx) },
					OnPress:   func() { a.settingsOpen.Set(false) },
				},
			},
		},
		core.Scroll{
			TestID: "settings-scroll",
			Style:  core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
			Children: []core.Node{
				core.View{
					Style: core.Style{Gap: 14},
					Children: []core.Node{
						a.renderSettingsTransferSection(cx, m),
						a.renderSettingsAgentSection(cx, m),
						a.renderSettingsSystemSection(cx, m),
						a.renderSettingsNetworkSection(cx, m),
					},
				},
			},
		},
	}
	if surfaceProfileOf(cx).IsDesktop {
		children = append(children, core.View{
			Style: core.Style{FlexShrink: core.NoShrink},
			Children: []core.Node{
				ui.Button{
					TestID:   "btn-quit-app",
					Variant:  ui.ButtonDanger,
					Size:     ui.SizeSmall,
					Icon:     lucide.Power,
					Shortcut: "mod+q",
					Style:    core.Style{Width: core.Pct(100)},
					TextFunc: func() string { return locales.QuitMenu(cx) },
					OnPress:  a.quitApp,
				},
			},
		})
	}
	return ui.Sheet{
		TestID:       "settings-sheet",
		Open:         a.settingsOpen.Get,
		OnClose:      func() { a.settingsOpen.Set(false) },
		CloseOnSwipe: m.touch,
		LabelFunc:    func() string { return locales.SettingsTitle(cx) },
		Style: core.Style{
			MaxHeight:   core.Pct(88),
			Padding:     core.All(16),
			PaddingEnv:  core.EnvEdges{Bottom: core.EnvSafeArea},
			CornerRadii: core.Corners{TopLeft: 20, TopRight: 20},
			BorderCurve: core.BorderCurveContinuous,
			Gap:         12,
		},
		Children: children,
	}
}

func (a *airApp) renderSettingsTransferSection(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	prof := surfaceProfileOf(cx)
	var rows []core.Node

	if prof.SupportsAutoClipboardSync {
		rows = append(rows, a.settingsToggleRow(cx, m, "switch-clip-sync",
			func() string { return locales.ClipSyncLabel(cx) },
			func() bool { return a.prefs.Get().AutoClipboard },
			func(on bool) {
				a.prefs.Update(func(p prefs) prefs { p.AutoClipboard = on; return p })
				if !on {
					a.resumeClipboardSync()
				}
			},
		))
		if prof.SupportsTimedClipboardPause {
			rows = append(rows, core.Show{
				When: func() bool { return a.prefs.Get().AutoClipboard },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							ui.Button{
								TestID:  "btn-settings-pause-clip-15m",
								Variant: ui.ButtonSecondary,
								Size:    ui.SizeSmall,
								Icon:    lucide.Clock,
								TextFunc: func() string {
									if a.isClipboardPauseTracked() {
										return locales.ClipResumeBtn(cx)
									}
									return locales.ClipPause15mBtn(cx)
								},
								OnPress: func() {
									if a.isClipboardPauseActive() {
										a.resumeClipboardSync()
									} else {
										a.pauseClipboardSyncFor(15 * time.Minute)
									}
								},
							},
						},
					}
				},
			})
		}
	}

	rows = append(rows,
		a.settingsToggleRow(cx, m, "switch-manual-single-target",
			func() string { return locales.ManualSingleTargetLabel(cx) },
			func() bool { return a.prefs.Get().ManualSingleTarget },
			func(on bool) {
				a.prefs.Update(func(p prefs) prefs { p.ManualSingleTarget = on; return p })
				if on {
					// Clear any implicit broadcast state so user explicitly chooses the single target device.
					sel := a.selectedHex.GetUntracked()
					valid := false
					for _, p := range a.peers.GetUntracked() {
						if p.ID.Hex() == sel && sel != "" {
							valid = true
							break
						}
					}
					if !valid {
						a.selectedHex.Set("")
					}
				}
			},
		),
		a.settingsToggleRow(cx, m, "switch-auto-accept",
			func() string { return locales.AutoAcceptLabel(cx) },
			func() bool { return a.prefs.Get().AutoAccept },
			func(on bool) { a.prefs.Update(func(p prefs) prefs { p.AutoAccept = on; return p }) },
		),
		a.settingsToggleRow(cx, m, "switch-require-trust",
			func() string { return locales.RequireTrustLabel(cx) },
			func() bool { return a.prefs.Get().requireTrustEnabled() },
			func(on bool) {
				a.prefs.Update(func(p prefs) prefs {
					v := on
					p.RequireTrust = &v
					return p
				})
				a.onPeersUpdated(a.peers.GetUntracked())
			},
		),
		core.Show{
			When: func() bool { return a.prefs.Get().requireTrustEnabled() },
			Then: func(cx *core.Scope) core.Node {
				return core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
					Children: []core.Node{
						ui.Button{
							TestID:  "btn-temp-open-10m",
							Variant: ui.ButtonSecondary,
							Size:    ui.SizeSmall,
							Icon:    lucide.Wifi,
							TextFunc: func() string {
								if a.isTempOpenReceiveTracked() {
									return locales.TempOpenCloseBtn(cx)
								}
								return locales.TempOpenBtn(cx)
							},
							OnPress: func() {
								if a.isTempOpenReceiveActive() {
									a.disableTempOpenReceive()
								} else {
									a.enableTempOpenReceive(10 * time.Minute)
								}
							},
						},
					},
				}
			},
		},
	)

	if prof.SupportsDesktopContextMenu && desktopContextMenuSupported() {
		rows = append(rows, a.settingsToggleRow(cx, m, "switch-context-menu",
			func() string { return locales.ContextMenuLabel(cx) },
			func() bool { return a.contextMenuEnabled.Get() },
			a.toggleDesktopContextMenu,
		))
	}

	if prof.AutoSavesGalleryMedia {
		rows = append(rows, a.settingsToggleRow(cx, m, "switch-save-gallery",
			func() string { return locales.SaveMediaGalleryLabel(cx) },
			func() bool { return a.prefs.Get().saveMediaToGalleryEnabled() },
			func(on bool) {
				a.prefs.Update(func(p prefs) prefs {
					v := on
					p.SaveMediaToGallery = &v
					return p
				})
			},
		))
	}

	if prof.SupportsSaveClipImageToDownloads {
		rows = append(rows,
			a.settingsToggleRow(cx, m, "switch-save-clip-img",
				func() string { return locales.SaveClipImgLabel(cx) },
				func() bool { return a.prefs.Get().SaveClipImageToDownloads },
				func(on bool) { a.prefs.Update(func(p prefs) prefs { p.SaveClipImageToDownloads = on; return p }) },
			),
		)
	}

	if prof.CanOpenReceiveFolder || prof.CanChooseReceiveFolder {
		var folderBtns []core.Node
		if prof.CanOpenReceiveFolder {
			folderBtns = append(folderBtns, ui.Button{
				TestID:   "btn-open-folder",
				Variant:  ui.ButtonSecondary,
				Size:     ui.SizeSmall,
				Icon:     lucide.FolderOpen,
				TextFunc: func() string { return locales.OpenFolderBtn(cx) },
				OnPress:  a.openReceiveFolder,
			})
		}
		if prof.CanChooseReceiveFolder {
			folderBtns = append(folderBtns,
				ui.Button{
					TestID:  "btn-choose-folder",
					Variant: ui.ButtonSecondary,
					Size:    ui.SizeSmall,
					Icon:    lucide.Folder,
					TextFunc: func() string {
						p := a.prefs.Get()
						if p.ReceiveFolderName != "" {
							return p.ReceiveFolderName
						}
						if p.ReceiveDir != "" {
							return filepath.Base(p.ReceiveDir)
						}
						return locales.ChooseFolderBtn(cx)
					},
					OnPress: a.chooseReceiveFolder,
				},
				core.Show{
					When: func() bool {
						p := a.prefs.Get()
						return p.ReceiveDir != "" || p.ReceiveFolder != ""
					},
					Then: func(cx *core.Scope) core.Node {
						return ui.Button{
							TestID:   "btn-reset-folder",
							Variant:  ui.ButtonSecondary,
							Size:     ui.SizeSmall,
							TextFunc: func() string { return locales.ResetFolderBtn(cx) },
							OnPress:  a.resetReceiveFolder,
						}
					},
				},
			)
		}
		rows = append(rows, core.View{
			Style:    core.Style{Direction: core.Row, JustifyContent: core.JustifyStart, Gap: 8, Wrap: core.Wrap, Margin: core.Edges{Top: 4}},
			Children: folderBtns,
		})
	}

	return core.View{
		Style: core.Style{Gap: 8},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return locales.SettingsSectionTransfer(cx) },
				Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold},
				StyleFunc:   ui.Colored(colors.Muted),
			},
			core.View{
				Style:     core.Style{Padding: core.All(12), CornerRadius: 12, BorderCurve: core.BorderCurveContinuous, Gap: 10},
				StyleFunc: ui.Filled(colors.Inset),
				Children:  rows,
			},
		},
	}
}

func (a *airApp) renderSettingsAgentSection(cx *core.Scope, m uiMetrics) core.Node {
	if !surfaceProfileOf(cx).SupportsAgentKit {
		return core.View{}
	}
	colors := ui.ColorsOf(cx)
	return core.View{
		Style: core.Style{Gap: 8},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return locales.SettingsSectionAgent(cx) },
				Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold},
				StyleFunc:   ui.Colored(colors.Muted),
			},
			core.View{
				Style:     core.Style{Padding: core.All(12), CornerRadius: 12, BorderCurve: core.BorderCurveContinuous, Gap: 10},
				StyleFunc: ui.Filled(colors.Inset),
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, Gap: 8, Wrap: core.Wrap},
						Children: []core.Node{
							ui.Button{
								TestID:   "btn-install-agent-kit",
								Variant:  ui.ButtonSecondary,
								Size:     ui.SizeSmall,
								Icon:     lucide.Download,
								TextFunc: func() string { return locales.AgentInstallBtn(cx) },
								OnPress:  a.installAgentKit,
							},
							ui.Button{
								TestID:   "btn-reveal-agent-kit",
								Variant:  ui.ButtonSecondary,
								Size:     ui.SizeSmall,
								Icon:     lucide.FolderOpen,
								TextFunc: func() string { return locales.AgentRevealBtn(cx) },
								OnPress:  a.revealAgentKit,
							},
						},
					},
				},
			},
		},
	}
}

func (a *airApp) renderSettingsSystemSection(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	prof := surfaceProfileOf(cx)
	var row core.Node
	if prof.SupportsLaunchAtLogin {
		row = a.settingsToggleRow(cx, m, "switch-login",
			func() string { return locales.LaunchAtLoginLabel(cx) },
			a.loginEnabled.Get,
			func(on bool) {
				a.loginEnabled.Set(on)
				desktop.SetLaunchAtLogin(cx, on)
			},
		)
	} else if prof.SupportsAndroidResidentService {
		row = a.settingsToggleRow(cx, m, "switch-android-resident",
			func() string { return locales.AndroidResidentLabel(cx) },
			func() bool { return a.prefs.Get().KeepRunning },
			func(on bool) { a.prefs.Update(func(p prefs) prefs { p.KeepRunning = on; return p }) },
		)
	}
	if row == nil {
		return nil
	}
	return core.View{
		Style: core.Style{Gap: 8},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return locales.SettingsSectionSystem(cx) },
				Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold},
				StyleFunc:   ui.Colored(colors.Muted),
			},
			core.View{
				Style:     core.Style{Padding: core.All(12), CornerRadius: 12, BorderCurve: core.BorderCurveContinuous, Gap: 10},
				StyleFunc: ui.Filled(colors.Inset),
				Children:  []core.Node{row},
			},
		},
	}
}

func (a *airApp) renderSettingsNetworkSection(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{
		Style: core.Style{Gap: 8},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return locales.SettingsSectionNetwork(cx) },
				Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold},
				StyleFunc:   ui.Colored(colors.Muted),
			},
			core.View{
				Style:     core.Style{Padding: core.All(12), CornerRadius: 12, BorderCurve: core.BorderCurveContinuous, Gap: 10},
				StyleFunc: ui.Filled(colors.Inset),
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							core.View{
								Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
								Children: []core.Node{
									ui.Input{
										TestID:          "input-device-alias",
										Value:           a.aliasDraft.Get,
										OnChange:        a.aliasDraft.Set,
										PlaceholderFunc: func() string { return locales.RenamePlaceholder(cx) },
										LabelFunc:       func() string { return locales.ThisDeviceLabel(cx) },
										OnSubmit:        func(string) { a.saveDeviceAlias() },
									},
								},
							},
							ui.Button{
								TestID:   "btn-save-alias",
								Variant:  ui.ButtonSecondary,
								Size:     ui.SizeSmall,
								Icon:     lucide.Check,
								TextFunc: func() string { return locales.SaveBtn(cx) },
								Disabled: func() bool {
									cur := strings.TrimSpace(a.aliasDraft.Get())
									return cur == "" || cur == a.prefs.Get().Alias
								},
								OnPress: a.saveDeviceAlias,
							},
						},
					},
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							core.View{
								Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
								Children: []core.Node{
									ui.Input{
										TestID:          "input-manual-addr",
										Value:           a.manualAddrDraft.Get,
										OnChange:        a.manualAddrDraft.Set,
										PlaceholderFunc: func() string { return locales.ManualConnectPlaceholder(cx) },
										LabelFunc:       func() string { return locales.ManualConnectLabel(cx) },
										OnSubmit:        func(string) { a.connectManualAddress() },
									},
								},
							},
							ui.Button{
								TestID:   "btn-connect-addr",
								Variant:  ui.ButtonSecondary,
								Size:     ui.SizeSmall,
								Icon:     lucide.Plug,
								TextFunc: func() string { return locales.ConnectBtn(cx) },
								Disabled: func() bool { return strings.TrimSpace(a.manualAddrDraft.Get()) == "" },
								OnPress:  a.connectManualAddress,
							},
						},
					},
					core.Dynamic(func(cx *core.Scope) core.Node {
						ips := a.lanIPs.Get()
						ipText := "-"
						if len(ips) > 0 {
							ipText = strings.Join(ips, ", ")
						}
						peers := a.peers.Get()
						peerNames := make([]string, 0, len(peers))
						for _, p := range peers {
							s := p.Alias
							var tags []string
							if badge := pairLinkBadgeLabel(cx, airpipe.PeerLinkKind(p)); badge != "" {
								tags = append(tags, badge)
							}
							if rtt := formatRTT(p.RTT); rtt != "" {
								tags = append(tags, rtt)
							}
							if len(tags) > 0 {
								s += " (" + strings.Join(tags, " · ") + ")"
							}
							peerNames = append(peerNames, s)
						}
						peerText := "0"
						if len(peerNames) > 0 {
							peerText = strings.Join(peerNames, " · ")
						}
						return core.View{
							Style: core.Style{Gap: 6},
							Children: []core.Node{
								a.infoKVRow(cx, m, locales.LanAddressLabel(cx), ipText),
								a.infoKVRow(cx, m, locales.ConnectedPeersLabel(cx), peerText),
								a.renderTrustedDevicesList(cx, m),
							},
						}
					}),
				},
			},
		},
	}
}

func (a *airApp) settingsToggleRow(cx *core.Scope, m uiMetrics, testID string, label func() string, checked func() bool, onChange func(bool)) core.Node {
	colors := ui.ColorsOf(cx)
	toggle := func() {
		a.haptic(core.HapticSelection)
		onChange(!core.Untracked(cx, checked))
	}
	return core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10},
		Children: []core.Node{
			core.View{
				Style:   core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Cursor: core.CursorPointer},
				OnPress: func(core.PressEvent) { toggle() },
				NoFocus: true,
				Children: []core.Node{
					core.Text{
						ContentFunc: label,
						Style:       core.Style{FontSize: m.bodySize},
						StyleFunc:   ui.Colored(colors.Text),
					},
				},
			},
			ui.Switch{
				TestID:    testID,
				Checked:   checked,
				LabelFunc: label,
				OnChange: func(on bool) {
					a.haptic(core.HapticSelection)
					onChange(on)
				},
			},
		},
	}
}

func (a *airApp) infoKVRow(cx *core.Scope, m uiMetrics, k, v string) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
		Children: []core.Node{
			core.Text{
				Content:   k,
				Style:     core.Style{FontSize: m.subSize},
				StyleFunc: ui.Colored(colors.Muted),
			},
			core.View{Style: core.Style{FlexGrow: 1}},
			core.Text{
				Content:   v,
				MaxLines:  1,
				Style:     core.Style{FontSize: m.subSize, FontVariant: core.FontTabularNums, FlexShrink: core.Shrink(1)},
				StyleFunc: ui.Colored(colors.Text),
			},
		},
	}
}
