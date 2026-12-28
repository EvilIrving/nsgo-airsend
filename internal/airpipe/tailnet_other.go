//go:build ios || android || (!darwin && !linux && !windows)

package airpipe

import "context"

// Sandboxed mobile clients and web builds cannot reach a local tailscaled
// LocalAPI; Tailnet peers reach them through the overlay address advertised in
// the encrypted HELLO exchange instead.
func localTailnetAPITargets(context.Context) []localAPITarget {
	return nil
}

func localTailnetCLIPeers(context.Context) []string {
	return nil
}
