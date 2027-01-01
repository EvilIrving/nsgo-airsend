package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
	"work.onecat.airsend/locales"
)

// renderFailedTransferBanner shows a compact obsidian inline retry bar right below
// the peer pills whenever a send fails so users can retry in one tap without re-picking files.
func (a *airApp) renderFailedTransferBanner(cx *core.Scope, m uiMetrics) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		ft := a.failedTransfer.Get()
		if ft == nil {
			return nil
		}
		islandBg := core.RGB(0x111216)
		islandText := core.RGB(0xf5f5f7)
		islandAccent := core.RGB(0xff3b00)
		msg := ft.Reason
		if ft.Title != "" {
			msg = ft.Title + " · " + ft.Reason
		}
		cancelSz := core.Points(28)
		if m.touch {
			cancelSz = 44
		}
		actions := make([]core.Node, 0, 2)
		if ft.Retry != nil {
			retryFn := ft.Retry
			actions = append(actions, base.Button{
				TestID:    "btn-inline-retry",
				LabelFunc: func() string { return locales.RetryBtn(cx) },
				OnPress:   func(core.PressEvent) { retryFn() },
				Style: core.Style{
					Padding:      core.Symmetric(6, 12),
					CornerRadius: 999,
					Background:   islandAccent,
					FlexShrink:   core.NoShrink,
					Transition:   tactileTransition(cx),
				},
				StyleFunc: func() core.Style {
					return core.Style{Active: &core.Style{Transform: tactilePressTransform(cx)}}
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return locales.RetryBtn(cx) },
						MaxLines:    1,
						Style:       core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold, Color: core.RGB(0xffffff)},
					},
				},
			})
		}
		actions = append(actions, base.Button{
			TestID:    "btn-dismiss-error",
			LabelFunc: func() string { return locales.CancelBtn(cx) },
			OnPress:   func(core.PressEvent) { a.failedTransfer.Set(nil) },
			Style: core.Style{
				Width:          core.Pt(cancelSz),
				Height:         core.Pt(cancelSz),
				CornerRadius:   999,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{
						Width:          core.Pt(24),
						Height:         core.Pt(24),
						CornerRadius:   999,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Background:     core.RGBA(0xffffff, 0.14),
					},
					Children: []core.Node{ui.IconOf(lucide.X, 12, func() core.Color { return islandText })},
				},
			},
		})

		return core.View{
			TestID: "banner-transfer-error",
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          8,
				MinHeight:    core.Pt(44),
				Padding:      core.Symmetric(0, 12),
				CornerRadius: 999,
				BorderCurve:  core.BorderCurveContinuous,
				BorderWidth:  1,
				BorderColor:  islandAccent.Faded(0.55),
				Background:   islandBg,
				Transition:   expressiveTransition(cx),
			},
			Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 99, Background: islandAccent, FlexShrink: core.NoShrink}},
				core.Text{
					Content:  msg,
					MaxLines: 1,
					Style:    core.Style{FontSize: 12, FontWeight: core.FontWeightMedium, Color: islandText, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				},
				core.View{
					Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexShrink: core.NoShrink},
					Children: actions,
				},
			},
		}
	})
}

// renderOutboxSection pins pending items destined for sleeping or reconnecting trusted peers
// at the top of the stream with an instant cancel button; items auto-deliver on peer wake.
func (a *airApp) renderOutboxSection(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		items := a.outbox.Get()
		if len(items) == 0 {
			return nil
		}
		rows := make([]core.Node, 0, len(items))
		for _, it := range items {
			item := it
			subFn := func() string {
				if item.Size > 0 {
					return locales.OutboxWaitingSubSize(cx, item.TargetAlias, formatSize(item.Size))
				}
				return locales.OutboxWaitingSub(cx, item.TargetAlias)
			}
			rows = append(rows, core.View{
				TestID: "outbox-" + item.ID,
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          10,
					Padding:      core.Symmetric(10, 12),
					CornerRadius: 14,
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
					core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 99, Background: core.RGB(0xff9f0a), FlexShrink: core.NoShrink}},
					core.View{
						Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2},
						Children: []core.Node{
							core.Text{
								Content:   item.Title,
								MaxLines:  1,
								Style:     core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightSemibold},
								StyleFunc: ui.Colored(colors.Text),
							},
							core.Text{
								ContentFunc: subFn,
								MaxLines:    1,
								Style:       core.Style{FontSize: m.subSize, FontVariant: core.FontTabularNums},
								StyleFunc:   ui.Colored(func() core.Color { return core.RGB(0xff9f0a) }),
							},
						},
					},
					ui.Button{
						TestID:   "btn-cancel-outbox-" + item.ID,
						Variant:  ui.ButtonSecondary,
						Size:     ui.SizeSmall,
						TextFunc: func() string { return locales.CancelBtn(cx) },
						OnPress:  func() { a.cancelOutboxItem(item.ID) },
					},
				},
			})
		}
		return core.View{
			TestID:   "outbox-section",
			Style:    core.Style{Gap: 6},
			Children: rows,
		}
	})
}

