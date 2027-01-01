package main

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
	"work.onecat.airsend/locales"
)

// surfaceProfile models genuine OS-specific filesystem, photo library, clipboard,
// and background lifecycle mechanics so each platform renders only controls that
// correspond to real native capabilities.
type surfaceProfile struct {
	OS        core.OS
	IsDesktop bool
	IsMobile  bool
	IsIOS     bool
	IsAndroid bool

	// Filesystem & media library mechanics
	DirectFilesystem           bool
	CanOpenReceiveFolder       bool
	CanChooseReceiveFolder     bool
	UsesSAFFolder              bool
	CanRevealInFileManager     bool
	CanDragFiles               bool
	AutoBatchSubdirThreshold   int
	AutoPacksIncomingFolderZip bool
	AutoSavesGalleryMedia      bool
	UsesSystemShareSheet       bool

	// Clipboard mechanics
	SupportsAutoClipboardSync        bool
	SupportsTimedClipboardPause      bool
	SupportsSaveClipImageToDownloads bool
	SupportsOneTapPasteTile          bool
	SupportsProcessTextDeepLink      bool

	// System integration & power mechanics
	SupportsDesktopContextMenu     bool
	SupportsLaunchAtLogin          bool
	SupportsAndroidResidentService bool
	SupportsAgentKit               bool
	SupportsLowPowerLifecycle      bool
}

func surfaceProfileFor(osKind core.OS, desktopAvail, mobileAvail bool) surfaceProfile {
	isDesktop := desktopAvail && !mobileAvail
	isMobile := mobileAvail || (!isDesktop && (osKind == core.OSIOS || osKind == core.OSAndroid))
	isAndroid := !isDesktop && osKind == core.OSAndroid
	isIOS := !isDesktop && (osKind == core.OSIOS || (isMobile && !isAndroid))

	batchThreshold := 0
	if isDesktop {
		batchThreshold = defaultDesktopBatchSubdirThreshold
	}

	return surfaceProfile{
		OS:        osKind,
		IsDesktop: isDesktop,
		IsMobile:  isMobile,
		IsIOS:     isIOS,
		IsAndroid: isAndroid,

		DirectFilesystem:           isDesktop,
		CanOpenReceiveFolder:       isDesktop,
		CanChooseReceiveFolder:     isDesktop || isAndroid,
		UsesSAFFolder:              isAndroid,
		CanRevealInFileManager:     isDesktop,
		CanDragFiles:               isDesktop,
		AutoBatchSubdirThreshold:   batchThreshold,
		AutoPacksIncomingFolderZip: isIOS,
		AutoSavesGalleryMedia:      isMobile,
		UsesSystemShareSheet:       isMobile,

		SupportsAutoClipboardSync:        isDesktop,
		SupportsTimedClipboardPause:      isDesktop,
		SupportsSaveClipImageToDownloads: isDesktop,
		SupportsOneTapPasteTile:          isMobile,
		SupportsProcessTextDeepLink:      isAndroid,

		SupportsDesktopContextMenu:     isDesktop && (osKind == core.OSMacOS || osKind == core.OSWindows || osKind == core.OSLinux),
		SupportsLaunchAtLogin:          isDesktop,
		SupportsAndroidResidentService: isAndroid,
		SupportsAgentKit:               isDesktop,
		SupportsLowPowerLifecycle:      isMobile,
	}
}

func pasteShortcutLabel(cx *core.Scope) string {
	if cx.Env().OS() == core.OSMacOS {
		return "⌘V"
	}
	return "Ctrl+V"
}

func panelHotKeyChord(osKind core.OS) string {
	if osKind == core.OSMacOS {
		return "alt+space"
	}
	return "alt+shift+a"
}

func launchAtLoginSettingLabel(cx *core.Scope) string {
	if cx.Env().OS() == core.OSMacOS {
		return locales.LaunchAtLoginLabel(cx)
	}
	return locales.RunAtStartupLabel(cx)
}

func minTouchTargetPoints(cx *core.Scope) core.Points {
	if cx.Env().OS() == core.OSAndroid {
		return 48
	}
	return 44
}

