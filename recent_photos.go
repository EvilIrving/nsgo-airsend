package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
	"work.onecat.airsend/locales"
)

var exportRecentPhotoByIDFn = exportRecentPhotoByID

type recentPhotoItem struct {
	ID        string
	ThumbPath string
	Path      string // direct local path when already on disk (tests or Android cache)
	URI       string // Android MediaStore content:// URI
	Name      string
	ModUnix   int64
	Size      int64
}

func (a *airApp) markRecentReceivedMedia(keys ...string) {
	if len(keys) == 0 {
		return
	}
	now := time.Now()
	a.recentReceivedMu.Lock()
	if a.recentReceivedNames == nil {
		a.recentReceivedNames = make(map[string]time.Time)
	}
	for _, raw := range keys {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		a.recentReceivedNames[strings.ToLower(trimmed)] = now
		if baseName := strings.ToLower(strings.TrimSpace(filepath.Base(trimmed))); baseName != "" {
			a.recentReceivedNames[baseName] = now
		}
	}
	for k, ts := range a.recentReceivedNames {
		if now.Sub(ts) > 10*time.Minute {
			delete(a.recentReceivedNames, k)
		}
	}
	a.recentReceivedMu.Unlock()
}

func (a *airApp) isRecentlyReceivedMedia(keys ...string) bool {
	a.recentReceivedMu.Lock()
	defer a.recentReceivedMu.Unlock()
	for _, raw := range keys {
		trimmed := strings.ToLower(strings.TrimSpace(raw))
		if trimmed == "" {
			continue
		}
		if ts, ok := a.recentReceivedNames[trimmed]; ok && time.Since(ts) <= 10*time.Minute {
			return true
		}
		if baseName := strings.ToLower(strings.TrimSpace(filepath.Base(trimmed))); baseName != "" {
			if ts, ok := a.recentReceivedNames[baseName]; ok && time.Since(ts) <= 10*time.Minute {
				return true
			}
		}
	}
	return false
}

func (a *airApp) filterRecentPhotos(items []recentPhotoItem) []recentPhotoItem {
	if len(items) == 0 {
		return items
	}
	out := make([]recentPhotoItem, 0, len(items))
	for _, it := range items {
		if a.isRecentlyReceivedMedia(it.ID, it.URI, it.Name) {
			continue
		}
		out = append(out, it)
	}
	return out
}

func recentPhotosEqual(a, b []recentPhotoItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].ThumbPath != b[i].ThumbPath || a[i].URI != b[i].URI || a[i].ModUnix != b[i].ModUnix || a[i].Size != b[i].Size {
			return false
		}
	}
	return true
}

func jsonInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	case uint64:
		return int64(n), true
	default:
		return 0, false
	}
}

func (a *airApp) setRecentPhotosIfChanged(next []recentPhotoItem) {
	if recentPhotosEqual(a.recentPhotos.GetUntracked(), next) {
		return
	}
	a.recentPhotos.Set(next)
}

