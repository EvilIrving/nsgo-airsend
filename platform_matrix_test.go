package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"work.onecat.airsend/internal/airpipe"
)

func TestSurfaceProfilePlatformDifferentiation(t *testing.T) {
	for _, osKind := range []core.OS{core.OSMacOS, core.OSWindows, core.OSLinux} {
		p := surfaceProfileFor(osKind, true, false)
		if !p.IsDesktop || p.IsMobile {
			t.Fatalf("%v: expected desktop profile, got %+v", osKind, p)
		}
		if !p.DirectFilesystem || !p.CanOpenReceiveFolder || !p.CanChooseReceiveFolder || p.UsesSAFFolder {
			t.Fatalf("%v: unexpected filesystem flags: %+v", osKind, p)
		}
		if !p.CanRevealInFileManager || !p.CanDragFiles || p.AutoBatchSubdirThreshold != defaultDesktopBatchSubdirThreshold {
			t.Fatalf("%v: expected reveal, drag, and batch threshold=%d, got %+v", osKind, defaultDesktopBatchSubdirThreshold, p)
		}
		if p.AutoPacksIncomingFolderZip || p.AutoSavesGalleryMedia || p.UsesSystemShareSheet {
			t.Fatalf("%v: mobile media/archive flags leaked onto desktop: %+v", osKind, p)
		}
		if !p.SupportsAutoClipboardSync || !p.SupportsTimedClipboardPause || p.SupportsOneTapPasteTile || p.SupportsProcessTextDeepLink {
			t.Fatalf("%v: unexpected clipboard profile: %+v", osKind, p)
		}
		if p.SupportsLowPowerLifecycle || p.SupportsAndroidResidentService || !p.SupportsLaunchAtLogin || !p.SupportsAgentKit {
			t.Fatalf("%v: unexpected system/lifecycle profile: %+v", osKind, p)
		}
	}

	and := surfaceProfileFor(core.OSAndroid, false, true)
	if !and.IsMobile || !and.IsAndroid || and.IsDesktop || and.IsIOS {
		t.Fatalf("Android surface flags wrong: %+v", and)
	}
	if and.DirectFilesystem || and.CanOpenReceiveFolder || !and.CanChooseReceiveFolder || !and.UsesSAFFolder {
		t.Fatalf("Android must support SAF Choose Folder without desktop Open Downloads: %+v", and)
	}
	if and.AutoPacksIncomingFolderZip || !and.AutoSavesGalleryMedia || !and.UsesSystemShareSheet || and.AutoBatchSubdirThreshold != 0 {
		t.Fatalf("Android media/share profile wrong: %+v", and)
	}
	if and.SupportsAutoClipboardSync || and.SupportsTimedClipboardPause || !and.SupportsOneTapPasteTile || !and.SupportsProcessTextDeepLink {
		t.Fatalf("Android clipboard profile wrong: %+v", and)
	}
	if !and.SupportsAndroidResidentService || !and.SupportsLowPowerLifecycle || and.SupportsLaunchAtLogin || and.SupportsAgentKit {
		t.Fatalf("Android system/lifecycle profile wrong: %+v", and)
	}

	ios := surfaceProfileFor(core.OSIOS, false, true)
	if !ios.IsMobile || !ios.IsIOS || ios.IsDesktop || ios.IsAndroid {
		t.Fatalf("iOS surface flags wrong: %+v", ios)
	}
	if ios.DirectFilesystem || ios.CanOpenReceiveFolder || ios.CanChooseReceiveFolder || ios.UsesSAFFolder {
		t.Fatalf("iOS must never expose raw filesystem folder picker or Open Downloads: %+v", ios)
	}
	if !ios.AutoPacksIncomingFolderZip || !ios.AutoSavesGalleryMedia || !ios.UsesSystemShareSheet || ios.AutoBatchSubdirThreshold != 0 {
		t.Fatalf("iOS Photo Library / zip / Share Sheet profile wrong: %+v", ios)
	}
	if ios.SupportsAutoClipboardSync || ios.SupportsTimedClipboardPause || !ios.SupportsOneTapPasteTile || ios.SupportsProcessTextDeepLink {
		t.Fatalf("iOS clipboard profile wrong: %+v", ios)
	}
	if ios.SupportsAndroidResidentService || !ios.SupportsLowPowerLifecycle || ios.SupportsLaunchAtLogin || ios.SupportsAgentKit {
		t.Fatalf("iOS system/lifecycle profile wrong: %+v", ios)
	}
}

