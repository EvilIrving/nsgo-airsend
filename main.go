package main

import (
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func main() {
	core.OnBackgroundRefresh(func(r *core.BackgroundRefresh) error {
		<-r.Context().Done()
		return nil
	})
	core.OnBackgroundProcessing(func(r *core.BackgroundRefresh) error {
		<-r.Context().Done()
		return nil
	})
	nsgo.Run(App,
		nsgo.WindowSize(440, 560),
		nsgo.WindowConstraints(core.WindowConstraints{MinWidth: 360, MinHeight: 440}),
	)
}