// renderDesktopComposerBar aligns the desktop main window and tray popover with the v5 Figma
// spec: no oversized dashed hero box; instead a single unified pill combining file picking,
// quick text input, full-window drag-and-drop, and one-tap paste/send/check confirmation.
func (a *airApp) renderDesktopComposerBar(cx *core.Scope, m uiMetrics, dragOver *core.Signal[bool]) core.Node {
	colors := ui.ColorsOf(cx)
	noTarget := func() bool { return !a.hasReadyTargetTracked() }
	hasDraft := func() bool { return strings.TrimSpace(a.draftText.Get()) != "" }

	trailing := core.Dynamic(func(cx *core.Scope) core.Node {
		if hasDraft() {
			return base.Button{
				TestID:    "btn-send-text",
				LabelFunc: func() string { return locales.SendBtn(cx) },
				Disabled:  noTarget,
				OnPress: func(core.PressEvent) {
					if noTarget() {
						return
					}
					a.submitDraftText()
				},
				Style: core.Style{
					Width:          core.Pt(30),
					Height:         core.Pt(30),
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
				Children: []core.Node{ui.IconOf(lucide.ArrowUp, 15, func() core.Color { return core.RGB(0xffffff) })},
			}
		}
		if a.composerSentOK.Get() {
			return core.View{
				TestID: "btn-send-ok",
				Style: core.Style{
					Width:          core.Pt(30),
					Height:         core.Pt(30),
					CornerRadius:   999,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					FlexShrink:     core.NoShrink,
					Background:     core.RGB(0x28cd41),
					Transition:     expressiveTransition(cx),
				},
				Children: []core.Node{ui.IconOf(lucide.Check, 15, func() core.Color { return core.RGB(0xffffff) })},
			}
		}
		return base.Button{
			TestID:    "btn-send-clipboard",
			LabelFunc: func() string { return locales.PasteSend(cx) },
			Disabled:  noTarget,
			OnPress: func(core.PressEvent) {
				if noTarget() {
					return
				}
				a.manualPushClipboard()
			},
			Style: core.Style{
				Width:          core.Pt(30),
				Height:         core.Pt(30),
				CornerRadius:   10,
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
				ui.IconOf(lucide.ClipboardPaste, 14, func() core.Color {
					if noTarget() {
						return colors.Muted()
					}
					return core.RGB(0xffffff)
				}),
			},
		}
	})

	return core.View{
		TestID: "drop-hero",
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          6,
			Height:       core.Pt(42),
			Padding:      core.Symmetric(0, 6),
			CornerRadius: 14,
			BorderCurve:  core.BorderCurveContinuous,
			BorderWidth:  1,
			Transition:   tactileTransition(cx),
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
			base.Button{
				TestID:    "btn-send-files",
				LabelFunc: func() string { return locales.SendFiles(cx) },
				Disabled:  noTarget,
				OnPress: func(core.PressEvent) {
					if !noTarget() {
						a.pickAndSendFiles()
					}
				},
				Style: core.Style{
					Width:          core.Pt(28),
					Height:         core.Pt(28),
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
						Background: colors.Inset(),
						Hover:      &core.Style{Background: colors.Hover().Over(colors.Surface())},
					}
				},
				Children: []core.Node{ui.IconOf(lucide.Plus, 15, colors.Text)},
			},
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				Children: []core.Node{
					ui.Input{
						TestID:          "quick-text-input",
						Value:           a.draftText.Get,
						OnChange:        a.setDraftText,
						PlaceholderFunc: func() string { return locales.DesktopComposerPlaceholder(cx) },
						LabelFunc:       func() string { return locales.DesktopComposerPlaceholder(cx) },
						OnSubmit:        func(string) { a.submitDraftText() },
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
			},
			trailing,
		},
	}
}

