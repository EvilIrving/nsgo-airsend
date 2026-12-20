package main

import (
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func main() {
	nsgo.Run(App,
		nsgo.WindowSize(440, 600),
		nsgo.WindowConstraints(core.WindowConstraints{MinWidth: 360, MinHeight: 480}),
	)
}
