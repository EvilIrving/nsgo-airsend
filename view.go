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
	btnHeight core.Points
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
		minTouch := minTouchTargetPoints(cx)
		return uiMetrics{
			touch:     true,
			pad:       12,
			titleSize: 15,
			bodySize:  13.5,
			subSize:   12,
			pillPadV:  5,
			pillPadH:  10,
			iconBtnSz: minTouch,
			btnHeight: minTouch,
		}
	}
	pad := core.Points(12)
	if compactPanel {
		pad = 10
	}
	return uiMetrics{
		touch:     false,
		pad:       pad,
		titleSize: 14,
		bodySize:  12.5,
		subSize:   11.5,
		pillPadV:  4,
		pillPadH:  9.5,
		iconBtnSz: 26,
		btnHeight: 28,
	}
}

type modernBtnVariant uint8

const (
	modernBtnPrimary modernBtnVariant = iota
	modernBtnSecondary
	modernBtnGhost
	modernBtnDanger
)

type modernBtnSpec struct {
	TestID    string
	Variant   modernBtnVariant
	Icon      func() *core.SVG
	Text      string
	TextFunc  func() string
	Shortcut  string
	Capsule   bool
	Prominent bool
	StackSafe bool
	Disabled  func() bool
	OnPress   func()
}

func modernBtn(cx *core.Scope, m uiMetrics, spec modernBtnSpec) core.Node {
	colors := ui.ColorsOf(cx)
	labelFn := spec.TextFunc
	if labelFn == nil {
		txt := spec.Text
		labelFn = func() string { return txt }
	}
	isDisabled := func() bool {
		return spec.Disabled != nil && spec.Disabled()
	}

	faceH := core.Points(26)
	fontSz := core.Points(12)
	iconSz := core.Points(12.5)
	if m.touch {
		faceH = 28
		fontSz = 12
		iconSz = 13
	}
	if spec.Prominent {
		faceH += 2
	}
	radius := core.Points(7)
	if spec.Prominent {
		radius = 8
	}
	if spec.Capsule {
		radius = 999
	}

	padL, padR := core.Points(9.5), core.Points(9.5)
	if spec.Icon != nil {
		padL, padR = 8, 9.5
	} else if spec.Variant == modernBtnGhost {
		padL, padR = 7, 7
	}

	fgFn := func() core.Color {
		switch spec.Variant {
		case modernBtnPrimary:
			return colors.Background()
		case modernBtnGhost:
			return colors.Muted()
		case modernBtnDanger:
			return core.RGB(0xd92d20)
		default:
			return colors.Text()
		}
	}
	weight := core.FontWeightMedium
	if spec.Variant == modernBtnPrimary {
		weight = core.FontWeightSemibold
	}

	var faceKids []core.Node
	if spec.Icon != nil {
		faceKids = append(faceKids, ui.IconOf(spec.Icon, iconSz, fgFn))
	}
	faceKids = append(faceKids, core.Text{
		ContentFunc: labelFn,
		MaxLines:    1,
		Style:       core.Style{FontSize: fontSz, FontWeight: weight, FlexShrink: core.NoShrink},
		StyleFunc:   ui.Colored(fgFn),
	})
	if spec.Shortcut != "" && !m.touch {
		shortLabel := strings.ToUpper(spec.Shortcut)
		if strings.HasPrefix(strings.ToLower(spec.Shortcut), "mod+") {
			key := strings.ToUpper(spec.Shortcut[4:])
			if cx.Env().OS() == core.OSMacOS {
				shortLabel = "⌘" + key
			} else {
				shortLabel = "Ctrl+" + key
			}
		}
		faceKids = append(faceKids, core.Text{
			Content:  shortLabel,
			MaxLines: 1,
			Style:    core.Style{FontSize: 10.5, FontWeight: core.FontWeightMedium, FlexShrink: core.NoShrink},
			StyleFunc: ui.Colored(func() core.Color {
				return fgFn().Faded(0.68)
			}),
		})
	}

	borderW := core.Points(1)
	if spec.Variant == modernBtnPrimary || spec.Variant == modernBtnGhost {
		borderW = 0
	}

	faceStyleFn := func() core.Style {
		dis := isDisabled()
		var op core.Opacity
		if dis {
			op = core.Alpha(0.42)
		}
		switch spec.Variant {
		case modernBtnPrimary:
			bg := colors.Text()
			st := core.Style{Background: bg, Opacity: op}
			if !dis && !m.touch {
				st.Hover = &core.Style{Background: bg.Faded(0.86)}
				st.Active = &core.Style{Transform: tactilePressTransform(cx)}
			}
			return st
		case modernBtnGhost:
			st := core.Style{Background: core.Transparent, Opacity: op}
			if !dis && !m.touch {
				st.Hover = &core.Style{Background: colors.Text().Faded(0.06)}
				st.Active = &core.Style{Background: colors.Text().Faded(0.10), Transform: tactilePressTransform(cx)}
			}
			return st
		case modernBtnDanger:
			red := core.RGB(0xd92d20)
			st := core.Style{
				Background:  red.Faded(0.08),
				BorderColor: red.Faded(0.24),
				Opacity:     op,
			}
			if !dis && !m.touch {
				st.Hover = &core.Style{Background: red.Faded(0.14)}
				st.Active = &core.Style{Transform: tactilePressTransform(cx)}
			}
			return st
		default:
			st := core.Style{
				Background:  colors.Surface(),
				BorderColor: colors.Border(),
				Opacity:     op,
			}
			if !dis && !m.touch {
				st.Hover = &core.Style{Background: colors.Text().Faded(0.05).Over(colors.Surface())}
				st.Active = &core.Style{Transform: tactilePressTransform(cx)}
			}
			return st
		}
	}

	if !m.touch {
		return base.Button{
			TestID:    spec.TestID,
			LabelFunc: labelFn,
			Disabled:  spec.Disabled,
			OnPress: func(core.PressEvent) {
				if !isDisabled() && spec.OnPress != nil {
					spec.OnPress()
				}
			},
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Gap:            4,
				Height:         core.Pt(faceH),
				Padding:        core.Edges{Left: padL, Right: padR},
				CornerRadius:   radius,
				BorderCurve:    core.BorderCurveContinuous,
				BorderWidth:    borderW,
				FlexShrink:     core.NoShrink,
				Transition:     tactileTransition(cx),
			},
			StyleFunc: faceStyleFn,
			Children:  faceKids,
		}
	}

	vBleed := -(m.btnHeight - faceH) / 2
	if spec.StackSafe {
		vBleed = -4
	}
	return base.Button{
		TestID:    spec.TestID,
		LabelFunc: labelFn,
		Disabled:  spec.Disabled,
		OnPress: func(core.PressEvent) {
			if !isDisabled() && spec.OnPress != nil {
				spec.OnPress()
			}
		},
		Style: core.Style{
			MinHeight:      core.Pt(m.btnHeight),
			MinWidth:       core.Pt(m.btnHeight),
			Margin:         core.Edges{Top: vBleed, Bottom: vBleed},
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			FlexShrink:     core.NoShrink,
			Transition:     tactileTransition(cx),
		},
		StyleFunc: func() core.Style {
			if isDisabled() {
				return core.Style{}
			}
			return core.Style{
				Active: &core.Style{Transform: tactilePressTransform(cx)},
			}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					Gap:            4,
					Height:         core.Pt(faceH),
					Padding:        core.Edges{Left: padL, Right: padR},
					CornerRadius:   radius,
					BorderCurve:    core.BorderCurveContinuous,
					BorderWidth:    borderW,
				},
				StyleFunc: faceStyleFn,
				Children:  faceKids,
			},
		},
	}
}

func modernFieldStyle(m uiMetrics) core.Style {
	h := core.Points(28)
	if m.touch {
		h = 34
	}
	return core.Style{
		Height:       core.Pt(h),
		Padding:      core.Symmetric(0, 9),
		FontSize:     m.bodySize,
		CornerRadius: 7,
		BorderCurve:  core.BorderCurveContinuous,
	}
}

func (a *airApp) renderSurface(cx *core.Scope, compactPanel bool) core.Node {
	a.registerSurface(cx)
	surfCx := cx
	colors := ui.ColorsOf(cx)
	m := metricsFor(cx, compactPanel)
	dragOver := core.NewSignal(cx, false)

	prof := surfaceProfileOf(cx)
	if prof.IsDesktop {
		// Desktop windows and menubar popovers use native desktop dialogs/in-panel views (never mobile bottom sheets),
		// preserving curAdapt.System and curAdapt.Touch so headless simulation tests measure vector controls cleanly.
		curAdapt := ui.AdaptOf(cx)
		if curAdapt.Compact != ui.CompactOff {
			ui.SetAdapt(cx, ui.Adapt{Touch: curAdapt.Touch, Compact: ui.CompactOff, System: curAdapt.System})
		}
		// Allow Cmd+V / Ctrl+V anywhere outside focused text inputs to paste & send files, images, or text.
		cx.OnKey("mod+v", a.manualPushClipboard)
		cx.OnKey("mod+q", a.quitApp)
		cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() {
			switch {
			case a.settingsOpen.GetUntracked():
				a.closeSettings()
			case a.isWritingUntracked():
				a.closeTextComposer(true)
			case a.isFeedSearchActiveUntracked():
				a.closeFeedSearch()
			}
		})
		if desktop.CanQuickLook(cx) {
			cx.OnKey("space", func() {
				if a.settingsOpen.GetUntracked() || a.isWritingUntracked() || a.feedSearchOpen.GetUntracked() {
					return
				}
				for _, it := range a.feed.GetUntracked() {
					if hasLocalFile(it.Path) {
						desktop.QuickLook(cx, []string{it.Path}, 0)
						return
					}
					if len(it.BatchChildren) > 0 && hasLocalFile(it.BatchChildren[0].Path) {
						var paths []string
						for _, ch := range it.BatchChildren {
							if hasLocalFile(ch.Path) {
								paths = append(paths, ch.Path)
							}
						}
						if len(paths) > 0 {
							desktop.QuickLook(cx, paths, 0)
							return
						}
					}
				}
			})
		}
	}

	var bodyChildren []core.Node
	if m.touch {
		bodyChildren = []core.Node{
			a.renderPermissionBanner(cx, m),
			a.renderTopBar(cx, m),
			a.renderFailedTransferBanner(cx, m),
			a.renderIncomingOffersBanner(cx, m),
			a.renderUntrustedBanner(cx, m),
			a.renderPausedBanner(cx, m),
			a.renderOutboxSection(cx, m),
			a.renderRecentFeed(cx, surfCx, m),
			a.renderUndoBanner(cx, m),
			a.renderMobileBottomDock(cx, surfCx, m),
			a.renderImagePreviewSheet(cx, m),
			a.renderFullTextSheet(cx, m),
			a.renderShareTargetSheet(cx, m),
			a.renderSettingsSheet(cx, m),
			ui.Toasts{Toaster: a.toaster, Placement: ui.ToastTop},
		}
	} else {
		bodyChildren = []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				if a.settingsOpen.Get() {
					return a.renderDesktopSettingsPanel(cx, m)
				}
				return core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Gap: 8},
					Children: []core.Node{
						a.renderPermissionBanner(cx, m),
						a.renderTopBar(cx, m),
						a.renderIncomingOffersBanner(cx, m),
						a.renderUntrustedBanner(cx, m),
						a.renderPausedBanner(cx, m),
						a.renderClipPausedBanner(cx, m),
						a.renderDesktopComposerBar(cx, m, dragOver),
						a.renderFailedTransferBanner(cx, m),
						a.renderDesktopLiveProgress(cx, m),
						a.renderOutboxSection(cx, m),
						a.renderRecentFeed(cx, surfCx, m),
						a.renderUndoBanner(cx, m),
					},
				}
			}),
			a.renderImagePreviewSheet(cx, m),
			a.renderFullTextSheet(cx, m),
			a.renderShareTargetSheet(cx, m),
			ui.Toasts{Toaster: a.toaster, Placement: ui.ToastBottom},
		}
	}

	padEnv := core.EnvEdges{Top: core.EnvSafeArea, Bottom: core.EnvSafeArea}
	if m.touch {
		// Mobile bottom dock handles Bottom safeArea vs KeyboardHeight dynamically without double-counting.
		padEnv = core.EnvEdges{Top: core.EnvSafeArea, Left: core.EnvSafeArea, Right: core.EnvSafeArea}
	}

	vPad := core.Points(10)
	if m.touch || compactPanel {
		vPad = 8
	}
	rootView := core.View{
		TestID: "airsend-root",
		Style: core.Style{
			FlexGrow:   1,
			Padding:    core.Symmetric(vPad, m.pad),
			PaddingEnv: padEnv,
			Gap:        8,
		},
		StyleFunc: func() core.Style {
			if prof.CanDragFiles && dragOver.Get() {
				return core.Style{
					Background:  ui.TintsOf(cx).Accent().Over(colors.Background()),
					BorderWidth: 2,
					BorderColor: colors.Accent(),
				}
			}
			return core.Style{Background: colors.Background()}
		},
		Children: bodyChildren,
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
					Padding:      core.Symmetric(6, 10),
					CornerRadius: 10,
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
					modernBtn(cx, m, modernBtnSpec{
						Variant:  modernBtnSecondary,
						TextFunc: func() string { return locales.PermOpenSettingsBtn(cx) },
						OnPress: func() {
							cx.OpenPermissionSettings(core.PermissionLocalNetwork, nil)
						},
					}),
				},
			}
		}
		prof := surfaceProfileOf(cx)
		showNotifBanner := a.notifDenied.Get() && (!prof.SupportsAndroidResidentService || a.prefs.Get().KeepRunning)
		if showNotifBanner {
			return core.View{
				TestID: "banner-notif",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Padding:      core.Symmetric(6, 10),
					CornerRadius: 10,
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
					modernBtn(cx, m, modernBtnSpec{
						Variant:  modernBtnSecondary,
						TextFunc: func() string { return locales.PermOpenSettingsBtn(cx) },
						OnPress: func() {
							if prof.IsAndroid && cx.HasHost() {
								a.openAndroidNotificationSettings()
								return
							}
							cx.OpenPermissionSettings(core.PermissionNotifications, nil)
						},
					}),
				},
			}
		}
		if surfaceProfileOf(cx).SupportsAndroidResidentService && a.prefs.Get().KeepRunning && (a.batteryOptRestricted.Get() || a.bgRestricted.Get()) {
			return core.View{
				TestID: "banner-battery-opt",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Padding:      core.Symmetric(6, 10),
					CornerRadius: 10,
					BorderCurve:  core.BorderCurveContinuous,
				},
				StyleFunc: ui.Filled(colors.Inset),
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return locales.PermBatteryOptDenied(cx) },
						MaxLines:    2,
						Style:       core.Style{FontSize: m.subSize, FlexGrow: 1, FlexShrink: core.Shrink(1)},
						StyleFunc:   ui.Colored(colors.Text),
					},
					modernBtn(cx, m, modernBtnSpec{
						TestID:   "btn-banner-battery-opt",
						Variant:  modernBtnSecondary,
						TextFunc: func() string { return locales.PermOpenSettingsBtn(cx) },
						OnPress:  a.requestIgnoreBatteryOptimization,
					}),
				},
			}
		}
		return nil
	})
}

