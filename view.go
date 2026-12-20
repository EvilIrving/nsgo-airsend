package main

import (
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/drop"
	"work.onecat.airsend/locales"
)

func (a *airApp) renderSurface(cx *core.Scope, compactPanel bool) core.Node {
	colors := ui.ColorsOf(cx)
	dragOver := core.NewSignal(cx, false)

	pad := core.Points(16)
	if compactPanel {
		pad = core.Points(12)
	}

	return core.View{
		TestID: "airsend-root",
		Style: core.Style{
			FlexGrow:   1,
			Padding:    core.All(pad),
			PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea, Bottom: core.EnvKeyboard},
			Gap:        12,
		},
		StyleFunc:       ui.Filled(colors.Background),
		OnFileDragEnter: func() { dragOver.Set(true) },
		OnFileDragLeave: func() { dragOver.Set(false) },
		OnFileDrop: func(uris []string) {
			dragOver.Set(false)
			a.dropURIsAndSend(uris)
		},
		Children: []core.Node{
			a.renderTopPeersBar(cx),
			a.renderQRCard(cx),
			a.renderDropHero(cx, dragOver),
			a.renderQuickComposer(cx),
			a.renderRecentFeed(cx),
			a.renderFooterToggles(cx),
			ui.Toasts{Toaster: a.toaster, Placement: ui.ToastBottom},
		},
	}
}

func (a *airApp) renderTopPeersBar(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
		Children: []core.Node{
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						list := a.peers.Get()
						if len(list) == 0 {
							return core.View{
								Style:     core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(6, 10), CornerRadius: 999},
								StyleFunc: ui.Filled(colors.Surface),
								Children: []core.Node{
									core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 99, Background: core.RGB(0xff9f0a)}},
									core.Text{
										ContentFunc: func() string { return locales.SearchingPeers(cx) },
										MaxLines:    1,
										Style:       core.Style{FontSize: 13, FlexShrink: core.Shrink(1)},
										StyleFunc:   ui.Colored(colors.Muted),
									},
								},
							}
						}
						selected := a.selectedFP.Get()
						chips := make([]core.Node, 0, len(list))
						for _, d := range list {
							peer := d
							isSel := strings.EqualFold(peer.Fingerprint, selected) || len(list) == 1
							chips = append(chips, base.Button{
								Label:   peer.Alias,
								TestID:  "peer-" + peer.Fingerprint,
								OnPress: func(core.PressEvent) { a.selectedFP.Set(peer.Fingerprint) },
								Style: core.Style{
									Direction:    core.Row,
									AlignItems:   core.AlignCenter,
									Gap:          6,
									Padding:      core.Symmetric(6, 12),
									CornerRadius: 999,
									BorderWidth:  1,
								},
								StyleFunc: func() core.Style {
									if isSel {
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
										Content:   peer.Alias,
										MaxLines:  1,
										Style:     core.Style{FontSize: 13, FontWeight: core.FontWeightSemibold},
										StyleFunc: ui.Colored(colors.Text),
									},
								},
							})
						}
						return core.Scroll{
							Horizontal: true,
							Children: []core.Node{
								core.View{Style: core.Style{Direction: core.Row, Gap: 6}, Children: chips},
							},
						}
					}),
				},
			},
			ui.Button{
				TestID:  "toggle-qr",
				Variant: ui.ButtonSecondary,
				Size:    ui.SizeSmall,
				Icon:    lucide.QrCode,
				TextFunc: func() string {
					if a.showQR.Get() {
						return locales.HideQrBtn(cx)
					}
					return locales.QrBtn(cx)
				},
				OnPress: func() {
					a.qrManuallySet.Set(true)
					a.showQR.Set(!a.showQR.Get())
				},
			},
		},
	}
}

