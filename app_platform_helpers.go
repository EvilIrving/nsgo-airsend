package main

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"work.onecat.airsend/internal/airpipe"
)

var liveAirAppPtr atomic.Pointer[airApp]

func currentLiveAirApp() *airApp {
	return liveAirAppPtr.Load()
}

type pendingLiveHalf struct {
	peer      airpipe.PeerInfo
	rf        airpipe.ReceivedFile
	stopTimer func() bool
}

func (a *airApp) persistFeed() {
	saveJSON(a.cx.Storage(), "feed_v2", a.feed.GetUntracked())
}

func (a *airApp) revealPrimarySurface() {
	if !desktop.IsAvailable(a.cx) {
		return
	}
	if a.mainWindow != nil && !a.mainWindow.Closed() && a.mainWindow.Visible() {
		a.mainWindow.Focus()
		return
	}
	if a.trayPanel != nil && !a.trayPanel.Closed() && a.trayPanel.Visible() {
		a.trayPanel.Focus()
		return
	}
	if a.openMainFn != nil {
		a.openMainFn()
		return
	}
	if a.trayPanel != nil && !a.trayPanel.Closed() {
		a.trayPanel.Show()
	}
}

// withDesktopPickerGuard preserves the menu-bar popover when a native modal file or
// folder dialog takes OS focus (causing HideOnBlur to dismiss the popover). Once the
// user finishes picking, the popover reappears so live transfer progress is visible.
func (a *airApp) withDesktopPickerGuard(invoke func(done func())) {
	wasTrayOpen := a.trayPanel != nil && !a.trayPanel.Closed() && a.trayPanel.Visible()
	a.pickerDialogActive.Store(true)
	var once sync.Once
	done := func() {
		once.Do(func() {
			a.pickerDialogActive.Store(false)
			if wasTrayOpen && !a.shuttingDown.Load() && a.trayPanel != nil && !a.trayPanel.Closed() {
				a.trayPanel.Show()
			}
		})
	}
	invoke(done)
}

func (a *airApp) startLiveCountdownTicker() {
	if !a.liveTickerRunning.CompareAndSwap(false, true) {
		return
	}
	var tick func()
	tick = func() {
		if a.shuttingDown.Load() {
			a.liveTickerRunning.Store(false)
			return
		}
		now := time.Now().Unix()
		tempUntil := a.tempOpenUntilUnix.Load()
		clipUntil := a.clipPauseUntilUnix.Load()
		if tempUntil <= now && clipUntil <= now {
			a.liveTickerRunning.Store(false)
			a.liveNowTick.Set(now)
			return
		}
		a.liveNowTick.Set(now)
		a.afterRoot(15*time.Second, tick)
	}
	a.afterRoot(15*time.Second, tick)
}

func isMacPackageDirName(name string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	switch ext {
	case ".app", ".rtfd", ".playground", ".xcodeproj", ".xcworkspace", ".bundle", ".framework", ".plugin", ".kext":
		return true
	default:
		return false
	}
}

func isInsideMacPackage(rootPath, curPath string) bool {
	if isMacPackageDirName(filepath.Base(rootPath)) {
		return true
	}
	rel, err := filepath.Rel(rootPath, curPath)
	if err != nil || rel == "." {
		return false
	}
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if isMacPackageDirName(seg) {
			return true
		}
	}
	return false
}

func shouldSkipWalkEntry(rootPath, curPath string, d fs.DirEntry) (skip bool, skipDir bool) {
	if d == nil {
		return true, false
	}
	name := d.Name()
	lower := strings.ToLower(name)
	switch lower {
	case ".ds_store", "thumbs.db", "desktop.ini":
		return true, false
	}
	if strings.HasPrefix(name, "._") {
		return true, false
	}
	if d.IsDir() {
		switch lower {
		case ".git", ".svn", ".hg":
			return true, true
		}
		if isMacPackageDirName(name) {
			return false, false
		}
	}
	_ = isInsideMacPackage(rootPath, curPath)
	return false, false
}

func measurePathBytesCapped(p string, capBytes int64) (total int64, regularCount int, ok bool) {
	st, err := os.Stat(p)
	if err != nil {
		return 0, 0, false
	}
	if st.Mode().IsRegular() {
		return st.Size(), 1, true
	}
	if !st.IsDir() {
		return 0, 0, false
	}
	_ = filepath.WalkDir(p, func(cur string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		skip, skipDir := shouldSkipWalkEntry(p, cur, d)
		if skipDir {
			return filepath.SkipDir
		}
		if skip || d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			return nil
		}
		total += info.Size()
		regularCount++
		if capBytes > 0 && total > capBytes {
			return fs.SkipAll
		}
		return nil
	})
	return total, regularCount, regularCount > 0
}

