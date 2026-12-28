//go:build linux && !android

package airpipe

import "context"

func localTailnetAPITargets(context.Context) []localAPITarget {
	return []localAPITarget{
		{network: "unix", address: "/var/run/tailscale/tailscaled.sock"},
		{network: "unix", address: "/var/run/tailscaled.socket"},
	}
}

func localTailnetCLIAlternatives() []string {
	return []string{"tailscale"}
}
