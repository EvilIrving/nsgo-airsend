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
			pillPadV:  8,
			pillPadH:  12,
			iconBtnSz: 32,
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
			a.renderRecentFeed(cx, m),
			a.renderUndoBanner(cx, m),
			a.renderMobileBottomDock(cx, m),
			a.renderImagePreviewSheet(cx, m),
			a.renderFullTextSheet(cx, m),
			a.renderShareTargetSheet(cx, m),
			a.renderSettingsSheet(cx, m),
			ui.Toasts{Toaster: a.toaster, Placement: ui.ToastTop},
		}
	} else {
		bodyChildren = []core.Node{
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
			a.renderRecentFeed(cx, m),
			a.renderUndoBanner(cx, m),
			a.renderImagePreviewSheet(cx, m),
			a.renderFullTextSheet(cx, m),
			a.renderShareTargetSheet(cx, m),
			a.renderSettingsSheet(cx, m),
			ui.Toasts{Toaster: a.toaster, Placement: ui.ToastBottom},
		}
	}

	rootView := core.View{
		TestID: "airsend-root",
		Style: core.Style{
			FlexGrow:   1,
			Padding:    core.All(m.pad),
			PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea, Bottom: core.EnvSafeArea},
			Gap:        10,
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
		if surfaceProfileOf(cx).SupportsAndroidResidentService && a.prefs.Get().KeepRunning && (a.batteryOptRestricted.Get() || a.bgRestricted.Get()) {
			return core.View{
				TestID: "banner-battery-opt",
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
						ContentFunc: func() string { return locales.PermBatteryOptDenied(cx) },
						MaxLines:    2,
						Style:       core.Style{FontSize: m.subSize, FlexGrow: 1, FlexShrink: core.Shrink(1)},
						StyleFunc:   ui.Colored(colors.Text),
					},
					ui.Button{
						TestID:   "btn-banner-battery-opt",
						Variant:  ui.ButtonSecondary,
						Size:     ui.SizeSmall,
						TextFunc: func() string { return locales.PermOpenSettingsBtn(cx) },
						OnPress:  a.requestIgnoreBatteryOptimization,
					},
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
	if sel := a.selectedHex.Get(); sel != "" {
		for _, p := range a.trustedPeersTracked() {
			if p.ID.Hex() == sel {
				targetName = p.Alias
				break
			}
		}
	} else if list := a.trustedPeersTracked(); len(list) == 1 {
		targetName = list[0].Alias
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
				ui.IconOf(lucide.ArrowUp, 14, func() core.Color { return core.RGB(0xffffff) }),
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
				ui.IconOf(lucide.ArrowUp, 13, func() core.Color { return islandAccent }),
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
					Width:          core.Pt(44),
					Height:         core.Pt(44),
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
				Width:          core.Pt(38),
				Height:         core.Pt(38),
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
						Width:            core.Pt(34),
						Height:           core.Pt(34),
						CornerRadius:     999,
						AlignItems:       core.AlignCenter,
						JustifyContent:   core.JustifyCenter,
						BorderWidth:      1,
						GlassEffect:      core.GlassRegular,
						GlassInteractive: true,
						BackdropFilters:  []core.Filter{core.Blur(20)},
					},
					StyleFunc: func() core.Style {
						return core.Style{
							Background:  colors.Surface().Faded(0.86),
							BorderColor: colors.Border(),
						}
					},
					Children: []core.Node{
						ui.IconOf(lucide.Settings, 15, colors.Text),
					},
				},
			},
		}

		peerHeaderRow := core.View{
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
				settingsBtn,
			},
		}

		return core.Dynamic(func(cx *core.Scope) core.Node {
			pr := a.transferring.Get()
			if pr == nil {
				return peerHeaderRow
			}
			return core.View{
				Style: core.Style{Gap: 8},
				Children: []core.Node{
					peerHeaderRow,
					a.renderMobileLiveProgressPill(cx, pr),
				},
			}
		})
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
			a.aliasDraft.Set(a.prefs.GetUntracked().Alias)
			a.settingsOpen.Set(true)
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

	pill := func(testID, dropTargetHex string, icon func() *core.SVG, labelFn func() string, activeFn func() bool, peer *airpipe.PeerInfo, onPress func()) core.Node {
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
						return core.Style{Color: core.RGB(0xffffff)}
					}
					return core.Style{Color: colors.Text()}
				}
				return core.Style{Color: colors.Muted()}
			},
		})
		if peer != nil && !m.touch {
			if badge := renderPeerLinkBadge(cx, *peer); badge != nil {
				children = append(children, badge)
			}
		}
		padV, padH := m.pillPadV, m.pillPadH-2
		if m.touch {
			padV, padH = 9, 13
		}
		btn := base.Button{
			TestID:    testID,
			LabelFunc: labelFn,
			OnPress:   func(core.PressEvent) { onPress() },
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          6,
				Padding:      core.Symmetric(padV, padH),
				CornerRadius: 999,
				BorderWidth:  1,
				FlexShrink:   core.NoShrink,
				Transition:   tactileTransition(cx),
			},
			StyleFunc: func() core.Style {
				if activeFn() || dragHover.Get() {
					if m.touch {
						return core.Style{
							Background:  core.RGB(0x111216),
							BorderColor: core.RGB(0x111216),
							Active:      &core.Style{Transform: tactilePressTransform(cx)},
						}
					}
					return core.Style{
						Background:  ui.TintsOf(cx).Accent().Over(colors.Surface()),
						BorderColor: colors.Accent(),
						Hover:       &core.Style{Shadows: ui.FinOf(cx).Raised().Shadows},
						Active:      &core.Style{Transform: tactilePressTransform(cx)},
					}
				}
				if m.touch {
					return core.Style{
						Background:  colors.Surface().Faded(0.88),
						BorderColor: colors.Border(),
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
				list := core.Untracked(cx, a.visibleTrustedPeersTracked)
				sleepList := core.Untracked(cx, a.sleepingTrustedPeersUntracked)
				pills := make([]core.Node, 0, len(list)+len(sleepList)+1)
				if !m.touch && !a.prefs.Get().ManualSingleTarget && a.prefs.Get().trustedDirectSendEnabled() && len(a.explicitTrustedPeersTracked()) > 1 {
					pills = append(pills, pill(
						"peer-all",
						"",
						lucide.Layers,
						func() string { return locales.AllPeersChip(cx, fmt.Sprintf("%d", len(a.explicitTrustedPeersTracked()))) },
						func() bool { return a.selectedHex.Get() == "" },
						nil,
						func() { a.selectPeer("") },
					))
				}
				for idx, p := range list {
					peer := p
					hexID := peer.ID.Hex()
					isFirst := idx == 0
					reconn := a.isPeerReconnectingUntracked(hexID)
					labelFn := func() string {
						if reconn {
							return peer.Alias + " · " + locales.PeerReconnecting(cx)
						}
						return peer.Alias
					}
					pills = append(pills, pill(
						"peer-"+hexID,
						hexID,
						peerIcon(peer),
						labelFn,
						func() bool {
							sel := a.selectedHex.Get()
							if sel == "" && !a.prefs.Get().ManualSingleTarget && a.isExplicitlyTrustedTracked(hexID) {
								if m.touch {
									return isFirst
								}
								return len(a.explicitTrustedPeersTracked()) == 1
							}
							return sel == hexID
						},
						&peer,
						func() { a.selectPeer(hexID) },
					))
				}
				for _, sp := range sleepList {
					sleep := sp
					hexID := sleep.HexID
					isOnly := len(list) == 0 && len(sleepList) == 1
					pills = append(pills, base.Button{
						TestID: "peer-sleep-" + hexID,
						LabelFunc: func() string {
							return sleep.Alias + " · " + locales.PeerSleeping(cx)
						},
						OnPress: func(core.PressEvent) { a.selectPeer(hexID) },
						Style: core.Style{
							Direction:    core.Row,
							AlignItems:   core.AlignCenter,
							Gap:          6,
							Padding:      core.Symmetric(8, 12),
							CornerRadius: 999,
							BorderWidth:  1,
							FlexShrink:   core.NoShrink,
							Transition:   tactileTransition(cx),
						},
						StyleFunc: func() core.Style {
							sel := a.selectedHex.Get()
							active := sel == hexID || (isOnly && sel == "")
							if active {
								if m.touch {
									return core.Style{
										Background:  core.RGB(0x111216),
										BorderColor: core.RGB(0x111216),
									}
								}
								return core.Style{
									Background:  ui.TintsOf(cx).Accent().Over(colors.Surface()),
									BorderColor: colors.Accent(),
								}
							}
							return core.Style{
								Background:  colors.Surface().Faded(0.84),
								BorderColor: colors.Border(),
							}
						},
						Children: []core.Node{
							core.View{Style: core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 99, Background: core.RGB(0x8e939e), FlexShrink: core.NoShrink}},
							core.Text{
								Content:  sleep.Alias,
								MaxLines: 1,
								Style:    core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold, MaxWidth: core.Pt(104)},
								StyleFunc: func() core.Style {
									sel := a.selectedHex.Get()
									active := sel == hexID || (isOnly && sel == "")
									if active && m.touch {
										return core.Style{Color: core.RGB(0xffffff)}
									}
									return core.Style{Color: colors.Text()}
								},
							},
							core.Text{
								ContentFunc: func() string { return locales.PeerSleeping(cx) },
								MaxLines:    1,
								Style:       core.Style{FontSize: m.subSize - 2},
								StyleFunc: func() core.Style {
									sel := a.selectedHex.Get()
									active := sel == hexID || (isOnly && sel == "")
									if active && m.touch {
										return core.Style{Color: core.RGBA(0xffffff, 0.65)}
									}
									return core.Style{Color: colors.Muted()}
								},
							},
						},
					})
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
					return core.Style{Color: core.RGB(0xffffff)}
				}
				return core.Style{Color: colors.Text()}
			},
		})
		if !m.touch {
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
		}
		padV, padH := m.pillPadV, m.pillPadH
		if m.touch {
			padV, padH = 9, 14
		}
		pillStyle := core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          6,
			Padding:      core.Symmetric(padV, padH),
			CornerRadius: 999,
			BorderWidth:  1,
			FlexShrink:   core.Shrink(1),
			MinWidth:     core.Pt(0),
			Transition:   tactileTransition(cx),
		}
		return core.View{
			TestID: "peer-" + hexID,
			Style:  pillStyle,
			StyleFunc: func() core.Style {
				if m.touch {
					return core.Style{
						Background:  core.RGB(0x111216),
						BorderColor: core.RGB(0x111216),
					}
				}
				return core.Style{
					Background:  ui.TintsOf(cx).Accent().Over(colors.Surface()),
					BorderColor: colors.Accent(),
				}
			},
			Children: children,
		}
	})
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

