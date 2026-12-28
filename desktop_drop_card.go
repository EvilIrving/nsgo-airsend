package main

import (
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

type dropCardState struct {
	Title     string
	Meta      string
	Kind      string // "image", "video", "file", "batch"
	ThumbPath string
	Paths     []string
	OpenPath  string
}

func (a *airApp) showDesktopDropCard(card dropCardState) {
	if a.offline || !desktop.IsAvailable(a.cx) || a.shuttingDown.Load() {
		return
	}
	if len(card.Paths) == 0 && card.OpenPath == "" {
		return
	}
	// Do not interrupt when the user is already actively looking at AirSend.
	if core.Untracked(a.cx, a.cx.Env().Lifecycle) == core.LifecycleActive {
		return
	}
	a.dropCard.Set(&card)
	a.ensureDesktopDropPanel()
	if a.dropPanel != nil {
		a.dropPanel.Show()
	}
	a.scheduleDropCardHide(5 * time.Second)
}

func (a *airApp) ensureDesktopDropPanel() {
	if a.dropPanel != nil || !desktop.IsAvailable(a.cx) {
		return
	}
	a.dropPanel = desktop.OpenPanel(a.cx, desktop.PanelOptions{
		Key:         "airsend-drop-card",
		Width:       356,
		Height:      132,
		FitContent:  true,
		Transparent: true,
		NoActivate:  true,
		Dock:        core.PanelDock{Edge: core.PlaceTop, Margin: 14},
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
		a.hideDesktopDropCard()
	})
}

func (a *airApp) hideDesktopDropCard() {
	a.dropCardGen.Add(1)
	a.dropCardHovered.Store(false)
	a.dropCard.Set(nil)
	if a.dropPanel != nil {
		a.dropPanel.Hide()
	}
}

func (a *airApp) renderDesktopDropCard(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		card := a.dropCard.Get()
		if card == nil {
			return core.View{}
		}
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
					Style:      core.Style{Width: core.Pt(42), Height: core.Pt(42), CornerRadius: 10, FlexShrink: core.NoShrink},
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
			}
			leading = core.View{
				Style: core.Style{
					Width:          core.Pt(42),
					Height:         core.Pt(42),
					CornerRadius:   10,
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

		subParts := []string{card.Meta, locales.DropCardDragHint(cx)}
		subText := strings.Join(slices.DeleteFunc(subParts, func(s string) bool { return strings.TrimSpace(s) == "" }), " · ")

		return core.View{
			TestID: "desktop-drop-card",
			Desktop: core.DesktopViewProps{
				DragFiles: func() []string { return dragPaths },
				OnDragFilesEnd: func(core.DragOperation) {
					a.scheduleDropCardHide(1500 * time.Millisecond)
				},
			},
			OnMouseEnter: func(core.MouseEvent) {
				a.dropCardHovered.Store(true)
			},
			OnMouseLeave: func(core.MouseEvent) {
				a.dropCardHovered.Store(false)
				a.scheduleDropCardHide(2500 * time.Millisecond)
			},
			Style: core.Style{
				Width:        core.Pt(348),
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          10,
				Padding:      core.Symmetric(10, 12),
				CornerRadius: 16,
				BorderWidth:  1,
			},
			StyleFunc: func() core.Style {
				return core.Style{
					Background:  colors.Surface(),
					BorderColor: colors.Border(),
				}
			},
			Children: []core.Node{
				leading,
				core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2, Cursor: core.CursorPointer},
					OnPress: func(core.PressEvent) {
						a.openLocalFileOrDir(openTarget)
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
							Style:     core.Style{FontSize: 11},
							StyleFunc: ui.Colored(colors.Muted),
						},
					},
				},
				core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexShrink: core.NoShrink},
					Children: []core.Node{
						ui.IconButton{
							TestID:    "drop-card-reveal",
							Icon:      lucide.FolderOpen,
							Size:      28,
							LabelFunc: func() string { return locales.RevealBtn(cx) },
							OnPress: func() {
								desktop.RevealFile(cx, openTarget, nil)
								a.hideDesktopDropCard()
							},
						},
						ui.IconButton{
							TestID:    "drop-card-close",
							Icon:      lucide.X,
							Size:      26,
							LabelFunc: func() string { return locales.CancelBtn(cx) },
							OnPress:   a.hideDesktopDropCard,
						},
					},
				},
			},
		}
	})
}
