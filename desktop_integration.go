package main

import (
	"strings"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/locales"
)

var preferredAppLang atomic.Value

func normalizePreferredLanguage(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "_", "-"))
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	switch {
	case lower == "zh-hant" || lower == "zh-tw" || lower == "zh-hk" || lower == "zh-mo" || strings.HasPrefix(lower, "zh-hant-"):
		return "zh-Hant"
	case lower == "zh" || lower == "zh-hans" || lower == "zh-cn" || lower == "zh-sg" || strings.HasPrefix(lower, "zh-"):
		return "zh-Hans"
	case lower == "en" || strings.HasPrefix(lower, "en-"):
		return "en"
	case lower == "ja" || strings.HasPrefix(lower, "ja-"):
		return "ja"
	case lower == "ko" || strings.HasPrefix(lower, "ko-"):
		return "ko"
	case lower == "de" || strings.HasPrefix(lower, "de-"):
		return "de"
	case lower == "fr" || strings.HasPrefix(lower, "fr-"):
		return "fr"
	case lower == "es" || strings.HasPrefix(lower, "es-"):
		return "es"
	default:
		return ""
	}
}

func currentPreferredAppLanguage() string {
	v, _ := preferredAppLang.Load().(string)
	return normalizePreferredLanguage(v)
}

var contextMenuLabelsByLang = map[string]string{
	"en":      "Send with AirSend",
	"zh-Hans": "用快传发送",
	"zh-Hant": "用快傳傳送",
	"ja":      "AirSend で送信",
	"ko":      "AirSend로 보내기",
	"de":      "Mit AirSend senden",
	"fr":      "Envoyer avec AirSend",
	"es":      "Enviar con AirSend",
}

func contextMenuDisplayLabelForLang(lang string) string {
	if label, ok := contextMenuLabelsByLang[normalizePreferredLanguage(lang)]; ok {
		return label
	}
	return contextMenuLabelsByLang["en"]
}

func allContextMenuDisplayLabels() []string {
	return []string{
		"Send with AirSend",
		"用快传发送",
		"用快傳傳送",
		"AirSend で送信",
		"AirSend로 보내기",
		"Mit AirSend senden",
		"Envoyer avec AirSend",
		"Enviar con AirSend",
	}
}

func (a *airApp) toggleDesktopContextMenu(on bool) {
	if !desktopContextMenuSupported() {
		return
	}
	var err error
	if on {
		err = installDesktopContextMenu()
	} else {
		err = uninstallDesktopContextMenu()
	}
	if err != nil {
		a.contextMenuEnabled.Set(desktopContextMenuInstalled())
		a.haptic(core.HapticWarning)
		a.toaster.Show(ui.ToastContent{Type: ui.ToastWarning, Title: err.Error()})
		return
	}
	a.contextMenuEnabled.Set(on)
	a.haptic(core.HapticSuccess)
	if on {
		a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.ContextMenuInstalledToast(a.cx)})
	} else {
		a.toaster.Show(ui.ToastContent{Type: ui.ToastInfo, Title: locales.ContextMenuRemovedToast(a.cx)})
	}
}