// renderDesktopLiveProgress renders the sleek obsidian live transfer pill directly
// under the desktop composer bar when sending or receiving files.
func (a *airApp) renderDesktopLiveProgress(cx *core.Scope, m uiMetrics) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		pr := a.transferring.Get()
		if pr == nil {
			return nil
		}
		islandBg := core.RGB(0x111216)
		islandText := core.RGB(0xf5f5f7)
		islandAccent := core.RGB(0xff3b00)
		title := pr.Name
		if pr.Waiting {
			title = pr.Name
		} else if pr.Preparing {
			title = locales.PreparingMedia(cx)
		} else if pr.Total > 1 {
			title = fmt.Sprintf("(%d/%d) %s", pr.Index, pr.Total, pr.Name)
		}
		if sp := formatSpeed(pr.SpeedBPS); sp != "" {
			title += " · " + sp
		}
		if eta := formatETA(cx, pr.ETASec); eta != "" {
			title += " · " + eta
		}
		if pr.Queued > 0 {
			title += locales.QueuedSuffix(cx, fmt.Sprintf("%d", pr.Queued))
		}
		pct := max(0, min(100, pr.Percent))
		pctText := fmt.Sprintf("%d%%", pct)
		if pr.Preparing || pr.Waiting {
			pctText = ""
		}
		return core.View{
			TestID: "transfer-progress",
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          10,
				Height:       core.Pt(46),
				Padding:      core.Symmetric(0, 10),
				CornerRadius: 14,
				BorderCurve:  core.BorderCurveContinuous,
				Background:   islandBg,
				Transition:   expressiveTransition(cx),
			},
			Children: []core.Node{
				core.View{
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
						ui.IconOf(func() *core.SVG {
							if pr.Outgoing {
								return lucide.ArrowUp()
							}
							return lucide.ArrowDown()
						}, 14, func() core.Color { return core.RGB(0xffffff) }),
					},
				},
				core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 5},
					Children: []core.Node{
						core.View{
							Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
							Children: []core.Node{
								core.Text{
									Content:  title,
									MaxLines: 1,
									Style:    core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold, FontVariant: core.FontTabularNums, Color: islandText, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
								},
								core.Text{
									TestID:   "transfer-speed",
									Content:  pctText,
									MaxLines: 1,
									Style:    core.Style{FontSize: 11, FontWeight: core.FontWeightSemibold, FontVariant: core.FontTabularNums, Color: islandAccent, FlexShrink: core.NoShrink},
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
					OnPress:   func(core.PressEvent) { a.cancelTransfer() },
					Style: core.Style{
						Width:          core.Pt(24),
						Height:         core.Pt(24),
						CornerRadius:   999,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						FlexShrink:     core.NoShrink,
						Background:     core.RGBA(0xffffff, 0.14),
					},
					Children: []core.Node{ui.IconOf(lucide.X, 12, func() core.Color { return islandText })},
				},
			},
		}
	})
}