func surfaceProfileOf(cx *core.Scope) surfaceProfile {
	osKind := cx.Env().OS()
	if isForcedTouch(cx) && osKind != core.OSAndroid {
		osKind = core.OSIOS
	}
	return surfaceProfileFor(osKind, isDesktopSurface(cx), isMobileSurface(cx))
}

// pairCapabilities captures transport tier and cross-OS media semantics for an
// active (localOS, peer) tunnel.
type pairCapabilities struct {
	LocalOS                 core.OS
	PeerPlatform            string
	LinkKind                string
	TierColor               core.Color
	IsHighSpeedDirect       bool
	PreservesLivePhoto      bool
	CrossOSLiveMotionBridge bool
	PeerAutoSavesToGallery  bool
	PeerPacksFolderZip      bool
	PeerDirectFilesystem    bool
}

func normalizePeerPlatform(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case s == "macos" || s == "darwin" || strings.HasPrefix(s, "mac"):
		return "macos"
	case s == "ios" || s == "ipados" || strings.HasPrefix(s, "iphone") || strings.HasPrefix(s, "ipad"):
		return "ios"
	case s == "android":
		return "android"
	case s == "windows" || strings.HasPrefix(s, "win"):
		return "windows"
	case s == "linux":
		return "linux"
	default:
		return s
	}
}

func normalizeLocalOSName(osKind core.OS) string {
	switch osKind {
	case core.OSMacOS:
		return "macos"
	case core.OSIOS:
		return "ios"
	case core.OSAndroid:
		return "android"
	case core.OSWindows:
		return "windows"
	case core.OSLinux:
		return "linux"
	default:
		return "other"
	}
}

func pairCapabilitiesFor(localOS core.OS, peer airpipe.PeerInfo) pairCapabilities {
	localName := normalizeLocalOSName(localOS)
	peerPlat := normalizePeerPlatform(peer.Platform)
	linkKind := airpipe.PeerLinkKind(peer)
	tierColor := peerTierColorFor(linkKind, peer.RTT)

	crossMotion := (localName == "ios" && peerPlat == "android") || (localName == "android" && peerPlat == "ios")
	preservesLive := crossMotion ||
		(localName == "ios" && (peerPlat == "macos" || peerPlat == "ios")) ||
		(peerPlat == "ios" && (localName == "macos" || localName == "ios")) ||
		(localName == "android" && peerPlat == "android")

	return pairCapabilities{
		LocalOS:                 localOS,
		PeerPlatform:            peerPlat,
		LinkKind:                linkKind,
		TierColor:               tierColor,
		IsHighSpeedDirect:       linkKind == airpipe.LinkUSB || linkKind == airpipe.LinkDirect,
		PreservesLivePhoto:      preservesLive,
		CrossOSLiveMotionBridge: crossMotion,
		PeerAutoSavesToGallery:  peerPlat == "ios" || peerPlat == "android",
		PeerPacksFolderZip:      peerPlat == "ios",
		PeerDirectFilesystem:    peerPlat == "macos" || peerPlat == "windows" || peerPlat == "linux",
	}
}

func peerTierColorFor(linkKind string, rtt time.Duration) core.Color {
	switch linkKind {
	case airpipe.LinkUSB:
		return core.RGB(0x0d9488) // wired USB ADB loopback tunnel
	case airpipe.LinkDirect:
		return core.RGB(0x28cd41) // Apple AWDL / LLW peer-to-peer Wi-Fi
	case airpipe.LinkOverlay:
		return core.RGB(0xff9f0a) // Tailscale / WireGuard / CGNAT mesh
	default:
		if rtt >= 75*time.Millisecond {
			return core.RGB(0xff9f0a)
		}
		return core.RGB(0x0a84ff) // standard LAN Wi-Fi / Hotspot / Ethernet
	}
}

func peerLinkTierColor(p airpipe.PeerInfo) core.Color {
	return peerTierColorFor(airpipe.PeerLinkKind(p), p.RTT)
}

func pairLinkBadgeLabel(cx *core.Scope, linkKind string) string {
	switch linkKind {
	case airpipe.LinkUSB:
		return locales.LinkBadgeUSB(cx)
	case airpipe.LinkDirect:
		return locales.LinkBadgeDirect(cx)
	case airpipe.LinkOverlay:
		return locales.LinkBadgeOverlay(cx)
	default:
		return ""
	}
}