func TestPairCapabilitiesTransportTiersAndCrossOSMedia(t *testing.T) {
	usbPair := pairCapabilitiesFor(core.OSMacOS, airpipe.PeerInfo{
		Alias:    "Pixel 9 Pro",
		Platform: "Android",
		IP:       "127.0.0.1",
		RTT:      1 * time.Millisecond,
	})
	if usbPair.LinkKind != airpipe.LinkUSB || !usbPair.IsHighSpeedDirect || !usbPair.PeerAutoSavesToGallery || usbPair.PeerDirectFilesystem {
		t.Fatalf("unexpected macOS <-> Android USB pair: %+v", usbPair)
	}

	directPair := pairCapabilitiesFor(core.OSMacOS, airpipe.PeerInfo{
		Alias:    "iPhone 17 Pro",
		Platform: "iOS",
		IP:       "fe80::1234%awdl0",
		RTT:      2 * time.Millisecond,
	})
	if directPair.LinkKind != airpipe.LinkDirect || !directPair.IsHighSpeedDirect || !directPair.PreservesLivePhoto || !directPair.PeerPacksFolderZip {
		t.Fatalf("unexpected macOS <-> iOS AWDL pair: %+v", directPair)
	}

	crossMotionPair := pairCapabilitiesFor(core.OSIOS, airpipe.PeerInfo{
		Alias:    "Xiaomi 15",
		Platform: "Android",
		IP:       "192.168.31.42",
		RTT:      5 * time.Millisecond,
	})
	if crossMotionPair.LinkKind != airpipe.LinkLAN || crossMotionPair.IsHighSpeedDirect || !crossMotionPair.PreservesLivePhoto || !crossMotionPair.CrossOSLiveMotionBridge {
		t.Fatalf("unexpected iOS <-> Android LAN pair: %+v", crossMotionPair)
	}

	overlayPair := pairCapabilitiesFor(core.OSWindows, airpipe.PeerInfo{
		Alias:    "Office Mac",
		Platform: "macOS",
		IP:       "100.92.14.8",
		RTT:      38 * time.Millisecond,
	})
	if overlayPair.LinkKind != airpipe.LinkOverlay || overlayPair.IsHighSpeedDirect || overlayPair.PreservesLivePhoto || !overlayPair.PeerDirectFilesystem {
		t.Fatalf("unexpected Windows <-> macOS Tailscale overlay pair: %+v", overlayPair)
	}

	seenColors := map[core.Color]string{}
	for _, tc := range []pairCapabilities{usbPair, directPair, crossMotionPair, overlayPair} {
		if prev, dup := seenColors[tc.TierColor]; dup {
			t.Fatalf("expected distinct tier colors per link kind, %s collided with %s (%v)", tc.LinkKind, prev, tc.TierColor)
		}
		seenColors[tc.TierColor] = tc.LinkKind
	}
}

func TestBrandThemeVermilionSwiftTokens(t *testing.T) {
	th := brandTheme()
	if th.Light.Background != core.RGB(0xfaf8f6) || th.Light.Surface != core.RGB(0xffffff) || th.Light.Text != core.RGB(0x181615) || th.Light.Accent != core.RGB(0xf04414) {
		t.Fatalf("unexpected light brand palette: bg=%v surf=%v text=%v accent=%v", th.Light.Background, th.Light.Surface, th.Light.Text, th.Light.Accent)
	}
	if th.Dark.Background != core.RGB(0x11100f) || th.Dark.Surface != core.RGB(0x1b1918) || th.Dark.Text != core.RGB(0xf5f2ef) || th.Dark.Accent != core.RGB(0xff5a26) {
		t.Fatalf("unexpected dark brand palette: bg=%v surf=%v text=%v accent=%v", th.Dark.Background, th.Dark.Surface, th.Dark.Text, th.Dark.Accent)
	}
	for _, token := range []string{"line", "faint", "track", "raised", "inset", "field", "fieldBorder", "accentFill"} {
		if _, ok := th.Light.Color(token); !ok {
			t.Fatalf("missing light semantic token %q", token)
		}
		if _, ok := th.Dark.Color(token); !ok {
			t.Fatalf("missing dark semantic token %q", token)
		}
	}
}

