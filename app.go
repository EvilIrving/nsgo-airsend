package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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

const (
	maxAutoClipboardFileBytes          = 25 << 20 // 25 MiB threshold for automatic Finder file copy sync
	defaultDesktopBatchSubdirThreshold = 4        // >= 4 loose incoming files on desktop auto-group into "<Peer> YYYY-MM-DD HH.MM.SS/"
)

type prefs struct {
	Alias                    string            `json:"alias"`
	Language                 string            `json:"language,omitempty"`
	AutoAccept               bool              `json:"autoAccept"`
	AutoClipboard            bool              `json:"autoClipboard"`
	ManualSingleTarget       bool              `json:"manualSingleTarget,omitempty"`
	LastTargetHex            string            `json:"lastTargetHex,omitempty"`
	RequireTrust             *bool             `json:"requireTrust,omitempty"`
	TrustedDirectSend        *bool             `json:"trustedDirectSend,omitempty"`
	TrustedPeers             map[string]string `json:"trustedPeers,omitempty"`
	SaveMediaToGallery       *bool             `json:"saveMediaToGallery,omitempty"`
	SaveClipImageToDownloads bool              `json:"saveClipImageToDownloads"`
	KeepRunning              bool              `json:"keepRunning"`
	ReceiveDir               string            `json:"receiveDir,omitempty"`
	ReceiveFolder            string            `json:"receiveFolder,omitempty"`
	ReceiveFolderName        string            `json:"receiveFolderName,omitempty"`
	KnownEndpoints           []string          `json:"knownEndpoints,omitempty"`
	ShowRecent               bool              `json:"showRecent"`
	SupporterTier            string            `json:"supporterTier,omitempty"`
}

func (p prefs) saveMediaToGalleryEnabled() bool {
	return p.SaveMediaToGallery == nil || *p.SaveMediaToGallery
}

type feedItem struct {
	ID            string      `json:"id"`
	Kind          string      `json:"kind"`      // "file", "text", "image", "video"
	Direction     string      `json:"direction"` // "in" or "out"
	PeerAlias     string      `json:"peerAlias"`
	Title         string      `json:"title"`
	Text          string      `json:"text,omitempty"`
	URL           string      `json:"url,omitempty"`
	Path          string      `json:"path,omitempty"`
	URI           string      `json:"uri,omitempty"`
	AssetID       string      `json:"assetId,omitempty"`
	ThumbPath     string      `json:"thumbPath,omitempty"`
	Size          int64       `json:"size,omitempty"`
	At            int64       `json:"at"`
	BatchCount    int         `json:"batchCount,omitempty"`
	BatchDir      string      `json:"batchDir,omitempty"`
	BatchChildren []feedChild `json:"batchChildren,omitempty"`
	AutoClip      bool        `json:"autoClip,omitempty"`
}

type activeProgress struct {
	Name      string
	Percent   int
	Index     int
	Total     int
	Outgoing  bool
	Preparing bool
	Waiting   bool
	SpeedBPS  int64
	ETASec    int
	Queued    int
}

type pendingTransferOffer struct {
	OfferID   string
	PeerHex   string
	PeerAlias string
	PeerPlat  string
	PeerModel string
	Kind      string
	Count     int
	TotalSize int64
	Preview   string
	Reply     func(accept, trust bool, reason string)
}

type undoBannerState struct {
	Message string
	Undo    func()
}

type airApp struct {
	cx      *core.Scope
	toaster *ui.Toaster
	offline bool
	model   string
	plat    string

	prefs                *core.Signal[prefs]
	peers                *core.Signal[[]airpipe.PeerInfo]
	selectedHex          *core.Signal[string] // "" means broadcast to all connected peers
	lanIPs               *core.Signal[[]string]
	draftText            *core.Signal[string]
	transferring         *core.Signal[*activeProgress]
	feed                 *core.Signal[[]feedItem]
	feedTopSeq           *core.Signal[uint64]
	expandedBatches      *core.Signal[map[string]bool]
	previewItem          *core.Signal[*feedItem]
	fullTextItem         *core.Signal[*feedItem]
	feedSearch           *core.Signal[string]
	aliasDraft           *core.Signal[string]
	manualAddrDraft      *core.Signal[string]
	dropCard             *core.Signal[*dropCardState]
	dropCardIdx          *core.Signal[int]
	largeClipPrompt      *core.Signal[*largeClipPromptState]
	portalDropMode       *core.Signal[bool]
	portalSentLabel      *core.Signal[string]
	tempOpenUntil        *core.Signal[int64]
	clipPauseUntil       *core.Signal[int64]
	recentPhotos         *core.Signal[[]recentPhotoItem]
	recentPhotosPerm     *core.Signal[string]
	sentRecentIDs        *core.Signal[map[string]bool]
	selectedRecentIDs    *core.Signal[[]string]
	reconnectingPeers    *core.Signal[map[string]airpipe.PeerInfo]
	outbox               *core.Signal[[]outboxItem]
	pendingOffers        *core.Signal[[]pendingTransferOffer]
	failedTransfer       *core.Signal[*failedTransferState]
	undoBanner           *core.Signal[*undoBannerState]
	copiedFeedID         *core.Signal[string]
	composerSentOK       *core.Signal[bool]
	composerOpen         *core.Signal[bool]
	feedSearchOpen       *core.Signal[bool]
	aliasEditOpen        *core.Signal[bool]
	manualConnectOpen    *core.Signal[bool]
	liveNowTick          *core.Signal[int64]
	contextMenuEnabled   *core.Signal[bool]
	ignoredPeers         *core.Signal[map[string]bool]
	sharePickerOpen      *core.Signal[bool]
	sharePickerLabel     *core.Signal[string]
	loginEnabled         *core.Signal[bool]
	localNetDenied       *core.Signal[bool]
	notifDenied          *core.Signal[bool]
	batteryOptRestricted *core.Signal[bool]
	bgRestricted         *core.Signal[bool]
	settingsOpen         *core.Signal[bool]
	supporterPrices      *core.Signal[map[string]string]
	supporterBusy        *core.Signal[string]
	forceShowPatronage   bool
	keepAlive            *keepAliveManager

	dropPanel            *core.Window
	trayPanel            *core.Window
	mainWindow           *core.Window
	tray                 *core.Tray
	openMainFn           func()
	surfacesMu           sync.Mutex
	surfaces             []*core.Scope
	composerHeroSeq      atomic.Uint64
	searchHeroSeq        atomic.Uint64
	dockHeroSeq          atomic.Uint64
	settingsHeroSeq      atomic.Uint64
	pickerDialogActive   atomic.Bool
	liveTickerRunning    atomic.Bool
	lastPortalTriggerPt  *core.Point
	dropCardHistory      []dropCardState
	dropCardHovered      atomic.Bool
	dropCardGen          atomic.Uint64
	copiedFeedGen        atomic.Uint64
	composerSentGen      atomic.Uint64
	undoBannerGen        atomic.Uint64
	graceMu              sync.Mutex
	peerGraceGen         map[string]uint64
	graceGen             atomic.Uint64
	clipDebounceGen      atomic.Uint64
	openFilesMu          sync.Mutex
	pendingOpenPaths     []string
	openFilesDebounceGen atomic.Uint64
	startupAt            time.Time
	safMirrorMu          sync.Mutex
	pendingLiveMu        sync.Mutex
	pendingLivePairs     map[string]pendingLiveHalf
	portalPointerStop    func()
	portalIntent         portalEdgeIntent
	tempOpenUntilUnix    atomic.Int64
	tempOpenGen          atomic.Uint64
	clipPauseUntilUnix   atomic.Int64
	clipPauseGen         atomic.Uint64
	inboundClipStartNano atomic.Int64

	recentReceivedMu    sync.Mutex
	recentReceivedNames map[string]time.Time
	recentRefreshBusy   atomic.Bool
	recentPhotosVersion string

	trustMu           sync.RWMutex
	requireTrustSnap  bool
	trustedSnap       map[string]bool
	unpairedInSession map[string]bool
	offerDeclineCount map[string]int
	mutedOfferPeers   map[string]bool

	aliasAtomic    atomic.Value
	langAtomic     atomic.Value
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

	transferMu      sync.Mutex
	transferCancel  context.CancelFunc
	transferRunning bool
	transferQueue   []func(context.Context)
	transferQueues  map[string]*peerTransferQueue
	speedMeter      transferSpeedMeter

	receiveFolderMu sync.Mutex
	receiveFolder   core.Directory

	clip *clipGuard

	pendingMu    sync.Mutex
	pendingFiles []airpipe.OutgoingFile
	pendingTexts []string
}

