package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
	"work.onecat.airsend/locales"
)

const (
	thumbMaxEdge       = 240
	maxThumbSourceSize = 48 << 20
	maxThumbCacheFiles = 160
)

type feedChild struct {
	Title     string `json:"title"`
	Path      string `json:"path,omitempty"`
	URI       string `json:"uri,omitempty"`
	AssetID   string `json:"assetId,omitempty"`
	ThumbPath string `json:"thumbPath,omitempty"`
	Kind      string `json:"kind"`
	Size      int64  `json:"size,omitempty"`
}

// extractSingleURL returns a normalized http/https URL when text is a standalone link.
func extractSingleURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 2048 || strings.ContainsAny(s, " \t\r\n") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	if core.CheckLinkURL(s) != nil {
		return ""
	}
	return s
}

// parseManualEndpoint parses user-entered LAN / overlay targets such as
// "192.168.1.20", "192.168.1.20:53319", "[fd7a::1]:53319", or "my-mac.local".
func parseManualEndpoint(raw string) (host string, port int, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n/") {
		return "", 0, false
	}
	port = airpipe.DefaultPort
	if h, p, err := net.SplitHostPort(s); err == nil {
		pn, perr := strconv.Atoi(p)
		if perr != nil || pn < 1 || pn > 65535 || strings.TrimSpace(h) == "" {
			return "", 0, false
		}
		host = strings.TrimSpace(h)
		port = pn
	} else {
		host = strings.Trim(s, "[]")
		if host == "" {
			return "", 0, false
		}
		if ip := net.ParseIP(host); ip == nil {
			// Accept valid local hostnames (e.g. my-mac.local) without port colons.
			if strings.Contains(host, ":") || !strings.Contains(host, ".") {
				return "", 0, false
			}
		}
	}
	return host, port, true
}

func (a *airApp) thumbCacheDir() string {
	base := a.cx.DataDir()
	if base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "thumb-cache")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

// decodeImageNativeOrStd decodes HEIC, ProRAW/DNG, WebP, AVIF, JPEG, PNG, and GIF
// using NSGo's OS-native decoder first (Apple ImageIO with EXIF orientation, Windows WIC,
// Linux glycin/gdk), falling back to Go's standard image.Decode.
func decodeImageNativeOrStd(srcPath string, raw []byte) (image.Image, error) {
	return decodeImageNativeOrStdWithMaxEdge(srcPath, raw, 0)
}

func decodeImageNativeOrStdWithMaxEdge(srcPath string, raw []byte, maxEdge int) (image.Image, error) {
	opts := core.DecodeImageOptions{MaxEdge: maxEdge}
	if len(raw) > 0 {
		if dec, err := core.DecodeImage(context.Background(), raw, opts); err == nil && dec.Image != nil {
			return dec.Image, nil
		}
		if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil && img != nil {
			return img, nil
		}
	}
	if srcPath != "" {
		st, err := os.Stat(srcPath)
		if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > maxThumbSourceSize {
			return nil, fmt.Errorf("invalid image source")
		}
		if dec, err := core.DecodeImageFile(context.Background(), srcPath, opts); err == nil && dec.Image != nil {
			return dec.Image, nil
		}
		b, err := os.ReadFile(srcPath)
		if err != nil || len(b) == 0 {
			return nil, err
		}
		if dec, err := core.DecodeImage(context.Background(), b, opts); err == nil && dec.Image != nil {
			return dec.Image, nil
		}
		img, _, err := image.Decode(bytes.NewReader(b))
		return img, err
	}
	return nil, fmt.Errorf("empty image data")
}

// generateImageThumbnail decodes any OS-supported image (including HEIC, RAW/DNG, WebP, JPEG, PNG)
// and writes a compact JPEG preview into cacheDir so recent feed thumbnails and multi-photo
// collages survive mobile sandbox cleanup after Gallery/SAF import.
func generateImageThumbnail(cacheDir, srcPath string, raw []byte) string {
	if cacheDir == "" {
		return ""
	}
	img, err := decodeImageNativeOrStdWithMaxEdge(srcPath, raw, thumbMaxEdge)
	if err != nil || img == nil {
		return ""
	}
	scaled := scaleImageMaxEdge(img, thumbMaxEdge)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, scaled, &jpeg.Options{Quality: 80}); err != nil {
		return ""
	}
	_ = os.MkdirAll(cacheDir, 0o755)
	dst := filepath.Join(cacheDir, fmt.Sprintf("thumb-%d-%s.jpg", time.Now().UnixNano(), airpipe.RandomHex(4)))
	if err := os.WriteFile(dst, out.Bytes(), 0o644); err != nil {
		return ""
	}
	invalidateLocalFileCache(dst)
	pruneDirByModTime(cacheDir, maxThumbCacheFiles)
	return dst
}

