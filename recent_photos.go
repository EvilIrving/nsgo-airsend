package main

import (
	"io"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
	"work.onecat.airsend/locales"
)

type recentPhotoItem struct {
	ID        string
	ThumbPath string
	Path      string // direct local path when already on disk (tests or Android cache)
	URI       string // Android MediaStore content:// URI
	Name      string
}

func (a *airApp) refreshRecentPhotos() {
	if a.offline || !isMobileSurface(a.cx) {
		return
	}
	if a.cx.Env().OS() == core.OSAndroid && a.cx.HasHost() {
		a.cx.CallHost("media.recent", map[string]any{"limit": 10}, func(resp any, err error) {
			if err != nil || a.shuttingDown.Load() {
				return
			}
			m, ok := resp.(map[string]any)
			if !ok {
				return
			}
			rawItems, ok := m["items"].([]any)
			if !ok || len(rawItems) == 0 {
				return
			}
			items := make([]recentPhotoItem, 0, len(rawItems))
			for _, raw := range rawItems {
				im, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				id, _ := im["id"].(string)
				thumb, _ := im["thumbPath"].(string)
				uri, _ := im["uri"].(string)
				name, _ := im["name"].(string)
				if id != "" && thumb != "" {
					items = append(items, recentPhotoItem{ID: id, ThumbPath: thumb, URI: uri, Name: name})
				}
			}
			if len(items) > 0 {
				a.recentPhotos.Set(items)
			}
		})
		return
	}
	cacheDir := filepath.Join(a.thumbCacheDir(), "recent")
	go func() {
		items := loadRecentPhotosPlatform(cacheDir, 10)
		if len(items) == 0 {
			return
		}
		a.cx.Post(func() {
			if !a.shuttingDown.Load() {
				a.recentPhotos.Set(items)
			}
		})
	}()
}

func (a *airApp) markRecentPhotoSent(id string) {
	if id == "" {
		return
	}
	a.sentRecentIDs.Update(func(m map[string]bool) map[string]bool {
		next := make(map[string]bool, len(m)+1)
		maps.Copy(next, m)
		next[id] = true
		return next
	})
	a.cx.AfterFunc(3*time.Second, func() {
		if a.shuttingDown.Load() {
			return
		}
		a.sentRecentIDs.Update(func(m map[string]bool) map[string]bool {
			if !m[id] {
				return m
			}
			next := maps.Clone(m)
			delete(next, id)
			return next
		})
	})
}

func (a *airApp) sendRecentPhoto(it recentPhotoItem) {
	if a.sentRecentIDs.GetUntracked()[it.ID] {
		return
	}
	if _, _, ok := a.requireReadyTarget(true); !ok {
		return
	}
	a.haptic(core.HapticSelection)
	a.markRecentPhotoSent(it.ID)
	if it.Path != "" {
		a.sendLocalPaths([]string{it.Path}, false, false)
		return
	}
	if it.URI != "" && a.cx.Env().OS() == core.OSAndroid && a.cx.HasHost() {
		a.transferring.Set(&activeProgress{Preparing: true, Outgoing: true})
		a.cx.CallHost("media.export_uri", map[string]any{"uri": it.URI, "name": it.Name}, func(resp any, err error) {
			if err != nil {
				a.transferring.Set(nil)
				a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.ErrFailed(a.cx)})
				return
			}
			m, _ := resp.(map[string]any)
			p, _ := m["path"].(string)
			name, _ := m["name"].(string)
			if p == "" {
				a.transferring.Set(nil)
				a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.ErrFailed(a.cx)})
				return
			}
			st, serr := os.Stat(p)
			if serr != nil || st.Size() <= 0 {
				a.transferring.Set(nil)
				_ = os.Remove(p)
				return
			}
			if name == "" {
				name = filepath.Base(p)
			}
			out := []airpipe.OutgoingFile{{
				Name:    name,
				Size:    st.Size(),
				ModUnix: st.ModTime().Unix(),
				MIME:    airpipe.GuessMIME(name),
				Open:    func() (io.ReadCloser, error) { return os.Open(p) },
			}}
			a.sendOutgoingFilesWithPaths(out, []string{p}, func() { _ = os.Remove(p) })
		})
		return
	}
	if it.ID == "" {
		return
	}
	a.transferring.Set(&activeProgress{Preparing: true, Outgoing: true})
	go func() {
		exported := exportRecentPhotoByID(it.ID, a.tempDir)
		a.cx.Post(func() {
			if len(exported) == 0 {
				a.transferring.Set(nil)
				a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.ErrFailed(a.cx)})
				return
			}
			var out []airpipe.OutgoingFile
			var paths []string
			var cleanups []func()
			for _, f := range exported {
				fp := f.Path
				paths = append(paths, fp)
				if f.Cleanup != nil {
					cleanups = append(cleanups, f.Cleanup)
				}
				out = append(out, airpipe.OutgoingFile{
					Name:    f.Name,
					Size:    f.Size,
					ModUnix: f.ModUnix,
					MIME:    f.MIME,
					GroupID: f.GroupID,
					SubRole: f.SubRole,
					Open: func() (io.ReadCloser, error) {
						return os.Open(fp)
					},
				})
			}
			a.sendOutgoingFilesWithPaths(out, paths, func() {
				for _, fn := range cleanups {
					fn()
				}
			})
		})
	}()
}

