package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"
	"rsc.io/qr"

	"work.onecat.airsend/internal/drop"
	"work.onecat.airsend/locales"
)

type prefs struct {
	Alias      string `json:"alias"`
	Port       int    `json:"port"`
	AutoAccept bool   `json:"autoAccept"`
	ReceiveDir string `json:"receiveDir,omitempty"`
}

type feedItem struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Direction string `json:"direction"`
	PeerAlias string `json:"peerAlias"`
	Title     string `json:"title"`
	Text      string `json:"text,omitempty"`
	Path      string `json:"path,omitempty"`
	Size      int64  `json:"size,omitempty"`
	At        int64  `json:"at"`
}

type airApp struct {
	cx      *core.Scope
	toaster *ui.Toaster
	offline bool
	model   string
	dtype   drop.DeviceType

	prefs         *core.Signal[prefs]
	peers         *core.Signal[[]drop.Device]
	selectedFP    *core.Signal[string]
	lanIPs        *core.Signal[[]string]
	showQR        *core.Signal[bool]
	qrManuallySet *core.Signal[bool]
	draftText     *core.Signal[string]
	busyPercent   *core.Signal[int]
	feed          *core.Signal[[]feedItem]
	loginEnabled  *core.Signal[bool]

	aliasAtomic atomic.Value
	autoAtomic  atomic.Bool

	identityDir string
	tempDir     string

	nodeMu       sync.Mutex
	node         *drop.Node
	pendingMu    sync.Mutex
	pendingFiles []drop.OutgoingFile
}