func (a *airApp) renderMobileBottomDock(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	isAndroid := surfaceProfileOf(cx).IsAndroid
	noTarget := func() bool { return !a.hasReadyTargetTracked() }
	hasDraft := func() bool { return strings.TrimSpace(a.draftText.Get()) != "" }

	dockActionBtn := func(testID string, icon func() *core.SVG, labelFn func() string, onPress func()) core.Node {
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
				Width:          core.Pt(36),
				Height:         core.Pt(36),
				CornerRadius:   999,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
				Transition:     tactileTransition(cx),
			},
			StyleFunc: func() core.Style {
				if noTarget() {
					return core.Style{Opacity: core.Alpha(0.35)}
				}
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
						return core.Style{Background: colors.Text().Faded(0.05)}
					},
					Children: []core.Node{
						ui.IconOf(icon, 15, func() core.Color {
							if noTarget() {
								return colors.Muted()
							}
							return colors.Text()
						}),
					},
				},
			},
		}
	}

	actionSize := core.Points(38)
	if isAndroid {
		actionSize = 40
	}

	trailingBtn := core.Dynamic(func(cx *core.Scope) core.Node {
		if selPhotos := len(a.selectedRecentIDs.Get()); selPhotos > 0 {
			return base.Button{
				TestID:    "btn-send-selected-photos",
				LabelFunc: func() string { return locales.SendSelectedPhotosBtn(cx, fmt.Sprintf("%d", selPhotos)) },
				Disabled:  noTarget,
				OnPress: func(core.PressEvent) {
					if noTarget() {
						return
					}
					a.sendSelectedRecentPhotos()
				},
				Style: core.Style{
					Height:         core.Pt(actionSize),
					Padding:        core.Symmetric(0, 14),
					Direction:      core.Row,
					Gap:            5,
					CornerRadius:   999,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					FlexShrink:     core.NoShrink,
					Transition:     expressiveTransition(cx),
				},
				StyleFunc: func() core.Style {
					if noTarget() {
						return core.Style{Background: colors.Accent().Faded(0.35)}
					}
					return core.Style{
						Background: colors.Accent(),
						Active:     &core.Style{Transform: tactilePressTransform(cx)},
					}
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return locales.SendSelectedPhotosBtn(cx, fmt.Sprintf("%d", selPhotos)) },
						MaxLines:    1,
						Style:       core.Style{FontSize: 13, FontWeight: core.FontWeightSemibold, FontVariant: core.FontTabularNums, Color: core.RGB(0xffffff)},
					},
					ui.IconOf(lucide.ArrowUp, 15, func() core.Color { return core.RGB(0xffffff) }),
				},
			}
		}
		if hasDraft() {
			return base.Button{
				TestID:    "btn-send-text",
				LabelFunc: func() string { return locales.SendBtn(cx) },
				Disabled:  noTarget,
				OnPress: func(core.PressEvent) {
					if noTarget() {
						return
					}
					a.haptic(core.HapticSelection)
					a.submitDraftText()
				},
				Style: core.Style{
					Width:          core.Pt(actionSize),
					Height:         core.Pt(actionSize),
					CornerRadius:   999,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					FlexShrink:     core.NoShrink,
					Transition:     expressiveTransition(cx),
				},
				StyleFunc: func() core.Style {
					if noTarget() {
						return core.Style{Background: colors.Accent().Faded(0.35)}
					}
					return core.Style{
						Background: colors.Accent(),
						Active:     &core.Style{Transform: tactilePressTransform(cx)},
					}
				},
				Children: []core.Node{
					ui.IconOf(lucide.ArrowUp, 16, func() core.Color { return core.RGB(0xffffff) }),
				},
			}
		}
		if a.composerSentOK.Get() {
			return core.View{
				TestID: "btn-send-ok",
				Style: core.Style{
					Width:          core.Pt(actionSize),
					Height:         core.Pt(actionSize),
					CornerRadius:   999,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					FlexShrink:     core.NoShrink,
					Background:     core.RGB(0x28cd41),
					Transition:     expressiveTransition(cx),
				},
				Children: []core.Node{
					ui.IconOf(lucide.Check, 16, func() core.Color { return core.RGB(0xffffff) }),
				},
			}
		}
		pasteRadius := core.Points(999)
		if isAndroid {
			// Material 3 Expressive squircle morphs into a full circle when draft text appears.
			pasteRadius = 16
		}
		return base.Button{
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
				Width:          core.Pt(actionSize),
				Height:         core.Pt(actionSize),
				CornerRadius:   pasteRadius,
				BorderCurve:    core.BorderCurveContinuous,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
				Transition:     expressiveTransition(cx),
			},
			StyleFunc: func() core.Style {
				if noTarget() {
					return core.Style{Background: colors.Inset(), Opacity: core.Alpha(0.45)}
				}
				return core.Style{
					Background: core.RGB(0x111216),
					Active:     &core.Style{Transform: tactilePressTransform(cx)},
				}
			},
			Children: []core.Node{
				ui.IconOf(lucide.ClipboardPaste, 16, func() core.Color {
					if noTarget() {
						return colors.Muted()
					}
					return core.RGB(0xffffff)
				}),
			},
		}
	})

	statusLine := core.Dynamic(func(cx *core.Scope) core.Node {
		vis := a.visibleTrustedPeersTracked()
		sleep := a.sleepingTrustedPeersTracked()
		if len(vis) == 0 && len(sleep) == 0 {
			return core.Text{
				ContentFunc: func() string { return locales.WaitingPeerSub(cx) },
				MaxLines:    1,
				Style:       core.Style{FontSize: 12, TextAlign: core.TextAlignCenter},
				StyleFunc:   ui.Colored(colors.Muted),
			}
		}
		if noTarget() {
			return core.Text{
				ContentFunc: func() string { return locales.SelectTargetSub(cx) },
				MaxLines:    1,
				Style:       core.Style{FontSize: 12, TextAlign: core.TextAlignCenter},
				StyleFunc:   ui.Colored(func() core.Color { return core.RGB(0xff9f0a) }),
			}
		}
		return a.renderRecentPhotosStrip(cx, m)
	})

	inputField := core.View{
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		Children: []core.Node{
			ui.Input{
				TestID:   "quick-text-input",
				Value:    a.draftText.Get,
				OnChange: a.setDraftText,
				PlaceholderFunc: func() string {
					if n := len(a.selectedRecentIDs.Get()); n > 0 {
						return locales.SelectedPhotosHint(cx, fmt.Sprintf("%d", n))
					}
					return locales.QuickTextPlaceholderMobile(cx)
				},
				LabelFunc: func() string { return locales.QuickTextPlaceholderMobile(cx) },
				OnSubmit:  func(string) { a.submitDraftText() },
				Style: core.Style{
					BorderWidth: 0,
					Padding:     core.Symmetric(0, 4),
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
		},
	}

	var composerBar core.Node
	if isAndroid {
		// Android 16 Material 3 Expressive: floating input capsule + detached morphing FAB.
		composerBar = core.View{
			TestID: "mobile-composer-dock",
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        8,
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{
						Direction:    core.Row,
						AlignItems:   core.AlignCenter,
						Gap:          6,
						Height:       core.Pt(48),
						Padding:      core.Symmetric(0, 7),
						CornerRadius: 999,
						BorderWidth:  1,
						FlexGrow:     1,
						FlexShrink:   core.Shrink(1),
						MinWidth:     core.Pt(0),
						Transition:   tactileTransition(cx),
					},
					StyleFunc: func() core.Style {
						return core.Style{
							Background:  colors.Surface(),
							BorderColor: colors.Border(),
							Shadows: []core.BoxShadow{
								{Offset: core.Point{Y: 4}, Blur: 14, Color: core.RGBA(0x111216, 0.06)},
							},
						}
					},
					Children: []core.Node{
						dockActionBtn("btn-send-photos", lucide.Images, func() string { return locales.MobilePhotosBtn(cx) }, a.pickAndSendPhotos),
						dockActionBtn("btn-send-files", lucide.FolderOpen, func() string { return locales.MobileFilesBtn(cx) }, a.pickAndSendFiles),
						inputField,
					},
				},
				trailingBtn,
			},
		}
	} else {
		// iOS 26: unified sculpted Liquid Glass floating composer capsule.
		composerBar = core.View{
			TestID: "mobile-composer-dock",
			Style: core.Style{
				Direction:        core.Row,
				AlignItems:       core.AlignCenter,
				Gap:              6,
				Padding:          core.Symmetric(6, 7),
				CornerRadius:     999,
				BorderWidth:      1,
				GlassEffect:      core.GlassRegular,
				GlassInteractive: true,
				BackdropFilters:  []core.Filter{core.Blur(28)},
				Transition:       tactileTransition(cx),
			},
			StyleFunc: func() core.Style {
				return core.Style{
					Background:  colors.Surface().Faded(0.90),
					BorderColor: colors.Border(),
					Shadows: []core.BoxShadow{
						{Offset: core.Point{Y: 6}, Blur: 20, Color: core.RGBA(0x111216, 0.07)},
					},
				}
			},
			Children: []core.Node{
				dockActionBtn("btn-send-photos", lucide.Images, func() string { return locales.MobilePhotosBtn(cx) }, a.pickAndSendPhotos),
				dockActionBtn("btn-send-files", lucide.FolderOpen, func() string { return locales.MobileFilesBtn(cx) }, a.pickAndSendFiles),
				inputField,
				trailingBtn,
			},
		}
	}

	return core.View{
		Style: core.Style{
			Gap:       8,
			MarginEnv: core.EnvEdges{Bottom: core.EnvKeyboard},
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
// save photo, expand batch) at one uniform refined scale: 38pt tap zone, 32pt circle, 15pt icon.
func mobileRowActionBtn(cx *core.Scope, filled bool, icon func() *core.SVG, labelFn func() string, testIDFn func() string, onPress func()) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{
		TestIDFunc: testIDFn,
		Role:       core.RoleButton,
		LabelFunc:  labelFn,
		NoFocus:    true,
		OnPress:    func(core.PressEvent) { onPress() },
		Style: core.Style{
			Width:          core.Pt(38),
			Height:         core.Pt(38),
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
					Width:          core.Pt(32),
					Height:         core.Pt(32),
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
					ui.IconOf(icon, 15, colors.Muted),
				},
			},
		},
	}
}

