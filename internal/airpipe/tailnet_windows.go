//go:build windows

package airpipe

import "context"

// Windows tailscaled exposes its LocalAPI only over an administrator-only
// named pipe; fall back to the installed CLI (which speaks that pipe for us).
func localTailnetAPITargets(context.Context) []localAPITarget {
	return nil
}

func localTailnetCLIAlternatives() []string {
	return []string{
		`C:\Program Files\Tailscale\tailscale.exe`,
		`C:\Program Files (x86)\Tailscale\tailscale.exe`,
		"tailscale",
	}
}