func App(root *core.Scope) {
	ui.SetAdapt(root, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactAuto, System: ui.SystemOn})
	a := newAirApp(root)

	if desktop.IsAvailable(root) {
		desktop.SetShutdownMode(root, desktop.ShutdownOnExplicit)
		openMain := func() {
			desktop.OpenWindow(root, desktop.WindowOptions{
				Title:       "快传 AirSend",
				Width:       440,
				Height:      600,
				Key:         "main",
				Constraints: core.WindowConstraints{MinWidth: 360, MinHeight: 480},
			}, func(cx *core.Scope) core.Node {
				return a.renderSurface(cx, false)
			})
		}
		panel := desktop.OpenPanel(root, desktop.PanelOptions{
			Width:      380,
			Height:     520,
			HideOnBlur: true,
		}, func(cx *core.Scope) core.Node {
			return a.renderSurface(cx, true)
		})
		desktop.NewTray(root, desktop.TrayOptions{
			Tooltip: "AirSend",
			Width:   38,
			View:    func(cx *core.Scope) core.Node { return a.renderTrayIcon(cx) },
			Panel:   panel,
			Menu: func() []desktop.MenuItem {
				return []desktop.MenuItem{
					{Label: locales.OpenWindowMenu(root), OnSelect: openMain},
					{Label: locales.OpenFolderMenu(root), OnSelect: a.openReceiveFolder},
					{Separator: true},
					{Label: locales.QuitMenu(root), Role: desktop.MenuQuit},
				}
			},
		})
		desktop.RegisterHotKey(root, "alt+space", panel.Toggle)
		desktop.OnReopen(root, openMain)
		desktop.OnOpenFiles(root, func(paths []string) {
			a.sendLocalPaths(paths)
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
	}
	a.model, a.dtype = detectProfile(cx)
	p := a.loadPrefs(cx)
	a.prefs = core.NewSignal(cx, p)
	a.peers = core.NewSignalFunc(cx, []drop.Device(nil), nil)
	a.selectedFP = core.NewSignal(cx, "")
	a.lanIPs = core.NewSignalFunc(cx, drop.LANAddresses(), slices.Equal[[]string])
	a.showQR = core.NewSignal(cx, true)
	a.qrManuallySet = core.NewSignal(cx, false)
	a.draftText = core.NewSignal(cx, "")
	a.busyPercent = core.NewSignal(cx, -1)
	a.feed = core.NewSignalFunc(cx, loadFeed(cx), nil)
	a.loginEnabled = core.NewSignal(cx, false)

	a.aliasAtomic.Store(p.Alias)
	a.autoAtomic.Store(p.AutoAccept)

	if desktop.IsAvailable(cx) {
		desktop.LaunchAtLogin(cx, a.loginEnabled.Set)
	}

	a.identityDir = filepath.Join(cx.DataDir(), "identity")
	if cx.DataDir() == "" {
		if dir, err := os.MkdirTemp("", "airsend-id-*"); err == nil {
			a.identityDir, a.tempDir = dir, dir
		}
	}

	cx.Effect(func() {
		cur := a.prefs.Get()
		a.aliasAtomic.Store(cur.Alias)
		a.autoAtomic.Store(cur.AutoAccept)
		saveJSON(cx.Storage(), "prefs", cur)
	})
	cx.Effect(func() {
		saveJSON(cx.Storage(), "feed", a.feed.Get())
	})

	cx.OnNetworkChange(func(core.Network) {
		a.lanIPs.Set(drop.LANAddresses())
		if n := a.currentNode(); n != nil {
			n.WakeNow()
		}
	})
	if desktop.IsAvailable(cx) {
		lastWakes := 0
		cx.Effect(func() {
			w := desktop.SystemWakes(cx)
			if w > lastWakes {
				lastWakes = w
				a.lanIPs.Set(drop.LANAddresses())
				if n := a.currentNode(); n != nil {
					n.WakeNow()
				}
			}
		})
	}

	if mobile.IsAvailable(cx) {
		mobile.OnShared(cx, func(items []core.SharedItem) {
			a.handleSharedItems(items)
		})
	}

	cx.RequestPermission(core.PermissionLocalNetwork, func(core.PermissionStatus) {
		if n := a.currentNode(); n != nil {
			n.WakeNow()
		}
	})
	cx.RequestNotificationPermission(func(core.NotificationPermission) {})

	cx.OnExit(func(done func()) {
		if a.tempDir != "" {
			defer os.RemoveAll(a.tempDir)
		}
		n := a.currentNode()
		if n == nil {
			done()
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			n.Stop(ctx)
			done()
		}()
	})

	if !a.offline {
		a.startEngine()
	}
	return a
}

func (a *airApp) loadPrefs(cx *core.Scope) prefs {
	p := prefs{
		Alias:      defaultDeviceAlias(cx),
		Port:       drop.DefaultPort,
		AutoAccept: true,
	}
	if raw, ok := cx.Storage().GetItem("prefs"); ok {
		_ = json.Unmarshal([]byte(raw), &p)
	}
	if strings.TrimSpace(p.Alias) == "" {
		p.Alias = defaultDeviceAlias(cx)
	}
	if p.Port < 1 || p.Port > 65535 {
		p.Port = drop.DefaultPort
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

func detectProfile(cx *core.Scope) (string, drop.DeviceType) {
	switch cx.Env().OS() {
	case core.OSMacOS:
		return "macOS", drop.DeviceDesktop
	case core.OSWindows:
		return "Windows", drop.DeviceDesktop
	case core.OSLinux:
		return "Linux", drop.DeviceDesktop
	case core.OSIOS:
		return "iOS", drop.DeviceMobile
	case core.OSAndroid:
		return "Android", drop.DeviceMobile
	case core.OSWeb:
		return "Web", drop.DeviceWeb
	}
	return runtime.GOOS, drop.DeviceDesktop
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

func (a *airApp) currentNode() *drop.Node {
	a.nodeMu.Lock()
	defer a.nodeMu.Unlock()
	return a.node
}

func (a *airApp) startEngine() {
	p := a.prefs.GetUntracked()
	go func() {
		id, err := drop.LoadIdentity(a.identityDir)
		if err != nil {
			return
		}
		node, err := drop.StartNode(drop.NodeConfig{
			Identity:        id,
			Alias:           func() string { s, _ := a.aliasAtomic.Load().(string); return s },
			Port:            p.Port,
			DeviceModel:     a.model,
			DeviceType:      a.dtype,
			ReceiveDir:      a.receiveDir,
			AutoAccept:      a.autoAtomic.Load,
			VerifyChecksums: true,
			OnPeersChanged: func(list []drop.Device) {
				ips := drop.LANAddresses()
				a.cx.Post(func() {
					a.lanIPs.Set(ips)
					a.onPeersUpdated(list)
				})
			},
			OnText: func(sender drop.Device, text string) {
				a.cx.Post(func() { a.onTextArrived(sender, text) })
			},
			OnProgress: func(pr drop.Progress) {
				pct := 0
				if pr.Size > 0 {
					pct = int(pr.Received * 100 / pr.Size)
				}
				if pr.Done {
					pct = -1
				}
				a.cx.Post(func() { a.busyPercent.Set(pct) })
			},
			OnSessionEnd: func(res drop.SessionResult) {
				a.cx.Post(func() { a.onFilesArrived(res) })
			},
		})
		if err != nil {
			node, err = drop.StartNode(drop.NodeConfig{
				Identity:        id,
				Alias:           func() string { s, _ := a.aliasAtomic.Load().(string); return s },
				Port:            0,
				DeviceModel:     a.model,
				DeviceType:      a.dtype,
				ReceiveDir:      a.receiveDir,
				AutoAccept:      a.autoAtomic.Load,
				VerifyChecksums: true,
				OnPeersChanged: func(list []drop.Device) {
					ips := drop.LANAddresses()
					a.cx.Post(func() {
						a.lanIPs.Set(ips)
						a.onPeersUpdated(list)
					})
				},
				OnText: func(sender drop.Device, text string) {
					a.cx.Post(func() { a.onTextArrived(sender, text) })
				},
				OnProgress: func(pr drop.Progress) {
					pct := 0
					if pr.Size > 0 {
						pct = int(pr.Received * 100 / pr.Size)
					}
					if pr.Done {
						pct = -1
					}
					a.cx.Post(func() { a.busyPercent.Set(pct) })
				},
				OnSessionEnd: func(res drop.SessionResult) {
					a.cx.Post(func() { a.onFilesArrived(res) })
				},
			})
			if err != nil {
				return
			}
		}

		a.nodeMu.Lock()
		a.node = node
		a.nodeMu.Unlock()

		a.cx.Post(func() {
			a.lanIPs.Set(drop.LANAddresses())
			a.startBonjour(node)
			a.flushPendingShares()
		})
	}()
}

func (a *airApp) startBonjour(node *drop.Node) {
	if !a.cx.Env().CanDiscoverServices() {
		return
	}
	alias, _ := a.aliasAtomic.Load().(string)
	if alias == "" {
		alias = "AirSend"
	}
	_, _ = a.cx.AdvertiseService(core.LocalService{
		Name: alias,
		Type: "_localsend._tcp",
		Port: node.Port(),
	}, nil)
	_, _ = a.cx.BrowseServices("_localsend._tcp", func(ev core.ServiceEvent) {
		if ev.Removed || ev.Err != nil || ev.Service.Host == "" {
			return
		}
		host := strings.TrimSuffix(ev.Service.Host, ".")
		port := ev.Service.Port
		if port == 0 {
			port = drop.DefaultPort
		}
		go func() {
			ips, err := net.LookupHost(host)
			if err != nil {
				node.ProbeHost(host, port)
				return
			}
			for _, ipStr := range ips {
				if ip := net.ParseIP(ipStr); ip != nil && ip.To4() != nil && !ip.IsLoopback() {
					node.ProbeHost(ip.String(), port)
				}
			}
		}()
	})
}

func (a *airApp) onPeersUpdated(list []drop.Device) {
	a.peers.Set(list)
	cur := a.selectedFP.GetUntracked()
	found := false
	for _, p := range list {
		if strings.EqualFold(p.Fingerprint, cur) {
			found = true
			break
		}
	}
	if !found {
		if len(list) > 0 {
			a.selectedFP.Set(list[0].Fingerprint)
		} else {
			a.selectedFP.Set("")
		}
	}
	if !a.qrManuallySet.GetUntracked() {
		a.showQR.Set(len(list) == 0)
	}
	if len(list) > 0 {
		a.flushPendingShares()
	}
}

func (a *airApp) activeTarget() (drop.Device, bool) {
	list := a.peers.GetUntracked()
	if len(list) == 0 {
		return drop.Device{}, false
	}
	fp := a.selectedFP.GetUntracked()
	for _, d := range list {
		if strings.EqualFold(d.Fingerprint, fp) {
			return d, true
		}
	}
	return list[0], true
}

func (a *airApp) onTextArrived(sender drop.Device, text string) {
	a.cx.SetClipboard(text)
	a.prependFeed(feedItem{
		ID:        drop.NewID(8),
		Kind:      "text",
		Direction: "in",
		PeerAlias: sender.Alias,
		Title:     singleLinePreview(text, 48),
		Text:      text,
		At:        time.Now().Unix(),
	})
	_ = a.cx.ShowNotification(core.Notification{
		ID:     "text-" + drop.NewID(4),
		Title:  locales.ReceivedText(a.cx) + " · " + sender.Alias,
		Body:   singleLinePreview(text, 90),
		Silent: true,
	}, nil)
	a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.ReceivedText(a.cx), Description: singleLinePreview(text, 44)})
}

func (a *airApp) onFilesArrived(res drop.SessionResult) {
	a.busyPercent.Set(-1)
	if res.Status != drop.StatusCompleted || len(res.Files) == 0 {
		return
	}
	for _, rf := range res.Files {
		if rf.Status != "done" {
			continue
		}
		a.prependFeed(feedItem{
			ID:        drop.NewID(8),
			Kind:      "file",
			Direction: "in",
			PeerAlias: res.Sender.Alias,
			Title:     filepath.Base(rf.Path),
			Path:      rf.Path,
			Size:      rf.Size,
			At:        time.Now().Unix(),
		})
	}
	first := filepath.Base(res.Files[0].Path)
	body := first
	if len(res.Files) > 1 {
		body = fmt.Sprintf("%s (+%d)", first, len(res.Files)-1)
	}
	_ = a.cx.ShowNotification(core.Notification{
		ID:     "file-" + res.SessionID,
		Title:  locales.ReceivedFile(a.cx, res.Sender.Alias),
		Body:   body,
		Silent: true,
	}, nil)
	a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.ReceivedFile(a.cx, res.Sender.Alias), Description: body})
}