func (a *airApp) refreshRecentPhotos() {
	if a.offline || !isMobileSurface(a.cx) {
		return
	}
	if !a.recentRefreshBusy.CompareAndSwap(false, true) {
		return
	}
	if a.cx.Env().OS() == core.OSAndroid && a.cx.HasHost() {
		payload := map[string]any{"limit": 12}
		if len(a.recentPhotos.GetUntracked()) > 0 && a.recentPhotosVersion != "" {
			payload["knownVersion"] = a.recentPhotosVersion
		}
		a.callHostRoot("media.recent", payload, func(resp any, err error) {
			defer a.recentRefreshBusy.Store(false)
			if err != nil || a.shuttingDown.Load() {
				return
			}
			m, ok := resp.(map[string]any)
			if !ok {
				return
			}
			if perm, _ := m["permission"].(string); perm != "" && a.recentPhotosPerm.GetUntracked() != perm {
				a.recentPhotosPerm.Set(perm)
			}
			if ver, _ := m["version"].(string); ver != "" {
				a.recentPhotosVersion = ver
			}
			if unchanged, _ := m["unchanged"].(bool); unchanged {
				a.setRecentPhotosIfChanged(a.filterRecentPhotos(a.recentPhotos.GetUntracked()))
				return
			}
			rawItems, ok := m["items"].([]any)
			if !ok {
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
				modUnix, _ := jsonInt64(im["modUnix"])
				size, _ := jsonInt64(im["size"])
				if id != "" && thumb != "" {
					items = append(items, recentPhotoItem{ID: id, ThumbPath: thumb, URI: uri, Name: name, ModUnix: modUnix, Size: size})
				}
			}
			items = a.filterRecentPhotos(items)
			a.setRecentPhotosIfChanged(items)
		})
		return
	}
	status := recentPhotosAuthStatusPlatform()
	if status != "unknown" && a.recentPhotosPerm.GetUntracked() != status {
		a.recentPhotosPerm.Set(status)
	}
	if status != "granted" {
		a.recentRefreshBusy.Store(false)
		return
	}
	cacheDir := filepath.Join(a.thumbCacheDir(), "recent")
	go func() {
		items := a.filterRecentPhotos(loadRecentPhotosPlatform(cacheDir, 12))
		a.cx.Post(func() {
			defer a.recentRefreshBusy.Store(false)
			if !a.shuttingDown.Load() {
				a.setRecentPhotosIfChanged(items)
			}
		})
	}()
}

func (a *airApp) requestRecentPhotosPermission() {
	if a.offline || !isMobileSurface(a.cx) {
		return
	}
	a.haptic(core.HapticSelection)
	if a.cx.Env().OS() == core.OSAndroid && a.cx.HasHost() {
		a.callHostRoot("media.request_perm", map[string]any{}, func(resp any, err error) {
			a.cx.Post(func() {
				if err == nil {
					if m, ok := resp.(map[string]any); ok {
						if granted, _ := m["granted"].(bool); granted {
							a.recentPhotosVersion = ""
							a.recentPhotosPerm.Set("granted")
							a.refreshRecentPhotos()
							return
						}
					}
				}
				a.recentPhotosPerm.Set("denied")
			})
		})
		return
	}
	requestRecentPhotosAuthPlatform(func(granted bool) {
		a.cx.Post(func() {
			if granted {
				a.recentPhotosPerm.Set("granted")
				a.refreshRecentPhotos()
			} else {
				a.recentPhotosPerm.Set("denied")
			}
		})
	})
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
	cur := a.selectedRecentIDs.GetUntracked()
	var next []string
	if idx := slices.Index(cur, id); idx >= 0 {
		cp := slices.Clone(cur)
		next = slices.Delete(cp, idx, idx+1)
	} else {
		next = make([]string, len(cur)+1)
		copy(next, cur)
		next[len(cur)] = id
	}
	if (len(cur) > 0) != (len(next) > 0) {
		a.dockHeroSeq.Add(1)
		kind := heroContextualCollapse
		if len(next) > 0 {
			kind = heroContextualExpand
		}
		a.animateSurfaces(kind)
	}
	a.selectedRecentIDs.Set(next)
}

func (a *airApp) clearRecentPhotoSelection() {
	if len(a.selectedRecentIDs.GetUntracked()) > 0 {
		a.dockHeroSeq.Add(1)
		a.animateSurfaces(heroContextualCollapse)
		a.selectedRecentIDs.Set(nil)
	}
}

type tempFileReadCloser struct {
	*os.File
	path string
}

func (t *tempFileReadCloser) Close() error {
	err := t.File.Close()
	if t.path != "" {
		_ = os.Remove(t.path)
	}
	return err
}

