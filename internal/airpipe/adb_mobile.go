//go:build ios || android || js

package airpipe

type adbBridge struct{}

func startPlatformADB(_ *Bus) *adbBridge           { return nil }
func startADBBridge(_ *Bus, _ string) *adbBridge   { return nil }
func (br *adbBridge) pollOnce() (bool, bool)       { return false, false }
func (br *adbBridge) RoamNow()                     {}
func (br *adbBridge) Stop()                        {}