func App(root *core.Scope) {
	compactMode := ui.CompactAuto
	if desktop.IsAvailable(root) {
		compactMode = ui.CompactOff
	}
	ui.SetAdapt(root, ui.Adapt{Touch: ui.TouchAuto, Compact: compactMode, System: ui.SystemOn})
	a := newAirApp(root)

	if desktop.IsAvailable(root) {
		desktop.SetShutdownMode(root, desktop.ShutdownOnExplicit)
		isMac := root.Env().OS() == core.OSMacOS
		isLinux := root.Env().OS() == core.OSLinux
		openMain := func() {
			if isMac {
				desktop.SetDockVisible(root, true)
			}
			win := desktop.OpenWindow(root, desktop.WindowOptions{
				Title:       locales.AppName(root),
				Width:       430,
				Height:      540,
				Key:         "main",
				Constraints: core.WindowConstraints{MinWidth: 360, MinHeight: 440},
			}, func(cx *core.Scope) core.Node {
				return a.renderSurface(cx, false)
			})
			a.mainWindow = win
			if win != nil {
				win.OnClose(root, func() {
					if a.mainWindow == win {
						a.mainWindow = nil
					}
					if isMac && !a.shuttingDown.Load() {
						desktop.SetDockVisible(root, false)
					}
					if isLinux && !a.shuttingDown.Load() && (a.tray == nil || !a.tray.Visible()) {
						a.quitApp()
					}
				})
			}
		}
		a.openMainFn = openMain
		panel := desktop.OpenPanel(root, desktop.PanelOptions{
			Width:      376,
			Height:     470,
			HideOnBlur: true,
		}, func(cx *core.Scope) core.Node {
			return a.renderSurface(cx, true)
		})
		a.trayPanel = panel
		a.tray = desktop.NewTray(root, desktop.TrayOptions{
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
		desktop.RegisterHotKey(root, panelHotKeyChord(root.Env().OS()), func() {
			if panel != nil {
				panel.Toggle()
			}
		})
		desktop.RegisterHotKey(root, "alt+shift+v", a.manualPushClipboard)
		desktop.RegisterHotKey(root, "alt+shift+s", a.toggleDesktopPortalDropMode)
		a.startDesktopPortalWatcher(root)
		desktop.OnReopen(root, openMain)
		desktop.OnOpenFiles(root, a.enqueueIncomingOpenFiles)
		if !desktop.LaunchedAtLogin(root) {
			openMain()
		} else if isMac {
			desktop.SetDockVisible(root, false)
		}
		return
	}

	nsgo.SetMainView(root, func(cx *core.Scope) core.Node {
		return a.renderSurface(cx, false)
	})
}

func newAirApp(cx *core.Scope) *airApp {
	a := &airApp{
		cx:                cx,
		toaster:           ui.NewToaster(cx),
		offline:           os.Getenv("AIRSEND_OFFLINE") == "1" || cx.Env().OS() == core.OSWeb,
		clip:              newClipGuard(),
		startupAt:         time.Now(),
		peerGraceGen:      map[string]uint64{},
		pendingLivePairs:  map[string]pendingLiveHalf{},
		unpairedInSession: map[string]bool{},
		offerDeclineCount: map[string]int{},
		mutedOfferPeers:   map[string]bool{},
	}
	liveAirAppPtr.Store(a)
	a.model, a.plat = detectPlatform(cx)
	p := a.loadPrefs(cx)
	p.Language = normalizePreferredLanguage(p.Language)
	preferredAppLang.Store(p.Language)
	a.langAtomic.Store(p.Language)
	if p.Language != "" {
		cx.SetLocale(p.Language)
	}
	a.prefs = core.NewSignalFunc(cx, p, nil)
	a.peers = core.NewSignalFunc(cx, []airpipe.PeerInfo(nil), nil)
	a.selectedHex = core.NewSignal(cx, "")
	a.lanIPs = core.NewSignalFunc(cx, localDisplayAddresses(), slices.Equal[[]string])
	a.draftText = core.NewSignal(cx, "")
	a.transferring = core.NewSignal[*activeProgress](cx, nil)
	a.feed = core.NewSignalFunc(cx, loadFeed(cx), nil)
	a.feedTopSeq = core.NewSignal[uint64](cx, 0)
	a.expandedBatches = core.NewSignalFunc(cx, map[string]bool{}, nil)
	a.previewItem = core.NewSignal[*feedItem](cx, nil)
	a.fullTextItem = core.NewSignal[*feedItem](cx, nil)
	a.feedSearch = core.NewSignal(cx, "")
	a.aliasDraft = core.NewSignal(cx, p.Alias)
	a.manualAddrDraft = core.NewSignal(cx, "")
	a.dropCard = core.NewSignal[*dropCardState](cx, nil)
	a.dropCardIdx = core.NewSignal(cx, 0)
	a.largeClipPrompt = core.NewSignal[*largeClipPromptState](cx, nil)
	a.portalDropMode = core.NewSignal(cx, false)
	a.portalSentLabel = core.NewSignal(cx, "")
	a.tempOpenUntil = core.NewSignal[int64](cx, 0)
	a.clipPauseUntil = core.NewSignal[int64](cx, 0)
	a.recentPhotos = core.NewSignalFunc(cx, []recentPhotoItem(nil), nil)
	a.recentPhotosPerm = core.NewSignal(cx, "unknown")
	a.sentRecentIDs = core.NewSignalFunc(cx, map[string]bool{}, nil)
	a.selectedRecentIDs = core.NewSignalFunc(cx, []string(nil), slices.Equal[[]string])
	a.reconnectingPeers = core.NewSignalFunc(cx, map[string]airpipe.PeerInfo{}, nil)
	a.outbox = core.NewSignalFunc(cx, []outboxItem(nil), nil)
	a.pendingOffers = core.NewSignalFunc(cx, []pendingTransferOffer(nil), nil)
	a.failedTransfer = core.NewSignal[*failedTransferState](cx, nil)
	a.undoBanner = core.NewSignal[*undoBannerState](cx, nil)
	a.copiedFeedID = core.NewSignal(cx, "")
	a.composerSentOK = core.NewSignal(cx, false)
	a.composerOpen = core.NewSignal(cx, false)
	a.feedSearchOpen = core.NewSignal(cx, false)
	a.aliasEditOpen = core.NewSignal(cx, false)
	a.manualConnectOpen = core.NewSignal(cx, false)
	a.liveNowTick = core.NewSignal[int64](cx, time.Now().Unix())
	a.contextMenuEnabled = core.NewSignal(cx, desktopContextMenuInstalled())
	a.ignoredPeers = core.NewSignalFunc(cx, map[string]bool{}, nil)
	a.sharePickerOpen = core.NewSignal(cx, false)
	a.sharePickerLabel = core.NewSignal(cx, "")
	a.loginEnabled = core.NewSignal(cx, false)
	a.localNetDenied = core.NewSignal(cx, false)
	a.notifDenied = core.NewSignal(cx, false)
	a.batteryOptRestricted = core.NewSignal(cx, false)
	a.bgRestricted = core.NewSignal(cx, false)
	a.settingsOpen = core.NewSignal(cx, false)
	a.supporterPrices = core.NewSignalFunc(cx, map[string]string{}, nil)
	a.supporterBusy = core.NewSignal(cx, "")
	a.keepAlive = newKeepAliveManager()
	a.pendingPublishes = map[string]*pendingPublish{}
	a.initPublishRules()
	a.swipeGroup = ui.NewSwipeActionsGroup()

	a.aliasAtomic.Store(p.Alias)
	a.autoAtomic.Store(p.AutoAccept)
	a.syncTrustSnapshot(p)
	cx.SetTheme(brandTheme())

	if desktop.IsAvailable(cx) {
		desktop.LaunchAtLogin(cx, a.loginEnabled.Set)
		if desktopUpdaterAvailable(cx) {
			updater.CheckDaily(cx)
		}
	}
	a.reopenAndroidReceiveFolder()
	a.initPatronage(cx)

	a.identityDir = filepath.Join(cx.DataDir(), "identity")
	if cx.DataDir() == "" {
		if dir, err := os.MkdirTemp("", "airpipe-id-*"); err == nil {
			a.identityDir, a.tempDir = dir, dir
		}
	}
	a.loadPersistedOutbox()

	cx.Effect(func() {
		cur := a.prefs.Get()
		cur.Language = normalizePreferredLanguage(cur.Language)
		prevAlias, _ := a.aliasAtomic.Swap(cur.Alias).(string)
		prevLang, _ := a.langAtomic.Swap(cur.Language).(string)
		preferredAppLang.Store(cur.Language)
		prevAuto := a.autoAtomic.Swap(cur.AutoAccept)
		a.syncTrustSnapshot(cur)
		saveJSON(cx.Storage(), "prefs_v2", cur)
		if prevLang != cur.Language {
			cx.SetLocale(cur.Language)
			if a.tray != nil {
				a.tray.SetTooltip(locales.AppName(cx))
			}
			if a.mainWindow != nil && a.mainWindow.Scope() != nil {
				desktop.SetTitle(a.mainWindow.Scope(), locales.AppName(cx))
			}
			a.syncAndroidResidentService()
			if desktopContextMenuSupported() && a.contextMenuEnabled.GetUntracked() {
				_ = installDesktopContextMenu()
			}
		}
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

	if !desktop.IsAvailable(cx) {
		cx.OnOpenFiles(a.enqueueIncomingOpenFiles)
	}
	if mobile.IsAvailable(cx) {
		mobile.OnShared(cx, func(items []core.SharedItem) {
			a.handleSharedItems(items)
		})
		mobile.OnOpenLinks(cx, func(links []string) {
			for _, l := range links {
				a.handleIncomingDeepLink(l)
			}
		})
		a.refreshRecentPhotos()
	} else if desktop.IsAvailable(cx) {
		desktop.OnOpenLinks(cx, func(links []string) {
			for _, l := range links {
				a.handleIncomingDeepLink(l)
			}
		})
	}

	if osKind := cx.Env().OS(); osKind == core.OSIOS || osKind == core.OSMacOS {
		cx.RequestPermission(core.PermissionLocalNetwork, func(s core.PermissionStatus) {
			a.localNetDenied.Set(s == core.PermissionDenied)
			if b := a.currentBus(); b != nil {
				b.RoamNow()
			}
		})
	}
	cx.NotificationPermission(func(p core.NotificationPermission) {
		a.notifDenied.Set(p == core.NotificationsDenied)
	})
	a.setupBackgroundAndPermissions()
	cx.OnNotificationPress(a.onSystemNotificationPress)
	cx.OnNotificationAction(a.onSystemNotificationAction)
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
		ShowRecent:    true,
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
	// On iOS, place received non-gallery files & folders inside <Sandbox>/Documents
	// (exposed via UIFileSharingEnabled + LSSupportsOpeningDocumentsInPlace) so they
	// appear immediately in iOS Files -> On My iPhone -> AirSend.
	if a.cx.Env().OS() == core.OSIOS {
		if docs, err := a.cx.UserDir(core.DocumentsDir); err == nil && docs != "" {
			_ = os.MkdirAll(docs, 0o755)
			return docs
		}
		if d := a.cx.DataDir(); d != "" {
			clean := filepath.Clean(d)
			if idx := strings.Index(filepath.ToSlash(clean), "/Library/"); idx > 0 {
				docs := filepath.Join(clean[:idx], "Documents")
				if os.MkdirAll(docs, 0o755) == nil {
					return docs
				}
			}
		}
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

func (a *airApp) inboundBatchSubdirThreshold() int {
	return surfaceProfileOf(a.cx).AutoBatchSubdirThreshold
}

func (a *airApp) startBus() {
	known := slices.Clone(a.prefs.GetUntracked().KnownEndpoints)
	go func() {
		id, err := airpipe.LoadIdentity(a.identityDir)
		if err != nil {
			return
		}
		bus, err := airpipe.StartBus(airpipe.BusConfig{
			Identity:      id,
			Alias:         func() string { s, _ := a.aliasAtomic.Load().(string); return s },
			Model:         a.model,
			Platform:      a.plat,
			ReceiveDir:    a.receiveDir,
			PublishDir:    a.publishStagingDir,
			AutoAccept:    a.autoAtomic.Load,
			CanAcceptPeer: a.canAcceptPeer,
			IsTrustedPeer: a.isExplicitlyTrustedPeer,
			TrustsPeer:    a.trustsPeerNodeID,
			RequireExplicitTrust: func() bool {
				a.trustMu.RLock()
				strict := a.requireTrustSnap
				a.trustMu.RUnlock()
				return strict && !a.isTempOpenReceiveActive()
			},
			RequireTargetConfirm: func() bool { return a.prefs.GetUntracked().ManualSingleTarget },
			BatchSubdirThreshold: a.inboundBatchSubdirThreshold(),
			KnownEndpoints:       known,
			OnFilesRelocated: func(moves map[string]string) {
				a.cx.Post(func() { a.relocateFeedPaths(moves) })
			},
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
				a.inboundClipStartNano.CompareAndSwap(0, time.Now().UnixNano())
				a.cx.Post(func() { a.onRemoteClipImage(peer, png) })
			},
			OnProgress: func(pr airpipe.TransferProgress) {
				if pr.Direction == "in" && pr.Bytes == 0 && !pr.Done {
					a.inboundClipStartNano.CompareAndSwap(0, time.Now().UnixNano())
				}
				bps, etaSec := 0, 0
				if !pr.Done {
					var rawBPS int64
					rawBPS, etaSec = a.speedMeter.SampleForStream(pr.Direction, pr.FileName, pr.Bytes, pr.Total, time.Now())
					bps = int(rawBPS)
				} else {
					a.speedMeter.ResetKey(pr.Direction)
				}
				queued := a.queuedTransferCount()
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
					if cur == nil && pr.Direction == "out" && pr.Total > 0 && pr.Total <= airpipe.SmallFileMaxBytes {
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
						SpeedBPS: int64(bps),
						ETASec:   etaSec,
						Queued:   queued,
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
			OnTransferOffer: func(peer airpipe.PeerInfo, offer airpipe.TransferOfferPayload, reply func(accept, trust bool, reason string)) {
				a.onRemoteTransferOffer(peer, offer, reply)
			},
			OnPeerPaired: func(peer airpipe.PeerInfo) {
				a.cx.Post(func() { a.trustPeer(peer.ID.Hex(), peer.Alias) })
			},
			OnOfferWaiting: func(peer airpipe.PeerInfo, offer airpipe.TransferOfferPayload) {
				a.cx.Post(func() {
					a.transferring.Set(&activeProgress{
						Name:     locales.WaitingPeerAccept(a.cx, peer.Alias),
						Outgoing: true,
						Waiting:  true,
					})
				})
			},
			OnOfferResolved: func(peer airpipe.PeerInfo, offer airpipe.TransferOfferPayload) {
				a.cx.Post(func() {
					if cur := a.transferring.GetUntracked(); cur != nil && cur.Waiting {
						a.transferring.Set(nil)
					}
				})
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
		if surfaceProfileOf(a.cx).SupportsLowPowerLifecycle {
			bus.SetLowPowerMode(core.Untracked(a.cx, a.cx.Env().Lifecycle) != core.LifecycleActive)
		}
		if desktop.IsAvailable(a.cx) && a.cx.DataDir() != "" {
			if srv, ipcErr := bus.StartIPCServer(filepath.Join(a.cx.DataDir(), "ctl.sock")); ipcErr == nil {
				srv.SetHooks(a.ipcHooks())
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
		liveAirAppPtr.CompareAndSwap(a, nil)

		cancels := a.cancelAllTransferQueues()
		for _, fn := range cancels {
			if fn != nil {
				fn()
			}
		}
		if a.portalPointerStop != nil {
			a.portalPointerStop()
			a.portalPointerStop = nil
		}
		if a.dropPanel != nil {
			a.dropPanel.Close()
			a.dropPanel = nil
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
				cleanIP := ipStr
				if idx := strings.IndexByte(cleanIP, '%'); idx >= 0 {
					cleanIP = cleanIP[:idx]
				}
				ip := net.ParseIP(cleanIP)
				if ip == nil || ip.IsLoopback() {
					continue
				}
				if ip.To4() != nil || !ip.IsLinkLocalUnicast() || airpipe.IsDirectP2PZoneHost(ipStr) {
					bus.ConnectEndpoint(ipStr, port)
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

func (a *airApp) isClipboardPauseActive() bool {
	until := a.clipPauseUntilUnix.Load()
	return until > 0 && time.Now().Unix() < until
}

func (a *airApp) isClipboardPauseTracked() bool {
	until := a.clipPauseUntil.Get()
	return until > 0 && time.Now().Unix() < until
}

func (a *airApp) isAutoClipboardEffectiveUntracked() bool {
	return surfaceProfileOf(a.cx).SupportsAutoClipboardSync && a.prefs.GetUntracked().AutoClipboard && !a.isClipboardPauseActive()
}

func (a *airApp) isAutoClipboardEffectiveTracked() bool {
	return surfaceProfileOf(a.cx).SupportsAutoClipboardSync && a.prefs.Get().AutoClipboard && !a.isClipboardPauseTracked()
}

func (a *airApp) pauseClipboardSyncFor(d time.Duration) {
	if d <= 0 {
		a.resumeClipboardSync()
		return
	}
	until := time.Now().Add(d).Unix()
	a.clipPauseUntilUnix.Store(until)
	a.clipPauseUntil.Set(until)
	gen := a.clipPauseGen.Add(1)
	a.cx.ClipboardChangeCount(a.clip.PassiveSyncChangeCount)
	a.afterRoot(d, func() {
		if a.shuttingDown.Load() || a.clipPauseGen.Load() != gen {
			return
		}
		a.resumeClipboardSync()
	})
	a.startLiveCountdownTicker()
	a.haptic(core.HapticSelection)
}

func (a *airApp) resumeClipboardSync() {
	a.clipPauseGen.Add(1)
	a.clipPauseUntilUnix.Store(0)
	a.clipPauseUntil.Set(0)
	a.cx.ClipboardChangeCount(a.clip.PassiveSyncChangeCount)
	a.haptic(core.HapticSelection)
}

func (a *airApp) consumeInboundClipStart() time.Time {
	if ns := a.inboundClipStartNano.Swap(0); ns > 0 {
		return time.Unix(0, ns)
	}
	return time.Time{}
}

// startClipboardWatcher monitors OS pasteboard sequence count on desktop hosts
// (avoiding mobile OS paste banners) and pushes newly copied text, screenshots,
// or Finder files automatically over the persistent AirPipe tunnel.
func (a *airApp) startClipboardWatcher() {
	if !surfaceProfileOf(a.cx).SupportsAutoClipboardSync {
		return
	}
	a.pollClipboardOnce()
	var tick func()
	tick = func() {
		if a.shuttingDown.Load() {
			return
		}
		a.pollClipboardOnce()
		a.afterRoot(650*time.Millisecond, tick)
	}
	a.afterRoot(650*time.Millisecond, tick)
}

func (a *airApp) pollClipboardOnce() {
	if a.shuttingDown.Load() {
		return
	}
	if !a.isAutoClipboardEffectiveUntracked() || !a.hasReadyTargetFor(true) || a.currentBus() == nil {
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

	inspectPayload := func() {
		// Inspect copied files -> copied screenshot/image -> copied text
		a.cx.ReadClipboardFiles(func(uris []string) {
			if len(uris) > 0 {
				var allPaths []string
				var totalBytes int64
				exceedsAutoLimit := false
				for _, u := range uris {
					p, ok := fileURLToPath(u)
					if !ok {
						continue
					}
					sz, _, valid := measurePathBytesCapped(p, maxAutoClipboardFileBytes+1)
					if !valid {
						continue
					}
					allPaths = append(allPaths, p)
					totalBytes += sz
					if sz > maxAutoClipboardFileBytes || totalBytes > maxAutoClipboardFileBytes {
						exceedsAutoLimit = true
					}
				}
				if len(allPaths) > 0 {
					sig := canonicalFilesDigest(allPaths)
					if !exceedsAutoLimit && a.clip.ClaimAutoOutbound(epoch, sig) {
						a.sendLocalPaths(allPaths, true, true)
					} else if exceedsAutoLimit && a.clip.ClaimAutoOutbound(epoch, sig) {
						a.showDesktopLargeFilePrompt(allPaths, totalBytes)
					}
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
						if a.offline {
							a.pushTextNow(trimmed, false, true)
						} else {
							gen := a.clipDebounceGen.Add(1)
							payload := trimmed
							a.afterRoot(380*time.Millisecond, func() {
								if a.shuttingDown.Load() || a.clipDebounceGen.Load() != gen {
									return
								}
								a.pushTextNow(payload, false, true)
							})
						}
					}
					finish()
				})
			})
		})
	}

	a.cx.ClipboardChangeCount(func(cnt int64) {
		if !a.clip.ShouldInspectChangeCount(epoch, cnt) {
			finish()
			return
		}
		a.cx.ClipboardFormats(func(formats []string) {
			if isSensitiveClipboardFormats(formats) {
				finish()
				return
			}
			a.cx.ReadClipboardItems(func(items []core.ClipboardItem, err error) {
				if err == nil && isSensitiveClipboardItems(items) {
					finish()
					return
				}
				inspectPayload()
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
			a.clip.FinishProgrammaticWrite(-1)
			if onCommitted != nil {
				onCommitted()
			}
		})
	case core.OSIOS:
		a.clip.FinishProgrammaticWrite(-1)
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

func (a *airApp) selectPeer(hexID string) {
	a.haptic(core.HapticSelection)
	prev := a.selectedHex.GetUntracked()
	a.selectedHex.Set(hexID)
	if hexID != "" && prev == hexID && !a.isExplicitlyTrustedUntracked(hexID) {
		a.ignoredPeers.Update(func(m map[string]bool) map[string]bool {
			if !m[hexID] {
				return m
			}
			next := maps.Clone(m)
			delete(next, hexID)
			return next
		})
	}
	if hexID == "" || a.isExplicitlyTrustedUntracked(hexID) {
		a.prefs.Update(func(p prefs) prefs {
			p.LastTargetHex = hexID
			return p
		})
	}
	if hexID != "" {
		a.flushPendingShares()
	}
}

func (a *airApp) onPeersUpdated(list []airpipe.PeerInfo) {
	// Automatically pair devices connected over an authorized physical USB ADB bridge
	// or the user's own authenticated personal Tailscale account (0-click continuity).
	autoPaired := false
	for _, p := range list {
		hexID := p.ID.Hex()
		if a.isExplicitlyTrustedUntracked(hexID) || a.wasUnpairedInSession(hexID) {
			continue
		}
		if airpipe.IsAuthenticatedUSBBridgePeer(p) || airpipe.IsOwnTailnetPeer(p) || (airpipe.PeerLinkKind(p) == airpipe.LinkUSB && p.TrustsMe) {
			alias := strings.TrimSpace(p.Alias)
			if alias == "" {
				alias = shortPeerCode(hexID)
			}
			a.prefs.Update(func(pr prefs) prefs {
				next := make(map[string]string, len(pr.TrustedPeers)+1)
				maps.Copy(next, pr.TrustedPeers)
				next[hexID] = alias
				pr.TrustedPeers = next
				return pr
			})
			autoPaired = true
		}
	}
	if autoPaired {
		a.syncTrustSnapshot(a.prefs.GetUntracked())
		if b := a.currentBus(); b != nil {
			b.NotifyHelloUpdate()
		}
	}

	prev := a.peers.GetUntracked()
	a.peers.Set(list)
	a.updateReconnectGrace(prev, list)
	trusted := a.trustedPeersUntracked()
	sel := a.selectedHex.GetUntracked()
	if sel != "" {
		found := false
		for _, p := range trusted {
			if p.ID.Hex() == sel {
				found = true
				break
			}
		}
		// Keep selection stable if the peer is an explicitly trusted device currently
		// inside the 2.5s reconnect grace window or sleeping (outbox-capable).
		if !found && !a.isExplicitlyTrustedUntracked(sel) {
			a.selectedHex.Set("")
			sel = ""
		}
	}
	if sel == "" && len(trusted) > 0 {
		pr := a.prefs.GetUntracked()
		if !pr.ManualSingleTarget && pr.trustedDirectSendEnabled() && pr.LastTargetHex != "" && a.isExplicitlyTrustedUntracked(pr.LastTargetHex) {
			for _, p := range trusted {
				if p.ID.Hex() == pr.LastTargetHex {
					a.selectedHex.Set(pr.LastTargetHex)
					break
				}
			}
		}
	}
	if len(trusted) > 0 {
		a.flushOutboxForOnlinePeers(trusted)
		if a.hasReadyTargetUntracked() {
			a.flushPendingShares()
		} else {
			a.pendingMu.Lock()
			hasPending := len(a.pendingFiles) > 0 || len(a.pendingTexts) > 0
			a.pendingMu.Unlock()
			if hasPending {
				a.sharePickerOpen.Set(true)
			}
		}
	}
	// Notify in background when an untrusted peer actively initiates mutual trust.
	for _, p := range list {
		if p.TrustsMe && !a.isExplicitlyTrustedUntracked(p.ID.Hex()) && !a.ignoredPeers.GetUntracked()[p.ID.Hex()] {
			a.notifyIfBackground(core.Notification{
				ID:     "trust-req-" + p.ID.Hex(),
				Title:  locales.TrustRequestPeerTitle(a.cx, p.Alias),
				Body:   locales.TrustBtn(a.cx),
				Silent: false,
			})
			break
		}
	}
	a.syncAndroidShareTargets(a.explicitTrustedPeersUntracked())
}

func (a *airApp) resolveOutboundTargetFor(list []airpipe.PeerInfo, trustedMap map[string]string, sel string, manualSingle, trustedDirect, autoSync bool) (targetID airpipe.NodeID, label string, ok bool) {
	if len(list) == 0 {
		return airpipe.NodeID{}, "", false
	}
	explicitTrusted := filterExplicitTrusted(list, trustedMap)
	// Automatic clipboard sync only pushes to explicitly trusted peers when trustedDirect is enabled.
	// When ManualSingleTarget is off, it stays synced across all connected trusted peers
	// even after the user picks a specific device for file transfers.
	if autoSync {
		if !trustedDirect {
			return airpipe.NodeID{}, "", false
		}
		if !manualSingle {
			if len(explicitTrusted) == 0 {
				return airpipe.NodeID{}, "", false
			}
			if len(explicitTrusted) == 1 {
				return explicitTrusted[0].ID, explicitTrusted[0].Alias, true
			}
			return airpipe.NodeID{}, locales.AllPeersChip(a.cx, fmt.Sprintf("%d", len(explicitTrusted))), true
		}
		if sel != "" {
			for _, p := range explicitTrusted {
				if p.ID.Hex() == sel {
					return p.ID, p.Alias, true
				}
			}
		}
		return airpipe.NodeID{}, "", false
	}
	if sel != "" {
		for _, p := range list {
			if p.ID.Hex() == sel {
				return p.ID, p.Alias, true
			}
		}
		return airpipe.NodeID{}, "", false
	}
	if manualSingle || !trustedDirect {
		return airpipe.NodeID{}, "", false
	}
	// Untrusted devices cannot receive implicit unselected transfers; trusted devices send directly once connected.
	if len(explicitTrusted) == 0 {
		return airpipe.NodeID{}, "", false
	}
	if len(explicitTrusted) == 1 {
		return explicitTrusted[0].ID, explicitTrusted[0].Alias, true
	}
	return airpipe.NodeID{}, locales.AllPeersChip(a.cx, fmt.Sprintf("%d", len(explicitTrusted))), true
}

func (a *airApp) resolveOutboundTarget(list []airpipe.PeerInfo, sel string, manualSingle bool) (targetID airpipe.NodeID, label string, ok bool) {
	pr := a.prefs.GetUntracked()
	return a.resolveOutboundTargetFor(list, pr.TrustedPeers, sel, manualSingle, pr.trustedDirectSendEnabled(), false)
}

func (a *airApp) hasReadyTargetTracked() bool {
	pr := a.prefs.Get()
	_, _, ok := a.resolveOutboundTargetFor(a.trustedPeersTracked(), pr.TrustedPeers, a.selectedHex.Get(), pr.ManualSingleTarget, pr.trustedDirectSendEnabled(), false)
	if ok {
		return true
	}
	return a.hasDormantTargetTracked()
}

func (a *airApp) hasReadyTargetUntracked() bool {
	if a.hasReadyTargetFor(false) {
		return true
	}
	_, _, ok := a.resolveDormantTargetUntracked()
	return ok
}

func (a *airApp) hasReadyTargetFor(autoSync bool) bool {
	pr := a.prefs.GetUntracked()
	_, _, ok := a.resolveOutboundTargetFor(a.trustedPeersUntracked(), pr.TrustedPeers, a.selectedHex.GetUntracked(), pr.ManualSingleTarget, pr.trustedDirectSendEnabled(), autoSync)
	return ok
}

func (a *airApp) hasAnyAvailablePeerUntracked() bool {
	return len(a.trustedPeersUntracked()) > 0 || len(a.sleepingTrustedPeersUntracked()) > 0
}

func (a *airApp) queuePendingForTargetChoice(files []airpipe.OutgoingFile, texts []string) bool {
	if !a.hasAnyAvailablePeerUntracked() || (len(files) == 0 && len(texts) == 0) {
		return false
	}
	a.pendingMu.Lock()
	a.pendingFiles = append(a.pendingFiles, files...)
	a.pendingTexts = append(a.pendingTexts, texts...)
	totalFiles := len(a.pendingFiles)
	firstFileName := ""
	if totalFiles > 0 {
		firstFileName = a.pendingFiles[0].Name
	}
	firstText := ""
	if len(a.pendingTexts) > 0 {
		firstText = a.pendingTexts[0]
	}
	a.pendingMu.Unlock()

	summary := ""
	switch {
	case totalFiles == 1:
		summary = firstFileName
	case totalFiles > 1:
		summary = locales.ShareSummaryFiles(a.cx, fmt.Sprintf("%d", totalFiles))
	case firstText != "":
		summary = singleLinePreview(firstText, 36)
	}
	a.sharePickerLabel.Set(summary)
	a.sharePickerOpen.Set(true)
	return true
}

func (a *airApp) requireReadyTarget(showFeedback bool) (airpipe.NodeID, string, bool) {
	return a.requireReadyTargetFor(showFeedback, false)
}

func (a *airApp) requireReadyTargetFor(showFeedback, autoSync bool) (airpipe.NodeID, string, bool) {
	list := a.trustedPeersUntracked()
	if len(list) == 0 {
		if showFeedback {
			a.haptic(core.HapticWarning)
			a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.NoTargetPeer(a.cx)})
		}
		return airpipe.NodeID{}, "", false
	}
	pr := a.prefs.GetUntracked()
	id, label, ok := a.resolveOutboundTargetFor(list, pr.TrustedPeers, a.selectedHex.GetUntracked(), pr.ManualSingleTarget, pr.trustedDirectSendEnabled(), autoSync)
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
	pr := a.prefs.GetUntracked()
	paused := a.isClipboardPauseActive() || !pr.AutoClipboard || !pr.trustedDirectSendEnabled()
	writeNow := func(prevLocal string, prevFiles []string) {
		if paused {
			if req.Ack != nil {
				req.Ack(nil)
			}
		} else {
			a.writeLocalClipboardText(req.Text, func() {
				if req.Ack != nil {
					req.Ack(nil)
				}
			})
		}
		if req.Quiet {
			return
		}
		linkURL := extractSingleURL(req.Text)
		feedID := airpipe.RandomHex(6)
		preview := singleLinePreview(req.Text, 48)
		a.prependFeed(feedItem{
			ID:        feedID,
			Kind:      "text",
			Direction: "in",
			PeerAlias: peer.Alias,
			Title:     preview,
			Text:      req.Text,
			URL:       linkURL,
			At:        time.Now().Unix(),
			AutoClip:  !req.Quiet && req.Ack == nil,
		})
		a.haptic(core.HapticSuccess)
		a.notifyIfBackground(core.Notification{
			ID:    "recv-" + feedID,
			Title: locales.ReceivedText(a.cx, peer.Alias),
			Body:  preview,
		})
		if !paused && len(prevFiles) > 0 {
			restorableFiles := slices.Clone(prevFiles)
			a.toaster.Show(ui.ToastContent{
				Type:     ui.ToastInfo,
				Title:    locales.ClipSyncedUndoToast(a.cx, peer.Alias),
				Action:   locales.UndoBtn(a.cx),
				Duration: 6 * time.Second,
				OnAction: func() {
					a.writeLocalClipboardFiles(restorableFiles, nil)
				},
			})
		} else if !paused && prevLocal != "" && prevLocal != req.Text {
			restorable := prevLocal
			a.toaster.Show(ui.ToastContent{
				Type:     ui.ToastInfo,
				Title:    locales.ClipSyncedUndoToast(a.cx, peer.Alias),
				Action:   locales.UndoBtn(a.cx),
				Duration: 6 * time.Second,
				OnAction: func() {
					a.writeLocalClipboardText(restorable, nil)
				},
			})
		}
		if linkURL != "" {
			hostTitle := linkURL
			if u, err := url.Parse(linkURL); err == nil && u.Host != "" {
				hostTitle = u.Host + u.Path
				if len(hostTitle) > 44 {
					hostTitle = hostTitle[:44] + "…"
				}
			}
			a.showDesktopDropCard(dropCardState{
				Title: hostTitle,
				Meta:  locales.DirIn(a.cx, peer.Alias),
				Kind:  "link",
				URL:   linkURL,
			})
		}
	}
	if !paused && desktop.IsAvailable(a.cx) && !req.Quiet {
		a.cx.ReadClipboardFiles(func(uris []string) {
			var prevFiles []string
			for _, u := range uris {
				if p, ok := fileURLToPath(u); ok && p != "" {
					prevFiles = append(prevFiles, p)
				}
			}
			if len(prevFiles) > 0 {
				writeNow("", prevFiles)
				return
			}
			a.cx.ReadClipboard(func(prev string) {
				writeNow(prev, nil)
			})
		})
		return
	}
	writeNow("", nil)
}

func (a *airApp) onRemoteClipText(peer airpipe.PeerInfo, text string) {
	a.onRemoteClipTextReq(peer, airpipe.ClipTextRequest{Text: text})
}

func (a *airApp) maybeWriteIncomingClipboardFiles(paths []string, arrivedAt time.Time) {
	pr := a.prefs.GetUntracked()
	if len(paths) == 0 || !surfaceProfileOf(a.cx).DirectFilesystem || a.isClipboardPauseActive() || !pr.AutoClipboard || !pr.trustedDirectSendEnabled() {
		return
	}
	pathsCopy := slices.Clone(paths)
	a.cx.ClipboardChangeCount(func(curCnt int64) {
		curPr := a.prefs.GetUntracked()
		if a.shuttingDown.Load() || a.isClipboardPauseActive() || !curPr.AutoClipboard || !curPr.trustedDirectSendEnabled() {
			return
		}
		if a.clip.CanWriteRemoteClipboard(curCnt, curCnt, arrivedAt) {
			a.writeLocalClipboardFiles(pathsCopy, nil)
		}
	})
}

func (a *airApp) onRemoteClipImage(peer airpipe.PeerInfo, png []byte) {
	arrivedAt := a.consumeInboundClipStart()
	pngCopy := slices.Clone(png)
	a.cx.ClipboardChangeCount(func(preCnt int64) {
		if a.shuttingDown.Load() {
			return
		}
		pr := a.prefs.GetUntracked()
		preAllowed := !a.isClipboardPauseActive() && pr.AutoClipboard && pr.trustedDirectSendEnabled() && a.clip.CanWriteRemoteClipboard(preCnt, preCnt, arrivedAt)
		saveDownloads := pr.SaveClipImageToDownloads
		recvDir := a.receiveDir()
		clipDir := a.clipCacheDir()
		thumbDir := a.thumbCacheDir()

		go func() {
			savedPath := storeClipboardImageAt(pngCopy, saveDownloads, recvDir, clipDir)
			thumbPath := generateImageThumbnail(thumbDir, savedPath, pngCopy)
			a.cx.Post(func() {
				if a.shuttingDown.Load() {
					return
				}
				feedID := airpipe.RandomHex(6)
				title := locales.ClipboardImageTitle(a.cx, formatSize(int64(len(pngCopy))))
				a.prependFeed(feedItem{
					ID:        feedID,
					Kind:      "image",
					Direction: "in",
					PeerAlias: peer.Alias,
					Title:     title,
					Path:      savedPath,
					ThumbPath: thumbPath,
					Size:      int64(len(pngCopy)),
					At:        time.Now().Unix(),
				})
				a.haptic(core.HapticSuccess)
				a.notifyIfBackground(core.Notification{
					ID:    "recv-" + feedID,
					Title: locales.ReceivedImage(a.cx, peer.Alias),
					Body:  title,
				})
				if savedPath != "" {
					a.showDesktopDropCard(dropCardState{
						Title:     title,
						Meta:      locales.DirIn(a.cx, peer.Alias),
						Kind:      "image",
						ThumbPath: thumbPath,
						Paths:     []string{savedPath},
						OpenPath:  savedPath,
					})
				}
				if !preAllowed || a.isClipboardPauseActive() || !a.prefs.GetUntracked().AutoClipboard {
					return
				}
				a.cx.ClipboardChangeCount(func(postCnt int64) {
					if a.shuttingDown.Load() || a.isClipboardPauseActive() || !a.prefs.GetUntracked().AutoClipboard {
						return
					}
					if a.clip.CanWriteRemoteClipboard(preCnt, postCnt, arrivedAt) {
						a.writeLocalClipboardImage(pngCopy)
					}
				})
			})
		}()
	})
}

func (a *airApp) onRemoteFile(peer airpipe.PeerInfo, rf airpipe.ReceivedFile) {
	arrivedAt := a.consumeInboundClipStart()
	a.transferring.Set(nil)
	recvDir := a.receiveDir()
	isMobile := mobile.IsAvailable(a.cx)
	isIOS := a.cx.Env().OS() == core.OSIOS
	autoGallery := isMobile && a.prefs.GetUntracked().saveMediaToGalleryEnabled()

	var prePairedVid string
	if isMobile && (rf.Gallery || (autoGallery && !rf.Clipboard && (isImagePath(rf.Path) || isVideoPath(rf.Path)))) {
		var waitForMate bool
		rf, prePairedVid, waitForMate = a.tryPairStreamedLivePhoto(peer, rf)
		if waitForMate {
			return
		}
	}

	if rf.Gallery {
		if isMobile {
			origPath := rf.Path
			pairedVid := prePairedVid
			if pairedVid == "" {
				pairedVid = findPairedLivePhotoVideo(origPath)
			}
			a.markRecentReceivedMedia(origPath)
			var feedID string
			if !rf.Quiet {
				feedID = a.recordIncomingFile(peer, rf)
			}
			saveMediaToLibrary(a.cx, origPath, pairedVid, filepath.Base(origPath), rf.MIME, rf.ModUnix, func(savedRef string, err error) {
				a.cx.Post(func() {
					if rf.Ack != nil {
						rf.Ack(savedRef, err)
					}
					if err != nil {
						return
					}
					a.markRecentReceivedMedia(savedRef)
					if isIOS {
						a.updateFeedMediaRef(feedID, origPath, "", savedRef)
					} else {
						a.updateFeedMediaRef(feedID, origPath, savedRef, "")
					}
					a.reclaimMigratedSandboxFiles(recvDir, origPath, pairedVid)
				})
			})
			return
		}
		if rf.Ack != nil {
			rf.Ack(rf.Relative, nil)
		}
	}

	if rf.Path != "" && (rf.Clipboard || (surfaceProfileOf(a.cx).IsDesktop && !rf.Quiet && a.isExplicitlyTrustedPeer(peer))) {
		a.maybeWriteIncomingClipboardFiles([]string{rf.Path}, arrivedAt)
	}

	shouldAutoGallery := autoGallery && !rf.Clipboard && !rf.Gallery && (isImagePath(rf.Path) || isVideoPath(rf.Path))
	if shouldAutoGallery {
		if rf.SubRole == airpipe.MediaRoleLiveVideo || (prePairedVid == "" && isVideoPath(rf.Path) && hasPairedLivePhotoImage(rf.Path)) {
			return
		}
	}

	var feedID string
	if !rf.Quiet {
		feedID = a.recordIncomingFile(peer, rf)
	}

	if shouldAutoGallery {
		origPath := rf.Path
		a.markRecentReceivedMedia(origPath)
		pairedVid := prePairedVid
		if pairedVid == "" {
			pairedVid = findPairedLivePhotoVideo(origPath)
		}
		saveMediaToLibrary(a.cx, origPath, pairedVid, filepath.Base(origPath), rf.MIME, rf.ModUnix, func(savedRef string, err error) {
			if err != nil {
				return
			}
			a.cx.Post(func() {
				a.markRecentReceivedMedia(savedRef)
				if isIOS {
					a.updateFeedMediaRef(feedID, origPath, "", savedRef)
				} else {
					a.updateFeedMediaRef(feedID, origPath, savedRef, "")
				}
				a.reclaimMigratedSandboxFiles(recvDir, origPath, pairedVid)
			})
		})
		return
	}

	if a.cx.Env().OS() == core.OSAndroid && !rf.Clipboard && !rf.Gallery {
		if a.prefs.GetUntracked().ReceiveFolder != "" {
			a.mirrorReceivedFilesToAndroidSAFWithFeed(feedID, []airpipe.ReceivedFile{rf})
		} else {
			a.migrateReceivedFilesToAndroidPublicDownloads(feedID, []airpipe.ReceivedFile{rf})
		}
	}
}

// onRemotePublish writes the composed caption/tags to the clipboard and hands
// publish-staging media directly to the target social platform router without
// polluting the personal Photo Gallery or Recent Transfers feed.
func (a *airApp) onRemotePublish(peer airpipe.PeerInfo, req airpipe.PublishRequest) {
	_ = peer
	if req.Draft.DraftID == "" {
		req.Draft.DraftID = publishDraftID()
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
	arrivedAt := a.consumeInboundClipStart()
	a.transferring.Set(nil)

	// Index paired Live Photo companion videos by GroupID and normalized stem inside this batch
	// so Gallery import merges still + video into a single Live Photo / Motion Photo instead of 2 separate items!
	pairedVideos := map[string]int{}
	pairedVideosByStem := map[string]int{}
	consumedAsCompanion := map[int]bool{}
	allMediaOrClip := true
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
		if !rf.Clipboard && !rf.Gallery && !isImagePath(rf.Path) && !isVideoPath(rf.Path) {
			allMediaOrClip = false
		}
	}
	isMobile := mobile.IsAvailable(a.cx)
	isIOS := a.cx.Env().OS() == core.OSIOS
	autoGallery := isMobile && a.prefs.GetUntracked().saveMediaToGalleryEnabled()
	// Pre-mark companion Live Photo videos in this batch before iterating in case the video precedes its still image.
	for idx, rf := range rfs {
		inMixedSubdir := !allMediaOrClip && strings.Contains(filepath.ToSlash(rf.Relative), "/")
		wantSave := rf.Gallery || (autoGallery && !rf.Clipboard && !inMixedSubdir && isImagePath(rf.Path))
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
	type galleryJob struct {
		rf           airpipe.ReceivedFile
		pairedVid    string
		companionAck func(string, error)
		ackPrimary   bool
	}
	var galleryJobs []galleryJob
	for idx, rf := range rfs {
		inMixedSubdir := !allMediaOrClip && strings.Contains(filepath.ToSlash(rf.Relative), "/")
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
				a.markRecentReceivedMedia(rf.Path)
				galleryJobs = append(galleryJobs, galleryJob{rf: rf, pairedVid: pairedVid, companionAck: companionAck, ackPrimary: true})
			} else if rf.Ack != nil {
				rf.Ack(rf.Relative, nil)
			}
		} else if autoGallery && !rf.Clipboard && !inMixedSubdir && (isImagePath(rf.Path) || isVideoPath(rf.Path)) && !consumedAsCompanion[idx] {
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
				a.markRecentReceivedMedia(rf.Path)
				galleryJobs = append(galleryJobs, galleryJob{rf: rf, pairedVid: pairedVid})
			}
		}
		if rf.Clipboard && rf.Path != "" {
			clipPaths = append(clipPaths, rf.Path)
		}
		if !rf.Quiet && !consumedAsCompanion[idx] {
			loud = append(loud, rf)
		}
	}
	if len(clipPaths) == 0 && surfaceProfileOf(a.cx).IsDesktop && a.isExplicitlyTrustedPeer(peer) && len(loud) >= 1 && len(loud) <= 8 {
		for _, rf := range loud {
			if rf.Path != "" {
				clipPaths = append(clipPaths, rf.Path)
			}
		}
	}
	if len(clipPaths) > 0 {
		a.maybeWriteIncomingClipboardFiles(clipPaths, arrivedAt)
	}
	if isIOS && filepath.Base(filepath.Clean(recvDir)) != "Documents" {
		candidates := make([]airpipe.ReceivedFile, 0, len(loud))
		for _, rf := range loud {
			inMixedSubdir := !allMediaOrClip && strings.Contains(filepath.ToSlash(rf.Relative), "/")
			if autoGallery && !inMixedSubdir && (isImagePath(rf.Path) || isVideoPath(rf.Path)) {
				continue
			}
			candidates = append(candidates, rf)
		}
		if zipPath, zipSize, packedSet := packIOSReceivedFolders(recvDir, candidates); zipPath != "" {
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
	}

	batchFeedID := ""
	var imagePathsForThumbs []string
	if len(loud) > 0 {
		// Coalesce multi-file batches into a single expandable summary row so receiving 50 photos
		// does not flush earlier clipboard texts and documents out of the 25-item feed.
		now := time.Now().Unix()
		var totalBytes int64
		var validPaths []string
		children := make([]feedChild, 0, len(loud))
		firstThumb := ""
		for i := len(loud) - 1; i >= 0; i-- {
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
			livePath := existingFeedPath(rf.Path)
			if livePath != "" {
				validPaths = append(validPaths, livePath)
				if kind == "image" && len(imagePathsForThumbs) < 4 {
					imagePathsForThumbs = append(imagePathsForThumbs, livePath)
				}
			}
			thumb := ""
			if kind == "image" && firstThumb == "" && rf.Path != "" {
				thumb = generateImageThumbnail(a.thumbCacheDir(), rf.Path, nil)
				if thumb != "" {
					firstThumb = thumb
				}
			}
			if len(children) < 60 {
				children = append(children, feedChild{
					Title:     filepath.Base(labelPath),
					Path:      livePath,
					ThumbPath: thumb,
					Kind:      kind,
					Size:      rf.Size,
				})
			}
		}
		for _, rf := range loud {
			totalBytes += rf.Size
		}

		latestName := loud[len(loud)-1].Name
		if loud[len(loud)-1].Path != "" {
			latestName = filepath.Base(loud[len(loud)-1].Path)
		}
		batchDir := commonParentDir(validPaths)
		batchKind := "file"
		if len(children) > 0 && children[0].Kind == "image" {
			batchKind = "image"
		} else if len(children) > 0 && children[0].Kind == "video" {
			batchKind = "video"
		}

		batchFeedID = airpipe.RandomHex(6)
		item := feedItem{
			ID:            batchFeedID,
			Kind:          batchKind,
			Direction:     "in",
			PeerAlias:     peer.Alias,
			Title:         locales.BatchFilesTitle(a.cx, latestName, fmt.Sprintf("%d", len(loud))),
			Path:          batchDir,
			ThumbPath:     firstThumb,
			Size:          totalBytes,
			At:            now,
			BatchCount:    len(loud),
			BatchDir:      batchDir,
			BatchChildren: children,
		}
		a.prependFeed(item)
		a.haptic(core.HapticSuccess)
		a.notifyIfBackground(core.Notification{
			ID:    "recv-" + batchFeedID,
			Title: locales.ReceivedFile(a.cx, peer.Alias),
			Body:  item.Title,
		})
		if len(validPaths) > 0 {
			a.showDesktopDropCard(dropCardState{
				Title:     item.Title,
				Meta:      locales.DirIn(a.cx, peer.Alias) + " · " + formatSize(totalBytes),
				Kind:      "batch",
				ThumbPath: firstThumb,
				Paths:     validPaths,
				OpenPath:  batchDir,
			})
		}
	}

	dispatchPostThumbMigrations := func() {
		for _, job := range galleryJobs {
			curJob := job
			saveMediaToLibrary(a.cx, curJob.rf.Path, curJob.pairedVid, filepath.Base(curJob.rf.Path), curJob.rf.MIME, curJob.rf.ModUnix, func(savedRef string, err error) {
				a.cx.Post(func() {
					if err == nil {
						a.markRecentReceivedMedia(savedRef)
						if isIOS {
							a.updateFeedMediaRef(batchFeedID, curJob.rf.Path, "", savedRef)
						} else {
							a.updateFeedMediaRef(batchFeedID, curJob.rf.Path, savedRef, "")
						}
						a.reclaimMigratedSandboxFiles(recvDir, curJob.rf.Path, curJob.pairedVid)
					}
					if curJob.ackPrimary && curJob.rf.Ack != nil {
						curJob.rf.Ack(savedRef, err)
					}
					if curJob.ackPrimary && curJob.companionAck != nil {
						curJob.companionAck(savedRef, err)
					}
				})
			})
		}
		if a.cx.Env().OS() == core.OSAndroid {
			nonGallery := make([]airpipe.ReceivedFile, 0, len(rfs))
			for idx, rf := range rfs {
				if rf.Clipboard || rf.Gallery || consumedAsCompanion[idx] {
					continue
				}
				inMixedSubdir := !allMediaOrClip && strings.Contains(filepath.ToSlash(rf.Relative), "/")
				if autoGallery && !inMixedSubdir && (isImagePath(rf.Path) || isVideoPath(rf.Path)) {
					continue
				}
				nonGallery = append(nonGallery, rf)
			}
			if a.prefs.GetUntracked().ReceiveFolder != "" {
				a.mirrorReceivedFilesToAndroidSAFWithFeed(batchFeedID, nonGallery)
			} else {
				a.migrateReceivedFilesToAndroidPublicDownloads(batchFeedID, nonGallery)
			}
		}
	}

	if batchFeedID != "" && len(imagePathsForThumbs) > 1 {
		a.attachBatchThumbnailsAsync(batchFeedID, imagePathsForThumbs, dispatchPostThumbMigrations)
	} else {
		dispatchPostThumbMigrations()
	}
}

func (a *airApp) recordIncomingFile(peer airpipe.PeerInfo, rf airpipe.ReceivedFile) string {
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
	livePath := existingFeedPath(rf.Path)
	thumbPath := ""
	if kind == "image" && rf.Path != "" {
		thumbPath = generateImageThumbnail(a.thumbCacheDir(), rf.Path, nil)
	}
	feedID := airpipe.RandomHex(6)
	a.prependFeed(feedItem{
		ID:        feedID,
		Kind:      kind,
		Direction: "in",
		PeerAlias: peer.Alias,
		Title:     title,
		Path:      livePath,
		ThumbPath: thumbPath,
		Size:      rf.Size,
		At:        time.Now().Unix(),
	})
	a.haptic(core.HapticSuccess)
	a.notifyIfBackground(core.Notification{
		ID:    "recv-" + feedID,
		Title: locales.ReceivedFile(a.cx, peer.Alias),
		Body:  title,
	})
	if livePath != "" && !rf.Clipboard {
		a.showDesktopDropCard(dropCardState{
			Title:     title,
			Meta:      locales.DirIn(a.cx, peer.Alias) + " · " + formatSize(rf.Size),
			Kind:      kind,
			ThumbPath: thumbPath,
			Paths:     []string{livePath},
			OpenPath:  livePath,
		})
	}
	return feedID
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
		invalidateLocalFileCache(removed...)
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
		if len(it.BatchChildren) > 0 {
			for j, ch := range it.BatchChildren {
				if ch.Path == "" {
					continue
				}
				cm := target[filepath.Clean(ch.Path)]
				if !cm {
					if abs, err := filepath.Abs(ch.Path); err == nil && target[filepath.Clean(abs)] {
						cm = true
					}
				}
				if cm {
					if !changed {
						next = slices.Clone(cur)
						changed = true
					}
					if &next[i].BatchChildren[0] == &cur[i].BatchChildren[0] {
						next[i].BatchChildren = slices.Clone(cur[i].BatchChildren)
					}
					next[i].BatchChildren[j].Path = ""
				}
			}
		}
	}
	if changed {
		a.feed.Set(next)
	}
}

func (a *airApp) relocateFeedPaths(moves map[string]string) {
	if len(moves) == 0 {
		return
	}
	normalized := make(map[string]string, len(moves)*2)
	var oldPaths []string
	for oldP, newP := range moves {
		if oldP == "" || newP == "" {
			continue
		}
		oldPaths = append(oldPaths, oldP, newP)
		normalized[filepath.Clean(oldP)] = newP
		if abs, err := filepath.Abs(oldP); err == nil {
			normalized[filepath.Clean(abs)] = newP
		}
	}
	invalidateLocalFileCache(oldPaths...)
	remap := func(p string) (string, bool) {
		if p == "" {
			return "", false
		}
		if dst, ok := normalized[filepath.Clean(p)]; ok {
			return dst, true
		}
		if abs, err := filepath.Abs(p); err == nil {
			if dst, ok := normalized[filepath.Clean(abs)]; ok {
				return dst, true
			}
		}
		return "", false
	}

	cur := a.feed.GetUntracked()
	changed := false
	var next []feedItem
	for i, it := range cur {
		if dst, ok := remap(it.Path); ok {
			if !changed {
				next = slices.Clone(cur)
				changed = true
			}
			next[i].Path = dst
		}
		if len(it.BatchChildren) > 0 {
			var updatedPaths []string
			childChanged := false
			for j, ch := range it.BatchChildren {
				if dst, ok := remap(ch.Path); ok {
					if !changed {
						next = slices.Clone(cur)
						changed = true
					}
					if !childChanged {
						next[i].BatchChildren = slices.Clone(cur[i].BatchChildren)
						childChanged = true
					}
					next[i].BatchChildren[j].Path = dst
					updatedPaths = append(updatedPaths, dst)
				} else if ch.Path != "" {
					updatedPaths = append(updatedPaths, ch.Path)
				}
			}
			if childChanged {
				if bd := commonParentDir(updatedPaths); bd != "" {
					next[i].BatchDir = bd
					next[i].Path = bd
				}
			}
		}
	}
	if changed {
		a.feed.Set(next)
	}
	for hi := range a.dropCardHistory {
		st := &a.dropCardHistory[hi]
		for pi, p := range st.Paths {
			if dst, ok := remap(p); ok {
				st.Paths[pi] = dst
			}
		}
		if dst, ok := remap(st.OpenPath); ok {
			st.OpenPath = dst
		} else if st.Kind == "batch" && len(st.Paths) > 0 {
			if bd := commonParentDir(st.Paths); bd != "" {
				st.OpenPath = bd
			}
		}
	}
	if dc := a.dropCard.GetUntracked(); dc != nil {
		cp := *dc
		cp.Paths = slices.Clone(dc.Paths)
		dcChanged := false
		for pi, p := range cp.Paths {
			if dst, ok := remap(p); ok {
				cp.Paths[pi] = dst
				dcChanged = true
			}
		}
		if dst, ok := remap(cp.OpenPath); ok {
			cp.OpenPath = dst
			dcChanged = true
		} else if dcChanged && cp.Kind == "batch" && len(cp.Paths) > 0 {
			if bd := commonParentDir(cp.Paths); bd != "" {
				cp.OpenPath = bd
			}
		}
		if dcChanged {
			a.dropCard.Set(&cp)
		}
	}
}

// afterRoot schedules fn on the root app scope a.cx instead of whatever transient
// Dynamic/Show/event-handler scope is currently executing. Without Scope.Run, NSGo binds
// AfterFunc to the running event handler's owner, so a signal write that re-runs that Dynamic
// immediately cancels the timer (e.g. leaving the green checkmark stuck forever).
func (a *airApp) afterRoot(d time.Duration, fn func()) func() bool {
	var stop func() bool
	a.cx.Run(func() {
		stop = a.cx.AfterFunc(d, fn)
	})
	return stop
}

// callHostRoot invokes CallHost bound to the root app scope a.cx instead of whatever
// transient Dynamic/Show/event-handler scope is currently executing, preventing NSGo from
// dropping host replies when a signal write disposes the triggering Dynamic scope.
func (a *airApp) callHostRoot(name string, data any, done func(result any, err error)) {
	a.cx.Run(func() {
		a.cx.CallHost(name, data, done)
	})
}

func (a *airApp) showUndoBanner(msg string, undo func()) {
	gen := a.undoBannerGen.Add(1)
	a.undoBanner.Set(&undoBannerState{Message: msg, Undo: undo})
	a.afterRoot(4*time.Second, func() {
		if a.shuttingDown.Load() || a.undoBannerGen.Load() != gen {
			return
		}
		a.undoBanner.Set(nil)
	})
}

func (a *airApp) removeFeedItem(id string) {
	cur := a.feed.GetUntracked()
	prev := slices.Clone(cur)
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
	a.showUndoBanner(locales.RemovedItemToast(a.cx), func() {
		a.feed.Set(prev)
		a.haptic(core.HapticSelection)
	})
}

func (a *airApp) clearFeed() {
	cur := a.feed.GetUntracked()
	if len(cur) == 0 {
		return
	}
	prev := slices.Clone(cur)
	a.feed.Set([]feedItem{})
	a.haptic(core.HapticSelection)
	a.showUndoBanner(locales.ClearedFeedToast(a.cx), func() {
		a.feed.Set(prev)
		a.haptic(core.HapticSelection)
	})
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
	a.feedTopSeq.Set(a.feedTopSeq.GetUntracked() + 1)
}

func (a *airApp) registerSurface(cx *core.Scope) {
	if cx == nil {
		return
	}
	a.surfacesMu.Lock()
	for _, s := range a.surfaces {
		if s == cx {
			a.surfacesMu.Unlock()
			return
		}
	}
	a.surfaces = append(a.surfaces, cx)
	a.surfacesMu.Unlock()
	cx.Cleanup(func() {
		a.surfacesMu.Lock()
		a.surfaces = slices.DeleteFunc(a.surfaces, func(s *core.Scope) bool { return s == cx })
		a.surfacesMu.Unlock()
	})
}

func (a *airApp) animateSurfaces(kind heroMotionKind) {
	a.surfacesMu.Lock()
	targets := make([]*core.Scope, 0, len(a.surfaces))
	for _, s := range a.surfaces {
		if s != nil && !s.Disposed() {
			targets = append(targets, s)
		}
	}
	a.surfacesMu.Unlock()
	if len(targets) == 0 && a.cx != nil && !a.cx.Disposed() {
		targets = append(targets, a.cx)
	}
	for _, s := range targets {
		triggerSurfaceHeroTransition(s, kind)
	}
}

func (a *airApp) openSettings() {
	a.aliasDraft.Set(a.prefs.GetUntracked().Alias)
	if !a.settingsOpen.GetUntracked() {
		if !isMobileSurface(a.cx) {
			a.animateSurfaces(heroSpatialExpand)
		}
		a.settingsOpen.Set(true)
	}
}

func (a *airApp) closeSettings() {
	if a.settingsOpen.GetUntracked() {
		if !isMobileSurface(a.cx) {
			a.animateSurfaces(heroSpatialCollapse)
		}
		a.settingsOpen.Set(false)
	}
}

func (a *airApp) isWritingUntracked() bool {
	return a.composerOpen.GetUntracked() || strings.TrimSpace(a.draftText.GetUntracked()) != ""
}

func (a *airApp) openTextComposer() {
	if !a.isWritingUntracked() {
		a.composerHeroSeq.Add(1)
		a.animateSurfaces(heroSpatialExpand)
	}
	if !a.composerOpen.GetUntracked() {
		a.composerOpen.Set(true)
	}
}

func (a *airApp) closeTextComposer(clearDraft bool) {
	wasWriting := a.isWritingUntracked()
	nextDraft := a.draftText.GetUntracked()
	if clearDraft {
		nextDraft = ""
	}
	nowWriting := strings.TrimSpace(nextDraft) != ""
	if wasWriting && !nowWriting {
		a.composerHeroSeq.Add(1)
		a.animateSurfaces(heroSpatialCollapse)
	}
	if clearDraft && a.draftText.GetUntracked() != "" {
		a.draftText.Set("")
	}
	if a.composerOpen.GetUntracked() {
		a.composerOpen.Set(false)
	}
}

func (a *airApp) setDraftText(v string) {
	trimmed := strings.TrimSpace(v)
	if trimmed != "" {
		a.clearComposerSent()
	}
	wasWriting := a.isWritingUntracked()
	openLatch := a.composerOpen.GetUntracked() || trimmed != ""
	nowWriting := openLatch || trimmed != ""
	if wasWriting != nowWriting {
		a.composerHeroSeq.Add(1)
		kind := heroSpatialCollapse
		if nowWriting {
			kind = heroSpatialExpand
		}
		a.animateSurfaces(kind)
	}
	if openLatch && !a.composerOpen.GetUntracked() {
		a.composerOpen.Set(true)
	}
	a.draftText.Set(v)
}

func (a *airApp) clearComposerSent() {
	a.composerSentGen.Add(1)
	if a.composerSentOK.GetUntracked() {
		if a.cx != nil && !a.isWritingUntracked() && len(a.selectedRecentIDs.GetUntracked()) == 0 {
			a.animateSurfaces(heroSpatialCollapse)
		}
		a.composerSentOK.Set(false)
	}
}

func (a *airApp) isFeedSearchActiveUntracked() bool {
	return a.feedSearchOpen.GetUntracked() || strings.TrimSpace(a.feedSearch.GetUntracked()) != ""
}

func (a *airApp) openFeedSearch() {
	if !a.isFeedSearchActiveUntracked() {
		a.searchHeroSeq.Add(1)
		a.animateSurfaces(heroSpatialExpand)
	}
	if !a.feedSearchOpen.GetUntracked() {
		a.feedSearchOpen.Set(true)
	}
}

func (a *airApp) closeFeedSearch() {
	if a.isFeedSearchActiveUntracked() {
		a.searchHeroSeq.Add(1)
		a.animateSurfaces(heroSpatialCollapse)
	}
	if a.feedSearch.GetUntracked() != "" {
		a.feedSearch.Set("")
	}
	if a.feedSearchOpen.GetUntracked() {
		a.feedSearchOpen.Set(false)
	}
}

func (a *airApp) submitDraftText() {
	txt := strings.TrimSpace(a.draftText.GetUntracked())
	if txt == "" {
		return
	}
	if !a.hasReadyTargetUntracked() {
		if a.queuePendingForTargetChoice(nil, []string{txt}) {
			a.closeTextComposer(true)
			return
		}
		a.requireReadyTarget(true)
		return
	}
	if !a.clip.AllowManualSend(canonicalTextDigest(txt), false) {
		return
	}
	a.closeTextComposer(true)
	a.flashComposerSentWithHero(false)
	a.pushTextNow(txt, true, false)
}

func (a *airApp) flashCopiedFeed(id string) {
	if id == "" {
		return
	}
	gen := a.copiedFeedGen.Add(1)
	a.copiedFeedID.Set(id)
	a.afterRoot(1150*time.Millisecond, func() {
		if a.shuttingDown.Load() || a.copiedFeedGen.Load() != gen {
			return
		}
		a.copiedFeedID.Set("")
	})
}

func (a *airApp) flashComposerSent() {
	a.flashComposerSentWithHero(true)
}

func (a *airApp) flashComposerSentWithHero(animateEnter bool) {
	gen := a.composerSentGen.Add(1)
	if !a.composerSentOK.GetUntracked() {
		if animateEnter && a.cx != nil && !a.isWritingUntracked() && len(a.selectedRecentIDs.GetUntracked()) == 0 {
			a.animateSurfaces(heroConfirmPulse)
		}
		a.composerSentOK.Set(true)
	}
	a.afterRoot(950*time.Millisecond, func() {
		if a.shuttingDown.Load() || a.composerSentGen.Load() != gen {
			return
		}
		if a.composerSentOK.GetUntracked() {
			if a.cx != nil && !a.isWritingUntracked() && len(a.selectedRecentIDs.GetUntracked()) == 0 {
				a.animateSurfaces(heroSpatialCollapse)
			}
			a.composerSentOK.Set(false)
		}
	})
}

func (a *airApp) pushTextNow(txt string, showFeedback, autoSync bool) {
	txt = strings.TrimSpace(txt)
	if txt == "" {
		return
	}
	targetID, targetLabel, ok := a.requireReadyTargetFor(false, autoSync)
	if !ok {
		if !autoSync {
			if dormHex, dormAlias, dormOK := a.resolveDormantTargetUntracked(); dormOK {
				a.enqueueOutboxText(dormHex, dormAlias, txt)
				return
			}
			if showFeedback {
				a.requireReadyTargetFor(true, false)
			}
		}
		return
	}
	a.pushTextToTarget(targetID, targetLabel, txt, showFeedback, autoSync)
}

func (a *airApp) pushTextToTarget(targetID airpipe.NodeID, targetLabel, txt string, showFeedback, autoSync bool) {
	b := a.currentBus()
	if b == nil {
		return
	}
	a.failedTransfer.Set(nil)
	go func() {
		timeout := 6 * time.Second
		if !autoSync {
			timeout = 65 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		err := b.PushClipText(ctx, targetID, txt, autoSync)
		if errors.Is(err, airpipe.ErrEchoSuppressed) {
			return
		}
		a.cx.Post(func() {
			if err != nil {
				if showFeedback {
					a.showSendFailureFor(singleLinePreview(txt, 28), err, func() { a.pushTextNow(txt, true, false) })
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
				URL:       extractSingleURL(txt),
				At:        time.Now().Unix(),
				AutoClip:  autoSync,
			})
			if showFeedback {
				a.haptic(core.HapticSuccess)
			}
		})
	}()
}

func (a *airApp) pushClipboardImageNow(png []byte, showFeedback, autoSync bool) {
	if len(png) == 0 {
		return
	}
	targetID, targetLabel, ok := a.requireReadyTargetFor(false, autoSync)
	if !ok {
		if !autoSync {
			if dormHex, dormAlias, dormOK := a.resolveDormantTargetUntracked(); dormOK {
				if cached := a.cacheClipboardImage(png); cached != "" {
					a.enqueueOutboxFiles(dormHex, dormAlias, []string{cached}, int64(len(png)))
					return
				}
			}
			if showFeedback {
				a.requireReadyTargetFor(true, false)
			}
		}
		return
	}
	b := a.currentBus()
	if b == nil {
		return
	}
	go func() {
		timeout := 30 * time.Second
		if !autoSync {
			timeout = 70 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		err := b.PushClipImage(ctx, targetID, png, autoSync)
		if errors.Is(err, airpipe.ErrEchoSuppressed) {
			return
		}
		a.cx.Post(func() {
			if err != nil {
				if showFeedback {
					pngCopy := slices.Clone(png)
					a.showSendFailure(err, func() { a.pushClipboardImageNow(pngCopy, true, false) })
				}
				return
			}
			cached := a.cacheClipboardImage(png)
			thumb := generateImageThumbnail(a.thumbCacheDir(), cached, png)
			a.prependFeed(feedItem{
				ID:        airpipe.RandomHex(6),
				Kind:      "image",
				Direction: "out",
				PeerAlias: targetLabel,
				Title:     locales.ClipboardImageTitle(a.cx, formatSize(int64(len(png)))),
				Path:      cached,
				ThumbPath: thumb,
				Size:      int64(len(png)),
				At:        time.Now().Unix(),
			})
			if showFeedback {
				a.haptic(core.HapticSuccess)
			}
		})
	}()
}

func (a *airApp) manualPushClipboard() {
	if !a.hasReadyTargetUntracked() {
		a.requireReadyTarget(true)
		return
	}
	a.cx.ReadClipboardFiles(func(uris []string) {
		if len(uris) > 0 {
			a.flashComposerSent()
			a.dropURIsAndSend(uris, true)
			return
		}
		a.cx.ReadClipboardImage(func(img core.ClipboardImage, ok bool, err error) {
			if err == nil && ok && len(img.PNG) > 0 {
				if a.clip.AllowManualSend(canonicalImageDigest(img.PNG), true) {
					a.flashComposerSent()
					a.pushClipboardImageNow(img.PNG, true, false)
				}
				return
			}
			a.cx.ReadClipboardItems(func(items []core.ClipboardItem, ierr error) {
				if ierr == nil && a.pushClipboardItems(items) {
					a.flashComposerSent()
					return
				}
				a.cx.ReadClipboard(func(txt string) {
					if strings.TrimSpace(txt) == "" {
						a.toaster.Show(ui.ToastContent{Type: ui.ToastInfo, Title: locales.ClipboardEmpty(a.cx)})
						return
					}
					if a.clip.AllowManualSend(canonicalTextDigest(txt), true) {
						a.flashComposerSent()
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
	if !a.hasReadyTargetUntracked() {
		a.requireReadyTarget(true)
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
		a.callHostRoot("media.pick", map[string]any{"limit": 500}, func(res any, err error) {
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
					if uri, _ := em["uri"].(string); uri != "" {
						if sz, ok := jsonInt64(em["size"]); ok && sz > 0 {
							name, _ := em["name"].(string)
							if name == "" {
								name = "media"
							}
							mime, _ := em["mime"].(string)
							if mime == "" {
								mime = airpipe.GuessMIME(name)
							}
							modUnix, _ := jsonInt64(em["modUnix"])
							streamURI := uri
							streamName := name
							picked = append(picked, pickedMediaFile{
								URI:     streamURI,
								Name:    streamName,
								MIME:    mime,
								Size:    sz,
								ModUnix: modUnix,
								Open:    func() (io.ReadCloser, error) { return a.openAndroidMediaURI(streamURI, streamName) },
							})
							continue
						}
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
									_ = os.Remove(filepath.Dir(cleanPath))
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

type pickedMediaFile struct {
	Path      string
	URI       string
	AssetID   string
	ThumbPath string
	Name      string
	MIME      string
	Size      int64
	ModUnix   int64
	GroupID   string
	SubRole   string
	Open      func() (io.ReadCloser, error)
	OnAck     func()
	Cleanup   func()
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
	targetID, targetLabel, ok := a.requireReadyTargetFor(false, false)
	if !ok {
		if dormHex, dormAlias, dormOK := a.resolveDormantTargetUntracked(); dormOK {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
				defer cancel()
				var out []airpipe.OutgoingFile
				var cleanups []func()
				for it := range start(ctx) {
					fp := it.Path
					if it.Cleanup != nil {
						cleanups = append(cleanups, it.Cleanup)
					}
					name := it.Name
					if name == "" {
						name = filepath.Base(fp)
					}
					mime := it.MIME
					if mime == "" {
						mime = airpipe.GuessMIME(name)
					}
					openFn := it.Open
					if openFn == nil {
						openFn = func() (io.ReadCloser, error) { return os.Open(fp) }
					}
					out = append(out, airpipe.OutgoingFile{
						Name:    name,
						Size:    it.Size,
						ModUnix: it.ModUnix,
						MIME:    mime,
						GroupID: it.GroupID,
						SubRole: it.SubRole,
						Open:    openFn,
						OnAck:   it.OnAck,
					})
				}
				a.cx.Post(func() {
					cleanupAll := func() {
						for _, fn := range cleanups {
							fn()
						}
					}
					if len(out) == 0 {
						cleanupAll()
						return
					}
					a.enqueueOutboxOutgoingFiles(dormHex, dormAlias, out, nil, cleanupAll)
				})
			}()
			return
		}
		a.requireReadyTarget(true)
		releaseUnused()
		return
	}
	b := a.currentBus()
	if b == nil {
		releaseUnused()
		return
	}
	queueKey := "broadcast"
	if !targetID.IsZero() {
		queueKey = targetID.Hex()
	}
	a.enqueueTransferJobFor(queueKey, func(jobCtx context.Context) {
		ctx, cancel := context.WithTimeout(jobCtx, 4*time.Hour)
		jobStart := time.Now()
		var firstItemReady atomic.Bool
		var pipelineDone atomic.Bool
		stream := start(ctx)
		prepTimer := time.AfterFunc(180*time.Millisecond, func() {
			if firstItemReady.Load() || pipelineDone.Load() {
				return
			}
			a.cx.Post(func() {
				if firstItemReady.Load() || pipelineDone.Load() || a.transferring.GetUntracked() != nil {
					return
				}
				a.transferring.Set(&activeProgress{Preparing: true, Index: 1, Total: expectedTotal, Outgoing: true, Queued: a.queuedTransferCount()})
			})
		})

		var cleanMu sync.Mutex
		var fallbackCleanups []func()
		defer func() {
			pipelineDone.Store(true)
			prepTimer.Stop()
			for leftover := range stream {
				if leftover.Cleanup != nil {
					leftover.Cleanup()
				}
			}
			cleanMu.Lock()
			rem := fallbackCleanups
			fallbackCleanups = nil
			cleanMu.Unlock()
			for _, fn := range rem {
				if fn != nil {
					fn()
				}
			}
			cancel()
		}()

		type sentMeta struct {
			name      string
			size      int64
			thumbPath string
			uri       string
			assetID   string
			subRole   string
		}
		var (
			sentMu    sync.Mutex
			sentItems []sentMeta
		)
		total := expectedTotal
		batchID := ""
		if expectedTotal >= 2 {
			batchID = "b-" + airpipe.RandomHex(6)
		}
		thumbCache := a.thumbCacheDir()
		var thumbsGenerated atomic.Int32

		outCh := make(chan airpipe.OutgoingFile, 8)
		go func() {
			defer close(outCh)
			for it := range stream {
				if firstItemReady.CompareAndSwap(false, true) {
					prepTimer.Stop()
				}
				fp := it.Path
				itemThumb := it.ThumbPath
				itemURI := it.URI
				itemAssetID := it.AssetID
				itemAck := it.OnAck
				name := it.Name
				if name == "" {
					name = filepath.Base(fp)
				}
				mime := it.MIME
				if mime == "" {
					mime = airpipe.GuessMIME(name)
				}
				subRole := it.SubRole
				rawClean := it.Cleanup
				var cleanFn func()
				if rawClean != nil {
					var once sync.Once
					cleanFn = func() { once.Do(rawClean) }
					cleanMu.Lock()
					fallbackCleanups = append(fallbackCleanups, cleanFn)
					cleanMu.Unlock()
				}
				openFn := it.Open
				if openFn == nil {
					openFn = func() (io.ReadCloser, error) { return os.Open(fp) }
				}
				of := airpipe.OutgoingFile{
					Name:       name,
					Size:       it.Size,
					ModUnix:    it.ModUnix,
					MIME:       mime,
					GroupID:    it.GroupID,
					SubRole:    subRole,
					BatchID:    batchID,
					BatchTotal: expectedTotal,
					Open:       openFn,
					OnAck: func() {
						thumb := ""
						if subRole != airpipe.MediaRoleLiveVideo && isImagePath(name) {
							if hasLocalFile(itemThumb) {
								thumb = itemThumb
							} else if fp != "" && thumbsGenerated.Add(1) <= 4 {
								thumb = generateImageThumbnail(thumbCache, fp, nil)
							}
						}
						if cleanFn != nil {
							cleanFn()
						}
						if itemAck != nil {
							itemAck()
						}
						if subRole != airpipe.MediaRoleLiveVideo {
							sentMu.Lock()
							sentItems = append(sentItems, sentMeta{
								name:      filepath.Base(name),
								size:      it.Size,
								thumbPath: thumb,
								uri:       itemURI,
								assetID:   itemAssetID,
								subRole:   subRole,
							})
							sentMu.Unlock()
						}
					},
				}
				select {
				case <-ctx.Done():
					if cleanFn != nil {
						cleanFn()
					}
					return
				case outCh <- of:
				}
			}
		}()

		upfrontOffer := &airpipe.TransferOfferPayload{
			Kind:  "photos",
			Count: expectedTotal,
		}
		sendErr := b.SendFileChannelWithOffer(ctx, targetID, upfrontOffer, outCh, func(curIdx int, of airpipe.OutgoingFile) {
			curTotal := max(total, curIdx)
			if curIdx >= curTotal {
				return
			}
			if curTotal == 1 && time.Since(jobStart) < 180*time.Millisecond {
				return
			}
			curName := filepath.Base(of.Name)
			a.cx.Post(func() {
				if pipelineDone.Load() {
					return
				}
				a.transferring.Set(&activeProgress{
					Name:     curName,
					Percent:  0,
					Index:    curIdx,
					Total:    curTotal,
					Outgoing: true,
					Queued:   a.queuedTransferCount(),
				})
			})
		})
		pipelineDone.Store(true)
		prepTimer.Stop()

		sentMu.Lock()
		completed := slices.Clone(sentItems)
		sentMu.Unlock()

		a.cx.Post(func() {
			a.transferring.Set(nil)
			if sendErr != nil {
				if errors.Is(sendErr, context.Canceled) {
					return
				}
				a.showSendFailureFor("", sendErr, nil)
				return
			}
			if len(completed) == 0 {
				return
			}
			now := time.Now().Unix()
			if len(completed) == 1 {
				f := completed[0]
				kind := "file"
				if isImagePath(f.name) {
					kind = "image"
				} else if isVideoPath(f.name) {
					kind = "video"
				}
				a.prependFeed(feedItem{
					ID:        airpipe.RandomHex(6),
					Kind:      kind,
					Direction: "out",
					PeerAlias: targetLabel,
					Title:     f.name,
					URI:       f.uri,
					AssetID:   f.assetID,
					ThumbPath: f.thumbPath,
					Size:      f.size,
					At:        now,
				})
				a.haptic(core.HapticSuccess)
				a.notifyDesktopPortalSent(targetLabel)
				return
			}
			var totalBytes int64
			firstThumb := ""
			for _, f := range completed {
				totalBytes += f.size
				if firstThumb == "" && f.thumbPath != "" {
					firstThumb = f.thumbPath
				}
			}
			startIdx := max(0, len(completed)-25)
			children := make([]feedChild, 0, len(completed)-startIdx)
			for i := len(completed) - 1; i >= startIdx; i-- {
				f := completed[i]
				kind := "file"
				if isImagePath(f.name) {
					kind = "image"
				} else if isVideoPath(f.name) {
					kind = "video"
				}
				children = append(children, feedChild{
					Title:     f.name,
					URI:       f.uri,
					AssetID:   f.assetID,
					ThumbPath: f.thumbPath,
					Kind:      kind,
					Size:      f.size,
				})
			}
			latest := completed[len(completed)-1]
			batchKind := "file"
			if isImagePath(latest.name) {
				batchKind = "image"
			} else if isVideoPath(latest.name) {
				batchKind = "video"
			}
			a.prependFeed(feedItem{
				ID:            airpipe.RandomHex(6),
				Kind:          batchKind,
				Direction:     "out",
				PeerAlias:     targetLabel,
				Title:         locales.BatchFilesTitle(a.cx, latest.name, fmt.Sprintf("%d", len(completed))),
				ThumbPath:     firstThumb,
				Size:          totalBytes,
				At:            now,
				BatchCount:    len(completed),
				BatchChildren: children,
			})
			a.haptic(core.HapticSuccess)
			a.notifyDesktopPortalSent(targetLabel)
		})
	})
}

func (a *airApp) pickAndSendFiles() {
	if !a.hasAnyAvailablePeerUntracked() {
		a.requireReadyTarget(true)
		return
	}
	a.withDesktopPickerGuard(func(done func()) {
		a.cx.PickFiles(core.PickFilesOptions{Multiple: true, Limit: 500}, func(files []core.File, err error) {
			defer done()
			if err != nil || len(files) == 0 {
				return
			}
			out := make([]airpipe.OutgoingFile, 0, len(files))
			localPaths := make([]string, 0, len(files))
			var tempPaths []string
			for _, f := range files {
				file := f
				localPaths = append(localPaths, file.Path)
				if file.Temporary && file.Path != "" {
					tempPaths = append(tempPaths, file.Path)
				}
				out = append(out, airpipe.OutgoingFile{
					Name:    file.Name,
					Size:    file.Size,
					ModUnix: file.Modified.Unix(),
					MIME:    file.MIME,
					Open:    func() (io.ReadCloser, error) { return file.Open() },
				})
			}
			cleanupTemps := func() {
				for _, tp := range tempPaths {
					_ = os.Remove(tp)
				}
			}
			if !a.hasReadyTargetFor(false) {
				if dormHex, dormAlias, dormOK := a.resolveDormantTargetUntracked(); dormOK {
					a.enqueueOutboxOutgoingFiles(dormHex, dormAlias, out, localPaths, cleanupTemps)
					return
				}
				for i := range out {
					if i < len(tempPaths) {
						tp := tempPaths[i]
						prevAck := out[i].OnAck
						out[i].OnAck = func() {
							if prevAck != nil {
								prevAck()
							}
							_ = os.Remove(tp)
						}
					}
				}
				if a.queuePendingForTargetChoice(out, nil) {
					return
				}
			}
			a.sendOutgoingFilesWithMode(out, localPaths, false, cleanupTemps)
		})
	})
}

func (a *airApp) dropURIsToPeer(uris []string, targetHex string) {
	if len(uris) == 0 {
		return
	}
	if targetHex == "" {
		a.dropURIsAndSend(uris, false)
		return
	}
	var targetPeer *airpipe.PeerInfo
	for _, p := range a.trustedPeersUntracked() {
		if p.ID.Hex() == targetHex {
			cp := p
			targetPeer = &cp
			break
		}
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
				Name: file.Name,
				Size: file.Size,
				MIME: file.MIME,
				Open: func() (io.ReadCloser, error) { return file.Open() },
			})
		}
	}
	if targetPeer != nil {
		if len(out) > 0 {
			a.sendOutgoingFilesToTarget(targetPeer.ID, targetPeer.Alias, out, nil, nil)
		}
		if len(localPaths) > 0 {
			a.sendLocalPathsToTarget(targetPeer.ID, targetPeer.Alias, localPaths, false, false)
		}
		return
	}
	if alias, trusted := a.prefs.GetUntracked().TrustedPeers[targetHex]; trusted {
		if len(localPaths) > 0 {
			var total int64
			for _, p := range localPaths {
				if sz, _, ok := measurePathBytesCapped(p, 0); ok {
					total += sz
				}
			}
			a.enqueueOutboxFiles(targetHex, alias, localPaths, total)
		}
		if len(out) > 0 {
			a.enqueueOutboxOutgoingFiles(targetHex, alias, out, nil, nil)
		}
		return
	}
	a.requireReadyTarget(true)
}

func (a *airApp) dropURIsAndSend(uris []string, asClipboard bool) {
	if len(uris) == 0 {
		return
	}
	if !a.hasReadyTargetUntracked() {
		if a.hasAnyAvailablePeerUntracked() {
			var paths []string
			var pendingOut []airpipe.OutgoingFile
			for _, u := range uris {
				if p, ok := fileURLToPath(u); ok {
					paths = append(paths, p)
				} else if f, err := core.FileFromURL(u); err == nil {
					file := f
					pendingOut = append(pendingOut, airpipe.OutgoingFile{
						Name:      file.Name,
						Size:      file.Size,
						MIME:      file.MIME,
						Clipboard: asClipboard,
						Open:      func() (io.ReadCloser, error) { return file.Open() },
					})
				}
			}
			if len(paths) > 0 {
				a.enqueueIncomingOpenFiles(paths)
			}
			if len(pendingOut) > 0 {
				a.queuePendingForTargetChoice(pendingOut, nil)
			}
			return
		}
		a.requireReadyTarget(true)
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
		if !a.hasReadyTargetFor(false) {
			if dormHex, dormAlias, dormOK := a.resolveDormantTargetUntracked(); dormOK {
				a.enqueueOutboxOutgoingFiles(dormHex, dormAlias, out, nil, nil)
			}
		} else {
			a.sendOutgoingFilesWithMode(out, nil, false, nil)
		}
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
	if !autoSync {
		if _, _, ok := a.requireReadyTargetFor(false, false); !ok {
			if dormHex, dormAlias, dormOK := a.resolveDormantTargetUntracked(); dormOK {
				var totalBytes int64
				for _, p := range paths {
					if sz, _, valid := measurePathBytesCapped(p, 0); valid {
						totalBytes += sz
					}
				}
				a.enqueueOutboxFiles(dormHex, dormAlias, paths, totalBytes)
				return
			}
			a.requireReadyTarget(true)
			return
		}
	}
	a.sendLocalPathsToTarget(airpipe.NodeID{}, "", paths, asClipboard, autoSync)
}

func (a *airApp) sendLocalPathsToTarget(explicitTarget airpipe.NodeID, explicitLabel string, paths []string, opts ...bool) {
	asClipboard := len(opts) > 0 && opts[0]
	autoSync := len(opts) > 1 && opts[1]
	a.sendLocalPathsToTargetWithDone(explicitTarget, explicitLabel, paths, asClipboard, autoSync, nil)
}

func (a *airApp) sendLocalPathsToTargetWithDone(explicitTarget airpipe.NodeID, explicitLabel string, paths []string, asClipboard, autoSync bool, onDone func()) {
	if len(paths) == 0 {
		if onDone != nil {
			onDone()
		}
		return
	}
	go func() {
		if asClipboard {
			if b := a.currentBus(); b != nil && b.ShouldSuppressClipFiles(paths, autoSync) {
				if onDone != nil {
					a.cx.Post(onDone)
				}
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
				root := filepath.Base(filepath.Clean(p))
				_ = filepath.WalkDir(p, func(cur string, d fs.DirEntry, err error) error {
					if err != nil || d == nil {
						return nil
					}
					skip, skipDir := shouldSkipWalkEntry(p, cur, d)
					if skipDir {
						return filepath.SkipDir
					}
					if skip || d.IsDir() {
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
						Name:      slashName,
						Size:      info.Size(),
						ModUnix:   info.ModTime().Unix(),
						MIME:      airpipe.GuessMIME(slashName),
						Clipboard: asClipboard,
						Open:      func() (io.ReadCloser, error) { return os.Open(fp) },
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
		a.cx.Post(func() {
			if len(out) == 0 {
				if onDone != nil {
					onDone()
				}
				return
			}
			if !explicitTarget.IsZero() {
				a.sendOutgoingFilesToTarget(explicitTarget, explicitLabel, out, outPaths, onDone)
				return
			}
			a.sendOutgoingFilesWithMode(out, outPaths, autoSync, onDone)
		})
	}()
}

func (a *airApp) handleSharedItems(items []core.SharedItem) {
	var files []airpipe.OutgoingFile
	var filePaths []string
	var shareTemps []string
	var texts []string
	for _, it := range items {
		if it.Path != "" {
			st, err := os.Stat(it.Path)
			if err != nil {
				continue
			}
			if st.Mode().IsRegular() {
				p := it.Path
				name := it.Name
				if name == "" {
					name = filepath.Base(p)
				}
				mime := it.MIME
				if mime == "" {
					mime = airpipe.GuessMIME(name)
				}
				filePaths = append(filePaths, p)
				if strings.Contains(filepath.ToSlash(p), "/nsgo-shares/") {
					shareTemps = append(shareTemps, p)
				}
				files = append(files, airpipe.OutgoingFile{
					Name:    name,
					Size:    st.Size(),
					ModUnix: st.ModTime().Unix(),
					MIME:    mime,
					Open:    func() (io.ReadCloser, error) { return os.Open(p) },
				})
			} else if st.IsDir() {
				root := filepath.Base(filepath.Clean(it.Path))
				_ = filepath.WalkDir(it.Path, func(cur string, d fs.DirEntry, werr error) error {
					if werr != nil || d == nil {
						return nil
					}
					skip, skipDir := shouldSkipWalkEntry(it.Path, cur, d)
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
					rel, rerr := filepath.Rel(it.Path, cur)
					if rerr != nil {
						return nil
					}
					fp := cur
					slashName := root + "/" + filepath.ToSlash(rel)
					filePaths = append(filePaths, fp)
					files = append(files, airpipe.OutgoingFile{
						Name:    slashName,
						Size:    info.Size(),
						ModUnix: info.ModTime().Unix(),
						MIME:    airpipe.GuessMIME(slashName),
						Open:    func() (io.ReadCloser, error) { return os.Open(fp) },
					})
					return nil
				})
			}
			continue
		}
		if s := strings.TrimSpace(it.Text); s != "" {
			texts = append(texts, s)
		}
	}
	if len(files) == 0 && len(texts) == 0 {
		return
	}
	cleanupShares := func() {
		for _, sp := range shareTemps {
			_ = os.Remove(sp)
			_ = os.Remove(filepath.Dir(sp))
		}
	}
	if a.hasReadyTargetUntracked() && a.currentBus() != nil {
		for _, txt := range texts {
			if a.clip.AllowManualSend(canonicalTextDigest(txt), false) {
				a.pushTextNow(txt, true, false)
			}
		}
		if len(files) > 0 {
			if !a.hasReadyTargetFor(false) {
				if dormHex, dormAlias, dormOK := a.resolveDormantTargetUntracked(); dormOK {
					a.enqueueOutboxOutgoingFiles(dormHex, dormAlias, files, filePaths, cleanupShares)
					return
				}
			}
			a.sendOutgoingFilesWithMode(files, filePaths, false, cleanupShares)
		} else {
			cleanupShares()
		}
		return
	}
	for i := range files {
		if i < len(shareTemps) {
			sp := shareTemps[i]
			prevAck := files[i].OnAck
			files[i].OnAck = func() {
				if prevAck != nil {
					prevAck()
				}
				_ = os.Remove(sp)
				_ = os.Remove(filepath.Dir(sp))
			}
		}
	}
	a.pendingMu.Lock()
	a.pendingFiles = append(a.pendingFiles, files...)
	a.pendingTexts = append(a.pendingTexts, texts...)
	totalFiles := len(a.pendingFiles)
	firstFileName := ""
	if totalFiles > 0 {
		firstFileName = a.pendingFiles[0].Name
	}
	firstText := ""
	if len(a.pendingTexts) > 0 {
		firstText = a.pendingTexts[0]
	}
	a.pendingMu.Unlock()

	summary := ""
	switch {
	case totalFiles == 1:
		summary = firstFileName
	case totalFiles > 1:
		summary = locales.ShareSummaryFiles(a.cx, fmt.Sprintf("%d", totalFiles))
	case firstText != "":
		summary = singleLinePreview(firstText, 36)
	}
	a.sharePickerLabel.Set(summary)

	if len(a.trustedPeersUntracked()) > 0 || len(a.sleepingTrustedPeersUntracked()) > 0 {
		a.sharePickerOpen.Set(true)
		return
	}
	// On cold start from a system Share Sheet or right-click menu, allow LAN discovery
	// up to 1.6s to connect before surfacing a no-device warning.
	wait := 1600*time.Millisecond - time.Since(a.startupAt)
	if wait > 150*time.Millisecond {
		a.afterRoot(wait, func() {
			if a.shuttingDown.Load() {
				return
			}
			a.pendingMu.Lock()
			stillPending := len(a.pendingFiles) > 0 || len(a.pendingTexts) > 0
			a.pendingMu.Unlock()
			if !stillPending {
				return
			}
			if a.hasReadyTargetUntracked() && a.currentBus() != nil {
				a.flushPendingShares()
				return
			}
			if len(a.trustedPeersUntracked()) > 0 || len(a.sleepingTrustedPeersUntracked()) > 0 {
				a.sharePickerOpen.Set(true)
				return
			}
			a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.NoTargetPeer(a.cx)})
		})
	} else {
		a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: locales.NoTargetPeer(a.cx)})
	}
}

func (a *airApp) flushPendingShares() {
	if !a.hasReadyTargetUntracked() || a.currentBus() == nil {
		return
	}
	a.pendingMu.Lock()
	queuedFiles := a.pendingFiles
	queuedTexts := a.pendingTexts
	a.pendingFiles = nil
	a.pendingTexts = nil
	a.pendingMu.Unlock()
	a.sharePickerOpen.Set(false)
	for _, txt := range queuedTexts {
		if a.clip.AllowManualSend(canonicalTextDigest(txt), false) {
			a.pushTextNow(txt, true, false)
		}
	}
	if len(queuedFiles) > 0 {
		if !a.hasReadyTargetFor(false) {
			if dormHex, dormAlias, dormOK := a.resolveDormantTargetUntracked(); dormOK {
				a.enqueueOutboxOutgoingFiles(dormHex, dormAlias, queuedFiles, nil, nil)
				return
			}
		}
		a.sendOutgoingFilesWithMode(queuedFiles, nil, false, nil)
	}
}

func (a *airApp) cancelPendingShares() {
	a.pendingMu.Lock()
	a.pendingFiles = nil
	a.pendingTexts = nil
	a.pendingMu.Unlock()
	a.sharePickerOpen.Set(false)
}

type outgoingSourceRef struct {
	Path      string
	URI       string
	ThumbPath string
}

func outgoingRefsFromPaths(paths []string) []outgoingSourceRef {
	if len(paths) == 0 {
		return nil
	}
	refs := make([]outgoingSourceRef, len(paths))
	for i, p := range paths {
		refs[i] = outgoingSourceRef{Path: p}
	}
	return refs
}

func (a *airApp) sendOutgoingFiles(files []airpipe.OutgoingFile) {
	a.sendOutgoingFilesWithMeta(files, nil, false, nil)
}

func (a *airApp) sendOutgoingFilesWithPaths(files []airpipe.OutgoingFile, localPaths []string, onDone func()) {
	a.sendOutgoingFilesWithMeta(files, outgoingRefsFromPaths(localPaths), false, onDone)
}

func (a *airApp) sendOutgoingFilesWithMode(files []airpipe.OutgoingFile, localPaths []string, autoSync bool, onDone func()) {
	a.sendOutgoingFilesWithMeta(files, outgoingRefsFromPaths(localPaths), autoSync, onDone)
}

func (a *airApp) sendOutgoingFilesWithMeta(files []airpipe.OutgoingFile, refs []outgoingSourceRef, autoSync bool, onDone func()) {
	if len(files) == 0 {
		if onDone != nil {
			onDone()
		}
		return
	}
	targetID, targetLabel, ok := a.requireReadyTargetFor(false, autoSync)
	if !ok {
		if !autoSync {
			localPaths := make([]string, 0, len(refs))
			for _, r := range refs {
				if r.Path != "" {
					localPaths = append(localPaths, r.Path)
				}
			}
			if dormHex, dormAlias, dormOK := a.resolveDormantTargetUntracked(); dormOK {
				a.enqueueOutboxOutgoingFiles(dormHex, dormAlias, files, localPaths, onDone)
				return
			}
			a.requireReadyTargetFor(true, false)
		}
		if pr := a.transferring.GetUntracked(); pr != nil && pr.Preparing {
			a.transferring.Set(nil)
		}
		if onDone != nil {
			onDone()
		}
		return
	}
	a.sendOutgoingFilesToTargetWithMeta(targetID, targetLabel, files, refs, onDone)
}

func (a *airApp) sendOutgoingFilesToTarget(targetID airpipe.NodeID, targetLabel string, files []airpipe.OutgoingFile, localPaths []string, onDone func()) {
	a.sendOutgoingFilesToTargetWithMeta(targetID, targetLabel, files, outgoingRefsFromPaths(localPaths), onDone)
}

func (a *airApp) sendOutgoingFilesToTargetWithMeta(targetID airpipe.NodeID, targetLabel string, files []airpipe.OutgoingFile, refs []outgoingSourceRef, onDone func()) {
	if len(files) == 0 {
		if onDone != nil {
			onDone()
		}
		return
	}
	b := a.currentBus()
	if b == nil {
		if pr := a.transferring.GetUntracked(); pr != nil && pr.Preparing {
			a.transferring.Set(nil)
		}
		if onDone != nil {
			onDone()
		}
		return
	}
	a.failedTransfer.Set(nil)
	looseCount := 0
	for i := range files {
		if !files[i].Clipboard && !files[i].Gallery && !strings.Contains(filepath.ToSlash(files[i].Name), "/") {
			looseCount++
		}
	}
	if looseCount >= 2 {
		files = slices.Clone(files)
		bid := "b-" + airpipe.RandomHex(6)
		for i := range files {
			if !files[i].Clipboard && !files[i].Gallery && !strings.Contains(filepath.ToSlash(files[i].Name), "/") {
				files[i].BatchID = bid
				files[i].BatchTotal = looseCount
			}
		}
	}

	filesCopy := slices.Clone(files)
	refsCopy := slices.Clone(refs)
	queueKey := "broadcast"
	if !targetID.IsZero() {
		queueKey = targetID.Hex()
	}

	a.enqueueTransferJobFor(queueKey, func(ctx context.Context) {
		var sendDone atomic.Bool
		showTimer := time.AfterFunc(180*time.Millisecond, func() {
			if sendDone.Load() {
				return
			}
			a.cx.Post(func() {
				if sendDone.Load() || a.transferring.GetUntracked() != nil {
					return
				}
				a.transferring.Set(&activeProgress{
					Name:     filepath.Base(filesCopy[0].Name),
					Percent:  0,
					Index:    1,
					Total:    len(filesCopy),
					Outgoing: true,
					Queued:   a.queuedTransferCount(),
				})
			})
		})
		err := b.SendFiles(ctx, targetID, filesCopy, nil)
		sendDone.Store(true)
		showTimer.Stop()
		a.cx.Post(func() {
			a.transferring.Set(nil)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					if onDone != nil {
						onDone()
					}
					return
				}
				retryFiles := slices.Clone(filesCopy)
				retryRefs := slices.Clone(refsCopy)
				retryCleanup := onDone
				a.showSendFailureFor(filepath.Base(filesCopy[0].Name), err, func() {
					a.sendOutgoingFilesToTargetWithMeta(targetID, targetLabel, retryFiles, retryRefs, retryCleanup)
				})
				return
			}
			defer func() {
				if onDone != nil {
					onDone()
				}
			}()
			now := time.Now().Unix()
			if len(filesCopy) == 1 {
				f := filesCopy[0]
				var ref outgoingSourceRef
				if len(refsCopy) > 0 {
					ref = refsCopy[0]
				}
				kind := "file"
				if isImagePath(f.Name) {
					kind = "image"
				} else if isVideoPath(f.Name) {
					kind = "video"
				}
				thumb := ""
				if kind == "image" {
					if hasLocalFile(ref.ThumbPath) {
						thumb = ref.ThumbPath
					} else if ref.Path != "" {
						thumb = generateImageThumbnail(a.thumbCacheDir(), ref.Path, nil)
					}
				}
				a.prependFeed(feedItem{
					ID:        airpipe.RandomHex(6),
					Kind:      kind,
					Direction: "out",
					PeerAlias: targetLabel,
					Title:     filepath.Base(f.Name),
					Path:      ref.Path,
					URI:       ref.URI,
					ThumbPath: thumb,
					Size:      f.Size,
					At:        now,
				})
				a.haptic(core.HapticSuccess)
				a.notifyDesktopPortalSent(targetLabel)
				return
			}
			var totalBytes int64
			for _, f := range filesCopy {
				totalBytes += f.Size
			}
			children := make([]feedChild, 0, min(len(filesCopy), 60))
			var validPaths []string
			var imagePathsForThumbs []string
			firstThumb := ""
			for i := len(filesCopy) - 1; i >= 0; i-- {
				f := filesCopy[i]
				var ref outgoingSourceRef
				if i < len(refsCopy) {
					ref = refsCopy[i]
				}
				if ref.Path != "" {
					validPaths = append(validPaths, ref.Path)
				}
				kind := "file"
				if isImagePath(f.Name) {
					kind = "image"
				} else if isVideoPath(f.Name) {
					kind = "video"
				}
				thumb := ""
				if kind == "image" {
					if hasLocalFile(ref.ThumbPath) {
						thumb = ref.ThumbPath
						if firstThumb == "" {
							firstThumb = thumb
						}
					} else if ref.Path != "" {
						if len(imagePathsForThumbs) < 4 {
							imagePathsForThumbs = append(imagePathsForThumbs, ref.Path)
						}
						if firstThumb == "" {
							thumb = generateImageThumbnail(a.thumbCacheDir(), ref.Path, nil)
							if thumb != "" {
								firstThumb = thumb
							}
						}
					}
				}
				if len(children) < 60 {
					children = append(children, feedChild{
						Title:     filepath.Base(f.Name),
						Path:      ref.Path,
						URI:       ref.URI,
						ThumbPath: thumb,
						Kind:      kind,
						Size:      f.Size,
					})
				}
			}
			latest := filesCopy[len(filesCopy)-1]
			latestName := filepath.Base(latest.Name)
			batchKind := "file"
			if isImagePath(latestName) {
				batchKind = "image"
			} else if isVideoPath(latestName) {
				batchKind = "video"
			}
			batchDir := commonParentDir(validPaths)
			outFeedID := airpipe.RandomHex(6)
			a.prependFeed(feedItem{
				ID:            outFeedID,
				Kind:          batchKind,
				Direction:     "out",
				PeerAlias:     targetLabel,
				Title:         locales.BatchFilesTitle(a.cx, latestName, fmt.Sprintf("%d", len(filesCopy))),
				Path:          batchDir,
				ThumbPath:     firstThumb,
				Size:          totalBytes,
				At:            now,
				BatchCount:    len(filesCopy),
				BatchDir:      batchDir,
				BatchChildren: children,
			})
			if len(imagePathsForThumbs) > 1 {
				a.attachBatchThumbnailsAsync(outFeedID, imagePathsForThumbs, nil)
			}
			a.haptic(core.HapticSuccess)
			a.notifyDesktopPortalSent(targetLabel)
		})
	})
}

func (a *airApp) cancelTransfer() {
	cancels := a.cancelAllTransferQueues()
	for _, cancel := range cancels {
		if cancel != nil {
			cancel()
		}
	}
	if b := a.currentBus(); b != nil {
		b.AbortAllInboundStreams()
	}
	a.transferring.Set(nil)
	a.haptic(core.HapticWarning)
	a.toaster.Show(ui.ToastContent{Type: ui.ToastInfo, Title: locales.TransferCanceledToast(a.cx)})
}

func (a *airApp) copyFeedItem(item feedItem) {
	if item.Kind == "text" {
		a.writeLocalClipboardText(item.Text, nil)
		a.haptic(core.HapticSuccess)
		a.flashCopiedFeed(item.ID)
		if !isMobileSurface(a.cx) {
			a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.CopiedToast(a.cx)})
		}
		return
	}
	if isImageFeedItem(item) {
		srcPath := item.Path
		if !hasLocalFile(srcPath) && hasLocalFile(item.ThumbPath) {
			srcPath = item.ThumbPath
		}
		if hasLocalFile(srcPath) {
			if raw, err := os.ReadFile(srcPath); err == nil && len(raw) > 0 {
				a.writeLocalClipboardImage(raw)
				a.haptic(core.HapticSuccess)
				a.flashCopiedFeed(item.ID)
				if !isMobileSurface(a.cx) {
					a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.CopiedImageToast(a.cx)})
				}
				return
			}
		}
		if item.AssetID != "" && a.cx.Env().OS() == core.OSIOS {
			go func() {
				exported := exportRecentPhotoByID(item.AssetID, a.tempDir)
				if len(exported) == 0 {
					return
				}
				defer func() {
					for _, ex := range exported {
						if ex.Cleanup != nil {
							ex.Cleanup()
						}
					}
				}()
				raw, err := os.ReadFile(exported[0].Path)
				if err != nil || len(raw) == 0 {
					return
				}
				a.cx.Post(func() {
					a.writeLocalClipboardImage(raw)
					a.haptic(core.HapticSuccess)
					a.flashCopiedFeed(item.ID)
				})
			}()
			return
		}
	}
	if !hasLocalFile(item.Path) || !desktop.IsAvailable(a.cx) {
		return
	}
	a.writeLocalClipboardFiles([]string{item.Path}, func(err error) {
		if err != nil {
			a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.ErrFailed(a.cx)})
			return
		}
		a.haptic(core.HapticSuccess)
		a.flashCopiedFeed(item.ID)
		a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.CopiedFileToast(a.cx)})
	})
}

func (a *airApp) saveFeedImageToPhotos(item feedItem) {
	srcPath := item.Path
	if srcPath == "" && !isVideoFeedItem(item) {
		srcPath = item.ThumbPath
	}
	if srcPath == "" {
		return
	}
	pairedVid := findPairedLivePhotoVideo(srcPath)
	isIOS := a.cx.Env().OS() == core.OSIOS
	saveMediaToLibrary(a.cx, srcPath, pairedVid, item.Title, airpipe.GuessMIME(srcPath), item.At, func(savedRef string, err error) {
		a.cx.Post(func() {
			if err != nil {
				a.haptic(core.HapticError)
				a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.ErrFailed(a.cx)})
				return
			}
			if savedRef != "" {
				a.markRecentReceivedMedia(savedRef)
				if isIOS {
					a.updateFeedMediaRef(item.ID, srcPath, "", savedRef)
				} else {
					a.updateFeedMediaRef(item.ID, srcPath, savedRef, "")
				}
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
	if item.BatchCount > 1 && len(item.BatchChildren) > 0 {
		var shared []core.SharedFile
		for _, ch := range item.BatchChildren {
			if hasLocalFile(ch.Path) {
				shared = append(shared, core.SharedFile{Path: ch.Path, Name: ch.Title, MIME: airpipe.GuessMIME(ch.Path)})
			} else if ch.URI != "" {
				shared = append(shared, core.SharedFile{URI: ch.URI, Name: ch.Title, MIME: airpipe.GuessMIME(ch.Title)})
			}
		}
		if len(shared) > 0 {
			a.cx.Share(core.ShareOptions{Files: shared}, nil)
			return
		}
	}
	if item.Path != "" {
		if st, err := os.Stat(item.Path); err == nil && st.IsDir() {
			if a.cx.Env().OS() == core.OSIOS {
				dirPath := item.Path
				go func() {
					zipPath, zerr := packIOSFolderOnDemand(dirPath, a.tempDir)
					if zerr != nil || zipPath == "" {
						return
					}
					a.cx.Post(func() {
						a.cx.Share(core.ShareOptions{
							Files: []core.SharedFile{{Path: zipPath, Name: filepath.Base(zipPath), MIME: "application/zip"}},
						}, func(bool, error) {
							_ = os.Remove(zipPath)
						})
					})
				}()
				return
			}
		}
	}
	if hasLocalFile(item.Path) {
		a.cx.Share(core.ShareOptions{
			Files: []core.SharedFile{{Path: item.Path, Name: item.Title, MIME: airpipe.GuessMIME(item.Path)}},
		}, nil)
		return
	}
	if item.URI != "" {
		a.cx.Share(core.ShareOptions{
			Files: []core.SharedFile{{URI: item.URI, Name: item.Title, MIME: airpipe.GuessMIME(item.Title)}},
		}, nil)
		return
	}
	if item.AssetID != "" && a.cx.Env().OS() == core.OSIOS {
		assetID := item.AssetID
		go func() {
			exported := exportRecentPhotoByID(assetID, a.tempDir)
			if len(exported) == 0 {
				return
			}
			sf := core.SharedFile{Path: exported[0].Path, Name: exported[0].Name, MIME: exported[0].MIME}
			a.cx.Post(func() {
				a.cx.Share(core.ShareOptions{Files: []core.SharedFile{sf}}, func(bool, error) {
					for _, ex := range exported {
						if ex.Cleanup != nil {
							ex.Cleanup()
						}
					}
				})
			})
		}()
		return
	}
	if hasLocalFile(item.ThumbPath) {
		a.cx.Share(core.ShareOptions{
			Files: []core.SharedFile{{Path: item.ThumbPath, Name: item.Title, MIME: "image/jpeg"}},
		}, nil)
	}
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

func (a *airApp) showSendFailure(err error, retry func()) {
	a.showSendFailureFor("", err, retry)
}

func (a *airApp) showSendFailureFor(title string, err error, retry func()) {
	a.haptic(core.HapticError)
	reason := a.friendlySendError(err)
	a.failedTransfer.Set(&failedTransferState{
		Title:  title,
		Reason: reason,
		Retry: func() {
			a.failedTransfer.Set(nil)
			if retry != nil {
				retry()
			}
		},
	})
	if retry == nil {
		a.toaster.Show(ui.ToastContent{
			ID:       "send-error",
			Type:     ui.ToastError,
			Title:    reason,
			Duration: 6 * time.Second,
		})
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
	case strings.Contains(msg, "declined"):
		return locales.ErrPeerDeclined(a.cx)
	case strings.Contains(msg, "peer not trusted"), strings.Contains(msg, "only accepting trusted"):
		return locales.ErrPeerUntrusted(a.cx)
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

func storeClipboardImageAt(png []byte, saveToDownloads bool, recvDir, clipDir string) string {
	if saveToDownloads && recvDir != "" {
		if dst, _, err := airpipe.PlanDestination(recvDir, "clipboard-"+time.Now().Format("150405")+".png"); err == nil {
			if os.WriteFile(dst, png, 0o644) == nil {
				return dst
			}
		}
	}
	return cacheBytesAt(clipDir, "clipboard-"+time.Now().Format("150405")+".png", png)
}

func cacheBytesAt(dir, name string, data []byte) string {
	if dir == "" {
		return ""
	}
	dst := filepath.Join(dir, fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(name)))
	if os.WriteFile(dst, data, 0o644) != nil {
		return ""
	}
	pruneDirByModTime(dir, 20)
	return dst
}

func (a *airApp) storeClipboardImage(png []byte) string {
	return storeClipboardImageAt(png, a.prefs.GetUntracked().SaveClipImageToDownloads, a.receiveDir(), a.clipCacheDir())
}

func (a *airApp) cacheClipboardImage(png []byte) string {
	return a.cacheBytes("clipboard-"+time.Now().Format("150405")+".png", png)
}

func (a *airApp) cacheBytes(name string, data []byte) string {
	return cacheBytesAt(a.clipCacheDir(), name, data)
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
	a.cx.OpenFile(core.SharedFile{Path: dir}, nil)
}

func (a *airApp) chooseReceiveFolder() {
	opts := core.PickDirectoriesOptions{Limit: 1}
	if a.cx.Env().OS() == core.OSAndroid {
		opts.Persist, opts.Write = true, true
	}
	a.withDesktopPickerGuard(func(done func()) {
		a.cx.PickDirectories(opts, func(dirs []core.Directory, err error) {
			defer done()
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
	a.mirrorReceivedFilesToAndroidSAFWithFeed("", rfs)
}

func (a *airApp) mirrorReceivedFilesToAndroidSAFWithFeed(feedID string, rfs []airpipe.ReceivedFile) {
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
		a.safMirrorMu.Lock()
		defer a.safMirrorMu.Unlock()
		buf := make([]byte, 256<<10)
		type migratedItem struct {
			origPath string
			safURI   string
		}
		var migrated []migratedItem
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
			// Create targetRel directly (instead of .part) so Android DocumentsProvider
			// assigns the real MIME type from targetRel's extension rather than application/octet-stream.
			out, err := folder.Create(targetRel)
			if err != nil {
				_ = in.Close()
				continue
			}
			_, cerr := io.CopyBuffer(out, in, buf)
			_ = in.Close()
			werr := out.Close()
			if cerr != nil || werr != nil {
				_ = folder.Remove(targetRel)
				continue
			}
			safURI, _ := folder.MediaURI(targetRel)
			migrated = append(migrated, migratedItem{origPath: rf.Path, safURI: safURI})
		}
		if len(migrated) > 0 {
			a.cx.Post(func() {
				var toReclaim []string
				for _, m := range migrated {
					if m.safURI != "" {
						a.updateFeedMediaRef(feedID, m.origPath, m.safURI, "")
					}
					if reclaimBase != "" {
						toReclaim = append(toReclaim, m.origPath)
					}
				}
				if len(toReclaim) > 0 {
					a.reclaimMigratedSandboxFiles(reclaimBase, toReclaim...)
				}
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
	dragOver := core.NewSignal(cx, false)
	colors := ui.ColorsOf(cx)
	return core.View{
		TestID:          "tray-icon-drop",
		OnFileDragEnter: func() { dragOver.Set(true) },
		OnFileDragLeave: func() { dragOver.Set(false) },
		OnFileDrop: func(uris []string) {
			dragOver.Set(false)
			a.dropURIsAndSend(uris, false)
		},
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Gap:            4,
			CornerRadius:   6,
			Padding:        core.Symmetric(2, 4),
		},
		StyleFunc: func() core.Style {
			if dragOver.Get() {
				return core.Style{Background: colors.Accent().Faded(0.28)}
			}
			return core.Style{}
		},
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
				if dragOver.Get() {
					dotColor = colors.Accent()
				} else if len(a.trustedPeersTracked()) > 0 {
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
	if unescaped, uerr := url.PathUnescape(p); uerr == nil && unescaped != "" {
		p = unescaped
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		// Preserve Windows UNC network paths (file://server/share/doc.pdf -> \\server\share\doc.pdf).
		return filepath.FromSlash("//" + u.Host + "/" + strings.TrimPrefix(p, "/")), true
	}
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
