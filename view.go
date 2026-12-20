package main

import (
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"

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

func metricsFor(cx *core.Scope, compactPanel bool) uiMetrics {
	touch := ui.Touch(cx) || mobile.IsAvailable(cx)
	if touch {
		return uiMetrics{
			touch:     true,
			pad:       16,
			titleSize: 17,
			bodySize:  15,
			subSize:   13,
			pillPadV:  9,
			pillPadH:  14,
			iconBtnSz: 36,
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

	// Allow Cmd+V / Ctrl+V anywhere outside focused text inputs to paste & send files, images, or text.
	cx.OnKey("mod+v", a.manualPushClipboard)

	return core.View{
		TestID: "airsend-root",
		Style: core.Style{
			FlexGrow:   1,
			Padding:    core.All(m.pad),
			PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea, Bottom: core.EnvSafeArea},
			Gap:        12,
		},
		StyleFunc:       ui.Filled(colors.Background),
		OnFileDragEnter: func() { dragOver.Set(true) },
		OnFileDragLeave: func() { dragOver.Set(false) },
		OnFileDrop: func(uris []string) {
			dragOver.Set(false)
			a.dropURIsAndSend(uris, false)
		},
		Children: []core.Node{
			a.renderPermissionBanner(cx, m),
			a.renderTopBar(cx, m),
			a.renderPausedBanner(cx, m),
			a.renderHero(cx, m, dragOver),
			a.renderQuickComposer(cx, m),
			a.renderRecentFeed(cx, m),
			a.renderSettingsSheet(cx, m),
			ui.Toasts{Toaster: a.toaster, Placement: ui.ToastBottom},
		},
	}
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
		if cx.Env().OS() == core.OSAndroid && a.prefs.Get().KeepRunning && a.notifDenied.Get() {
			return core.View{
				TestID: "banner-notif",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Padding:      core.Symmetric(8, 12),
					CornerRadius: 12,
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
				Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				Children: []core.Node{a.renderMeshBar(cx, m)},
			},
			ui.IconButton{
				TestID:    "btn-settings",
				Icon:      lucide.Settings,
				Size:      m.iconBtnSz,
				LabelFunc: func() string { return locales.SettingsTitle(cx) },
				OnPress: func() {
					a.haptic(core.HapticSelection)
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
				CornerRadius: 10,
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

func (a *airApp) renderMeshBar(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		list := a.peers.Get()
		if len(list) == 0 {
			return core.View{
				TestID: "mesh-searching",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Padding:      core.Symmetric(m.pillPadV, m.pillPadH),
					CornerRadius: 999,
				},
				StyleFunc: ui.Filled(colors.Surface),
				Children: []core.Node{
					core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 99, Background: core.RGB(0xff9f0a)}},
					core.Text{
						ContentFunc: func() string { return locales.SearchingPeers(cx) },
						MaxLines:    1,
						Style:       core.Style{FontSize: m.bodySize, FlexShrink: core.Shrink(1)},
						StyleFunc:   ui.Colored(colors.Muted),
					},
				},
			}
		}

		sel := a.selectedHex.Get()
		var chips []core.Node
		if len(list) > 1 {
			allActive := sel == ""
			chips = append(chips, a.peerPill(cx, m, "peer-all", locales.AllPeersChip(cx, fmt.Sprintf("%d", len(list))), allActive, func() {
				a.haptic(core.HapticSelection)
				a.selectedHex.Set("")
			}))
		}
		for _, p := range list {
			peer := p
			hexID := peer.ID.Hex()
			isActive := len(list) == 1 || sel == hexID
			chips = append(chips, a.peerPill(cx, m, "peer-"+hexID, peer.Alias, isActive, func() {
				a.haptic(core.HapticSelection)
				a.selectedHex.Set(hexID)
			}))
		}
		return core.Scroll{
			Horizontal: true,
			Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, Gap: 6}, Children: chips},
			},
		}
	})
}