// enqueueIncomingOpenFiles coalesces multi-file Explorer / Finder / Files launches
// into a single batch so selecting N files in Windows Explorer never triggers N
// separate transfers or target prompts.
func (a *airApp) enqueueIncomingOpenFiles(paths []string) {
	var clean []string
	for _, raw := range paths {
		if p := strings.TrimSpace(raw); p != "" {
			clean = append(clean, p)
		}
	}
	if len(clean) == 0 {
		return
	}
	a.openFilesMu.Lock()
	for _, p := range clean {
		if !slices.Contains(a.pendingOpenPaths, p) {
			a.pendingOpenPaths = append(a.pendingOpenPaths, p)
		}
	}
	a.openFilesMu.Unlock()

	gen := a.openFilesDebounceGen.Add(1)
	delay := 45 * time.Millisecond
	if a.cx.Env().OS() == core.OSWindows {
		delay = 220 * time.Millisecond
	}
	a.afterRoot(delay, func() {
		if a.shuttingDown.Load() || a.openFilesDebounceGen.Load() != gen {
			return
		}
		a.openFilesMu.Lock()
		batch := a.pendingOpenPaths
		a.pendingOpenPaths = nil
		a.openFilesMu.Unlock()
		if len(batch) > 0 {
			a.processIncomingOpenFiles(batch)
		}
	})
}

func (a *airApp) processIncomingOpenFiles(paths []string) {
	if a.hasReadyTargetUntracked() && a.currentBus() != nil {
		a.sendLocalPaths(paths, false, false)
		return
	}
	var items []core.SharedItem
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if st.Mode().IsRegular() {
			items = append(items, core.SharedItem{Path: p, Name: filepath.Base(p)})
			continue
		}
		if st.IsDir() {
			base := filepath.Dir(filepath.Clean(p))
			_ = filepath.WalkDir(p, func(cur string, d fs.DirEntry, werr error) error {
				if werr != nil {
					return nil
				}
				skip, skipDir := shouldSkipWalkEntry(p, cur, d)
				if skipDir {
					return filepath.SkipDir
				}
				if skip || d.IsDir() {
					return nil
				}
				info, ierr := d.Info()
				if ierr != nil || !info.Mode().IsRegular() {
					return nil
				}
				rel, rerr := filepath.Rel(base, cur)
				if rerr != nil {
					rel = filepath.Base(cur)
				}
				items = append(items, core.SharedItem{Path: cur, Name: filepath.ToSlash(rel)})
				return nil
			})
		}
	}
	if len(items) > 0 {
		a.revealPrimarySurface()
		a.handleSharedItems(items)
	}
}

func (a *airApp) pickAndSendDirectories() {
	if !a.hasAnyAvailablePeerUntracked() {
		a.requireReadyTarget(true)
		return
	}
	a.withDesktopPickerGuard(func(done func()) {
		a.cx.PickDirectories(core.PickDirectoriesOptions{Multiple: true, Limit: 32}, func(dirs []core.Directory, err error) {
			defer done()
			if err != nil || len(dirs) == 0 {
				return
			}
			var diskPaths []string
			var vfsOut []airpipe.OutgoingFile
			var tokensToRelease []string
			for _, dir := range dirs {
				if dir.Path != "" {
					diskPaths = append(diskPaths, dir.Path)
					continue
				}
				d := dir
				rootName := strings.Trim(strings.TrimSpace(d.Name), "/\\")
				if rootName == "" {
					rootName = "Folder"
				}
				if d.Token != "" {
					tokensToRelease = append(tokensToRelease, d.Token)
				}
				_ = fs.WalkDir(d, ".", func(rel string, entry fs.DirEntry, werr error) error {
					if werr != nil || entry == nil || rel == "." {
						return nil
					}
					lower := strings.ToLower(entry.Name())
					if entry.IsDir() {
						if lower == ".git" || lower == ".svn" || lower == ".hg" {
							return fs.SkipDir
						}
						return nil
					}
					if lower == ".ds_store" || lower == "thumbs.db" || lower == "desktop.ini" || strings.HasPrefix(entry.Name(), "._") {
						return nil
					}
					info, ierr := entry.Info()
					if ierr != nil || !info.Mode().IsRegular() {
						return nil
					}
					cleanRel := filepath.ToSlash(rel)
					slashName := rootName + "/" + cleanRel
					vfsOut = append(vfsOut, airpipe.OutgoingFile{
						Name:    slashName,
						Size:    info.Size(),
						ModUnix: info.ModTime().Unix(),
						MIME:    airpipe.GuessMIME(slashName),
						Open:    func() (io.ReadCloser, error) { return d.Open(cleanRel) },
					})
					return nil
				})
			}
			if len(diskPaths) > 0 {
				if !a.hasReadyTargetUntracked() && a.hasAnyAvailablePeerUntracked() {
					a.enqueueIncomingOpenFiles(diskPaths)
				} else {
					a.sendLocalPaths(diskPaths, false, false)
				}
			}
			if len(vfsOut) > 0 {
				releaseAll := func() {
					for _, tok := range tokensToRelease {
						a.cx.ReleaseDirectory(tok, func(error) {})
					}
				}
				if !a.hasReadyTargetFor(false) {
					if dormHex, dormAlias, dormOK := a.resolveDormantTargetUntracked(); dormOK {
						a.enqueueOutboxOutgoingFiles(dormHex, dormAlias, vfsOut, nil, releaseAll)
						return
					}
					if a.queuePendingForTargetChoice(vfsOut, nil) {
						return
					}
				}
				a.sendOutgoingFilesWithMode(vfsOut, nil, false, releaseAll)
			}
		})
	})
}