func tactileTransition(cx *core.Scope) core.Transition {
	if ui.ReduceMotion(cx) {
		return core.Transition{}
	}
	return core.Transition{
		Duration: 130 * time.Millisecond,
		Easing:   core.EaseOut,
	}
}

func expressiveTransition(cx *core.Scope) core.Transition {
	if ui.ReduceMotion(cx) {
		return core.Transition{}
	}
	return core.Transition{
		Duration: 240 * time.Millisecond,
		Easing:   core.EaseOut,
	}
}

func tactilePressTransform(cx *core.Scope) core.Transform {
	if ui.ReduceMotion(cx) {
		return core.Transform{}
	}
	return core.Transform{Scale: 0.96}
}

const (
	composerHeroShellMatchID      = "composer-hero-shell"
	mobileDockShellMatchID        = "mobile-dock-shell"
	pasteSendHeroMatchID          = "paste-send-pill"
	feedSearchHeroMatchID         = "feed-search-shell"
	settingsAliasHeroMatchID      = "settings-alias-hero"
	settingsManualAddrHeroMatchID = "settings-manual-addr-hero"
	desktopPortalIslandMatchID    = "desktop-portal-island"
)

func peerIndicatorFollowTransition(cx *core.Scope) *core.LayoutTransition {
	if cx == nil || ui.ReduceMotion(cx) {
		return nil
	}
	prof := surfaceProfileOf(cx)
	return composerHeroAnimationForOS(prof.OS, true).Update
}

// composerHeroAnimationForOS returns platform-native Shared Element / Hero container
// transition physics tailored to each OS's motion language:
//   - iOS: UIKit interactive fluid spring (underdamped UISpringTimingParameters)
//   - Android: Material 3 Expressive spatial spring on expand, critically damped collapse
//   - macOS: AppKit crisp desktop popover spring
//   - Windows: WinUI 3 / Fluent 2 DirectManipulation overdamped point-to-point deceleration
//   - Linux: Libadwaita / GTK4 ease-out / ease-in-out transition
func composerHeroAnimationForOS(osKind core.OS, opening bool) core.LayoutAnimation {
	// Delete is intentionally nil across all 5 OSes for in-place container Hero morphs:
	// the matched Hero shell itself morphs via ItemMatch (Update), while retaining non-matched
	// departing sibling pills as Delete ghosts draws translucent pill overlays directly on top
	// of the expanding input card on Windows (p.leaving at >= 1), Linux (dying GTK siblings),
	// and Android (ViewGroupOverlay), or double-text ghosts on macOS and iOS.
	// Create.Delay is 0 across all 5 OSes so returning action pills never leave a blank frame.
	switch osKind {
	case core.OSIOS:
		if opening {
			return core.LayoutAnimation{
				Update: &core.LayoutTransition{Curve: core.LayoutSpring, Response: 300 * time.Millisecond, DampingRatio: 0.84},
				Create: &core.LayoutTransition{Curve: core.LayoutEaseOut, Property: core.LayoutOpacity, Duration: 190 * time.Millisecond},
			}
		}
		return core.LayoutAnimation{
			Update: &core.LayoutTransition{Curve: core.LayoutSpring, Response: 260 * time.Millisecond, DampingRatio: 0.88},
			Create: &core.LayoutTransition{Curve: core.LayoutEaseOut, Property: core.LayoutOpacity, Duration: 160 * time.Millisecond},
		}

	case core.OSAndroid:
		if opening {
			return core.LayoutAnimation{
				Update: &core.LayoutTransition{Curve: core.LayoutSpring, Response: 275 * time.Millisecond, DampingRatio: 0.86},
				Create: &core.LayoutTransition{Curve: core.LayoutEaseOut, Property: core.LayoutOpacity, Duration: 185 * time.Millisecond},
			}
		}
		return core.LayoutAnimation{
			Update: &core.LayoutTransition{Curve: core.LayoutSpring, Response: 225 * time.Millisecond, DampingRatio: 1.0},
			Create: &core.LayoutTransition{Curve: core.LayoutEaseOut, Property: core.LayoutOpacity, Duration: 155 * time.Millisecond},
		}

	case core.OSMacOS:
		if opening {
			return core.LayoutAnimation{
				Update: &core.LayoutTransition{Curve: core.LayoutSpring, Response: 235 * time.Millisecond, DampingRatio: 0.88},
				Create: &core.LayoutTransition{Curve: core.LayoutEaseOut, Property: core.LayoutOpacity, Duration: 150 * time.Millisecond},
			}
		}
		return core.LayoutAnimation{
			Update: &core.LayoutTransition{Curve: core.LayoutSpring, Response: 205 * time.Millisecond, DampingRatio: 0.92},
			Create: &core.LayoutTransition{Curve: core.LayoutEaseOut, Property: core.LayoutOpacity, Duration: 145 * time.Millisecond},
		}

	case core.OSWindows:
		if opening {
			return core.LayoutAnimation{
				Update: &core.LayoutTransition{Curve: core.LayoutSpring, Response: 200 * time.Millisecond, DampingRatio: 1.08},
				Create: &core.LayoutTransition{Curve: core.LayoutEaseOut, Property: core.LayoutOpacity, Duration: 150 * time.Millisecond},
			}
		}
		return core.LayoutAnimation{
			Update: &core.LayoutTransition{Curve: core.LayoutSpring, Response: 175 * time.Millisecond, DampingRatio: 1.12},
			Create: &core.LayoutTransition{Curve: core.LayoutEaseOut, Property: core.LayoutOpacity, Duration: 140 * time.Millisecond},
		}

	default: // core.OSLinux and other desktop targets
		if opening {
			return core.LayoutAnimation{
				Update: &core.LayoutTransition{Curve: core.LayoutEaseOut, Duration: 210 * time.Millisecond},
				Create: &core.LayoutTransition{Curve: core.LayoutEaseOut, Property: core.LayoutOpacity, Duration: 145 * time.Millisecond},
			}
		}
		return core.LayoutAnimation{
			Update: &core.LayoutTransition{Curve: core.LayoutEaseInEaseOut, Duration: 180 * time.Millisecond},
			Create: &core.LayoutTransition{Curve: core.LayoutEaseOut, Property: core.LayoutOpacity, Duration: 135 * time.Millisecond},
		}
	}
}