func scaleImageMaxEdge(src image.Image, maxEdge int) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return src
	}
	if sw <= maxEdge && sh <= maxEdge {
		return src
	}
	var dw, dh int
	if sw >= sh {
		dw = maxEdge
		dh = max(1, sh*maxEdge/sw)
	} else {
		dh = maxEdge
		dw = max(1, sw*maxEdge/sh)
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		sy := b.Min.Y + y*sh/dh
		for x := 0; x < dw; x++ {
			sx := b.Min.X + x*sw/dw
			r, g, bl, a := src.At(sx, sy).RGBA()
			dst.SetRGBA(x, y, color.RGBA{
				R: uint8(r >> 8),
				G: uint8(g >> 8),
				B: uint8(bl >> 8),
				A: uint8(a >> 8),
			})
		}
	}
	return dst
}

func pruneDirByModTime(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= keep {
		return
	}
	type dated struct {
		path string
		mod  time.Time
	}
	list := make([]dated, 0, len(entries))
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			list = append(list, dated{path: filepath.Join(dir, e.Name()), mod: info.ModTime()})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
	for i := keep; i < len(list); i++ {
		_ = os.Remove(list[i].path)
	}
}

func (a *airApp) attachThumbnailAsync(feedID, srcPath string, raw []byte) {
	if feedID == "" || (srcPath == "" && len(raw) == 0) {
		return
	}
	cacheDir := a.thumbCacheDir()
	rawCopy := slices.Clone(raw)
	go func() {
		thumb := generateImageThumbnail(cacheDir, srcPath, rawCopy)
		if thumb == "" {
			return
		}
		a.cx.Post(func() {
			a.updateFeedThumb(feedID, srcPath, thumb)
		})
	}()
}

// attachBatchThumbnailsAsync generates up to 4 persistent collage thumbnails for a multi-file
// batch before mobile Gallery/SAF cleanup removes sandbox files.
func (a *airApp) attachBatchThumbnailsAsync(feedID string, imagePaths []string, onReady func()) {
	if feedID == "" || len(imagePaths) == 0 {
		if onReady != nil {
			onReady()
		}
		return
	}
	cacheDir := a.thumbCacheDir()
	limit := min(len(imagePaths), 4)
	targets := slices.Clone(imagePaths[:limit])
	go func() {
		generated := make(map[string]string, len(targets))
		var firstThumb string
		for _, p := range targets {
			if p == "" {
				continue
			}
			if th := generateImageThumbnail(cacheDir, p, nil); th != "" {
				generated[p] = th
				if firstThumb == "" {
					firstThumb = th
				}
			}
		}
		a.cx.Post(func() {
			if len(generated) > 0 {
				cur := a.feed.GetUntracked()
				changed := false
				next := slices.Clone(cur)
				for i := range next {
					if next[i].ID != feedID {
						continue
					}
					if next[i].ThumbPath == "" && firstThumb != "" {
						next[i].ThumbPath = firstThumb
						changed = true
					}
					if len(next[i].BatchChildren) > 0 {
						chCopy := slices.Clone(next[i].BatchChildren)
						for j := range chCopy {
							if th, ok := generated[chCopy[j].Path]; ok && chCopy[j].ThumbPath == "" {
								chCopy[j].ThumbPath = th
								changed = true
							}
						}
						next[i].BatchChildren = chCopy
					}
					break
				}
				if changed {
					a.feed.Set(next)
					a.persistFeed()
				}
			}
			if onReady != nil {
				onReady()
			}
		})
	}()
}

func (a *airApp) updateFeedThumb(feedID, matchPath, thumb string) {
	cur := a.feed.GetUntracked()
	for i, it := range cur {
		if it.ID != feedID {
			continue
		}
		next := slices.Clone(cur)
		if next[i].ThumbPath == "" {
			next[i].ThumbPath = thumb
		}
		if matchPath != "" && len(next[i].BatchChildren) > 0 {
			ch := slices.Clone(next[i].BatchChildren)
			for j := range ch {
				if ch[j].Path == matchPath && ch[j].ThumbPath == "" {
					ch[j].ThumbPath = thumb
				}
			}
			next[i].BatchChildren = ch
		}
		a.feed.Set(next)
		a.persistFeed()
		return
	}
}

