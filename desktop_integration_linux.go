//go:build linux && !android

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func desktopContextMenuSupported() bool { return true }

func linuxDataHome() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return xdg, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share"), nil
}

func linuxMenuDisplayLabel() string {
	for _, env := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		v := strings.ToLower(os.Getenv(env))
		if strings.HasPrefix(v, "zh") {
			return "用快传发送"
		}
	}
	return "Send with AirSend"
}

func linuxContextMenuPaths() (nautilusScript, nemoScript, kdeDesktop string, err error) {
	base, err := linuxDataHome()
	if err != nil {
		return "", "", "", err
	}
	label := linuxMenuDisplayLabel()
	nautilusScript = filepath.Join(base, "nautilus", "scripts", label)
	nemoScript = filepath.Join(base, "nemo", "scripts", label)
	kdeDesktop = filepath.Join(base, "kio", "servicemenus", "airsend.desktop")
	return nautilusScript, nemoScript, kdeDesktop, nil
}

func desktopContextMenuInstalled() bool {
	nautilusScript, _, kdeDesktop, err := linuxContextMenuPaths()
	if err != nil {
		return false
	}
	if _, err := os.Stat(nautilusScript); err == nil {
		return true
	}
	if _, err := os.Stat(kdeDesktop); err == nil {
		return true
	}
	return false
}

func installDesktopContextMenu() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = resolved
	}
	nautilusScript, nemoScript, kdeDesktop, err := linuxContextMenuPaths()
	if err != nil {
		return err
	}
	escapedExe := strings.ReplaceAll(exe, `'`, `'\''`)
	shBody := fmt.Sprintf("#!/bin/sh\nexec '%s' \"$@\" >/dev/null 2>&1 &\n", escapedExe)

	if err := os.MkdirAll(filepath.Dir(nautilusScript), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(nautilusScript, []byte(shBody), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Dir(filepath.Dir(nemoScript))); err == nil {
		_ = os.MkdirAll(filepath.Dir(nemoScript), 0o755)
		_ = os.WriteFile(nemoScript, []byte(shBody), 0o755)
	}
	if err := os.MkdirAll(filepath.Dir(kdeDesktop), 0o755); err == nil {
		desktopBody := fmt.Sprintf(`[Desktop Entry]
Type=Service
ServiceTypes=KonqPopupMenu/Plugin
MimeType=all/all;inode/directory;
Actions=AirSend;
X-KDE-Priority=TopLevel

[Desktop Action AirSend]
Name=Send with AirSend
Name[zh_CN]=用快传发送
Icon=airsend
Exec="%s" %%F
`, strings.ReplaceAll(exe, `"`, `\"`))
		_ = os.WriteFile(kdeDesktop, []byte(desktopBody), 0o755)
	}
	return nil
}

func uninstallDesktopContextMenu() error {
	base, err := linuxDataHome()
	if err != nil {
		return err
	}
	for _, label := range []string{"Send with AirSend", "用快传发送"} {
		_ = os.Remove(filepath.Join(base, "nautilus", "scripts", label))
		_ = os.Remove(filepath.Join(base, "nemo", "scripts", label))
	}
	_ = os.Remove(filepath.Join(base, "kio", "servicemenus", "airsend.desktop"))
	return nil
}