func (a *airApp) renderMobileLiveProgressPill(cx *core.Scope, pr *activeProgress) core.Node {
	islandBg := core.RGB(0x111216)
	islandText := core.RGB(0xf5f5f7)
	islandAccent := core.RGB(0xff3b00)
	targetName := pr.Name
	if pr.Outgoing {
		if sel := a.selectedHex.Get(); sel != "" {
			for _, p := range a.trustedPeersTracked() {
				if p.ID.Hex() == sel {
					targetName = p.Alias
					break
				}
			}
		} else if list := a.trustedPeersTracked(); len(list) == 1 {
			targetName = list[0].Alias
		} else if list := a.explicitTrustedPeersTracked(); len(list) > 1 {
			targetName = locales.AllPeersChip(cx, fmt.Sprintf("%d", len(list)))
		}
	}
	title := targetName
	if pr.Waiting {
		title = pr.Name
	} else if pr.Preparing {
		title = locales.PreparingMedia(cx)
	} else if pr.Total > 1 {
		title = fmt.Sprintf("%s %d/%d", targetName, pr.Index, pr.Total)
	}
	pct := max(0, min(100, pr.Percent))
	pctLabel := fmt.Sprintf("%d%%", pct)
	if pr.Preparing || pr.Waiting {
		pctLabel = ""
	}
	dirIcon := func() *core.SVG {
		if pr.Outgoing {
			return lucide.ArrowUp()
		}
		return lucide.ArrowDown()
	}

	var leading core.Node
	if surfaceProfileOf(cx).IsAndroid {
		leading = core.View{
			Style: core.Style{
				Width:          core.Pt(26),
				Height:         core.Pt(26),
				CornerRadius:   999,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
				Background:     islandAccent,
			},
			Children: []core.Node{
				ui.IconOf(dirIcon, 14, func() core.Color { return core.RGB(0xffffff) }),
			},
		}
	} else {
		leading = core.View{
			Style: core.Style{
				Width:          core.Pt(26),
				Height:         core.Pt(26),
				CornerRadius:   999,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
				Background:     core.RGBA(0xffffff, 0.14),
			},
			Children: []core.Node{
				ui.IconOf(dirIcon, 13, func() core.Color { return islandAccent }),
			},
		}
	}

	return core.View{
		TestID: "transfer-progress",
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          10,
			Height:       core.Pt(42),
			Padding:      core.Symmetric(0, 8),
			CornerRadius: 999,
			BorderCurve:  core.BorderCurveContinuous,
			Background:   islandBg,
			FlexGrow:     1,
			Transition:   expressiveTransition(cx),
			Shadows: []core.BoxShadow{
				{Offset: core.Point{Y: 6}, Blur: 18, Color: core.RGBA(0x111216, 0.22)},
			},
		},
		Children: []core.Node{
			leading,
			core.View{
				Style: core.Style{
					FlexGrow:   1,
					FlexShrink: core.Shrink(1),
					MinWidth:   core.Pt(0),
					Gap:        5,
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
						Children: []core.Node{
							core.Text{
								Content:  title,
								MaxLines: 1,
								Style: core.Style{
									FontSize:    12,
									FontWeight:  core.FontWeightSemibold,
									FontVariant: core.FontTabularNums,
									Color:       islandText,
									FlexGrow:    1,
									FlexShrink:  core.Shrink(1),
									MinWidth:    core.Pt(0),
								},
							},
							core.Show{
								When: func() bool { return pctLabel != "" },
								Then: func(cx *core.Scope) core.Node {
									return core.Text{
										Content:  pctLabel,
										MaxLines: 1,
										Style: core.Style{
											FontSize:    11,
											FontWeight:  core.FontWeightSemibold,
											FontVariant: core.FontTabularNums,
											Color:       islandAccent,
											FlexShrink:  core.NoShrink,
										},
									}
								},
							},
						},
					},
					core.View{
						TestID: "progress-bar",
						Style: core.Style{
							Width:        core.Pct(100),
							Height:       core.Pt(3),
							CornerRadius: 999,
							Background:   core.RGBA(0xffffff, 0.16),
							Overflow:     core.Hidden,
						},
						Children: []core.Node{
							core.View{
								Style: core.Style{
									Width:        core.Pct(float32(max(4, pct))),
									Height:       core.Pt(3),
									CornerRadius: 999,
									Background:   islandAccent,
									Transition:   tactileTransition(cx),
								},
							},
						},
					},
				},
			},
			base.Button{
				TestID:    "btn-cancel-transfer",
				LabelFunc: func() string { return locales.CancelBtn(cx) },
				OnPress: func(core.PressEvent) {
					a.haptic(core.HapticSelection)
					a.cancelTransfer()
				},
				Style: core.Style{
					Width:          core.Pt(minTouchTargetPoints(cx)),
					Height:         core.Pt(minTouchTargetPoints(cx)),
					CornerRadius:   999,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					FlexShrink:     core.NoShrink,
					Margin:         core.Edges{Right: -6},
					Transition:     tactileTransition(cx),
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Active: &core.Style{Transform: tactilePressTransform(cx)},
					}
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Width:          core.Pt(26),
							Height:         core.Pt(26),
							CornerRadius:   999,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifyCenter,
							Background:     core.RGBA(0xffffff, 0.16),
						},
						Children: []core.Node{
							ui.IconOf(lucide.X, 13, func() core.Color { return islandText }),
						},
					},
				},
			},
		},
	}
}

func tactileIconButton(cx *core.Scope, m uiMetrics, testID string, icon func() *core.SVG, labelFn func() string, onPress func()) core.Node {
	if !m.touch {
		return ui.IconButton{
			TestID:    testID,
			Icon:      icon,
			Size:      m.iconBtnSz,
			LabelFunc: labelFn,
			OnPress:   onPress,
		}
	}
	colors := ui.ColorsOf(cx)
	return base.Button{
		TestID:    testID,
		LabelFunc: labelFn,
		OnPress:   func(core.PressEvent) { onPress() },
		Style: core.Style{
			Width:          core.Pt(m.iconBtnSz),
			Height:         core.Pt(m.iconBtnSz),
			CornerRadius:   999,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			FlexShrink:     core.NoShrink,
			Transition:     tactileTransition(cx),
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Active: &core.Style{Transform: tactilePressTransform(cx)},
			}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Width:          core.Pt(28),
					Height:         core.Pt(28),
					CornerRadius:   999,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background: colors.Text().Faded(0.06),
					}
				},
				Children: []core.Node{
					ui.IconOf(icon, 13.5, colors.Muted),
				},
			},
		},
	}
}

func (a *airApp) renderTopBar(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	if m.touch {
		settingsBtn := base.Button{
			TestID:    "btn-settings",
			LabelFunc: func() string { return locales.SettingsTitle(cx) },
			OnPress: func(core.PressEvent) {
				a.haptic(core.HapticSelection)
				a.aliasDraft.Set(a.prefs.GetUntracked().Alias)
				a.settingsOpen.Set(true)
			},
			Style: core.Style{
				Width:          core.Pt(m.iconBtnSz),
				Height:         core.Pt(m.iconBtnSz),
				CornerRadius:   999,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
				Transition:     tactileTransition(cx),
			},
			StyleFunc: func() core.Style {
				return core.Style{
					Active: &core.Style{Transform: tactilePressTransform(cx)},
				}
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{
						Width:          core.Pt(30),
						Height:         core.Pt(30),
						CornerRadius:   999,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						BorderWidth:    1,
					},
					StyleFunc: func() core.Style {
						return core.Style{
							Background:  colors.Surface(),
							BorderColor: colors.Border(),
						}
					},
					Children: []core.Node{
						ui.IconOf(lucide.Settings, 14, colors.Text),
					},
				},
			},
		}

		peerHeaderRow := core.View{
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        4,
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
				settingsBtn,
			},
		}

		return core.View{
			Children: []core.Node{
				peerHeaderRow,
				core.Dynamic(func(cx *core.Scope) core.Node {
					pr := a.transferring.Get()
					if pr == nil {
						return nil
					}
					return core.View{
						Style:    core.Style{Margin: core.Edges{Top: 8}},
						Children: []core.Node{a.renderMobileLiveProgressPill(cx, pr)},
					}
				}),
			},
		}
	}

	prof := surfaceProfileOf(cx)
	var trailing []core.Node
	if prof.SupportsTimedClipboardPause {
		trailing = append(trailing, core.Show{
			When: func() bool { return a.prefs.Get().AutoClipboard },
			Then: func(cx *core.Scope) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					paused := a.isClipboardPauseTracked()
					return base.Button{
						TestID: "btn-pause-clip-15m",
						LabelFunc: func() string {
							if paused {
								return locales.ClipResumeBtn(cx)
							}
							return locales.ClipPause15mBtn(cx)
						},
						OnPress: func(core.PressEvent) {
							if a.isClipboardPauseActive() {
								a.resumeClipboardSync()
							} else {
								a.pauseClipboardSyncFor(15 * time.Minute)
							}
						},
						Style: core.Style{
							Width:          core.Pt(m.iconBtnSz),
							Height:         core.Pt(m.iconBtnSz),
							CornerRadius:   999,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifyCenter,
							FlexShrink:     core.NoShrink,
							Transition:     tactileTransition(cx),
						},
						StyleFunc: func() core.Style {
							if paused {
								return core.Style{Background: core.RGB(0xff9f0a)}
							}
							return core.Style{
								Background: colors.Inset(),
								Hover:      &core.Style{Background: colors.Hover().Over(colors.Surface())},
							}
						},
						Children: []core.Node{
							ui.IconOf(lucide.Clock, 14, func() core.Color {
								if paused {
									return core.RGB(0xffffff)
								}
								return colors.Muted()
							}),
						},
					}
				})
			},
		})
	}
	trailing = append(trailing, ui.IconButton{
		TestID:    "btn-settings",
		Icon:      lucide.Settings,
		Size:      m.iconBtnSz,
		LabelFunc: func() string { return locales.SettingsTitle(cx) },
		OnPress: func() {
			a.haptic(core.HapticSelection)
			a.openSettings()
		},
	})

	rowKids := []core.Node{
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
	}
	rowKids = append(rowKids, trailing...)
	return core.View{
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        6,
		},
		Children: rowKids,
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
		now := a.liveNowTick.Get()
		if cur := time.Now().Unix(); cur > now {
			now = cur
		}
		until := a.clipPauseUntil.Get()
		if until <= 0 || now >= until {
			return nil
		}
		rem := max(1, int((until-now+59)/60))
		return core.View{
			TestID: "banner-clip-paused",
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
					Background:  colors.Inset(),
					BorderColor: colors.Border(),
				}
			},
			Children: []core.Node{
				ui.IconOf(lucide.Clock, 13.5, colors.Accent),
				core.Text{
					ContentFunc: func() string { return locales.ClipPausedActiveLabel(cx, fmt.Sprintf("%d", rem)) },
					MaxLines:    1,
					Style:       core.Style{FontSize: m.subSize, FontVariant: core.FontTabularNums, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc:   ui.Colored(colors.Text),
				},
				modernBtn(cx, m, modernBtnSpec{
					TestID:   "btn-resume-clip",
					Variant:  modernBtnSecondary,
					TextFunc: func() string { return locales.ClipResumeBtn(cx) },
					OnPress:  a.resumeClipboardSync,
				}),
			},
		}
	})
}