func (a *airApp) peerPill(cx *core.Scope, m uiMetrics, testID, label string, active bool, onSelect func()) core.Node {
	colors := ui.ColorsOf(cx)
	return base.Button{
		TestID:  testID,
		Label:   label,
		OnPress: func(core.PressEvent) { onSelect() },
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          7,
			Padding:      core.Symmetric(m.pillPadV, m.pillPadH),
			CornerRadius: 999,
			BorderWidth:  1,
		},
		StyleFunc: func() core.Style {
			if active {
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
			core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 99, Background: core.RGB(0x28cd41)}},
			core.Text{
				Content:   label,
				MaxLines:  1,
				Style:     core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightSemibold},
				StyleFunc: ui.Colored(colors.Text),
			},
		},
	}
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
						CornerRadius: 16,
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
			CornerRadius:   18,
			BorderWidth:    1.5,
			BorderStyle:    core.BorderDashed,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Gap:            10,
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
	noPeer := len(a.peers.Get()) == 0

	tile := func(testID string, icon func() *core.SVG, label string, primary bool, onPress func()) core.Node {
		return base.Button{
			TestID:   testID,
			Label:    label,
			Disabled: func() bool { return noPeer },
			OnPress: func(core.PressEvent) {
				if noPeer {
					return
				}
				onPress()
			},
			Style: core.Style{
				FlexGrow:       1,
				FlexBasis:      core.Pt(0),
				Direction:      core.Column,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Gap:            6,
				Padding:        core.Symmetric(12, 8),
				CornerRadius:   14,
			},
			StyleFunc: func() core.Style {
				if primary {
					bg := colors.Accent()
					if noPeer {
						bg = bg.Faded(0.4)
					}
					return core.Style{Background: bg}
				}
				bg := colors.Surface()
				if noPeer {
					bg = colors.Inset()
				}
				return core.Style{Background: bg}
			},
			Children: []core.Node{
				ui.IconOf(icon, 20, func() core.Color {
					if primary {
						return core.RGB(0xffffff)
					}
					if noPeer {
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
						if noPeer {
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
	}
	return core.View{
		Style:    core.Style{Gap: 6},
		Children: children,
	}
}

func (a *airApp) renderTransferProgress(cx *core.Scope, m uiMetrics, pr *activeProgress) core.Node {
	colors := ui.ColorsOf(cx)
	label := locales.SendingProgress(cx, pr.Name, fmt.Sprintf("%d", pr.Percent))
	if pr.Total > 1 {
		label = locales.SendingMultiProgress(cx, fmt.Sprintf("%d", pr.Index), fmt.Sprintf("%d", pr.Total), pr.Name, fmt.Sprintf("%d", pr.Percent))
	}
	return core.View{
		TestID: "transfer-progress",
		Style:  core.Style{Width: core.Pct(100), AlignItems: core.AlignCenter, Gap: 10},
		Children: []core.Node{
			core.Text{
				Content:   label,
				MaxLines:  1,
				Style:     core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightSemibold, TextAlign: core.TextAlignCenter},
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
			ui.Button{
				TestID:   "btn-cancel-transfer",
				Variant:  ui.ButtonSecondary,
				Size:     ui.SizeSmall,
				Icon:     lucide.X,
				TextFunc: func() string { return locales.CancelBtn(cx) },
				OnPress:  a.cancelTransfer,
			},
		},
	}
}

func (a *airApp) renderHeroIdle(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	noPeer := func() bool { return len(a.peers.Get()) == 0 }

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
				Disabled: noPeer,
				OnPress:  a.pickAndSendPhotos,
			},
			ui.Button{
				TestID:   "btn-send-files",
				Variant:  ui.ButtonSecondary,
				Icon:     lucide.FolderOpen,
				TextFunc: func() string { return locales.SendFiles(cx) },
				Disabled: noPeer,
				OnPress:  a.pickAndSendFiles,
			},
			ui.Button{
				TestID:   "btn-send-clipboard",
				Variant:  ui.ButtonSecondary,
				Icon:     lucide.ClipboardPaste,
				TextFunc: func() string { return locales.PasteSend(cx) },
				Disabled: noPeer,
				OnPress:  a.manualPushClipboard,
			},
		}
	} else {
		actionButtons = append(actionButtons, ui.Button{
			TestID:   "btn-send-files",
			Variant:  ui.ButtonPrimary,
			Icon:     lucide.Plus,
			TextFunc: func() string { return locales.SendFiles(cx) },
			Disabled: noPeer,
			OnPress:  a.pickAndSendFiles,
		})
		if !a.prefs.Get().AutoClipboard {
			actionButtons = append(actionButtons, ui.Button{
				TestID:   "btn-send-clipboard",
				Variant:  ui.ButtonSecondary,
				Icon:     lucide.ClipboardPaste,
				TextFunc: func() string { return locales.PasteSend(cx) },
				Disabled: noPeer,
				OnPress:  a.manualPushClipboard,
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
					list := a.peers.Get()
					if len(list) == 0 {
						return locales.WaitingPeerSub(cx)
					}
					sel := a.selectedHex.Get()
					for _, p := range list {
						if p.ID.Hex() == sel {
							return locales.SendingToSub(cx, p.Alias)
						}
					}
					if len(list) == 1 {
						return locales.SendingToSub(cx, list[0].Alias)
					}
					return locales.SendingToSub(cx, locales.AllPeersChip(cx, fmt.Sprintf("%d", len(list))))
				},
				MaxLines:  1,
				Style:     core.Style{FontSize: m.subSize, TextAlign: core.TextAlignCenter},
				StyleFunc: ui.Colored(colors.Muted),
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
		return strings.TrimSpace(a.draftText.Get()) == "" || len(a.peers.Get()) == 0
	}
	var sendBtn core.Node
	if m.touch {
		sendBtn = ui.IconButton{
			TestID:    "btn-send-text",
			Variant:   ui.IconButtonFilled,
			Icon:      lucide.Send,
			Size:      38,
			IconSize:  17,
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

func (a *airApp) renderRecentFeed(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	emptyFn := func() string { return locales.RecentEmptyDesktop(cx) }
	if m.touch {
		emptyFn = func() string { return locales.RecentEmptyMobile(cx) }
	}
	return core.View{
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Gap: 6},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return locales.RecentTitle(cx) },
				Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold},
				StyleFunc:   ui.Colored(colors.Muted),
			},
			core.Dynamic(func(cx *core.Scope) core.Node {
				items := a.feed.Get()
				if len(items) == 0 {
					return core.View{
						Style: core.Style{
							FlexGrow:       1,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifyCenter,
							Padding:        core.All(16),
							CornerRadius:   14,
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
				}
				rows := make([]core.Node, 0, len(items))
				for _, it := range items {
					item := it
					rows = append(rows, a.renderFeedRow(cx, m, item))
				}
				return core.Scroll{
					Style: core.Style{FlexGrow: 1},
					Children: []core.Node{
						core.View{Style: core.Style{Gap: 6}, Children: rows},
					},
				}
			}),
		},
	}
}

func (a *airApp) renderFeedRow(cx *core.Scope, m uiMetrics, item feedItem) core.Node {
	colors := ui.ColorsOf(cx)
	iconFn := lucide.File
	switch {
	case item.Kind == "text":
		iconFn = lucide.ClipboardCheck
	case isImageFeedItem(item):
		iconFn = lucide.Image
	}

	dirIcon := lucide.ArrowDownLeft
	dirText := locales.DirIn(cx, item.PeerAlias)
	if item.Direction == "out" {
		dirIcon = lucide.ArrowUpRight
		dirText = locales.DirOut(cx, item.PeerAlias)
	}
	if m.touch {
		dirText = item.PeerAlias
	}
	metaParts := []string{dirText}
	if item.Size > 0 {
		metaParts = append(metaParts, formatSize(item.Size))
	}
	if rel := formatRelativeTime(cx, item.At); rel != "" {
		metaParts = append(metaParts, rel)
	}
	sub := strings.Join(metaParts, " · ")

	var actions []core.Node
	switch {
	case item.Kind == "text":
		if m.touch {
			actions = append(actions, ui.IconButton{
				TestID:    "act-copy-" + item.ID,
				Variant:   ui.IconButtonFilled,
				Icon:      lucide.Copy,
				Size:      32,
				IconSize:  15,
				LabelFunc: func() string { return locales.CopyBtn(cx) },
				OnPress:   func() { a.copyFeedItem(item) },
			})
		} else {
			actions = append(actions, ui.Button{
				TestID:   "act-copy-" + item.ID,
				Variant:  ui.ButtonSecondary,
				Size:     ui.SizeSmall,
				Icon:     lucide.Copy,
				TextFunc: func() string { return locales.CopyBtn(cx) },
				OnPress:  func() { a.copyFeedItem(item) },
			})
		}
	case isImageFeedItem(item) && item.Path != "":
		if m.touch {
			actions = append(actions,
				ui.IconButton{
					TestID:    "act-copy-img-" + item.ID,
					Variant:   ui.IconButtonFilled,
					Icon:      lucide.Copy,
					Size:      32,
					IconSize:  15,
					LabelFunc: func() string { return locales.CopyImageBtn(cx) },
					OnPress:   func() { a.copyFeedItem(item) },
				},
				ui.IconButton{
					TestID:    "act-save-photo-" + item.ID,
					Icon:      lucide.Download,
					Size:      32,
					IconSize:  16,
					LabelFunc: func() string { return locales.SavePhotoBtn(cx) },
					OnPress:   func() { a.saveFeedImageToPhotos(item) },
				},
				ui.IconButton{
					TestID:    "act-share-" + item.ID,
					Icon:      lucide.Share,
					Size:      32,
					IconSize:  16,
					LabelFunc: func() string { return locales.ShareBtn(cx) },
					OnPress:   func() { a.shareFeedItem(item) },
				},
			)
		} else {
			actions = append(actions, ui.Button{
				TestID:   "act-copy-img-" + item.ID,
				Variant:  ui.ButtonSecondary,
				Size:     ui.SizeSmall,
				Icon:     lucide.Copy,
				TextFunc: func() string { return locales.CopyImageBtn(cx) },
				OnPress:  func() { a.copyFeedItem(item) },
			})
			if desktop.IsAvailable(cx) {
				actions = append(actions, ui.IconButton{
					TestID:    "act-reveal-" + item.ID,
					Icon:      lucide.FolderOpen,
					Size:      m.iconBtnSz,
					LabelFunc: func() string { return locales.RevealBtn(cx) },
					OnPress:   func() { desktop.RevealFile(cx, item.Path, nil) },
				})
			}
		}
	case item.Path != "":
		if desktop.IsAvailable(cx) {
			actions = append(actions,
				ui.Button{
					TestID:   "act-copy-file-" + item.ID,
					Variant:  ui.ButtonSecondary,
					Size:     ui.SizeSmall,
					Icon:     lucide.Copy,
					TextFunc: func() string { return locales.CopyFileBtn(cx) },
					OnPress:  func() { a.copyFeedItem(item) },
				},
				ui.IconButton{
					TestID:    "act-reveal-" + item.ID,
					Icon:      lucide.FolderOpen,
					Size:      m.iconBtnSz,
					LabelFunc: func() string { return locales.RevealBtn(cx) },
					OnPress:   func() { desktop.RevealFile(cx, item.Path, nil) },
				},
			)
		} else {
			actions = append(actions,
				ui.IconButton{
					TestID:    "act-share-" + item.ID,
					Variant:   ui.IconButtonFilled,
					Icon:      lucide.Share,
					Size:      32,
					IconSize:  15,
					LabelFunc: func() string { return locales.ShareBtn(cx) },
					OnPress:   func() { a.shareFeedItem(item) },
				},
				ui.IconButton{
					TestID:    "act-open-" + item.ID,
					Icon:      lucide.FolderOpen,
					Size:      32,
					IconSize:  16,
					LabelFunc: func() string { return locales.OpenBtn(cx) },
					OnPress:   func() { cx.OpenFile(core.SharedFile{Path: item.Path}, nil) },
				},
			)
		}
	}

	var dragProps core.DesktopViewProps
	if item.Path != "" {
		p := item.Path
		dragProps.DragFiles = func() []string { return []string{p} }
	}

	subSize := m.subSize
	if m.touch {
		subSize = 12
	}

	rowChildren := []core.Node{
		ui.IconOf(iconFn, 18, colors.Accent),
		core.View{
			Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2},
			Children: []core.Node{
				core.Text{
					Content:   item.Title,
					MaxLines:  1,
					Style:     core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightMedium},
					StyleFunc: ui.Colored(colors.Text),
				},
				core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4},
					Children: []core.Node{
						ui.IconOf(dirIcon, 12, colors.Muted),
						core.Text{
							Content:   sub,
							MaxLines:  1,
							Style:     core.Style{FontSize: subSize, FlexShrink: core.Shrink(1)},
							StyleFunc: ui.Colored(colors.Muted),
						},
					},
				},
			},
		},
	}
	if len(actions) > 0 {
		rowChildren = append(rowChildren, core.View{
			Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4},
			Children: actions,
		})
	}

	borderWidth := core.Points(1)
	if m.touch {
		borderWidth = 0
	}

	return core.View{
		TestID:  "feed-" + item.ID,
		Desktop: dragProps,
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          10,
			Padding:      core.Symmetric(10, 12),
			CornerRadius: 12,
			BorderWidth:  borderWidth,
		},
		StyleFunc: func() core.Style {
			if borderWidth == 0 {
				return core.Style{Background: colors.Surface()}
			}
			return core.Style{Background: colors.Surface(), BorderColor: colors.Border()}
		},
		Children: rowChildren,
	}
}