func (a *airApp) renderQRCard(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Show{
		When: a.showQR.Get,
		Then: func(cx *core.Scope) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				webURL := a.webCompanionURL()
				png := qrPNG(webURL)
				var imgNode core.Node
				if len(png) > 0 {
					imgNode = core.Image{
						Source: core.ImageSource{Data: png},
						Style:  core.Style{Width: core.Pt(104), Height: core.Pt(104), CornerRadius: 10},
					}
				}
				return core.View{
					TestID: "qr-card",
					Style: core.Style{
						Direction:    core.Row,
						AlignItems:   core.AlignCenter,
						Gap:          12,
						Padding:      core.All(12),
						CornerRadius: 16,
						BorderWidth:  1,
					},
					StyleFunc: func() core.Style {
						return core.Style{Background: colors.Surface(), BorderColor: colors.Border()}
					},
					Children: []core.Node{
						imgNode,
						core.View{
							Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 6},
							Children: []core.Node{
								core.Text{
									Content:   webURL,
									MaxLines:  1,
									Style:     core.Style{FontSize: 14, FontWeight: core.FontWeightSemibold},
									StyleFunc: ui.Colored(colors.Text),
								},
								core.Text{
									ContentFunc: func() string { return locales.QrScanHint(cx) },
									MaxLines:    1,
									Style:       core.Style{FontSize: 12},
									StyleFunc:   ui.Colored(colors.Muted),
								},
								core.View{Style: core.Style{Direction: core.Row, Gap: 6}, Children: []core.Node{
									ui.Button{
										Variant:  ui.ButtonSecondary,
										Size:     ui.SizeSmall,
										Icon:     lucide.Copy,
										TextFunc: func() string { return locales.CopyBtn(cx) },
										OnPress: func() {
											cx.SetClipboard(webURL)
											a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.CopiedToast(cx), Description: webURL})
										},
									},
								}},
							},
						},
					},
				}
			})
		},
	}
}

func (a *airApp) renderDropHero(cx *core.Scope, dragOver *core.Signal[bool]) core.Node {
	colors := ui.ColorsOf(cx)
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
			ui.IconOf(lucide.Upload, 26, colors.Accent),
			core.Text{
				ContentFunc: func() string {
					pct := a.busyPercent.Get()
					if pct >= 0 {
						return locales.SendingProgress(cx, fmt.Sprintf("%d", pct))
					}
					return locales.DropHereTitle(cx)
				},
				Style:     core.Style{FontSize: 15, FontWeight: core.FontWeightSemibold, TextAlign: core.TextAlignCenter},
				StyleFunc: ui.Colored(colors.Text),
			},
			core.Text{
				ContentFunc: func() string {
					list := a.peers.Get()
					if len(list) == 0 {
						return locales.WaitingPeerSub(cx)
					}
					sel := a.selectedFP.Get()
					target := list[0]
					for _, p := range list {
						if strings.EqualFold(p.Fingerprint, sel) {
							target = p
							break
						}
					}
					return locales.DropHereSub(cx, target.Alias)
				},
				MaxLines:  1,
				Style:     core.Style{FontSize: 12, TextAlign: core.TextAlignCenter},
				StyleFunc: ui.Colored(colors.Muted),
			},
			core.View{
				Style: core.Style{Direction: core.Row, Gap: 8, Margin: core.Edges{Top: 4}},
				Children: []core.Node{
					ui.Button{
						TestID:   "btn-send-files",
						Variant:  ui.ButtonPrimary,
						Icon:     lucide.Plus,
						TextFunc: func() string { return locales.SendFiles(cx) },
						OnPress:  a.pickAndSendFiles,
					},
					ui.Button{
						TestID:   "btn-send-clipboard",
						Variant:  ui.ButtonSecondary,
						Icon:     lucide.Clipboard,
						TextFunc: func() string { return locales.SendClipboard(cx) },
						OnPress:  a.sendClipboardNow,
					},
				},
			},
		},
	}
}

func (a *airApp) renderQuickComposer(cx *core.Scope) core.Node {
	return core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
		Children: []core.Node{
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				Children: []core.Node{
					ui.Input{
						TestID:          "quick-text-input",
						Value:           a.draftText.Get,
						OnChange:        a.draftText.Set,
						PlaceholderFunc: func() string { return locales.QuickTextPlaceholder(cx) },
						LabelFunc:       func() string { return locales.QuickTextPlaceholder(cx) },
						OnSubmit:        func(string) { a.submitDraftText() },
					},
				},
			},
			ui.Button{
				TestID:   "btn-send-text",
				Variant:  ui.ButtonPrimary,
				Icon:     lucide.Send,
				TextFunc: func() string { return locales.SendBtn(cx) },
				Disabled: func() bool { return strings.TrimSpace(a.draftText.Get()) == "" },
				OnPress:  a.submitDraftText,
			},
		},
	}
}