func (a *airApp) renderMeshBar(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	mode := core.NewMemo(cx, func() int {
		vis := a.visibleTrustedPeersTracked()
		sleep := a.sleepingTrustedPeersTracked()
		total := len(vis) + len(sleep)
		if total == 0 {
			return 0
		}
		pr := a.prefs.Get()
		if len(vis) == 1 && len(sleep) == 0 && !pr.ManualSingleTarget && pr.trustedDirectSendEnabled() && a.isExplicitlyTrustedTracked(vis[0].ID.Hex()) && !a.isPeerReconnectingTracked(vis[0].ID.Hex()) {
			return 1
		}
		return 2
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		switch mode.Get() {
		case 0:
			pillH := core.Points(27)
			if m.touch {
				pillH = 30
			}
			return core.View{
				TestID: "mesh-searching",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          6,
					Height:       core.Pt(pillH),
					Padding:      core.Symmetric(0, 10),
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
					core.View{Style: core.Style{Width: core.Pt(6.5), Height: core.Pt(6.5), CornerRadius: 99, Background: core.RGB(0xff9f0a), FlexShrink: core.NoShrink}},
					core.Text{
						ContentFunc: func() string { return locales.SearchingPeers(cx) },
						MaxLines:    1,
						Style:       core.Style{FontSize: m.subSize, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						StyleFunc:   ui.Colored(colors.Muted),
					},
				},
			}
		case 1:
			return a.renderSinglePeerPill(cx, m)
		default:
			return a.renderDirectPeerPills(cx, m)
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
		pr := a.prefs.Get()
		if pr.ManualSingleTarget {
			b.WriteString("M1\n")
		}
		if pr.trustedDirectSendEnabled() {
			b.WriteString("TD1\n")
		}
		for _, p := range a.visibleTrustedPeersTracked() {
			b.WriteString(p.ID.Hex())
			b.WriteByte(0)
			b.WriteString(p.Alias)
			b.WriteByte(0)
			b.WriteString(p.Platform)
			b.WriteByte(0)
			b.WriteString(p.Model)
			b.WriteByte(0)
			b.WriteString(airpipe.PeerLinkKind(p))
			b.WriteByte(0)
			if a.isPeerReconnectingTracked(p.ID.Hex()) {
				b.WriteByte('R')
			} else if a.isExplicitlyTrustedTracked(p.ID.Hex()) {
				b.WriteByte('T')
			} else {
				b.WriteByte('N')
			}
			b.WriteByte('\n')
		}
		for _, sp := range a.sleepingTrustedPeersTracked() {
			b.WriteString("S:")
			b.WriteString(sp.HexID)
			b.WriteByte(0)
			b.WriteString(sp.Alias)
			b.WriteByte('\n')
		}
		return b.String()
	})

	type trackedPill struct {
		ref    *core.Ref
		active func() bool
	}

	pill := func(testID, dropTargetHex string, icon func() *core.SVG, labelFn func() string, activeFn func() bool, peer *airpipe.PeerInfo, onPress func()) (core.Node, trackedPill) {
		var faceRef core.Ref
		dragHover := core.NewSignal(cx, false)
		var children []core.Node
		if peer != nil {
			children = append(children, renderPeerStatusDot(cx, *peer, 6))
		}
		if !m.touch && peer == nil {
			children = append(children, ui.IconOf(icon, iconSz, func() core.Color {
				if activeFn() || dragHover.Get() {
					return colors.Accent()
				}
				return colors.Muted()
			}))
		}
		children = append(children, core.Text{
			ContentFunc: labelFn,
			MaxLines:    1,
			Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold, FontVariant: core.FontTabularNums, MaxWidth: core.Pt(126)},
			StyleFunc: func() core.Style {
				if activeFn() || dragHover.Get() {
					if m.touch {
						return core.Style{Color: colors.Background()}
					}
					return core.Style{Color: colors.Text()}
				}
				return core.Style{Color: colors.Muted()}
			},
		})
		if peer != nil {
			if badge := renderPeerLinkBadge(cx, *peer); badge != nil {
				children = append(children, badge)
			}
			hexID := peer.ID.Hex()
			if !a.isExplicitlyTrustedTracked(hexID) {
				children = append(children, core.View{
					Style: core.Style{
						Padding:      core.Symmetric(1, 5),
						CornerRadius: 999,
						FlexShrink:   core.NoShrink,
					},
					StyleFunc: func() core.Style {
						if activeFn() && m.touch {
							return core.Style{Background: core.RGBA(0xffffff, 0.18)}
						}
						return core.Style{Background: colors.Text().Faded(0.08)}
					},
					Children: []core.Node{
						core.Text{
							ContentFunc: func() string { return locales.PeerNearbyBadge(cx) },
							MaxLines:    1,
							Style:       core.Style{FontSize: 10, FontWeight: core.FontWeightMedium},
							StyleFunc: func() core.Style {
								if activeFn() && m.touch {
									return core.Style{Color: core.RGBA(0xffffff, 0.85)}
								}
								return core.Style{Color: colors.Muted()}
							},
						},
					},
				})
			}
		}
		faceStyleFn := func() core.Style {
			if activeFn() {
				if m.touch {
					return core.Style{
						Background:  core.Transparent,
						BorderColor: core.Transparent,
					}
				}
				return core.Style{
					Background:  core.Transparent,
					BorderColor: core.Transparent,
					Hover:       &core.Style{Shadows: ui.FinOf(cx).Raised().Shadows},
					Active:      &core.Style{Transform: tactilePressTransform(cx)},
				}
			}
			if dragHover.Get() && !m.touch {
				return core.Style{
					Background:  ui.TintsOf(cx).Accent().Over(colors.Surface()),
					BorderColor: colors.Accent(),
					Hover:       &core.Style{Shadows: ui.FinOf(cx).Raised().Shadows},
					Active:      &core.Style{Transform: tactilePressTransform(cx)},
				}
			}
			if m.touch {
				return core.Style{
					Background:  core.Transparent,
					BorderColor: colors.Border(),
				}
			}
			return core.Style{
				Background:  core.Transparent,
				BorderColor: colors.Border(),
				Hover:       &core.Style{Background: colors.Hover().Over(colors.Surface()), Shadows: ui.FinOf(cx).Raised().Shadows},
				Active:      &core.Style{Transform: tactilePressTransform(cx)},
			}
		}

		var btn base.Button
		if m.touch {
			btn = base.Button{
				TestID:    testID,
				LabelFunc: labelFn,
				OnPress:   func(core.PressEvent) { onPress() },
				Style: core.Style{
					MinHeight:      core.Pt(m.btnHeight),
					MinWidth:       core.Pt(m.btnHeight),
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					FlexShrink:     core.NoShrink,
					Transition:     tactileTransition(cx),
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Active: &core.Style{Transform: tactilePressTransform(cx)},
					}
				},
				Children: []core.Node{
					core.View{
						Ref: &faceRef,
						Style: core.Style{
							Direction:    core.Row,
							AlignItems:   core.AlignCenter,
							Gap:          4.5,
							Height:       core.Pt(29),
							Padding:      core.Symmetric(0, 8),
							CornerRadius: 999,
							BorderWidth:  1,
						},
						StyleFunc: faceStyleFn,
						Children:  children,
					},
				},
			}
		} else {
			btn = base.Button{
				Ref:       &faceRef,
				TestID:    testID,
				LabelFunc: labelFn,
				OnPress:   func(core.PressEvent) { onPress() },
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          5,
					Height:       core.Pt(27),
					Padding:      core.Symmetric(0, 9),
					CornerRadius: 999,
					BorderWidth:  1,
					FlexShrink:   core.NoShrink,
					Transition:   tactileTransition(cx),
				},
				StyleFunc: faceStyleFn,
				Children:  children,
			}
		}
		var node core.Node = btn
		if peer != nil && !m.touch {
			pCopy := *peer
			node = a.wrapPeerTrustContextMenu(cx, pCopy, btn)
		}
		tp := trackedPill{ref: &faceRef, active: activeFn}
		if !surfaceProfileOf(cx).CanDragFiles {
			return node, tp
		}
		return core.View{
			Style:           core.Style{FlexShrink: core.NoShrink},
			OnFileDragEnter: func() { dragHover.Set(true) },
			OnFileDragLeave: func() { dragHover.Set(false) },
			OnFileDrop: func(uris []string) {
				dragHover.Set(false)
				a.dropURIsToPeer(uris, dropTargetHex)
			},
			Children: []core.Node{node},
		}, tp
	}

	return core.Scroll{
		TestID:        "mesh-pills",
		Horizontal:    true,
		HideIndicator: true,
		Style:         core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				_ = peerTopology.Get()
				return core.Untracked(cx, func() core.Node {
					list := a.visibleTrustedPeersTracked()
					sleepList := a.sleepingTrustedPeersUntracked()
					pr := a.prefs.GetUntracked()
					explicitTrustedCount := len(a.explicitTrustedPeersTracked())
					pills := make([]core.Node, 0, len(list)+len(sleepList)+2)
					tracked := make([]trackedPill, 0, len(list)+len(sleepList)+1)
					if !pr.ManualSingleTarget && pr.trustedDirectSendEnabled() && explicitTrustedCount > 1 {
						n, tp := pill(
							"peer-all",
							"",
							lucide.Layers,
							func() string {
								return locales.AllPeersChip(cx, fmt.Sprintf("%d", len(a.explicitTrustedPeersTracked())))
							},
							func() bool { return a.selectedHex.Get() == "" },
							nil,
							func() { a.selectPeer("") },
						)
						pills = append(pills, n)
						tracked = append(tracked, tp)
					}
					for _, p := range list {
						peer := p
						hexID := peer.ID.Hex()
						reconn := a.isPeerReconnectingUntracked(hexID)
						labelFn := func() string {
							if reconn {
								return peer.Alias + " · " + locales.PeerReconnecting(cx)
							}
							return peer.Alias
						}
						n, tp := pill(
							"peer-"+hexID,
							hexID,
							peerIcon(peer),
							labelFn,
							func() bool {
								sel := a.selectedHex.Get()
								curPr := a.prefs.Get()
								if sel == "" && !curPr.ManualSingleTarget && curPr.trustedDirectSendEnabled() && a.isExplicitlyTrustedTracked(hexID) {
									return len(a.explicitTrustedPeersTracked()) == 1
								}
								return sel == hexID
							},
							&peer,
							func() { a.selectPeer(hexID) },
						)
						pills = append(pills, n)
						tracked = append(tracked, tp)
					}
					for _, sp := range sleepList {
						sleep := sp
						hexID := sleep.HexID
						isOnly := len(list) == 0 && len(sleepList) == 1 && !pr.ManualSingleTarget
						var sleepRef core.Ref
						sleepActive := func() bool {
							sel := a.selectedHex.Get()
							return sel == hexID || (isOnly && sel == "")
						}
						sleepKids := []core.Node{
							core.View{Style: core.Style{Width: core.Pt(6), Height: core.Pt(6), CornerRadius: 99, Background: core.RGB(0x8e939e), FlexShrink: core.NoShrink}},
							core.Text{
								Content:  sleep.Alias,
								MaxLines: 1,
								Style:    core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold, MaxWidth: core.Pt(104)},
								StyleFunc: func() core.Style {
									if sleepActive() && m.touch {
										return core.Style{Color: colors.Background()}
									}
									return core.Style{Color: colors.Text()}
								},
							},
							core.Text{
								ContentFunc: func() string { return locales.PeerSleeping(cx) },
								MaxLines:    1,
								Style:       core.Style{FontSize: 10},
								StyleFunc: func() core.Style {
									if sleepActive() && m.touch {
										return core.Style{Color: colors.Background().Faded(0.68)}
									}
									return core.Style{Color: colors.Muted()}
								},
							},
						}
						sleepFaceStyle := func() core.Style {
							if sleepActive() {
								return core.Style{
									Background:  core.Transparent,
									BorderColor: core.Transparent,
								}
							}
							return core.Style{
								Background:  core.Transparent,
								BorderColor: colors.Border(),
							}
						}
						if m.touch {
							pills = append(pills, base.Button{
								TestID: "peer-sleep-" + hexID,
								LabelFunc: func() string {
									return sleep.Alias + " · " + locales.PeerSleeping(cx)
								},
								OnPress: func(core.PressEvent) { a.selectPeer(hexID) },
								Style: core.Style{
									MinHeight:      core.Pt(m.btnHeight),
									MinWidth:       core.Pt(m.btnHeight),
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifyCenter,
									FlexShrink:     core.NoShrink,
								},
								Children: []core.Node{
									core.View{
										Ref: &sleepRef,
										Style: core.Style{
											Direction:    core.Row,
											AlignItems:   core.AlignCenter,
											Gap:          5,
											Height:       core.Pt(29),
											Padding:      core.Symmetric(0, 9.5),
											CornerRadius: 999,
											BorderWidth:  1,
										},
										StyleFunc: sleepFaceStyle,
										Children:  sleepKids,
									},
								},
							})
						} else {
							pills = append(pills, base.Button{
								Ref:    &sleepRef,
								TestID: "peer-sleep-" + hexID,
								LabelFunc: func() string {
									return sleep.Alias + " · " + locales.PeerSleeping(cx)
								},
								OnPress: func(core.PressEvent) { a.selectPeer(hexID) },
								Style: core.Style{
									Direction:    core.Row,
									AlignItems:   core.AlignCenter,
									Gap:          5,
									Height:       core.Pt(27),
									Padding:      core.Symmetric(0, 9),
									CornerRadius: 999,
									BorderWidth:  1,
									FlexShrink:   core.NoShrink,
								},
								StyleFunc: sleepFaceStyle,
								Children:  sleepKids,
							})
						}
						tracked = append(tracked, trackedPill{ref: &sleepRef, active: sleepActive})
					}

					activeTargetRef := func() *core.Ref {
						for i := range tracked {
							if tracked[i].active() {
								return tracked[i].ref
							}
						}
						return nil
					}
					indicatorH := core.Points(27)
					indicatorTop := core.Points(0)
					if m.touch {
						indicatorH = 29
						indicatorTop = (m.btnHeight - indicatorH) / 2
					}
					indicator := core.View{
						TestID:           "mesh-active-indicator",
						PointerEvents:    core.PointerEventsNone,
						Follow:           activeTargetRef,
						FollowTransition: peerIndicatorFollowTransition(cx),
						Style: core.Style{
							Position:     core.Absolute,
							Top:          core.Pt(indicatorTop),
							Left:         core.Pt(0),
							Width:        core.Pt(0),
							Height:       core.Pt(indicatorH),
							CornerRadius: 999,
							BorderWidth:  1,
						},
						StyleFunc: func() core.Style {
							if activeTargetRef() == nil {
								return core.Style{
									Opacity:     core.Alpha(0),
									Background:  core.Transparent,
									BorderColor: core.Transparent,
								}
							}
							if m.touch {
								bg := colors.Text()
								return core.Style{
									Opacity:     core.Alpha(1),
									Background:  bg,
									BorderColor: bg,
								}
							}
							return core.Style{
								Opacity:     core.Alpha(1),
								Background:  ui.TintsOf(cx).Accent().Over(colors.Surface()),
								BorderColor: colors.Accent(),
							}
						},
					}

					pillGap := core.Points(5)
					if m.touch {
						pillGap = 4
					}
					rowChildren := make([]core.Node, 0, len(pills)+1)
					rowChildren = append(rowChildren, indicator)
					rowChildren = append(rowChildren, pills...)
					return core.View{
						Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: pillGap},
						Children: rowChildren,
					}
				})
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
			renderPeerStatusDot(cx, peer, 7),
		}
		if !m.touch {
			children = append(children, core.View{
				Style:    core.Style{FlexShrink: core.NoShrink},
				Children: []core.Node{ui.IconOf(peerIcon(peer), iconSz, colors.Accent)},
			})
		}
		children = append(children, core.Text{
			ContentFunc: func() string {
				if cur := a.trustedPeersTracked(); len(cur) > 0 {
					return cur[0].Alias
				}
				return peer.Alias
			},
			MaxLines: 1,
			Style:    core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			StyleFunc: func() core.Style {
				if m.touch {
					return core.Style{Color: colors.Background()}
				}
				return core.Style{Color: colors.Text()}
			},
		})
		if badge := renderPeerLinkBadge(cx, peer); badge != nil {
			children = append(children, badge)
		}
		if !m.touch {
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
		}
		pillFaceH := core.Points(27)
		if m.touch {
			pillFaceH = 30
		}
		pillStyle := core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          5,
			Height:       core.Pt(pillFaceH),
			Padding:      core.Symmetric(0, 10),
			CornerRadius: 999,
			BorderWidth:  1,
			FlexShrink:   core.Shrink(1),
			MinWidth:     core.Pt(0),
			Transition:   tactileTransition(cx),
		}
		dragHover := core.NewSignal(cx, false)
		singleView := core.View{
			TestID: "peer-" + hexID,
			Style:  pillStyle,
			StyleFunc: func() core.Style {
				if m.touch {
					bg := colors.Text()
					return core.Style{
						Background:  bg,
						BorderColor: bg,
					}
				}
				return core.Style{
					Background:  ui.TintsOf(cx).Accent().Over(colors.Surface()),
					BorderColor: colors.Accent(),
				}
			},
			Children: children,
		}
		if surfaceProfileOf(cx).CanDragFiles {
			singleView.OnFileDragEnter = func() { dragHover.Set(true) }
			singleView.OnFileDragLeave = func() { dragHover.Set(false) }
			singleView.OnFileDrop = func(uris []string) {
				dragHover.Set(false)
				a.dropURIsToPeer(uris, hexID)
			}
		}
		if !m.touch {
			return a.wrapPeerTrustContextMenu(cx, peer, singleView)
		}
		return singleView
	})
}

func renderRollingPhotoSendLabel(cx *core.Scope, a *airApp, colors ui.Colors) core.Node {
	prefix, suffix, hasSlot := strings.Cut(locales.SendSelectedPhotosBtn(cx, "\x00"), "\x00")
	if !hasSlot {
		return core.Text{
			ContentFunc: func() string { return locales.SendSelectedPhotosBtn(cx, fmt.Sprintf("%d", max(1, len(a.selectedRecentIDs.Get())))) },
			MaxLines:    1,
			Style:       core.Style{FontSize: 12.5, FontWeight: core.FontWeightSemibold, FontVariant: core.FontTabularNums},
			StyleFunc:   ui.Colored(colors.Background),
		}
	}

	initN := max(1, len(a.selectedRecentIDs.GetUntracked()))
	prevCount := initN
	curText := core.NewSignal(cx, fmt.Sprintf("%d", initN))
	oldText := core.NewSignal(cx, "")

	progress := core.NewAnimatedValue(cx, 1)
	dirVal := core.NewAnimatedValue(cx, 1)

	inY := core.Mul(core.Interpolate(progress, core.Interpolation{
		Input:  []float64{0, 1},
		Output: []float64{13, 0},
	}), dirVal)
	inOp := core.Interpolate(progress, core.Interpolation{
		Input:  []float64{0, 0.35, 1},
		Output: []float64{0, 0.85, 1},
	})
	inScale := core.Interpolate(progress, core.Interpolation{
		Input:  []float64{0, 1},
		Output: []float64{0.88, 1},
	})

	outY := core.Mul(core.Interpolate(progress, core.Interpolation{
		Input:  []float64{0, 1},
		Output: []float64{0, -13},
	}), dirVal)
	outOp := core.Interpolate(progress, core.Interpolation{
		Input:  []float64{0, 0.65, 1},
		Output: []float64{1, 0.15, 0},
	})
	outScale := core.Interpolate(progress, core.Interpolation{
		Input:  []float64{0, 1},
		Output: []float64{1, 0.88},
	})

	// Response ≈ 240ms, ζ ≈ 0.92: snappy across rapid taps with zero overshoot.
	rollSpring := core.SpringConfig{Stiffness: 685, Damping: 48, Mass: 1}
	core.Watch(cx, func() int {
		return len(a.selectedRecentIDs.Get())
	}, func(n int) {
		if n <= 0 || n == prevCount {
			return
		}
		dir := 1.0
		if n < prevCount {
			dir = -1.0
		}
		oldText.Set(fmt.Sprintf("%d", prevCount))
		curText.Set(fmt.Sprintf("%d", n))
		prevCount = n
		if ui.ReduceMotion(cx) {
			oldText.Set("")
			progress.Set(1)
			return
		}
		dirVal.Set(dir)
		progress.Set(0)
		cx.StartAnimation(core.Spring(progress, 1, rollSpring), func(done bool) {
			if done && oldText.GetUntracked() != "" {
				oldText.Set("")
			}
		})
	})

	digitStyle := core.Style{
		FontSize:    12.5,
		FontWeight:  core.FontWeightSemibold,
		FontVariant: core.FontTabularNums,
		LineHeight:  16,
		TextAlign:   core.TextAlignCenter,
	}

	var kids []core.Node
	if prefix != "" {
		kids = append(kids, core.Text{
			Content:   prefix,
			MaxLines:  1,
			Style:     core.Style{FontSize: 12.5, FontWeight: core.FontWeightSemibold},
			StyleFunc: ui.Colored(colors.Background),
		})
	}
	kids = append(kids, core.View{
		TestID: "send-photos-count-roller",
		Style: core.Style{
			Height:         core.Pt(18),
			Overflow:       core.Hidden,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
		},
		Children: []core.Node{
			core.Text{
				TestID:      "send-photos-count-old",
				ContentFunc: oldText.Get,
				MaxLines:    1,
				Style: core.Style{
					Position:      core.Absolute,
					Top:           core.Pt(0),
					Bottom:        core.Pt(0),
					Left:          core.Pt(0),
					Right:         core.Pt(0),
					PointerEvents: core.PointerEventsNone,
					FontSize:      digitStyle.FontSize,
					FontWeight:    digitStyle.FontWeight,
					FontVariant:   digitStyle.FontVariant,
					LineHeight:    digitStyle.LineHeight,
					TextAlign:     digitStyle.TextAlign,
					Animated: &core.AnimatedStyle{
						TranslateY: outY,
						Opacity:    outOp,
						Scale:      outScale,
					},
				},
				StyleFunc: ui.Colored(colors.Background),
			},
			core.Text{
				TestID:      "send-photos-count-cur",
				ContentFunc: curText.Get,
				MaxLines:    1,
				Style: core.Style{
					FontSize:    digitStyle.FontSize,
					FontWeight:  digitStyle.FontWeight,
					FontVariant: digitStyle.FontVariant,
					LineHeight:  digitStyle.LineHeight,
					TextAlign:   digitStyle.TextAlign,
					Animated: &core.AnimatedStyle{
						TranslateY: inY,
						Opacity:    inOp,
						Scale:      inScale,
					},
				},
				StyleFunc: ui.Colored(colors.Background),
			},
		},
	})
	if suffix != "" {
		kids = append(kids, core.Text{
			Content:   suffix,
			MaxLines:  1,
			Style:     core.Style{FontSize: 12.5, FontWeight: core.FontWeightSemibold},
			StyleFunc: ui.Colored(colors.Background),
		})
	}
	return core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
		},
		Children: kids,
	}
}