func (a *airApp) renderSettingsSheet(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return ui.Sheet{
		TestID:       "settings-sheet",
		Open:         a.settingsOpen.Get,
		OnClose:      func() { a.settingsOpen.Set(false) },
		CloseOnSwipe: true,
		LabelFunc:    func() string { return locales.SettingsTitle(cx) },
		Style: core.Style{
			Padding:    core.All(16),
			PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea},
			Gap:        14,
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter},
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
			a.renderSettingsTransferSection(cx, m),
			a.renderSettingsSystemSection(cx, m),
			a.renderSettingsNetworkSection(cx, m),
		},
	}
}

func (a *airApp) renderSettingsTransferSection(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	var rows []core.Node

	if cx.Env().OS() != core.OSIOS {
		rows = append(rows, a.settingsToggleRow(cx, m, "switch-clip-sync",
			func() string { return locales.ClipSyncLabel(cx) },
			func() bool { return a.prefs.Get().AutoClipboard },
			func(on bool) { a.prefs.Update(func(p prefs) prefs { p.AutoClipboard = on; return p }) },
		))
	}

	rows = append(rows,
		a.settingsToggleRow(cx, m, "switch-auto-accept",
			func() string { return locales.AutoAcceptLabel(cx) },
			func() bool { return a.prefs.Get().AutoAccept },
			func(on bool) { a.prefs.Update(func(p prefs) prefs { p.AutoAccept = on; return p }) },
		),
		a.settingsToggleRow(cx, m, "switch-save-clip-img",
			func() string { return locales.SaveClipImgLabel(cx) },
			func() bool { return a.prefs.Get().SaveClipImageToDownloads },
			func(on bool) { a.prefs.Update(func(p prefs) prefs { p.SaveClipImageToDownloads = on; return p }) },
		),
	)

	if desktop.IsAvailable(cx) {
		rows = append(rows, core.View{
			Style: core.Style{Direction: core.Row, JustifyContent: core.JustifyStart, Margin: core.Edges{Top: 4}},
			Children: []core.Node{
				ui.Button{
					TestID:   "btn-open-folder",
					Variant:  ui.ButtonSecondary,
					Size:     ui.SizeSmall,
					Icon:     lucide.FolderOpen,
					TextFunc: func() string { return locales.OpenFolderBtn(cx) },
					OnPress:  a.openReceiveFolder,
				},
			},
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
				Style:     core.Style{Padding: core.All(12), CornerRadius: 12, Gap: 10},
				StyleFunc: ui.Filled(colors.Inset),
				Children:  rows,
			},
		},
	}
}