func TestPlatformDifferentiatedSurfaceUIControlsAndLinkBadges(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless cross-OS UI matrix test")
	}
	t.Setenv("AIRSEND_OFFLINE", "1")

	// 1. iOS: zero raw filesystem folder picker or Open Downloads, no auto-clipboard switch
	var iosInst *airApp
	iosApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		iosInst = newAirApp(cx)
		return iosInst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS}), nsgotest.Size(390, 844))

	iosApp.Press("id:btn-settings")
	iosApp.WaitFor("id:settings-sheet", 2*time.Second)
	if !iosApp.Exists("id:switch-save-gallery") {
		t.Fatal("iOS settings must expose switch-save-gallery")
	}
	for _, forbidden := range []string{"id:btn-open-folder", "id:btn-choose-folder", "id:switch-clip-sync", "id:switch-android-resident", "id:btn-quit-app"} {
		if iosApp.Exists(forbidden) {
			t.Fatalf("iOS settings must not expose %s", forbidden)
		}
	}

	// 2. Android: SAF Choose Folder + Resident service + Gallery save, WITHOUT desktop Open Downloads
	var andInst *airApp
	andApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		andInst = newAirApp(cx)
		return andInst.renderSurface(cx, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(390, 844))

	andApp.Press("id:btn-settings")
	andApp.WaitFor("id:settings-sheet", 2*time.Second)
	for _, required := range []string{"id:switch-save-gallery", "id:switch-android-resident", "id:btn-choose-folder"} {
		if !andApp.Exists(required) {
			t.Fatalf("Android settings missing %s", required)
		}
	}
	for _, forbidden := range []string{"id:btn-open-folder", "id:switch-clip-sync", "id:btn-quit-app"} {
		if andApp.Exists(forbidden) {
			t.Fatalf("Android settings must not expose %s", forbidden)
		}
	}

	// 3. macOS: direct Downloads Open + Choose Folder, AutoClipboard + 15m pause button, and notable link badges (USB / P2P / Mesh vs LAN)
	var macInst *airApp
	macApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		macInst = newAirApp(cx)
		return macInst.renderSurface(cx, false)
	}, nsgotest.Locale("en-US"), nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.Size(430, 540))

	if !macApp.Exists("id:btn-pause-clip-15m") {
		t.Fatal("macOS hero must expose 15m timed clipboard pause button when auto-clipboard is enabled")
	}

	idUSB := airpipe.NodeID{0xaa, 0x01}
	idDirect := airpipe.NodeID{0xbb, 0x02}
	idLAN := airpipe.NodeID{0xcc, 0x03}
	idMesh := airpipe.NodeID{0xdd, 0x04}

	// Single USB peer -> shows compact "USB" badge
	macApp.Post(func() {
		macInst.trustPeer(idUSB.Hex(), "Pixel 9")
		macInst.trustPeer(idDirect.Hex(), "iPhone Air")
		macInst.trustPeer(idLAN.Hex(), "Office PC")
		macInst.trustPeer(idMesh.Hex(), "Remote Mac")
		macInst.onPeersUpdated([]airpipe.PeerInfo{
			{ID: idUSB, Alias: "Pixel 9", Platform: "Android", IP: "127.0.0.1", RTT: time.Millisecond},
		})
	})
	macApp.WaitFor("id:link-badge-"+idUSB.Hex(), 2*time.Second)
	if !macApp.Exists("text:USB") {
		t.Fatal("expected USB link badge rendered on wired Android ADB peer")
	}

	// Single LAN peer -> no redundant badge clutter
	macApp.Post(func() {
		macInst.onPeersUpdated([]airpipe.PeerInfo{
			{ID: idLAN, Alias: "Office PC", Platform: "Windows", IP: "192.168.1.50", RTT: 4 * time.Millisecond},
		})
	})
	macApp.WaitFor("id:peer-"+idLAN.Hex(), 2*time.Second)
	if macApp.Exists("id:link-badge-" + idLAN.Hex()) {
		t.Fatal("standard LAN peer should not render a special transport badge")
	}

	// Direct AWDL + Tailscale Mesh peers -> show P2P and Mesh badges
	macApp.Post(func() {
		macInst.onPeersUpdated([]airpipe.PeerInfo{
			{ID: idDirect, Alias: "iPhone Air", Platform: "iOS", IP: "fe80::99%awdl0", RTT: 2 * time.Millisecond},
			{ID: idMesh, Alias: "Remote Mac", Platform: "macOS", IP: "100.101.20.9", RTT: 32 * time.Millisecond},
		})
	})
	macApp.WaitFor("id:link-badge-"+idDirect.Hex(), 2*time.Second)
	macApp.WaitFor("id:link-badge-"+idMesh.Hex(), 2*time.Second)
	if !macApp.Exists("text:P2P") || !macApp.Exists("text:Mesh") {
		t.Fatal("expected P2P and Mesh badges rendered on AWDL and Tailscale peers")
	}
}
