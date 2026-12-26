package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/updater"

	"work.onecat.airsend/internal/airpipe"
	"work.onecat.airsend/locales"
)

const maxAutoClipboardFileBytes = 25 << 20 // 25 MiB threshold for automatic Finder file copy sync

type prefs struct {
	Alias                    string   `json:"alias"`
	AutoAccept               bool     `json:"autoAccept"`
	AutoClipboard            bool     `json:"autoClipboard"`
	ManualSingleTarget       bool     `json:"manualSingleTarget,omitempty"`
	SaveMediaToGallery       *bool    `json:"saveMediaToGallery,omitempty"`
	SaveClipImageToDownloads bool     `json:"saveClipImageToDownloads"`
	KeepRunning              bool     `json:"keepRunning"`
	ReceiveDir               string   `json:"receiveDir,omitempty"`
	ReceiveFolder            string   `json:"receiveFolder,omitempty"`
	ReceiveFolderName        string   `json:"receiveFolderName,omitempty"`
	KnownEndpoints           []string `json:"knownEndpoints,omitempty"`
	ShowRecent               bool     `json:"showRecent"`
}

func (p prefs) saveMediaToGalleryEnabled() bool {
	return p.SaveMediaToGallery == nil || *p.SaveMediaToGallery
}

type feedItem struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`      // "file", "text", "image"
	Direction string `json:"direction"` // "in" or "out"
	PeerAlias string `json:"peerAlias"`
	Title     string `json:"title"`
	Text      string `json:"text,omitempty"`
	Path      string `json:"path,omitempty"`
	Size      int64  `json:"size,omitempty"`
	At        int64  `json:"at"`
}

type activeProgress struct {
	Name      string
	Percent   int
	Index     int
	Total     int
	Outgoing  bool
	Preparing bool
}

type airApp struct {
	cx      *core.Scope
	toaster *ui.Toaster
	offline bool
	model   string
	plat    string

	prefs          *core.Signal[prefs]
	peers          *core.Signal[[]airpipe.PeerInfo]
	selectedHex    *core.Signal[string] // "" means broadcast to all connected peers
	lanIPs         *core.Signal[[]string]
	draftText      *core.Signal[string]
	transferring   *core.Signal[*activeProgress]
	feed           *core.Signal[[]feedItem]
	loginEnabled   *core.Signal[bool]
	localNetDenied *core.Signal[bool]
	notifDenied    *core.Signal[bool]
	settingsOpen   *core.Signal[bool]
	keepAlive      *keepAliveManager

	aliasAtomic    atomic.Value
	autoAtomic     atomic.Bool
	notifRequested atomic.Bool

	identityDir string
	tempDir     string

	busMu        sync.Mutex
	bus          *airpipe.Bus
	ipc          *airpipe.IPCServer
	bonjourStops []func()
	shuttingDown atomic.Bool
	shutdownOnce sync.Once

	publishMu        sync.Mutex
	pendingPublishes map[string]*pendingPublish
	publishOverlay   *mobile.Overlay
	publishRules     map[string]publishRule
	swipeGroup       *ui.SwipeActionsGroup

	transferMu     sync.Mutex
	transferCancel context.CancelFunc

	receiveFolderMu sync.Mutex
	receiveFolder   core.Directory

	clip *clipGuard

	pendingMu    sync.Mutex
	pendingFiles []airpipe.OutgoingFile
}

func App(root *core.Scope) {
	ui.SetAdapt(root, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactAuto, System: ui.SystemOn})
	a := newAirApp(root)

	if desktop.IsAvailable(root) {
		desktop.SetShutdownMode(root, desktop.ShutdownOnExplicit)
		openMain := func() {
			desktop.OpenWindow(root, desktop.WindowOptions{
				Title:       locales.AppName(root),
				Width:       430,
				Height:      540,
				Key:         "main",
				Constraints: core.WindowConstraints{MinWidth: 360, MinHeight: 440},
			}, func(cx *core.Scope) core.Node {
				return a.renderSurface(cx, false)
			})
		}
		panel := desktop.OpenPanel(root, desktop.PanelOptions{
			Width:      376,
			Height:     470,
			HideOnBlur: true,
		}, func(cx *core.Scope) core.Node {
			return a.renderSurface(cx, true)
		})
		desktop.NewTray(root, desktop.TrayOptions{
			Tooltip: locales.AppName(root),
			Width:   38,
			View:    func(cx *core.Scope) core.Node { return a.renderTrayIcon(cx) },
			Panel:   panel,
			Menu: func() []desktop.MenuItem {
				items := []desktop.MenuItem{
					{Label: locales.OpenWindowMenu(root), OnSelect: openMain},
					{Label: locales.OpenFolderMenu(root), OnSelect: a.openReceiveFolder},
				}
				if desktopUpdaterAvailable(root) {
					items = append(items, desktop.MenuItem{
						Label:    locales.CheckUpdatesMenu(root),
						OnSelect: func() { updater.Check(root) },
					})
				}
				items = append(items,
					desktop.MenuItem{Separator: true},
					desktop.MenuItem{Label: locales.QuitMenu(root), Shortcut: "mod+q", OnSelect: a.quitApp},
				)
				return items
			},
		})
		desktop.RegisterHotKey(root, "alt+space", panel.Toggle)
		desktop.OnReopen(root, openMain)
		desktop.OnOpenFiles(root, func(paths []string) {
			a.sendLocalPaths(paths, false, false)
		})
		if !desktop.LaunchedAtLogin(root) {
			openMain()
		}
		return
	}

	nsgo.SetMainView(root, func(cx *core.Scope) core.Node {
		return a.renderSurface(cx, false)
	})
}

func newAirApp(cx *core.Scope) *airApp {
	a := &airApp{
		cx:      cx,
		toaster: ui.NewToaster(cx),
		offline: os.Getenv("AIRSEND_OFFLINE") == "1" || cx.Env().OS() == core.OSWeb,
		clip:    newClipGuard(),
	}
	a.model, a.plat = detectPlatform(cx)
	p := a.loadPrefs(cx)
	a.prefs = core.NewSignalFunc(cx, p, nil)
	a.peers = core.NewSignalFunc(cx, []airpipe.PeerInfo(nil), nil)
	a.selectedHex = core.NewSignal(cx, "")
	a.lanIPs = core.NewSignalFunc(cx, localDisplayAddresses(), slices.Equal[[]string])
	a.draftText = core.NewSignal(cx, "")
	a.transferring = core.NewSignal[*activeProgress](cx, nil)
	a.feed = core.NewSignalFunc(cx, loadFeed(cx), nil)
	a.loginEnabled = core.NewSignal(cx, false)
	a.localNetDenied = core.NewSignal(cx, false)
	a.notifDenied = core.NewSignal(cx, false)
	a.settingsOpen = core.NewSignal(cx, false)
	a.keepAlive = newKeepAliveManager()
	a.pendingPublishes = map[string]*pendingPublish{}
	a.initPublishRules()
	a.swipeGroup = ui.NewSwipeActionsGroup()

	a.aliasAtomic.Store(p.Alias)
	a.autoAtomic.Store(p.AutoAccept)
	cx.SetTheme(brandTheme())

	if desktop.IsAvailable(cx) {
		desktop.LaunchAtLogin(cx, a.loginEnabled.Set)
		if desktopUpdaterAvailable(cx) {
			updater.CheckDaily(cx)
		}
	}
	a.reopenAndroidReceiveFolder()

	a.identityDir = filepath.Join(cx.DataDir(), "identity")
	if cx.DataDir() == "" {
		if dir, err := os.MkdirTemp("", "airpipe-id-*"); err == nil {
			a.identityDir, a.tempDir = dir, dir
		}
	}

	cx.Effect(func() {
		cur := a.prefs.Get()
		prevAlias, _ := a.aliasAtomic.Swap(cur.Alias).(string)
		prevAuto := a.autoAtomic.Swap(cur.AutoAccept)
		saveJSON(cx.Storage(), "prefs_v2", cur)
		if (prevAlias != "" && prevAlias != cur.Alias) || prevAuto != cur.AutoAccept {
			if b := a.currentBus(); b != nil {
				b.NotifyHelloUpdate()
			}
		}
	})
	cx.Effect(func() {
		saveJSON(cx.Storage(), "feed_v2", a.feed.Get())
	})

	cx.OnNetworkChange(func(core.Network) {
		a.lanIPs.Set(localDisplayAddresses())
		if b := a.currentBus(); b != nil {
			b.NotifyHelloUpdate()
			b.RoamNow()
		}
	})
	if desktop.IsAvailable(cx) {
		lastWakes := 0
		cx.Effect(func() {
			w := desktop.SystemWakes(cx)
			if w > lastWakes {
				lastWakes = w
				a.lanIPs.Set(localDisplayAddresses())
				if b := a.currentBus(); b != nil {
					b.NotifyHelloUpdate()
					b.RoamNow()
				}
			}
		})
	}

	if mobile.IsAvailable(cx) {
		mobile.OnShared(cx, func(items []core.SharedItem) {
			a.handleSharedItems(items)
		})
	}

	cx.RequestPermission(core.PermissionLocalNetwork, func(s core.PermissionStatus) {
		a.localNetDenied.Set(s == core.PermissionDenied)
		if b := a.currentBus(); b != nil {
			b.RoamNow()
		}
	})
	cx.NotificationPermission(func(p core.NotificationPermission) {
		a.notifDenied.Set(p == core.NotificationsDenied)
	})
	a.setupBackgroundAndPermissions()
	cx.OnNotificationPress(func(id string) {
		if strings.HasPrefix(id, "publish:") {
			a.onPublishNotificationPress(id)
		}
	})
	cx.OnNotificationAction(func(resp core.NotificationResponse) {
		if strings.HasPrefix(resp.NotificationID, "publish:") {
			a.onPublishNotificationAction(resp)
		}
	})
	cx.OnHostEvent("publish.fill.result", a.onPublishFillResult)
	a.prunePublishStaging()

	cx.Cleanup(a.shutdown)

	if !a.offline {
		a.startBus()
		a.startClipboardWatcher()
	}
	return a
}

func (a *airApp) loadPrefs(cx *core.Scope) prefs {
	p := prefs{
		Alias:         defaultDeviceAlias(cx),
		AutoAccept:    true,
		AutoClipboard: true,
		KeepRunning:   true,
	}
	if raw, ok := cx.Storage().GetItem("prefs_v2"); ok {
		_ = json.Unmarshal([]byte(raw), &p)
	}
	if strings.TrimSpace(p.Alias) == "" {
		p.Alias = defaultDeviceAlias(cx)
	}
	return p
}

func defaultDeviceAlias(cx *core.Scope) string {
	if name := strings.TrimSpace(cx.Env().DeviceName()); name != "" {
		return name
	}
	if host, err := os.Hostname(); err == nil && host != "" && host != "localhost" {
		return strings.TrimSuffix(host, ".local")
	}
	switch cx.Env().OS() {
	case core.OSMacOS:
		return "Mac"
	case core.OSIOS:
		return "iPhone"
	case core.OSAndroid:
		return "Android"
	case core.OSWindows:
		return "PC"
	case core.OSLinux:
		return "Linux"
	default:
		return "AirSend"
	}
}

func detectPlatform(cx *core.Scope) (model, plat string) {
	model = strings.TrimSpace(cx.Env().DeviceModel())
	switch cx.Env().OS() {
	case core.OSMacOS:
		return model, "macOS"
	case core.OSWindows:
		return model, "Windows"
	case core.OSLinux:
		return model, "Linux"
	case core.OSIOS:
		return model, "iOS"
	case core.OSAndroid:
		return model, "Android"
	case core.OSWeb:
		return model, "Web"
	}
	return model, runtime.GOOS
}

func (a *airApp) receiveDir() string {
	p := a.prefs.GetUntracked()
	if p.ReceiveDir != "" {
		return p.ReceiveDir
	}
	if dir, err := a.cx.UserDir(core.DownloadsDir); err == nil && dir != "" {
		return dir
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dl := filepath.Join(home, "Downloads")
		if st, err := os.Stat(dl); err == nil && st.IsDir() {
			return dl
		}
	}
	if d := a.cx.DataDir(); d != "" {
		return filepath.Join(d, "Received")
	}
	return os.TempDir()
}

func (a *airApp) currentBus() *airpipe.Bus {
	a.busMu.Lock()
	defer a.busMu.Unlock()
	return a.bus
}

func (a *airApp) startBus() {
	known := slices.Clone(a.prefs.GetUntracked().KnownEndpoints)
	go func() {
		id, err := airpipe.LoadIdentity(a.identityDir)
		if err != nil {
			return
		}
		bus, err := airpipe.StartBus(airpipe.BusConfig{
			Identity:       id,
			Alias:          func() string { s, _ := a.aliasAtomic.Load().(string); return s },
			Model:          a.model,
			Platform:       a.plat,
			ReceiveDir:     a.receiveDir,
			PublishDir:     a.publishStagingDir,
			AutoAccept:     a.autoAtomic.Load,
			KnownEndpoints: known,
			OnPeersChanged: func(list []airpipe.PeerInfo) {
				ips := localDisplayAddresses()
				a.cx.Post(func() {
					a.lanIPs.Set(ips)
					a.onPeersUpdated(list)
				})
			},
			OnEndpointSeen: func(ep string) {
				a.cx.Post(func() { a.rememberEndpoint(ep) })
			},
			OnClipTextReq: func(peer airpipe.PeerInfo, req airpipe.ClipTextRequest) {
				a.cx.Post(func() { a.onRemoteClipTextReq(peer, req) })
			},
			OnClipImage: func(peer airpipe.PeerInfo, png []byte) {
				a.cx.Post(func() { a.onRemoteClipImage(peer, png) })
			},
			OnProgress: func(pr airpipe.TransferProgress) {
				a.cx.Post(func() {
					cur := a.transferring.GetUntracked()
					if pr.Done {
						// Keep multi-file batch banner active between files until the batch finishes.
						if cur != nil && cur.Outgoing && cur.Total > 1 && cur.Index < cur.Total {
							return
						}
						a.transferring.Set(nil)
						return
					}
					pct := 0
					if pr.Total > 0 {
						pct = int(pr.Bytes * 100 / pr.Total)
					}
					next := &activeProgress{
						Name:     filepath.Base(pr.FileName),
						Percent:  pct,
						Outgoing: pr.Direction == "out",
					}
					if cur != nil && cur.Outgoing == next.Outgoing && cur.Total > 1 {
						next.Total = cur.Total
						next.Index = cur.Index
						if cur.Name != "" && cur.Name != next.Name && next.Index < next.Total {
							next.Index++
						}
					}
					a.transferring.Set(next)
				})
			},
			OnFileReceived: func(peer airpipe.PeerInfo, rf airpipe.ReceivedFile) {
				a.cx.Post(func() { a.onRemoteFile(peer, rf) })
			},
			OnBatchReceived: func(peer airpipe.PeerInfo, rfs []airpipe.ReceivedFile) {
				a.cx.Post(func() { a.onRemoteFileBatch(peer, rfs) })
			},
			OnPublish: func(peer airpipe.PeerInfo, req airpipe.PublishRequest) {
				a.cx.Post(func() { a.onRemotePublish(peer, req) })
			},
		})
		if err != nil {
			return
		}
		a.busMu.Lock()
		if a.shuttingDown.Load() {
			a.busMu.Unlock()
			bus.Stop()
			return
		}
		a.bus = bus
		if desktop.IsAvailable(a.cx) && a.cx.DataDir() != "" {
			if srv, ipcErr := bus.StartIPCServer(filepath.Join(a.cx.DataDir(), "ctl.sock")); ipcErr == nil {
				a.ipc = srv
			}
		}
		a.busMu.Unlock()

		a.cx.Post(func() {
			if a.shuttingDown.Load() {
				return
			}
			a.lanIPs.Set(localDisplayAddresses())
			a.startBonjour(bus)
			a.flushPendingShares()
		})
	}()
}

func (a *airApp) rememberEndpoint(ep string) {
	if ep == "" {
		return
	}
	a.prefs.Update(func(p prefs) prefs {
		if slices.Contains(p.KnownEndpoints, ep) {
			return p
		}
		next := append([]string{ep}, p.KnownEndpoints...)
		if len(next) > 24 {
			next = next[:24]
		}
		p.KnownEndpoints = next
		return p
	})
}

func localDisplayAddresses() []string {
	ips := airpipe.LANAddresses()
	for _, ov := range airpipe.OverlayAddresses() {
		if ip := net.ParseIP(ov); ip != nil && ip.To4() != nil && !slices.Contains(ips, ov) {
			ips = append(ips, ov)
		}
	}
	return ips
}

func desktopUpdaterAvailable(cx *core.Scope) bool {
	if !desktop.IsAvailable(cx) || core.App().Development {
		return false
	}
	_, configured := core.UpdaterConfigured()
	return configured
}

func (a *airApp) shutdown() {
	a.shutdownOnce.Do(func() {
		a.shuttingDown.Store(true)

		a.transferMu.Lock()
		cancel := a.transferCancel
		a.transferCancel = nil
		a.transferMu.Unlock()
		if cancel != nil {
			cancel()
		}

		a.busMu.Lock()
		b, ipc, stops := a.bus, a.ipc, a.bonjourStops
		a.bus = nil
		a.ipc = nil
		a.bonjourStops = nil
		a.busMu.Unlock()

		for _, stop := range stops {
			if stop != nil {
				stop()
			}
		}
		if ipc != nil {
			ipc.Close()
		}
		if b != nil {
			b.Stop()
		}

		a.stopAndroidResidentService()
		a.syncTransferWakeLock(false)
		if a.keepAlive != nil && a.keepAlive.iosLease != nil {
			a.keepAlive.iosLease.Release()
		}
		if a.tempDir != "" {
			_ = os.RemoveAll(a.tempDir)
		}
	})
}

func (a *airApp) quitApp() {
	a.shutdown()
	a.cx.Quit()
}

func (a *airApp) startBonjour(bus *airpipe.Bus) {
	if !a.cx.Env().CanDiscoverServices() || a.shuttingDown.Load() {
		return
	}
	alias, _ := a.aliasAtomic.Load().(string)
	if alias == "" {
		alias = "AirSend"
	}
	stopAdv, _ := a.cx.AdvertiseService(core.LocalService{
		Name: alias,
		Type: airpipe.BonjourService,
		Port: bus.Port(),
	}, nil)
	stopBrowse, _ := a.cx.BrowseServices(airpipe.BonjourService, func(ev core.ServiceEvent) {
		if ev.Removed || ev.Err != nil || ev.Service.Host == "" {
			return
		}
		host := strings.TrimSuffix(ev.Service.Host, ".")
		port := ev.Service.Port
		if port == 0 {
			port = airpipe.DefaultPort
		}
		go func() {
			ips, err := net.LookupHost(host)
			if err != nil {
				bus.ConnectEndpoint(host, port)
				return
			}
			for _, ipStr := range ips {
				ip := net.ParseIP(ipStr)
				if ip == nil || ip.IsLoopback() {
					continue
				}
				if ip.To4() != nil || !ip.IsLinkLocalUnicast() {
					bus.ConnectEndpoint(ip.String(), port)
				}
			}
		}()
	})
	a.busMu.Lock()
	if a.shuttingDown.Load() {
		a.busMu.Unlock()
		if stopAdv != nil {
			stopAdv()
		}
		if stopBrowse != nil {
			stopBrowse()
		}
		return
	}
	if stopAdv != nil {
		a.bonjourStops = append(a.bonjourStops, stopAdv)
	}
	if stopBrowse != nil {
		a.bonjourStops = append(a.bonjourStops, stopBrowse)
	}
	a.busMu.Unlock()
}

// startClipboardWatcher monitors OS pasteboard sequence count on non-iOS hosts
// (avoiding iOS background paste banners) and pushes newly copied text, screenshots,
// or Finder files automatically over the persistent AirPipe tunnel.
func (a *airApp) startClipboardWatcher() {
	if a.cx.Env().OS() == core.OSIOS {
		return
	}
	a.pollClipboardOnce()
	var tick func()
	tick = func() {
		if a.shuttingDown.Load() {
			return
		}
		a.pollClipboardOnce()
		a.cx.AfterFunc(650*time.Millisecond, tick)
	}
	a.cx.AfterFunc(650*time.Millisecond, tick)
}

func (a *airApp) pollClipboardOnce() {
	if a.shuttingDown.Load() {
		return
	}
	if !a.prefs.GetUntracked().AutoClipboard || !a.hasReadyTargetUntracked() || a.currentBus() == nil {
		// Passively track OS clipboard sequence count while idle/offline or before a manual target
		// is chosen so connecting or selecting a peer never blasts stale clipboard contents.
		a.cx.ClipboardChangeCount(func(cnt int64) {
			a.clip.PassiveSyncChangeCount(cnt)
		})
		return
	}
	epoch, ok := a.clip.TryBeginRead()
	if !ok {
		return
	}
	finish := a.clip.EndRead

	a.cx.ClipboardChangeCount(func(cnt int64) {
		if !a.clip.ShouldInspectChangeCount(epoch, cnt) {
			finish()
			return
		}

		// Inspect copied files -> copied screenshot/image -> copied text
		a.cx.ReadClipboardFiles(func(uris []string) {
			if len(uris) > 0 {
				var paths []string
				for _, u := range uris {
					if p, ok := fileURLToPath(u); ok {
						if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Size() <= maxAutoClipboardFileBytes {
							paths = append(paths, p)
						}
					}
				}
				if len(paths) > 0 && a.clip.ClaimAutoOutbound(epoch, canonicalFilesDigest(paths)) {
					a.sendLocalPaths(paths, true, true)
				}
				finish()
				return
			}
			a.cx.ReadClipboardImage(func(img core.ClipboardImage, ok bool, err error) {
				if err == nil && ok && len(img.PNG) > 0 {
					if a.clip.ClaimAutoOutbound(epoch, canonicalImageDigest(img.PNG)) {
						a.pushClipboardImageNow(img.PNG, false, true)
					}
					finish()
					return
				}
				a.cx.ReadClipboard(func(txt string) {
					trimmed := strings.TrimSpace(txt)
					if trimmed != "" && a.clip.ClaimAutoOutbound(epoch, canonicalTextDigest(trimmed)) {
						a.pushTextNow(trimmed, false, true)
					}
					finish()
				})
			})
		})
	})
}

func (a *airApp) writeLocalClipboardText(text string, onCommitted func()) {
	a.clip.BeginProgrammaticWrite(canonicalTextDigest(text))
	a.cx.SetClipboard(text)
	switch a.cx.Env().OS() {
	case core.OSAndroid:
		// HasClipboardText reads only primary ClipDescription (no Android 12+ paste toast)
		// and executes FIFO right after SetClipboard on the Android UI thread.
		a.cx.HasClipboardText(func(bool) {
			if onCommitted != nil {
				onCommitted()
			}
		})
	case core.OSIOS:
		if onCommitted != nil {
			onCommitted()
		}
	default:
		a.cx.ClipboardChangeCount(func(cnt int64) {
			a.clip.FinishProgrammaticWrite(cnt)
			if onCommitted != nil {
				onCommitted()
			}
		})
	}
}

func (a *airApp) writeLocalClipboardImage(png []byte) {
	a.clip.BeginProgrammaticWrite(canonicalImageDigest(png))
	a.cx.SetClipboardImage(png)
	a.cx.ClipboardChangeCount(a.clip.FinishProgrammaticWrite)
}

func (a *airApp) writeLocalClipboardFiles(paths []string, done func(error)) {
	a.clip.BeginProgrammaticWrite(canonicalFilesDigest(paths))
	a.cx.WriteClipboardFiles(paths, func(err error) {
		a.cx.ClipboardChangeCount(a.clip.FinishProgrammaticWrite)
		if done != nil {
			done(err)
		}
	})
}

func (a *airApp) onPeersUpdated(list []airpipe.PeerInfo) {
	a.peers.Set(list)
	sel := a.selectedHex.GetUntracked()
	if sel != "" {
		found := false
		for _, p := range list {
			if p.ID.Hex() == sel {
				found = true
				break
			}
		}
		if !found {
			a.selectedHex.Set("")
		}
	}
	if len(list) > 0 && a.hasReadyTargetUntracked() {
		a.flushPendingShares()
	}
}

func (a *airApp) resolveOutboundTarget(list []airpipe.PeerInfo, sel string, manualSingle bool) (targetID airpipe.NodeID, label string, ok bool) {
	if len(list) == 0 {
		return airpipe.NodeID{}, "", false
	}
	if sel != "" {
		for _, p := range list {
			if p.ID.Hex() == sel {
				return p.ID, p.Alias, true
			}
		}
	}
	if manualSingle {
		return airpipe.NodeID{}, "", false
	}
	if len(list) == 1 {
		return list[0].ID, list[0].Alias, true
	}
	return airpipe.NodeID{}, locales.AllPeersChip(a.cx, fmt.Sprintf("%d", len(list))), true
}

func (a *airApp) hasReadyTargetTracked() bool {
	_, _, ok := a.resolveOutboundTarget(a.peers.Get(), a.selectedHex.Get(), a.prefs.Get().ManualSingleTarget)
	return ok
}

func (a *airApp) hasReadyTargetUntracked() bool {
	_, _, ok := a.resolveOutboundTarget(a.peers.GetUntracked(), a.selectedHex.GetUntracked(), a.prefs.GetUntracked().ManualSingleTarget)
	return ok
}

func (a *airApp) requireReadyTarget(showFeedback bool) (airpipe.NodeID, string, bool) {
	list := a.peers.GetUntracked()
	if len(list) == 0 {
		if showFeedback {
			a.haptic(core.HapticWarning)
			a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.NoTargetPeer(a.cx)})
		}
		return airpipe.NodeID{}, "", false
	}
	id, label, ok := a.resolveOutboundTarget(list, a.selectedHex.GetUntracked(), a.prefs.GetUntracked().ManualSingleTarget)
	if !ok {
		if showFeedback {
			a.haptic(core.HapticWarning)
			a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.NeedSelectPeerToast(a.cx)})
		}
		return airpipe.NodeID{}, "", false
	}
	return id, label, true
}

func (a *airApp) onRemoteClipTextReq(peer airpipe.PeerInfo, req airpipe.ClipTextRequest) {
	a.writeLocalClipboardText(req.Text, func() {
		if req.Ack != nil {
			req.Ack(nil)
		}
	})
	if req.Quiet {
		return
	}
	a.prependFeed(feedItem{
		ID:        airpipe.RandomHex(6),
		Kind:      "text",
		Direction: "in",
		PeerAlias: peer.Alias,
		Title:     singleLinePreview(req.Text, 48),
		Text:      req.Text,
		At:        time.Now().Unix(),
	})
	a.haptic(core.HapticSuccess)
	a.notifyIfBackground(core.Notification{
		ID:     "clip-" + airpipe.RandomHex(4),
		Title:  locales.ReceivedText(a.cx, peer.Alias),
		Body:   singleLinePreview(req.Text, 90),
		Silent: true,
	})
	a.toaster.Show(ui.ToastContent{
		Type:        ui.ToastSuccess,
		Title:       locales.ReceivedText(a.cx, peer.Alias),
		Description: singleLinePreview(req.Text, 44),
	})
}

func (a *airApp) onRemoteClipText(peer airpipe.PeerInfo, text string) {
	a.onRemoteClipTextReq(peer, airpipe.ClipTextRequest{Text: text})
}

func (a *airApp) onRemoteClipImage(peer airpipe.PeerInfo, png []byte) {
	a.writeLocalClipboardImage(png)
	savedPath := a.storeClipboardImage(png)
	title := locales.ClipboardImageTitle(a.cx, formatSize(int64(len(png))))
	a.prependFeed(feedItem{
		ID:        airpipe.RandomHex(6),
		Kind:      "image",
		Direction: "in",
		PeerAlias: peer.Alias,
		Title:     title,
		Path:      savedPath,
		Size:      int64(len(png)),
		At:        time.Now().Unix(),
	})
	a.haptic(core.HapticSuccess)
	a.notifyIfBackground(core.Notification{
		ID:     "img-" + airpipe.RandomHex(4),
		Title:  locales.ReceivedImage(a.cx, peer.Alias),
		Body:   title,
		Silent: true,
	})
	a.toaster.Show(ui.ToastContent{
		Type:  ui.ToastSuccess,
		Title: locales.ReceivedImage(a.cx, peer.Alias),
	})
}

func (a *airApp) onRemoteFile(peer airpipe.PeerInfo, rf airpipe.ReceivedFile) {
	a.transferring.Set(nil)
	recvDir := a.receiveDir()
	if rf.Gallery {
		if mobile.IsAvailable(a.cx) {
			origPath := rf.Path
			pairedVid := findPairedLivePhotoVideo(origPath)
			saveMediaToLibrary(a.cx, origPath, pairedVid, filepath.Base(origPath), rf.MIME, rf.ModUnix, func(savedPath string, err error) {
				a.cx.Post(func() {
					if rf.Ack != nil {
						rf.Ack(savedPath, err)
					}
					if err != nil {
						return
					}
					a.reclaimMigratedSandboxFiles(recvDir, origPath, pairedVid)
					if !rf.Quiet {
						a.recordIncomingFile(peer, rf)
					}
				})
			})
			return
		}
		if rf.Ack != nil {
			rf.Ack(rf.Relative, nil)
		}
	} else if mobile.IsAvailable(a.cx) && !rf.Clipboard && a.prefs.GetUntracked().saveMediaToGalleryEnabled() && (isImagePath(rf.Path) || isVideoPath(rf.Path)) {
		// Automatically save incoming photos & videos to the system Gallery asynchronously without blocking network ACKs,
		// then remove the duplicate private sandbox copy once confirmed saved.
		// If this is a companion Live Photo motion video whose paired still image already sits next to it, skip importing it standalone.
		if rf.SubRole != airpipe.MediaRoleLiveVideo && !(isVideoPath(rf.Path) && hasPairedLivePhotoImage(rf.Path)) {
			origPath := rf.Path
			pairedVid := findPairedLivePhotoVideo(origPath)
			saveMediaToLibrary(a.cx, origPath, pairedVid, filepath.Base(origPath), rf.MIME, rf.ModUnix, func(_ string, err error) {
				if err != nil {
					return
				}
				a.cx.Post(func() {
					a.reclaimMigratedSandboxFiles(recvDir, origPath, pairedVid)
				})
			})
		}
	}
	if rf.Clipboard && rf.Path != "" && desktop.IsAvailable(a.cx) {
		a.writeLocalClipboardFiles([]string{rf.Path}, nil)
	}
	if a.cx.Env().OS() == core.OSIOS && !rf.Clipboard && !rf.Gallery && strings.Contains(filepath.ToSlash(rf.Relative), "/") && !(a.prefs.GetUntracked().saveMediaToGalleryEnabled() && (isImagePath(rf.Path) || isVideoPath(rf.Path))) {
		if zipPath, zipSize, _ := packIOSReceivedFolders(recvDir, []airpipe.ReceivedFile{rf}); zipPath != "" {
			rf.Path = zipPath
			rf.Name = filepath.Base(zipPath)
			rf.Relative = filepath.Base(zipPath)
			rf.Size = zipSize
		}
	} else if a.cx.Env().OS() == core.OSAndroid && !rf.Clipboard && !rf.Gallery && !(a.prefs.GetUntracked().saveMediaToGalleryEnabled() && (isImagePath(rf.Path) || isVideoPath(rf.Path))) {
		a.mirrorReceivedFilesToAndroidSAF([]airpipe.ReceivedFile{rf})
	}
	if rf.Quiet {
		return
	}
	a.recordIncomingFile(peer, rf)
}

// onRemotePublish stages media through the normal inbound file path, puts the
// composed text on the clipboard, then hands the draft to the target router.
func (a *airApp) onRemotePublish(peer airpipe.PeerInfo, req airpipe.PublishRequest) {
	if req.Draft.DraftID == "" {
		req.Draft.DraftID = publishDraftID()
	}
	for _, p := range req.Files {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		mime := airpipe.GuessMIME(p)
		a.onRemoteFile(peer, airpipe.ReceivedFile{
			Name:     filepath.Base(p),
			Path:     p,
			Relative: filepath.Base(p),
			Size:     st.Size(),
			MIME:     mime,
			Gallery:  mobile.IsAvailable(a.cx) && (isImagePath(p) || isVideoPath(p)),
		})
	}
	pp := &pendingPublish{req: req, files: slices.Clone(req.Files)}
	a.registerPending(pp)
	a.prunePublishStaging()
	// Wait for the clipboard write to land before launching the target app:
	// Android blocks clipboard writes once our app loses focus.
	if text := publishClipboardText(req.Draft); text != "" {
		a.writeLocalClipboardText(text, func() { a.routePublish(req.Draft) })
		return
	}
	a.routePublish(req.Draft)
}

// publishClipboardText is what lands on the peer clipboard. 小红书 topics are
// not auto-filled, so for that target the clipboard carries only the hashtag line.
func publishClipboardText(d airpipe.PublishDraft) string {
	if d.Target == "xhs" && len(d.Tags) > 0 {
		var tags []string
		for _, t := range d.Tags {
			t = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "#"))
			if t != "" {
				tags = append(tags, "#"+t)
			}
		}
		if len(tags) > 0 {
			return strings.Join(tags, " ")
		}
	}
	return airpipe.ComposePublishText(d)
}

func (a *airApp) publishStagingDir() string {
	base := a.cx.DataDir()
	if base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "publish-staging")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func (a *airApp) prunePublishStaging() {
	dir := a.publishStagingDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	active := map[string]bool{}
	a.publishMu.Lock()
	for _, pp := range a.pendingPublishes {
		if pp == nil {
			continue
		}
		for _, f := range pp.files {
			active[filepath.Clean(f)] = true
		}
	}
	a.publishMu.Unlock()

	cutoff := time.Now().Add(-2 * time.Hour)
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		if active[filepath.Clean(full)] {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(full)
		}
	}
}

func (a *airApp) onRemoteFileBatch(peer airpipe.PeerInfo, rfs []airpipe.ReceivedFile) {
	if len(rfs) == 0 {
		return
	}
	if len(rfs) == 1 {
		a.onRemoteFile(peer, rfs[0])
		return
	}
	a.transferring.Set(nil)

	// Index paired Live Photo companion videos by GroupID and normalized stem inside this batch
	// so Gallery import merges still + video into a single Live Photo / Motion Photo instead of 2 separate items!
	pairedVideos := map[string]int{}
	pairedVideosByStem := map[string]int{}
	consumedAsCompanion := map[int]bool{}
	for idx, rf := range rfs {
		if rf.SubRole == airpipe.MediaRoleLiveVideo && rf.GroupID != "" {
			pairedVideos[rf.GroupID] = idx
		}
		if isVideoPath(rf.Path) && !rf.Clipboard {
			stem := strings.ToLower(strings.TrimSuffix(rf.Path, filepath.Ext(rf.Path)))
			if _, exists := pairedVideosByStem[stem]; !exists {
				pairedVideosByStem[stem] = idx
			}
		}
	}
	isMobile := mobile.IsAvailable(a.cx)
	autoGallery := isMobile && a.prefs.GetUntracked().saveMediaToGalleryEnabled()
	// Pre-mark companion Live Photo videos in this batch before iterating in case the video precedes its still image.
	for idx, rf := range rfs {
		wantSave := rf.Gallery || (autoGallery && !rf.Clipboard && isImagePath(rf.Path))
		if !wantSave || !isImagePath(rf.Path) {
			continue
		}
		if rf.GroupID != "" {
			if vIdx, ok := pairedVideos[rf.GroupID]; ok && vIdx != idx {
				consumedAsCompanion[vIdx] = true
				continue
			}
		}
		stem := strings.ToLower(strings.TrimSuffix(rf.Path, filepath.Ext(rf.Path)))
		if vIdx, ok := pairedVideosByStem[stem]; ok && vIdx != idx {
			consumedAsCompanion[vIdx] = true
		}
	}

	recvDir := a.receiveDir()
	var clipPaths []string
	loud := make([]airpipe.ReceivedFile, 0, len(rfs))
	for idx, rf := range rfs {
		if rf.Gallery {
			if consumedAsCompanion[idx] {
				continue
			}
			if isMobile {
				pairedVid := ""
				var companionAck func(string, error)
				if rf.GroupID != "" {
					if vIdx, ok := pairedVideos[rf.GroupID]; ok && vIdx != idx {
						pairedVid = rfs[vIdx].Path
						companionAck = rfs[vIdx].Ack
					}
				}
				if pairedVid == "" && isImagePath(rf.Path) {
					stem := strings.ToLower(strings.TrimSuffix(rf.Path, filepath.Ext(rf.Path)))
					if vIdx, ok := pairedVideosByStem[stem]; ok && vIdx != idx {
						pairedVid = rfs[vIdx].Path
						companionAck = rfs[vIdx].Ack
					}
				}
				if pairedVid == "" {
					pairedVid = findPairedLivePhotoVideo(rf.Path)
				}
				curRF := rf
				saveMediaToLibrary(a.cx, curRF.Path, pairedVid, filepath.Base(curRF.Path), curRF.MIME, curRF.ModUnix, func(savedPath string, err error) {
					a.cx.Post(func() {
						if err == nil {
							a.reclaimMigratedSandboxFiles(recvDir, curRF.Path, pairedVid)
						}
						if curRF.Ack != nil {
							curRF.Ack(savedPath, err)
						}
						if companionAck != nil {
							companionAck(savedPath, err)
						}
					})
				})
			} else if rf.Ack != nil {
				rf.Ack(rf.Relative, nil)
			}
		} else if autoGallery && !rf.Clipboard && (isImagePath(rf.Path) || isVideoPath(rf.Path)) && !consumedAsCompanion[idx] {
			if rf.SubRole != airpipe.MediaRoleLiveVideo && !(isVideoPath(rf.Path) && hasPairedLivePhotoImage(rf.Path)) {
				pairedVid := ""
				if rf.GroupID != "" {
					if vIdx, ok := pairedVideos[rf.GroupID]; ok && vIdx != idx {
						pairedVid = rfs[vIdx].Path
					}
				}
				if pairedVid == "" && isImagePath(rf.Path) {
					stem := strings.ToLower(strings.TrimSuffix(rf.Path, filepath.Ext(rf.Path)))
					if vIdx, ok := pairedVideosByStem[stem]; ok && vIdx != idx {
						pairedVid = rfs[vIdx].Path
					}
				}
				if pairedVid == "" {
					pairedVid = findPairedLivePhotoVideo(rf.Path)
				}
				curRF := rf
				saveMediaToLibrary(a.cx, curRF.Path, pairedVid, filepath.Base(curRF.Path), curRF.MIME, curRF.ModUnix, func(_ string, err error) {
					if err != nil {
						return
					}
					a.cx.Post(func() {
						a.reclaimMigratedSandboxFiles(recvDir, curRF.Path, pairedVid)
					})
				})
			}
		}
		if rf.Clipboard && rf.Path != "" {
			clipPaths = append(clipPaths, rf.Path)
		}
		if !rf.Quiet && !consumedAsCompanion[idx] {
			loud = append(loud, rf)
		}
	}
	if len(clipPaths) > 0 && desktop.IsAvailable(a.cx) {
		a.writeLocalClipboardFiles(clipPaths, nil)
	}
	if a.cx.Env().OS() == core.OSIOS {
		// Only pack non-media folder items (or all folder items when auto-gallery is off) into a clean shareable .zip
		candidates := make([]airpipe.ReceivedFile, 0, len(loud))
		for _, rf := range loud {
			if autoGallery && (isImagePath(rf.Path) || isVideoPath(rf.Path)) {
				continue
			}
			candidates = append(candidates, rf)
		}
		if zipPath, zipSize, packedSet := packIOSReceivedFolders(a.receiveDir(), candidates); zipPath != "" {
			compacted := make([]airpipe.ReceivedFile, 0, len(loud))
			insertedZip := false
			for _, rf := range loud {
				if packedSet[rf.Path] {
					if !insertedZip {
						insertedZip = true
						compacted = append(compacted, airpipe.ReceivedFile{
							Name:     filepath.Base(zipPath),
							Path:     zipPath,
							Relative: filepath.Base(zipPath),
							Size:     zipSize,
							MIME:     "application/zip",
						})
					}
					continue
				}
				compacted = append(compacted, rf)
			}
			loud = compacted
		}
	} else if a.cx.Env().OS() == core.OSAndroid {
		nonGallery := make([]airpipe.ReceivedFile, 0, len(rfs))
		for idx, rf := range rfs {
			if rf.Clipboard || rf.Gallery || consumedAsCompanion[idx] {
				continue
			}
			if autoGallery && (isImagePath(rf.Path) || isVideoPath(rf.Path)) {
				continue
			}
			nonGallery = append(nonGallery, rf)
		}
		a.mirrorReceivedFilesToAndroidSAF(nonGallery)
	}
	if len(loud) == 0 {
		return
	}

	// Coalesce feed update into a single signal mutation (capping to the 25 most recent rows)
	// and fire 1 haptic + 1 toast + 1 background notification for the entire batch instead of N!
	now := time.Now().Unix()
	batchFeed := make([]feedItem, 0, min(len(loud), 25))
	start := max(0, len(loud)-25)
	for i := len(loud) - 1; i >= start; i-- {
		rf := loud[i]
		labelPath := rf.Path
		if labelPath == "" {
			labelPath = rf.Name
		}
		kind := "file"
		if isImagePath(labelPath) {
			kind = "image"
		} else if isVideoPath(labelPath) {
			kind = "video"
		}
		batchFeed = append(batchFeed, feedItem{
			ID:        airpipe.RandomHex(6),
			Kind:      kind,
			Direction: "in",
			PeerAlias: peer.Alias,
			Title:     filepath.Base(labelPath),
			Path:      existingFeedPath(rf.Path),
			Size:      rf.Size,
			At:        now,
		})
	}
	a.prependFeedBatch(batchFeed)

	firstTitle := loud[0].Path
	if firstTitle == "" {
		firstTitle = loud[0].Name
	}
	desc := fmt.Sprintf("%s (+%d)", filepath.Base(firstTitle), len(loud)-1)
	a.haptic(core.HapticSuccess)
	a.notifyIfBackground(core.Notification{
		ID:     "file-" + airpipe.RandomHex(4),
		Title:  locales.ReceivedFile(a.cx, peer.Alias),
		Body:   desc,
		Silent: true,
	})
	a.toaster.Show(ui.ToastContent{
		Type:        ui.ToastSuccess,
		Title:       locales.ReceivedFile(a.cx, peer.Alias),
		Description: desc,
	})
}

func (a *airApp) recordIncomingFile(peer airpipe.PeerInfo, rf airpipe.ReceivedFile) {
	labelPath := rf.Path
	if labelPath == "" {
		labelPath = rf.Name
	}
	title := filepath.Base(labelPath)
	kind := "file"
	if isImagePath(labelPath) {
		kind = "image"
	} else if isVideoPath(labelPath) {
		kind = "video"
	}
	a.prependFeed(feedItem{
		ID:        airpipe.RandomHex(6),
		Kind:      kind,
		Direction: "in",
		PeerAlias: peer.Alias,
		Title:     title,
		Path:      existingFeedPath(rf.Path),
		Size:      rf.Size,
		At:        time.Now().Unix(),
	})
	a.haptic(core.HapticSuccess)
	a.notifyIfBackground(core.Notification{
		ID:     "file-" + airpipe.RandomHex(4),
		Title:  locales.ReceivedFile(a.cx, peer.Alias),
		Body:   title,
		Silent: true,
	})
	a.toaster.Show(ui.ToastContent{
		Type:        ui.ToastSuccess,
		Title:       locales.ReceivedFile(a.cx, peer.Alias),
		Description: title,
	})
}

func existingFeedPath(p string) string {
	if p == "" {
		return ""
	}
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		return ""
	}
	return p
}

// removeSandboxFileAndEmptyParents removes filePath strictly when located beneath baseDir,
// then prunes any newly emptied parent subdirectories up to (but never including) baseDir.
func removeSandboxFileAndEmptyParents(baseDir, filePath string) bool {
	if baseDir == "" || filePath == "" {
		return false
	}
	absBase, err1 := filepath.Abs(baseDir)
	absFile, err2 := filepath.Abs(filePath)
	if err1 != nil || err2 != nil {
		return false
	}
	cleanBase := filepath.Clean(absBase)
	cleanRoot := cleanBase + string(os.PathSeparator)
	cleanFile := filepath.Clean(absFile)
	if !strings.HasPrefix(cleanFile, cleanRoot) {
		return false
	}
	if err := os.Remove(cleanFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	for dir := filepath.Dir(cleanFile); dir != cleanBase && strings.HasPrefix(dir, cleanRoot); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			break
		}
	}
	return true
}

func (a *airApp) reclaimMigratedSandboxFiles(baseDir string, paths ...string) {
	var removed []string
	for _, p := range paths {
		if p != "" && removeSandboxFileAndEmptyParents(baseDir, p) {
			removed = append(removed, p)
		}
	}
	if len(removed) > 0 {
		a.clearFeedPaths(removed...)
	}
}

func (a *airApp) clearFeedPaths(paths ...string) {
	if len(paths) == 0 {
		return
	}
	target := make(map[string]bool, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		target[filepath.Clean(p)] = true
		if abs, err := filepath.Abs(p); err == nil {
			target[filepath.Clean(abs)] = true
		}
	}
	cur := a.feed.GetUntracked()
	changed := false
	var next []feedItem
	for i, it := range cur {
		if it.Path == "" {
			continue
		}
		match := target[filepath.Clean(it.Path)]
		if !match {
			if abs, err := filepath.Abs(it.Path); err == nil && target[filepath.Clean(abs)] {
				match = true
			}
		}
		if match {
			if !changed {
				next = slices.Clone(cur)
				changed = true
			}
			next[i].Path = ""
		}
	}
	if changed {
		a.feed.Set(next)
	}
}

func (a *airApp) removeFeedItem(id string) {
	cur := a.feed.GetUntracked()
	next := make([]feedItem, 0, len(cur))
	for _, it := range cur {
		if it.ID != id {
			next = append(next, it)
		}
	}
	if len(next) == len(cur) {
		return
	}
	a.feed.Set(next)
	a.haptic(core.HapticSelection)
}

func (a *airApp) clearFeed() {
	if len(a.feed.GetUntracked()) == 0 {
		return
	}
	a.feed.Set([]feedItem{})
	a.haptic(core.HapticSelection)
}

func (a *airApp) toggleRecentOpen() {
	a.prefs.Update(func(p prefs) prefs { p.ShowRecent = !p.ShowRecent; return p })
	a.haptic(core.HapticSelection)
}

func (a *airApp) prependFeed(it feedItem) {
	a.prependFeedBatch([]feedItem{it})
}

func (a *airApp) prependFeedBatch(items []feedItem) {
	if len(items) == 0 {
		return
	}
	cur := a.feed.GetUntracked()
	next := make([]feedItem, 0, min(len(cur)+len(items), 25))
	for _, it := range items {
		if len(next) >= 25 {
			break
		}
		next = append(next, it)
	}
	for _, old := range cur {
		if len(next) >= 25 {
			break
		}
		next = append(next, old)
	}
	a.feed.Set(next)
}

func (a *airApp) submitDraftText() {
	txt := strings.TrimSpace(a.draftText.GetUntracked())
	if txt == "" {
		return
	}
	a.draftText.Set("")
	if !a.clip.AllowManualSend(canonicalTextDigest(txt), false) {
		return
	}
	a.pushTextNow(txt, true, false)
}

func (a *airApp) pushTextNow(txt string, showFeedback, autoSync bool) {
	txt = strings.TrimSpace(txt)
	if txt == "" {
		return
	}
	targetID, targetLabel, ok := a.requireReadyTarget(showFeedback && !autoSync)
	if !ok {
		return
	}
	b := a.currentBus()
	if b == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		err := b.PushClipText(ctx, targetID, txt, autoSync)
		if errors.Is(err, airpipe.ErrEchoSuppressed) {
			return
		}
		a.cx.Post(func() {
			if err != nil {
				if showFeedback {
					a.haptic(core.HapticError)
					a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: a.friendlySendError(err)})
				}
				return
			}
			a.prependFeed(feedItem{
				ID:        airpipe.RandomHex(6),
				Kind:      "text",
				Direction: "out",
				PeerAlias: targetLabel,
				Title:     singleLinePreview(txt, 48),
				Text:      txt,
				At:        time.Now().Unix(),
			})
			if showFeedback {
				a.haptic(core.HapticSuccess)
				a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.SentText(a.cx, targetLabel)})
			}
		})
	}()
}

func (a *airApp) pushClipboardImageNow(png []byte, showFeedback, autoSync bool) {
	if len(png) == 0 {
		return
	}
	targetID, targetLabel, ok := a.requireReadyTarget(showFeedback && !autoSync)
	if !ok {
		return
	}
	b := a.currentBus()
	if b == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := b.PushClipImage(ctx, targetID, png, autoSync)
		if errors.Is(err, airpipe.ErrEchoSuppressed) {
			return
		}
		a.cx.Post(func() {
			if err != nil {
				if showFeedback {
					a.haptic(core.HapticError)
					a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: a.friendlySendError(err)})
				}
				return
			}
			cached := a.cacheClipboardImage(png)
			a.prependFeed(feedItem{
				ID:        airpipe.RandomHex(6),
				Kind:      "image",
				Direction: "out",
				PeerAlias: targetLabel,
				Title:     locales.ClipboardImageTitle(a.cx, formatSize(int64(len(png)))),
				Path:      cached,
				Size:      int64(len(png)),
				At:        time.Now().Unix(),
			})
			if showFeedback {
				a.haptic(core.HapticSuccess)
				a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.SentText(a.cx, targetLabel)})
			}
		})
	}()
}

func (a *airApp) manualPushClipboard() {
	if _, _, ok := a.requireReadyTarget(true); !ok {
		return
	}
	a.cx.ReadClipboardFiles(func(uris []string) {
		if len(uris) > 0 {
			a.dropURIsAndSend(uris, true)
			return
		}
		a.cx.ReadClipboardImage(func(img core.ClipboardImage, ok bool, err error) {
			if err == nil && ok && len(img.PNG) > 0 {
				if a.clip.AllowManualSend(canonicalImageDigest(img.PNG), true) {
					a.pushClipboardImageNow(img.PNG, true, false)
				}
				return
			}
			a.cx.ReadClipboardItems(func(items []core.ClipboardItem, ierr error) {
				if ierr == nil && a.pushClipboardItems(items) {
					return
				}
				a.cx.ReadClipboard(func(txt string) {
					if strings.TrimSpace(txt) == "" {
						a.toaster.Show(ui.ToastContent{Type: ui.ToastInfo, Title: locales.ClipboardEmpty(a.cx)})
						return
					}
					if a.clip.AllowManualSend(canonicalTextDigest(txt), true) {
						a.pushTextNow(txt, true, false)
					}
				})
			})
		})
	})
}

func (a *airApp) pushClipboardItems(items []core.ClipboardItem) bool {
	var uris []string
	for _, it := range items {
		for _, rep := range it.Representations {
			t := strings.ToLower(strings.TrimSpace(rep.Type))
			if len(rep.Data) == 0 {
				continue
			}
			switch {
			case strings.Contains(t, "file-url") || t == "text/uri-list":
				for _, line := range strings.Split(string(rep.Data), "\n") {
					line = strings.TrimSpace(line)
					if line != "" && !strings.HasPrefix(line, "#") {
						uris = append(uris, line)
					}
				}
			case strings.Contains(t, "png") || strings.Contains(t, "jpeg") || strings.Contains(t, "jpg") || strings.Contains(t, "image"):
				if a.clip.AllowManualSend(canonicalImageDigest(rep.Data), true) {
					a.pushClipboardImageNow(rep.Data, true, false)
				}
				return true
			}
		}
	}
	if len(uris) > 0 {
		a.dropURIsAndSend(uris, true)
		return true
	}
	return false
}

func (a *airApp) pickAndSendPhotos() {
	if _, _, ok := a.requireReadyTarget(true); !ok {
		return
	}
	if hasNativeIOSMediaPicker() {
		pickIOSLibraryMediaStream(a.cx, func(totalAssets int, start func(ctx context.Context) <-chan pickedMediaFile, err error) {
			a.cx.Post(func() {
				if err != nil {
					a.haptic(core.HapticError)
					a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.ErrFailed(a.cx)})
					return
				}
				if totalAssets == 0 || start == nil {
					return
				}
				a.sendPickedMediaPipeline(totalAssets, start)
			})
		})
		return
	}
	if a.cx.Env().OS() == core.OSAndroid && a.cx.HasHost() {
		a.cx.CallHost("media.pick", map[string]any{"limit": 500}, func(res any, err error) {
			a.cx.Post(func() {
				if err != nil {
					a.haptic(core.HapticError)
					a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.ErrFailed(a.cx)})
					return
				}
				m, ok := res.(map[string]any)
				if !ok {
					return
				}
				rawList, _ := m["files"].([]any)
				if len(rawList) == 0 {
					return
				}
				picked := make([]pickedMediaFile, 0, len(rawList))
				for _, entry := range rawList {
					em, ok := entry.(map[string]any)
					if !ok {
						continue
					}
					p, _ := em["path"].(string)
					if p == "" {
						continue
					}
					st, stErr := os.Stat(p)
					if stErr != nil || !st.Mode().IsRegular() {
						continue
					}
					name, _ := em["name"].(string)
					if name == "" {
						name = filepath.Base(p)
					}
					mime, _ := em["mime"].(string)
					if mime == "" {
						mime = airpipe.GuessMIME(name)
					}
					cleanPath := p
					var once sync.Once
					picked = append(picked, pickedMediaFile{
						Path:    cleanPath,
						Name:    name,
						MIME:    mime,
						Size:    st.Size(),
						ModUnix: st.ModTime().Unix(),
						Cleanup: func() {
							once.Do(func() {
								if strings.Contains(filepath.ToSlash(cleanPath), "/airsend-picked/") {
									_ = os.Remove(cleanPath)
								}
							})
						},
					})
				}
				if len(picked) > 0 {
					a.sendPickedMediaFiles(picked)
				}
			})
		})
		return
	}
	a.cx.PickImages(core.PickOptions{Multiple: true, Limit: 500, Format: core.PickCurrent}, func(files []core.PickedFile) {
		if len(files) == 0 {
			return
		}
		out := make([]airpipe.OutgoingFile, 0, len(files))
		paths := make([]string, 0, len(files))
		for _, f := range files {
			if len(f.Data) == 0 {
				continue
			}
			data := f.Data
			name := f.Name
			if name == "" {
				name = "photo-" + time.Now().Format("150405") + ".jpg"
			}
			mime := f.MIME
			if mime == "" {
				mime = airpipe.GuessMIME(name)
			}
			cached := a.cacheBytes(name, data)
			paths = append(paths, cached)
			out = append(out, airpipe.OutgoingFile{
				Name:    name,
				Size:    int64(len(data)),
				ModUnix: f.Modified.Unix(),
				MIME:    mime,
				Open:    func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil },
			})
		}
		if len(out) > 0 {
			a.sendOutgoingFilesWithPaths(out, paths, nil)
		}
	})
}

func (a *airApp) sendPickedMediaFiles(picked []pickedMediaFile) {
	a.sendPickedMediaPipeline(len(picked), func(ctx context.Context) <-chan pickedMediaFile {
		ch := make(chan pickedMediaFile, len(picked))
		for _, item := range picked {
			ch <- item
		}
		close(ch)
		return ch
	})
}

// sendPickedMediaPipeline streams each exported photo/video/Live Photo immediately as soon as
// the first item is ready, deleting each temporary staged file right after its ACK arrives so
// unlimited multi-select never exhausts device flash storage.
func (a *airApp) sendPickedMediaPipeline(expectedTotal int, start func(ctx context.Context) <-chan pickedMediaFile) {
	if expectedTotal <= 0 || start == nil {
		return
	}
	releaseUnused := func() {
		cctx, ccancel := context.WithCancel(context.Background())
		ccancel()
		for it := range start(cctx) {
			if it.Cleanup != nil {
				it.Cleanup()
			}
		}
	}
	targetID, targetLabel, ok := a.requireReadyTarget(true)
	if !ok {
		releaseUnused()
		return
	}
	b := a.currentBus()
	if b == nil {
		releaseUnused()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Hour)
	a.transferMu.Lock()
	if a.transferCancel != nil {
		a.transferCancel()
	}
	a.transferCancel = cancel
	a.transferMu.Unlock()

	stream := start(ctx)
	a.transferring.Set(&activeProgress{Preparing: true, Index: 1, Total: expectedTotal, Outgoing: true})

	go func() {
		defer func() {
			for leftover := range stream {
				if leftover.Cleanup != nil {
					leftover.Cleanup()
				}
			}
			cancel()
			a.transferMu.Lock()
			a.transferCancel = nil
			a.transferMu.Unlock()
		}()

		type sentMeta struct {
			name string
			size int64
		}
		var sentItems []sentMeta
		var sendErr error
		total := expectedTotal
		idx := 0

		// Coalesce available staged photos & Live Photo pairs into micro-batches (up to 6 files / <= 12 MiB)
		// without blocking when only 1 item is ready, so 300+ picked photos fly via FrameMediaBatch while
		// deleting each staged batch from flash storage immediately after its single batch ACK!
		flushMicroBatch := func(batch []pickedMediaFile) error {
			if len(batch) == 0 {
				return nil
			}
			outBatch := make([]airpipe.OutgoingFile, len(batch))
			for k, it := range batch {
				fp := it.Path
				name := it.Name
				if name == "" {
					name = filepath.Base(fp)
				}
				mime := it.MIME
				if mime == "" {
					mime = airpipe.GuessMIME(name)
				}
				outBatch[k] = airpipe.OutgoingFile{
					Name:    name,
					Size:    it.Size,
					ModUnix: it.ModUnix,
					MIME:    mime,
					GroupID: it.GroupID,
					SubRole: it.SubRole,
					Open:    func() (io.ReadCloser, error) { return os.Open(fp) },
				}
			}
			last := outBatch[len(outBatch)-1]
			curIdx, curTotal, curName := idx, total, filepath.Base(last.Name)
			a.cx.Post(func() {
				a.transferring.Set(&activeProgress{
					Name:     curName,
					Percent:  0,
					Index:    curIdx,
					Total:    curTotal,
					Outgoing: true,
				})
			})
			err := b.SendFiles(ctx, targetID, outBatch, nil)
			for _, it := range batch {
				if it.Cleanup != nil {
					it.Cleanup()
				}
			}
			if err != nil {
				return err
			}
			for _, of := range outBatch {
				sentItems = append(sentItems, sentMeta{name: filepath.Base(of.Name), size: of.Size})
			}
			return nil
		}

		var micro []pickedMediaFile
		var microBytes int64

		for {
			if len(micro) == 0 {
				item, ok := <-stream
				if !ok {
					break
				}
				idx++
				if idx > total {
					total = idx
				}
				micro = append(micro, item)
				microBytes = item.Size
				if item.Size > airpipe.MediaFileMaxBytes {
					if err := flushMicroBatch(micro); err != nil {
						sendErr = err
						break
					}
					micro = micro[:0]
					microBytes = 0
					continue
				}
			}

			// Opportunistically pull already-staged sibling items (e.g. paired Live Photo .MOV or prefetched HEICs)
			// without stalling if the exporter is still working on the next asset.
			drainedAll := false
			for len(micro) < 6 && microBytes < airpipe.MediaBatchMaxBytes {
				// If the last item is a Live Photo still image, wait briefly (up to 40ms) for its paired .MOV
				// so the pair stays inside the exact same atomic FrameMediaBatch!
				last := micro[len(micro)-1]
				if last.SubRole == airpipe.MediaRoleLiveStill {
					timer := time.NewTimer(40 * time.Millisecond)
					select {
					case next, ok := <-stream:
						timer.Stop()
						if !ok {
							drainedAll = true
						} else {
							idx++
							if idx > total {
								total = idx
							}
							micro = append(micro, next)
							microBytes += next.Size
						}
					case <-timer.C:
					}
					if drainedAll {
						break
					}
					if micro[len(micro)-1].SubRole == airpipe.MediaRoleLiveStill {
						break
					}
					continue
				}

				select {
				case next, ok := <-stream:
					if !ok {
						drainedAll = true
					} else {
						idx++
						if idx > total {
							total = idx
						}
						if next.Size > airpipe.MediaFileMaxBytes {
							// Flush accumulated photos first, then stream the large 4K video solo
							if err := flushMicroBatch(micro); err != nil {
								if next.Cleanup != nil {
									next.Cleanup()
								}
								sendErr = err
								break
							}
							micro = micro[:0]
							microBytes = 0
							if err := flushMicroBatch([]pickedMediaFile{next}); err != nil {
								sendErr = err
								break
							}
						} else {
							micro = append(micro, next)
							microBytes += next.Size
						}
					}
				default:
					drainedAll = true
				}
				if sendErr != nil || drainedAll {
					break
				}
			}
			if sendErr != nil {
				for _, rem := range micro {
					if rem.Cleanup != nil {
						rem.Cleanup()
					}
				}
				break
			}
			if len(micro) > 0 {
				if err := flushMicroBatch(micro); err != nil {
					sendErr = err
					break
				}
				micro = micro[:0]
				microBytes = 0
			}
		}

		a.cx.Post(func() {
			a.transferring.Set(nil)
			if sendErr != nil {
				if errors.Is(sendErr, context.Canceled) {
					return
				}
				a.haptic(core.HapticError)
				a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: a.friendlySendError(sendErr)})
				return
			}
			if len(sentItems) == 0 {
				return
			}
			now := time.Now().Unix()
			startIdx := max(0, len(sentItems)-25)
			batchFeed := make([]feedItem, 0, len(sentItems)-startIdx)
			for i := len(sentItems) - 1; i >= startIdx; i-- {
				f := sentItems[i]
				kind := "file"
				if isImagePath(f.name) {
					kind = "image"
				} else if isVideoPath(f.name) {
					kind = "video"
				}
				batchFeed = append(batchFeed, feedItem{
					ID:        airpipe.RandomHex(6),
					Kind:      kind,
					Direction: "out",
					PeerAlias: targetLabel,
					Title:     f.name,
					Size:      f.size,
					At:        now,
				})
			}
			a.prependFeedBatch(batchFeed)
			desc := sentItems[0].name
			if len(sentItems) > 1 {
				desc = fmt.Sprintf("%s (+%d)", desc, len(sentItems)-1)
			}
			a.haptic(core.HapticSuccess)
			a.toaster.Show(ui.ToastContent{
				Type:        ui.ToastSuccess,
				Title:       locales.SentFile(a.cx, targetLabel),
				Description: desc,
			})
		})
	}()
}

func (a *airApp) pickAndSendFiles() {
	if _, _, ok := a.requireReadyTarget(true); !ok {
		return
	}
	a.cx.PickFiles(core.PickFilesOptions{Multiple: true, Limit: 500}, func(files []core.File, err error) {
		if err != nil || len(files) == 0 {
			return
		}
		out := make([]airpipe.OutgoingFile, 0, len(files))
		for _, f := range files {
			file := f
			out = append(out, airpipe.OutgoingFile{
				Name:    file.Name,
				Size:    file.Size,
				ModUnix: file.Modified.Unix(),
				MIME:    file.MIME,
				Open:    func() (io.ReadCloser, error) { return file.Open() },
			})
		}
		a.sendOutgoingFiles(out)
	})
}

func (a *airApp) dropURIsAndSend(uris []string, asClipboard bool) {
	if len(uris) == 0 {
		return
	}
	if _, _, ok := a.requireReadyTarget(true); !ok {
		return
	}
	var localPaths []string
	var out []airpipe.OutgoingFile
	for _, u := range uris {
		if p, ok := fileURLToPath(u); ok {
			localPaths = append(localPaths, p)
			continue
		}
		if f, err := core.FileFromURL(u); err == nil {
			file := f
			out = append(out, airpipe.OutgoingFile{
				Name:      file.Name,
				Size:      file.Size,
				MIME:      file.MIME,
				Clipboard: asClipboard,
				Open:      func() (io.ReadCloser, error) { return file.Open() },
			})
		}
	}
	if len(out) > 0 {
		a.sendOutgoingFiles(out)
	}
	if len(localPaths) > 0 {
		if asClipboard && !a.clip.AllowManualSend(canonicalFilesDigest(localPaths), true) {
			return
		}
		a.sendLocalPaths(localPaths, asClipboard, false)
	}
}

func (a *airApp) sendLocalPaths(paths []string, asClipboard, autoSync bool) {
	if len(paths) == 0 {
		return
	}
	go func() {
		if asClipboard {
			if b := a.currentBus(); b != nil && b.ShouldSuppressClipFiles(paths, autoSync) {
				return
			}
		}
		var out []airpipe.OutgoingFile
		var outPaths []string
		for _, p := range paths {
			st, err := os.Stat(p)
			if err != nil {
				continue
			}
			if st.IsDir() {
				root := filepath.Base(p)
				_ = filepath.WalkDir(p, func(cur string, d fs.DirEntry, err error) error {
					if err != nil || d == nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
						return nil
					}
					info, err := d.Info()
					if err != nil || !info.Mode().IsRegular() {
						return nil
					}
					rel, err := filepath.Rel(p, cur)
					if err != nil {
						return nil
					}
					fp := cur
					slashName := root + "/" + filepath.ToSlash(rel)
					outPaths = append(outPaths, fp)
					out = append(out, airpipe.OutgoingFile{
						Name:    slashName,
						Size:    info.Size(),
						ModUnix: info.ModTime().Unix(),
						MIME:    airpipe.GuessMIME(slashName),
						Open:    func() (io.ReadCloser, error) { return os.Open(fp) },
					})
					return nil
				})
				continue
			}
			if st.Mode().IsRegular() {
				fp := p
				name := filepath.Base(p)
				outPaths = append(outPaths, fp)
				out = append(out, airpipe.OutgoingFile{
					Name:      name,
					Size:      st.Size(),
					ModUnix:   st.ModTime().Unix(),
					MIME:      airpipe.GuessMIME(name),
					Clipboard: asClipboard,
					Open:      func() (io.ReadCloser, error) { return os.Open(fp) },
				})
			}
		}
		if len(out) > 0 {
			a.cx.Post(func() { a.sendOutgoingFilesWithPaths(out, outPaths, nil) })
		}
	}()
}

func (a *airApp) handleSharedItems(items []core.SharedItem) {
	var files []airpipe.OutgoingFile
	for _, it := range items {
		if it.Path != "" {
			if st, err := os.Stat(it.Path); err == nil && st.Mode().IsRegular() {
				p := it.Path
				name := it.Name
				if name == "" {
					name = filepath.Base(p)
				}
				files = append(files, airpipe.OutgoingFile{
					Name: name,
					Size: st.Size(),
					MIME: it.MIME,
					Open: func() (io.ReadCloser, error) { return os.Open(p) },
				})
			}
			continue
		}
		if strings.TrimSpace(it.Text) != "" {
			if a.clip.AllowManualSend(canonicalTextDigest(it.Text), false) {
				a.pushTextNow(it.Text, true, false)
			}
		}
	}
	if len(files) == 0 {
		return
	}
	if a.hasReadyTargetUntracked() && a.currentBus() != nil {
		a.sendOutgoingFiles(files)
		return
	}
	a.pendingMu.Lock()
	a.pendingFiles = append(a.pendingFiles, files...)
	a.pendingMu.Unlock()
	if len(a.peers.GetUntracked()) > 0 && a.prefs.GetUntracked().ManualSingleTarget {
		a.haptic(core.HapticWarning)
		a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.NeedSelectPeerToast(a.cx)})
	}
}

func (a *airApp) flushPendingShares() {
	if !a.hasReadyTargetUntracked() || a.currentBus() == nil {
		return
	}
	a.pendingMu.Lock()
	queued := a.pendingFiles
	a.pendingFiles = nil
	a.pendingMu.Unlock()
	if len(queued) > 0 {
		a.sendOutgoingFiles(queued)
	}
}

func (a *airApp) sendOutgoingFiles(files []airpipe.OutgoingFile) {
	a.sendOutgoingFilesWithPaths(files, nil, nil)
}

func (a *airApp) sendOutgoingFilesWithPaths(files []airpipe.OutgoingFile, localPaths []string, onDone func()) {
	if len(files) == 0 {
		if onDone != nil {
			onDone()
		}
		return
	}
	isAutoClip := files[0].Clipboard
	targetID, targetLabel, ok := a.requireReadyTarget(!isAutoClip)
	if !ok {
		if onDone != nil {
			onDone()
		}
		return
	}
	b := a.currentBus()
	if b == nil {
		if onDone != nil {
			onDone()
		}
		return
	}
	// Use Cancel (without a hard 60-minute wall-clock cap) so multi-hour 20 GB+ 4K video transfers
	// stay alive as long as chunks make progress, while per-frame socket deadlines detect real stalls.
	ctx, cancel := context.WithCancel(context.Background())
	a.transferMu.Lock()
	if a.transferCancel != nil {
		a.transferCancel()
	}
	a.transferCancel = cancel
	a.transferMu.Unlock()

	a.transferring.Set(&activeProgress{
		Name:     filepath.Base(files[0].Name),
		Percent:  0,
		Index:    1,
		Total:    len(files),
		Outgoing: true,
	})
	go func() {
		defer func() {
			if onDone != nil {
				onDone()
			}
			cancel()
			a.transferMu.Lock()
			a.transferCancel = nil
			a.transferMu.Unlock()
		}()
		err := b.SendFiles(ctx, targetID, files, nil)
		a.cx.Post(func() {
			a.transferring.Set(nil)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				a.haptic(core.HapticError)
				a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: a.friendlySendError(err)})
				return
			}
			// Coalesce up to the latest 25 files into a single reactive feed mutation so sending 1,000+ small files
			// never triggers 1,000 synchronous UI re-renders and storage writes.
			now := time.Now().Unix()
			start := max(0, len(files)-25)
			batchFeed := make([]feedItem, 0, len(files)-start)
			for i := len(files) - 1; i >= start; i-- {
				f := files[i]
				var p string
				if i < len(localPaths) {
					p = localPaths[i]
				}
				kind := "file"
				if isImagePath(f.Name) {
					kind = "image"
				} else if isVideoPath(f.Name) {
					kind = "video"
				}
				batchFeed = append(batchFeed, feedItem{
					ID:        airpipe.RandomHex(6),
					Kind:      kind,
					Direction: "out",
					PeerAlias: targetLabel,
					Title:     filepath.Base(f.Name),
					Path:      p,
					Size:      f.Size,
					At:        now,
				})
			}
			a.prependFeedBatch(batchFeed)
			desc := filepath.Base(files[0].Name)
			if len(files) > 1 {
				desc = fmt.Sprintf("%s (+%d)", desc, len(files)-1)
			}
			a.haptic(core.HapticSuccess)
			a.toaster.Show(ui.ToastContent{
				Type:        ui.ToastSuccess,
				Title:       locales.SentFile(a.cx, targetLabel),
				Description: desc,
			})
		})
	}()
}

func (a *airApp) cancelTransfer() {
	a.transferMu.Lock()
	cancel := a.transferCancel
	a.transferCancel = nil
	a.transferMu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.transferring.Set(nil)
	a.haptic(core.HapticWarning)
	a.toaster.Show(ui.ToastContent{Type: ui.ToastInfo, Title: locales.TransferCanceledToast(a.cx)})
}

func (a *airApp) copyFeedItem(item feedItem) {
	if item.Kind == "text" {
		a.writeLocalClipboardText(item.Text, nil)
		a.haptic(core.HapticSuccess)
		a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.CopiedToast(a.cx)})
		return
	}
	if item.Path == "" {
		return
	}
	if isImageFeedItem(item) {
		if raw, err := os.ReadFile(item.Path); err == nil && len(raw) > 0 {
			a.writeLocalClipboardImage(raw)
			a.haptic(core.HapticSuccess)
			a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.CopiedImageToast(a.cx)})
			return
		}
	}
	a.writeLocalClipboardFiles([]string{item.Path}, func(err error) {
		if err != nil {
			a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.ErrFailed(a.cx)})
			return
		}
		a.haptic(core.HapticSuccess)
		a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.CopiedFileToast(a.cx)})
	})
}

func (a *airApp) saveFeedImageToPhotos(item feedItem) {
	if item.Path == "" {
		return
	}
	pairedVid := findPairedLivePhotoVideo(item.Path)
	saveMediaToLibrary(a.cx, item.Path, pairedVid, item.Title, airpipe.GuessMIME(item.Path), item.At, func(_ string, err error) {
		a.cx.Post(func() {
			if err != nil {
				a.haptic(core.HapticError)
				a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.ErrFailed(a.cx)})
				return
			}
			a.haptic(core.HapticSuccess)
			a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.SavedPhotoToast(a.cx)})
		})
	})
}

func (a *airApp) shareFeedItem(item feedItem) {
	if item.Kind == "text" {
		a.cx.Share(core.ShareOptions{Text: item.Text}, nil)
		return
	}
	if item.Path == "" {
		return
	}
	a.cx.Share(core.ShareOptions{
		Files: []core.SharedFile{{Path: item.Path, Name: item.Title, MIME: airpipe.GuessMIME(item.Path)}},
	}, nil)
}

func (a *airApp) ensureNotificationPermission() {
	if !a.notifRequested.CompareAndSwap(false, true) {
		return
	}
	a.cx.RequestNotificationPermission(func(p core.NotificationPermission) {
		a.notifDenied.Set(p == core.NotificationsDenied)
	})
}

func (a *airApp) notifyIfBackground(n core.Notification) {
	if core.Untracked(a.cx, a.cx.Env().Lifecycle) == core.LifecycleActive {
		return
	}
	a.ensureNotificationPermission()
	_ = a.cx.ShowNotification(n, nil)
}

func (a *airApp) haptic(h core.Haptic) {
	if mobile.IsAvailable(a.cx) {
		mobile.PlayHaptic(a.cx, h)
	}
}

func (a *airApp) friendlySendError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return locales.ErrCanceled(a.cx)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return locales.ErrTimeout(a.cx)
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "auto-receive paused"):
		return locales.ErrPeerPaused(a.cx)
	case strings.Contains(msg, "no connected peers"):
		return locales.ErrNoPeer(a.cx)
	case strings.Contains(msg, "deadline") || strings.Contains(msg, "timeout"):
		return locales.ErrTimeout(a.cx)
	default:
		return locales.ErrFailed(a.cx)
	}
}

func (a *airApp) clipCacheDir() string {
	base := a.cx.DataDir()
	if base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "clip-cache")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func (a *airApp) storeClipboardImage(png []byte) string {
	if a.prefs.GetUntracked().SaveClipImageToDownloads {
		if dst, _, err := airpipe.PlanDestination(a.receiveDir(), "clipboard-"+time.Now().Format("150405")+".png"); err == nil {
			if os.WriteFile(dst, png, 0o644) == nil {
				return dst
			}
		}
	}
	return a.cacheClipboardImage(png)
}

func (a *airApp) cacheClipboardImage(png []byte) string {
	return a.cacheBytes("clipboard-"+time.Now().Format("150405")+".png", png)
}

func (a *airApp) cacheBytes(name string, data []byte) string {
	dir := a.clipCacheDir()
	dst := filepath.Join(dir, fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(name)))
	if os.WriteFile(dst, data, 0o644) != nil {
		return ""
	}
	a.pruneClipCache(dir, 20)
	return dst
}

func (a *airApp) pruneClipCache(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= keep {
		return
	}
	type dated struct {
		path string
		mod  time.Time
	}
	var list []dated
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

func isImagePath(p string) bool {
	return airpipe.IsImageOrRAWExtension(filepath.Ext(p))
}

func isVideoPath(p string) bool {
	return airpipe.IsVideoExtension(filepath.Ext(p))
}

func isImageFeedItem(item feedItem) bool {
	return item.Kind == "image" || isImagePath(item.Path) || isImagePath(item.Title)
}

func isVideoFeedItem(item feedItem) bool {
	return item.Kind == "video" || isVideoPath(item.Path) || isVideoPath(item.Title)
}

// findPairedLivePhotoVideo detects a sibling .MOV/.mov/.MP4/.mp4 sharing the exact stem as an image
// (e.g. IMG_1234.HEIC + IMG_1234.MOV) so saving to iOS Photos or Android MediaStore reconstructs a Live/Motion Photo.
func findPairedLivePhotoVideo(primaryPath string) string {
	if !isImagePath(primaryPath) {
		return ""
	}
	ext := filepath.Ext(primaryPath)
	stem := strings.TrimSuffix(primaryPath, ext)
	for _, candExt := range []string{".MOV", ".mov", ".MP4", ".mp4"} {
		cand := stem + candExt
		if st, err := os.Stat(cand); err == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() <= 32<<20 {
			return cand
		}
	}
	return ""
}

// hasPairedLivePhotoImage reports whether videoPath has an already-landed sibling still image sharing the exact stem.
func hasPairedLivePhotoImage(videoPath string) bool {
	if !isVideoPath(videoPath) {
		return false
	}
	ext := filepath.Ext(videoPath)
	stem := strings.TrimSuffix(videoPath, ext)
	for _, candExt := range []string{".HEIC", ".heic", ".JPG", ".jpg", ".JPEG", ".jpeg", ".HEIF", ".heif"} {
		cand := stem + candExt
		if st, err := os.Stat(cand); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			return true
		}
	}
	return false
}

func formatRelativeTime(cx *core.Scope, unixSec int64) string {
	if unixSec <= 0 {
		return ""
	}
	diff := time.Since(time.Unix(unixSec, 0))
	if diff < time.Minute {
		return locales.TimeJustNow(cx)
	}
	if diff < time.Hour {
		return locales.TimeMinutesAgo(cx, fmt.Sprintf("%d", int(diff.Minutes())))
	}
	if diff < 24*time.Hour {
		return locales.TimeHoursAgo(cx, fmt.Sprintf("%d", int(diff.Hours())))
	}
	return time.Unix(unixSec, 0).Format("01-02 15:04")
}

func (a *airApp) openReceiveFolder() {
	dir := a.receiveDir()
	_ = os.MkdirAll(dir, 0o755)
	if desktop.IsAvailable(a.cx) {
		desktop.RevealFile(a.cx, dir, nil)
		return
	}
	a.cx.OpenFile(core.SharedFile{Path: dir}, nil)
}

func (a *airApp) chooseReceiveFolder() {
	opts := core.PickDirectoriesOptions{Limit: 1}
	if a.cx.Env().OS() == core.OSAndroid {
		opts.Persist, opts.Write = true, true
	}
	a.cx.PickDirectories(opts, func(dirs []core.Directory, err error) {
		if err != nil || len(dirs) == 0 {
			return
		}
		dir := dirs[0]
		switch {
		case dir.Path != "":
			a.setPickedReceiveFolder(dir.Path, core.Directory{})
		case dir.Writable && dir.Token != "":
			a.setPickedReceiveFolder("", dir)
		default:
			if dir.Token != "" {
				a.cx.ReleaseDirectory(dir.Token, func(error) {})
			}
		}
	})
}

func (a *airApp) resetReceiveFolder() {
	a.setPickedReceiveFolder("", core.Directory{})
}

func (a *airApp) setPickedReceiveFolder(diskPath string, folder core.Directory) {
	if old := a.prefs.GetUntracked().ReceiveFolder; old != "" && old != folder.Token {
		a.cx.ReleaseDirectory(old, func(error) {})
	}
	a.receiveFolderMu.Lock()
	a.receiveFolder = folder
	a.receiveFolderMu.Unlock()
	a.prefs.Update(func(p prefs) prefs {
		p.ReceiveDir = diskPath
		p.ReceiveFolder = folder.Token
		p.ReceiveFolderName = folder.Name
		return p
	})
}

func (a *airApp) reopenAndroidReceiveFolder() {
	tok := a.prefs.GetUntracked().ReceiveFolder
	if tok == "" {
		return
	}
	a.cx.OpenDirectory(tok, func(dir core.Directory, err error) {
		if err != nil || a.prefs.GetUntracked().ReceiveFolder != tok {
			return
		}
		a.receiveFolderMu.Lock()
		a.receiveFolder = dir
		a.receiveFolderMu.Unlock()
		if dir.Writable && dir.Token != "" && dir.Token != tok {
			a.prefs.Update(func(p prefs) prefs {
				p.ReceiveFolder = dir.Token
				if dir.Name != "" {
					p.ReceiveFolderName = dir.Name
				}
				return p
			})
		}
	})
}

func (a *airApp) mirrorReceivedFilesToAndroidSAF(rfs []airpipe.ReceivedFile) {
	p := a.prefs.GetUntracked()
	if len(rfs) == 0 || p.ReceiveFolder == "" {
		return
	}
	a.receiveFolderMu.Lock()
	folder := a.receiveFolder
	a.receiveFolderMu.Unlock()
	if !folder.Writable {
		return
	}
	var reclaimBase string
	if p.ReceiveDir == "" {
		reclaimBase = a.receiveDir()
	}
	items := slices.Clone(rfs)
	go func() {
		buf := make([]byte, 256<<10)
		var reclaimed []string
		for _, rf := range items {
			if rf.Path == "" {
				continue
			}
			rel := filepath.ToSlash(rf.Relative)
			if rel == "" {
				rel = filepath.Base(rf.Path)
			}
			rel, err := airpipe.SafeRelativePath(rel)
			if err != nil {
				continue
			}
			_ = ensureSAFDirs(folder, strings.TrimSuffix(rel, filepath.Base(rel)))
			targetRel := uniqueSAFName(folder, rel)
			in, err := os.Open(rf.Path)
			if err != nil {
				continue
			}
			tmpRel := targetRel + ".part"
			out, err := folder.Create(tmpRel)
			if err != nil {
				_ = in.Close()
				continue
			}
			_, cerr := io.CopyBuffer(out, in, buf)
			_ = in.Close()
			werr := out.Close()
			if cerr != nil || werr != nil {
				_ = folder.Remove(tmpRel)
				continue
			}
			if err := folder.Rename(tmpRel, targetRel); err != nil {
				_ = folder.Remove(tmpRel)
				continue
			}
			if reclaimBase != "" && removeSandboxFileAndEmptyParents(reclaimBase, rf.Path) {
				reclaimed = append(reclaimed, rf.Path)
			}
		}
		if len(reclaimed) > 0 {
			a.cx.Post(func() {
				a.clearFeedPaths(reclaimed...)
			})
		}
	}()
}

func ensureSAFDirs(folder core.Directory, slashDir string) error {
	slashDir = strings.Trim(slashDir, "/")
	if slashDir == "" || slashDir == "." {
		return nil
	}
	var cur string
	for _, seg := range strings.Split(slashDir, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		if info, err := folder.Stat(cur); err == nil && info.IsDir() {
			continue
		}
		_ = folder.Mkdir(cur)
	}
	return nil
}

func uniqueSAFName(folder core.Directory, rel string) string {
	ext := filepath.Ext(rel)
	stem := strings.TrimSuffix(rel, ext)
	for i := 0; i < 1000; i++ {
		cand := rel
		if i > 0 {
			cand = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		if _, err := folder.Stat(cand); errors.Is(err, fs.ErrNotExist) {
			return cand
		}
	}
	return rel
}

func (a *airApp) renderTrayIcon(cx *core.Scope) core.Node {
	return core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 4},
		Children: []core.Node{
			core.Image{
				SourceFunc: func() core.ImageSource {
					if cx.Dark() {
						return core.ImageSource{Data: trayDarkBarPNG}
					}
					return core.ImageSource{Data: trayLightBarPNG}
				},
				Style: core.Style{Width: core.Pt(18), Height: core.Pt(18)},
			},
			core.View{StyleFunc: func() core.Style {
				dotColor := core.RGB(0xff9f0a)
				if len(a.peers.Get()) > 0 {
					dotColor = core.RGB(0x28cd41)
				}
				return core.Style{Width: core.Pt(6), Height: core.Pt(6), CornerRadius: 99, Background: dotColor}
			}},
		},
	}
}

func fileURLToPath(uri string) (string, bool) {
	u, err := url.Parse(uri)
	if err != nil || !strings.EqualFold(u.Scheme, "file") || u.Path == "" {
		return "", false
	}
	p := u.Path
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p), true
}

func singleLinePreview(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func formatSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	const unit = 1024
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit && exp < 3; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}

func formatRTT(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Millisecond {
		return "<1 ms"
	}
	return fmt.Sprintf("%.1f ms", float64(d.Microseconds())/1000.0)
}

func loadFeed(cx *core.Scope) []feedItem {
	raw, ok := cx.Storage().GetItem("feed_v2")
	if !ok {
		return nil
	}
	var out []feedItem
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func saveJSON(st core.Storage, key string, v any) {
	if b, err := json.Marshal(v); err == nil {
		_ = st.SetItem(key, string(b))
	}
}