func (a *airApp) wrapPeerTrustContextMenu(cx *core.Scope, peer airpipe.PeerInfo, trigger core.Node) core.Node {
	hexID := peer.ID.Hex()
	alias := peer.Alias
	if a.isExplicitlyTrustedTracked(hexID) {
		return ui.ContextMenu{
			Trigger: trigger,
			Children: []core.Node{
				ui.MenuItem{
					Icon:     lucide.Trash,
					TextFunc: func() string { return locales.UntrustBtn(cx) },
					OnSelect: func() { a.untrustPeer(hexID) },
				},
			},
		}
	}
	return ui.ContextMenu{
		Trigger: trigger,
		Children: []core.Node{
			ui.MenuItem{
				Icon:     lucide.ShieldCheck,
				TextFunc: func() string { return locales.TrustBtn(cx) },
				OnSelect: func() { a.requestPairPeer(hexID, alias) },
			},
		},
	}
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

func (a *airApp) renderMobileBottomDock(cx, surfCx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	noTarget := func() bool { return !a.hasReadyTargetTracked() }
	hasDraft := func() bool { return strings.TrimSpace(a.draftText.Get()) != "" }
	isWriting := func() bool { return a.composerOpen.Get() || hasDraft() }
	writingActive := core.NewMemo(cx, isWriting)
	hasSelectedPhotos := core.NewMemo(cx, func() bool { return len(a.selectedRecentIDs.Get()) > 0 })
	selCountText := func() string { return fmt.Sprintf("%d", len(a.selectedRecentIDs.Get())) }

	const dockBarH = core.Points(38)
	dockBleed := -(m.btnHeight - dockBarH) / 2
	pillBleed := (m.btnHeight - 30) / 2

	dockSegmentBtn := func(testID string, primary bool, icon func() *core.SVG, labelFn func() string, onPress func()) core.Node {
		return base.Button{
			TestID:    testID,
			LabelFunc: labelFn,
			Disabled:  noTarget,
			OnPress: func(core.PressEvent) {
				if noTarget() {
					return
				}
				a.haptic(core.HapticSelection)
				onPress()
			},
			Style: core.Style{
				MinHeight:      core.Pt(m.btnHeight),
				Margin:         core.Edges{Top: dockBleed, Bottom: dockBleed},
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexGrow:       1,
				FlexShrink:     core.Shrink(1),
				MinWidth:       core.Pt(0),
				Transition:     tactileTransition(cx),
			},
			StyleFunc: func() core.Style {
				if noTarget() {
					return core.Style{Opacity: core.Alpha(0.42)}
				}
				return core.Style{
					Active: &core.Style{Transform: tactilePressTransform(cx)},
				}
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Gap:            4,
						Height:         core.Pt(30),
						Padding:        core.Symmetric(0, 10),
						CornerRadius:   999,
					},
					StyleFunc: func() core.Style {
						if primary && !noTarget() {
							return core.Style{Background: colors.Text()}
						}
						return core.Style{}
					},
					Children: []core.Node{
						ui.IconOf(icon, 14, func() core.Color {
							if noTarget() {
								return colors.Muted()
							}
							if primary {
								return colors.Background()
							}
							return colors.Text()
						}),
						core.Text{
							ContentFunc: labelFn,
							MaxLines:    1,
							Style: core.Style{
								FontSize:   12.5,
								FontWeight: core.FontWeightMedium,
								FlexShrink: core.Shrink(1),
								MinWidth:   core.Pt(0),
							},
							StyleFunc: func() core.Style {
								if noTarget() {
									return core.Style{Color: colors.Muted()}
								}
								if primary {
									return core.Style{Color: colors.Background(), FontWeight: core.FontWeightSemibold}
								}
								return core.Style{Color: colors.Text()}
							},
						},
					},
				},
			},
		}
	}

	// statusLine NEVER inserts an extra button row below recent-photos-strip when photos are selected,
	// keeping the thumbnail strip completely stationary under the user's thumb (ΔY = 0.0pt).
	statusLine := core.Dynamic(func(cx *core.Scope) core.Node {
		vis := a.visibleTrustedPeersTracked()
		sleep := a.sleepingTrustedPeersTracked()
		if len(vis) == 0 && len(sleep) == 0 {
			return core.Text{
				ContentFunc: func() string { return locales.WaitingPeerSub(cx) },
				MaxLines:    1,
				Style:       core.Style{FontSize: 11.5, TextAlign: core.TextAlignCenter},
				StyleFunc:   ui.Colored(colors.Muted),
			}
		}
		if noTarget() {
			return core.Text{
				ContentFunc: func() string { return locales.SelectTargetSub(cx) },
				MaxLines:    1,
				Style:       core.Style{FontSize: 11.5, TextAlign: core.TextAlignCenter},
				StyleFunc:   ui.Colored(func() core.Color { return core.RGB(0xff9f0a) }),
			}
		}
		return a.renderRecentPhotosStrip(cx, m)
	})

	isSearching := func() bool { return a.feedSearchOpen.Get() || strings.TrimSpace(a.feedSearch.Get()) != "" }
	cx.OnBackPressWith(func() bool {
		switch {
		case a.isWritingUntracked():
			a.haptic(core.HapticSelection)
			a.closeTextComposer(true)
			return true
		case a.isFeedSearchActiveUntracked():
			a.haptic(core.HapticSelection)
			a.closeFeedSearch()
			return true
		default:
			return false
		}
	}, core.BackOptions{
		Takes: func() bool { return isWriting() || isSearching() },
	})

	// Persistent outer dock container ensures neither opening nor closing the composer ever wraps
	// the matched Hero element inside a newly-inserted fading parent view.
	composerBar := core.View{
		TestID: "mobile-composer-dock",
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        6,
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				if writingActive.Get() {
					// Exact vertical alignment: 1-line ui.Input box is 1pt border + 7pt top + 20pt line + 7pt bottom + 1pt border = 36pt,
					// matching the 36pt outer flex slot of both [✕] and [↑] (centerline = 20.0pt in card coordinates).
					const slotH = core.Points(36)
					slotBleed := -(m.iconBtnSz - slotH) / 2
					return core.View{
						TestID:  "composer-hero-card",
						MatchID: composerHeroShellMatchID,
						Style: core.Style{
							FlexGrow:     1,
							FlexShrink:   core.Shrink(1),
							MinWidth:     core.Pt(0),
							Direction:    core.Row,
							AlignItems:   core.AlignEnd,
							Gap:          4,
							Padding:      core.Symmetric(2, 5),
							CornerRadius: 20,
							BorderCurve:  core.BorderCurveContinuous,
							BorderWidth:  1,
							Overflow:     core.Hidden,
							Transition:   tactileTransition(cx),
						},
						StyleFunc: func() core.Style {
							return core.Style{
								Background:  colors.Surface(),
								BorderColor: colors.Text().Faded(0.26),
							}
						},
						Children: []core.Node{
							core.View{
								Style: core.Style{
									FlexGrow:   1,
									FlexShrink: core.Shrink(1),
									MinWidth:   core.Pt(0),
									Direction:  core.Row,
									AlignItems: core.AlignEnd,
									Gap:        4,
									Animated:   heroContentRevealAnimated(cx, a.composerHeroSeq.Load() > 0, true),
								},
								Children: []core.Node{
									base.Button{
										TestID:    "btn-close-text-composer",
										LabelFunc: func() string { return locales.CancelBtn(cx) },
										OnPress: func(core.PressEvent) {
											a.haptic(core.HapticSelection)
											a.closeTextComposer(true)
										},
										Style: core.Style{
											Width:          core.Pt(m.iconBtnSz),
											Height:         core.Pt(m.iconBtnSz),
											Margin:         core.Edges{Top: slotBleed, Bottom: slotBleed, Left: -4, Right: -4},
											CornerRadius:   999,
											AlignItems:     core.AlignCenter,
											JustifyContent: core.JustifyCenter,
											FlexShrink:     core.NoShrink,
										},
										Children: []core.Node{
											core.View{
												Style: core.Style{
													Width:          core.Pt(28),
													Height:         core.Pt(28),
													CornerRadius:   999,
													AlignItems:     core.AlignCenter,
													JustifyContent: core.JustifyCenter,
												},
												StyleFunc: func() core.Style {
													return core.Style{Background: colors.Text().Faded(0.06)}
												},
												Children: []core.Node{ui.IconOf(lucide.X, 14, colors.Muted)},
											},
										},
									},
									ui.Input{
										TestID:          "quick-text-input",
										Multiline:       true,
										AutoFocus:       true,
										SubmitBehavior:  core.SubmitBehaviorSubmit,
										OnPaste:         a.handleComposerPaste,
										Value:           a.draftText.Get,
										OnChange:        a.setDraftText,
										PlaceholderFunc: func() string { return locales.QuickTextPlaceholderMobile(cx) },
										LabelFunc:       func() string { return locales.QuickTextPlaceholderMobile(cx) },
										OnSubmit:        func(string) { a.submitDraftText() },
										Style: core.Style{
											FontSize:   14,
											LineHeight: 20,
											MinHeight:  core.Pt(slotH),
											MaxHeight:  core.Pt(116),
											Padding:    core.Symmetric(7, 4),
											FlexGrow:   1,
											FlexShrink: core.Shrink(1),
											MinWidth:   core.Pt(0),
											Background: core.Transparent,
										},
										StyleFunc: func() core.Style {
											return core.Style{
												Background:  core.Transparent,
												BorderColor: core.Transparent,
												Color:       colors.Text(),
											}
										},
									},
									base.Button{
										TestID:    "btn-send-text",
										LabelFunc: func() string { return locales.SendBtn(cx) },
										Disabled:  func() bool { return noTarget() || !hasDraft() },
										OnPress: func(core.PressEvent) {
											if noTarget() || !hasDraft() {
												return
											}
											a.haptic(core.HapticSelection)
											a.submitDraftText()
										},
										Style: core.Style{
											Width:          core.Pt(m.iconBtnSz),
											Height:         core.Pt(m.iconBtnSz),
											Margin:         core.Edges{Top: slotBleed, Bottom: slotBleed, Left: -4, Right: -4},
											CornerRadius:   999,
											AlignItems:     core.AlignCenter,
											JustifyContent: core.JustifyCenter,
											FlexShrink:     core.NoShrink,
											Transition:     expressiveTransition(cx),
										},
										StyleFunc: func() core.Style {
											return core.Style{
												Active: &core.Style{Transform: tactilePressTransform(cx)},
											}
										},
										Children: []core.Node{
											core.View{
												Style: core.Style{
													Width:          core.Pt(28),
													Height:         core.Pt(28),
													CornerRadius:   999,
													AlignItems:     core.AlignCenter,
													JustifyContent: core.JustifyCenter,
												},
												StyleFunc: func() core.Style {
													if noTarget() || !hasDraft() {
														return core.Style{Background: colors.Text().Faded(0.16)}
													}
													return core.Style{Background: colors.Text()}
												},
												Children: []core.Node{
													ui.IconOf(lucide.ArrowUp, 14, colors.Background),
												},
											},
										},
									},
								},
							},
						},
					}
				}

				if hasSelectedPhotos.Get() {
					// In-place Shared Element morph inside the exact same 38pt dock height so the photo strip above never jumps!
					return core.View{
						TestID:  "mobile-photo-sel-bar",
						MatchID: mobileDockShellMatchID,
						Style: core.Style{
							FlexGrow:     1,
							FlexShrink:   core.Shrink(1),
							MinWidth:     core.Pt(0),
							Direction:    core.Row,
							AlignItems:   core.AlignCenter,
							Height:       core.Pt(dockBarH),
							Padding:      core.Symmetric(0, 4),
							Gap:          4,
							CornerRadius: 999,
							BorderWidth:  1,
							Overflow:     core.Hidden,
						},
						StyleFunc: func() core.Style {
							return core.Style{
								Background:  colors.Surface(),
								BorderColor: colors.Border(),
							}
						},
						Children: []core.Node{
							base.Button{
								TestID:    "btn-clear-selected-photos",
								LabelFunc: func() string { return locales.CancelBtn(cx) },
								OnPress:   func(core.PressEvent) { a.clearRecentPhotoSelection() },
								Style: core.Style{
									MinHeight:      core.Pt(m.btnHeight),
									MinWidth:       core.Pt(m.btnHeight),
									Margin:         core.Edges{Top: dockBleed, Bottom: dockBleed},
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifyCenter,
									FlexShrink:     core.NoShrink,
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{
											Direction:      core.Row,
											AlignItems:     core.AlignCenter,
											JustifyContent: core.JustifyCenter,
											Gap:            3,
											Height:         core.Pt(30),
											Padding:        core.Symmetric(0, 11),
											CornerRadius:   999,
											Animated:       heroContentRevealAnimated(cx, a.dockHeroSeq.Load() > 0, true),
										},
										Children: []core.Node{
											ui.IconOf(lucide.X, 13, colors.Muted),
											core.Text{
												ContentFunc: func() string { return locales.CancelBtn(cx) },
												MaxLines:    1,
												Style:       core.Style{FontSize: 12.5, FontWeight: core.FontWeightMedium},
												StyleFunc:   ui.Colored(colors.Muted),
											},
										},
									},
								},
							},
							core.View{
								TestID:  "mobile-send-photos-hero",
								MatchID: pasteSendHeroMatchID,
								HitSlop: core.Edges{Top: pillBleed, Bottom: pillBleed},
								Style: core.Style{
									FlexGrow:       1,
									FlexShrink:     core.Shrink(1),
									MinWidth:       core.Pt(0),
									Height:         core.Pt(30),
									CornerRadius:   999,
									Direction:      core.Row,
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifyCenter,
									Overflow:       core.Hidden,
								},
								StyleFunc: ui.Filled(colors.Text),
								Children: []core.Node{
									base.Button{
										TestID:    "btn-send-selected-photos",
										LabelFunc: func() string { return locales.SendSelectedPhotosBtn(cx, selCountText()) },
										OnPress:   func(core.PressEvent) { a.sendSelectedRecentPhotos() },
										Style: core.Style{
											Width:          core.Pct(100),
											MinHeight:      core.Pt(m.btnHeight),
											Margin:         core.Edges{Top: -pillBleed, Bottom: -pillBleed},
											Direction:      core.Row,
											AlignItems:     core.AlignCenter,
											JustifyContent: core.JustifyCenter,
											Padding:        core.Symmetric(0, 14),
											Transition:     tactileTransition(cx),
										},
										StyleFunc: func() core.Style {
											return core.Style{Active: &core.Style{Transform: tactilePressTransform(cx)}}
										},
										Children: []core.Node{
											core.View{
												Style: core.Style{
													Direction:      core.Row,
													AlignItems:     core.AlignCenter,
													JustifyContent: core.JustifyCenter,
													Gap:            5,
													Animated:       heroContentRevealAnimated(cx, a.dockHeroSeq.Load() > 0, true),
												},
												Children: []core.Node{
													renderRollingPhotoSendLabel(cx, a, colors),
													ui.IconOf(lucide.ArrowUp, 13.5, colors.Background),
												},
											},
										},
									},
								},
							},
						},
					}
				}

				return core.Group{
					core.View{
						TestID:  "mobile-dock-actions",
						MatchID: mobileDockShellMatchID,
						Style: core.Style{
							FlexGrow:     1,
							FlexShrink:   core.Shrink(1),
							MinWidth:     core.Pt(0),
							Direction:    core.Row,
							AlignItems:   core.AlignCenter,
							Height:       core.Pt(dockBarH),
							Padding:      core.Symmetric(0, 4),
							Gap:          2,
							CornerRadius: 999,
							BorderWidth:  1,
						},
						StyleFunc: func() core.Style {
							return core.Style{
								Background:  colors.Surface(),
								BorderColor: colors.Border(),
							}
						},
						Children: []core.Node{
							core.View{
								Style: core.Style{
									FlexGrow:   2,
									FlexShrink: core.Shrink(1),
									MinWidth:   core.Pt(0),
									Direction:  core.Row,
									AlignItems: core.AlignCenter,
									Gap:        2,
									Animated:   heroContentRevealAnimated(cx, a.dockHeroSeq.Load() > 0, false),
								},
								Children: []core.Node{
									dockSegmentBtn("btn-send-photos", false, lucide.Images, func() string { return locales.MobilePhotosBtn(cx) }, a.pickAndSendPhotos),
									dockSegmentBtn("btn-send-files", false, lucide.FolderOpen, func() string { return locales.MobileFilesBtn(cx) }, a.pickAndSendFiles),
								},
							},
							core.Dynamic(func(cx *core.Scope) core.Node {
								if a.composerSentOK.Get() {
									return core.View{
										TestID:  "btn-send-ok",
										MatchID: pasteSendHeroMatchID,
										Style: core.Style{
											Height:         core.Pt(30),
											CornerRadius:   999,
											AlignItems:     core.AlignCenter,
											JustifyContent: core.JustifyCenter,
											FlexGrow:       1,
											FlexShrink:     core.Shrink(1),
											MinWidth:       core.Pt(0),
											Background:     core.RGB(0x28cd41),
											Overflow:       core.Hidden,
											Transition:     expressiveTransition(cx),
										},
										Children: []core.Node{
											ui.IconOf(lucide.Check, 15, func() core.Color { return core.RGB(0xffffff) }),
										},
									}
								}
								return core.View{
									TestID:  "mobile-paste-hero",
									MatchID: pasteSendHeroMatchID,
									HitSlop: core.Edges{Top: pillBleed, Bottom: pillBleed},
									Style: core.Style{
										FlexGrow:       1,
										FlexShrink:     core.Shrink(1),
										MinWidth:       core.Pt(0),
										Height:         core.Pt(30),
										CornerRadius:   999,
										Direction:      core.Row,
										AlignItems:     core.AlignCenter,
										JustifyContent: core.JustifyCenter,
										Overflow:       core.Hidden,
									},
									StyleFunc: func() core.Style {
										if noTarget() {
											return core.Style{Opacity: core.Alpha(0.42)}
										}
										return core.Style{Background: colors.Text()}
									},
									Children: []core.Node{
										base.Button{
											TestID:    "btn-send-clipboard",
											LabelFunc: func() string { return locales.MobilePasteBtn(cx) },
											Disabled:  noTarget,
											OnPress: func(core.PressEvent) {
												if noTarget() {
													return
												}
												a.haptic(core.HapticSelection)
												a.manualPushClipboard()
											},
											Style: core.Style{
												Width:          core.Pct(100),
												MinHeight:      core.Pt(m.btnHeight),
												Margin:         core.Edges{Top: -pillBleed, Bottom: -pillBleed},
												Direction:      core.Row,
												AlignItems:     core.AlignCenter,
												JustifyContent: core.JustifyCenter,
												Padding:        core.Symmetric(0, 10),
												Transition:     tactileTransition(cx),
											},
											StyleFunc: func() core.Style {
												if noTarget() {
													return core.Style{}
												}
												return core.Style{Active: &core.Style{Transform: tactilePressTransform(cx)}}
											},
											Children: []core.Node{
												core.View{
													Style: core.Style{
														Direction:      core.Row,
														AlignItems:     core.AlignCenter,
														JustifyContent: core.JustifyCenter,
														Gap:            4,
														Animated:       heroContentRevealAnimated(cx, a.dockHeroSeq.Load() > 0, false),
													},
													Children: []core.Node{
														ui.IconOf(lucide.ClipboardPaste, 14, func() core.Color {
															if noTarget() {
																return colors.Muted()
															}
															return colors.Background()
														}),
														core.Text{
															ContentFunc: func() string { return locales.MobilePasteBtn(cx) },
															MaxLines:    1,
															Style:       core.Style{FontSize: 12.5, FontWeight: core.FontWeightSemibold, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
															StyleFunc: func() core.Style {
																if noTarget() {
																	return core.Style{Color: colors.Muted()}
																}
																return core.Style{Color: colors.Background()}
															},
														},
													},
												},
											},
										},
									},
								}
							}),
						},
					},
					core.View{
						TestID:  "composer-hero-pill",
						MatchID: composerHeroShellMatchID,
						HitSlop: core.Edges{Top: -dockBleed, Bottom: -dockBleed},
						Style: core.Style{
							Direction:      core.Row,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifyCenter,
							Height:         core.Pt(dockBarH),
							CornerRadius:   999,
							BorderWidth:    1,
							FlexShrink:     core.NoShrink,
						},
						StyleFunc: func() core.Style {
							return core.Style{
								Background:  colors.Surface(),
								BorderColor: colors.Border(),
							}
						},
						Children: []core.Node{
							base.Button{
								TestID:    "btn-open-text-composer",
								LabelFunc: func() string { return locales.ComposeTextBtn(cx) },
								Disabled:  noTarget,
								OnPress: func(core.PressEvent) {
									if noTarget() {
										return
									}
									a.haptic(core.HapticSelection)
									a.openTextComposer()
								},
								Style: core.Style{
									Direction:      core.Row,
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifyCenter,
									Gap:            4,
									MinHeight:      core.Pt(m.btnHeight),
									MinWidth:       core.Pt(m.btnHeight),
									Margin:         core.Edges{Top: dockBleed, Bottom: dockBleed},
									Padding:        core.Symmetric(0, 13),
									Transition:     tactileTransition(cx),
								},
								StyleFunc: func() core.Style {
									if noTarget() {
										return core.Style{Opacity: core.Alpha(0.42)}
									}
									return core.Style{
										Active: &core.Style{Transform: tactilePressTransform(cx)},
									}
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{
											Direction:      core.Row,
											AlignItems:     core.AlignCenter,
											JustifyContent: core.JustifyCenter,
											Gap:            4,
											Animated:       heroContentRevealAnimated(cx, a.composerHeroSeq.Load() > 0, false),
										},
										Children: []core.Node{
											ui.IconOf(lucide.PenLine, 14, func() core.Color {
												if noTarget() {
													return colors.Muted()
												}
												return colors.Text()
											}),
											core.Text{
												ContentFunc: func() string { return locales.ComposeTextBtn(cx) },
												MaxLines:    1,
												Style: core.Style{
													FontSize:   12.5,
													FontWeight: core.FontWeightMedium,
												},
												StyleFunc: func() core.Style {
													if noTarget() {
														return core.Style{Color: colors.Muted()}
													}
													return core.Style{Color: colors.Text()}
												},
											},
										},
									},
								},
							},
						},
					},
				}
			}),
		},
	}

	// iOS dispatches a single UIKeyboardWillChangeFrameNotification with KeyboardDuration() and
	// back-dated s.keyboardStart (LayoutKeyboard), whereas Android steps live VSync IME insets via
	// WindowInsetsAnimation.Callback.onProgress in MainActivity.java. On iOS, synchronize both the
	// dock and recent-feed-list to UIKit's exact keyboard curve only when KeyboardHeight changes,
	// pinning live feed cells first so recycled cells never fly across visible rows and multiline
	// typing never lags behind a static TransitionLayout.
	isIOS := cx.Env().OS() == core.OSIOS
	prevKB := core.Points(-1)

	return core.View{
		Style: core.Style{
			Gap: 6,
		},
		StyleFunc: func() core.Style {
			safeBottom := cx.Env().SafeArea().Bottom
			kb := max(cx.Env().KeyboardHeight(), 0)
			if isIOS {
				if prevKB >= 0 && kb != prevKB && !ui.ReduceMotion(cx) {
					if d := core.Untracked(cx, cx.Env().KeyboardDuration); d > 0 {
						prepareFeedForLayoutAnimation(surfCx)
						cx.AnimateLayout(core.LayoutAnimation{
							Update: &core.LayoutTransition{
								Curve:    core.LayoutKeyboard,
								Duration: d,
							},
						})
					}
				}
				prevKB = kb
			}
			bottom := max(safeBottom, kb)
			return core.Style{Padding: core.Edges{Bottom: bottom}}
		},
		Children: []core.Node{
			statusLine,
			composerBar,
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
	accessible := hasAccessibleFeedFile(item.Path, item.URI, item.AssetID)
	switch {
	case item.BatchCount > 1:
		return feedRowBatch
	case item.Kind == "text" && item.URL != "":
		return feedRowLink
	case item.Kind == "text":
		return feedRowText
	case resolveFeedThumbPath(item) != "":
		if accessible {
			return feedRowImageThumb
		}
		return feedRowImageThumbNoOrig
	case isImageFeedItem(item):
		return feedRowImageIcon
	case accessible:
		return feedRowFile
	default:
		return feedRowFileNoLocal
	}
}

func formatFeedSub(cx *core.Scope, touch bool, item feedItem) string {
	parts := make([]string, 0, 4)
	if touch {
		dirGlyph := "↓"
		if item.Direction == "out" {
			dirGlyph = "↑"
		}
		if item.PeerAlias != "" {
			parts = append(parts, dirGlyph+" "+item.PeerAlias)
		} else {
			parts = append(parts, dirGlyph)
		}
	} else if item.PeerAlias != "" {
		parts = append(parts, item.PeerAlias)
	}
	if item.AutoClip && item.Kind == "text" {
		parts = append(parts, locales.ClipSourceTag(cx))
	}
	if item.Size > 0 {
		parts = append(parts, formatSize(item.Size))
	}
	if rel := formatRelativeTime(cx, item.At); rel != "" {
		parts = append(parts, rel)
	}
	return strings.Join(parts, " · ")
}

func feedPillButton(cx *core.Scope, primary bool, icon func() *core.SVG, textFn func() string, testIDFn func() string, onPress func()) core.Node {
	colors := ui.ColorsOf(cx)
	fg := colors.Text
	if primary {
		fg = colors.Background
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
			Gap:            4,
			Height:         core.Pt(25),
			Padding:        core.Symmetric(0, 8.5),
			CornerRadius:   6,
			BorderCurve:    core.BorderCurveContinuous,
			BorderWidth:    1,
			Cursor:         core.CursorPointer,
			FlexShrink:     core.NoShrink,
			Transition:     tactileTransition(cx),
		},
		StyleFunc: func() core.Style {
			if primary {
				bg := colors.Text()
				return core.Style{
					Background:  bg,
					BorderColor: bg,
					Hover:       &core.Style{Background: bg.Faded(0.86)},
					Active:      &core.Style{Transform: tactilePressTransform(cx)},
				}
			}
			bg := colors.Inset()
			return core.Style{
				Background:  bg,
				BorderColor: colors.Border(),
				Hover:       &core.Style{Background: colors.Text().Faded(0.06).Over(bg)},
				Active:      &core.Style{Transform: tactilePressTransform(cx)},
			}
		},
		Children: []core.Node{
			ui.IconOf(icon, 12, fg),
			core.Text{
				ContentFunc: textFn,
				MaxLines:    1,
				Style:       core.Style{FontSize: 11.5, FontWeight: core.FontWeightMedium},
				StyleFunc:   ui.Colored(fg),
			},
		},
	}
}