func (a *airApp) renderSettingsSystemSection(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	var row core.Node
	if desktop.IsAvailable(cx) {
		row = a.settingsToggleRow(cx, m, "switch-login",
			func() string { return locales.LaunchAtLoginLabel(cx) },
			a.loginEnabled.Get,
			func(on bool) {
				a.loginEnabled.Set(on)
				desktop.SetLaunchAtLogin(cx, on)
			},
		)
	} else if cx.Env().OS() == core.OSAndroid {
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
				Style:     core.Style{Padding: core.All(12), CornerRadius: 12, Gap: 10},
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
			core.Dynamic(func(cx *core.Scope) core.Node {
				ips := a.lanIPs.Get()
				ipText := "—"
				if len(ips) > 0 {
					ipText = strings.Join(ips, ", ")
				}
				peers := a.peers.Get()
				peerNames := make([]string, 0, len(peers))
				for _, p := range peers {
					s := p.Alias
					if rtt := formatRTT(p.RTT); rtt != "" {
						s += " (" + rtt + ")"
					}
					peerNames = append(peerNames, s)
				}
				peerText := "0"
				if len(peerNames) > 0 {
					peerText = strings.Join(peerNames, " · ")
				}
				return core.View{
					Style:     core.Style{Padding: core.All(12), CornerRadius: 12, Gap: 6},
					StyleFunc: ui.Filled(colors.Inset),
					Children: []core.Node{
						a.infoKVRow(cx, m, locales.ThisDeviceLabel(cx), a.prefs.Get().Alias),
						a.infoKVRow(cx, m, locales.LanAddressLabel(cx), ipText),
						a.infoKVRow(cx, m, locales.ConnectedPeersLabel(cx), peerText),
					},
				}
			}),
		},
	}
}

func (a *airApp) settingsToggleRow(cx *core.Scope, m uiMetrics, testID string, label func() string, checked func() bool, onChange func(bool)) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10},
		Children: []core.Node{
			core.Text{
				ContentFunc: label,
				Style:       core.Style{FontSize: m.bodySize, FlexGrow: 1, FlexShrink: core.Shrink(1)},
				StyleFunc:   ui.Colored(colors.Text),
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
				Style:     core.Style{FontSize: m.subSize, FlexShrink: core.Shrink(1)},
				StyleFunc: ui.Colored(colors.Text),
			},
		},
	}
}