func (a *airApp) openAndroidMediaURI(uri, name string) (io.ReadCloser, error) {
	if uri == "" {
		return nil, errors.New("empty media uri")
	}
	type streamResult struct {
		addr  string
		token string
		err   error
	}
	resCh := make(chan streamResult, 1)
	var claimed atomic.Bool
	a.cx.Post(func() {
		a.callHostRoot("media.open_uri_stream", map[string]any{"uri": uri}, func(resp any, err error) {
			if err != nil {
				if claimed.CompareAndSwap(false, true) {
					resCh <- streamResult{err: err}
				}
				return
			}
			m, ok := resp.(map[string]any)
			if !ok {
				if claimed.CompareAndSwap(false, true) {
					resCh <- streamResult{err: errors.New("bad open_uri_stream response")}
				}
				return
			}
			if okFlag, _ := m["ok"].(bool); !okFlag {
				msg, _ := m["error"].(string)
				if msg == "" {
					msg = "open_uri_stream failed"
				}
				if claimed.CompareAndSwap(false, true) {
					resCh <- streamResult{err: errors.New(msg)}
				}
				return
			}
			addr, _ := m["addr"].(string)
			token, _ := m["token"].(string)
			if addr == "" || token == "" {
				if claimed.CompareAndSwap(false, true) {
					resCh <- streamResult{err: errors.New("empty stream endpoint")}
				}
				return
			}
			if claimed.CompareAndSwap(false, true) {
				resCh <- streamResult{addr: addr, token: token}
			}
		})
	})

	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	var res streamResult
	select {
	case res = <-resCh:
	case <-timer.C:
		if claimed.CompareAndSwap(false, true) {
			res = streamResult{err: errors.New("open_uri_stream timeout")}
		} else {
			res = <-resCh
		}
	}
	if res.err == nil && res.addr != "" && res.token != "" {
		conn, derr := net.DialTimeout("tcp", res.addr, 5*time.Second)
		if derr == nil {
			_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
			if _, werr := conn.Write([]byte(res.token + "\n")); werr == nil {
				var status [1]byte
				if _, rerr := io.ReadFull(conn, status[:]); rerr == nil {
					if status[0] == 0 {
						_ = conn.SetDeadline(time.Time{})
						return conn, nil
					}
					errBuf := make([]byte, 512)
					n, _ := conn.Read(errBuf)
					msg := strings.TrimSpace(string(errBuf[:n]))
					if msg == "" {
						msg = "media stream rejected"
					}
					res.err = errors.New(msg)
				} else {
					res.err = rerr
				}
			} else {
				res.err = werr
			}
			_ = conn.Close()
		} else {
			res.err = derr
		}
	}

	// Fallback for non-streamable virtual document URIs: export to temp file and delete on Close().
	type exportResult struct {
		path string
		err  error
	}
	expCh := make(chan exportResult, 1)
	var expClaimed atomic.Bool
	a.cx.Post(func() {
		a.callHostRoot("media.export_uri", map[string]any{"uri": uri, "name": name}, func(resp any, err error) {
			if err != nil {
				if expClaimed.CompareAndSwap(false, true) {
					expCh <- exportResult{err: err}
				}
				return
			}
			m, _ := resp.(map[string]any)
			p, _ := m["path"].(string)
			if p == "" {
				msg, _ := m["error"].(string)
				if msg == "" {
					msg = "export_uri returned empty path"
				}
				if expClaimed.CompareAndSwap(false, true) {
					expCh <- exportResult{err: errors.New(msg)}
				}
				return
			}
			if expClaimed.CompareAndSwap(false, true) {
				expCh <- exportResult{path: p}
			} else {
				_ = os.Remove(p)
			}
		})
	})
	expTimer := time.NewTimer(15 * time.Second)
	defer expTimer.Stop()
	var exp exportResult
	select {
	case exp = <-expCh:
	case <-expTimer.C:
		if expClaimed.CompareAndSwap(false, true) {
			return nil, res.err
		}
		exp = <-expCh
	}
	if exp.err != nil || exp.path == "" {
		if exp.err != nil {
			return nil, exp.err
		}
		return nil, res.err
	}
	f, oerr := os.Open(exp.path)
	if oerr != nil {
		_ = os.Remove(exp.path)
		return nil, oerr
	}
	return &tempFileReadCloser{File: f, path: exp.path}, nil
}