func commonParentDir(paths []string) string {
	var common string
	for _, p := range paths {
		if p == "" {
			continue
		}
		d := filepath.Dir(filepath.Clean(p))
		if common == "" {
			common = d
			continue
		}
		for common != "." && common != string(os.PathSeparator) && !strings.HasPrefix(d, common+string(os.PathSeparator)) && d != common {
			parent := filepath.Dir(common)
			if parent == common {
				return ""
			}
			common = parent
		}
	}
	return common
}

func (a *airApp) openFeedURL(u string) {
	u = strings.TrimSpace(u)
	if u == "" || core.CheckLinkURL(u) != nil {
		return
	}
	a.haptic(core.HapticSelection)
	a.cx.OpenURL(u, nil)
}

// isExecutableOrInstallerPath identifies installers, scripts, and executables
// that must never be auto-launched on desktop click; on desktop they are revealed
// in Finder / Explorer / File Manager instead.
func isExecutableOrInstallerPath(path string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	switch ext {
	case ".dmg", ".pkg", ".app", ".apk", ".exe", ".msi", ".msix", ".appx", ".appxbundle", ".msixbundle",
		".bat", ".cmd", ".com", ".pif", ".hta", ".js", ".jse", ".wsf", ".wsh", ".reg", ".cpl", ".lnk", ".url",
		".sh", ".bash", ".zsh", ".command", ".ps1", ".psm1", ".vbs", ".vbe", ".scr", ".jar",
		".appimage", ".deb", ".rpm", ".flatpakref", ".run", ".bin", ".desktop":
		return true
	default:
		return false
	}
}

const localFileCacheTTL = 2 * time.Second

type localFileCacheEntry struct {
	exists    bool
	checkedAt time.Time
}

var localFileCache struct {
	mu      sync.RWMutex
	entries map[string]localFileCacheEntry
}

func hasLocalFile(path string) bool {
	if path == "" {
		return false
	}
	now := time.Now()
	localFileCache.mu.RLock()
	if ent, ok := localFileCache.entries[path]; ok && now.Sub(ent.checkedAt) < localFileCacheTTL {
		localFileCache.mu.RUnlock()
		return ent.exists
	}
	localFileCache.mu.RUnlock()

	st, err := os.Stat(path)
	exists := err == nil && st.Mode().IsRegular()

	localFileCache.mu.Lock()
	if localFileCache.entries == nil {
		localFileCache.entries = make(map[string]localFileCacheEntry, 64)
	} else if len(localFileCache.entries) >= 256 {
		clear(localFileCache.entries)
	}
	localFileCache.entries[path] = localFileCacheEntry{exists: exists, checkedAt: now}
	localFileCache.mu.Unlock()
	return exists
}

func invalidateLocalFileCache(paths ...string) {
	localFileCache.mu.Lock()
	for _, p := range paths {
		if p != "" {
			delete(localFileCache.entries, p)
		}
	}
	localFileCache.mu.Unlock()
}

func resolveFeedThumbPath(item feedItem) string {
	if item.ThumbPath != "" {
		if hasLocalFile(item.ThumbPath) {
			return item.ThumbPath
		}
	}
	if isImageFeedItem(item) && item.Path != "" && hasLocalFile(item.Path) {
		return item.Path
	}
	return ""
}

func feedItemEqual(a, b feedItem) bool {
	return a.ID == b.ID &&
		a.Kind == b.Kind &&
		a.Direction == b.Direction &&
		a.PeerAlias == b.PeerAlias &&
		a.Title == b.Title &&
		a.Text == b.Text &&
		a.URL == b.URL &&
		a.Path == b.Path &&
		a.URI == b.URI &&
		a.AssetID == b.AssetID &&
		a.ThumbPath == b.ThumbPath &&
		a.Size == b.Size &&
		a.At == b.At &&
		a.BatchCount == b.BatchCount &&
		a.BatchDir == b.BatchDir &&
		a.AutoClip == b.AutoClip &&
		slices.Equal(a.BatchChildren, b.BatchChildren)
}

// canManualSaveToGallery reports whether an incoming media item still has a local
// file on disk and has not already been auto-saved into the system gallery.
func (a *airApp) canManualSaveToGallery(item feedItem) bool {
	if item.Direction != "in" || item.AssetID != "" || strings.HasPrefix(item.URI, "content://media/") {
		return false
	}
	if !hasLocalFile(item.Path) {
		return false
	}
	return !a.prefs.Get().saveMediaToGalleryEnabled()
}

