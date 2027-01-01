//go:build !ios && !android && !js

package airpipe

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func localTailnetCLIPeers(ctx context.Context) []string {
	for _, bin := range localTailnetCLIAlternatives() {
		path := bin
		if filepath.IsAbs(path) {
			if _, err := os.Stat(path); err != nil {
				continue
			}
		} else {
			p, err := exec.LookPath(path)
			if err != nil {
				continue
			}
			path = p
		}
		if ips, ok := fetchTailnetPeersViaCLI(ctx, path); ok {
			return ips
		}
	}
	return nil
}

func runTailnetCLIStatus(ctx context.Context, bin string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, "status", "--json")
	hideBackgroundSubprocessWindow(cmd)
	out, err := cmd.Output()
	return string(out), err
}

func fetchTailnetPeersViaCLI(ctx context.Context, bin string) ([]string, bool) {
	cctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	out, err := runTailnetCLIStatus(cctx, bin)
	if err != nil {
		return nil, false
	}
	return parseTailnetStatus(strings.NewReader(out))
}