func (a *airApp) prependFeed(it feedItem) {
	cur := a.feed.GetUntracked()
	next := make([]feedItem, 0, min(len(cur)+1, 20))
	next = append(next, it)
	for _, old := range cur {
		if len(next) >= 20 {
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
	a.sendTextNow(txt)
}

func (a *airApp) sendTextNow(txt string) {
	txt = strings.TrimSpace(txt)
	if txt == "" {
		return
	}
	target, ok := a.activeTarget()
	if !ok {
		a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.NoTargetPeer(a.cx)})
		return
	}
	n := a.currentNode()
	if n == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := n.SendText(ctx, target, txt)
		a.cx.Post(func() {
			if err != nil {
				a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: err.Error()})
				return
			}
			a.prependFeed(feedItem{
				ID:        drop.NewID(8),
				Kind:      "text",
				Direction: "out",
				PeerAlias: target.Alias,
				Title:     singleLinePreview(txt, 48),
				Text:      txt,
				At:        time.Now().Unix(),
			})
			a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.SentText(a.cx) + " · " + target.Alias})
		})
	}()
}

func (a *airApp) pickAndSendFiles() {
	a.cx.PickFiles(core.PickFilesOptions{Multiple: true, Limit: 100}, func(files []core.File, err error) {
		if err != nil || len(files) == 0 {
			return
		}
		out := make([]drop.OutgoingFile, 0, len(files))
		for _, f := range files {
			file := f
			out = append(out, drop.OutgoingFile{
				ID:        drop.NewID(8),
				Name:      file.Name,
				Size:      file.Size,
				MIME:      file.MIME,
				LocalPath: file.Path,
				Open:      func() (io.ReadCloser, error) { return file.Open() },
			})
		}
		a.sendOutgoingFiles(out)
	})
}