func hasAccessibleFeedFile(path, uri, assetID string) bool {
	return hasLocalFile(path) || uri != "" || assetID != ""
}

func (a *airApp) openLocalFileOrDir(path string) {
	a.openFeedFileRef(path, "", "", filepath.Base(path))
}

func (a *airApp) openFeedFileRef(path, uri, assetID, title string) {
	if path == "" && uri == "" && assetID == "" {
		return
	}
	a.haptic(core.HapticSelection)

	if desktop.IsAvailable(a.cx) && path != "" {
		if isExecutableOrInstallerPath(path) {
			desktop.RevealFile(a.cx, path, nil)
			a.toaster.Show(ui.ToastContent{
				Type:  ui.ToastInfo,
				Title: locales.ExecRevealOnlyToast(a.cx, filepath.Base(path)),
			})
			return
		}
		if st, err := os.Stat(path); err == nil && st.IsDir() {
			a.cx.OpenFile(core.SharedFile{Path: path}, nil)
			return
		}
	}

	// Android APK package installation support
	nameForExt := title
	if nameForExt == "" {
		nameForExt = path
	}
	if a.cx.Env().OS() == core.OSAndroid && strings.EqualFold(filepath.Ext(strings.TrimSpace(nameForExt)), ".apk") {
		sf := core.SharedFile{Path: path, URI: uri, Name: filepath.Base(nameForExt), MIME: "application/vnd.android.package-archive"}
		if hasLocalFile(sf.Path) {
			a.cx.InstallPackage(sf.Path, func(started bool, err error) {
				if !started || err != nil {
					a.cx.OpenFile(sf, nil)
				}
			})
			return
		}
		sf.Path = ""
		if sf.URI != "" && a.cx.HasHost() {
			a.callHostRoot("media.export_uri", map[string]any{"uri": sf.URI, "name": sf.Name}, func(resp any, err error) {
				a.cx.Post(func() {
					var expPath string
					if err == nil {
						if m, ok := resp.(map[string]any); ok {
							expPath, _ = m["path"].(string)
						}
					}
					if expPath != "" {
						a.cx.InstallPackage(expPath, func(started bool, ierr error) {
							if !started || ierr != nil {
								a.cx.OpenFile(sf, nil)
							}
						})
						return
					}
					a.cx.OpenFile(sf, nil)
				})
			})
			return
		}
		a.cx.OpenFile(sf, nil)
		return
	}

	// iOS PhotoKit asset fallback when sandbox original was reclaimed after gallery import
	if !hasLocalFile(path) && uri == "" && assetID != "" && a.cx.Env().OS() == core.OSIOS {
		go func() {
			exported := exportRecentPhotoByID(assetID, a.tempDir)
			if len(exported) == 0 {
				return
			}
			expPath := exported[0].Path
			a.cx.Post(func() {
				a.cx.OpenFile(core.SharedFile{Path: expPath, Name: exported[0].Name, MIME: exported[0].MIME}, nil)
			})
		}()
		return
	}

	sf := core.SharedFile{
		Name: title,
		MIME: airpipe.GuessMIME(nameForExt),
	}
	if hasLocalFile(path) {
		sf.Path = path
		if sf.Name == "" {
			sf.Name = filepath.Base(path)
		}
	} else if uri != "" {
		sf.URI = uri
	} else if path != "" {
		if st, err := os.Stat(path); err == nil && st.IsDir() {
			sf.Path = path
		} else {
			return
		}
	}
	a.cx.OpenFile(sf, func(opened bool, err error) {
		if (!opened || err != nil) && !desktop.IsAvailable(a.cx) && (sf.Path != "" || sf.URI != "") {
			a.cx.Share(core.ShareOptions{Files: []core.SharedFile{sf}}, nil)
		}
	})
}

func isLongTextFeedItem(item feedItem) bool {
	if item.Kind != "text" || item.URL != "" {
		return false
	}
	return len([]rune(strings.TrimSpace(item.Text))) > 48 || strings.Contains(item.Text, "\n")
}