func (a *airApp) handleComposerPaste(ev core.PasteEvent) {
	if len(ev.URIs) > 0 {
		a.flashComposerSent()
		a.dropURIsAndSend(ev.URIs, true)
		return
	}
	if len(ev.Files) == 0 {
		return
	}
	if len(ev.Files) == 1 && strings.HasPrefix(strings.ToLower(strings.TrimSpace(ev.Files[0].MIME)), "image/") && len(ev.Files[0].Data) > 0 {
		raw := ev.Files[0].Data
		if a.clip.AllowManualSend(canonicalImageDigest(raw), true) {
			a.flashComposerSent()
			a.pushClipboardImageNow(raw, true, false)
		}
		return
	}
	out := make([]airpipe.OutgoingFile, 0, len(ev.Files))
	paths := make([]string, 0, len(ev.Files))
	for idx, pf := range ev.Files {
		if len(pf.Data) == 0 {
			continue
		}
		data := slices.Clone(pf.Data)
		name := strings.TrimSpace(pf.Name)
		if name == "" {
			ext := ".bin"
			if strings.HasPrefix(strings.ToLower(pf.MIME), "image/") {
				ext = ".png"
			}
			name = fmt.Sprintf("pasted-%s-%d%s", time.Now().Format("150405"), idx+1, ext)
		}
		mime := strings.TrimSpace(pf.MIME)
		if mime == "" {
			mime = airpipe.GuessMIME(name)
		}
		cached := a.cacheBytes(name, data)
		paths = append(paths, cached)
		out = append(out, airpipe.OutgoingFile{
			Name:      name,
			Size:      int64(len(data)),
			ModUnix:   time.Now().Unix(),
			MIME:      mime,
			Clipboard: true,
			Open:      func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil },
		})
	}
	if len(out) > 0 {
		a.flashComposerSent()
		a.sendOutgoingFilesWithMode(out, paths, false, nil)
	}
}

func (a *airApp) updateFeedMediaRef(feedID, matchPath, uri, assetID string) {
	if (uri == "" && assetID == "") || (feedID == "" && matchPath == "") {
		return
	}
	cleanMatch := ""
	if matchPath != "" {
		cleanMatch = filepath.Clean(matchPath)
	}
	cur := a.feed.GetUntracked()
	changed := false
	next := slices.Clone(cur)
	for i := range next {
		itemHit := (feedID != "" && next[i].ID == feedID) || (cleanMatch != "" && next[i].Path != "" && filepath.Clean(next[i].Path) == cleanMatch)
		if itemHit && next[i].BatchCount <= 1 {
			if uri != "" && next[i].URI != uri {
				next[i].URI = uri
				changed = true
			}
			if assetID != "" && next[i].AssetID != assetID {
				next[i].AssetID = assetID
				changed = true
			}
		}
		if len(next[i].BatchChildren) > 0 && cleanMatch != "" {
			for j := range next[i].BatchChildren {
				ch := next[i].BatchChildren[j]
				if ch.Path != "" && filepath.Clean(ch.Path) == cleanMatch {
					if &next[i].BatchChildren[0] == &cur[i].BatchChildren[0] {
						next[i].BatchChildren = slices.Clone(cur[i].BatchChildren)
					}
					if uri != "" {
						next[i].BatchChildren[j].URI = uri
					}
					if assetID != "" {
						next[i].BatchChildren[j].AssetID = assetID
					}
					changed = true
				}
			}
		}
	}
	if changed {
		a.feed.Set(next)
		a.persistFeed()
	}
}

