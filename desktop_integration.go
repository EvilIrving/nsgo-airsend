package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/locales"
)

func (a *airApp) toggleDesktopContextMenu(on bool) {
	if !desktopContextMenuSupported() {
		return
	}
	var err error
	if on {
		err = installDesktopContextMenu()
	} else {
		err = uninstallDesktopContextMenu()
	}
	if err != nil {
		a.contextMenuEnabled.Set(desktopContextMenuInstalled())
		a.haptic(core.HapticWarning)
		a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: err.Error()})
		return
	}
	a.contextMenuEnabled.Set(on)
	a.haptic(core.HapticSuccess)
	if on {
		a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.ContextMenuInstalledToast(a.cx)})
	} else {
		a.toaster.Show(ui.ToastContent{Type: ui.ToastInfo, Title: locales.ContextMenuRemovedToast(a.cx)})
	}
}
