package main

import (
	"fmt"
	"runtime"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"

	"work.onecat.airsend/locales"
)

func init() {
	if runtime.GOOS == "android" {
		// Register NSGo's DataSync bridge listener before Java sends its initial capability state.
		_ = mobile.DataSyncSupported()
	}
}

func isAndroidRuntime(cx *core.Scope) bool {
	return runtime.GOOS == "android" || cx.Env().OS() == core.OSAndroid
}

type keepAliveManager struct {
	mu           sync.Mutex
	androidSync  *mobile.DataSync
	startingSync bool
	awakeRelease func()
	iosLease     interface {
		Acquire(onExpiring func())
		Release()
	}
}

func newKeepAliveManager() *keepAliveManager {
	return &keepAliveManager{
		iosLease: newPlatformBackgroundLease(),
	}
}

func (a *airApp) setupBackgroundAndPermissions() {
	cx := a.cx

	if cx.Env().CanBackgroundRefresh() {
		_ = core.ScheduleBackgroundRefresh(15 * time.Minute)
	}

	if isAndroidRuntime(cx) {
		_ = mobile.DataSyncSupported()
		a.refreshAndroidBackgroundPermissions()
	}

	// Reactively track OS lifecycle transitions (Active <-> Inactive <-> Background)
	var (
		prevLife   core.Lifecycle
		lifeSeeded bool
	)
	cx.Effect(func() {
		life := cx.Env().Lifecycle()
		if lifeSeeded && life == prevLife {
			return
		}
		wasBackground := lifeSeeded && (prevLife == core.LifecycleBackground || prevLife == core.LifecycleInactive)
		prevLife = life
		lifeSeeded = true

		if surfaceProfileOf(cx).SupportsLowPowerLifecycle {
			if b := a.currentBus(); b != nil {
				b.SetLowPowerMode(life != core.LifecycleActive)
			}
		}

		switch life {
		case core.LifecycleActive:
			a.keepAlive.iosLease.Release()
			a.setAndroidMulticastLock(true)
			if wasBackground {
				a.refreshPermissionStates()
				a.refreshRecentPhotos()
				if b := a.currentBus(); b != nil {
					b.RoamNow()
				}
			}
			a.syncAndroidResidentService()
		case core.LifecycleInactive:
			// Transient UI interruptions (Control Center, Notification Center, permission dialogs,
			// iPad Split View resize) must NEVER suspend active foreground sockets!
		case core.LifecycleBackground:
			if !a.prefs.GetUntracked().KeepRunning {
				a.setAndroidMulticastLock(false)
			}
			if cx.Env().OS() == core.OSIOS {
				a.keepAlive.iosLease.Acquire(func() {
					if b := a.currentBus(); b != nil {
						b.SuspendSessions()
					}
				})
			}
		}
	})

	// Hold screen/CPU wake lock during active large file streams on mobile, release when idle
	cx.Effect(func() {
		tr := a.transferring.Get()
		a.syncTransferWakeLock(tr != nil)
		a.syncAndroidResidentService()
	})

	// Keep Android ongoing foreground service notification synchronized with live tunnel state
	cx.Effect(func() {
		_ = a.peers.Get()
		keep := a.prefs.Get().KeepRunning
		if keep && isAndroidRuntime(cx) {
			a.ensureNotificationPermission()
		}
		a.syncAndroidResidentService()
	})
}

func (a *airApp) refreshPermissionStates() {
	a.cx.PermissionStatus(core.PermissionLocalNetwork, func(s core.PermissionStatus) {
		a.localNetDenied.Set(s == core.PermissionDenied)
	})
	a.cx.NotificationPermission(func(p core.NotificationPermission) {
		a.notifDenied.Set(p == core.NotificationsDenied)
	})
	a.refreshAndroidBackgroundPermissions()
}

func (a *airApp) refreshAndroidBackgroundPermissions() {
	if a.offline || !isAndroidRuntime(a.cx) {
		return
	}
	a.callHostRoot("bg.permissions", map[string]any{"action": "status"}, func(res any, err error) {
		if err != nil {
			return
		}
		m, ok := res.(map[string]any)
		if !ok {
			return
		}
		if ignoring, ok := m["ignoringBatteryOptimizations"].(bool); ok {
			a.batteryOptRestricted.Set(!ignoring)
		}
		if restricted, ok := m["backgroundRestricted"].(bool); ok {
			a.bgRestricted.Set(restricted)
		}
	})
}

func (a *airApp) requestIgnoreBatteryOptimization() {
	if a.offline || !isAndroidRuntime(a.cx) {
		return
	}
	a.haptic(core.HapticSelection)
	a.callHostRoot("bg.permissions", map[string]any{"action": "request_battery"}, func(_ any, _ error) {
		a.refreshAndroidBackgroundPermissions()
	})
}

func (a *airApp) openAndroidBackgroundSettings() {
	if a.offline || !isAndroidRuntime(a.cx) {
		return
	}
	a.haptic(core.HapticSelection)
	a.callHostRoot("bg.permissions", map[string]any{"action": "open_autostart"}, func(_ any, _ error) {
		a.refreshAndroidBackgroundPermissions()
	})
}