func (a *airApp) dropURIsAndSend(uris []string) {
	if len(uris) == 0 {
		return
	}
	var localPaths []string
	var out []drop.OutgoingFile
	for _, u := range uris {
		if p, ok := fileURLToPath(u); ok {
			localPaths = append(localPaths, p)
			continue
		}
		if f, err := core.FileFromURL(u); err == nil {
			file := f
			out = append(out, drop.OutgoingFile{
				ID:   drop.NewID(8),
				Name: file.Name,
				Size: file.Size,
				MIME: file.MIME,
				Open: func() (io.ReadCloser, error) { return file.Open() },
			})
		}
	}
	if len(out) > 0 {
		a.sendOutgoingFiles(out)
	}
	if len(localPaths) > 0 {
		a.sendLocalPaths(localPaths)
	}
}

func (a *airApp) sendLocalPaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	go func() {
		var out []drop.OutgoingFile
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
					filePath := cur
					slashName := root + "/" + filepath.ToSlash(rel)
					out = append(out, drop.OutgoingFile{
						ID:        drop.NewID(8),
						Name:      slashName,
						Size:      info.Size(),
						MIME:      drop.MIMEForName(slashName),
						LocalPath: filePath,
						Open:      func() (io.ReadCloser, error) { return os.Open(filePath) },
					})
					return nil
				})
				continue
			}
			if st.Mode().IsRegular() {
				filePath := p
				name := filepath.Base(p)
				out = append(out, drop.OutgoingFile{
					ID:        drop.NewID(8),
					Name:      name,
					Size:      st.Size(),
					MIME:      drop.MIMEForName(name),
					LocalPath: filePath,
					Open:      func() (io.ReadCloser, error) { return os.Open(filePath) },
				})
			}
		}
		if len(out) > 0 {
			a.cx.Post(func() { a.sendOutgoingFiles(out) })
		}
	}()
}

