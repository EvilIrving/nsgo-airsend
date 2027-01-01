package main

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

func (a *airApp) markRecentReceivedMedia(names ...string) {
	if len(names) == 0 {
		return
	}
	now := time.Now()
	a.recentReceivedMu.Lock()
	if a.recentReceivedNames == nil {
		a.recentReceivedNames = make(map[string]time.Time)
	}
	for _, raw := range names {
		n := strings.ToLower(strings.TrimSpace(filepath.Base(raw)))
		if n != "" {
			a.recentReceivedNames[n] = now
		}
	}
	for k, ts := range a.recentReceivedNames {
		if now.Sub(ts) > 10*time.Minute {
			delete(a.recentReceivedNames, k)
		}
	}
	a.recentReceivedMu.Unlock()
}

func (a *airApp) isRecentlyReceivedMedia(name string) bool {
	n := strings.ToLower(strings.TrimSpace(filepath.Base(name)))
	if n == "" {
		return false
	}
	a.recentReceivedMu.Lock()
	ts, ok := a.recentReceivedNames[n]
	a.recentReceivedMu.Unlock()
	return ok && time.Since(ts) <= 10*time.Minute
}

func (a *airApp) filterRecentPhotos(items []recentPhotoItem) []recentPhotoItem {
	if len(items) == 0 {
		return items
	}
	out := make([]recentPhotoItem, 0, len(items))
	for _, it := range items {
		if it.Name != "" && a.isRecentlyReceivedMedia(it.Name) {
			continue
		}
		out = append(out, it)
	}
	return out
}