func feedIconButton(cx *core.Scope, filled bool, size, iconSize core.Points, icon func() *core.SVG, labelFn func() string, testIDFn func() string, onPress func()) core.Node {
	colors := ui.ColorsOf(cx)
	if iconSize == 0 {
		if size >= 32 {
			iconSize = 15
		} else {
			iconSize = 14
		}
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

// mobileRowActionBtn renders every mobile feed row action (copy, share, open link,
// save photo/video, expand batch) at >= 44pt (iOS) / >= 48dp (Android) hit area.
func mobileRowActionBtn(cx *core.Scope, filled bool, icon func() *core.SVG, labelFn func() string, testIDFn func() string, onPress func()) core.Node {
	colors := ui.ColorsOf(cx)
	hit := minTouchTargetPoints(cx)
	return core.View{
		TestIDFunc: testIDFn,
		Role:       core.RoleButton,
		LabelFunc:  labelFn,
		NoFocus:    true,
		OnPress:    func(core.PressEvent) { onPress() },
		Style: core.Style{
			Width:          core.Pt(hit),
			Height:         core.Pt(hit),
			Margin:         core.Symmetric(-6, -4),
			CornerRadius:   999,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			FlexShrink:     core.NoShrink,
			Transition:     tactileTransition(cx),
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Active: &core.Style{Transform: tactilePressTransform(cx)},
			}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Width:          core.Pt(30),
					Height:         core.Pt(30),
					CornerRadius:   999,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
				},
				StyleFunc: func() core.Style {
					if filled {
						return core.Style{Background: colors.Inset()}
					}
					return core.Style{}
				},
				Children: []core.Node{
					ui.IconOf(icon, 14, colors.Muted),
				},
			},
		},
	}
}

func matchesFeedSearch(item feedItem, lowerQuery string) bool {
	if lowerQuery == "" {
		return true
	}
	if strings.Contains(strings.ToLower(item.Title), lowerQuery) ||
		strings.Contains(strings.ToLower(item.Text), lowerQuery) ||
		strings.Contains(strings.ToLower(item.URL), lowerQuery) ||
		strings.Contains(strings.ToLower(item.PeerAlias), lowerQuery) {
		return true
	}
	for _, ch := range item.BatchChildren {
		if strings.Contains(strings.ToLower(ch.Title), lowerQuery) {
			return true
		}
	}
	return false
}

func (a *airApp) visibleFeedItemsTracked() []feedItem {
	all := a.feed.Get()
	q := strings.ToLower(strings.TrimSpace(a.feedSearch.Get()))
	if q == "" {
		return all
	}
	out := make([]feedItem, 0, len(all))
	for _, it := range all {
		if matchesFeedSearch(it, q) {
			out = append(out, it)
		}
	}
	return out
}