// migrateReceivedFilesToAndroidPublicDownloads writes incoming non-media files on Android
// (when no custom SAF folder is configured) into public Download/AirSend/<subdir> via
// MediaStore.Downloads so documents, APKs, and archives are immediately visible in the
// system Files / Downloads app while retaining a content:// URI for 1-tap Open & Share.
func (a *airApp) migrateReceivedFilesToAndroidPublicDownloads(feedID string, rfs []airpipe.ReceivedFile) {
	if len(rfs) == 0 || a.cx.Env().OS() != core.OSAndroid || !a.cx.HasHost() {
		return
	}
	p := a.prefs.GetUntracked()
	if p.ReceiveFolder != "" || p.ReceiveDir != "" {
		return
	}
	reclaimBase := a.receiveDir()
	for _, item := range rfs {
		rf := item
		if rf.Path == "" {
			continue
		}
		rel := filepath.ToSlash(rf.Relative)
		if rel == "" {
			rel = filepath.Base(rf.Path)
		}
		mime := rf.MIME
		if mime == "" {
			mime = airpipe.GuessMIME(rel)
		}
		origPath := rf.Path
		a.callHostRoot("files.save_download", map[string]any{
			"path":    origPath,
			"relPath": rel,
			"mime":    mime,
		}, func(res any, err error) {
			if err != nil {
				return
			}
			var savedURI string
			if m, ok := res.(map[string]any); ok {
				savedURI, _ = m["uri"].(string)
			}
			if savedURI == "" {
				return
			}
			a.cx.Post(func() {
				a.updateFeedMediaRef(feedID, origPath, savedURI, "")
				a.reclaimMigratedSandboxFiles(reclaimBase, origPath)
			})
		})
	}
}

// tryPairStreamedLivePhoto pairs large (>8 MiB) ProRAW / 4K Live Photo still + companion
// video streams that arrive sequentially via onRemoteFile sharing a "live:*" GroupID.
func (a *airApp) tryPairStreamedLivePhoto(peer airpipe.PeerInfo, rf airpipe.ReceivedFile) (primaryRF airpipe.ReceivedFile, pairedVid string, waitForMate bool) {
	if rf.GroupID == "" || !strings.HasPrefix(rf.GroupID, "live:") || rf.Clipboard {
		return rf, "", false
	}
	a.pendingLiveMu.Lock()
	if a.pendingLivePairs == nil {
		a.pendingLivePairs = make(map[string]pendingLiveHalf)
	}
	if prev, exists := a.pendingLivePairs[rf.GroupID]; exists {
		delete(a.pendingLivePairs, rf.GroupID)
		a.pendingLiveMu.Unlock()
		if prev.stopTimer != nil {
			prev.stopTimer()
		}
		if prev.rf.SubRole == airpipe.MediaRoleLiveVideo || isVideoPath(prev.rf.Path) {
			return rf, prev.rf.Path, false
		}
		return prev.rf, rf.Path, false
	}
	gid := rf.GroupID
	stop := a.afterRoot(6*time.Second, func() {
		a.pendingLiveMu.Lock()
		stale, ok := a.pendingLivePairs[gid]
		if ok {
			delete(a.pendingLivePairs, gid)
		}
		a.pendingLiveMu.Unlock()
		if ok {
			staleRF := stale.rf
			staleRF.GroupID = ""
			a.onRemoteFile(stale.peer, staleRF)
		}
	})
	a.pendingLivePairs[gid] = pendingLiveHalf{
		peer:      peer,
		rf:        rf,
		stopTimer: stop,
	}
	a.pendingLiveMu.Unlock()
	return airpipe.ReceivedFile{}, "", true
}

func (a *airApp) onSystemNotificationPress(id string) {
	switch {
	case strings.HasPrefix(id, "publish:"):
		a.onPublishNotificationPress(id)
	case strings.HasPrefix(id, "offer-"), strings.HasPrefix(id, "trust-req-"):
		a.revealPrimarySurface()
	case strings.HasPrefix(id, "recv-"):
		feedID := strings.TrimPrefix(id, "recv-")
		a.revealPrimarySurface()
		for _, it := range a.feed.GetUntracked() {
			if it.ID == feedID {
				a.activateFeedItem(it)
				return
			}
		}
	}
}

func (a *airApp) onSystemNotificationAction(resp core.NotificationResponse) {
	id := resp.NotificationID
	switch {
	case strings.HasPrefix(id, "publish:"):
		a.onPublishNotificationAction(resp)
	case strings.HasPrefix(id, "offer-"):
		offerID := strings.TrimPrefix(id, "offer-")
		switch resp.ActionID {
		case "accept":
			a.acceptIncomingOffer(offerID, false)
		case "trust":
			a.acceptIncomingOffer(offerID, true)
		case "decline":
			a.declineIncomingOffer(offerID)
		}
	}
}