func (a *airApp) activateFeedItem(item feedItem) {
	switch {
	case item.BatchCount > 1:
		a.toggleBatchExpanded(item.ID)
	case item.Kind == "text":
		if item.URL != "" {
			a.openFeedURL(item.URL)
			return
		}
		if isLongTextFeedItem(item) {
			a.haptic(core.HapticSelection)
			copied := item
			a.fullTextItem.Set(&copied)
			return
		}
		a.copyFeedItem(item)
	case isImageFeedItem(item):
		if desktop.IsAvailable(a.cx) {
			if desktop.CanQuickLook(a.cx) && hasLocalFile(item.Path) {
				a.haptic(core.HapticSelection)
				desktop.QuickLook(a.cx, []string{item.Path}, 0)
				return
			}
			if hasLocalFile(item.Path) {
				a.openLocalFileOrDir(item.Path)
				return
			}
			if hasLocalFile(item.ThumbPath) {
				a.openLocalFileOrDir(item.ThumbPath)
				return
			}
		}
		if hasLocalFile(item.Path) || hasLocalFile(item.ThumbPath) || item.URI != "" || item.AssetID != "" {
			a.haptic(core.HapticSelection)
			copied := item
			a.previewItem.Set(&copied)
			return
		}
	case isVideoFeedItem(item):
		a.openFeedFileRef(item.Path, item.URI, item.AssetID, item.Title)
	case item.Path != "" || item.URI != "" || item.AssetID != "":
		a.openFeedFileRef(item.Path, item.URI, item.AssetID, item.Title)
	}
}

func (a *airApp) toggleBatchExpanded(id string) {
	if id == "" {
		return
	}
	a.haptic(core.HapticSelection)
	a.expandedBatches.Update(func(m map[string]bool) map[string]bool {
		next := make(map[string]bool, len(m)+1)
		for k, v := range m {
			next[k] = v
		}
		if next[id] {
			delete(next, id)
		} else {
			next[id] = true
		}
		return next
	})
}

func (a *airApp) openAliasEditor() {
	a.aliasDraft.Set(a.prefs.GetUntracked().Alias)
	if !a.aliasEditOpen.GetUntracked() {
		a.settingsHeroSeq.Add(1)
		a.animateSurfaces(heroSpatialExpand)
		a.aliasEditOpen.Set(true)
	}
}

func (a *airApp) closeAliasEditor() {
	if a.aliasEditOpen.GetUntracked() {
		a.settingsHeroSeq.Add(1)
		a.animateSurfaces(heroSpatialCollapse)
		a.aliasEditOpen.Set(false)
	}
}

func (a *airApp) openManualConnect() {
	if !a.manualConnectOpen.GetUntracked() {
		a.settingsHeroSeq.Add(1)
		a.animateSurfaces(heroSpatialExpand)
		a.manualConnectOpen.Set(true)
	}
}

func (a *airApp) closeManualConnect() {
	if a.manualConnectOpen.GetUntracked() {
		a.settingsHeroSeq.Add(1)
		a.animateSurfaces(heroSpatialCollapse)
		a.manualConnectOpen.Set(false)
	}
}

func (a *airApp) saveDeviceAlias() {
	name := strings.TrimSpace(a.aliasDraft.GetUntracked())
	if name == "" {
		a.aliasDraft.Set(a.prefs.GetUntracked().Alias)
		a.closeAliasEditor()
		return
	}
	if name == a.prefs.GetUntracked().Alias {
		a.closeAliasEditor()
		return
	}
	a.prefs.Update(func(p prefs) prefs {
		p.Alias = name
		return p
	})
	a.closeAliasEditor()
	a.haptic(core.HapticSuccess)
	a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.SavedNameToast(a.cx)})
}

func (a *airApp) connectManualAddress() {
	if a.offline || a.currentBus() == nil {
		a.haptic(core.HapticWarning)
		a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.ErrFailed(a.cx)})
		return
	}
	raw := strings.TrimSpace(a.manualAddrDraft.GetUntracked())
	host, port, ok := parseManualEndpoint(raw)
	if !ok {
		a.haptic(core.HapticWarning)
		a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.InvalidAddrToast(a.cx)})
		return
	}
	ep := net.JoinHostPort(host, strconv.Itoa(port))
	a.rememberEndpoint(ep)
	a.manualAddrDraft.Set("")
	a.closeManualConnect()
	if b := a.currentBus(); b != nil {
		go b.ConnectEndpoint(host, port)
	}
	a.haptic(core.HapticSelection)
	a.toaster.Show(ui.ToastContent{Type: ui.ToastInfo, Title: locales.ConnectingToast(a.cx, ep)})
}
