package main

import (
	"os"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func main() {
	if slices.Contains(os.Args[1:], "--uninstall-cleanup") {
		_ = uninstallDesktopContextMenu()
		return
	}
	core.OnBackgroundRefresh(func(r *core.BackgroundRefresh) error {
		// Briefly wake active LAN/Overlay discovery to flush any queued outbox items,
		// then return cleanly within ~2s so iOS BGAppRefresh / Android JobScheduler
		// never triggers a watchdog timeout or penalizes background execution quota.
		if app := currentLiveAirApp(); app != nil {
			if b := app.currentBus(); b != nil {
				b.RoamNow()
				select {
				case <-r.Context().Done():
					return nil
				case <-time.After(2 * time.Second):
				}
			}
		}
		return nil
	})
	nsgo.Run(App,
		nsgo.WindowSize(430, 540),
		nsgo.WindowConstraints(core.WindowConstraints{MinWidth: 360, MinHeight: 440}),
	)
}
