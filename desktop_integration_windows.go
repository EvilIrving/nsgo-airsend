//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	winHKEYCurrentUser = syscall.Handle(0x80000001)
	winKeyRead         = 0x20019
	winKeyWrite        = 0x20006
	winRegSZ           = 1
)

var (
	advapi32DLL          = syscall.NewLazyDLL("advapi32.dll")
	kernel32DLL          = syscall.NewLazyDLL("kernel32.dll")
	procRegCreateKeyExW  = advapi32DLL.NewProc("RegCreateKeyExW")
	procRegOpenKeyExW    = advapi32DLL.NewProc("RegOpenKeyExW")
	procRegSetValueExW   = advapi32DLL.NewProc("RegSetValueExW")
	procRegQueryValueExW = advapi32DLL.NewProc("RegQueryValueExW")
	procRegDeleteTreeW   = advapi32DLL.NewProc("RegDeleteTreeW")
	procRegCloseKey      = advapi32DLL.NewProc("RegCloseKey")
	procGetUserUILang    = kernel32DLL.NewProc("GetUserDefaultUILanguage")
)

type winShellMenuSpec struct {
	subKey string
	argVar string
}

var winContextMenuSpecs = []winShellMenuSpec{
	{subKey: `Software\Classes\*\shell\AirSend`, argVar: "%1"},
	{subKey: `Software\Classes\Directory\shell\AirSend`, argVar: "%V"},
}

func desktopContextMenuSupported() bool { return true }

func winMenuDisplayLabel() string {
	if pref := currentPreferredAppLanguage(); pref != "" {
		return contextMenuDisplayLabelForLang(pref)
	}
	r1, _, _ := procGetUserUILang.Call()
	langID := uint16(r1 & 0xffff)
	primary := langID & 0x3ff
	sublang := (langID >> 10) & 0x3f
	switch primary {
	case 0x04: // LANG_CHINESE
		// SUBLANG_CHINESE_TRADITIONAL (0x01), HONGKONG (0x03), MACAU (0x05)
		if sublang == 0x01 || sublang == 0x03 || sublang == 0x05 {
			return contextMenuDisplayLabelForLang("zh-Hant")
		}
		return contextMenuDisplayLabelForLang("zh-Hans")
	case 0x11: // LANG_JAPANESE
		return contextMenuDisplayLabelForLang("ja")
	case 0x12: // LANG_KOREAN
		return contextMenuDisplayLabelForLang("ko")
	case 0x07: // LANG_GERMAN
		return contextMenuDisplayLabelForLang("de")
	case 0x0c: // LANG_FRENCH
		return contextMenuDisplayLabelForLang("fr")
	case 0x0a: // LANG_SPANISH
		return contextMenuDisplayLabelForLang("es")
	default:
		return contextMenuDisplayLabelForLang("en")
	}
}

func winRegQueryDefaultString(root syscall.Handle, subKey string) (string, bool) {
	subPtr, err := syscall.UTF16PtrFromString(subKey)
	if err != nil {
		return "", false
	}
	var hKey syscall.Handle
	ret, _, _ := procRegOpenKeyExW.Call(
		uintptr(root),
		uintptr(unsafe.Pointer(subPtr)),
		0,
		winKeyRead,
		uintptr(unsafe.Pointer(&hKey)),
	)
	if ret != 0 {
		return "", false
	}
	defer procRegCloseKey.Call(uintptr(hKey))

	var dataType uint32
	var bufLen uint32
	ret, _, _ = procRegQueryValueExW.Call(
		uintptr(hKey),
		0,
		0,
		uintptr(unsafe.Pointer(&dataType)),
		0,
		uintptr(unsafe.Pointer(&bufLen)),
	)
	if ret != 0 || bufLen < 2 || bufLen > 32768 {
		return "", false
	}
	buf := make([]uint16, (bufLen+1)/2)
	ret, _, _ = procRegQueryValueExW.Call(
		uintptr(hKey),
		0,
		0,
		uintptr(unsafe.Pointer(&dataType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&bufLen)),
	)
	if ret != 0 {
		return "", false
	}
	return syscall.UTF16ToString(buf), true
}