func (a *airApp) sendClipboardNow() {
	a.cx.ReadClipboardFiles(func(uris []string) {
		if len(uris) > 0 {
			a.dropURIsAndSend(uris)
			return
		}
		a.cx.ReadClipboardImage(func(img core.ClipboardImage, ok bool, err error) {
			if err == nil && ok && len(img.PNG) > 0 {
				name := "clipboard-" + time.Now().Format("150405") + ".png"
				raw := img.PNG
				a.sendOutgoingFiles([]drop.OutgoingFile{{
					ID:       drop.NewID(8),
					Name:     name,
					Size:     int64(len(raw)),
					MIME:     "image/png",
					RawBytes: raw,
					Open:     func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil },
				}})
				return
			}
			a.cx.ReadClipboard(func(txt string) {
				if strings.TrimSpace(txt) == "" {
					a.toaster.Show(ui.ToastContent{Type: ui.ToastInfo, Title: locales.ClipboardEmpty(a.cx)})
					return
				}
				a.sendTextNow(txt)
			})
		})
	})
}

func (a *airApp) handleSharedItems(items []core.SharedItem) {
	var files []drop.OutgoingFile
	for _, it := range items {
		if it.Path != "" {
			if st, err := os.Stat(it.Path); err == nil && st.Mode().IsRegular() {
				p := it.Path
				name := it.Name
				if name == "" {
					name = filepath.Base(p)
				}
				files = append(files, drop.OutgoingFile{
					ID:        drop.NewID(8),
					Name:      name,
					Size:      st.Size(),
					MIME:      it.MIME,
					LocalPath: p,
					Open:      func() (io.ReadCloser, error) { return os.Open(p) },
				})
			}
			continue
		}
		if strings.TrimSpace(it.Text) != "" {
			a.sendTextNow(it.Text)
		}
	}
	if len(files) == 0 {
		return
	}
	if _, ok := a.activeTarget(); ok && a.currentNode() != nil {
		a.sendOutgoingFiles(files)
		return
	}
	a.pendingMu.Lock()
	a.pendingFiles = append(a.pendingFiles, files...)
	a.pendingMu.Unlock()
}

func (a *airApp) flushPendingShares() {
	if _, ok := a.activeTarget(); !ok || a.currentNode() == nil {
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

func (a *airApp) sendOutgoingFiles(files []drop.OutgoingFile) {
	if len(files) == 0 {
		return
	}
	target, ok := a.activeTarget()
	if !ok {
		a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.NoTargetPeer(a.cx)})
		return
	}
	n := a.currentNode()
	if n == nil {
		return
	}
	a.busyPercent.Set(0)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		err := n.SendFiles(ctx, target, files, func(sent, total int64) {
			pct := 0
			if total > 0 {
				pct = int(sent * 100 / total)
			}
			a.cx.Post(func() { a.busyPercent.Set(pct) })
		})
		a.cx.Post(func() {
			a.busyPercent.Set(-1)
			if err != nil {
				a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: err.Error()})
				return
			}
			for _, f := range files {
				a.prependFeed(feedItem{
					ID:        drop.NewID(8),
					Kind:      "file",
					Direction: "out",
					PeerAlias: target.Alias,
					Title:     filepath.Base(f.Name),
					Path:      f.LocalPath,
					Size:      f.Size,
					At:        time.Now().Unix(),
				})
			}
			a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.SentFile(a.cx, target.Alias), Description: filepath.Base(files[0].Name)})
		})
	}()
}

func (a *airApp) webCompanionURL() string {
	ips := a.lanIPs.Get()
	host := "127.0.0.1"
	if len(ips) > 0 {
		host = ips[0]
	}
	port := a.prefs.Get().Port
	if n := a.currentNode(); n != nil && n.Port() > 0 {
		port = n.Port()
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port))
}

func qrPNG(text string) []byte {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return nil
	}
	code.Scale = 6
	return code.PNG()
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

func (a *airApp) renderTrayIcon(cx *core.Scope) core.Node {
	return core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 4},
		Children: []core.Node{
			core.Icon{SVG: lucide.Send(), StyleFunc: func() core.Style {
				c := core.RGB(0x111111)
				if cx.Dark() {
					c = core.RGB(0xffffff)
				}
				return core.Style{Width: core.Pt(15), Height: core.Pt(15), Color: c}
			}},
			core.View{StyleFunc: func() core.Style {
				dotColor := core.RGB(0x8e8e93)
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

func loadFeed(cx *core.Scope) []feedItem {
	raw, ok := cx.Storage().GetItem("feed")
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