func (a *airApp) renderRecentFeed(cx, surfCx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	emptyFn := func() string {
		if strings.TrimSpace(a.feedSearch.Get()) != "" {
			return locales.FeedSearchEmpty(cx)
		}
		if m.touch {
			return locales.RecentEmptyMobile(cx)
		}
		return locales.RecentEmptyDesktop(cx)
	}
	saveToGallery := core.NewMemo(cx, func() bool { return a.prefs.Get().saveMediaToGalleryEnabled() })
	hasItems := core.NewMemo(cx, func() bool { return len(a.feed.Get()) > 0 })
	canSearch := core.NewMemo(cx, func() bool {
		return len(a.feed.Get()) >= 3 || a.feedSearchOpen.Get() || strings.TrimSpace(a.feedSearch.Get()) != ""
	})

	headerH := core.Points(28)
	if m.touch {
		headerH = 34
	}
	header := core.Show{
		When: func() bool { return !m.touch || hasItems.Get() },
		Then: func(cx *core.Scope) core.Node {
			searchActive := core.NewMemo(cx, func() bool {
				return a.feedSearchOpen.Get() || strings.TrimSpace(a.feedSearch.Get()) != ""
			})
			return core.View{
				TestID: "recent-feed-header",
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					Gap:        6,
					MinHeight:  core.Pt(headerH),
					Padding:    core.Symmetric(0, 2),
				},
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						if searchActive.Get() {
							closeBleed := core.Points(0)
							if m.touch && m.iconBtnSz > headerH {
								closeBleed = -(m.iconBtnSz - headerH) / 2
							}
							return core.View{
								TestID:  "feed-search-bar",
								MatchID: feedSearchHeroMatchID,
								Style: core.Style{
									FlexGrow:     1,
									FlexShrink:   core.Shrink(1),
									MinWidth:     core.Pt(0),
									Direction:    core.Row,
									AlignItems:   core.AlignCenter,
									Gap:          4,
									Height:       core.Pt(headerH),
									Padding:      core.Edges{Left: 9, Right: 2},
									CornerRadius: 999,
									BorderWidth:  1,
									Overflow:     core.Hidden,
								},
								StyleFunc: func() core.Style {
									return core.Style{
										Background:  colors.Surface(),
										BorderColor: colors.Text().Faded(0.24),
									}
								},
								Children: []core.Node{
									ui.IconOf(lucide.Search, 13, colors.Muted),
									core.View{
										Style: core.Style{
											FlexGrow:   1,
											FlexShrink: core.Shrink(1),
											MinWidth:   core.Pt(0),
											Direction:  core.Row,
											AlignItems: core.AlignCenter,
											Gap:        4,
											Animated:   heroContentRevealAnimated(cx, a.searchHeroSeq.Load() > 0, true),
										},
										Children: []core.Node{
											ui.Input{
												TestID:          "feed-search-input",
												AutoFocus:       true,
												Value:           a.feedSearch.Get,
												OnChange:        a.feedSearch.Set,
												PlaceholderFunc: func() string { return locales.FeedSearchPlaceholder(cx) },
												LabelFunc:       func() string { return locales.FeedSearchPlaceholder(cx) },
												Style: core.Style{
													FontSize:    m.subSize,
													Height:      core.Pt(headerH - 2),
													Padding:     core.Symmetric(0, 4),
													BorderWidth: 0,
													FlexGrow:    1,
													FlexShrink:  core.Shrink(1),
													MinWidth:    core.Pt(0),
													Background:  core.Transparent,
												},
												StyleFunc: func() core.Style {
													return core.Style{
														Background:  core.Transparent,
														BorderColor: core.Transparent,
														Color:       colors.Text(),
													}
												},
											},
											core.View{
												Style: core.Style{Margin: core.Edges{Top: closeBleed, Bottom: closeBleed}, FlexShrink: core.NoShrink},
												Children: []core.Node{
													tactileIconButton(
														cx,
														m,
														"btn-close-feed-search",
														lucide.X,
														func() string { return locales.CancelBtn(cx) },
														a.closeFeedSearch,
													),
												},
											},
										},
									},
								},
							}
						}

						searchBleed := core.Points(0)
						if m.touch && m.iconBtnSz > headerH {
							searchBleed = -(m.iconBtnSz - headerH) / 2
						}
						var nodes []core.Node
						nodes = append(nodes,
							core.Text{
								ContentFunc: func() string { return locales.RecentTitle(cx) },
								MaxLines:    1,
								Style:       core.Style{FontSize: 12, FontWeight: core.FontWeightMedium},
								StyleFunc:   ui.Colored(colors.Muted),
							},
							core.View{Style: core.Style{FlexGrow: 1}},
						)
						if canSearch.Get() {
							pillStyle := core.Style{
								Direction:      core.Row,
								AlignItems:     core.AlignCenter,
								JustifyContent: core.JustifyCenter,
								Width:          core.Pt(headerH),
								Height:         core.Pt(headerH),
								CornerRadius:   999,
								BorderWidth:    1,
								FlexShrink:     core.NoShrink,
							}
							var pillHitSlop core.Edges
							if m.touch {
								pillHitSlop = core.Edges{Top: -searchBleed, Bottom: -searchBleed}
							} else {
								pillStyle.Overflow = core.Hidden
							}
							nodes = append(nodes, core.View{
								TestID:  "feed-search-pill",
								MatchID: feedSearchHeroMatchID,
								HitSlop: pillHitSlop,
								Style:   pillStyle,
								StyleFunc: func() core.Style {
									return core.Style{
										Background:  colors.Surface(),
										BorderColor: colors.Border(),
									}
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{
											Margin: core.Edges{Top: searchBleed, Bottom: searchBleed},
										},
										Children: []core.Node{
											tactileIconButton(
												cx,
												m,
												"btn-toggle-feed-search",
												lucide.Search,
												func() string { return locales.SearchBtn(cx) },
												func() {
													a.haptic(core.HapticSelection)
													a.openFeedSearch()
												},
											),
										},
									},
								},
							})
						}
						if hasItems.Get() {
							nodes = append(nodes, modernBtn(cx, m, modernBtnSpec{
								TestID:   "btn-clear-recent",
								Variant:  modernBtnGhost,
								Icon:     lucide.Trash,
								TextFunc: func() string { return locales.RecentClearBtn(cx) },
								OnPress:  a.clearFeed,
							}))
						}
						return core.Group(nodes)
					}),
				},
			}
		},
	}

	emptyView := core.View{
		Style: core.Style{
			FlexGrow:       1,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Padding:        core.Symmetric(20, 8),
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: emptyFn,
				MaxLines:    2,
				Style:       core.Style{FontSize: m.subSize, TextAlign: core.TextAlignCenter},
				StyleFunc:   ui.Colored(colors.Muted),
			},
		},
	}

	estimatedRowHeight := core.Points(48)
	if m.touch {
		estimatedRowHeight = 56
	}

	return core.View{
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Gap: 6},
		Children: []core.Node{
			header,
			core.Dynamic(func(cx *core.Scope) core.Node {
				gap := core.Points(6)
				if m.touch {
					gap = 0
				}
				var listRef core.Ref
				lastSeq := a.feedTopSeq.GetUntracked()
				cx.Effect(func() {
					seq := a.feedTopSeq.Get()
					if seq == lastSeq {
						return
					}
					lastSeq = seq
					cx.Post(func() {
						listRef.ScrollTo(core.Point{}, true)
					})
				})
				return core.List{
					Ref:           &listRef,
					TestID:        "recent-feed-list",
					HideIndicator: m.touch,
					EstimatedSize: estimatedRowHeight,
					Gap:           gap,
					MaxCells:      16,
					Style:         core.Style{FlexGrow: 1},
					Empty:         emptyView,
					Count: func() int {
						return len(a.visibleFeedItemsTracked())
					},
					Key: func(i int) any {
						items := a.visibleFeedItemsTracked()
						if i < 0 || i >= len(items) {
							return i
						}
						return items[i].ID
					},
					RowType: func(i int) any {
						items := a.visibleFeedItemsTracked()
						if i < 0 || i >= len(items) {
							return resolveFeedCellRowType(surfCx, "", feedRowFile)
						}
						it := items[i]
						return resolveFeedCellRowType(surfCx, it.ID, classifyFeedRow(it))
					},
					Row: func(cx *core.Scope, row core.ListRow) core.Node {
						return a.renderFeedCell(cx, surfCx, m, row, saveToGallery)
					},
				}
			}),
		},
	}
}

