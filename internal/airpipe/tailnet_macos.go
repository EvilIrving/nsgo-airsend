//go:build darwin && !ios

package airpipe

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	tailscaleMacSharedDir = "/Library/Tailscale"
	tailscaleMacAppCLI    = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
)

func localTailnetAPITargets(ctx context.Context) []localAPITarget {
	var out []localAPITarget
	if t, ok := macsysTailnetTarget(); ok {
		out = append(out, t)
	}
	if t, ok := appStoreTailnetTarget(ctx); ok {
		out = append(out, t)
	}
	out = append(out, localAPITarget{network: "unix", address: "/var/run/tailscaled.socket"})
	return out
}

func localTailnetCLIAlternatives() []string {
	return []string{tailscaleMacAppCLI, "tailscale"}
}

// macsysTailnetTarget reads the standalone macOS client's LocalAPI port and
// read-only token published under /Library/Tailscale.
func macsysTailnetTarget() (localAPITarget, bool) {
	portRaw, err := os.Readlink(filepath.Join(tailscaleMacSharedDir, "ipnport"))
	if err != nil {
		return localAPITarget{}, false
	}
	portStr := strings.TrimSpace(portRaw)
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return localAPITarget{}, false
	}
	for _, prefix := range []string{"sameuserproof-", "sameuserproof-ro-"} {
		b, err := os.ReadFile(filepath.Join(tailscaleMacSharedDir, prefix+portStr))
		if err != nil {
			continue
		}
		if tok := strings.TrimSpace(string(b)); tok != "" {
			return localAPITarget{network: "tcp", address: "127.0.0.1:" + portStr, token: tok}, true
		}
	}
	return localAPITarget{}, false
}

// appStoreTailnetTarget locates the sandboxed Mac App Store client's LocalAPI
// port and token, which it exposes only as the open filename
// ".../.tailscale.ipn.macos/sameuserproof-<port>-<token>".
func appStoreTailnetTarget(ctx context.Context) (localAPITarget, bool) {
	cctx, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(cctx, "lsof", "-n", "-a", fmt.Sprintf("-u%d", os.Getuid()), "-c", "IPNExtension", "-F").Output()
	if err != nil {
		return localAPITarget{}, false
	}
	const marker = ".tailscale.ipn.macos/sameuserproof-"
	for _, line := range bytes.Split(out, []byte("\n")) {
		i := bytes.Index(line, []byte(marker))
		if i < 0 {
			continue
		}
		portStr, tok, ok := strings.Cut(string(line[i+len(marker):]), "-")
		if !ok || tok == "" {
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		return localAPITarget{network: "tcp", address: fmt.Sprintf("127.0.0.1:%d", port), token: tok}, true
	}
	return localAPITarget{}, false
}