func (a *airApp) renderRecentFeed(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Gap: 6},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return locales.RecentTitle(cx) },
				Style:       core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold},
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
								ContentFunc: func() string { return locales.RecentEmpty(cx) },
								MaxLines:    2,
								Style:       core.Style{FontSize: 12, TextAlign: core.TextAlignCenter},
								StyleFunc:   ui.Colored(colors.Muted),
							},
						},
					}
				}
				rows := make([]core.Node, 0, len(items))
				for _, it := range items {
					item := it
					rows = append(rows, a.renderFeedRow(cx, item))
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

func (a *airApp) renderFeedRow(cx *core.Scope, item feedItem) core.Node {
	colors := ui.ColorsOf(cx)
	iconFn := lucide.File
	if item.Kind == "text" {
		iconFn = lucide.ClipboardCheck
	}
	sub := item.PeerAlias
	if item.Kind == "file" && item.Size > 0 {
		sub = item.PeerAlias + " · " + formatSize(item.Size)
	}

	var actionNode core.Node
	if item.Kind == "text" {
		actionNode = ui.Button{
			Variant:  ui.ButtonSecondary,
			Size:     ui.SizeSmall,
			TextFunc: func() string { return locales.CopyBtn(cx) },
			OnPress: func() {
				cx.SetClipboard(item.Text)
				a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.CopiedToast(cx)})
			},
		}
	} else if item.Path != "" {
		actionNode = ui.Button{
			Variant: ui.ButtonSecondary,
			Size:    ui.SizeSmall,
			TextFunc: func() string {
				if desktop.IsAvailable(cx) {
					return locales.RevealBtn(cx)
				}
				return locales.OpenBtn(cx)
			},
			OnPress: func() {
				if desktop.IsAvailable(cx) {
					desktop.RevealFile(cx, item.Path, nil)
				} else {
					cx.OpenFile(core.SharedFile{Path: item.Path}, nil)
				}
			},
		}
	}

	var dragProps core.DesktopViewProps
	if item.Kind == "file" && item.Path != "" {
		p := item.Path
		dragProps.DragFiles = func() []string { return []string{p} }
	}

	return core.View{
		TestID:  "feed-" + item.ID,
		Desktop: dragProps,
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          10,
			Padding:      core.Symmetric(8, 10),
			CornerRadius: 12,
			BorderWidth:  1,
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: colors.Surface(), BorderColor: colors.Border()}
		},
		Children: []core.Node{
			ui.IconOf(iconFn, 18, colors.Accent),
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2},
				Children: []core.Node{
					core.Text{
						Content:   item.Title,
						MaxLines:  1,
						Style:     core.Style{FontSize: 13, FontWeight: core.FontWeightMedium},
						StyleFunc: ui.Colored(colors.Text),
					},
					core.Text{
						Content:   sub,
						MaxLines:  1,
						Style:     core.Style{FontSize: 11},
						StyleFunc: ui.Colored(colors.Muted),
					},
				},
			},
			actionNode,
		},
	}
}

func (a *airApp) renderFooterToggles(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	children := []core.Node{
		core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
			Children: []core.Node{
				ui.Switch{
					TestID:    "switch-auto-accept",
					Checked:   func() bool { return a.prefs.Get().AutoAccept },
					LabelFunc: func() string { return locales.AutoAcceptLabel(cx) },
					OnChange: func(on bool) {
						a.prefs.Update(func(p prefs) prefs { p.AutoAccept = on; return p })
					},
				},
				core.Text{
					ContentFunc: func() string { return locales.AutoAcceptLabel(cx) },
					Style:       core.Style{FontSize: 12},
					StyleFunc:   ui.Colored(colors.Muted),
				},
			},
		},
	}

	if desktop.IsAvailable(cx) {
		children = append(children, core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
			Children: []core.Node{
				ui.Switch{
					TestID:    "switch-login",
					Checked:   a.loginEnabled.Get,
					LabelFunc: func() string { return locales.LaunchAtLoginLabel(cx) },
					OnChange: func(on bool) {
						a.loginEnabled.Set(on)
						desktop.SetLaunchAtLogin(cx, on)
					},
				},
				core.Text{
					ContentFunc: func() string { return locales.LaunchAtLoginLabel(cx) },
					Style:       core.Style{FontSize: 12},
					StyleFunc:   ui.Colored(colors.Muted),
				},
			},
		})
	}

	children = append(children,
		core.View{Style: core.Style{FlexGrow: 1}},
		ui.Button{
			TestID:   "btn-open-folder",
			Variant:  ui.ButtonGhost,
			Size:     ui.SizeSmall,
			Icon:     lucide.FolderOpen,
			TextFunc: func() string { return locales.OpenFolderBtn(cx) },
			OnPress:  a.openReceiveFolder,
		},
	)

	return core.View{
		Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12},
		Children: children,
	}
}

func useDeviceGlyph(d drop.Device) func() *core.SVG {
	switch d.DeviceType {
	case drop.DeviceMobile:
		return lucide.Smartphone
	case drop.DeviceWeb:
		return lucide.Globe
	default:
		return lucide.Laptop
	}
}