type feedCellRowType struct {
	kind  feedRowKind
	epoch uint64
}

type liveFeedCellHandle struct {
	cellCx *core.Scope
	epoch  uint64
	itemID func() string
}

type feedCellAnimTracker struct {
	mu      sync.Mutex
	epoch   uint64
	pinned  map[string]uint64
	handles []*liveFeedCellHandle
}

var feedAnimTrackers sync.Map // map[*core.Scope]*feedCellAnimTracker

func feedTrackerOf(rootCx *core.Scope, create bool) *feedCellAnimTracker {
	if rootCx == nil {
		return nil
	}
	if v, ok := feedAnimTrackers.Load(rootCx); ok {
		return v.(*feedCellAnimTracker)
	}
	if !create {
		return nil
	}
	fresh := &feedCellAnimTracker{}
	actual, loaded := feedAnimTrackers.LoadOrStore(rootCx, fresh)
	if !loaded {
		rootCx.Cleanup(func() {
			feedAnimTrackers.Delete(rootCx)
		})
	}
	return actual.(*feedCellAnimTracker)
}

// prepareFeedForLayoutAnimation pins currently visible (non-spare) core.List cells to their
// birth epoch and advances the generation for newly exposed rows before cx.AnimateLayout runs,
// preventing recycled ln.free cells from animating across visible rows from stale coordinates.
func prepareFeedForLayoutAnimation(rootCx *core.Scope) {
	tr := feedTrackerOf(rootCx, false)
	if tr == nil {
		return
	}
	tr.mu.Lock()
	handles := slices.Clone(tr.handles)
	tr.mu.Unlock()

	pinned := make(map[string]uint64, len(handles))
	for _, h := range handles {
		if h.cellCx == nil || core.Untracked(rootCx, h.cellCx.Spare) {
			continue
		}
		if id := h.itemID(); id != "" {
			pinned[id] = h.epoch
		}
	}

	tr.mu.Lock()
	tr.epoch++
	tr.pinned = pinned
	tr.mu.Unlock()
}