// renderFullTextSheet opens when the user taps a multi-line or long text row so they
// can inspect the entire payload comfortably and copy or share it.
func (a *airApp) renderFullTextSheet(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return ui.Sheet{
		TestID:       "full-text-sheet",
		Open:         func() bool { return a.fullTextItem.Get() != nil },
		OnClose:      func() { a.fullTextItem.Set(nil) },
		CloseOnSwipe: m.touch,
		LabelFunc:    func() string { return locales.FullTextTitle(cx) },
		Style: core.Style{
			MaxHeight:   core.Pct(82),
			Padding:     core.All(16),
			PaddingEnv:  core.EnvEdges{Bottom: core.EnvSafeArea},
			CornerRadii: core.Corners{TopLeft: 24, TopRight: 24},
			BorderCurve: core.BorderCurveContinuous,
			Gap:         12,
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				it := a.fullTextItem.Get()
				if it == nil {
					return core.View{}
				}
				item := *it
				return core.View{
					Style: core.Style{Gap: 12, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
					Children: []core.Node{
						core.View{
							Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
							Children: []core.Node{
								core.Text{
									Content:   formatFeedSub(cx, true, item),
									MaxLines:  1,
									Style:     core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold, FlexGrow: 1, FlexShrink: core.Shrink(1)},
									StyleFunc: ui.Colored(colors.Text),
								},
								ui.IconButton{
									TestID:    "btn-close-full-text",
									Icon:      lucide.X,
									Size:      m.iconBtnSz,
									LabelFunc: func() string { return locales.CancelBtn(cx) },
									OnPress:   func() { a.fullTextItem.Set(nil) },
								},
							},
						},
						core.Scroll{
							Style: core.Style{MaxHeight: core.Pt(320), FlexShrink: core.Shrink(1)},
							Children: []core.Node{
								core.View{
									Style:     core.Style{Padding: core.All(14), CornerRadius: 14, BorderCurve: core.BorderCurveContinuous},
									StyleFunc: ui.Filled(colors.Inset),
									Children: []core.Node{
										core.Text{
											Content:   item.Text,
											Style:     core.Style{FontSize: m.bodySize},
											StyleFunc: ui.Colored(colors.Text),
										},
									},
								},
							},
						},
						core.View{
							Style: core.Style{Direction: core.Row, Gap: 8},
							Children: []core.Node{
								ui.Button{
									TestID:   "btn-fulltext-copy",
									Variant:  ui.ButtonPrimary,
									Icon:     lucide.Copy,
									Style:    core.Style{FlexGrow: 1},
									TextFunc: func() string { return locales.CopyFullTextBtn(cx) },
									OnPress: func() {
										a.copyFeedItem(item)
										a.fullTextItem.Set(nil)
									},
								},
								ui.Button{
									TestID:   "btn-fulltext-share",
									Variant:  ui.ButtonSecondary,
									Icon:     lucide.Share,
									Style:    core.Style{FlexGrow: 1},
									TextFunc: func() string { return locales.ShareBtn(cx) },
									OnPress:  func() { a.shareFeedItem(item) },
								},
							},
						},
					},
				}
			}),
		},
	}
}

func (a *airApp) onRemoteTransferOffer(peer airpipe.PeerInfo, offer airpipe.TransferOfferPayload, reply func(accept, trust bool, reason string)) {
	if !a.autoAtomic.Load() {
		reply(false, false, "auto-receive paused")
		return
	}
	if a.canAcceptPeer(peer) {
		reply(true, true, "")
		return
	}
	a.trustMu.RLock()
	strict := a.requireTrustSnap
	a.trustMu.RUnlock()
	if strict {
		reply(false, false, "only accepting trusted devices")
		return
	}
	item := pendingTransferOffer{
		OfferID:   offer.OfferID,
		PeerHex:   peer.ID.Hex(),
		PeerAlias: peer.Alias,
		PeerPlat:  peer.Platform,
		PeerModel: peer.Model,
		Kind:      offer.Kind,
		Count:     offer.Count,
		TotalSize: offer.TotalSize,
		Preview:   offer.Preview,
		Reply:     reply,
	}
	a.cx.Post(func() {
		if a.shuttingDown.Load() {
			reply(false, false, "receiver closed")
			return
		}
		a.pendingOffers.Update(func(cur []pendingTransferOffer) []pendingTransferOffer {
			for i := range cur {
				if cur[i].OfferID == item.OfferID {
					return cur
				}
			}
			next := make([]pendingTransferOffer, len(cur)+1)
			copy(next, cur)
			next[len(cur)] = item
			return next
		})
		a.haptic(core.HapticSelection)
		a.notifyIfBackground(core.Notification{
			ID:     "offer-" + item.OfferID,
			Title:  formatIncomingOfferTitle(a.cx, item),
			Body:   formatIncomingOfferSub(item),
			Silent: false,
		})
		// Auto-dismiss unanswered offers after 62s to mirror sender offer timeout.
		offerID := item.OfferID
		a.afterRoot(62*time.Second, func() {
			a.dismissExpiredOffer(offerID)
		})
	})
}

