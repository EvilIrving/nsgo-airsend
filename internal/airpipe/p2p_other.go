//go:build !darwin

package airpipe

type p2pBridge struct{}

func startPlatformP2P(_ *Bus) *p2pBridge { return nil }
func (br *p2pBridge) RoamNow()           {}
func (br *p2pBridge) Stop()              {}