func (a *airApp) renderRecentPhotosStrip(cx *core.Scope, m uiMetrics) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		items := a.recentPhotos.Get()
		if len(items) == 0 {
			return nil
		}
		sentMap := a.sentRecentIDs.Get()
		tiles := make([]core.Node, 0, len(items))
		for _, it := range items {
			photo := it
			if photo.ThumbPath == "" {
				continue
			}
			sent := sentMap[photo.ID]
			tileChildren := []core.Node{
				core.Image{
					Source:     core.Src(photo.ThumbPath),
					ResizeMode: core.Cover,
					Style:      core.Style{Width: core.Pt(64), Height: core.Pt(64), CornerRadius: 10, BorderCurve: core.BorderCurveContinuous},
				},
			}
			if sent {
				tileChildren = append(tileChildren, core.View{
					TestID: "recent-photo-sent-" + photo.ID,
					Style: core.Style{
						Position:       core.Absolute,
						Top:            core.Pt(0),
						Left:           core.Pt(0),
						Width:          core.Pt(64),
						Height:         core.Pt(64),
						CornerRadius:   10,
						BorderCurve:    core.BorderCurveContinuous,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Background:     core.RGBA(0x000000, 0.45),
					},
					Children: []core.Node{
						core.View{
							Style: core.Style{
								Width:          core.Pt(24),
								Height:         core.Pt(24),
								CornerRadius:   99,
								AlignItems:     core.AlignCenter,
								JustifyContent: core.JustifyCenter,
								Background:     core.RGB(0x28cd41),
							},
							Children: []core.Node{ui.IconOf(lucide.Check, 14, func() core.Color { return core.RGB(0xffffff) })},
						},
					},
				})
			}
			tiles = append(tiles, core.View{
				TestID:  "recent-photo-" + photo.ID,
				NoFocus: true,
				Style: core.Style{
					Width:        core.Pt(64),
					Height:       core.Pt(64),
					CornerRadius: 10,
					BorderCurve:  core.BorderCurveContinuous,
					FlexShrink:   core.NoShrink,
					Cursor:       core.CursorPointer,
					Transition:   tactileTransition(cx),
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Hover:  &core.Style{Shadows: ui.FinOf(cx).Raised().Shadows},
						Active: &core.Style{Transform: tactilePressTransform(cx)},
					}
				},
				OnPress: func(core.PressEvent) {
					a.sendRecentPhoto(photo)
				},
				Children: tileChildren,
			})
		}
		if len(tiles) == 0 {
			return nil
		}
		return core.View{
			TestID: "recent-photos-strip",
			Style:  core.Style{Gap: 6},
			Children: []core.Node{
				core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
					Children: []core.Node{
						core.Text{
							ContentFunc: func() string { return locales.RecentPhotosTitle(cx) },
							MaxLines:    1,
							Style:       core.Style{FontSize: m.subSize, FontWeight: core.FontWeightSemibold, FlexGrow: 1},
							StyleFunc:   ui.Colored(colors.Text),
						},
						core.Text{
							ContentFunc: func() string { return locales.RecentPhotosHint(cx) },
							MaxLines:    1,
							Style:       core.Style{FontSize: m.subSize - 1},
							StyleFunc:   ui.Colored(colors.Muted),
						},
					},
				},
				core.Scroll{
					Horizontal:    true,
					HideIndicator: true,
					Children: []core.Node{
						core.View{
							Style:    core.Style{Direction: core.Row, Gap: 8},
							Children: tiles,
						},
					},
				},
			},
		}
	})
}