func (a *airApp) syncTransferWakeLock(active bool) {
	if !mobile.IsAvailable(a.cx) {
		return
	}
	a.keepAlive.mu.Lock()
	defer a.keepAlive.mu.Unlock()
	if active {
		if a.keepAlive.awakeRelease == nil {
			a.keepAlive.awakeRelease = a.cx.KeepAwake("AirPipe file stream", core.KeepAwakeOptions{Display: true})
		}
		return
	}
	if a.keepAlive.awakeRelease != nil {
		a.keepAlive.awakeRelease()
		a.keepAlive.awakeRelease = nil
	}
}

func (a *airApp) syncAndroidResidentService() {
	if a.offline || !isAndroidRuntime(a.cx) {
		return
	}
	want := a.prefs.GetUntracked().KeepRunning
	if !want {
		a.stopAndroidResidentService()
		return
	}

	note := a.buildAndroidForegroundNote()

	a.keepAlive.mu.Lock()
	cur := a.keepAlive.androidSync
	if cur != nil && cur.Active() {
		a.keepAlive.mu.Unlock()
		go cur.Update(note)
		return
	}
	a.keepAlive.androidSync = nil
	if a.keepAlive.startingSync {
		a.keepAlive.mu.Unlock()
		return
	}
	if core.Untracked(a.cx, a.cx.Env().Lifecycle) != core.LifecycleActive {
		a.keepAlive.mu.Unlock()
		return
	}
	a.keepAlive.startingSync = true
	a.keepAlive.mu.Unlock()

	go func() {
		defer func() {
			a.keepAlive.mu.Lock()
			a.keepAlive.startingSync = false
			a.keepAlive.mu.Unlock()
		}()
		for attempt := 0; attempt < 8; attempt++ {
			if attempt > 0 {
				time.Sleep(time.Duration(attempt*200) * time.Millisecond)
			}
			if !a.prefs.GetUntracked().KeepRunning {
				return
			}
			handle, err := mobile.StartDataSync(mobile.DataSyncOptions{
				Notification: note,
				WakeLock:     true, // Acquires PowerManager.PARTIAL_WAKE_LOCK for screen-off transfers
				OnTimeout: func() {
					a.keepAlive.mu.Lock()
					a.keepAlive.androidSync = nil
					a.keepAlive.mu.Unlock()
				},
			})
			if err == nil && handle != nil && handle.Active() {
				a.keepAlive.mu.Lock()
				if !a.prefs.GetUntracked().KeepRunning {
					a.keepAlive.mu.Unlock()
					handle.Stop()
					return
				}
				a.keepAlive.androidSync = handle
				a.keepAlive.mu.Unlock()
				go func(h *mobile.DataSync) {
					<-h.Ended()
					a.keepAlive.mu.Lock()
					if a.keepAlive.androidSync == h {
						a.keepAlive.androidSync = nil
					}
					a.keepAlive.mu.Unlock()
				}(handle)
				return
			}
		}
	}()
}

func (a *airApp) setAndroidMulticastLock(hold bool) {
	if a.offline || !isAndroidRuntime(a.cx) || !a.cx.HasHost() {
		return
	}
	a.callHostRoot("multicast.lock", map[string]any{"hold": hold}, nil)
}

func (a *airApp) openAndroidNotificationSettings() {
	if a.offline || !isAndroidRuntime(a.cx) {
		return
	}
	a.haptic(core.HapticSelection)
	if a.cx.HasHost() {
		a.callHostRoot("bg.permissions", map[string]any{"action": "open_notifications"}, func(_ any, _ error) {
			a.refreshPermissionStates()
		})
		return
	}
	a.cx.OpenPermissionSettings(core.PermissionNotifications, nil)
}

func (a *airApp) stopAndroidResidentService() {
	a.setAndroidMulticastLock(core.Untracked(a.cx, a.cx.Env().Lifecycle) == core.LifecycleActive)
	a.keepAlive.mu.Lock()
	cur := a.keepAlive.androidSync
	a.keepAlive.androidSync = nil
	a.keepAlive.mu.Unlock()
	if cur != nil {
		cur.Stop()
	}
}

func (a *airApp) buildAndroidForegroundNote() mobile.DataSyncNotification {
	if tr := a.transferring.GetUntracked(); tr != nil {
		body := locales.ReceivingProgress(a.cx, tr.Name, fmt.Sprintf("%d", tr.Percent))
		if tr.Outgoing {
			body = locales.SendingProgress(a.cx, tr.Name, fmt.Sprintf("%d", tr.Percent))
		}
		return mobile.DataSyncNotification{
			Title:   locales.AppName(a.cx),
			Body:    body,
			Current: int64(tr.Percent),
			Total:   100,
		}
	}
	peers := a.peers.GetUntracked()
	if len(peers) == 1 {
		body := locales.SendingToSub(a.cx, peers[0].Alias)
		if rtt := formatRTT(peers[0].RTT); rtt != "" {
			body += " · " + rtt
		}
		return mobile.DataSyncNotification{
			Title: locales.AppName(a.cx),
			Body:  body,
		}
	}
	if len(peers) > 1 {
		return mobile.DataSyncNotification{
			Title: locales.AppName(a.cx),
			Body:  locales.SendingToSub(a.cx, locales.AllPeersChip(a.cx, fmt.Sprintf("%d", len(peers)))),
		}
	}
	return mobile.DataSyncNotification{
		Title: locales.AppName(a.cx),
		Body:  locales.AndroidStandbyBody(a.cx),
	}
}