func registerLiveFeedCell(rootCx, cellCx *core.Scope, epoch uint64, itemIDFn func() string) {
	if rootCx == nil || cellCx == nil {
		return
	}
	tr := feedTrackerOf(rootCx, true)
	h := &liveFeedCellHandle{
		cellCx: cellCx,
		epoch:  epoch,
		itemID: itemIDFn,
	}
	tr.mu.Lock()
	tr.handles = append(tr.handles, h)
	tr.mu.Unlock()
	cellCx.Cleanup(func() {
		tr.mu.Lock()
		tr.handles = slices.DeleteFunc(tr.handles, func(x *liveFeedCellHandle) bool { return x == h })
		tr.mu.Unlock()
	})
}

func resolveFeedCellRowType(rootCx *core.Scope, itemID string, kind feedRowKind) feedCellRowType {
	tr := feedTrackerOf(rootCx, false)
	if tr == nil {
		return feedCellRowType{kind: kind}
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if itemID != "" {
		if ep, ok := tr.pinned[itemID]; ok {
			return feedCellRowType{kind: kind, epoch: ep}
		}
	}
	return feedCellRowType{kind: kind, epoch: tr.epoch}
}

func triggerComposerHeroTransition(cx *core.Scope, opening bool) {
	if cx == nil || ui.ReduceMotion(cx) {
		return
	}
	prepareFeedForLayoutAnimation(cx)
	prof := surfaceProfileOf(cx)
	cx.AnimateLayout(composerHeroAnimationForOS(prof.OS, opening))
}

// renderPeerStatusDot renders a transport-tier status dot, adding a subtle 2.2s
// KeyframesPing pulse ring on online direct/USB links unless ReduceMotion is active.
func renderPeerStatusDot(cx *core.Scope, peer airpipe.PeerInfo, size core.Points) core.Node {
	pair := pairCapabilitiesFor(cx.Env().OS(), peer)
	dotColor := pair.TierColor
	if !pair.IsHighSpeedDirect || ui.ReduceMotion(cx) {
		return core.View{
			Style: core.Style{
				Width:        core.Pt(size),
				Height:       core.Pt(size),
				CornerRadius: 99,
				Background:   dotColor,
				FlexShrink:   core.NoShrink,
			},
		}
	}
	return core.View{
		Style: core.Style{
			Width:          core.Pt(size),
			Height:         core.Pt(size),
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			FlexShrink:     core.NoShrink,
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Position:      core.Absolute,
					Top:           core.Pt(0),
					Left:          core.Pt(0),
					Width:         core.Pt(size),
					Height:        core.Pt(size),
					CornerRadius:  99,
					Background:    dotColor.Faded(0.45),
					PointerEvents: core.PointerEventsNone,
					Animation: core.KeyframeAnimation{
						Keyframes: core.KeyframesPing,
						Duration:  2200 * time.Millisecond,
					},
				},
			},
			core.View{
				Style: core.Style{
					Width:        core.Pt(size),
					Height:       core.Pt(size),
					CornerRadius: 99,
					Background:   dotColor,
				},
			},
		},
	}
}

// renderPeerLinkBadge renders a compact pill tag ONLY for notable non-default
// transport links (USB wired ADB, P2P / 直连 AWDL, Mesh / 异地 overlay).
func renderPeerLinkBadge(cx *core.Scope, peer airpipe.PeerInfo) core.Node {
	pair := pairCapabilitiesFor(cx.Env().OS(), peer)
	if pairLinkBadgeLabel(cx, pair.LinkKind) == "" {
		return nil
	}
	tier := pair.TierColor
	return core.View{
		TestID: "link-badge-" + peer.ID.Hex(),
		Style: core.Style{
			Padding:      core.Symmetric(1, 5),
			CornerRadius: 999,
			Background:   tier.Faded(0.16),
			FlexShrink:   core.NoShrink,
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return pairLinkBadgeLabel(cx, pair.LinkKind) },
				MaxLines:    1,
				Style: core.Style{
					FontSize:   10,
					FontWeight: core.FontWeightSemibold,
					Color:      tier,
				},
			},
		},
	}
}