func (a *airApp) sendSelectedRecentPhotos() {
	selIDs := slices.Clone(a.selectedRecentIDs.GetUntracked())
	if len(selIDs) == 0 {
		return
	}
	if !a.hasReadyTargetUntracked() {
		a.requireReadyTarget(true)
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
		a.dockHeroSeq.Add(1)
		a.animateSurfaces(heroContextualCollapse)
		a.selectedRecentIDs.Set(nil)
		return
	}
	a.dockHeroSeq.Add(1)
	a.animateSurfaces(heroContextualCollapse)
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
		for _, it := range chosen {
			a.markRecentPhotoSent(it.ID)
		}
		a.sendLocalPaths(directPaths, false, false)
		return
	}

	// Android MediaStore content:// URIs: stream directly over loopback TCP from Java host
	// with zero disk copy and no blocking "preparing" banner whenever MediaStore reports a positive size.
	if a.cx.Env().OS() == core.OSAndroid && a.cx.HasHost() {
		canStream := true
		for _, item := range chosen {
			if item.URI != "" && item.Size <= 0 {
				canStream = false
				break
			}
		}
		if canStream {
			out := make([]airpipe.OutgoingFile, 0, len(chosen))
			refs := make([]outgoingSourceRef, 0, len(chosen))
			for _, item := range chosen {
				if item.URI == "" {
					continue
				}
				name := item.Name
				if name == "" {
					name = "photo.jpg"
				}
				uri := item.URI
				photoID := item.ID
				out = append(out, airpipe.OutgoingFile{
					Name:    name,
					Size:    item.Size,
					ModUnix: item.ModUnix,
					MIME:    airpipe.GuessMIME(name),
					Open:    func() (io.ReadCloser, error) { return a.openAndroidMediaURI(uri, name) },
					OnAck: func() {
						a.cx.Post(func() { a.markRecentPhotoSent(photoID) })
					},
				})
				refs = append(refs, outgoingSourceRef{URI: uri, ThumbPath: item.ThumbPath})
			}
			if len(out) == 0 {
				a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.ErrFailed(a.cx)})
				return
			}
			a.sendOutgoingFilesWithMeta(out, refs, false, nil)
			return
		}

		// Fallback for rare MediaStore entries missing _size.
		a.transferring.Set(&activeProgress{Preparing: true, Index: 1, Total: len(chosen), Outgoing: true})
		type exportedEntry struct {
			out  airpipe.OutgoingFile
			path string
			ref  outgoingSourceRef
		}
		results := make([]exportedEntry, len(chosen))
		var wg sync.WaitGroup
		for idx, item := range chosen {
			idx, item := idx, item
			if item.URI == "" {
				continue
			}
			wg.Add(1)
			a.callHostRoot("media.export_uri", map[string]any{"uri": item.URI, "name": item.Name, "modUnix": item.ModUnix}, func(resp any, err error) {
				defer wg.Done()
				if err != nil {
					return
				}
				m, _ := resp.(map[string]any)
				p, _ := m["path"].(string)
				name, _ := m["name"].(string)
				if p == "" {
					return
				}
				st, serr := os.Stat(p)
				if serr != nil || st.Size() <= 0 {
					_ = os.Remove(p)
					return
				}
				if name == "" {
					name = filepath.Base(p)
				}
				modUnix := item.ModUnix
				if modUnix <= 0 {
					modUnix = st.ModTime().Unix()
				}
				photoID := item.ID
				results[idx] = exportedEntry{
					path: p,
					ref:  outgoingSourceRef{Path: p, URI: item.URI, ThumbPath: item.ThumbPath},
					out: airpipe.OutgoingFile{
						Name:    name,
						Size:    st.Size(),
						ModUnix: modUnix,
						MIME:    airpipe.GuessMIME(name),
						Open:    func() (io.ReadCloser, error) { return os.Open(p) },
						OnAck: func() {
							a.cx.Post(func() { a.markRecentPhotoSent(photoID) })
						},
					},
				}
			})
		}
		go func() {
			wg.Wait()
			a.cx.Post(func() {
				var out []airpipe.OutgoingFile
				var refs []outgoingSourceRef
				var paths []string
				for _, r := range results {
					if r.path != "" {
						out = append(out, r.out)
						refs = append(refs, r.ref)
						paths = append(paths, r.path)
					}
				}
				if len(out) == 0 {
					a.transferring.Set(nil)
					a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.ErrFailed(a.cx)})
					return
				}
				cleanup := func() {
					for _, p := range paths {
						_ = os.Remove(p)
					}
				}
				a.sendOutgoingFilesWithMeta(out, refs, false, cleanup)
			})
		}()
		return
	}

	// iOS PhotoKit PHAsset IDs: export up to 3 items concurrently and stream each photo
	// (plus Live Photo companion video) immediately via sendPickedMediaPipeline, reusing
	// cached ThumbPath, preserving AssetID, and marking sentRecentIDs only upon ACK.
	a.sendPickedMediaPipeline(len(chosen), func(ctx context.Context) <-chan pickedMediaFile {
		outCh := make(chan pickedMediaFile, 8)
		slots := make([]chan []pickedMediaFile, len(chosen))
		for i := range slots {
			slots[i] = make(chan []pickedMediaFile, 1)
		}
		sem := make(chan struct{}, 3)
		for idx, item := range chosen {
			idx, item := idx, item
			go func() {
				if item.ID == "" {
					slots[idx] <- nil
					return
				}
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					slots[idx] <- nil
					return
				}
				exported := exportRecentPhotoByIDFn(item.ID, a.tempDir)
				<-sem
				photoID := item.ID
				for j := range exported {
					if exported[j].SubRole != airpipe.MediaRoleLiveVideo {
						if exported[j].ThumbPath == "" {
							exported[j].ThumbPath = item.ThumbPath
						}
						if exported[j].AssetID == "" {
							exported[j].AssetID = photoID
						}
						exported[j].OnAck = func() {
							a.cx.Post(func() { a.markRecentPhotoSent(photoID) })
						}
					}
				}
				slots[idx] <- exported
			}()
		}
		go func() {
			defer close(outCh)
			for _, slot := range slots {
				exported := <-slot
				for _, f := range exported {
					select {
					case <-ctx.Done():
						if f.Cleanup != nil {
							f.Cleanup()
						}
					case outCh <- f:
					}
				}
			}
		}()
		return outCh
	})
}

