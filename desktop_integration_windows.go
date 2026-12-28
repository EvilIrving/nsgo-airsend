//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
)

var winContextMenuKeys = []string{
	`HKCU\Software\Classes\*\shell\AirSend`,
	`HKCU\Software\Classes\Directory\shell\AirSend`,
}

func desktopContextMenuSupported() bool { return true }

func desktopContextMenuInstalled() bool {
	return exec.Command("reg", "query", winContextMenuKeys[0]).Run() == nil
}

func installDesktopContextMenu() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmdVal := fmt.Sprintf(`"%s" "%%1"`, exe)
	for _, key := range winContextMenuKeys {
		if err := exec.Command("reg", "add", key, "/ve", "/d", "Send with AirSend", "/f").Run(); err != nil {
			return err
		}
		if err := exec.Command("reg", "add", key, "/v", "Icon", "/d", exe, "/f").Run(); err != nil {
			return err
		}
		if err := exec.Command("reg", "add", key+`\command`, "/ve", "/d", cmdVal, "/f").Run(); err != nil {
			return err
		}
	}
	return nil
}

func uninstallDesktopContextMenu() error {
	for _, key := range winContextMenuKeys {
		_ = exec.Command("reg", "delete", key, "/f").Run()
	}
	return nil
}