func (a *airApp) renderFeedCell(cx, surfCx *core.Scope, m uiMetrics, row core.ListRow, saveToGallery *core.Memo[bool]) core.Node {
	colors := ui.ColorsOf(cx)
	prof := surfaceProfileOf(cx)
	desktopMode := prof.IsDesktop
	var kind feedRowKind
	var cellEpoch uint64
	switch rt := row.Type().(type) {
	case feedCellRowType:
		kind = rt.kind
		cellEpoch = rt.epoch
	case feedRowKind:
		kind = rt
	}

	var lastLiveID string
	itemMemo := core.NewMemoFunc(cx, func() feedItem {
		items := a.visibleFeedItemsTracked()
		idx := row.Index()
		if idx < 0 || idx >= len(items) {
			return feedItem{}
		}
		if items[idx].ID != "" {
			lastLiveID = items[idx].ID
		}
		return items[idx]
	}, feedItemEqual)
	lastLiveID = core.Untracked(cx, func() string { return itemMemo.Get().ID })
	registerLiveFeedCell(surfCx, cx, cellEpoch, func() string {
		return lastLiveID
	})

	subMemo := core.NewMemo(cx, func() string {
		return formatFeedSub(cx, m.touch, itemMemo.Get())
	})

	idOf := func() string { return itemMemo.Get().ID }

	revealBatchInFileManager := func(it feedItem) {
		if len(it.BatchChildren) > 0 && hasLocalFile(it.BatchChildren[0].Path) {
			desktop.RevealFile(cx, it.BatchChildren[0].Path, nil)
			return
		}
		if it.BatchDir != "" {
			cx.OpenFile(core.SharedFile{Path: it.BatchDir}, nil)
		}
	}

	var actions []core.Node
	switch kind {
	case feedRowBatch:
		if prof.CanRevealInFileManager {
			actions = append(actions, core.Show{
				When: func() bool {
					it := itemMemo.Get()
					return it.BatchDir != "" || (len(it.BatchChildren) > 0 && hasLocalFile(it.BatchChildren[0].Path))
				},
				Then: func(cx *core.Scope) core.Node {
					return feedIconButton(
						cx,
						false,
						m.iconBtnSz,
						0,
						lucide.FolderOpen,
						func() string { return locales.OpenBatchFolderBtn(cx) },
						func() string { return "act-reveal-" + idOf() },
						func() { revealBatchInFileManager(itemMemo.Get()) },
					)
				},
			})
		}
		if m.touch {
			actions = append(actions,
				mobileRowActionBtn(
					cx,
					false,
					lucide.Share,
					func() string { return locales.ShareBtn(cx) },
					func() string { return "act-share-" + idOf() },
					func() { a.shareFeedItem(itemMemo.Get()) },
				),
				mobileRowActionBtn(
					cx,
					true,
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
				),
			)
		} else {
			actions = append(actions, feedIconButton(
				cx,
				false,
				m.iconBtnSz,
				14,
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
		}

	case feedRowLink:
		if m.touch {
			actions = append(actions,
				mobileRowActionBtn(
					cx,
					false,
					lucide.Copy,
					func() string { return locales.CopyBtn(cx) },
					func() string { return "act-copy-" + idOf() },
					func() { a.copyFeedItem(itemMemo.Get()) },
				),
				mobileRowActionBtn(
					cx,
					true,
					lucide.ExternalLink,
					func() string { return locales.OpenLinkBtn(cx) },
					func() string { return "act-open-url-" + idOf() },
					func() { a.openFeedURL(itemMemo.Get().URL) },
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
			isCopied := func() bool { return a.copiedFeedID.Get() == idOf() }
			hit := m.iconBtnSz
			actions = append(actions, core.View{
				TestIDFunc: func() string { return "act-copy-" + idOf() },
				Style:      core.Style{FlexShrink: core.NoShrink},
				Children: []core.Node{
					base.Button{
						LabelFunc: func() string { return locales.CopyBtn(cx) },
						OnPress:   func(core.PressEvent) { a.copyFeedItem(itemMemo.Get()) },
						Style: core.Style{
							Width:          core.Pt(hit),
							Height:         core.Pt(hit),
							CornerRadius:   999,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifyCenter,
							Transition:     expressiveTransition(cx),
						},
						StyleFunc: func() core.Style {
							return core.Style{
								Active: &core.Style{Transform: tactilePressTransform(cx)},
							}
						},
						Children: []core.Node{
							core.View{
								Style: core.Style{
									Width:          core.Pt(32),
									Height:         core.Pt(32),
									CornerRadius:   999,
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifyCenter,
									Transition:     expressiveTransition(cx),
								},
								StyleFunc: func() core.Style {
									if isCopied() {
										return core.Style{Background: core.RGB(0x28cd41)}
									}
									return core.Style{Background: colors.Inset()}
								},
								Children: []core.Node{
									ui.IconOf(func() *core.SVG {
										if isCopied() {
											return lucide.Check()
										}
										return lucide.Copy()
									}, 15, func() core.Color {
										if isCopied() {
											return core.RGB(0xffffff)
										}
										return colors.Muted()
									}),
								},
							},
						},
					},
				},
			})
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
				return a.canManualSaveToGallery(itemMemo.Get())
			})
			actions = append(actions,
				core.Show{
					When: canSave.Get,
					Then: func(cx *core.Scope) core.Node {
						return mobileRowActionBtn(
							cx,
							false,
							lucide.Download,
							func() string { return locales.SavePhotoBtn(cx) },
							func() string { return "act-save-photo-" + idOf() },
							func() { a.saveFeedImageToPhotos(itemMemo.Get()) },
						)
					},
				},
				mobileRowActionBtn(
					cx,
					true,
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
					14,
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
					14,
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
				return isVideoFeedItem(it) && a.canManualSaveToGallery(it)
			})
			actions = append(actions,
				core.Show{
					When: canSaveVideo.Get,
					Then: func(cx *core.Scope) core.Node {
						return mobileRowActionBtn(
							cx,
							false,
							lucide.Download,
							func() string { return locales.SaveVideoBtn(cx) },
							func() string { return "act-save-photo-" + idOf() },
							func() { a.saveFeedImageToPhotos(itemMemo.Get()) },
						)
					},
				},
				mobileRowActionBtn(
					cx,
					true,
					lucide.Share,
					func() string { return locales.ShareBtn(cx) },
					func() string { return "act-share-" + idOf() },
					func() { a.shareFeedItem(itemMemo.Get()) },
				),
			)
		}

	case feedRowImageThumbNoOrig, feedRowFileNoLocal:
		// Sandbox original reclaimed without external URI/AssetID: keep preview/delete only (never leak 240px thumb as original).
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

	thumbSize := core.Points(32)
	thumbRadius := core.Points(8)
	if m.touch {
		thumbSize = 38
		thumbRadius = 10
	}

	var leading core.Node
	if kind == feedRowImageThumb || kind == feedRowImageThumbNoOrig {
		leading = core.View{
			Style: core.Style{
				Width:          core.Pt(thumbSize),
				Height:         core.Pt(thumbSize),
				CornerRadius:   thumbRadius,
				BorderCurve:    core.BorderCurveContinuous,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
			},
			StyleFunc: ui.Filled(colors.Inset),
			Children: []core.Node{
				ui.IconOf(lucide.Image, 15, colors.Muted),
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
						Width:        core.Pt(thumbSize),
						Height:       core.Pt(thumbSize),
						CornerRadius: thumbRadius,
						BorderCurve:  core.BorderCurveContinuous,
					},
				},
			},
		}
	} else if kind == feedRowFile || kind == feedRowFileNoLocal {
		// Only videos render a media play tile; non-media files (Markdown, PDF, archives, etc.)
		// and batch rows stay clean typography with no meaningless placeholder logo.
		leading = core.Dynamic(func(cx *core.Scope) core.Node {
			if !isVideoFeedItem(itemMemo.Get()) {
				return nil
			}
			sz := core.Points(36)
			if m.touch {
				sz = 40
			}
			return core.View{
				Style: core.Style{
					Width:          core.Pt(sz),
					Height:         core.Pt(sz),
					CornerRadius:   10,
					BorderCurve:    core.BorderCurveContinuous,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					FlexShrink:     core.NoShrink,
					Background:     core.RGB(0x1e222a),
				},
				Children: []core.Node{ui.IconOf(lucide.Play, 14, func() core.Color { return core.RGB(0xffffff) })},
			}
		})
	} else if !m.touch && kind == feedRowLink {
		leading = ui.IconOf(lucide.Link, 15, colors.Accent)
	}

	var subRow core.Node
	if m.touch {
		subRow = core.Text{
			ContentFunc: subMemo.Get,
			MaxLines:    1,
			Style:       core.Style{FontSize: subSize, FontVariant: core.FontTabularNums, FlexShrink: core.Shrink(1)},
			StyleFunc:   ui.Colored(colors.Muted),
		}
	} else {
		subRow = core.View{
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
		}
	}

	bodyChildren := make([]core.Node, 0, 2)
	if leading != nil {
		bodyChildren = append(bodyChildren, leading)
	}
	titleWeight := core.FontWeightMedium
	if m.touch {
		titleWeight = core.FontWeightSemibold
	}
	bodyChildren = append(bodyChildren, core.View{
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return itemMemo.Get().Title },
				MaxLines:    1,
				Style:       core.Style{FontSize: m.bodySize, FontWeight: titleWeight},
				StyleFunc:   ui.Colored(colors.Text),
			},
			subRow,
		},
	})

	mainBody := core.View{
		TestIDFunc: func() string { return "feed-body-" + idOf() },
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        9,
			FlexGrow:   1,
			FlexShrink: core.Shrink(1),
			MinWidth:   core.Pt(0),
			Cursor:     core.CursorPointer,
		},
		NoFocus: true,
		OnPress: func(core.PressEvent) {
			it := itemMemo.Get()
			if it.BatchCount > 1 || it.Kind == "text" || isImageFeedItem(it) || isVideoFeedItem(it) || hasAccessibleFeedFile(it.Path, it.URI, it.AssetID) {
				a.activateFeedItem(it)
			}
		},
		Children: bodyChildren,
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

	var rowView core.Node
	if m.touch {
		// Cardless v4 hairline row: sits directly on the #F7F8FA canvas with a 1px bottom divider.
		rowInner := core.View{
			TestIDFunc: func() string { return "feed-" + idOf() },
			Desktop:    dragProps,
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        8,
				Padding:    core.Symmetric(9, 2),
				Transition: tactileTransition(cx),
			},
			Children: rowChildren,
		}
		if kind == feedRowBatch {
			headerRow := core.View{
				Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10, Padding: core.Symmetric(4, 2)},
				Children: rowChildren,
			}
			rowInner = core.View{
				TestIDFunc: func() string { return "feed-" + idOf() },
				Desktop:    dragProps,
				Style:      core.Style{Gap: 8, Padding: core.Symmetric(8, 0)},
				Children: []core.Node{
					headerRow,
					core.Dynamic(func(cx *core.Scope) core.Node {
						it := itemMemo.Get()
						type thumbRef struct {
							idx   int
							child feedChild
							src   string
						}
						var thumbs []thumbRef
						for idx, ch := range it.BatchChildren {
							s := ch.ThumbPath
							if s == "" && ch.Kind == "image" && ch.Path != "" {
								s = ch.Path
							}
							if s != "" && hasLocalFile(s) {
								thumbs = append(thumbs, thumbRef{idx: idx, child: ch, src: s})
							}
						}
						if len(thumbs) < 2 {
							return nil
						}
						shown := min(3, len(thumbs))
						extra := max(0, it.BatchCount-shown)
						collage := make([]core.Node, 0, shown)
						for i := 0; i < shown; i++ {
							ref := thumbs[i]
							tileChildren := []core.Node{
								core.Image{
									Source:     core.Src(ref.src),
									ResizeMode: core.Cover,
									MaxPixels:  320,
									Still:      true,
									Style: core.Style{
										Width:        core.Pct(100),
										Height:       core.Pt(100),
										CornerRadius: 14,
										BorderCurve:  core.BorderCurveContinuous,
									},
								},
							}
							if i == shown-1 && extra > 0 {
								tileChildren = append(tileChildren, core.View{
									Style: core.Style{
										Position:     core.Absolute,
										Top:          core.Pt(6),
										Right:        core.Pt(6),
										Padding:      core.Symmetric(2, 6),
										CornerRadius: 999,
										Background:   core.RGBA(0x111216, 0.72),
									},
									Children: []core.Node{
										core.Text{
											Content: fmt.Sprintf("+%d", extra),
											Style:   core.Style{FontSize: 10, FontWeight: core.FontWeightSemibold, Color: core.RGB(0xffffff)},
										},
									},
								})
							}
							collage = append(collage, core.View{
								TestID:  fmt.Sprintf("batch-collage-%s-%d", it.ID, ref.idx),
								NoFocus: true,
								Style: core.Style{
									FlexGrow:     1,
									FlexShrink:   core.Shrink(1),
									MinWidth:     core.Pt(0),
									Height:       core.Pt(100),
									CornerRadius: 14,
									BorderCurve:  core.BorderCurveContinuous,
									Overflow:     core.Hidden,
									Cursor:       core.CursorPointer,
									Transition:   tactileTransition(cx),
								},
								OnPress: func(core.PressEvent) {
									preview := feedItem{
										ID:        fmt.Sprintf("%s-%d", it.ID, ref.idx),
										Kind:      "image",
										Direction: it.Direction,
										PeerAlias: it.PeerAlias,
										Title:     ref.child.Title,
										Path:      ref.child.Path,
										URI:       ref.child.URI,
										AssetID:   ref.child.AssetID,
										ThumbPath: ref.child.ThumbPath,
										Size:      ref.child.Size,
										At:        it.At,
									}
									a.previewItem.Set(&preview)
								},
								Children: tileChildren,
							})
						}
						return core.View{
							Style:    core.Style{Direction: core.Row, Gap: 6, Width: core.Pct(100)},
							Children: collage,
						}
					}),
				},
			}
		}
		rowView = core.View{
			Style:     core.Style{Width: core.Pct(100)},
			StyleFunc: ui.Filled(colors.Background),
			Children: []core.Node{
				rowInner,
				core.View{
					Style:     core.Style{Height: core.Pt(1), Width: core.Pct(100)},
					StyleFunc: ui.Filled(colors.Line),
				},
			},
		}
	} else {
		baseCard := core.View{
			TestIDFunc: func() string { return "feed-" + idOf() },
			Desktop:    dragProps,
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          8,
				Padding:      core.Symmetric(7, 9),
				CornerRadius: 10,
				BorderCurve:  core.BorderCurveContinuous,
				BorderWidth:  1,
				Transition:   tactileTransition(cx),
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.Surface(), BorderColor: colors.Border()}
			},
			Children: rowChildren,
		}
		var ctxItems []core.Node
		ctxItems = append(ctxItems, ui.MenuItem{
			Icon:     lucide.ExternalLink,
			TextFunc: func() string { return locales.OpenBtn(cx) },
			OnSelect: func() { a.activateFeedItem(itemMemo.Get()) },
		})
		if desktop.CanQuickLook(cx) {
			ctxItems = append(ctxItems, ui.MenuItem{
				Icon:     lucide.Eye,
				TextFunc: func() string { return locales.PortalQuickLookBtn(cx) },
				Disabled: func() bool {
					it := itemMemo.Get()
					return !hasLocalFile(it.Path) && (len(it.BatchChildren) == 0 || !hasLocalFile(it.BatchChildren[0].Path))
				},
				OnSelect: func() {
					it := itemMemo.Get()
					if hasLocalFile(it.Path) {
						desktop.QuickLook(cx, []string{it.Path}, 0)
					} else if len(it.BatchChildren) > 0 && hasLocalFile(it.BatchChildren[0].Path) {
						desktop.QuickLook(cx, []string{it.BatchChildren[0].Path}, 0)
					}
				},
			})
		}
		ctxItems = append(ctxItems, ui.MenuItem{
			Icon:     lucide.Copy,
			TextFunc: func() string { return locales.CopyBtn(cx) },
			Disabled: func() bool {
				it := itemMemo.Get()
				return it.Kind != "text" && !hasLocalFile(it.Path)
			},
			OnSelect: func() { a.copyFeedItem(itemMemo.Get()) },
		})
		if prof.CanRevealInFileManager {
			ctxItems = append(ctxItems, ui.MenuItem{
				Icon:     lucide.FolderOpen,
				TextFunc: func() string { return locales.RevealBtn(cx) },
				Disabled: func() bool {
					it := itemMemo.Get()
					return it.Path == "" && it.BatchDir == ""
				},
				OnSelect: func() {
					it := itemMemo.Get()
					if it.BatchCount > 1 {
						revealBatchInFileManager(it)
					} else if it.Path != "" {
						desktop.RevealFile(cx, it.Path, nil)
					}
				},
			})
		}
		ctxItems = append(ctxItems, ui.MenuItem{
			Icon:     lucide.Trash,
			TextFunc: func() string { return locales.DeleteBtn(cx) },
			OnSelect: func() { a.removeFeedItem(idOf()) },
		})
		rowView = ui.ContextMenu{
			Trigger:  baseCard,
			Children: ctxItems,
		}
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
									URI:       child.URI,
									AssetID:   child.AssetID,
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
					canOpen := child.Kind == "image" || child.Kind == "video" || hasAccessibleFeedFile(child.Path, child.URI, child.AssetID)
					minChildH := core.Points(32)
					if m.touch {
						minChildH = m.btnHeight
					}
					st := core.Style{
						Direction:    core.Row,
						AlignItems:   core.AlignCenter,
						Gap:          8,
						MinHeight:    core.Pt(minChildH),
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
							if child.Kind == "image" && (child.Path != "" || child.ThumbPath != "" || child.URI != "" || child.AssetID != "") {
								preview := feedItem{
									ID:        fmt.Sprintf("%s-%d", item.ID, idx),
									Kind:      "image",
									Direction: item.Direction,
									PeerAlias: item.PeerAlias,
									Title:     child.Title,
									Path:      child.Path,
									URI:       child.URI,
									AssetID:   child.AssetID,
									ThumbPath: child.ThumbPath,
									Size:      child.Size,
									At:        item.At,
								}
								a.previewItem.Set(&preview)
								return
							}
							if hasAccessibleFeedFile(child.Path, child.URI, child.AssetID) {
								a.openFeedFileRef(child.Path, child.URI, child.AssetID, child.Title)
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
	return ui.Dialog{
		TestID: "image-preview-sheet",
		Open:   func() bool { return a.previewItem.Get() != nil },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				a.previewItem.Set(nil)
			}
		},
		NoGrabber: !m.touch,
		LabelFunc: func() string { return locales.PreviewTitle(cx) },
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				item := a.previewItem.Get()
				if item == nil {
					return core.View{}
				}
				srcPath := item.Path
				if !hasLocalFile(srcPath) {
					srcPath = item.ThumbPath
				}
				var previewNode core.Node
				if srcPath != "" && hasLocalFile(srcPath) {
					previewNode = core.Image{
						TestID:     "preview-image",
						Source:     core.Src(srcPath),
						ResizeMode: core.Contain,
						Style:      core.Style{Width: core.Pct(100), Height: core.Pt(260), CornerRadius: 10, BorderCurve: core.BorderCurveContinuous},
					}
				}
				var btns []core.Node
				origExists := hasLocalFile(item.Path)
				canCopy := origExists || item.AssetID != ""
				canShare := origExists || item.URI != "" || item.AssetID != ""
				if canCopy {
					btns = append(btns, modernBtn(cx, m, modernBtnSpec{
						TestID:    "preview-copy",
						Variant:   modernBtnPrimary,
						Icon:      lucide.Copy,
						Prominent: true,
						TextFunc:  func() string { return locales.CopyImageBtn(cx) },
						OnPress:   func() { a.copyFeedItem(*item) },
					}))
				}
				if m.touch {
					if a.canManualSaveToGallery(*item) {
						btns = append(btns, modernBtn(cx, m, modernBtnSpec{
							TestID:    "preview-save",
							Variant:   modernBtnSecondary,
							Icon:      lucide.Download,
							Prominent: true,
							TextFunc:  func() string { return locales.SavePhotoBtn(cx) },
							OnPress:   func() { a.saveFeedImageToPhotos(*item) },
						}))
					}
					if canShare {
						btns = append(btns, modernBtn(cx, m, modernBtnSpec{
							TestID:    "preview-share",
							Variant:   modernBtnSecondary,
							Icon:      lucide.Share,
							Prominent: true,
							TextFunc:  func() string { return locales.ShareBtn(cx) },
							OnPress:   func() { a.shareFeedItem(*item) },
						}))
					}
				} else if origExists {
					btns = append(btns, modernBtn(cx, m, modernBtnSpec{
						TestID:    "preview-reveal",
						Variant:   modernBtnSecondary,
						Icon:      lucide.FolderOpen,
						Prominent: true,
						TextFunc:  func() string { return locales.RevealBtn(cx) },
						OnPress:   func() { desktop.RevealFile(cx, item.Path, nil) },
					}))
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
							tactileIconButton(
								cx,
								m,
								"btn-close-preview",
								lucide.X,
								func() string { return locales.CancelBtn(cx) },
								func() { a.previewItem.Set(nil) },
							),
						},
					},
				}
				if previewNode != nil {
					nodes = append(nodes, previewNode)
				}
				nodes = append(nodes, core.View{
					Style:    core.Style{Direction: core.Row, JustifyContent: core.JustifyEnd, Gap: 6, Wrap: core.Wrap},
					Children: btns,
				})
				return core.View{Style: core.Style{Gap: 10}, Children: nodes}
			}),
		},
	}
}

func (a *airApp) renderShareTargetSheet(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return ui.Dialog{
		TestID: "share-target-sheet",
		Open:   a.sharePickerOpen.Get,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				a.cancelPendingShares()
			}
		},
		NoGrabber: !m.touch,
		LabelFunc: func() string { return locales.ShareChooseTargetTitle(cx) },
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
					tactileIconButton(
						cx,
						m,
						"btn-close-share-target",
						lucide.X,
						func() string { return locales.CancelBtn(cx) },
						a.cancelPendingShares,
					),
				},
			},
			core.Scroll{
				Style: core.Style{MaxHeight: core.Pt(320), FlexShrink: core.Shrink(1)},
				Children: []core.Node{
					func() core.Node {
						shareKey := core.NewMemo(cx, func() string {
							var b strings.Builder
							for _, p := range a.trustedPeersTracked() {
								b.WriteString(p.ID.Hex())
								b.WriteByte(0)
								b.WriteString(p.Alias)
								b.WriteByte('\n')
							}
							for _, sp := range a.sleepingTrustedPeersTracked() {
								b.WriteString("S:")
								b.WriteString(sp.HexID)
								b.WriteByte(0)
								b.WriteString(sp.Alias)
								b.WriteByte('\n')
							}
							return b.String()
						})
						return core.Dynamic(func(cx *core.Scope) core.Node {
							_ = shareKey.Get()
							list := core.Untracked(cx, a.trustedPeersUntracked)
							sleepList := core.Untracked(cx, a.sleepingTrustedPeersUntracked)
							btns := make([]core.Node, 0, len(list)+len(sleepList))
							shareRow := func(testID string, icon func() *core.SVG, name string, tagFn func() string, hexID string) core.Node {
								rowH := core.Points(34)
								if m.touch {
									rowH = max(core.Points(42), m.btnHeight)
								}
								kids := []core.Node{
									ui.IconOf(icon, 15, colors.Muted),
									core.Text{
										Content:   name,
										MaxLines:  1,
										Style:     core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightMedium, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
										StyleFunc: ui.Colored(colors.Text),
									},
								}
								if tagFn != nil {
									kids = append(kids, core.Text{
										ContentFunc: tagFn,
										MaxLines:    1,
										Style:       core.Style{FontSize: m.subSize, FlexShrink: core.NoShrink},
										StyleFunc:   ui.Colored(colors.Muted),
									})
								}
								return base.Button{
									TestID:    testID,
									LabelFunc: func() string { return name },
									OnPress:   func(core.PressEvent) { a.selectPeer(hexID) },
									Style: core.Style{
										Direction:      core.Row,
										AlignItems:     core.AlignCenter,
										JustifyContent: core.JustifyStart,
										Gap:            8,
										Width:          core.Pct(100),
										MinHeight:      core.Pt(rowH),
										Padding:        core.Symmetric(0, 10),
										CornerRadius:   9,
										BorderCurve:    core.BorderCurveContinuous,
										BorderWidth:    1,
									},
									StyleFunc: func() core.Style {
										return core.Style{
											Background:  colors.Surface(),
											BorderColor: colors.Border(),
											Hover:       &core.Style{Background: colors.Text().Faded(0.05).Over(colors.Surface())},
											Active:      &core.Style{Transform: tactilePressTransform(cx)},
										}
									},
									Children: kids,
								}
							}
							for _, p := range list {
								peer := p
								hexID := peer.ID.Hex()
								trusted := a.isExplicitlyTrustedUntracked(hexID)
								var tagFn func() string
								if !trusted {
									tagFn = func() string { return locales.PeerNearbyBadge(cx) }
								}
								btns = append(btns, shareRow("share-target-"+hexID, peerIcon(peer), peer.Alias, tagFn, hexID))
							}
							for _, sp := range sleepList {
								sleep := sp
								hexID := sleep.HexID
								btns = append(btns, shareRow("share-target-"+hexID, lucide.Smartphone, sleep.Alias, func() string { return locales.PeerSleeping(cx) }, hexID))
							}
							return core.View{Style: core.Style{Gap: 6}, Children: btns}
						})
					}(),
				},
			},
		},
	}
}

func (a *airApp) renderSettingsBodyNodes(cx *core.Scope, m uiMetrics) []core.Node {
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
				tactileIconButton(
					cx,
					m,
					"btn-close-settings",
					lucide.X,
					func() string { return locales.CancelBtn(cx) },
					func() { a.closeSettings() },
				),
			},
		},
		core.Scroll{
			TestID: "settings-scroll",
			Style:  core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
			Children: []core.Node{
				core.View{
					Style: core.Style{Gap: 10},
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
			Style: core.Style{Direction: core.Row, JustifyContent: core.JustifyEnd, FlexShrink: core.NoShrink},
			Children: []core.Node{
				modernBtn(cx, m, modernBtnSpec{
					TestID:   "btn-quit-app",
					Variant:  modernBtnDanger,
					Icon:     lucide.Power,
					Shortcut: "mod+q",
					TextFunc: func() string { return locales.QuitMenu(cx) },
					OnPress:  a.quitApp,
				}),
			},
		})
	}
	return children
}

// renderDesktopSettingsPanel renders Settings directly inside the desktop window or
// menubar popover (filling 100% of the viewport with zero mobile bottom-sheet grabber).
func (a *airApp) renderDesktopSettingsPanel(cx *core.Scope, m uiMetrics) core.Node {
	return core.View{
		TestID:   "settings-sheet",
		Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Gap: 8},
		Children: a.renderSettingsBodyNodes(cx, m),
	}
}