func (a *airApp) dismissExpiredOffer(offerID string) {
	var removed *pendingTransferOffer
	a.pendingOffers.Update(func(cur []pendingTransferOffer) []pendingTransferOffer {
		out := make([]pendingTransferOffer, 0, len(cur))
		for _, it := range cur {
			if it.OfferID == offerID {
				cp := it
				removed = &cp
				continue
			}
			out = append(out, it)
		}
		return out
	})
	if removed != nil && removed.Reply != nil {
		removed.Reply(false, false, "timed out")
	}
}

func (a *airApp) acceptIncomingOffer(offerID string, alsoTrust bool) {
	var target *pendingTransferOffer
	a.pendingOffers.Update(func(cur []pendingTransferOffer) []pendingTransferOffer {
		out := make([]pendingTransferOffer, 0, len(cur))
		for _, it := range cur {
			if it.OfferID == offerID {
				cp := it
				target = &cp
				continue
			}
			out = append(out, it)
		}
		return out
	})
	if target == nil {
		return
	}
	if alsoTrust {
		a.trustPeer(target.PeerHex, target.PeerAlias)
	}
	if target.Reply != nil {
		target.Reply(true, alsoTrust, "")
	}
	a.haptic(core.HapticSuccess)
}

func (a *airApp) declineIncomingOffer(offerID string) {
	var target *pendingTransferOffer
	a.pendingOffers.Update(func(cur []pendingTransferOffer) []pendingTransferOffer {
		out := make([]pendingTransferOffer, 0, len(cur))
		for _, it := range cur {
			if it.OfferID == offerID {
				cp := it
				target = &cp
				continue
			}
			out = append(out, it)
		}
		return out
	})
	if target == nil {
		return
	}
	if target.Reply != nil {
		target.Reply(false, false, "declined")
	}
	a.haptic(core.HapticSelection)
}

func formatIncomingOfferTitle(cx *core.Scope, item pendingTransferOffer) string {
	switch item.Kind {
	case "text":
		return locales.IncomingOfferTextTitle(cx, item.PeerAlias)
	case "image":
		return locales.IncomingOfferImageTitle(cx, item.PeerAlias)
	case "photos":
		if item.Count <= 1 && item.Preview != "" {
			return locales.IncomingOfferOneFileTitle(cx, item.PeerAlias, item.Preview)
		}
		return locales.IncomingOfferPhotosTitle(cx, item.PeerAlias, fmt.Sprintf("%d", max(1, item.Count)))
	default:
		if item.Count <= 1 && item.Preview != "" {
			return locales.IncomingOfferOneFileTitle(cx, item.PeerAlias, item.Preview)
		}
		return locales.IncomingOfferFilesTitle(cx, item.PeerAlias, fmt.Sprintf("%d", max(1, item.Count)))
	}
}

func formatIncomingOfferSub(item pendingTransferOffer) string {
	parts := make([]string, 0, 2)
	if item.Kind == "text" && item.Preview != "" {
		parts = append(parts, item.Preview)
	} else if item.Count > 1 && item.Preview != "" {
		parts = append(parts, item.Preview)
	}
	if item.Kind != "text" && item.TotalSize > 0 {
		parts = append(parts, formatSize(item.TotalSize))
	}
	return strings.Join(parts, " · ")
}