func winRegSetString(root syscall.Handle, subKey, valueName, value string) error {
	subPtr, err := syscall.UTF16PtrFromString(subKey)
	if err != nil {
		return err
	}
	var hKey syscall.Handle
	var disp uint32
	ret, _, _ := procRegCreateKeyExW.Call(
		uintptr(root),
		uintptr(unsafe.Pointer(subPtr)),
		0,
		0,
		0,
		winKeyWrite,
		0,
		uintptr(unsafe.Pointer(&hKey)),
		uintptr(unsafe.Pointer(&disp)),
	)
	if ret != 0 {
		return syscall.Errno(ret)
	}
	defer procRegCloseKey.Call(uintptr(hKey))

	var namePtr *uint16
	if valueName != "" {
		namePtr, err = syscall.UTF16PtrFromString(valueName)
		if err != nil {
			return err
		}
	}
	valUTF16, err := syscall.UTF16FromString(value)
	if err != nil {
		return err
	}
	byteLen := uint32(len(valUTF16) * 2)
	ret, _, _ = procRegSetValueExW.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		winRegSZ,
		uintptr(unsafe.Pointer(&valUTF16[0])),
		uintptr(byteLen),
	)
	if ret != 0 {
		return syscall.Errno(ret)
	}
	return nil
}

func winSendToBatchPath() string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, "Microsoft", "Windows", "SendTo", winMenuDisplayLabel()+".cmd")
}

func desktopContextMenuInstalled() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	cmdStr, ok := winRegQueryDefaultString(winHKEYCurrentUser, winContextMenuSpecs[0].subKey+`\command`)
	if !ok {
		return false
	}
	return strings.Contains(strings.ToLower(cmdStr), strings.ToLower(exe))
}

func installDesktopContextMenu() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	label := winMenuDisplayLabel()
	for _, spec := range winContextMenuSpecs {
		cmdVal := fmt.Sprintf(`"%s" "%s"`, exe, spec.argVar)
		if err := winRegSetString(winHKEYCurrentUser, spec.subKey, "", label); err != nil {
			return err
		}
		if err := winRegSetString(winHKEYCurrentUser, spec.subKey, "MUIVerb", label); err != nil {
			return err
		}
		if err := winRegSetString(winHKEYCurrentUser, spec.subKey, "Icon", exe); err != nil {
			return err
		}
		// MultiSelectModel=Player tells Explorer to keep the verb visible even when > 15 items are selected.
		_ = winRegSetString(winHKEYCurrentUser, spec.subKey, "MultiSelectModel", "Player")
		if err := winRegSetString(winHKEYCurrentUser, spec.subKey+`\command`, "", cmdVal); err != nil {
			return err
		}
	}
	// Also place a zero-dependency SendTo launcher supporting 100+ selected files in a single invocation.
	if sendTo := winSendToBatchPath(); sendTo != "" {
		sendToDir := filepath.Dir(sendTo)
		_ = os.MkdirAll(sendToDir, 0o755)
		for _, oldLabel := range allContextMenuDisplayLabels() {
			oldPath := filepath.Join(sendToDir, oldLabel+".cmd")
			if oldPath != sendTo {
				_ = os.Remove(oldPath)
			}
		}
		script := fmt.Sprintf("@echo off\r\nstart \"\" \"%s\" %%*\r\n", exe)
		_ = os.WriteFile(sendTo, []byte(script), 0o755)
	}
	return nil
}

func uninstallDesktopContextMenu() error {
	for _, spec := range winContextMenuSpecs {
		if subPtr, err := syscall.UTF16PtrFromString(spec.subKey); err == nil {
			procRegDeleteTreeW.Call(uintptr(winHKEYCurrentUser), uintptr(unsafe.Pointer(subPtr)))
		}
	}
	if appData := os.Getenv("APPDATA"); appData != "" {
		sendToDir := filepath.Join(appData, "Microsoft", "Windows", "SendTo")
		for _, label := range allContextMenuDisplayLabels() {
			_ = os.Remove(filepath.Join(sendToDir, label+".cmd"))
		}
		_ = os.Remove(filepath.Join(sendToDir, "AirSend.lnk"))
	}
	return nil
}