func (a *airApp) sendRecentPhoto(it recentPhotoItem) {
	if a.sentRecentIDs.GetUntracked()[it.ID] {
		return
	}
	a.selectedRecentIDs.Set([]string{it.ID})
	a.sendSelectedRecentPhotos()
}

func (a *airApp) renderRecentPhotosStrip(cx *core.Scope, m uiMetrics) core.Node {
	const tileSz = core.Points(54)
	const tileRad = core.Points(11)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		items := a.recentPhotos.Get()
		perm := a.recentPhotosPerm.Get()
		if len(items) == 0 {
			if isMobileSurface(cx) && perm == "not_determined" {
				return core.View{
					TestID: "recent-photos-perm-bar",
					Style:  core.Style{Direction: core.Row, AlignItems: core.AlignCenter},
					Children: []core.Node{
						modernBtn(cx, m, modernBtnSpec{
							TestID:   "btn-grant-recent-photos",
							Variant:  modernBtnSecondary,
							Icon:     lucide.Image,
							Capsule:  true,
							TextFunc: func() string { return locales.GrantRecentPhotosBtn(cx) },
							OnPress:  a.requestRecentPhotosPermission,
						}),
					},
				}
			}
			return nil
		}
		tiles := make([]core.Node, 0, len(items))
		for _, it := range items {
			photo := it
			if photo.ThumbPath == "" {
				continue
			}
			photoID := photo.ID
			tileMode := core.NewMemo(cx, func() uint8 {
				if slices.Index(a.selectedRecentIDs.Get(), photoID) >= 0 {
					return 1
				}
				if a.sentRecentIDs.Get()[photoID] {
					return 2
				}
				return 0
			})
			tiles = append(tiles, core.View{
				TestID:  "recent-photo-" + photoID,
				NoFocus: true,
				Style: core.Style{
					Width:        core.Pt(tileSz),
					Height:       core.Pt(tileSz),
					CornerRadius: tileRad,
					BorderCurve:  core.BorderCurveContinuous,
					Overflow:     core.Hidden,
					FlexShrink:   core.NoShrink,
					Cursor:       core.CursorPointer,
				},
				OnPress: func(core.PressEvent) {
					a.toggleRecentPhotoSelection(photoID)
				},
				Children: []core.Node{
					core.Image{
						TestID:     "recent-photo-img-" + photoID,
						Source:     core.Src(photo.ThumbPath),
						ResizeMode: core.Cover,
						MaxPixels:  168,
						Still:      true,
						Style: core.Style{
							Width:        core.Pt(tileSz),
							Height:       core.Pt(tileSz),
							CornerRadius: tileRad,
							BorderCurve:  core.BorderCurveContinuous,
						},
					},
					core.Dynamic(func(cx *core.Scope) core.Node {
						switch tileMode.Get() {
						case 1:
							return core.View{
								TestID: "recent-photo-selected-" + photoID,
								Style: core.Style{
									Position:      core.Absolute,
									Top:           core.Pt(0),
									Left:          core.Pt(0),
									Width:         core.Pt(tileSz),
									Height:        core.Pt(tileSz),
									CornerRadius:  tileRad,
									BorderCurve:   core.BorderCurveContinuous,
									Background:    core.RGBA(0x000000, 0.14),
									PointerEvents: core.PointerEventsNone,
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{
											Position:       core.Absolute,
											Top:            core.Pt(4),
											Right:          core.Pt(4),
											Width:          core.Pt(18),
											Height:         core.Pt(18),
											CornerRadius:   999,
											AlignItems:     core.AlignCenter,
											JustifyContent: core.JustifyCenter,
											Background:     core.RGB(0x111216),
											BorderWidth:    1.5,
											BorderColor:    core.RGB(0xffffff),
										},
										Children: []core.Node{
											core.Text{
												ContentFunc: func() string {
													if idx := slices.Index(a.selectedRecentIDs.Get(), photoID); idx >= 0 {
														return fmt.Sprintf("%d", idx+1)
													}
													return ""
												},
												Style: core.Style{
													FontSize:    10,
													FontWeight:  core.FontWeightBold,
													FontVariant: core.FontTabularNums,
													Color:       core.RGB(0xffffff),
												},
											},
										},
									},
								},
							}
						case 2:
							return core.View{
								TestID: "recent-photo-sent-" + photoID,
								Style: core.Style{
									Position:       core.Absolute,
									Top:            core.Pt(0),
									Left:           core.Pt(0),
									Width:          core.Pt(tileSz),
									Height:         core.Pt(tileSz),
									CornerRadius:   tileRad,
									BorderCurve:    core.BorderCurveContinuous,
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifyCenter,
									Background:     core.RGBA(0x000000, 0.32),
									PointerEvents:  core.PointerEventsNone,
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{
											Width:          core.Pt(22),
											Height:         core.Pt(22),
											CornerRadius:   99,
											AlignItems:     core.AlignCenter,
											JustifyContent: core.JustifyCenter,
											Background:     core.RGB(0x28cd41),
										},
										Children: []core.Node{ui.IconOf(lucide.Check, 13, func() core.Color { return core.RGB(0xffffff) })},
									},
								},
							}
						default:
							return core.View{
								Style: core.Style{
									Position:      core.Absolute,
									Top:           core.Pt(4),
									Right:         core.Pt(4),
									Width:         core.Pt(18),
									Height:        core.Pt(18),
									CornerRadius:  999,
									Background:    core.RGBA(0x000000, 0.20),
									BorderWidth:   1.5,
									BorderColor:   core.RGBA(0xffffff, 0.86),
									PointerEvents: core.PointerEventsNone,
								},
							}
						}
					}),
				},
			})
		}
		if len(tiles) == 0 {
			return nil
		}
		return core.View{
			TestID: "recent-photos-strip",
			Children: []core.Node{
				core.Scroll{
					Horizontal:    true,
					HideIndicator: true,
					Children: []core.Node{
						core.View{
							Style:    core.Style{Direction: core.Row, Gap: 6},
							Children: tiles,
						},
					},
				},
			},
		}
	})
}