// renderIncomingOffersBanner displays crisp 1-tap Accept / Trust & Accept / Decline cards
// whenever an untrusted nearby peer sends text, photos, or files.
func (a *airApp) renderIncomingOffersBanner(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		offers := a.pendingOffers.Get()
		if len(offers) == 0 {
			return nil
		}
		btnSize := ui.SizeSmall
		if m.touch {
			btnSize = ui.SizeDefault
		}
		cards := make([]core.Node, 0, len(offers))
		for _, of := range offers {
			item := of
			sub := formatIncomingOfferSub(item)
			infoChildren := []core.Node{
				core.Text{
					ContentFunc: func() string { return formatIncomingOfferTitle(cx, item) },
					MaxLines:    1,
					Style:       core.Style{FontSize: m.bodySize, FontWeight: core.FontWeightSemibold},
					StyleFunc:   ui.Colored(colors.Text),
				},
			}
			if sub != "" {
				infoChildren = append(infoChildren, core.Text{
					Content:   sub,
					MaxLines:  2,
					Style:     core.Style{FontSize: m.subSize},
					StyleFunc: ui.Colored(colors.Muted),
				})
			}
			cards = append(cards, core.View{
				TestID: "banner-offer-" + item.OfferID,
				Style: core.Style{
					Gap:          10,
					Padding:      core.Symmetric(10, 12),
					CornerRadius: 14,
					BorderCurve:  core.BorderCurveContinuous,
					BorderWidth:  1,
					Transition:   expressiveTransition(cx),
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  colors.Surface(),
						BorderColor: colors.Accent(),
						Shadows:     ui.FinOf(cx).Raised().Shadows,
					}
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							ui.IconOf(peerIcon(airpipe.PeerInfo{Alias: item.PeerAlias, Platform: item.PeerPlat, Model: item.PeerModel}), 18, colors.Accent),
							core.View{
								Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2},
								Children: infoChildren,
							},
						},
					},
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							ui.Button{
								TestID:   "btn-accept-offer-" + item.OfferID,
								Variant:  ui.ButtonPrimary,
								Size:     btnSize,
								TextFunc: func() string { return locales.AcceptOfferBtn(cx) },
								OnPress:  func() { a.acceptIncomingOffer(item.OfferID, false) },
							},
							ui.Button{
								TestID:   "btn-trust-offer-" + item.OfferID,
								Variant:  ui.ButtonSecondary,
								Size:     btnSize,
								TextFunc: func() string { return locales.AcceptAndTrustBtn(cx) },
								OnPress:  func() { a.acceptIncomingOffer(item.OfferID, true) },
							},
							core.View{Style: core.Style{FlexGrow: 1}},
							ui.Button{
								TestID:   "btn-decline-offer-" + item.OfferID,
								Variant:  ui.ButtonGhost,
								Size:     btnSize,
								TextFunc: func() string { return locales.DeclineOfferBtn(cx) },
								OnPress:  func() { a.declineIncomingOffer(item.OfferID) },
							},
						},
					},
				},
			})
		}
		return core.View{
			TestID:   "incoming-offers-section",
			Style:    core.Style{Gap: 8},
			Children: cards,
		}
	})
}

// renderUndoBanner shows a slim floating pill (34pt tall) right above the bottom dock
// when a feed row is swiped/removed or cleared, replacing oversized top toast banners.
func (a *airApp) renderUndoBanner(cx *core.Scope, m uiMetrics) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		st := a.undoBanner.Get()
		if st == nil {
			return nil
		}
		undoFn := st.Undo
		return core.View{
			TestID: "banner-undo-feed",
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{
						Direction:    core.Row,
						AlignItems:   core.AlignCenter,
						Gap:          12,
						Height:       core.Pt(34),
						Padding:      core.Symmetric(0, 14),
						CornerRadius: 999,
						Background:   core.RGB(0x111216),
						Transition:   tactileTransition(cx),
						Shadows: []core.BoxShadow{
							{Offset: core.Point{Y: 4}, Blur: 14, Color: core.RGBA(0x111216, 0.20)},
						},
					},
					Children: []core.Node{
						core.Text{
							Content:  st.Message,
							MaxLines: 1,
							Style:    core.Style{FontSize: 12, FontWeight: core.FontWeightMedium, Color: core.RGB(0xf5f5f7)},
						},
						base.Button{
							TestID:    "btn-undo-feed",
							LabelFunc: func() string { return locales.UndoBtn(cx) },
							OnPress: func(core.PressEvent) {
								a.undoBannerGen.Add(1)
								a.undoBanner.Set(nil)
								if undoFn != nil {
									undoFn()
								}
							},
							Style: core.Style{
								Padding: core.Symmetric(4, 4),
							},
							Children: []core.Node{
								core.Text{
									ContentFunc: func() string { return locales.UndoBtn(cx) },
									MaxLines:    1,
									Style:       core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold, Color: core.RGB(0xff5a26)},
								},
							},
						},
					},
				},
			},
		}
	})
}