func (a *airApp) refreshRecentPhotos() {
	if a.offline || !isMobileSurface(a.cx) {
		return
	}
	if a.cx.Env().OS() == core.OSAndroid && a.cx.HasHost() {
		a.cx.CallHost("media.recent", map[string]any{"limit": 12}, func(resp any, err error) {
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
			items = a.filterRecentPhotos(items)
			if len(items) > 0 {
				a.recentPhotos.Set(items)
			}
		})
		return
	}
	cacheDir := filepath.Join(a.thumbCacheDir(), "recent")
	go func() {
		items := a.filterRecentPhotos(loadRecentPhotosPlatform(cacheDir, 12))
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
	a.afterRoot(3*time.Second, func() {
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

// toggleRecentPhotoSelection toggles a photo in the bottom filmstrip selection list.
// Requiring an explicit tap on the composer send CTA prevents accidental tap-to-send
// while scrolling the horizontal strip and unlocks multi-photo batch sending.
func (a *airApp) toggleRecentPhotoSelection(id string) {
	if id == "" {
		return
	}
	a.haptic(core.HapticSelection)
	a.selectedRecentIDs.Update(func(cur []string) []string {
		if idx := slices.Index(cur, id); idx >= 0 {
			next := slices.Clone(cur)
			return slices.Delete(next, idx, idx+1)
		}
		next := make([]string, len(cur)+1)
		copy(next, cur)
		next[len(cur)] = id
		return next
	})
}

func (a *airApp) clearRecentPhotoSelection() {
	if len(a.selectedRecentIDs.GetUntracked()) > 0 {
		a.selectedRecentIDs.Set(nil)
	}
}

func (a *airApp) sendSelectedRecentPhotos() {
	selIDs := slices.Clone(a.selectedRecentIDs.GetUntracked())
	if len(selIDs) == 0 {
		return
	}
	all := a.recentPhotos.GetUntracked()
	byID := make(map[string]recentPhotoItem, len(all))
	for _, it := range all {
		byID[it.ID] = it
	}
	chosen := make([]recentPhotoItem, 0, len(selIDs))
	for _, id := range selIDs {
		if it, ok := byID[id]; ok {
			chosen = append(chosen, it)
		}
	}
	if len(chosen) == 0 {
		a.selectedRecentIDs.Set(nil)
		return
	}
	a.selectedRecentIDs.Set(nil)

	// Fast path: if all selected items already have direct local paths (tests or cached files), batch them together.
	var directPaths []string
	allDirect := true
	for _, it := range chosen {
		if it.Path == "" {
			allDirect = false
			break
		}
		directPaths = append(directPaths, it.Path)
	}
	if allDirect && len(directPaths) > 0 {
		if _, _, ok := a.requireReadyTarget(true); !ok {
			return
		}
		for _, it := range chosen {
			a.markRecentPhotoSent(it.ID)
		}
		a.flashComposerSent()
		a.sendLocalPaths(directPaths, false, false)
		return
	}
	for _, it := range chosen {
		a.sendRecentPhoto(it)
	}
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
		selList := a.selectedRecentIDs.Get()
		tiles := make([]core.Node, 0, len(items))
		for _, it := range items {
			photo := it
			if photo.ThumbPath == "" {
				continue
			}
			sent := sentMap[photo.ID]
			selIdx := slices.Index(selList, photo.ID)
			selected := selIdx >= 0
			tileChildren := []core.Node{
				core.Image{
					Source:     core.Src(photo.ThumbPath),
					ResizeMode: core.Cover,
					Style:      core.Style{Width: core.Pt(54), Height: core.Pt(54), CornerRadius: 14, BorderCurve: core.BorderCurveContinuous},
				},
			}
			if selected {
				tileChildren = append(tileChildren, core.View{
					TestID: "recent-photo-selected-" + photo.ID,
					Style: core.Style{
						Position:       core.Absolute,
						Top:            core.Pt(4),
						Right:          core.Pt(4),
						Width:          core.Pt(20),
						Height:         core.Pt(20),
						CornerRadius:   999,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Background:     colors.Accent(),
						Transition:     tactileTransition(cx),
					},
					Children: []core.Node{
						core.Text{
							Content: fmt.Sprintf("%d", selIdx+1),
							Style: core.Style{
								FontSize:    11,
								FontWeight:  core.FontWeightBold,
								FontVariant: core.FontTabularNums,
								Color:       core.RGB(0xffffff),
							},
						},
					},
				})
			} else if sent {
				tileChildren = append(tileChildren, core.View{
					TestID: "recent-photo-sent-" + photo.ID,
					Style: core.Style{
						Position:       core.Absolute,
						Top:            core.Pt(0),
						Left:           core.Pt(0),
						Width:          core.Pt(54),
						Height:         core.Pt(54),
						CornerRadius:   14,
						BorderCurve:    core.BorderCurveContinuous,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Background:     core.RGBA(0x000000, 0.34),
						Transition:     expressiveTransition(cx),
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
			borderW := core.Points(0)
			if selected {
				borderW = 2
			}
			tiles = append(tiles, core.View{
				TestID:  "recent-photo-" + photo.ID,
				NoFocus: true,
				Style: core.Style{
					Width:        core.Pt(54),
					Height:       core.Pt(54),
					CornerRadius: 14,
					BorderCurve:  core.BorderCurveContinuous,
					BorderWidth:  borderW,
					Overflow:     core.Hidden,
					FlexShrink:   core.NoShrink,
					Cursor:       core.CursorPointer,
					Transition:   tactileTransition(cx),
				},
				StyleFunc: func() core.Style {
					st := core.Style{
						Hover:  &core.Style{Shadows: ui.FinOf(cx).Raised().Shadows},
						Active: &core.Style{Transform: tactilePressTransform(cx)},
					}
					if selected {
						st.BorderColor = colors.Accent()
					}
					return st
				},
				OnPress: func(core.PressEvent) {
					a.toggleRecentPhotoSelection(photo.ID)
				},
				Children: tileChildren,
			})
		}
		if len(tiles) == 0 {
			return nil
		}
		return core.View{
			TestID: "recent-photos-strip",
			Style:  core.Style{Padding: core.Symmetric(0, 2)},
			Children: []core.Node{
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
