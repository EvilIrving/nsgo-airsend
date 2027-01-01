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
	if pref := currentPreferredAppLanguage(); pref != "" {
		return contextMenuDisplayLabelForLang(pref)
	}
	for _, env := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		v := strings.TrimSpace(os.Getenv(env))
		if idx := strings.IndexByte(v, '.'); idx >= 0 {
			v = v[:idx]
		}
		if norm := normalizePreferredLanguage(v); norm != "" {
			return contextMenuDisplayLabelForLang(norm)
		}
	}
	return contextMenuDisplayLabelForLang("en")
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
	base, err := linuxDataHome()
	if err != nil {
		return false
	}
	for _, label := range allContextMenuDisplayLabels() {
		if _, err := os.Stat(filepath.Join(base, "nautilus", "scripts", label)); err == nil {
			return true
		}
	}
	if _, err := os.Stat(filepath.Join(base, "kio", "servicemenus", "airsend.desktop")); err == nil {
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
	base, err := linuxDataHome()
	if err != nil {
		return err
	}
	nautilusScript, nemoScript, kdeDesktop, err := linuxContextMenuPaths()
	if err != nil {
		return err
	}
	for _, oldLabel := range allContextMenuDisplayLabels() {
		if p := filepath.Join(base, "nautilus", "scripts", oldLabel); p != nautilusScript {
			_ = os.Remove(p)
		}
		if p := filepath.Join(base, "nemo", "scripts", oldLabel); p != nemoScript {
			_ = os.Remove(p)
		}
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
Name[zh_SG]=用快传发送
Name[zh_TW]=用快傳傳送
Name[zh_HK]=用快傳傳送
Name[ja]=AirSend で送信
Name[ko]=AirSend로 보내기
Name[de]=Mit AirSend senden
Name[fr]=Envoyer avec AirSend
Name[es]=Enviar con AirSend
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
	for _, label := range allContextMenuDisplayLabels() {
		_ = os.Remove(filepath.Join(base, "nautilus", "scripts", label))
		_ = os.Remove(filepath.Join(base, "nemo", "scripts", label))
	}
	_ = os.Remove(filepath.Join(base, "kio", "servicemenus", "airsend.desktop"))
	return nil
}