func (a *airApp) renderRecentFeed(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	emptyFn := func() string { return locales.RecentEmptyDesktop(cx) }
	if m.touch {
		emptyFn = func() string { return locales.RecentEmptyMobile(cx) }
	}
	saveToGallery := core.NewMemo(cx, func() bool { return a.prefs.Get().saveMediaToGalleryEnabled() })
	showClear := core.NewMemo(cx, func() bool { return len(a.feed.Get()) > 0 })

	header := core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Padding: core.Symmetric(0, 2)},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return locales.RecentTitle(cx) },
				MaxLines:    1,
				Style:       core.Style{FontSize: 12, FontWeight: core.FontWeightMedium},
				StyleFunc:   ui.Colored(colors.Muted),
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
		estimatedRowHeight = 68
	}

	feedChildren := []core.Node{}
	if !m.touch {
		feedChildren = append(feedChildren, header)
	}
	feedChildren = append(feedChildren, core.Dynamic(func(cx *core.Scope) core.Node {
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
	}))

	return core.View{
		Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Gap: 6},
		Children: feedChildren,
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
		if m.touch {
			actions = append(actions, mobileRowActionBtn(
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
			))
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
			actions = append(actions, core.View{
				TestIDFunc: func() string { return "act-copy-" + idOf() },
				Style:      core.Style{FlexShrink: core.NoShrink},
				Children: []core.Node{
					base.Button{
						LabelFunc: func() string { return locales.CopyBtn(cx) },
						OnPress:   func(core.PressEvent) { a.copyFeedItem(itemMemo.Get()) },
						Style: core.Style{
							Width:          core.Pt(38),
							Height:         core.Pt(38),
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
				it := itemMemo.Get()
				return it.Direction == "in" && hasLocalFile(it.Path) && !saveToGallery.Get()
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
				return isVideoFeedItem(it) && it.Direction == "in" && !saveToGallery.Get()
			})
			actions = append(actions,
				core.Show{
					When: canSaveVideo.Get,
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

	thumbSize := core.Points(36)
	thumbRadius := core.Points(10)
	if m.touch {
		thumbSize = 44
		thumbRadius = 12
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
			Gap:        11,
			FlexGrow:   1,
			FlexShrink: core.Shrink(1),
			MinWidth:   core.Pt(0),
			Cursor:     core.CursorPointer,
		},
		NoFocus: true,
		OnPress: func(core.PressEvent) {
			it := itemMemo.Get()
			if it.BatchCount > 1 || it.Kind == "text" || isImageFeedItem(it) || isVideoFeedItem(it) || (desktopMode && it.Path != "") {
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
				Gap:        10,
				Padding:    core.Symmetric(12, 2),
				Transition: tactileTransition(cx),
			},
			Children: rowChildren,
		}
		if kind == feedRowBatch {
			rowInner = core.View{
				TestIDFunc: func() string { return "feed-" + idOf() },
				Desktop:    dragProps,
				Style:      core.Style{Gap: 8, Padding: core.Symmetric(8, 0)},
				Children: []core.Node{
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
							return core.View{
								Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10, Padding: core.Symmetric(4, 2)},
								Children: rowChildren,
							}
						}
						shown := min(3, len(thumbs))
						extra := len(it.BatchChildren) - shown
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
		rowView = core.View{
			TestIDFunc: func() string { return "feed-" + idOf() },
			Desktop:    dragProps,
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          10,
				Padding:      core.Symmetric(10, 12),
				CornerRadius: 12,
				BorderCurve:  core.BorderCurveContinuous,
				BorderWidth:  1,
				Transition:   tactileTransition(cx),
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.Surface(), BorderColor: colors.Border()}
			},
			Children: rowChildren,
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
					canOpen := child.Kind == "image" || child.Kind == "video" || (desktopMode && child.Path != "")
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
							if child.Path != "" && (child.Kind == "video" || desktopMode) {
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
					for _, sp := range sleepList {
						sleep := sp
						hexID := sleep.HexID
						btns = append(btns, ui.Button{
							TestID:   "share-target-" + hexID,
							Variant:  ui.ButtonSecondary,
							Icon:     lucide.Smartphone,
							Style:    core.Style{Width: core.Pct(100)},
							TextFunc: func() string { return sleep.Alias + " · " + locales.PeerSleeping(cx) },
							OnPress: func() {
								a.selectPeer(hexID)
							},
						})
					}
					return core.View{Style: core.Style{Gap: 8}, Children: btns}
				})
			}(),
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
					if !valid && !a.isExplicitlyTrustedUntracked(sel) {
						a.selectedHex.Set("")
					}
				}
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
	var rows []core.Node
	if prof.SupportsLaunchAtLogin {
		rows = append(rows, a.settingsToggleRow(cx, m, "switch-login",
			func() string { return locales.LaunchAtLoginLabel(cx) },
			a.loginEnabled.Get,
			func(on bool) {
				a.loginEnabled.Set(on)
				desktop.SetLaunchAtLogin(cx, on)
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
				Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
				Children: []core.Node{
					ui.Button{
						TestID:  "btn-battery-opt",
						Variant: ui.ButtonSecondary,
						Size:    ui.SizeSmall,
						Icon:    lucide.Zap,
						TextFunc: func() string {
							if a.batteryOptRestricted.Get() || a.bgRestricted.Get() {
								return locales.AndroidBatteryOptBtn(cx)
							}
							return locales.AndroidBatteryOptDoneBtn(cx)
						},
						OnPress: a.requestIgnoreBatteryOptimization,
					},
					ui.Button{
						TestID:   "btn-bg-autostart",
						Variant:  ui.ButtonSecondary,
						Size:     ui.SizeSmall,
						Icon:     lucide.Settings,
						TextFunc: func() string { return locales.AndroidBgRunSettingsBtn(cx) },
						OnPress:  a.openAndroidBackgroundSettings,
					},
				},
			},
		)
	}
	if len(rows) == 0 {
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
				Children:  rows,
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