func (a *airApp) renderSettingsSheet(cx *core.Scope, m uiMetrics) core.Node {
	return ui.Sheet{
		TestID:       "settings-sheet",
		Open:         a.settingsOpen.Get,
		OnClose:      func() { a.settingsOpen.Set(false) },
		CloseOnSwipe: m.touch,
		LabelFunc:    func() string { return locales.SettingsTitle(cx) },
		Style: core.Style{
			MaxHeight:   core.Pct(88),
			Padding:     core.Symmetric(12, 14),
			PaddingEnv:  core.EnvEdges{Bottom: core.EnvSafeArea},
			CornerRadii: core.Corners{TopLeft: 18, TopRight: 18},
			BorderCurve: core.BorderCurveContinuous,
			Gap:         10,
		},
		Children: a.renderSettingsBodyNodes(cx, m),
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
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
						Children: []core.Node{
							modernBtn(cx, m, modernBtnSpec{
								TestID:    "btn-settings-pause-clip-15m",
								Variant:   modernBtnSecondary,
								Icon:      lucide.Clock,
								StackSafe: true,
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
							}),
						},
					}
				},
			})
		}
	} else if prof.IsMobile {
		rows = append(rows, a.settingsToggleRow(cx, m, "switch-clip-auto-write",
			func() string { return locales.ClipAutoWriteLabel(cx) },
			func() bool { return a.prefs.Get().AutoClipboard },
			func(on bool) {
				a.prefs.Update(func(p prefs) prefs { p.AutoClipboard = on; return p })
			},
		))
	}

	rows = append(rows,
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

	if prof.CanOpenReceiveFolder || prof.CanChooseReceiveFolder {
		var folderBtns []core.Node
		if prof.CanOpenReceiveFolder {
			folderBtns = append(folderBtns, modernBtn(cx, m, modernBtnSpec{
				TestID:    "btn-open-folder",
				Variant:   modernBtnSecondary,
				Icon:      lucide.FolderOpen,
				StackSafe: true,
				TextFunc:  func() string { return locales.OpenFolderBtn(cx) },
				OnPress:   a.openReceiveFolder,
			}))
		}
		if prof.CanChooseReceiveFolder {
			folderBtns = append(folderBtns,
				modernBtn(cx, m, modernBtnSpec{
					TestID:    "btn-choose-folder",
					Variant:   modernBtnSecondary,
					Icon:      lucide.Folder,
					StackSafe: true,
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
				}),
				core.Show{
					When: func() bool {
						p := a.prefs.Get()
						return p.ReceiveDir != "" || p.ReceiveFolder != ""
					},
					Then: func(cx *core.Scope) core.Node {
						return modernBtn(cx, m, modernBtnSpec{
							TestID:    "btn-reset-folder",
							Variant:   modernBtnGhost,
							StackSafe: true,
							TextFunc:  func() string { return locales.ResetFolderBtn(cx) },
							OnPress:   a.resetReceiveFolder,
						})
					},
				},
			)
		}
		rows = append(rows, core.View{
			Style:    core.Style{Direction: core.Row, JustifyContent: core.JustifyStart, Gap: 6, Wrap: core.Wrap, Margin: core.Edges{Top: 2}},
			Children: folderBtns,
		})
	}

	return core.View{
		Style: core.Style{Gap: 5},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return locales.SettingsSectionTransfer(cx) },
				Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold, Padding: core.Symmetric(0, 2)},
				StyleFunc:   ui.Colored(colors.Muted),
			},
			core.View{
				Style:     core.Style{Padding: core.Symmetric(7, 10), CornerRadius: 10, BorderCurve: core.BorderCurveContinuous, Gap: 5},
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
		Style: core.Style{Gap: 5},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return locales.SettingsSectionAgent(cx) },
				Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold, Padding: core.Symmetric(0, 2)},
				StyleFunc:   ui.Colored(colors.Muted),
			},
			core.View{
				Style:     core.Style{Padding: core.Symmetric(8, 10), CornerRadius: 10, BorderCurve: core.BorderCurveContinuous, Gap: 6},
				StyleFunc: ui.Filled(colors.Inset),
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, Gap: 6, Wrap: core.Wrap},
						Children: []core.Node{
							modernBtn(cx, m, modernBtnSpec{
								TestID:   "btn-install-agent-kit",
								Variant:  modernBtnSecondary,
								Icon:     lucide.Download,
								TextFunc: func() string { return locales.AgentInstallBtn(cx) },
								OnPress:  a.installAgentKit,
							}),
							modernBtn(cx, m, modernBtnSpec{
								TestID:   "btn-reveal-agent-kit",
								Variant:  modernBtnSecondary,
								Icon:     lucide.FolderOpen,
								TextFunc: func() string { return locales.AgentRevealBtn(cx) },
								OnPress:  a.revealAgentKit,
							}),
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
	rows := []core.Node{
		a.renderSettingsLanguageRow(cx, m),
	}
	if prof.SupportsLaunchAtLogin {
		rows = append(rows, a.settingsToggleRow(cx, m, "switch-login",
			func() string { return launchAtLoginSettingLabel(cx) },
			a.loginEnabled.Get,
			func(on bool) {
				desktop.SetLaunchAtLogin(cx, on)
				desktop.LaunchAtLogin(cx, a.loginEnabled.Set)
			},
		))
	} else if prof.SupportsAndroidResidentService {
		rows = append(rows,
			a.settingsToggleRow(cx, m, "switch-android-resident",
				func() string { return locales.AndroidResidentLabel(cx) },
				func() bool { return a.prefs.Get().KeepRunning },
				func(on bool) {
					a.prefs.Update(func(p prefs) prefs { p.KeepRunning = on; return p })
					if on {
						a.refreshAndroidBackgroundPermissions()
					}
				},
			),
			core.View{
				Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
				Children: []core.Node{
					modernBtn(cx, m, modernBtnSpec{
						TestID:    "btn-battery-opt",
						Variant:   modernBtnSecondary,
						Icon:      lucide.Zap,
						StackSafe: true,
						TextFunc: func() string {
							if a.batteryOptRestricted.Get() || a.bgRestricted.Get() {
								return locales.AndroidBatteryOptBtn(cx)
							}
							return locales.AndroidBatteryOptDoneBtn(cx)
						},
						OnPress: a.requestIgnoreBatteryOptimization,
					}),
					modernBtn(cx, m, modernBtnSpec{
						TestID:    "btn-bg-autostart",
						Variant:   modernBtnSecondary,
						Icon:      lucide.Settings,
						StackSafe: true,
						TextFunc:  func() string { return locales.AndroidBgRunSettingsBtn(cx) },
						OnPress:   a.openAndroidBackgroundSettings,
					}),
				},
			},
		)
	}
	if len(rows) == 0 {
		return nil
	}
	return core.View{
		Style: core.Style{Gap: 5},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return locales.SettingsSectionSystem(cx) },
				Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold, Padding: core.Symmetric(0, 2)},
				StyleFunc:   ui.Colored(colors.Muted),
			},
			core.View{
				Style:     core.Style{Padding: core.Symmetric(7, 10), CornerRadius: 10, BorderCurve: core.BorderCurveContinuous, Gap: 6},
				StyleFunc: ui.Filled(colors.Inset),
				Children:  rows,
			},
		},
	}
}

func (a *airApp) renderSettingsNetworkSection(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{
		Style: core.Style{Gap: 5},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return locales.SettingsSectionNetwork(cx) },
				Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold, Padding: core.Symmetric(0, 2)},
				StyleFunc:   ui.Colored(colors.Muted),
			},
			core.View{
				Style:     core.Style{Padding: core.Symmetric(8, 10), CornerRadius: 10, BorderCurve: core.BorderCurveContinuous, Gap: 7},
				StyleFunc: ui.Filled(colors.Inset),
				Children: []core.Node{
					core.View{
						TestID: "settings-alias-slot",
						Style:  core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							core.Dynamic(func(cx *core.Scope) core.Node {
								if !a.aliasEditOpen.Get() {
									return core.Group{
										core.Text{
											ContentFunc: func() string { return locales.ThisDeviceLabel(cx) },
											Style:       core.Style{FontSize: m.subSize},
											StyleFunc:   ui.Colored(colors.Muted),
										},
										core.Text{
											ContentFunc: func() string { return a.prefs.Get().Alias },
											MaxLines:    1,
											Style:       core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightMedium, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
											StyleFunc:   ui.Colored(colors.Text),
										},
										core.View{
											TestID:  "alias-hero-pill",
											MatchID: settingsAliasHeroMatchID,
											Style:   core.Style{Direction: core.Row, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink},
											Children: []core.Node{
												modernBtn(cx, m, modernBtnSpec{
													TestID:    "btn-edit-alias",
													Variant:   modernBtnSecondary,
													Icon:      lucide.Pencil,
													StackSafe: true,
													TextFunc:  func() string { return locales.EditAliasBtn(cx) },
													OnPress:   a.openAliasEditor,
												}),
											},
										},
									}
								}
								return core.View{
									TestID:  "alias-hero-editor",
									MatchID: settingsAliasHeroMatchID,
									Style: core.Style{
										FlexGrow:   1,
										FlexShrink: core.Shrink(1),
										MinWidth:   core.Pt(0),
										Direction:  core.Row,
										AlignItems: core.AlignCenter,
										Gap:        6,
										Overflow:   core.Hidden,
									},
									Children: []core.Node{
										core.View{
											Style: core.Style{
												FlexGrow:   1,
												FlexShrink: core.Shrink(1),
												MinWidth:   core.Pt(0),
												Direction:  core.Row,
												AlignItems: core.AlignCenter,
												Gap:        6,
												Animated:   heroContentRevealAnimated(cx, a.settingsHeroSeq.Load() > 0, true),
											},
											Children: []core.Node{
												core.View{
													Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
													Children: []core.Node{
														ui.Input{
															TestID:          "input-device-alias",
															AutoFocus:       true,
															Value:           a.aliasDraft.Get,
															OnChange:        a.aliasDraft.Set,
															PlaceholderFunc: func() string { return locales.RenamePlaceholder(cx) },
															LabelFunc:       func() string { return locales.ThisDeviceLabel(cx) },
															OnSubmit:        func(string) { a.saveDeviceAlias() },
															Style:           modernFieldStyle(m),
														},
													},
												},
												modernBtn(cx, m, modernBtnSpec{
													TestID:    "btn-save-alias",
													Variant:   modernBtnPrimary,
													Icon:      lucide.Check,
													StackSafe: true,
													TextFunc:  func() string { return locales.SaveBtn(cx) },
													OnPress:   a.saveDeviceAlias,
												}),
											},
										},
									},
								}
							}),
						},
					},
					core.Dynamic(func(cx *core.Scope) core.Node {
						ips := a.lanIPs.Get()
						ipText := "-"
						if len(ips) > 0 {
							ipText = strings.Join(ips, ", ")
						}
						peers := a.peers.Get()
						children := []core.Node{
							a.infoKVRow(cx, m, locales.LanAddressLabel(cx), ipText),
						}
						if len(peers) == 0 {
							children = append(children, a.infoKVRow(cx, m, locales.ConnectedPeersLabel(cx), "0"))
						} else {
							children = append(children, a.renderConnectedPeersTrustList(cx, m, peers))
						}
						children = append(children, a.renderTrustedDevicesList(cx, m))
						return core.View{
							Style:    core.Style{Gap: 5},
							Children: children,
						}
					}),
					core.View{
						TestID: "settings-manual-slot",
						Style:  core.Style{Direction: core.Row, AlignItems: core.AlignCenter},
						Children: []core.Node{
							core.Dynamic(func(cx *core.Scope) core.Node {
								if !a.manualConnectOpen.Get() {
									return core.View{
										TestID:  "manual-addr-hero-pill",
										MatchID: settingsManualAddrHeroMatchID,
										Style:   core.Style{Direction: core.Row, AlignItems: core.AlignCenter},
										Children: []core.Node{
											modernBtn(cx, m, modernBtnSpec{
												TestID:    "btn-open-manual-addr",
												Variant:   modernBtnSecondary,
												Icon:      lucide.Plug,
												StackSafe: true,
												TextFunc:  func() string { return locales.OpenManualConnectBtn(cx) },
												OnPress:   a.openManualConnect,
											}),
										},
									}
								}
								return core.View{
									TestID:  "manual-addr-hero-editor",
									MatchID: settingsManualAddrHeroMatchID,
									Style: core.Style{
										FlexGrow:   1,
										FlexShrink: core.Shrink(1),
										MinWidth:   core.Pt(0),
										Direction:  core.Row,
										AlignItems: core.AlignCenter,
										Gap:        6,
										Overflow:   core.Hidden,
									},
									Children: []core.Node{
										core.View{
											Style: core.Style{
												FlexGrow:   1,
												FlexShrink: core.Shrink(1),
												MinWidth:   core.Pt(0),
												Direction:  core.Row,
												AlignItems: core.AlignCenter,
												Gap:        6,
												Animated:   heroContentRevealAnimated(cx, a.settingsHeroSeq.Load() > 0, true),
											},
											Children: []core.Node{
												core.View{
													Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
													Children: []core.Node{
														ui.Input{
															TestID:          "input-manual-addr",
															AutoFocus:       true,
															Value:           a.manualAddrDraft.Get,
															OnChange:        a.manualAddrDraft.Set,
															PlaceholderFunc: func() string { return locales.ManualConnectPlaceholder(cx) },
															LabelFunc:       func() string { return locales.ManualConnectLabel(cx) },
															OnSubmit:        func(string) { a.connectManualAddress() },
															Style:           modernFieldStyle(m),
														},
													},
												},
												modernBtn(cx, m, modernBtnSpec{
													TestID:    "btn-connect-addr",
													Variant:   modernBtnPrimary,
													Icon:      lucide.Plug,
													StackSafe: true,
													TextFunc:  func() string { return locales.ConnectBtn(cx) },
													Disabled:  func() bool { return strings.TrimSpace(a.manualAddrDraft.Get()) == "" },
													OnPress:   a.connectManualAddress,
												}),
												tactileIconButton(
													cx,
													m,
													"btn-close-manual-addr",
													lucide.X,
													func() string { return locales.CancelBtn(cx) },
													a.closeManualConnect,
												),
											},
										},
									},
								}
							}),
						},
					},
				},
			},
		},
	}
}

func (a *airApp) renderSettingsLanguageRow(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	minH := core.Points(28)
	if m.touch {
		minH = 34
	}
	fieldStyle := modernFieldStyle(m)
	fieldStyle.Width = core.Pt(162)
	return core.View{
		TestID: "settings-language-row",
		Style:  core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10, MinHeight: core.Pt(minH)},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return locales.LanguageLabel(cx) },
				Style:       core.Style{FontSize: m.bodySize, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				StyleFunc:   ui.Colored(colors.Text),
			},
			ui.Select[string]{
				TestID:    "select-app-language",
				LabelFunc: func() string { return locales.LanguageLabel(cx) },
				Style:     fieldStyle,
				Value: func() string {
					return normalizePreferredLanguage(a.prefs.Get().Language)
				},
				OptionsFunc: func() []ui.Option[string] {
					return []ui.Option[string]{
						{Value: "", Label: locales.LanguageSystem(cx), TestID: "opt-lang-system"},
						{Value: "zh-Hans", Label: "简体中文", TestID: "opt-lang-zh-Hans"},
						{Value: "zh-Hant", Label: "繁體中文", TestID: "opt-lang-zh-Hant"},
						{Value: "en", Label: "English", TestID: "opt-lang-en"},
						{Value: "ja", Label: "日本語", TestID: "opt-lang-ja"},
						{Value: "ko", Label: "한국어", TestID: "opt-lang-ko"},
						{Value: "de", Label: "Deutsch", TestID: "opt-lang-de"},
						{Value: "fr", Label: "Français", TestID: "opt-lang-fr"},
						{Value: "es", Label: "Español", TestID: "opt-lang-es"},
					}
				},
				OnChange: func(val string) {
					a.haptic(core.HapticSelection)
					norm := normalizePreferredLanguage(val)
					a.prefs.Update(func(p prefs) prefs {
						p.Language = norm
						return p
					})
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
	minH := core.Points(26)
	if m.touch {
		minH = 34
	}
	return core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10, MinHeight: core.Pt(minH)},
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
